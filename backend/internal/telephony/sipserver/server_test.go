package sipserver

import (
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"log/slog"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/emiago/sipgo"
	"github.com/emiago/sipgo/sip"

	"voiceagent/internal/runtime"
)

// fakeApp atende com um "agente" que devolve um tom contínuo e conta o áudio que recebe.
type fakeApp struct {
	numbers []Number
	mu      sync.Mutex
	gotPCM  int
	hangup  chan struct{}
	tr      runtime.CallTransport
	from    string
	ready   chan struct{} // nil = agente pronto na hora
}

func (a *fakeApp) FindNumbers(ctx context.Context, dialed string) ([]Number, error) {
	var out []Number
	for _, n := range a.numbers {
		if strings.TrimPrefix(n.E164, "+") == strings.TrimPrefix(dialed, "+") {
			out = append(out, n)
		}
	}
	return out, nil
}

func (a *fakeApp) FindByUsername(ctx context.Context, username string) ([]Number, error) {
	var out []Number
	for _, n := range a.numbers {
		if n.Username == username {
			out = append(out, n)
		}
	}
	return out, nil
}

func (a *fakeApp) Accept(ctx context.Context, n Number, from, callID string) (*Call, int, string) {
	a.from = from
	return &Call{InputRate: 16000, OutputRate: 24000, Ready: a.ready, Run: func(ctx context.Context, tr runtime.CallTransport) {
		a.mu.Lock()
		a.tr = tr
		a.mu.Unlock()
		_ = tr.SendAudio(ctx, make([]byte, 24000*2)) // 1 s de áudio do agente
		for {
			ev, err := tr.ReadEvent(ctx)
			if err != nil || ev.Hangup {
				close(a.hangup)
				return
			}
			if ev.IsAudio {
				a.mu.Lock()
				a.gotPCM += len(ev.Audio)
				a.mu.Unlock()
			}
		}
	}}, 0, ""
}

type pbx struct {
	t       *testing.T
	dua     *sipgo.DialogUA
	target  sip.Uri
	rtp     *net.UDPConn
	gotBye  chan string
	referTo chan string
}

func freePort(t *testing.T) int {
	t.Helper()
	c, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	return c.LocalAddr().(*net.UDPAddr).Port
}

func setup(t *testing.T, app *fakeApp) (*Server, *pbx) {
	t.Helper()
	return setupTransport(t, app, "udp")
}

func setupTransport(t *testing.T, app *fakeApp, tp string) (*Server, *pbx) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	app.hangup = make(chan struct{})

	port := freePort(t)
	srv, err := New(Config{ListenAddr: fmt.Sprintf("127.0.0.1:%d", port), PublicIP: "127.0.0.1", RTPPortMin: 31000, RTPPortMax: 31099}, app, log)
	if err != nil {
		t.Fatal(err)
	}
	srv.Resolver.Lookup = func(ctx context.Context, host string) ([]net.IP, error) {
		if host == "pbx.cliente.com.br" {
			return []net.IP{net.IPv4(127, 0, 0, 1)}, nil
		}
		return nil, fmt.Errorf("no such host")
	}
	srv.Start(ctx)

	// PBX de mentira: um user agent SIP em outra porta, com seu próprio RTP.
	pport := freePort(t)
	ua, _ := sipgo.NewUA(sipgo.WithUserAgent("pbx"))
	psrv, _ := sipgo.NewServer(ua)
	client, _ := sipgo.NewClient(ua, sipgo.WithClientHostname("127.0.0.1"), sipgo.WithClientPort(pport))
	p := &pbx{t: t, gotBye: make(chan string, 1), referTo: make(chan string, 1)}
	params := sip.NewParams()
	if tp != "udp" {
		params.Add("transport", tp)
	}
	p.dua = &sipgo.DialogUA{Client: client, ContactHDR: sip.ContactHeader{Address: sip.Uri{Scheme: "sip", User: "pbx", Host: "127.0.0.1", Port: pport, UriParams: params}}}
	p.target = sip.Uri{Scheme: "sip", Host: "127.0.0.1", Port: port, UriParams: params}
	psrv.OnRefer(func(req *sip.Request, tx sip.ServerTransaction) {
		p.referTo <- req.GetHeader("Refer-To").Value()
		_ = tx.Respond(sip.NewResponseFromRequest(req, 202, "Accepted", nil))
	})
	psrv.OnBye(func(req *sip.Request, tx sip.ServerTransaction) {
		_ = tx.Respond(sip.NewResponseFromRequest(req, 200, "OK", nil))
		p.gotBye <- req.Source()
	})
	go psrv.ListenAndServe(ctx, tp, fmt.Sprintf("127.0.0.1:%d", pport))
	p.rtp, err = net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { p.rtp.Close(); ua.Close() })
	time.Sleep(300 * time.Millisecond)
	return srv, p
}

func (p *pbx) offer(codecs string) []byte {
	return []byte(fmt.Sprintf("v=0\r\no=pbx 1 1 IN IP4 127.0.0.1\r\ns=-\r\nc=IN IP4 127.0.0.1\r\nt=0 0\r\nm=audio %d RTP/AVP %s 101\r\na=rtpmap:101 telephone-event/8000\r\na=sendrecv\r\n",
		p.rtp.LocalAddr().(*net.UDPAddr).Port, codecs))
}

func (p *pbx) invite(dialed, codecs string, opts sipgo.AnswerOptions) (*sipgo.DialogClientSession, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	to := p.target
	to.User = dialed
	sess, err := p.dua.Invite(ctx, to, p.offer(codecs), sip.NewHeader("Content-Type", "application/sdp"))
	if err != nil {
		return nil, err
	}
	if err := sess.WaitAnswer(ctx, opts); err != nil {
		return nil, err
	}
	return sess, sess.Ack(ctx)
}

// exchange envia 50 quadros RTP ao servidor e devolve quantos quadros de áudio voltaram.
func (p *pbx) exchange(answer []byte, pt byte) (frames int, nonSilent bool) {
	var port int
	for _, l := range strings.Split(string(answer), "\r\n") {
		if strings.HasPrefix(l, "m=audio ") {
			fmt.Sscanf(l, "m=audio %d", &port)
		}
	}
	dst := &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: port}
	done := make(chan struct{})
	go func() {
		buf := make([]byte, 1500)
		for {
			_ = p.rtp.SetReadDeadline(time.Now().Add(1500 * time.Millisecond))
			n, _, err := p.rtp.ReadFromUDP(buf)
			if err != nil {
				close(done)
				return
			}
			if n == 172 && buf[1]&0x7F == pt {
				frames++
				silence := byte(0xFF)
				if pt == ptPCMA {
					silence = 0xD5
				}
				if buf[20] != silence {
					nonSilent = true
				}
			}
			if frames >= 60 {
				close(done)
				return
			}
		}
	}()
	pkt := make([]byte, 172)
	pkt[0] = 0x80
	pkt[1] = pt
	for i := 0; i < 50; i++ {
		binary.BigEndian.PutUint16(pkt[2:4], uint16(i))
		binary.BigEndian.PutUint32(pkt[4:8], uint32(i*160))
		_, _ = p.rtp.WriteToUDP(pkt, dst)
		time.Sleep(20 * time.Millisecond)
	}
	<-done
	return
}

// Chamada completa: PBX liberado pelo domínio, áudio nos dois sentidos e desligamento pelo PBX.
func TestInboundCallByDomain(t *testing.T) {
	app := &fakeApp{numbers: []Number{{ID: "n1", OrgID: "org1", E164: "+551140001234", AllowedSources: []string{"pbx.cliente.com.br"}}}}
	srv, p := setup(t, app)

	sess, err := p.invite("551140001234", "0 8", sipgo.AnswerOptions{})
	if err != nil {
		t.Fatalf("chamada não atendida: %v", err)
	}
	answer := sess.InviteResponse.Body()
	if !strings.Contains(string(answer), "RTP/AVP 0 101") || !strings.Contains(string(answer), "c=IN IP4 127.0.0.1") {
		t.Fatalf("resposta SDP inesperada:\n%s", answer)
	}
	frames, _ := p.exchange(answer, ptPCMU)
	if frames < 40 {
		t.Fatalf("recebeu só %d quadros de áudio do agente", frames)
	}
	app.mu.Lock()
	got := app.gotPCM
	app.mu.Unlock()
	// 50 quadros de 20 ms a 16 kHz = ~32000 bytes de PCM16
	if got < 20000 {
		t.Fatalf("o agente recebeu só %d bytes de áudio do PBX", got)
	}
	if app.from != "pbx" {
		t.Errorf("origem = %q", app.from)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := sess.Bye(ctx); err != nil {
		t.Fatalf("BYE: %v", err)
	}
	select {
	case <-app.hangup:
	case <-time.After(3 * time.Second):
		t.Fatal("o agente não soube que o PBX desligou")
	}

	// O diagnóstico conta a vida inteira da chamada, e só para a organização dona do número.
	want := []string{"invite_received", "call_answered", "ack_received", "rtp_started", "call_ended"}
	deadline := time.Now().Add(3 * time.Second)
	for {
		kinds := map[string]Event{}
		for _, e := range srv.Events(context.Background(), "org1", nil) {
			kinds[e.Kind] = e
		}
		missing := ""
		for _, k := range want {
			if _, ok := kinds[k]; !ok {
				missing = k
			}
		}
		if missing == "" {
			if end := kinds["call_ended"]; !strings.Contains(end.Detail, "o PBX desligou") || end.Number != "+551140001234" {
				t.Errorf("fim da chamada = %+v", end)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("evento %q não apareceu no diagnóstico: %+v", missing, kinds)
		}
		time.Sleep(50 * time.Millisecond)
	}
	if n := len(srv.Events(context.Background(), "outra-org", nil)); n != 0 {
		t.Errorf("outra organização enxergou %d eventos", n)
	}

	// Número que não existe: aparece só para quem liberou a origem, e uma vez por IP a cada 10 s.
	for i := 0; i < 3; i++ {
		if _, err := p.invite("999", "0", sipgo.AnswerOptions{}); err == nil {
			t.Fatal("número desconhecido deveria ser recusado")
		}
	}
	unknown := 0
	for _, e := range srv.Events(context.Background(), "org1", []string{"pbx.cliente.com.br"}) {
		if e.Kind == "invite_unknown_number" && e.Dialed == "999" && e.Status == 404 {
			unknown++
		}
	}
	if unknown != 1 {
		t.Errorf("número desconhecido apareceu %d vezes no diagnóstico", unknown)
	}
	shown := false
	for _, e := range srv.Events(context.Background(), "org1", []string{"10.1.1.1"}) {
		shown = shown || e.Kind == "invite_unknown_number"
	}
	if !shown {
		t.Error("por padrão o diagnóstico mostra também o que vem de IP não liberado")
	}
	srv.cfg.HideUnlistedEvents = true
	for _, e := range srv.Events(context.Background(), "org1", []string{"10.1.1.1"}) {
		if e.Kind == "invite_unknown_number" {
			t.Error("evento de origem não liberada vazou para a organização")
		}
	}
}

func TestRejectsUnknownSourceAndNumber(t *testing.T) {
	app := &fakeApp{numbers: []Number{
		{ID: "n1", E164: "+551140001234", AllowedSources: []string{"10.9.9.9", "outro.exemplo.com"}},
		{ID: "n2", E164: "+2209"}, // sem origem nem senha: nunca atende
	}}
	srv, p := setup(t, app)
	for dialed, want := range map[string]int{"551140001234": 403, "2209": 403, "999": 404} {
		_, err := p.invite(dialed, "0", sipgo.AnswerOptions{})
		var re *sipgo.ErrDialogResponse
		if e, ok := err.(*sipgo.ErrDialogResponse); ok {
			re = e
		} else if e, ok := err.(sipgo.ErrDialogResponse); ok {
			re = &e
		}
		if re == nil || re.Res.StatusCode != want {
			t.Errorf("%s: esperava %d, veio %v", dialed, want, err)
		}
	}
	if app.tr != nil {
		t.Fatal("nenhuma sessão de agente deveria ter começado")
	}
	if r, ok := srv.LastRejection("n1"); !ok || r.IP != "127.0.0.1" || !strings.HasPrefix(r.Reason, "origem não liberada") {
		t.Errorf("recusa registrada = %+v", r)
	}
}

// Sem IP fixo: usuário e senha (digest), codec A-law, e o agente é quem desliga.
func TestDigestALawAndAgentHangup(t *testing.T) {
	app := &fakeApp{numbers: []Number{{ID: "n1", E164: "+2209", Username: "tronco", Password: "s3nha"}}}
	srv, p := setup(t, app)

	if _, err := p.invite("2209", "8", sipgo.AnswerOptions{Username: "tronco", Password: "errada"}); err == nil {
		t.Fatal("senha errada deveria ser recusada")
	}
	if r, _ := srv.LastRejection("n1"); !strings.HasPrefix(r.Reason, "usuário ou senha incorretos") {
		t.Errorf("recusa registrada = %+v", r)
	}
	sess, err := p.invite("+2209", "8", sipgo.AnswerOptions{Username: "tronco", Password: "s3nha"})
	if err != nil {
		t.Fatalf("chamada com senha correta não atendida: %v", err)
	}
	answer := sess.InviteResponse.Body()
	if !strings.Contains(string(answer), "a=rtpmap:8 PCMA/8000") {
		t.Fatalf("deveria negociar A-law:\n%s", answer)
	}
	if frames, _ := p.exchange(answer, ptPCMA); frames < 40 {
		t.Fatalf("recebeu só %d quadros A-law", frames)
	}
	app.mu.Lock()
	tr := app.tr
	app.mu.Unlock()
	_ = tr.Close("fim")
	select {
	case src := <-p.gotBye:
		// O BYE precisa sair da porta SIP do servidor, senão o firewall do PBX pode descartar.
		if want := fmt.Sprintf("127.0.0.1:%d", srv.Port()); src != want {
			t.Errorf("BYE saiu de %s, esperado %s", src, want)
		}
	case <-time.After(4 * time.Second):
		t.Fatal("o PBX não recebeu o BYE do agente")
	}
}

func TestOfferAndSources(t *testing.T) {
	if _, err := parseOffer([]byte("v=0\r\nc=IN IP4 1.2.3.4\r\nm=audio 4000 RTP/SAVP 0\r\n"), -1); err == nil {
		t.Error("SRTP obrigatório deveria ser recusado")
	}
	if _, err := parseOffer([]byte("v=0\r\nc=IN IP4 1.2.3.4\r\nm=audio 4000 RTP/AVP 18 9\r\n"), -1); err == nil {
		t.Error("oferta sem G.711 deveria ser recusada")
	}
	o, err := parseOffer([]byte("v=0\r\nc=IN IP4 9.9.9.9\r\nm=audio 4000 RTP/AVP 18 8 0 96\r\nc=IN IP4 1.2.3.4\r\na=rtpmap:96 telephone-event/8000\r\na=sendonly\r\nm=video 5000 RTP/AVP 99\r\nc=IN IP4 7.7.7.7\r\n"), -1)
	// Renegociação: o codec em uso (PCMU) é mantido mesmo vindo depois na lista.
	if re, _ := parseOffer([]byte("v=0\r\nc=IN IP4 1.2.3.4\r\nm=audio 4000 RTP/AVP 8 0\r\n"), ptPCMU); re.pt != ptPCMU {
		t.Errorf("renegociação trocou o codec para %d", re.pt)
	}
	if err != nil || o.pt != ptPCMA || o.dtmfPT != 96 || !o.hold || o.addr.String() != "1.2.3.4:4000" {
		t.Errorf("oferta = %+v (%v)", o, err)
	}

	got, err := NormalizeSources([]string{" PBX.Cliente.com.br:5060, 200.1.2.3 ", "sip:10.0.0.0/8\n200.1.2.3"}, false)
	if err != nil || strings.Join(got, "|") != "pbx.cliente.com.br|200.1.2.3|10.0.0.0/8" {
		t.Errorf("origens = %v (%v)", got, err)
	}
	for _, bad := range []string{"0.0.0.0/0", "nao é dominio!", "300.1.1.1/40", "localhost"} {
		if _, err := NormalizeSources([]string{bad}, false); err == nil {
			t.Errorf("%q deveria ser recusado", bad)
		}
	}
	if _, err := NormalizeSources([]string{"0.0.0.0/0"}, true); err != nil {
		t.Errorf("0.0.0.0/0 com senha deveria passar: %v", err)
	}
}

// Tronco em TCP: transferência por REFER e desligamento pelo agente chegam ao PBX.
func TestTCPTransferAndAgentHangup(t *testing.T) {
	app := &fakeApp{numbers: []Number{{ID: "n1", E164: "+551140001234", AllowedSources: []string{"127.0.0.0/8"}}}}
	_, p := setupTransport(t, app, "tcp")

	sess, err := p.invite("+551140001234", "0", sipgo.AnswerOptions{})
	if err != nil {
		t.Fatalf("chamada TCP não atendida: %v", err)
	}
	if frames, _ := p.exchange(sess.InviteResponse.Body(), ptPCMU); frames < 40 {
		t.Fatalf("recebeu só %d quadros", frames)
	}
	app.mu.Lock()
	tr := app.tr
	app.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	err = tr.(runtime.RichTransferTransport).OnTransferRequest(ctx, runtime.TransferRequest{
		Destination: "(11) 8016", SIPHeaders: map[string]string{"X-Motivo": "humano"},
	})
	if err != nil {
		t.Fatalf("transferência: %v", err)
	}
	select {
	case got := <-p.referTo:
		if got != "<sip:118016@localhost?X-Motivo=humano>" {
			t.Errorf("Refer-To = %q", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("o PBX não recebeu o REFER")
	}
	_ = tr.Close("fim")
	select {
	case <-p.gotBye:
	case <-time.After(8 * time.Second):
		t.Fatal("o PBX não recebeu o BYE por TCP")
	}
}

// Softphone: registra com o usuário e a senha do número antes de ligar.
func TestSoftphoneRegister(t *testing.T) {
	app := &fakeApp{numbers: []Number{
		{ID: "n1", OrgID: "org1", E164: "+2209", Username: "victor", Password: "s3nha"},
		{ID: "n2", OrgID: "org1", E164: "+2210", Username: "preso", Password: "s3nha", AllowedSources: []string{"10.9.9.9"}},
	}}
	srv, p := setup(t, app)

	register := func(user, pass string) int {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		req := sip.NewRequest(sip.REGISTER, p.target)
		req.AppendHeader(sip.NewHeader("Contact", "<sip:"+user+"@127.0.0.1>"))
		req.AppendHeader(sip.NewHeader("Expires", "300"))
		res, err := p.dua.Client.Do(ctx, req)
		if err != nil {
			t.Fatalf("REGISTER: %v", err)
		}
		if res.StatusCode != 401 {
			return res.StatusCode
		}
		res, err = p.dua.Client.DoDigestAuth(ctx, req, res, sipgo.DigestAuth{Username: user, Password: pass})
		if err != nil {
			t.Fatalf("REGISTER autenticado: %v", err)
		}
		return res.StatusCode
	}
	if code := register("victor", "s3nha"); code != 200 {
		t.Fatalf("registro correto respondeu %d", code)
	}
	if code := register("victor", "errada"); code != 403 {
		t.Errorf("senha errada respondeu %d", code)
	}
	if code := register("preso", "s3nha"); code != 403 {
		t.Errorf("origem não liberada respondeu %d", code)
	}
	if r, _ := srv.LastRejection("n2"); !strings.Contains(r.Reason, "IP que não está entre os liberados") {
		t.Errorf("recusa do registro = %+v", r)
	}
	if code := register("ninguem", "x"); code != 403 {
		t.Errorf("usuário desconhecido respondeu %d", code)
	}
	// Número liberado só por IP: o aparelho desse IP registra sem senha nenhuma.
	app.numbers = append(app.numbers, Number{ID: "n3", OrgID: "org1", E164: "+2309", AllowedSources: []string{"127.0.0.1"}})
	if code := register("qualquer", ""); code != 200 {
		t.Errorf("registro pelo IP liberado respondeu %d", code)
	}
	ok := false
	for _, e := range srv.Events(context.Background(), "org1", nil) {
		if e.Kind == "register_ok" && e.Number == "+2209" {
			ok = true
		}
	}
	if !ok {
		t.Error("registro aceito não apareceu no diagnóstico")
	}
}

// O PBX fica ouvindo o toque até o agente estar pronto; só então a chamada é atendida.
func TestRingsUntilAgentReady(t *testing.T) {
	app := &fakeApp{ready: make(chan struct{}), numbers: []Number{{ID: "n1", OrgID: "org1", E164: "+2309", AllowedSources: []string{"127.0.0.1"}}}}
	_, p := setup(t, app)
	time.AfterFunc(400*time.Millisecond, func() { close(app.ready) })
	start := time.Now()
	sess, err := p.invite("2309", "0", sipgo.AnswerOptions{})
	if err != nil {
		t.Fatalf("chamada não atendida: %v", err)
	}
	if d := time.Since(start); d < 350*time.Millisecond || d > 2*time.Second {
		t.Errorf("atendeu em %v; devia esperar o agente (~400 ms)", d)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_ = sess.Bye(ctx)
}

// Agente que demora demais: a chamada é atendida mesmo assim quando o limite de toque vence.
func TestAnswersWhenAgentIsSlow(t *testing.T) {
	old := answerWait
	answerWait = 300 * time.Millisecond
	defer func() { answerWait = old }()
	app := &fakeApp{ready: make(chan struct{}), numbers: []Number{{ID: "n1", OrgID: "org1", E164: "+2309", AllowedSources: []string{"127.0.0.1"}}}}
	_, p := setup(t, app)
	start := time.Now()
	sess, err := p.invite("2309", "0", sipgo.AnswerOptions{})
	if err != nil {
		t.Fatalf("chamada não atendida: %v", err)
	}
	if d := time.Since(start); d < 250*time.Millisecond || d > 2*time.Second {
		t.Errorf("atendeu em %v; devia atender no limite (~300 ms)", d)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_ = sess.Bye(ctx)
}

// O PBX desiste enquanto toca: a chamada não é atendida e o agente nunca começa.
func TestCancelWhileRinging(t *testing.T) {
	app := &fakeApp{ready: make(chan struct{}), numbers: []Number{{ID: "n1", OrgID: "org1", E164: "+2309", AllowedSources: []string{"127.0.0.1"}}}}
	srv, p := setup(t, app)
	ctx, cancel := context.WithTimeout(context.Background(), 400*time.Millisecond)
	defer cancel()
	sess, err := p.dua.Invite(ctx, sip.Uri{User: "2309", Host: p.target.Host, Port: p.target.Port}, p.offer("0"))
	if err != nil {
		t.Fatalf("INVITE: %v", err)
	}
	if err := sess.WaitAnswer(ctx, sipgo.AnswerOptions{}); err == nil {
		t.Fatal("a chamada foi atendida antes de o agente ficar pronto")
	}
	deadline := time.Now().Add(3 * time.Second)
	for {
		found, answered := false, false
		for _, e := range srv.Events(context.Background(), "org1", nil) {
			found = found || e.Kind == "call_not_established"
			answered = answered || e.Kind == "call_answered"
		}
		if answered {
			t.Fatal("chamada cancelada apareceu como atendida")
		}
		if found {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("o cancelamento não apareceu no diagnóstico")
		}
		time.Sleep(50 * time.Millisecond)
	}
	app.mu.Lock()
	started := app.tr != nil
	app.mu.Unlock()
	if started {
		t.Error("o agente começou numa chamada cancelada")
	}
}
