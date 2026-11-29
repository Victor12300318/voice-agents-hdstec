package runtime

import (
	"encoding/json"
	"math"
	"strings"
	"testing"
	"time"

	"voiceagent/internal/langfuse"
	"voiceagent/internal/store"
)

func lfEvents(t *testing.T, start time.Time, rows ...[3]any) []store.ConversationEvent {
	t.Helper()
	out := make([]store.ConversationEvent, 0, len(rows))
	for i, r := range rows {
		raw, err := json.Marshal(r[2])
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, store.ConversationEvent{
			ID: int64(100 + i), Type: r[1].(string), Payload: raw,
			CreatedAt: start.Add(time.Duration(r[0].(int)) * time.Millisecond),
		})
	}
	return out
}

func lfConversation(start time.Time) store.Conversation {
	end := start.Add(60 * time.Second)
	dur := int64(60000)
	ver := "11111111-2222-4333-8444-555555555555"
	return store.Conversation{
		ID: "ee216b27-1b13-488f-9584-7f77e31c7e63", AgentID: "fe90ec3c-2b11-4fe7-a714-0a12712e7681",
		AgentVersionID: &ver, Provider: "openai_realtime", Model: "gpt-live-1.1",
		Status: "completed", EndedReason: "agent_ended", StartedAt: start, EndedAt: &end, DurationMs: &dur,
		CostUSD: 0.9, CostBRL: 5.1, Direction: "inbound", FromNumber: "+5511999990000",
		Metadata: json.RawMessage(`{"analysis":{"call_successful":"success","transcript_summary":"Resumo.","call_summary_title":"Boleto","evaluation_criteria_results":{"cordial":{"criteria_id":"cordial","result":"success","rationale":"Foi cordial."}}}}`),
	}
}

func TestBuildLangfuseTrace(t *testing.T) {
	start := time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)
	toolID := "71ab81a5-1111-4222-8333-444455556666"
	events := lfEvents(t, start,
		[3]any{100, "agent_transcript", map[string]any{"text": "Bom dia, "}},
		[3]any{300, "agent_transcript", map[string]any{"text": "com quem eu falo?"}},
		[3]any{400, "usage", map[string]any{"prompt_tokens": 100, "response_tokens": 20, "total_tokens": 120, "cached_tokens": 40}},
		[3]any{2000, "caller_transcript", map[string]any{"text": "Quero a segunda via do boleto."}},
		[3]any{2800, "response_latency", map[string]any{"latency_ms": 800, "had_tool_call": false}},
		[3]any{2800, "agent_transcript", map[string]any{"text": "Um momento."}},
		[3]any{3000, "usage", map[string]any{"prompt_tokens": 200, "response_tokens": 40, "total_tokens": 240}},
		[3]any{3100, "procedure_activated", map[string]any{"name": "Boletos", "procedure_id": "0a0b0c0d-aaaa-4bbb-8ccc-ddddeeeeffff"}},
		[3]any{3200, "tool_call", map[string]any{"id": "c1", "name": "consultar_boleto", "args": map[string]any{"cpf": "12345678900"}}},
		[3]any{4200, "tool_result", map[string]any{"name": "consultar_boleto", "status": "error", "duration_ms": 1000, "error": "HTTP 500"}},
		[3]any{5000, "agent_transcript", map[string]any{"text": "Não consegui consultar agora."}},
		[3]any{5200, "interruption", map[string]any{}},
		[3]any{6000, "usage", map[string]any{"prompt_tokens": 300, "response_tokens": 60, "total_tokens": 360}},
		[3]any{60000, "ended", map[string]any{"status": "completed"}},
	)
	execs := []store.ToolExecution{{ToolName: "consultar_boleto", ToolID: &toolID, Status: "error", Response: json.RawMessage(`{"error":"HTTP 500"}`)}}
	meta := langfuseMeta{AgentName: "Livia", VersionCode: "agtvrsn_abc", VersionNumber: 35, BranchName: "Main"}

	tr := buildLangfuseTrace(lfConversation(start), events, execs, meta, langfuse.Config{SendContent: true})

	if tr.ID != "ee216b271b13488f95847f77e31c7e63" || tr.Name != "Livia" || tr.Environment != "production" || tr.Release != "agtvrsn_abc" {
		t.Fatalf("cabeçalho do trace: %+v", tr)
	}
	if tr.Metadata["conversation_id"] != "conv_5yqwwjy3cnei7fmep536ghd6mm" || tr.Metadata["agent_id"] != "agent_72ioypblcfh6pjyubijhcltwqe" {
		t.Errorf("ids do painel: %v", tr.Metadata)
	}
	if tr.Input != "Quero a segunda via do boleto." || tr.Output != "Resumo." || tr.UserID != "+5511999990000" {
		t.Errorf("entrada/saída: %v / %v / %v", tr.Input, tr.Output, tr.UserID)
	}
	if !strings.Contains(strings.Join(tr.Tags, ","), "erro-de-ferramenta") {
		t.Errorf("tags: %v", tr.Tags)
	}

	var gens, tools, evs []langfuse.Observation
	seen := map[string]bool{}
	for _, o := range tr.Observations {
		if len(o.ID) != 16 || seen[o.ID] {
			t.Errorf("id de observação inválido ou repetido: %q", o.ID)
		}
		seen[o.ID] = true
		switch o.Type {
		case langfuse.TypeGeneration:
			gens = append(gens, o)
		case langfuse.TypeSpan:
			tools = append(tools, o)
		default:
			evs = append(evs, o)
		}
	}
	if len(gens) != 3 {
		t.Fatalf("queria 3 respostas, veio %d", len(gens))
	}
	if gens[0].Output != "Bom dia, com quem eu falo?" || gens[1].Input != "Quero a segunda via do boleto." {
		t.Errorf("falas: %q / %q", gens[0].Output, gens[1].Input)
	}
	// Latência: a resposta começa 800 ms antes do primeiro áudio.
	if got := gens[1].CompletionStart.Sub(gens[1].Start); got != 800*time.Millisecond || gens[1].Metadata["latencia_ms"] != int64(800) {
		t.Errorf("latência: %v %v", got, gens[1].Metadata)
	}
	// Custo: proporcional aos tokens (120/240/360) e somando exatamente o custo da conversa.
	var sum float64
	for _, g := range gens {
		sum += g.CostUSD
	}
	if math.Abs(sum-0.9) > 1e-12 || math.Abs(gens[0].CostUSD-0.15) > 1e-9 || math.Abs(gens[2].CostUSD-0.45) > 1e-9 {
		t.Errorf("custos: %v %v %v soma %v", gens[0].CostUSD, gens[1].CostUSD, gens[2].CostUSD, sum)
	}
	if gens[0].Usage["cached"] != 40 || gens[2].Usage["total"] != 360 {
		t.Errorf("tokens: %v %v", gens[0].Usage, gens[2].Usage)
	}

	if len(tools) != 1 {
		t.Fatalf("queria 1 ferramenta, veio %d", len(tools))
	}
	tool := tools[0]
	if tool.Level != langfuse.LevelError || tool.StatusMessage != "HTTP 500" || tool.End.Sub(tool.Start) != time.Second {
		t.Errorf("ferramenta: %+v", tool)
	}
	if tool.Metadata["tool_id"] != "tool_ogvydjircfbcfaztircfkvlgmy" || tool.Output == nil || tool.Input == nil {
		t.Errorf("ferramenta sem id/entrada/saída: %+v", tool)
	}

	names := ""
	for _, e := range evs {
		names += e.Name + "|"
	}
	for _, want := range []string{"procedimento: Boletos", "interrupção", "encerramento: agent_ended"} {
		if !strings.Contains(names, want) {
			t.Errorf("faltou o evento %q em %s", want, names)
		}
	}

	scores := map[string]langfuse.Score{}
	for _, s := range tr.Scores {
		scores[s.Name] = s
	}
	if scores["latencia_media_ms"].Value != 800 || scores["erros_de_ferramenta"].Value != 1 ||
		scores["resultado_da_chamada"].Text != "success" || scores["criterio:cordial"].Text != "success" {
		t.Errorf("notas: %+v", tr.Scores)
	}
}

func TestBuildLangfuseTraceWithoutContent(t *testing.T) {
	start := time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)
	events := lfEvents(t, start,
		[3]any{2000, "caller_transcript", map[string]any{"text": "Meu CPF é 123."}},
		[3]any{2800, "agent_transcript", map[string]any{"text": "Obrigada."}},
		[3]any{3200, "tool_call", map[string]any{"name": "consultar", "args": map[string]any{"cpf": "123"}}},
		[3]any{4200, "tool_result", map[string]any{"name": "consultar", "status": "success"}},
	)
	execs := []store.ToolExecution{{ToolName: "consultar", Status: "success", Response: json.RawMessage(`{"nome":"Fulano"}`)}}
	tr := buildLangfuseTrace(lfConversation(start), events, execs, langfuseMeta{AgentName: "Livia"}, langfuse.Config{SendContent: false})

	raw, _ := json.Marshal(tr)
	for _, leak := range []string{"CPF", "123", "Obrigada", "Fulano", "Resumo", "+5511999990000", "Foi cordial"} {
		if strings.Contains(string(raw), leak) {
			t.Errorf("conteúdo vazou com o envio desligado: %q", leak)
		}
	}
	if tr.Metadata["custo_usd"] != 0.9 || len(tr.Observations) < 3 {
		t.Errorf("métricas deviam continuar: %v", tr.Metadata)
	}
}

func TestBuildLangfuseTraceFailedCallWithoutTokens(t *testing.T) {
	start := time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)
	conv := lfConversation(start)
	conv.Status, conv.EndedReason, conv.IsTest, conv.Metadata = "failed", "provider_error", true, nil
	conv.CostUSD = 0.02
	events := lfEvents(t, start, [3]any{50, "error", map[string]any{"phase": "connect", "error": "dial tcp: timeout"}})
	tr := buildLangfuseTrace(conv, events, nil, langfuseMeta{AgentName: "Livia"}, langfuse.Config{SendContent: true})

	if tr.Environment != "test" || !strings.Contains(strings.Join(tr.Tags, ","), "falha") {
		t.Errorf("ambiente/tags: %s %v", tr.Environment, tr.Tags)
	}
	var cost float64
	var sawError, sawEnd bool
	for _, o := range tr.Observations {
		cost += o.CostUSD
		if o.Name == "erro: connect" && o.Level == langfuse.LevelError && o.StatusMessage == "dial tcp: timeout" {
			sawError = true
		}
		if o.Name == "encerramento: provider_error" && o.Level == langfuse.LevelError {
			sawEnd = true
		}
	}
	// Sem tokens nem respostas, o custo ainda precisa aparecer inteiro.
	if cost != 0.02 || !sawError || !sawEnd {
		t.Errorf("custo %v erro %v encerramento %v", cost, sawError, sawEnd)
	}
}
