package sipserver

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"fmt"
	"log/slog"
	"net"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/emiago/sipgo"
	"github.com/emiago/sipgo/sip"
	"github.com/icholy/digest"

	"voiceagent/internal/runtime"
	"voiceagent/internal/telephony/audio"
)

const digestRealm = "inexx-agents"

// Number é um número SIP cadastrado no painel, com as regras de quem pode ligar para ele.
type Number struct {
	ID             string
	OrgID          string
	E164           string
	AllowedSources []string
	Username       string
	Password       string
}

// Call é uma chamada aceita pela aplicação, pronta para rodar assim que o áudio estiver de pé.
type Call struct {
	InputRate  int
	OutputRate int
	// Ready fecha quando o agente está pronto para falar. O servidor deixa o PBX ouvindo o toque
	// de chamada até lá (no máximo answerWait), para a saudação sair logo depois do atendimento
	// em vez de o chamador ouvir silêncio. Nil = atende na hora.
	Ready <-chan struct{}
	Run   func(ctx context.Context, tr runtime.CallTransport)
}

// answerWait é o máximo que uma chamada fica tocando à espera do agente antes de ser atendida.
var answerWait = 4 * time.Second

// App liga o servidor SIP ao resto da plataforma (números, agentes, limites).
type App interface {
	// FindNumbers devolve os números SIP ativos que correspondem ao número discado.
	FindNumbers(ctx context.Context, dialed string) ([]Number, error)
	// FindByUsername devolve os números SIP ativos cujo usuário de tronco é este. Usado quando um
	// softphone ou PBX se registra antes de ligar. Com usuário vazio, devolve os números
	// liberados só por domínio/IP.
	FindByUsername(ctx context.Context, username string) ([]Number, error)
	// Accept valida agente e limites. Recusa com um status SIP (ex.: 404, 486) e o motivo.
	Accept(ctx context.Context, n Number, from, callID string) (*Call, int, string)
}

type Config struct {
	ListenAddr string // ex.: ":5060"
	PublicIP   string // IP público anunciado no SDP e no Contact
	RTPPortMin int
	RTPPortMax int
	// HideUnlistedEvents esconde do diagnóstico o que vem de IPs que a organização não liberou
	// (para instalações com várias organizações). Por padrão aparece tudo, para o dono descobrir
	// de qual IP o aparelho ou o PBX dele está saindo.
	HideUnlistedEvents bool
}

// Rejection é a última ligação recusada de um número; o painel mostra para diagnosticar o tronco.
type Rejection struct {
	At     time.Time `json:"at"`
	IP     string    `json:"ip"`
	Reason string    `json:"reason"`
}

type Server struct {
	cfg      Config
	app      App
	log      *slog.Logger
	Resolver *Resolver

	port   int
	ua     *sipgo.UserAgent
	srv    *sipgo.Server
	dua    map[string]*sipgo.DialogUA // por transporte: "udp", "tcp"
	ports  portPool
	secret []byte

	mu         sync.Mutex
	calls      map[string]*callTransport
	rejections map[string]Rejection
	evlog      eventLog
}

func New(cfg Config, app App, log *slog.Logger) (*Server, error) {
	if net.ParseIP(cfg.PublicIP) == nil {
		return nil, fmt.Errorf("SIP_PUBLIC_IP inválido: %q", cfg.PublicIP)
	}
	if cfg.ListenAddr == "" {
		cfg.ListenAddr = ":5060"
	}
	_, portStr, err := net.SplitHostPort(cfg.ListenAddr)
	if err != nil {
		return nil, fmt.Errorf("SIP_LISTEN_ADDR inválido: %w", err)
	}
	port, _ := strconv.Atoi(portStr)
	if cfg.RTPPortMin <= 0 || cfg.RTPPortMax < cfg.RTPPortMin {
		cfg.RTPPortMin, cfg.RTPPortMax = 20000, 20199
	}
	s := &Server{
		cfg: cfg, app: app, log: log, Resolver: NewResolver(), port: port,
		ports:      portPool{min: cfg.RTPPortMin, max: cfg.RTPPortMax},
		secret:     make([]byte, 32),
		calls:      map[string]*callTransport{},
		rejections: map[string]Rejection{},
		dua:        map[string]*sipgo.DialogUA{},
	}
	_, _ = rand.Read(s.secret)

	s.ua, err = sipgo.NewUA(sipgo.WithUserAgent("Inexx Agents"), sipgo.WithUserAgentHostname(cfg.PublicIP))
	if err != nil {
		return nil, err
	}
	if s.srv, err = sipgo.NewServer(s.ua); err != nil {
		return nil, err
	}
	client, err := sipgo.NewClient(s.ua, sipgo.WithClientHostname(cfg.PublicIP), sipgo.WithClientPort(port), sipgo.WithClientNAT())
	if err != nil {
		return nil, err
	}
	for _, tp := range []string{"udp", "tcp"} {
		params := sip.NewParams()
		if tp == "tcp" {
			params.Add("transport", "tcp")
		}
		s.dua[tp] = &sipgo.DialogUA{
			Client:         client,
			ContactHDR:     sip.ContactHeader{Address: sip.Uri{Scheme: "sip", User: "agent", Host: cfg.PublicIP, Port: port, UriParams: params}},
			RewriteContact: true,
		}
	}

	s.srv.OnInvite(s.onInvite)
	s.srv.OnAck(s.onAck)
	s.srv.OnBye(s.onBye)
	s.srv.OnOptions(func(req *sip.Request, tx sip.ServerTransaction) {
		res := sip.NewResponseFromRequest(req, 200, "OK", nil)
		res.AppendHeader(sip.NewHeader("Allow", "INVITE, ACK, BYE, CANCEL, OPTIONS, UPDATE, NOTIFY"))
		_ = tx.Respond(res)
		s.emit(baseEvent(req), "options", false, 200, "o PBX consultou o servidor (OPTIONS) e recebeu resposta")
	})
	// CANCEL é tratado pela camada de transação; UPDATE e NOTIFY só precisam de um 200.
	ok := func(req *sip.Request, tx sip.ServerTransaction) {
		_ = tx.Respond(sip.NewResponseFromRequest(req, 200, "OK", nil))
	}
	s.srv.OnRequest(sip.UPDATE, ok)
	s.srv.OnNotify(ok)
	s.srv.OnRegister(s.onRegister)
	return s, nil
}

// Start abre as portas SIP. Falha em abrir uma porta é só registrada: o resto da plataforma
// continua no ar.
func (s *Server) Start(ctx context.Context) {
	for _, tp := range []string{"udp", "tcp"} {
		go func(tp string) {
			s.log.Info("sip_listening", "transport", tp, "addr", s.cfg.ListenAddr, "public_ip", s.cfg.PublicIP,
				"rtp_ports", fmt.Sprintf("%d-%d", s.cfg.RTPPortMin, s.cfg.RTPPortMax))
			if err := s.srv.ListenAndServe(ctx, tp, s.cfg.ListenAddr); err != nil && ctx.Err() == nil {
				s.log.Error("sip_listen_failed", "transport", tp, "addr", s.cfg.ListenAddr, "error", err)
			}
		}(tp)
	}
	go func() {
		<-ctx.Done()
		_ = s.ua.Close()
	}()
}

// Port é a porta SIP anunciada.
func (s *Server) Port() int { return s.port }

// PublicIP é o endereço para onde o PBX deve enviar as chamadas.
func (s *Server) PublicIP() string { return s.cfg.PublicIP }

// LastRejection devolve a última chamada recusada para o número, se houve.
func (s *Server) LastRejection(numberID string) (Rejection, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	r, ok := s.rejections[numberID]
	return r, ok
}

func (s *Server) reject(e Event, n Number, ip net.IP, code int, reason string) {
	s.mu.Lock()
	s.rejections[n.ID] = Rejection{At: time.Now(), IP: ip.String(), Reason: reason}
	s.mu.Unlock()
	s.emit(e.forNumber(&n), "invite_rejected", true, code, reason)
}

func respond(tx sip.ServerTransaction, req *sip.Request, code int, reason string, hdrs ...sip.Header) {
	res := sip.NewResponseFromRequest(req, code, reason, nil)
	for _, h := range hdrs {
		res.AppendHeader(h)
	}
	_ = tx.Respond(res)
}

func sourceIP(req *sip.Request) net.IP {
	host, _, err := net.SplitHostPort(req.Source())
	if err != nil {
		host = req.Source()
	}
	return net.ParseIP(host)
}

func (s *Server) nonce() string {
	ts := strconv.FormatInt(time.Now().Unix(), 16)
	mac := hmac.New(sha256.New, s.secret)
	mac.Write([]byte(ts))
	return ts + "." + hex.EncodeToString(mac.Sum(nil)[:12])
}

func (s *Server) nonceValid(n string) bool {
	ts, sig, ok := strings.Cut(n, ".")
	if !ok {
		return false
	}
	mac := hmac.New(sha256.New, s.secret)
	mac.Write([]byte(ts))
	if subtle.ConstantTimeCompare([]byte(sig), []byte(hex.EncodeToString(mac.Sum(nil)[:12]))) != 1 {
		return false
	}
	sec, err := strconv.ParseInt(ts, 16, 64)
	return err == nil && time.Since(time.Unix(sec, 0)) < 2*time.Minute
}

// authorize decide qual número cadastrado aceita este INVITE. Devolve nil quando já respondeu
// com a recusa (ou com o desafio de senha).
func (s *Server) authorize(ctx context.Context, e Event, req *sip.Request, tx sip.ServerTransaction, nums []Number, ip net.IP) *Number {
	var withCreds []Number
	for i := range nums {
		n := nums[i]
		if len(n.AllowedSources) == 0 && n.Username == "" {
			// número sem nenhuma proteção configurada nunca atende
			s.reject(e, n, ip, 403, "número sem domínio/IP liberado nem usuário e senha")
			continue
		}
		if len(n.AllowedSources) > 0 && !s.Resolver.Allowed(ctx, n.AllowedSources, ip) {
			s.reject(e, n, ip, 403, "origem não liberada: o IP de onde a chamada veio não está entre os liberados ("+
				strings.Join(n.AllowedSources, ", ")+")")
			continue
		}
		if n.Username == "" {
			return &n
		}
		withCreds = append(withCreds, n)
	}
	if len(withCreds) == 0 {
		respond(tx, req, 403, "Forbidden")
		return nil
	}
	hdr := req.GetHeader("Authorization")
	if hdr == nil {
		hdr = req.GetHeader("Proxy-Authorization")
	}
	if hdr == nil {
		chal := digest.Challenge{Realm: digestRealm, Nonce: s.nonce(), Algorithm: "MD5"}
		respond(tx, req, 401, "Unauthorized", sip.NewHeader("WWW-Authenticate", chal.String()))
		s.emit(e.forNumber(&withCreds[0]), "invite_challenge", false, 401,
			"pedimos usuário e senha ao PBX; ele deve reenviar a chamada autenticada")
		return nil
	}
	cred, err := digest.ParseCredentials(hdr.Value())
	if err == nil && s.nonceValid(cred.Nonce) {
		for i := range withCreds {
			n := withCreds[i]
			if s.digestOK(cred, "INVITE", n) {
				return &n
			}
		}
	}
	tried := ""
	if cred != nil {
		tried = " (usuário enviado: " + cred.Username + ")"
	}
	s.reject(e, withCreds[0], ip, 403, "usuário ou senha incorretos"+tried)
	respond(tx, req, 403, "Forbidden")
	return nil
}

// onRegister atende softphones e PBXs que só ligam depois de se registrar. O registro é aceito
// quando usuário e senha são os de um número SIP (e a origem está liberada, se o número restringe
// origem). Nada é guardado: a plataforma não entrega chamadas para quem se registrou.
func (s *Server) onRegister(req *sip.Request, tx sip.ServerTransaction) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	ev := baseEvent(req)
	ev.Dialed = ""
	ip := sourceIP(req)
	hdr := req.GetHeader("Authorization")
	if hdr == nil {
		hdr = req.GetHeader("Proxy-Authorization")
	}
	if ip == nil {
		respond(tx, req, 400, "Bad Request")
		return
	}
	accept := func(n *Number, detail string) {
		expires := "300"
		if h := req.GetHeader("Expires"); h != nil {
			expires = strings.TrimSpace(h.Value())
		}
		res := sip.NewResponseFromRequest(req, 200, "OK", nil)
		if c := req.Contact(); c != nil && expires != "0" {
			res.AppendHeader(c.Clone())
		}
		res.AppendHeader(sip.NewHeader("Expires", expires))
		_ = tx.Respond(res)
		if expires != "0" {
			s.emit(ev.forNumber(n), "register_ok", false, 200, detail+"; para falar com o agente, disque "+strings.TrimPrefix(n.E164, "+"))
		}
	}
	// Número liberado só por domínio/IP: o aparelho que vem desse IP registra sem senha.
	byIP, err := s.app.FindByUsername(ctx, "")
	if err != nil {
		s.log.Error("sip_find_numbers_error", "error", err)
		respond(tx, req, 500, "Server Error")
		return
	}
	for i := range byIP {
		n := byIP[i]
		if len(n.AllowedSources) > 0 && s.Resolver.Allowed(ctx, n.AllowedSources, ip) {
			accept(&n, "aparelho registrado pelo IP liberado, sem senha")
			return
		}
	}
	if hdr == nil {
		chal := digest.Challenge{Realm: digestRealm, Nonce: s.nonce(), Algorithm: "MD5"}
		respond(tx, req, 401, "Unauthorized", sip.NewHeader("WWW-Authenticate", chal.String()))
		return
	}
	cred, err := digest.ParseCredentials(hdr.Value())
	if err != nil {
		respond(tx, req, 400, "Bad Request")
		return
	}
	var nums []Number
	if cred.Username != "" {
		nums, err = s.app.FindByUsername(ctx, cred.Username)
	}
	if err != nil {
		s.log.Error("sip_find_numbers_error", "error", err)
		respond(tx, req, 500, "Server Error")
		return
	}
	if len(nums) == 0 {
		respond(tx, req, 403, "Forbidden")
		s.emit(ev, "register_refused", true, 403, "registro recusado: o IP "+ip.String()+
			" não está liberado em nenhum número SIP e o login \""+cred.Username+"\" não é usuário de tronco de nenhum número. "+
			"Se o aparelho é seu, coloque este IP no campo de domínio/IP do número")
		return
	}
	if !s.nonceValid(cred.Nonce) {
		chal := digest.Challenge{Realm: digestRealm, Nonce: s.nonce(), Algorithm: "MD5", Stale: true}
		respond(tx, req, 401, "Unauthorized", sip.NewHeader("WWW-Authenticate", chal.String()))
		return
	}
	var okNum *Number
	reason := "senha incorreta no registro (usuário " + cred.Username + ")"
	for i := range nums {
		n := nums[i]
		if !s.digestOK(cred, "REGISTER", n) {
			continue
		}
		if len(n.AllowedSources) > 0 && !s.Resolver.Allowed(ctx, n.AllowedSources, ip) {
			reason = "registro com usuário e senha corretos, mas de um IP que não está entre os liberados do número (" +
				strings.Join(n.AllowedSources, ", ") + "). Adicione este IP ao número ou deixe o campo de domínio/IP vazio"
			continue
		}
		okNum = &n
		break
	}
	if okNum == nil {
		s.reject(ev, nums[0], ip, 403, reason)
		respond(tx, req, 403, "Forbidden")
		return
	}
	accept(okNum, "aparelho registrado com o usuário "+cred.Username)
}

// digestOK confere a resposta digest do pedido contra o usuário e a senha do número.
func (s *Server) digestOK(cred *digest.Credentials, method string, n Number) bool {
	if n.Username == "" || n.Username != cred.Username {
		return false
	}
	chal := digest.Challenge{Realm: digestRealm, Nonce: cred.Nonce, Algorithm: "MD5"}
	want, err := digest.Digest(&chal, digest.Options{Method: method, URI: cred.URI, Username: n.Username, Password: n.Password})
	return err == nil && subtle.ConstantTimeCompare([]byte(want.Response), []byte(cred.Response)) == 1
}

func (s *Server) onInvite(req *sip.Request, tx sip.ServerTransaction) {
	if to := req.To(); to != nil && to.Params.Has("tag") {
		s.onReInvite(req, tx)
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	ip := sourceIP(req)
	ev := baseEvent(req)
	dialed := ev.Dialed
	if ip == nil || dialed == "" || req.From() == nil || req.CallID() == nil {
		respond(tx, req, 400, "Bad Request")
		s.emit(ev, "invite_bad_request", true, 400, "INVITE sem número de destino, origem ou Call-ID")
		return
	}
	nums, err := s.app.FindNumbers(ctx, dialed)
	if err != nil {
		s.log.Error("sip_find_numbers_error", "error", err)
		respond(tx, req, 500, "Server Error")
		s.emit(ev, "invite_error", true, 500, "erro ao consultar os números cadastrados")
		return
	}
	if len(nums) == 0 {
		// Varredura de internet cai aqui o tempo todo; emit limita a um evento por IP a cada 10 s.
		respond(tx, req, 404, "Not Found")
		s.emit(ev, "invite_unknown_number", true, 404,
			"o número discado ("+dialed+") não está cadastrado como SIP direto ou está inativo")
		return
	}
	n := s.authorize(ctx, ev, req, tx, nums, ip)
	if n == nil {
		return
	}
	ev = ev.forNumber(n)
	s.emit(ev, "invite_received", false, 0, "chamada recebida e autorizada; oferta de áudio: "+sdpSummary(req.Body()))

	from := req.From().Address.User
	callID := req.CallID().Value()
	off, err := parseOffer(req.Body(), -1)
	if err != nil {
		s.reject(ev, *n, ip, 488, "áudio não suportado: o PBX precisa oferecer G.711 (PCMU ou PCMA) sem criptografia. Oferta recebida: "+sdpSummary(req.Body()))
		respond(tx, req, 488, "Not Acceptable Here")
		return
	}
	call, code, reason := s.app.Accept(ctx, *n, from, callID)
	if call == nil {
		s.reject(ev, *n, ip, code, reason)
		respond(tx, req, code, sipReason(code))
		return
	}
	conn, port, err := s.ports.listen()
	if err != nil {
		s.reject(ev, *n, ip, 503, "sem porta de áudio livre no servidor")
		respond(tx, req, 503, "Service Unavailable")
		return
	}

	tp := strings.ToLower(req.Transport())
	dua := s.dua[tp]
	if dua == nil {
		dua = s.dua["udp"]
	}
	dlg, err := dua.ReadInvite(req, tx)
	if err != nil {
		_ = conn.Close()
		respond(tx, req, 400, "Bad Request")
		s.reject(ev, *n, ip, 400, "INVITE inválido: "+err.Error())
		return
	}
	tr := &callTransport{
		srv: s, dlg: dlg, m: newMedia(conn, port, off), off: off,
		inRate: call.InputRate, outRate: call.OutputRate,
		hang: make(chan struct{}), dialed: dialed, sessID: time.Now().UnixNano() / 1000,
		ev: ev, started: time.Now(),
	}
	s.mu.Lock()
	s.calls[dlg.ID] = tr
	s.mu.Unlock()

	// Toca (180) enquanto o agente se prepara: o chamador ouve o toque em vez de silêncio e a
	// saudação sai logo depois do atendimento.
	canceled := false
	if call.Ready != nil {
		_ = dlg.Respond(180, "Ringing", nil)
		wait := time.NewTimer(answerWait)
		select {
		case <-call.Ready:
		case <-wait.C:
		case <-tx.Done():
			canceled = true
		case <-dlg.Context().Done(): // CANCEL do PBX
			canceled = true
		}
		wait.Stop()
	}
	if canceled {
		_ = dlg.Respond(487, "Request Terminated", nil)
		s.emit(ev, "call_not_established", true, 0,
			fmt.Sprintf("o PBX desistiu da chamada enquanto tocava, %d ms depois do INVITE", time.Since(tr.started).Milliseconds()))
		tr.setEndedBy("chamada não estabelecida")
		tr.remoteHangup()
		_ = tr.Close("não estabelecida")
		return
	}

	// RespondSDP só volta depois do ACK do PBX; o evento de atendimento sai antes, na ordem real.
	s.emit(ev, "call_answered", false, 200, fmt.Sprintf(
		"atendemos com %s depois de %d ms tocando; nosso áudio na porta UDP %d; o PBX anunciou áudio em %s",
		codecName(off.pt), time.Since(tr.started).Milliseconds(), port, off.addr))
	if err := dlg.RespondSDP(buildAnswer(s.cfg.PublicIP, port, tr.sessID, off)); err != nil {
		s.emit(ev, "call_not_established", true, 0,
			"atendemos (200 OK) mas o PBX não confirmou (sem ACK) ou cancelou: "+err.Error()+
				". Se o PBX está atrás de NAT, confira o endereço de contato que ele anuncia")
		tr.setEndedBy("chamada não estabelecida")
		tr.remoteHangup()
		_ = tr.Close("não estabelecida")
		return
	}
	go tr.watchRTP()

	go func() {
		defer func() { _ = tr.Close("sessão finalizada") }()
		call.Run(context.Background(), tr)
	}()
}

func sipReason(code int) string {
	switch code {
	case 404:
		return "Not Found"
	case 480:
		return "Temporarily Unavailable"
	case 486:
		return "Busy Here"
	}
	return "Service Unavailable"
}

func (s *Server) findCall(req *sip.Request) *callTransport {
	id, err := sip.DialogIDFromRequestUAS(req)
	if err != nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.calls[id]
}

// onReInvite trata espera, retomada e renovação de sessão vindas do PBX.
func (s *Server) onReInvite(req *sip.Request, tx sip.ServerTransaction) {
	tr := s.findCall(req)
	if tr == nil {
		respond(tx, req, 481, "Call/Transaction Does Not Exist")
		return
	}
	_ = tr.dlg.ReadRequest(req, tx)
	if body := req.Body(); len(body) > 0 {
		off, err := parseOffer(body, int(tr.off.pt))
		if err != nil || off.pt != tr.off.pt {
			respond(tx, req, 488, "Not Acceptable Here")
			s.emit(tr.ev, "reinvite_refused", true, 488, "o PBX tentou trocar o áudio no meio da chamada: "+sdpSummary(body))
			return
		}
		tr.m.update(off)
		tr.off.hold = off.hold
		tr.off.dtmfPT = off.dtmfPT
		detail := "o PBX renegociou o áudio: " + off.addr.String()
		if off.hold {
			detail += " (chamada em espera)"
		}
		s.emit(tr.ev, "reinvite", false, 200, detail)
	}
	res := sip.NewSDPResponseFromRequest(req, buildAnswer(s.cfg.PublicIP, tr.m.port, tr.sessID, tr.off))
	res.AppendHeader(tr.dlg.InviteResponse.Contact().Clone())
	_ = tx.Respond(res)
}

func (s *Server) onAck(req *sip.Request, tx sip.ServerTransaction) {
	if tr := s.findCall(req); tr != nil {
		_ = tr.dlg.ReadAck(req, tx)
		if tr.acked.CompareAndSwap(false, true) {
			s.emit(tr.ev, "ack_received", false, 0, "o PBX confirmou o atendimento (ACK); chamada estabelecida")
		}
	}
}

func (s *Server) onBye(req *sip.Request, tx sip.ServerTransaction) {
	tr := s.findCall(req)
	if tr == nil {
		respond(tx, req, 481, "Call/Transaction Does Not Exist")
		return
	}
	if err := tr.dlg.ReadBye(req, tx); err != nil {
		respond(tx, req, 200, "OK")
	}
	tr.setEndedBy("o PBX desligou (BYE)")
	tr.remoteHangup()
}

// callTransport liga uma chamada SIP ao runtime de voz.
type callTransport struct {
	srv    *Server
	dlg    *sipgo.DialogServerSession
	m      *media
	off    offer
	dialed string
	sessID int64

	inRate, outRate int
	inMu            sync.Mutex
	inDSP           audio.StreamDSP
	writeMu         sync.Mutex
	outDSP          audio.StreamDSP
	outRemainder    []byte

	hang        chan struct{}
	hangOnce    sync.Once
	closeOnce   sync.Once
	transferred atomic.Bool

	ev      Event // dados da chamada para o diagnóstico
	started time.Time
	acked   atomic.Bool
	endedBy atomic.Pointer[string]
}

func (t *callTransport) remoteHangup() { t.hangOnce.Do(func() { close(t.hang) }) }

// setEndedBy guarda o primeiro motivo de encerramento, que é o que vai para o diagnóstico.
func (t *callTransport) setEndedBy(why string) { t.endedBy.CompareAndSwap(nil, &why) }

// watchRTP avisa quando o áudio do PBX começa a chegar, ou que não chegou nada.
func (t *callTransport) watchRTP() {
	started := func(src *net.UDPAddr) {
		detail := "áudio do PBX chegando de " + src.String()
		if t.off.addr != nil && (!t.off.addr.IP.Equal(src.IP) || t.off.addr.Port != src.Port) {
			detail += " (o SDP anunciava " + t.off.addr.String() + "; respondemos para o endereço real)"
		}
		t.srv.emit(t.ev, "rtp_started", false, 0, detail)
	}
	select {
	case src := <-t.m.first:
		started(src)
		return
	case <-t.m.done:
		return
	case <-time.After(5 * time.Second):
	}
	t.srv.emit(t.ev, "rtp_missing", true, 0, fmt.Sprintf(
		"nenhum áudio do PBX em 5 s na porta UDP %d (pacotes com outro codec: %d). O SDP anunciava %s. "+
			"Confira no PBX/firewall a saída UDP para as portas %d-%d deste servidor",
		t.m.port, t.m.otherPT.Load(), t.off.addr, t.srv.cfg.RTPPortMin, t.srv.cfg.RTPPortMax))
	select {
	case src := <-t.m.first:
		started(src)
	case <-t.m.done:
	}
}

func (t *callTransport) ReadEvent(ctx context.Context) (runtime.TransportEvent, error) {
	select {
	case frame := <-t.m.in:
		t.inMu.Lock()
		pcm := t.inDSP.InboundMuLawToPCM(frame, t.inRate)
		t.inMu.Unlock()
		return runtime.TransportEvent{IsAudio: true, Audio: pcm}, nil
	case <-t.hang:
		return runtime.TransportEvent{Hangup: true}, nil
	case <-t.m.idle:
		t.setEndedBy(fmt.Sprintf("sem áudio do PBX por %d s", int(rtpIdleTimeout.Seconds())))
		return runtime.TransportEvent{Hangup: true}, nil
	case <-ctx.Done():
		return runtime.TransportEvent{}, ctx.Err()
	}
}

func (t *callTransport) SendAudio(ctx context.Context, pcmData []byte) error {
	if len(pcmData) == 0 {
		return nil
	}
	t.writeMu.Lock()
	defer t.writeMu.Unlock()
	combined := append(t.outRemainder, pcmData...)
	usable := (len(combined) / 2) * 2
	t.outRemainder = append([]byte(nil), combined[usable:]...)
	if usable == 0 {
		return nil
	}
	if mulaw := t.outDSP.OutboundPCMToMuLaw(combined[:usable], t.outRate); len(mulaw) > 0 {
		t.m.enqueue(mulaw)
	}
	return nil
}

func (t *callTransport) SendMessage(ctx context.Context, msg runtime.ServerMessage) error {
	if msg.Type == "interrupted" {
		t.writeMu.Lock()
		t.outRemainder = nil
		t.outDSP.ResetOutbound()
		t.m.flush()
		t.writeMu.Unlock()
	}
	return nil
}

// Close encerra a chamada: deixa o agente terminar a frase em curso e envia BYE, sem bloquear
// quem chamou. Depois de uma transferência, dá tempo ao PBX de encerrar a perna por conta própria.
func (t *callTransport) Close(reason string) error {
	t.closeOnce.Do(func() {
		t.setEndedBy("a plataforma encerrou (" + reason + ")")
		go func() {
			wait := func(d time.Duration, until func() bool) {
				deadline := time.After(d)
				tick := time.NewTicker(50 * time.Millisecond)
				defer tick.Stop()
				for !until() {
					select {
					case <-t.hang:
						return
					case <-deadline:
						return
					case <-tick.C:
					}
				}
			}
			wait(15*time.Second, func() bool { return t.m.pending() == 0 })
			if t.transferred.Load() {
				wait(4*time.Second, func() bool { return false })
			}
			select {
			case <-t.hang:
			default:
				ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				if err := t.dlg.Bye(ctx); err != nil {
					t.srv.emit(t.ev, "bye_failed", true, 0, "enviamos BYE e o PBX não respondeu: "+err.Error())
				}
				cancel()
			}
			t.srv.emit(t.ev, "call_ended", t.m.recv.Load() == 0, 0, fmt.Sprintf(
				"%s; duração %d s; pacotes de áudio recebidos do PBX: %d, enviados ao PBX: %d",
				*t.endedBy.Load(), int(time.Since(t.started).Seconds()), t.m.recv.Load(), t.m.sent.Load()))
			t.m.close()
			_ = t.dlg.Close()
			t.srv.mu.Lock()
			delete(t.srv.calls, t.dlg.ID)
			t.srv.mu.Unlock()
		}()
	})
	return nil
}

func (t *callTransport) OnTransfer(ctx context.Context, targetNumber string) error {
	return t.OnTransferRequest(ctx, runtime.TransferRequest{Destination: targetNumber})
}

// OnTransferRequest faz transferência cega com SIP REFER: o PBX que entregou a chamada disca o
// destino. Destino sem "sip:" vira um ramal/número no domínio do próprio PBX.
func (t *callTransport) OnTransferRequest(ctx context.Context, treq runtime.TransferRequest) error {
	inv := t.dlg.InviteRequest
	target := strings.TrimSpace(treq.Destination)
	if target == "" {
		return fmt.Errorf("destino de transferência vazio")
	}
	if !treq.IsSIP() {
		host := inv.From().Address.Host
		if p := inv.From().Address.Port; p > 0 {
			host = net.JoinHostPort(host, strconv.Itoa(p))
		}
		num := strings.Map(func(r rune) rune {
			if (r >= '0' && r <= '9') || r == '+' || r == '*' || r == '#' {
				return r
			}
			return -1
		}, target)
		target = "sip:" + url.PathEscape(num) + "@" + host
	}
	if len(treq.SIPHeaders) > 0 {
		keys := make([]string, 0, len(treq.SIPHeaders))
		for k := range treq.SIPHeaders {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		params := make([]string, 0, len(keys))
		for _, k := range keys {
			params = append(params, url.QueryEscape(k)+"="+url.QueryEscape(treq.SIPHeaders[k]))
		}
		sep := "?"
		if strings.Contains(target, "?") {
			sep = "&"
		}
		target += sep + strings.Join(params, "&")
	}
	refer := sip.NewRequest(sip.REFER, inv.Contact().Address)
	refer.AppendHeader(sip.NewHeader("Refer-To", "<"+target+">"))
	refer.AppendHeader(sip.NewHeader("Referred-By", fmt.Sprintf("<sip:%s@%s>", t.dialed, t.srv.cfg.PublicIP)))
	rctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	res, err := t.dlg.Do(rctx, refer)
	if err != nil {
		t.srv.emit(t.ev, "transfer_failed", true, 0, "REFER para "+target+" sem resposta do PBX: "+err.Error())
		return fmt.Errorf("transferência SIP sem resposta do PBX: %w", err)
	}
	if res.StatusCode >= 300 {
		t.srv.emit(t.ev, "transfer_failed", true, res.StatusCode, "o PBX recusou a transferência (REFER) para "+target)
		return fmt.Errorf("o PBX recusou a transferência: %d %s", res.StatusCode, res.Reason)
	}
	t.srv.emit(t.ev, "transfer", false, res.StatusCode, "transferência (REFER) aceita pelo PBX para "+target)
	t.transferred.Store(true)
	return nil
}

// CanTransfer: no SIP direto a transferência é um REFER ao PBX que entregou a chamada.
func (t *callTransport) CanTransfer() bool { return true }

var (
	_ runtime.CallTransport         = (*callTransport)(nil)
	_ runtime.RichTransferTransport = (*callTransport)(nil)
	_ runtime.TransferCapable       = (*callTransport)(nil)
)
