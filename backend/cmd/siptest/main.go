// siptest faz uma chamada SIP de verdade para o tronco SIP direto da plataforma, como se fosse o
// PBX de um cliente: OPTIONS, INVITE com G.711, áudio RTP nos dois sentidos e BYE. Serve para
// saber se o SIP do servidor funciona de ponta a ponta, sem depender do PBX do cliente.
//
//	go run ./cmd/siptest -server 31.97.251.104:5060 -number 990001
//
// Com -say, em vez de ficar em silêncio ele "fala" arquivos de áudio em sequência, um a cada vez
// que o agente termina de falar, para testar uma conversa inteira (e medir a latência na gravação):
//
//	go run ./cmd/siptest -number 990001 -seconds 180 -say oi.ulaw,sim.ulaw
//
// O número precisa estar cadastrado como "SIP direto" com o IP público desta máquina liberado
// (ou com usuário e senha, passados em -user e -pass).
package main

import (
	"context"
	"encoding/binary"
	"errors"
	"flag"
	"fmt"
	"net"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/emiago/sipgo"
	"github.com/emiago/sipgo/sip"
)

func step(ok bool, format string, args ...any) {
	mark := "OK   "
	if !ok {
		mark = "FALHA"
	}
	fmt.Printf("[%s] %s\n", mark, fmt.Sprintf(format, args...))
}

func main() {
	server := flag.String("server", "31.97.251.104:5060", "endereço SIP do servidor (host:porta)")
	number := flag.String("number", "", "número ou ramal cadastrado como SIP direto")
	from := flag.String("from", "teste", "identificação de quem liga")
	transport := flag.String("transport", "udp", "udp ou tcp")
	user := flag.String("user", "", "usuário do tronco, se o número exigir")
	pass := flag.String("pass", "", "senha do tronco")
	seconds := flag.Int("seconds", 12, "duração da chamada")
	codec := flag.Int("codec", 0, "0 = PCMU, 8 = PCMA")
	wav := flag.String("wav", "", "arquivo .wav para gravar o que o agente falou")
	register := flag.Bool("register", false, "registrar antes de ligar, como um softphone (exige -user e -pass)")
	say := flag.String("say", "", "arquivos G.711 crus (8 kHz, no codec da chamada), separados por vírgula, falados um por vez depois que o agente termina de falar")
	sayPause := flag.Int("say-pause", 1500, "silêncio do agente, em ms, antes de falar o próximo arquivo de -say")
	referMode := flag.String("refer", "accept", "resposta a um pedido de transferência (REFER): accept (202), reject (603) ou ignore (sem resposta)")
	flag.Parse()
	if *number == "" {
		fmt.Println("informe -number")
		os.Exit(2)
	}
	host, portStr, err := net.SplitHostPort(*server)
	if err != nil {
		host, portStr = *server, "5060"
	}
	port, _ := strconv.Atoi(portStr)
	tp := strings.ToLower(*transport)

	// IP local usado para chegar ao servidor (vai no SDP; atrás de NAT o servidor responde para
	// o endereço real de onde o áudio chega).
	probe, err := net.Dial("udp", net.JoinHostPort(host, portStr))
	if err != nil {
		step(false, "não foi possível resolver %s: %v", host, err)
		os.Exit(1)
	}
	localIP := probe.LocalAddr().(*net.UDPAddr).IP.String()
	probe.Close()

	rtp, err := net.ListenUDP("udp", &net.UDPAddr{})
	if err != nil {
		step(false, "abrir porta de áudio: %v", err)
		os.Exit(1)
	}
	defer rtp.Close()
	sigc, _ := net.ListenUDP("udp", &net.UDPAddr{})
	sipPort := sigc.LocalAddr().(*net.UDPAddr).Port
	sigc.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ua, _ := sipgo.NewUA(sipgo.WithUserAgent("inexx-siptest"))
	defer ua.Close()
	srv, _ := sipgo.NewServer(ua)
	client, _ := sipgo.NewClient(ua, sipgo.WithClientHostname(localIP), sipgo.WithClientPort(sipPort), sipgo.WithClientNAT())
	params := sip.NewParams()
	if tp != "udp" {
		params.Add("transport", tp)
	}
	dua := &sipgo.DialogUA{Client: client, ContactHDR: sip.ContactHeader{
		Address: sip.Uri{Scheme: "sip", User: *from, Host: localIP, Port: sipPort, UriParams: params}}}
	target := sip.Uri{Scheme: "sip", User: *number, Host: host, Port: port, UriParams: params}

	var sess *sipgo.DialogClientSession
	var sessMu sync.Mutex
	remoteBye := make(chan struct{}, 1)
	srv.OnBye(func(req *sip.Request, tx sip.ServerTransaction) {
		sessMu.Lock()
		s := sess
		sessMu.Unlock()
		if s == nil || s.ReadBye(req, tx) != nil {
			_ = tx.Respond(sip.NewResponseFromRequest(req, 200, "OK", nil))
		}
		select {
		case remoteBye <- struct{}{}:
		default:
		}
	})
	// REFER: o servidor pede transferência da chamada (como faz com um PBX de verdade). Responde
	// 202 Accepted, que é o "PBX aceitou"; o resto da transferência (discar o destino) não é simulado.
	srv.OnRefer(func(req *sip.Request, tx sip.ServerTransaction) {
		referTo := ""
		if h := req.GetHeader("Refer-To"); h != nil {
			referTo = h.Value()
		}
		switch *referMode {
		case "reject":
			step(true, "REFER recebido e recusado (603): Refer-To %s", referTo)
			_ = tx.Respond(sip.NewResponseFromRequest(req, 603, "Decline", nil))
		case "ignore":
			step(true, "REFER recebido e deixado sem resposta: Refer-To %s", referTo)
		default:
			step(true, "REFER recebido: Refer-To %s", referTo)
			_ = tx.Respond(sip.NewResponseFromRequest(req, 202, "Accepted", nil))
		}
	})
	go srv.ListenAndServe(ctx, tp, fmt.Sprintf("0.0.0.0:%d", sipPort))
	time.Sleep(300 * time.Millisecond)

	fmt.Printf("Teste SIP -> %s (%s), número %s, a partir de %s\n\n", *server, tp, *number, localIP)

	// 1. OPTIONS: o servidor responde?
	octx, ocancel := context.WithTimeout(ctx, 5*time.Second)
	optTarget := target
	optTarget.User = ""
	res, err := client.Do(octx, sip.NewRequest(sip.OPTIONS, optTarget))
	ocancel()
	if err != nil {
		step(false, "o servidor não respondeu ao OPTIONS em %s/%s: %v", *server, tp, err)
		fmt.Println("\nSem resposta de sinalização: confira o firewall da porta 5060 e se o SIP está ligado.")
		os.Exit(1)
	}
	step(res.StatusCode == 200, "sinalização: OPTIONS respondeu %d %s", res.StatusCode, res.Reason)

	// 1b. REGISTER, como um softphone faz antes de ligar.
	if *register {
		rctx, rcancel := context.WithTimeout(ctx, 8*time.Second)
		reg := sip.NewRequest(sip.REGISTER, optTarget)
		reg.AppendHeader(sip.NewHeader("Contact", fmt.Sprintf("<sip:%s@%s:%d>", *from, localIP, sipPort)))
		reg.AppendHeader(sip.NewHeader("Expires", "300"))
		rres, err := client.Do(rctx, reg)
		if err == nil && rres.StatusCode == 401 {
			rres, err = client.DoDigestAuth(rctx, reg, rres, sipgo.DigestAuth{Username: *user, Password: *pass})
		}
		rcancel()
		if err != nil {
			step(false, "registro sem resposta: %v", err)
			os.Exit(1)
		}
		step(rres.StatusCode == 200, "registro (REGISTER) respondeu %d %s", rres.StatusCode, rres.Reason)
		if rres.StatusCode != 200 {
			fmt.Println("Veja o motivo em Telefonia > Diagnóstico SIP no painel.")
			os.Exit(1)
		}
	}

	// 2. INVITE
	rtpPort := rtp.LocalAddr().(*net.UDPAddr).Port
	name := "PCMU"
	if *codec == 8 {
		name = "PCMA"
	}
	sdp := fmt.Sprintf("v=0\r\no=siptest 1 1 IN IP4 %s\r\ns=-\r\nc=IN IP4 %s\r\nt=0 0\r\nm=audio %d RTP/AVP %d 101\r\na=rtpmap:%d %s/8000\r\na=rtpmap:101 telephone-event/8000\r\na=sendrecv\r\n",
		localIP, localIP, rtpPort, *codec, *codec, name)
	ictx, icancel := context.WithTimeout(ctx, 15*time.Second)
	s, err := dua.Invite(ictx, target, []byte(sdp), sip.NewHeader("Content-Type", "application/sdp"))
	if err == nil {
		err = s.WaitAnswer(ictx, sipgo.AnswerOptions{Username: *user, Password: *pass})
	}
	if err != nil {
		icancel()
		var dr *sipgo.ErrDialogResponse
		var dv sipgo.ErrDialogResponse
		switch {
		case errors.As(err, &dr):
			dv = *dr
			fallthrough
		case errors.As(err, &dv):
			step(false, "chamada recusada: %d %s — %s", dv.Res.StatusCode, dv.Res.Reason, explain(dv.Res.StatusCode))
		default:
			step(false, "chamada sem resposta: %v", err)
		}
		fmt.Println("\nVeja o motivo exato em Telefonia > Diagnóstico SIP no painel.")
		os.Exit(1)
	}
	sessMu.Lock()
	sess = s
	sessMu.Unlock()
	if err := s.Ack(ictx); err != nil {
		icancel()
		step(false, "enviar ACK: %v", err)
		os.Exit(1)
	}
	icancel()
	answer := string(s.InviteResponse.Body())
	var aPort int
	aIP := host
	for _, l := range strings.Split(strings.ReplaceAll(answer, "\r\n", "\n"), "\n") {
		if strings.HasPrefix(l, "m=audio ") {
			fmt.Sscanf(l, "m=audio %d", &aPort)
		}
		if strings.HasPrefix(l, "c=IN IP4 ") {
			aIP = strings.TrimSpace(strings.TrimPrefix(l, "c=IN IP4 "))
		}
	}
	step(true, "chamada atendida (200 OK); áudio do servidor em %s:%d", aIP, aPort)

	// 3. Áudio: envia silêncio (ou as falas de -say) a cada 20 ms e grava o que volta.
	dst := &net.UDPAddr{IP: net.ParseIP(aIP), Port: aPort}
	var frames, voiced, lastVoiceMS atomic.Int64
	callStart := time.Now()
	var sayMu sync.Mutex
	var sayQueue []byte
	var recorded []byte
	var recMu sync.Mutex
	silence := byte(0xFF)
	if *codec == 8 {
		silence = 0xD5
	}
	go func() {
		buf := make([]byte, 1500)
		for {
			n, _, err := rtp.ReadFromUDP(buf)
			if err != nil {
				return
			}
			if n <= 12 || int(buf[1]&0x7F) != *codec {
				continue
			}
			frames.Add(1)
			payload := buf[12:n]
			loud := 0
			for _, b := range payload {
				if b != silence && b != silence^0x80 {
					loud++
				}
			}
			if loud > len(payload)/2 {
				voiced.Add(1)
			}
			if frameIsSpeech(payload, *codec) {
				lastVoiceMS.Store(time.Since(callStart).Milliseconds())
			}
			recMu.Lock()
			recorded = append(recorded, payload...)
			recMu.Unlock()
		}
	}()
	stopSend := make(chan struct{})
	go func() {
		pkt := make([]byte, 172)
		pkt[0] = 0x80
		for i := 12; i < len(pkt); i++ {
			pkt[i] = silence
		}
		t := time.NewTicker(20 * time.Millisecond)
		defer t.Stop()
		for i := 0; ; i++ {
			pkt[1] = byte(*codec)
			sayMu.Lock()
			n := copy(pkt[12:], sayQueue)
			sayQueue = sayQueue[n:]
			sayMu.Unlock()
			for j := 12 + n; j < len(pkt); j++ {
				pkt[j] = silence
			}
			binary.BigEndian.PutUint16(pkt[2:4], uint16(i))
			binary.BigEndian.PutUint32(pkt[4:8], uint32(i*160))
			binary.BigEndian.PutUint32(pkt[8:12], 0x1e77a9e5)
			_, _ = rtp.WriteToUDP(pkt, dst)
			select {
			case <-stopSend:
				return
			case <-t.C:
			}
		}
	}()

	// Com -say: fala cada arquivo depois que o agente falou e ficou em silêncio por -say-pause.
	sayDone := make(chan struct{})
	if *say != "" {
		go func() {
			defer close(sayDone)
			pause := int64(*sayPause)
			waitAgent := func(since int64) {
				deadline := time.Now().Add(25 * time.Second)
				for time.Now().Before(deadline) {
					time.Sleep(50 * time.Millisecond)
					last, now := lastVoiceMS.Load(), time.Since(callStart).Milliseconds()
					if last > since && now-last > pause {
						return
					}
				}
			}
			waitAgent(0)
			for _, path := range strings.Split(*say, ",") {
				data, err := os.ReadFile(strings.TrimSpace(path))
				if err != nil {
					step(false, "ler %s: %v", path, err)
					return
				}
				at := time.Since(callStart)
				sayMu.Lock()
				sayQueue = append(sayQueue, data...)
				sayMu.Unlock()
				dur := time.Duration(len(data)) * time.Second / 8000
				fmt.Printf("        %6.1fs  falando %s (%.1f s)\n", at.Seconds(), path, dur.Seconds())
				time.Sleep(dur)
				waitAgent(time.Since(callStart).Milliseconds())
			}
		}()
	}

	serverHungUp := false
	select {
	case <-remoteBye:
		serverHungUp = true
	case <-sayDone:
	case <-time.After(time.Duration(*seconds) * time.Second):
	}
	close(stopSend)
	f, v := frames.Load(), voiced.Load()
	step(f > 0, "áudio recebido do servidor: %d pacotes (%.1f s)", f, float64(f)*0.02)
	step(v > 10, "voz do agente no áudio: %.1f s com fala", float64(v)*0.02)

	// 4. Encerramento
	if serverHungUp {
		step(true, "o servidor encerrou a chamada (BYE recebido)")
	} else {
		bctx, bcancel := context.WithTimeout(ctx, 5*time.Second)
		err := s.Bye(bctx)
		bcancel()
		step(err == nil, "encerramento: BYE enviado e confirmado%s", errSuffix(err))
	}
	if *wav != "" {
		recMu.Lock()
		err := writeWAV(*wav, recorded, *codec)
		recMu.Unlock()
		step(err == nil, "gravação do que o agente falou: %s%s", *wav, errSuffix(err))
	}

	fmt.Println()
	switch {
	case f == 0:
		fmt.Println("RESULTADO: a sinalização funciona, mas NENHUM áudio chegou. Confira as portas UDP de áudio (20000-20199) no firewall do servidor.")
		os.Exit(1)
	case v <= 10:
		fmt.Println("RESULTADO: sinalização e áudio funcionam, mas o agente não falou. Veja a conversa no painel (erro do modelo ou agente sem saudação).")
		os.Exit(1)
	default:
		fmt.Println("RESULTADO: o SIP direto funciona de ponta a ponta (sinalização, áudio nos dois sentidos e agente falando).")
	}
}

// frameIsSpeech diz se um quadro G.711 tem fala (e não silêncio ou ruído baixo): mais de um quarto
// das amostras acima de ~100 em amplitude linear.
func frameIsSpeech(payload []byte, codec int) bool {
	loud := 0
	for _, b := range payload {
		var seg byte
		if codec == 8 {
			seg = ((b ^ 0x55) >> 4) & 7 // A-law
		} else {
			seg = (^b >> 4) & 7 // μ-law
		}
		if seg >= 2 {
			loud++
		}
	}
	return loud > len(payload)/4
}

func errSuffix(err error) string {
	if err == nil {
		return ""
	}
	return " — " + err.Error()
}

func explain(code int) string {
	switch code {
	case 401, 407:
		return "o número exige usuário e senha (-user e -pass)"
	case 403:
		return "origem não liberada ou senha incorreta; o IP público desta máquina precisa estar no número"
	case 404:
		return "número não cadastrado como SIP direto, ou inativo"
	case 480:
		return "número sem agente, agente inativo ou sem versão publicada"
	case 486:
		return "limite de chamadas simultâneas do agente"
	case 488:
		return "codec não aceito"
	}
	return "veja o diagnóstico no painel"
}

// writeWAV grava o áudio G.711 recebido num .wav que qualquer player abre.
func writeWAV(path string, data []byte, codec int) error {
	format := uint16(7) // μ-law
	if codec == 8 {
		format = 6 // A-law
	}
	h := make([]byte, 0, 58)
	le16 := func(v uint16) { h = binary.LittleEndian.AppendUint16(h, v) }
	le32 := func(v uint32) { h = binary.LittleEndian.AppendUint32(h, v) }
	h = append(h, "RIFF"...)
	le32(uint32(50 + len(data)))
	h = append(h, "WAVEfmt "...)
	le32(18)
	le16(format)
	le16(1)
	le32(8000)
	le32(8000)
	le16(1)
	le16(8)
	le16(0)
	h = append(h, "fact"...)
	le32(4)
	le32(uint32(len(data)))
	h = append(h, "data"...)
	le32(uint32(len(data)))
	return os.WriteFile(path, append(h, data...), 0o644)
}
