package api

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"voiceagent/internal/auth"
	"voiceagent/internal/ids"
	"voiceagent/internal/runtime"
)

func (e *liveEnv) elDial(t *testing.T, convID string, hdr map[string]string) (*websocket.Conn, *http.Response, error) {
	t.Helper()
	h := http.Header{}
	for k, v := range hdr {
		h.Set(k, v)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	t.Cleanup(cancel)
	c, resp, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(e.ts.URL, "http")+"/v1/convai/conversations/"+convID+"/monitor",
		&websocket.DialOptions{HTTPHeader: h})
	if c != nil {
		t.Cleanup(func() { c.CloseNow() })
	}
	return c, resp, err
}

func (e *liveEnv) elWatch(t *testing.T, token string) *websocket.Conn {
	t.Helper()
	c, _, err := e.elDial(t, ids.Encode(ids.Conversation, e.convA), e.xi(token))
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	return c
}

func elReadWithin(t *testing.T, c *websocket.Conn, d time.Duration) map[string]any {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), d)
	defer cancel()
	typ, data, err := c.Read(ctx)
	if err != nil {
		t.Fatalf("lendo quadro: %v", err)
	}
	if typ != websocket.MessageText {
		t.Fatal("quadro não é texto")
	}
	var m map[string]any
	if err := json.Unmarshal(data, &m); err != nil {
		t.Fatal(err)
	}
	return m
}

func elRead(t *testing.T, c *websocket.Conn) map[string]any { return elReadWithin(t, c, 5*time.Second) }

// elReadUntilHistory lê o histórico e devolve os quadros anteriores a history_complete.
func elReadUntilHistory(t *testing.T, c *websocket.Conn) []map[string]any {
	t.Helper()
	var out []map[string]any
	for i := 0; i < 50; i++ {
		f := elRead(t, c)
		if f["type"] == "history_complete" {
			if len(f) != 1 {
				t.Fatalf("history_complete deve ser só o tipo: %v", f)
			}
			return out
		}
		out = append(out, f)
	}
	t.Fatal("history_complete não veio")
	return nil
}

func elSend(t *testing.T, c *websocket.Conn, s string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := c.Write(ctx, websocket.MessageText, []byte(s)); err != nil {
		t.Fatal(err)
	}
}

func elExpectClose(t *testing.T, c *websocket.Conn, want websocket.StatusCode) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, _, err := c.Read(ctx)
	if websocket.CloseStatus(err) != want {
		t.Fatalf("esperava fechamento %d, veio %v", want, err)
	}
}

func elExpectError(t *testing.T, c *websocket.Conn, contains ...string) map[string]any {
	t.Helper()
	f := elRead(t, c)
	if f["type"] != "error" || f["error"] == nil || f["error"] != f["message"] || f["event_id"] == nil || f["timestamp_unix"] == nil {
		t.Fatalf("esperava evento de erro: %v", f)
	}
	for _, s := range contains {
		if !strings.Contains(f["error"].(string), s) {
			t.Fatalf("erro %q sem %q", f["error"], s)
		}
	}
	return f
}

// elDrainToClose lê até o servidor fechar o socket e confere o código.
func elDrainToClose(t *testing.T, c *websocket.Conn, want websocket.StatusCode) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	for {
		if _, _, err := c.Read(ctx); err != nil {
			if websocket.CloseStatus(err) != want {
				t.Fatalf("esperava fechamento %d, veio %v", want, err)
			}
			return
		}
	}
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("tempo esgotado: %s", what)
}

func TestELMonitorRejections(t *testing.T) {
	e := newLiveEnv(t)
	convA := ids.Encode(ids.Conversation, e.convA)
	f := e.elFixture(t)

	for name, hdr := range map[string]map[string]string{"sem chave": nil, "chave ruim": e.xi("x"), "só cookie": {"Cookie": auth.CookieName + "=" + e.cookieA}} {
		c, resp, err := e.elDial(t, convA, hdr)
		if err == nil || c != nil || resp == nil || resp.StatusCode != 401 {
			t.Fatalf("%s: %v %v", name, err, resp)
		}
		var body map[string]any
		_ = json.NewDecoder(resp.Body).Decode(&body)
		if d, _ := body["detail"].(map[string]any); d["status"] != "invalid_api_key" {
			t.Fatalf("%s: corpo %v", name, body)
		}
	}
	// Não está ao vivo: 404 antes do upgrade (inexistente, outra organização, só no banco, lixo).
	for name, id := range map[string]string{
		"inexistente": ids.Encode(ids.Conversation, newUUID()), "outra org": ids.Encode(ids.Conversation, e.convB),
		"só no banco": ids.Encode(ids.Conversation, f.done.ID), "lixo": "conv_lixo",
	} {
		c, resp, err := e.elDial(t, id, e.xi(e.tokenA))
		if err == nil || c != nil || resp == nil || resp.StatusCode != 404 {
			t.Fatalf("%s: %v %v", name, err, resp)
		}
		var body map[string]any
		_ = json.NewDecoder(resp.Body).Decode(&body)
		if d, _ := body["detail"].(map[string]any); d["status"] != "conversation_not_found" {
			t.Fatalf("%s: corpo %v", name, body)
		}
	}
	// Sem a origem: o Origin de outro site não importa, pois não há cookie.
	if _, _, err := e.elDial(t, convA, map[string]string{"xi-api-key": e.tokenA, "Origin": "https://qualquer.example"}); err != nil {
		t.Fatalf("token com origem estranha: %v", err)
	}
	// Bearer também vale.
	if _, _, err := e.elDial(t, convA, map[string]string{"Authorization": "Bearer " + e.tokenA}); err != nil {
		t.Fatalf("Bearer: %v", err)
	}
}

func TestELMonitorTooManyMonitors(t *testing.T) {
	e := newLiveEnv(t)
	convA := ids.Encode(ids.Conversation, e.convA)
	for i := 0; i < 10; i++ { // um já foi aberto por quem testa Bearer? não: aqui são só estes
		if _, _, err := e.elDial(t, convA, e.xi(e.tokenA)); err != nil {
			t.Fatalf("monitor %d: %v", i, err)
		}
	}
	_, resp, err := e.elDial(t, convA, e.xi(e.tokenA))
	if err == nil || resp == nil || resp.StatusCode != 429 {
		t.Fatalf("11º monitor: %v %v", err, resp)
	}
	var body map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&body)
	if d, _ := body["detail"].(map[string]any); d["status"] != "too_many_monitors" {
		t.Fatalf("corpo %v", body)
	}
}

func TestELMonitorHistoryThenLiveThenEnd(t *testing.T) {
	e := newLiveEnv(t)
	hub := e.rt.Live()
	hub.Publish(e.convA, "call_setup", map[string]any{})
	hub.Publish(e.convA, "caller_transcript", map[string]string{"text": "oi"})
	hub.Publish(e.convA, "agent_transcript", map[string]string{"text": "Olá"})
	hub.Publish(e.convA, "tool_call", map[string]any{"id": "t1", "name": "buscar", "args": map[string]any{}})
	hub.Publish(e.convA, "tool_result", map[string]any{"name": "buscar", "status": "success", "duration_ms": 250})
	hub.Publish(e.convA, "agent_transcript", map[string]string{"text": "Pronto"}) // bloco ainda aberto ao conectar

	c := e.elWatch(t, e.tokenA)
	hist := elReadUntilHistory(t, c)
	types := []string{}
	for _, f := range hist {
		types = append(types, f["type"].(string))
	}
	if strings.Join(types, ",") != "user_transcript,agent_response,agent_tool_response" {
		t.Fatalf("histórico: %v", hist)
	}
	u := hist[0]["user_transcription_event"].(map[string]any)
	a := hist[1]["agent_response_event"].(map[string]any)
	tr := hist[2]["agent_tool_response"].(map[string]any)
	if u["user_transcript"] != "oi" || u["event_id"] != float64(2) || hist[0]["event_id"] != float64(2) || hist[0]["timestamp_unix"] == nil ||
		a["agent_response"] != "Olá" || a["response_id"] != "resp_3" || a["event_id"] != float64(3) ||
		tr["tool_name"] != "buscar" || tr["tool_call_id"] != "t1" || tr["status"] != "success" || tr["is_error"] != false || tr["execution_time_ms"] != float64(250) {
		t.Fatalf("histórico traduzido: %v", hist)
	}

	// O bloco que estava aberto sai uma vez, depois do silêncio, com o id do seu primeiro fragmento.
	hub.Publish(e.convA, "agent_transcript", map[string]string{"text": " a gente resolve"})
	start := time.Now()
	f := elRead(t, c)
	if f["type"] != "agent_response" || f["agent_response_event"].(map[string]any)["agent_response"] != "Pronto a gente resolve" ||
		f["agent_response_event"].(map[string]any)["response_id"] != "resp_6" || time.Since(start) < 900*time.Millisecond {
		t.Fatalf("bloco ao vivo (%v): %v", time.Since(start), f)
	}

	// Quem reconecta recebe os mesmos blocos com os mesmos ids.
	c2 := e.elWatch(t, e.tokenA)
	again := elReadUntilHistory(t, c2)
	if len(again) != 4 || again[3]["agent_response_event"].(map[string]any)["response_id"] != "resp_6" ||
		again[1]["agent_response_event"].(map[string]any)["response_id"] != "resp_3" {
		t.Fatalf("reconexão: %v", again)
	}

	hub.Publish(e.convA, "interruption", map[string]any{})
	if f := elRead(t, c); f["type"] != "interruption" || f["interruption_event"].(map[string]any)["event_id"] != float64(8) {
		t.Fatalf("interrupção: %v", f)
	}
	hub.Publish(e.convA, "monitor_command", map[string]any{"command": "transfer_to_number", "status": "accepted",
		"actor": map[string]any{"type": "user", "name": "Ana"}, "parameters": map[string]any{"destination": "+5511911112222", "label": "financeiro"}})
	if f := elRead(t, c); f["type"] != "monitoring_system_event" || f["text"] != "Transferida pelo operador Ana para +5511911112222 (financeiro)" {
		t.Fatalf("monitor_command: %v", f)
	}
	hub.Publish(e.convA, "agent_transcript", map[string]string{"text": "Tchau"})
	hub.End(e.convA, "completed", "caller_hangup")
	// O bloco aberto fecha e depois vem o aviso de fim; o socket fecha com 1000.
	if f := elRead(t, c); f["type"] != "agent_response" || f["agent_response_event"].(map[string]any)["agent_response"] != "Tchau" {
		t.Fatalf("último bloco: %v", f)
	}
	if f := elRead(t, c); f["type"] != "monitoring_system_event" || f["text"] != "Chamada encerrada: Cliente desligou" {
		t.Fatalf("fim: %v", f)
	}
	elExpectClose(t, c, websocket.StatusNormalClosure)
	elDrainToClose(t, c2, websocket.StatusNormalClosure)
}

func TestELMonitorNeverShowsTakeoverSwitches(t *testing.T) {
	e := newLiveEnv(t)
	c := e.elWatch(t, e.tokenA)
	elReadUntilHistory(t, c)
	e.rt.Live().Publish(e.convA, "monitor_command", map[string]any{"command": "end_call", "status": "accepted",
		"actor": map[string]any{"type": "token", "name": "Takeover humano ativado"}})
	f := elRead(t, c)
	if txt := f["text"].(string); strings.Contains(txt, "Takeover humano ativado") || strings.Contains(txt, "Takeover humano encerrado") {
		t.Fatalf("a frase de takeover não pode sair: %q", txt)
	}
}

// armEnding liga a chamada a ganchos que de fato a encerram, como a sessão real faz com end_call.
func (e *liveEnv) armEnding(t *testing.T) *commandCall {
	t.Helper()
	cc := &commandCall{}
	hub := e.rt.Live()
	ctl := runtime.NewLiveControl(func(a runtime.LiveActor) error {
		cc.lastActor.Store(a)
		cc.ended.Add(1)
		hub.Publish(e.convA, "monitor_command", map[string]any{"command": "end_call", "status": "accepted", "actor": map[string]any{"type": a.Type, "name": a.Name}})
		hub.Publish(e.convA, "ended", map[string]any{"status": "completed", "reason": "operator_ended"})
		hub.End(e.convA, "completed", "operator_ended")
		return nil
	})
	hub.AttachControl(e.convA, ctl, runtime.LiveCapabilities{EndCall: true, TransferTargets: []runtime.LiveTransferTarget{
		{RuleIndex: 0, Label: "financeiro", Destination: "+5511911112222"},
	}})
	return cc
}

func TestELMonitorEndCallOverSocket(t *testing.T) {
	e := newLiveEnv(t)
	cc := e.armEnding(t)
	c := e.elWatch(t, e.tokenRW)
	watcher := e.elWatch(t, e.tokenA) // outro monitor também vê o resultado
	elReadUntilHistory(t, c)
	elReadUntilHistory(t, watcher)

	elSend(t, c, `{"command_type":"end_call"}`)
	for _, sock := range []*websocket.Conn{c, watcher} {
		if f := elRead(t, sock); f["type"] != "monitoring_system_event" || f["text"] != "Chamada encerrada por token de API automacao" {
			t.Fatalf("comando: %v", f)
		}
		if f := elRead(t, sock); f["type"] != "monitoring_system_event" || f["text"] != "Chamada encerrada: Encerrada pelo operador" {
			t.Fatalf("fim: %v", f)
		}
		elExpectClose(t, sock, websocket.StatusNormalClosure)
	}
	if a, _ := cc.lastActor.Load().(runtime.LiveActor); a.Type != "token" || a.Name != "automacao" || cc.ended.Load() != 1 {
		t.Fatalf("ator: %+v, encerramentos %d", a, cc.ended.Load())
	}
}

func TestELMonitorTransferByNumber(t *testing.T) {
	e := newLiveEnv(t)
	cc := e.armCall(t) // destino +5511911112222 (financeiro)
	c := e.elWatch(t, e.tokenRW)
	elReadUntilHistory(t, c)

	// Mesmo número escrito de outro jeito: casa, e a transferência chega ao transporte.
	elSend(t, c, `{"command_type":"transfer_to_number","parameters":{"phone_number":" +55 (11) 91111-2222 "}}`)
	waitFor(t, "transferência recebida", func() bool { return cc.transfers.Load() == 1 })
	if a, _ := cc.lastActor.Load().(runtime.LiveActor); a.Type != "token" || a.Name != "automacao" {
		t.Fatalf("ator: %+v", a)
	}
	// Sucesso não tem resposta privada: o próximo quadro lido é o erro do comando seguinte.

	// Número que não é um destino do agente: erro que lista os permitidos; nada é transferido.
	elSend(t, c, `{"command_type":"transfer_to_number","parameters":{"phone_number":"+5511900000000"}}`)
	elExpectError(t, c, "+5511900000000", "não é um dos destinos de transferência configurados", "+5511911112222 (financeiro)")
	if cc.transfers.Load() != 1 {
		t.Fatalf("transferência indevida: %d", cc.transfers.Load())
	}
	if calls := e.rt.Live().List(e.orgA.ID); len(calls) != 1 || calls[0].ConversationID != e.convA {
		t.Fatalf("a chamada deveria continuar: %v", calls)
	}
	// Parâmetro ausente ou do tipo errado.
	for _, body := range []string{
		`{"command_type":"transfer_to_number"}`, `{"command_type":"transfer_to_number","parameters":{}}`,
		`{"command_type":"transfer_to_number","parameters":{"phone_number":5511911112222}}`,
		`{"command_type":"transfer_to_number","parameters":{"phone_number":"  "}}`,
	} {
		elSend(t, c, body)
		elExpectError(t, c, "phone_number")
	}
	// O PBX recusou: o motivo volta como erro, e a chamada segue.
	cc.transferErr.Store(errString("o PBX recusou a transferência: 603 Decline"))
	elSend(t, c, `{"command_type":"transfer_to_number","parameters":{"phone_number":"+5511911112222"}}`)
	elExpectError(t, c, "603 Decline")
}

type errString string

func (e errString) Error() string { return string(e) }

func TestELMonitorTransferSipURIMatchesCaseInsensitively(t *testing.T) {
	e := newLiveEnv(t)
	cc := &commandCall{}
	ctl := runtime.NewLiveControl(func(runtime.LiveActor) error { return nil })
	e.rt.Live().AttachControl(e.convA, ctl, runtime.LiveCapabilities{EndCall: true, TransferTargets: []runtime.LiveTransferTarget{
		{RuleIndex: 3, Label: "ramal", Destination: "sip:Ramal2000@pbx.example.com"},
	}})
	go func() {
		for tc := range ctl.Transfers() {
			if tc.Claim() {
				if tc.RuleIndex == 3 {
					cc.transfers.Add(1)
				}
				tc.Reply(runtime.LiveCommandResult{Destination: "x"}, nil)
			}
		}
	}()
	c := e.elWatch(t, e.tokenRW)
	elReadUntilHistory(t, c)
	elSend(t, c, `{"command_type":"transfer_to_number","parameters":{"phone_number":"  SIP:ramal2000@PBX.example.com "}}`)
	waitFor(t, "transferência SIP recebida", func() bool { return cc.transfers.Load() == 1 })
}

func TestELMonitorCommandRefusals(t *testing.T) {
	e := newLiveEnv(t)
	// Chamada ativa, mas a sessão ainda não aceita comandos (sem gancho): nada pode ser transferido nem encerrado.
	c := e.elWatch(t, e.tokenRW)
	elReadUntilHistory(t, c)
	elSend(t, c, `{"command_type":"transfer_to_number","parameters":{"phone_number":"+5511911112222"}}`)
	elExpectError(t, c, "não pode ser transferida")
	elSend(t, c, `{"command_type":"end_call"}`)
	elExpectError(t, c, "ainda está iniciando")

	// Comandos que a plataforma ainda não tem, e lixo.
	elSend(t, c, `{"command_type":"contextual_update","parameters":{"contextual_update":"oi"}}`)
	elExpectError(t, c, "contextual_update", "ainda não está disponível")
	for _, cmd := range []string{"enable_human_takeover", "send_human_message", "disable_human_takeover"} {
		elSend(t, c, `{"command_type":"`+cmd+`","parameters":{"text":"oi"}}`)
		elExpectError(t, c, cmd, "ainda não está disponível nesta plataforma")
	}
	for _, body := range []string{`{"command_type":"explodir"}`, `não é json`, `{}`, `[]`, `{"command_type":""}`, `{"command_type":7}`} {
		elSend(t, c, body)
		elExpectError(t, c)
	}
	// Quadro binário.
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := c.Write(ctx, websocket.MessageBinary, []byte{1, 2}); err != nil {
		t.Fatal(err)
	}
	elExpectError(t, c, "texto")
	// O socket continua útil depois de tantos erros.
	e.rt.Live().Publish(e.convA, "interruption", map[string]any{})
	if f := elRead(t, c); f["type"] != "interruption" {
		t.Fatalf("depois dos erros: %v", f)
	}
}

func TestELMonitorReadOnlyTokenWatchesButCannotCommand(t *testing.T) {
	e := newLiveEnv(t)
	cc := e.armCall(t)
	c := e.elWatch(t, e.tokenA) // somente leitura
	elReadUntilHistory(t, c)
	e.rt.Live().Publish(e.convA, "interruption", map[string]any{})
	if f := elRead(t, c); f["type"] != "interruption" {
		t.Fatalf("assistir é permitido: %v", f)
	}
	for _, body := range []string{
		`{"command_type":"end_call"}`, `{"command_type":"transfer_to_number","parameters":{"phone_number":"+5511911112222"}}`,
		`{"command_type":"contextual_update","parameters":{"contextual_update":"x"}}`,
	} {
		elSend(t, c, body)
		elExpectError(t, c, "este token é somente leitura")
	}
	time.Sleep(100 * time.Millisecond)
	if cc.ended.Load() != 0 || cc.transfers.Load() != 0 {
		t.Fatalf("token de leitura executou algo: %d %d", cc.ended.Load(), cc.transfers.Load())
	}
}

// Uma transferência demora; os eventos da chamada não podem esperar por ela no mesmo socket, e
// fechar o socket no meio do comando não deixa nada preso.
func TestELMonitorSlowTransferDoesNotStallEvents(t *testing.T) {
	e := newLiveEnv(t)
	release := make(chan struct{})
	ctl := runtime.NewLiveControl(func(runtime.LiveActor) error { return nil })
	e.rt.Live().AttachControl(e.convA, ctl, runtime.LiveCapabilities{EndCall: true, TransferTargets: []runtime.LiveTransferTarget{
		{RuleIndex: 0, Label: "financeiro", Destination: "+5511911112222"},
	}})
	replied := make(chan struct{})
	go func() {
		for tc := range ctl.Transfers() {
			if tc.Claim() {
				<-release
				tc.Reply(runtime.LiveCommandResult{Destination: "+5511911112222"}, nil)
				close(replied)
			}
		}
	}()
	c := e.elWatch(t, e.tokenRW)
	elReadUntilHistory(t, c)
	elSend(t, c, `{"command_type":"transfer_to_number","parameters":{"phone_number":"+5511911112222"}}`)
	time.Sleep(100 * time.Millisecond) // a transferência está parada no transporte
	e.rt.Live().Publish(e.convA, "interruption", map[string]any{})
	if f := elRead(t, c); f["type"] != "interruption" {
		t.Fatalf("o evento esperou pelo comando: %v", f)
	}
	// Fechar o socket com o comando em andamento: o monitor sai da chamada.
	c.Close(websocket.StatusNormalClosure, "")
	waitFor(t, "monitor saiu", func() bool { return e.rt.Live().List(e.orgA.ID)[0].Monitors == 0 })
	close(release)
	select {
	case <-replied:
	case <-time.After(5 * time.Second):
		t.Fatal("o transporte nunca terminou")
	}
}

func TestELMonitorTokenRevokedMidSocketStopsCommands(t *testing.T) {
	e := newLiveEnv(t)
	cc := e.armCall(t)
	c := e.elWatch(t, e.tokenRW)
	elReadUntilHistory(t, c)
	e.revoked.Store(true) // o token deixa de existir depois de o socket abrir
	elSend(t, c, `{"command_type":"end_call"}`)
	elExpectError(t, c, "inválido ou revogado")
	if cc.ended.Load() != 0 {
		t.Fatal("token revogado encerrou a chamada")
	}
}
