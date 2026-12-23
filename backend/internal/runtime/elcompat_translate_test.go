package runtime

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"
	"voiceagent/internal/store"
)

var elT0 = time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)

type elEv struct {
	ms   int64 // deslocamento em ms desde elT0
	typ  string
	data map[string]any
}

func elEvents(in []elEv) []LiveEvent {
	out := make([]LiveEvent, len(in))
	for i, e := range in {
		raw, _ := json.Marshal(e.data)
		out[i] = LiveEvent{Seq: int64(i + 1), Type: e.typ, Payload: raw, CreatedAt: elT0.Add(time.Duration(e.ms) * time.Millisecond)}
	}
	return out
}

func tx(ms int64, typ, text string) elEv { return elEv{ms, typ, map[string]any{"text": text}} }

// elLive simula a transmissão ao vivo: o temporizador do WebSocket dispara no NextFlush, antes do
// evento seguinte, e no fim a chamada fica parada até o silêncio fechar o último bloco.
func elLive(evs []LiveEvent) []ELFrame {
	tr := NewELTranslator()
	var out []ELFrame
	for _, ev := range evs {
		if at, ok := tr.NextFlush(); ok && !at.After(ev.CreatedAt) {
			out = append(out, tr.Tick(at)...)
		}
		out = append(out, tr.Push(ev)...)
	}
	return append(out, tr.Tick(evs[len(evs)-1].CreatedAt.Add(time.Hour))...)
}

// elReplay é o histórico enviado a quem conecta com a chamada já em andamento.
func elReplay(evs []LiveEvent) []ELFrame {
	tr := NewELTranslator()
	var out []ELFrame
	for _, ev := range evs {
		out = append(out, tr.Push(ev)...)
	}
	return append(out, tr.Tick(evs[len(evs)-1].CreatedAt.Add(time.Hour))...)
}

func elJSON(t *testing.T, frames []ELFrame) string {
	t.Helper()
	b, err := json.Marshal(frames)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func elTypes(frames []ELFrame) []string {
	var out []string
	for _, f := range frames {
		out = append(out, f["type"].(string))
	}
	return out
}

func TestELFragmentsJoinIntoOneBlock(t *testing.T) {
	evs := elEvents([]elEv{
		tx(0, "agent_transcript", "Olá, tudo"),
		tx(100, "agent_transcript", " bem"),
		tx(200, "agent_transcript", "?"),
	})
	tr := NewELTranslator()
	for _, ev := range evs {
		if got := tr.Push(ev); len(got) != 0 {
			t.Fatalf("fragmento não pode sair antes de o bloco fechar: %v", got)
		}
	}
	// Antes do silêncio não fecha; passado o silêncio, um evento só, com o id do primeiro fragmento.
	if got := tr.Tick(elT0.Add(200*time.Millisecond + elIdleFlush - time.Millisecond)); len(got) != 0 {
		t.Fatalf("fechou cedo: %v", got)
	}
	got := tr.Tick(elT0.Add(200*time.Millisecond + elIdleFlush))
	if len(got) != 1 || got[0]["type"] != "agent_response" || got[0]["event_id"] != int64(1) {
		t.Fatalf("bloco: %v", got)
	}
	ev := got[0]["agent_response_event"].(map[string]any)
	if ev["agent_response"] != "Olá, tudo bem?" || ev["response_id"] != "resp_1" || ev["event_id"] != int64(1) {
		t.Fatalf("agent_response_event: %v", ev)
	}
	if got[0]["timestamp_unix"] != float64(elT0.UnixMilli())/1000 {
		t.Fatalf("timestamp_unix: %v", got[0]["timestamp_unix"])
	}
	if _, ok := tr.NextFlush(); ok {
		t.Fatal("não há mais bloco aberto")
	}
}

func TestELSubwordFragmentsUsePanelSpacingRule(t *testing.T) {
	evs := elEvents([]elEv{
		tx(0, "caller_transcript", "gentile"),
		tx(50, "caller_transcript", "za"),
		tx(100, "caller_transcript", "e"),
		tx(150, "caller_transcript", "falar"),
	})
	got := elReplay(evs)
	if len(got) != 1 {
		t.Fatalf("blocos: %v", elJSON(t, got))
	}
	u := got[0]["user_transcription_event"].(map[string]any)
	if u["user_transcript"] != "gentileza e falar" || got[0]["type"] != "user_transcript" {
		t.Fatalf("texto: %v", u)
	}
}

func TestELSpeakerChangeAndBoundariesFlush(t *testing.T) {
	for _, boundary := range []string{"tool_call", "tool_result", "usage", "interruption", "monitor_command", "transfer_to_agent", "ended", "turn_complete", "procedure_activated"} {
		evs := elEvents([]elEv{
			tx(0, "agent_transcript", "um"),
			tx(100, "agent_transcript", "dois"),
			{200, boundary, map[string]any{"name": "x", "status": "success", "reason": "caller_hangup", "actor": map[string]any{"type": "user", "name": "Ana"}, "command": "end_call", "status2": "ok"}},
			tx(300, "agent_transcript", "três"),
		})
		tr := NewELTranslator()
		var out []ELFrame
		for _, ev := range evs[:3] {
			out = append(out, tr.Push(ev)...)
		}
		if len(out) == 0 || out[0]["type"] != "agent_response" ||
			out[0]["agent_response_event"].(map[string]any)["agent_response"] != "um dois" {
			t.Fatalf("%s não fechou o bloco: %s", boundary, elJSON(t, out))
		}
		if _, open := tr.NextFlush(); open {
			t.Fatalf("%s: bloco ainda aberto", boundary)
		}
		// A fala seguinte é outro bloco, com o id do seu primeiro fragmento.
		tr.Push(evs[3])
		out = tr.Tick(evs[3].CreatedAt.Add(time.Hour))
		if len(out) != 1 || out[0]["event_id"] != int64(4) {
			t.Fatalf("%s: segundo bloco: %s", boundary, elJSON(t, out))
		}
	}

	// Outro falante fecha o bloco do anterior.
	evs := elEvents([]elEv{tx(0, "agent_transcript", "Posso ajudar?"), tx(300, "caller_transcript", "Quero o saldo.")})
	tr := NewELTranslator()
	tr.Push(evs[0])
	out := tr.Push(evs[1])
	if len(out) != 1 || out[0]["type"] != "agent_response" {
		t.Fatalf("troca de falante: %v", out)
	}
	out = tr.Tick(evs[1].CreatedAt.Add(time.Second * 2))
	if len(out) != 1 || out[0]["type"] != "user_transcript" || out[0]["event_id"] != int64(2) {
		t.Fatalf("segundo falante: %v", out)
	}
}

func TestELIdleGapSplitsSameSpeakerByCreatedAt(t *testing.T) {
	evs := elEvents([]elEv{
		tx(0, "agent_transcript", "Um"),
		tx(1199, "agent_transcript", "dois"), // menos de 1,2 s: mesmo bloco
		tx(1199+1200, "agent_transcript", "segunda"),
	})
	got := elReplay(evs)
	if len(got) != 2 {
		t.Fatalf("blocos: %s", elJSON(t, got))
	}
	a := got[0]["agent_response_event"].(map[string]any)
	b := got[1]["agent_response_event"].(map[string]any)
	if a["agent_response"] != "Um dois" || a["response_id"] != "resp_1" || b["agent_response"] != "segunda" || b["response_id"] != "resp_3" {
		t.Fatalf("blocos: %v %v", a, b)
	}
}

func TestELHistoryReplayEqualsLiveStream(t *testing.T) {
	evs := elEvents([]elEv{
		{0, "call_setup", map[string]any{}},
		tx(10, "agent_transcript", "Bom dia"),
		tx(60, "agent_transcript", ", aqui é a Ana"),
		tx(2000, "caller_transcript", "oi"), // 1,94 s depois: o bloco do agente fechou por silêncio
		tx(2100, "caller_transcript", "tudo bem"),
		{2300, "usage", map[string]any{"total": 10}},
		tx(2400, "agent_transcript", "Vou consultar"),
		{2500, "tool_call", map[string]any{"id": "t1", "name": "consulta", "args": map[string]any{"a": 1}}},
		{2900, "tool_result", map[string]any{"name": "consulta", "status": "success", "duration_ms": 400}},
		tx(3000, "agent_transcript", "Pronto"),
		tx(3100, "agent_transcript", "!"),
		{3200, "interruption", map[string]any{}},
		tx(6000, "caller_transcript", "obrigado"),
		{6100, "ended", map[string]any{"status": "completed", "reason": "caller_hangup"}},
	})
	live, replay := elLive(evs), elReplay(evs)
	if !reflect.DeepEqual(live, replay) {
		t.Fatalf("histórico difere da transmissão:\nao vivo: %s\nhistórico: %s", elJSON(t, live), elJSON(t, replay))
	}
	want := []string{"agent_response", "user_transcript", "agent_response", "agent_tool_response", "agent_response", "interruption", "user_transcript", "monitoring_system_event"}
	if got := elTypes(live); !reflect.DeepEqual(got, want) {
		t.Fatalf("tipos: %v\n%s", got, elJSON(t, live))
	}
	if id := live[2]["agent_response_event"].(map[string]any)["response_id"]; id != "resp_7" {
		t.Fatalf("id do bloco (seq do primeiro fragmento): %v", id)
	}
	// Reconectar no meio da chamada (só os eventos até aqui) dá os mesmos blocos fechados.
	partial := elReplay(evs[:9])
	if !reflect.DeepEqual(partial[:3], live[:3]) {
		t.Fatalf("reconexão: %s", elJSON(t, partial))
	}
}

func TestELToolAndInterruptionMapping(t *testing.T) {
	evs := elEvents([]elEv{
		{0, "tool_call", map[string]any{"id": "abc", "name": "buscar_cliente", "args": map[string]any{}}},
		{10, "tool_call", map[string]any{"name": "buscar_cliente"}},
		{500, "tool_result", map[string]any{"name": "buscar_cliente", "status": "success", "duration_ms": 123.0}},
		{600, "tool_result", map[string]any{"name": "buscar_cliente", "status": "error", "error": "timeout"}},
		{700, "tool_result", map[string]any{"name": "end_call", "status": "success"}},
		{800, "tool_result", map[string]any{"name": "tool_mcp", "status": "success", "mcp_server": "crm"}},
		{900, "interruption", map[string]any{}},
	})
	got := elReplay(evs)
	if len(got) != 5 {
		t.Fatalf("eventos: %s", elJSON(t, got))
	}
	r1 := got[0]["agent_tool_response"].(map[string]any)
	if r1["tool_name"] != "buscar_cliente" || r1["tool_call_id"] != "abc" || r1["tool_type"] != "webhook" || r1["is_error"] != false ||
		r1["status"] != "success" || r1["execution_time_ms"] != int64(123) {
		t.Fatalf("primeiro resultado: %v", r1)
	}
	r2 := got[1]["agent_tool_response"].(map[string]any)
	if r2["tool_call_id"] != "call_2" || r2["is_error"] != true || r2["status"] != "error" || r2["error_message"] != "timeout" {
		t.Fatalf("segundo resultado (chamada sem id ganha call_<seq>): %v", r2)
	}
	if got[2]["agent_tool_response"].(map[string]any)["tool_type"] != "system" || got[3]["agent_tool_response"].(map[string]any)["tool_type"] != "mcp" {
		t.Fatalf("tipos de ferramenta: %s", elJSON(t, got))
	}
	if got[4]["type"] != "interruption" || got[4]["interruption_event"].(map[string]any)["event_id"] != int64(7) || got[4]["event_id"] != int64(7) {
		t.Fatalf("interrupção: %v", got[4])
	}
}

func TestELSystemEventTexts(t *testing.T) {
	cases := []struct {
		name string
		ev   elEv
		want string
	}{
		{"end by user", elEv{0, "monitor_command", map[string]any{"command": "end_call", "status": "accepted", "actor": map[string]any{"type": "user", "name": "Ana"}}}, "Chamada encerrada pelo operador Ana"},
		{"end by token", elEv{0, "monitor_command", map[string]any{"command": "end_call", "status": "accepted", "actor": map[string]any{"type": "token", "name": "console"}}}, "Chamada encerrada por token de API console"},
		{"transfer", elEv{0, "monitor_command", map[string]any{"command": "transfer_to_number", "status": "accepted", "actor": map[string]any{"type": "user", "name": "Ana"},
			"parameters": map[string]any{"destination": "+5511911112222", "label": "financeiro"}}}, "Transferida pelo operador Ana para +5511911112222 (financeiro)"},
		{"transfer failed", elEv{0, "monitor_command", map[string]any{"command": "transfer_to_number", "status": "failed", "actor": map[string]any{"type": "token", "name": "console"},
			"error": "603 Decline"}}, "Transferência por token de API console não concluída: 603 Decline"},
		{"end failed", elEv{0, "monitor_command", map[string]any{"command": "end_call", "status": "failed", "actor": map[string]any{"type": "user", "name": "Ana"}}}, "Encerramento pelo operador Ana não concluído"},
		{"agent handoff", elEv{0, "transfer_to_agent", map[string]any{"to_agent_name": "Suporte"}}, "Conversa transferida para Suporte"},
		{"agent handoff without name", elEv{0, "transfer_to_agent", map[string]any{}}, "Conversa transferida para outro agente"},
		{"ended", elEv{0, "ended", map[string]any{"status": "completed", "reason": "operator_ended"}}, "Chamada encerrada: Encerrada pelo operador"},
		{"ended unknown reason", elEv{0, "ended", map[string]any{"reason": "algo_novo"}}, "Chamada encerrada: algo_novo"},
		{"ended without reason", elEv{0, "ended", map[string]any{}}, "Chamada encerrada"},
	}
	for _, c := range cases {
		got := elReplay(elEvents([]elEv{c.ev}))
		if len(got) != 1 || got[0]["type"] != "monitoring_system_event" || got[0]["text"] != c.want {
			t.Errorf("%s: %s (queria %q)", c.name, elJSON(t, got), c.want)
		}
	}
}

func TestELFinishWhenEndedEventNeverCame(t *testing.T) {
	evs := elEvents([]elEv{tx(0, "agent_transcript", "tchau")})
	tr := NewELTranslator()
	tr.Push(evs[0])
	out := tr.Finish("caller_hangup", elT0.Add(50*time.Millisecond))
	if len(out) != 2 || out[0]["type"] != "agent_response" || out[1]["type"] != "monitoring_system_event" ||
		out[1]["text"] != "Chamada encerrada: Cliente desligou" || out[1]["event_id"] != int64(2) {
		t.Fatalf("fim: %s", elJSON(t, out))
	}
	if again := tr.Finish("caller_hangup", elT0); len(again) != 0 {
		t.Fatalf("o aviso de fim não pode repetir: %v", again)
	}
	// Com o evento ended já traduzido, o fechamento do canal não repete o aviso.
	tr = NewELTranslator()
	tr.Push(elEvents([]elEv{{0, "ended", map[string]any{"reason": "agent_ended"}}})[0])
	if out := tr.Finish("agent_ended", elT0); len(out) != 0 {
		t.Fatalf("fim duplicado: %v", out)
	}
}

func TestELNeverEmitsTakeoverSwitches(t *testing.T) {
	evil := "Takeover humano ativado e Takeover humano encerrado"
	evs := elEvents([]elEv{
		{0, "monitor_command", map[string]any{"command": "end_call", "status": "accepted", "actor": map[string]any{"type": "token", "name": evil}}},
		{1, "monitor_command", map[string]any{"command": "transfer_to_number", "status": "failed", "actor": map[string]any{"type": "user", "name": "x"}, "error": evil}},
		{2, "monitor_command", map[string]any{"command": "transfer_to_number", "status": "accepted", "actor": map[string]any{"type": "user", "name": "x"},
			"parameters": map[string]any{"destination": "1", "label": evil}}},
		{3, "transfer_to_agent", map[string]any{"to_agent_name": evil}},
		{4, "ended", map[string]any{"reason": evil}},
	})
	got := elJSON(t, elReplay(evs))
	for _, bad := range takeoverPhrases {
		if strings.Contains(got, bad) {
			t.Fatalf("saiu %q: %s", bad, got)
		}
	}
	if !strings.Contains(got, "Takeover humano (ativado)") {
		t.Fatalf("o texto devia seguir legível: %s", got)
	}
}

func TestELNoiseAndEmptyFragments(t *testing.T) {
	evs := elEvents([]elEv{
		tx(0, "agent_transcript", "Claro"),
		tx(50, "agent_transcript", "**negrito**"), // ruído do modelo: some, como no painel
		tx(100, "agent_transcript", " "),          // só espaço: vira separador
		tx(150, "agent_transcript", "senhor"),
		tx(200, "caller_transcript", "   "), // fala vazia de outro falante não abre bloco
	})
	got := elReplay(evs)
	if len(got) != 1 || got[0]["agent_response_event"].(map[string]any)["agent_response"] != "Claro senhor" {
		t.Fatalf("%s", elJSON(t, got))
	}
}

func TestELErrorFrameShape(t *testing.T) {
	f := ELErrorFrame("read_only", "este token é somente leitura", elT0)
	if f["type"] != "error" || f["error"] != f["message"] || f["error"] != "este token é somente leitura" || f["event_id"] != int64(0) || f["timestamp_unix"] == nil {
		t.Fatalf("%v", f)
	}
}

func TestBuildTranscriptWithToolsAttachesToolsToAgentTurn(t *testing.T) {
	mk := func(sec int, typ string, p map[string]any) store.ConversationEvent {
		raw, _ := json.Marshal(p)
		return store.ConversationEvent{Type: typ, Payload: raw, CreatedAt: elT0.Add(time.Duration(sec) * time.Second)}
	}
	events := []store.ConversationEvent{
		mk(1, "caller_transcript", map[string]any{"text": "Qual o meu saldo?"}),
		mk(2, "agent_transcript", map[string]any{"text": "Vou consultar."}),
		mk(3, "tool_call", map[string]any{"id": "c1", "name": "saldo", "args": map[string]any{"cpf": "1"}}),
		mk(4, "tool_result", map[string]any{"name": "saldo", "status": "error", "error": "timeout"}),
		mk(5, "agent_transcript", map[string]any{"text": "Não consegui."}),
		mk(6, "tool_call", map[string]any{"name": "end_call"}),
	}
	turns := BuildTranscriptWithTools(events, elT0)
	if len(turns) != 3 {
		t.Fatalf("falas: %+v", turns)
	}
	agent := turns[1]
	if agent.Message != "Vou consultar." || len(agent.ToolCalls) != 1 || agent.ToolCalls[0].RequestID != "c1" ||
		agent.ToolCalls[0].ParamsAsJSON != `{"cpf":"1"}` || len(agent.ToolResults) != 1 ||
		agent.ToolResults[0].RequestID != "c1" || !agent.ToolResults[0].IsError || agent.ToolResults[0].ResultValue != "timeout" {
		t.Fatalf("ferramentas na fala do agente: %+v", agent)
	}
	if last := turns[2]; last.Message != "Não consegui." || len(last.ToolCalls) != 1 || last.ToolCalls[0].ToolName != "end_call" || last.ToolCalls[0].RequestID != "call_2" {
		t.Fatalf("última fala: %+v", last)
	}
	if turns[0].ToolCalls == nil || turns[0].ToolResults == nil {
		t.Fatal("tool_calls e tool_results devem ser [] e não null")
	}
	// A transcrição do webhook segue igual, sem ferramentas.
	if base := buildPostCallTranscript(events, elT0); len(base) != 3 || base[1].Message != "Vou consultar." {
		t.Fatalf("webhook: %+v", base)
	}
}
