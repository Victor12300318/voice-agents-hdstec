package runtime

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	"voiceagent/internal/ids"
	"voiceagent/internal/langfuse"
	"voiceagent/internal/store"
)

// langfuseMeta são os nomes que a conversa não guarda e o trace precisa mostrar.
type langfuseMeta struct {
	AgentName     string
	VersionCode   string
	VersionNumber int
	BranchName    string
}

// buildLangfuseTrace transforma uma conversa encerrada em um trace: cada resposta do agente vira
// uma generation (com latência, tokens e custo), cada ferramenta um span, e interrupções, erros
// e procedimentos viram eventos. Os IDs saem dos IDs do banco, então reenviar a mesma conversa
// atualiza o trace em vez de duplicar.
func buildLangfuseTrace(conv store.Conversation, events []store.ConversationEvent, execs []store.ToolExecution, meta langfuseMeta, cfg langfuse.Config) langfuse.Trace {
	obsID := func(evID int64) string { return fmt.Sprintf("%016x", uint64(evID)) }
	content := func(v any) any {
		if !cfg.SendContent {
			return nil
		}
		return v
	}

	end := conv.StartedAt
	if conv.EndedAt != nil {
		end = *conv.EndedAt
	} else if conv.DurationMs != nil {
		end = conv.StartedAt.Add(time.Duration(*conv.DurationMs) * time.Millisecond)
	}

	var observations []langfuse.Observation
	var genIdx []int // posições das generations em observations

	// Resposta do agente em andamento.
	var gen *langfuse.Observation
	var genText strings.Builder
	var callerText strings.Builder
	firstCaller, lastAgent := "", ""
	closeGen := func() {
		if gen == nil {
			return
		}
		text := strings.TrimSpace(genText.String())
		if text != "" {
			lastAgent = text
		}
		gen.Output = content(text)
		observations = append(observations, *gen)
		genIdx = append(genIdx, len(observations)-1)
		gen = nil
		genText.Reset()
	}

	// Latência medida pelo runtime, ainda sem resposta para receber.
	var pendingLatency int64 = -1
	var pendingLatencyAt time.Time
	var latencies []int64
	applyLatency := func(g *langfuse.Observation, ms int64) {
		g.Metadata["latencia_ms"] = ms
		g.Start = g.CompletionStart.Add(-time.Duration(ms) * time.Millisecond)
	}

	pendingUsage := map[string]int64{}
	addUsage := func(dst map[string]int64, raw json.RawMessage) {
		var u struct {
			Prompt      int64 `json:"prompt_tokens"`
			Response    int64 `json:"response_tokens"`
			Total       int64 `json:"total_tokens"`
			InputAudio  int64 `json:"input_audio_tokens"`
			InputText   int64 `json:"input_text_tokens"`
			OutputAudio int64 `json:"output_audio_tokens"`
			OutputText  int64 `json:"output_text_tokens"`
			Cached      int64 `json:"cached_tokens"`
		}
		if json.Unmarshal(raw, &u) != nil {
			return
		}
		dst["input"] += u.Prompt
		dst["output"] += u.Response
		dst["total"] += u.Total
		dst["input_audio"] += u.InputAudio
		dst["input_text"] += u.InputText
		dst["output_audio"] += u.OutputAudio
		dst["output_text"] += u.OutputText
		dst["cached"] += u.Cached
	}

	// Ferramentas chamadas e ainda sem resultado, por nome; e as execuções gravadas, na ordem.
	openTools := map[string][]int{}
	execByName := map[string][]store.ToolExecution{}
	for _, e := range execs {
		execByName[e.ToolName] = append(execByName[e.ToolName], e)
	}
	toolCalls, toolErrors, interruptions := 0, 0, 0

	addEvent := func(ev store.ConversationEvent, name, level, status string, md map[string]any) {
		observations = append(observations, langfuse.Observation{
			ID: obsID(ev.ID), Type: langfuse.TypeEvent, Name: name, Start: ev.CreatedAt,
			Level: level, StatusMessage: status, Metadata: md,
		})
	}

	for _, ev := range events {
		var p map[string]any
		_ = json.Unmarshal(ev.Payload, &p)
		str := func(k string) string { s, _ := p[k].(string); return s }

		switch ev.Type {
		case "caller_transcript":
			closeGen()
			appendStreamDelta(&callerText, str("text"))

		case "agent_transcript":
			if str("text") == "" {
				continue
			}
			if gen == nil {
				asked := strings.TrimSpace(callerText.String())
				callerText.Reset()
				if firstCaller == "" {
					firstCaller = asked
				}
				gen = &langfuse.Observation{
					ID: obsID(ev.ID), Type: langfuse.TypeGeneration, Name: "resposta do agente",
					Start: ev.CreatedAt, CompletionStart: ev.CreatedAt, End: ev.CreatedAt,
					Input: content(asked), Model: conv.Model, Level: langfuse.LevelDefault,
					Metadata: map[string]any{}, Usage: map[string]int64{},
				}
				for k, v := range pendingUsage {
					gen.Usage[k] += v
					delete(pendingUsage, k)
				}
				if pendingLatency >= 0 && ev.CreatedAt.Sub(pendingLatencyAt) < 10*time.Second {
					applyLatency(gen, pendingLatency)
				}
				pendingLatency = -1
			}
			appendStreamDelta(&genText, str("text"))
			gen.End = ev.CreatedAt

		case "response_latency":
			ms, _ := p["latency_ms"].(float64)
			latencies = append(latencies, int64(ms))
			if gen != nil {
				if _, has := gen.Metadata["latencia_ms"]; !has {
					applyLatency(gen, int64(ms))
					if had, _ := p["had_tool_call"].(bool); had {
						gen.Metadata["apos_ferramenta"] = true
					}
					continue
				}
			}
			pendingLatency, pendingLatencyAt = int64(ms), ev.CreatedAt

		case "usage":
			switch {
			case gen != nil:
				addUsage(gen.Usage, ev.Payload)
			case len(genIdx) > 0:
				addUsage(observations[genIdx[len(genIdx)-1]].Usage, ev.Payload)
			default:
				addUsage(pendingUsage, ev.Payload)
			}

		case "tool_call":
			closeGen()
			name := str("name")
			toolCalls++
			observations = append(observations, langfuse.Observation{
				ID: obsID(ev.ID), Type: langfuse.TypeSpan, Name: "ferramenta: " + name,
				Start: ev.CreatedAt, End: ev.CreatedAt, Input: content(p["args"]),
				Level: langfuse.LevelWarning, StatusMessage: "sem resultado registrado",
				Metadata: map[string]any{"ferramenta": name},
			})
			openTools[name] = append(openTools[name], len(observations)-1)

		case "tool_result":
			closeGen()
			name := str("name")
			var o *langfuse.Observation
			if q := openTools[name]; len(q) > 0 {
				o = &observations[q[0]]
				openTools[name] = q[1:]
			} else {
				toolCalls++
				observations = append(observations, langfuse.Observation{
					ID: obsID(ev.ID), Type: langfuse.TypeSpan, Name: "ferramenta: " + name,
					Start: ev.CreatedAt, Metadata: map[string]any{"ferramenta": name},
				})
				o = &observations[len(observations)-1]
			}
			o.End = ev.CreatedAt
			status := str("status")
			o.Metadata["situacao"] = status
			if d, ok := p["duration_ms"].(float64); ok {
				o.Metadata["duracao_ms"] = int64(d)
			}
			o.Level, o.StatusMessage = langfuse.LevelDefault, ""
			switch status {
			case "success", "":
			case "rejected":
				o.Level, o.StatusMessage = langfuse.LevelWarning, "chamada rejeitada"
			default:
				o.Level, o.StatusMessage = langfuse.LevelError, status
				toolErrors++
			}
			if msg := str("error"); msg != "" {
				o.StatusMessage = msg
			}
			if q := execByName[name]; len(q) > 0 {
				execByName[name] = q[1:]
				if q[0].ToolID != nil {
					o.Metadata["tool_id"] = ids.Encode(ids.Tool, *q[0].ToolID)
				}
				if cfg.SendContent && len(q[0].Response) > 0 {
					o.Output = q[0].Response
				}
			}

		case "procedure_activated":
			addEvent(ev, "procedimento: "+str("name"), langfuse.LevelDefault, "", map[string]any{
				"procedure_id": ids.Encode(ids.Procedure, str("procedure_id")),
			})

		case "interruption":
			closeGen()
			interruptions++
			addEvent(ev, "interrupção", langfuse.LevelDefault, "", nil)

		case "error":
			addEvent(ev, "erro: "+str("phase"), langfuse.LevelError, str("error"), nil)

		case "post_call_webhook":
			if ok, _ := p["success"].(bool); !ok {
				addEvent(ev, "webhook pós-chamada falhou", langfuse.LevelError, str("error"), map[string]any{"status_code": p["status_code"]})
			}

		case "auto_end_call", "language_changed", "max_duration_message", "voicemail_message", "initiation_webhook_loaded", "initiation_webhook_failed":
			level := langfuse.LevelDefault
			if strings.HasSuffix(ev.Type, "_failed") {
				level = langfuse.LevelError
			}
			addEvent(ev, strings.ReplaceAll(ev.Type, "_", " "), level, str("error"), nil)
		}
	}
	closeGen()

	// Uma conversa sem nenhuma fala do agente ainda tem custo e tokens: ficam em uma generation própria.
	if len(genIdx) == 0 && (conv.CostUSD > 0 || len(pendingUsage) > 0) {
		observations = append(observations, langfuse.Observation{
			ID: "ffffffffffffff01", Type: langfuse.TypeGeneration, Name: "sessão",
			Start: conv.StartedAt, End: end, Model: conv.Model, Level: langfuse.LevelDefault,
			Metadata: map[string]any{}, Usage: pendingUsage,
		})
		genIdx = append(genIdx, len(observations)-1)
	}
	splitCost(observations, genIdx, conv.CostUSD)

	failed := conv.Status == "failed" || conv.EndedReason == "provider_error" || conv.EndedReason == "internal_error" || conv.EndedReason == "initiation_failed"
	endLevel := langfuse.LevelDefault
	if failed {
		endLevel = langfuse.LevelError
	}
	observations = append(observations, langfuse.Observation{
		ID: "ffffffffffffff02", Type: langfuse.TypeEvent, Name: "encerramento: " + conv.EndedReason,
		Start: end, Level: endLevel, Metadata: map[string]any{"status": conv.Status, "motivo": conv.EndedReason},
	})

	var analysis PostCallAnalysis
	var md struct {
		Analysis *PostCallAnalysis `json:"analysis"`
	}
	if json.Unmarshal(conv.Metadata, &md) == nil && md.Analysis != nil {
		analysis = *md.Analysis
	}

	traceID := strings.ReplaceAll(conv.ID, "-", "")
	env := "production"
	if conv.IsTest {
		env = "test"
	}
	tags := []string{"agente:" + meta.AgentName, "canal:" + conv.Direction, "encerramento:" + conv.EndedReason}
	if failed {
		tags = append(tags, "falha")
	}
	if toolErrors > 0 {
		tags = append(tags, "erro-de-ferramenta")
	}
	metadata := map[string]any{
		"conversation_id":     ids.Encode(ids.Conversation, conv.ID),
		"agent_id":            ids.Encode(ids.Agent, conv.AgentID),
		"agente":              meta.AgentName,
		"versao":              meta.VersionCode,
		"versao_numero":       meta.VersionNumber,
		"branch":              meta.BranchName,
		"provedor":            conv.Provider,
		"modelo":              conv.Model,
		"canal":               conv.Direction,
		"status":              conv.Status,
		"encerramento":        conv.EndedReason,
		"duracao_ms":          end.Sub(conv.StartedAt).Milliseconds(),
		"custo_usd":           conv.CostUSD,
		"custo_brl":           conv.CostBRL,
		"respostas":           len(genIdx),
		"ferramentas":         toolCalls,
		"erros_de_ferramenta": toolErrors,
		"interrupcoes":        interruptions,
	}
	t := langfuse.Trace{
		ID: traceID, Name: meta.AgentName, Start: conv.StartedAt, End: end,
		Environment: env, Release: meta.VersionCode, Tags: tags, Metadata: metadata,
		Observations: observations,
	}
	if cfg.SendContent {
		t.UserID = conv.FromNumber
		t.Input = firstCaller
		t.Output = lastAgent
		if analysis.TranscriptSummary != "" {
			t.Output = analysis.TranscriptSummary
			metadata["titulo"] = analysis.CallSummaryTitle
		}
	}

	if len(latencies) > 0 {
		sorted := append([]int64(nil), latencies...)
		sort.Slice(sorted, func(i, j int) bool { return sorted[i] < sorted[j] })
		var sum int64
		for _, l := range sorted {
			sum += l
		}
		avg := float64(sum) / float64(len(sorted))
		metadata["latencia_media_ms"] = int64(avg)
		metadata["latencia_max_ms"] = sorted[len(sorted)-1]
		t.Scores = append(t.Scores, langfuse.Score{ID: traceID + "-latencia", Name: "latencia_media_ms", Value: avg})
	}
	t.Scores = append(t.Scores, langfuse.Score{ID: traceID + "-erros-ferramenta", Name: "erros_de_ferramenta", Value: float64(toolErrors)})
	if analysis.CallSuccessful != "" {
		t.Scores = append(t.Scores, langfuse.Score{ID: traceID + "-resultado", Name: "resultado_da_chamada", Text: analysis.CallSuccessful})
	}
	criteria := make([]string, 0, len(analysis.EvaluationCriteriaResults))
	for id := range analysis.EvaluationCriteriaResults {
		criteria = append(criteria, id)
	}
	sort.Strings(criteria)
	for _, id := range criteria {
		r := analysis.EvaluationCriteriaResults[id]
		s := langfuse.Score{ID: traceID + "-criterio-" + id, Name: "criterio:" + id, Text: r.Result}
		if cfg.SendContent {
			s.Comment = r.Rationale
		}
		t.Scores = append(t.Scores, s)
	}
	return t
}

// splitCost distribui o custo da conversa entre as generations na proporção dos tokens. A última
// recebe o que sobrar, para a soma bater exatamente com o custo da conversa. Sem tokens (custo
// estimado por duração), o custo inteiro vai para a primeira.
func splitCost(obs []langfuse.Observation, genIdx []int, totalUSD float64) {
	if len(genIdx) == 0 || totalUSD <= 0 {
		return
	}
	var tokens int64
	for _, i := range genIdx {
		tokens += obs[i].Usage["total"]
	}
	if tokens <= 0 {
		obs[genIdx[0]].CostUSD = totalUSD
		return
	}
	var given float64
	for n, i := range genIdx {
		if n == len(genIdx)-1 {
			obs[i].CostUSD = totalUSD - given
			break
		}
		c := totalUSD * float64(obs[i].Usage["total"]) / float64(tokens)
		obs[i].CostUSD = c
		given += c
	}
}
