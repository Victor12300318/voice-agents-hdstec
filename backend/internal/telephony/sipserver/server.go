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
	Run        func(ctx context.Context, tr runtime.CallTransport)
}

// App liga o servidor SIP ao resto da plataforma (números, agentes, limites).
type App interface {
	// FindNumbers devolve os números SIP ativos que correspondem ao número discado.
	FindNumbers(ctx context.Context, dialed string) ([]Number, error)
	// Accept valida agente e limites. Recusa com um status SIP (ex.: 404, 486) e o motivo.
	Accept(ctx context.Context, n Number, from, callID string) (*Call, int, string)
}

type Config struct {
	ListenAddr string // ex.: ":5060"
	PublicIP   string // IP público anunciado no SDP e no Contact
	RTPPortMin int
	RTPPortMax int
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
	})
	// CANCEL é tratado pela camada de transação; UPDATE e NOTIFY só precisam de um 200.
	ok := func(req *sip.Request, tx sip.ServerTransaction) {
		_ = tx.Respond(sip.NewResponseFromRequest(req, 200, "OK", nil))
	}
	s.srv.OnRequest(sip.UPDATE, ok)
	s.srv.OnNotify(ok)
	s.srv.OnRegister(func(req *sip.Request, tx sip.ServerTransaction) {
		_ = tx.Respond(sip.NewResponseFromRequest(req, 403, "Forbidden", nil))
	})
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

func (s *Server) reject(n Number, ip net.IP, reason string) {
	s.mu.Lock()
	s.rejections[n.ID] = Rejection{At: time.Now(), IP: ip.String(), Reason: reason}
	s.mu.Unlock()
	s.log.Warn("sip_call_rejected", "phone_id", n.ID, "number", n.E164, "source_ip", ip.String(), "reason", reason)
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
func (s *Server) authorize(ctx context.Context, req *sip.Request, tx sip.ServerTransaction, nums []Number, ip net.IP) *Number {
	var withCreds []Number
	for i := range nums {
		n := nums[i]
		if len(n.AllowedSources) == 0 && n.Username == "" {
			continue // número sem nenhuma proteção configurada nunca atende
		}
		if len(n.AllowedSources) > 0 && !s.Resolver.Allowed(ctx, n.AllowedSources, ip) {
			s.reject(n, ip, "origem não liberada")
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
		return nil
	}
	cred, err := digest.ParseCredentials(hdr.Value())
	if err == nil && s.nonceValid(cred.Nonce) {
		chal := digest.Challenge{Realm: digestRealm, Nonce: cred.Nonce, Algorithm: "MD5"}
		for i := range withCreds {
			n := withCreds[i]
			if n.Username != cred.Username {
				continue
			}
			want, dErr := digest.Digest(&chal, digest.Options{Method: "INVITE", URI: cred.URI, Username: n.Username, Password: n.Password})
			if dErr == nil && subtle.ConstantTimeCompare([]byte(want.Response), []byte(cred.Response)) == 1 {
				return &n
			}
		}
	}
	s.reject(withCreds[0], ip, "usuário ou senha incorretos")
	respond(tx, req, 403, "Forbidden")
	return nil
}

func (s *Server) onInvite(req *sip.Request, tx sip.ServerTransaction) {
	if to := req.To(); to != nil && to.Params.Has("tag") {
		s.onReInvite(req, tx)
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	ip := sourceIP(req)
	dialed := req.Recipient.User
	if dialed == "" && req.To() != nil {
		dialed = req.To().Address.User
	}
	if ip == nil || dialed == "" || req.From() == nil || req.CallID() == nil {
		respond(tx, req, 400, "Bad Request")
		return
	}
	nums, err := s.app.FindNumbers(ctx, dialed)
	if err != nil {
		s.log.Error("sip_find_numbers_error", "error", err)
		respond(tx, req, 500, "Server Error")
		return
	}
	if len(nums) == 0 {
		// Varredura de internet cai aqui o tempo todo: sem log acima de debug.
		s.log.Debug("sip_unknown_number", "dialed", dialed, "source_ip", ip.String())
		respond(tx, req, 404, "Not Found")
		return
	}
	n := s.authorize(ctx, req, tx, nums, ip)
	if n == nil {
		return
	}

	from := req.From().Address.User
	callID := req.CallID().Value()
	off, err := parseOffer(req.Body(), -1)
	if err != nil {
		s.reject(*n, ip, "áudio não suportado: o PBX precisa oferecer G.711 (PCMU ou PCMA) sem criptografia")
		respond(tx, req, 488, "Not Acceptable Here")
		return
	}
	call, code, reason := s.app.Accept(ctx, *n, from, callID)
	if call == nil {
		s.reject(*n, ip, reason)
		respond(tx, req, code, sipReason(code))
		return
	}
	conn, port, err := s.ports.listen()
	if err != nil {
		s.reject(*n, ip, "sem porta de áudio livre no servidor")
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
		return
	}
	tr := &callTransport{
		srv: s, dlg: dlg, m: newMedia(conn, port, off), off: off,
		inRate: call.InputRate, outRate: call.OutputRate,
		hang: make(chan struct{}), dialed: dialed, sessID: time.Now().UnixNano() / 1000,
	}
	s.mu.Lock()
	s.calls[dlg.ID] = tr
	s.mu.Unlock()

	if err := dlg.RespondSDP(buildAnswer(s.cfg.PublicIP, port, tr.sessID, off)); err != nil {
		s.log.Info("sip_call_not_established", "call_id", callID, "error", err)
		tr.remoteHangup()
		_ = tr.Close("não estabelecida")
		return
	}
	s.log.Info("sip_call_answered", "call_id", callID, "phone_id", n.ID, "from", from, "to", dialed,
		"source_ip", ip.String(), "transport", tp, "codec", off.pt, "rtp_port", port)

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
			return
		}
		tr.m.update(off)
		tr.off.hold = off.hold
		tr.off.dtmfPT = off.dtmfPT
	}
	res := sip.NewSDPResponseFromRequest(req, buildAnswer(s.cfg.PublicIP, tr.m.port, tr.sessID, tr.off))
	res.AppendHeader(tr.dlg.InviteResponse.Contact().Clone())
	_ = tx.Respond(res)
}

func (s *Server) onAck(req *sip.Request, tx sip.ServerTransaction) {
	if tr := s.findCall(req); tr != nil {
		_ = tr.dlg.ReadAck(req, tx)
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
}

func (t *callTransport) remoteHangup() { t.hangOnce.Do(func() { close(t.hang) }) }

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
		t.srv.log.Warn("sip_rtp_timeout", "dialog", t.dlg.ID)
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
					t.srv.log.Debug("sip_bye_error", "dialog", t.dlg.ID, "error", err)
				}
				cancel()
			}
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
		return fmt.Errorf("transferência SIP sem resposta do PBX: %w", err)
	}
	if res.StatusCode >= 300 {
		return fmt.Errorf("o PBX recusou a transferência: %d %s", res.StatusCode, res.Reason)
	}
	t.transferred.Store(true)
	return nil
}

var (
	_ runtime.CallTransport         = (*callTransport)(nil)
	_ runtime.RichTransferTransport = (*callTransport)(nil)
)
