package runtime

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"voiceagent/internal/ids"
	"voiceagent/internal/store"
)

// Análise pós-chamada no padrão ElevenLabs Agents: Data Collection, Success Evaluation,
// resumo da transcrição e webhook post_call_transcription. Roda depois que a Conversation
// termina, sobre a transcrição gravada — por isso independe do Voice Provider usado na voz.

const (
	DefaultPostCallModel   = "gemini-flash-lite-latest"
	geminiGenerateEndpoint = "https://generativelanguage.googleapis.com/v1beta/models"
	postCallMaxTranscript  = 120_000 // caracteres enviados ao modelo de análise
)

// PostCallAnalyzer chama um modelo de texto do Gemini para analisar a transcrição.
type PostCallAnalyzer struct {
	HTTPClient *http.Client
	APIKey     string
	Model      string
	Endpoint   string // sobrescrito em testes
}

func (a *PostCallAnalyzer) Configured() bool {
	return a != nil && strings.TrimSpace(a.APIKey) != ""
}

// PostCallTurn é uma fala consolidada da transcrição (formato do webhook ElevenLabs).
type PostCallTurn struct {
	Role           string  `json:"role"` // user | agent
	Message        string  `json:"message"`
	TimeInCallSecs float64 `json:"time_in_call_secs"`
}

// ToolTurn é uma fala com as ferramentas acionadas nela (API compatível). O embutido é achatado no
// JSON, então o formato é o do webhook mais tool_calls e tool_results.
type ToolTurn struct {
	PostCallTurn
	ToolCalls   []PostCallToolCall   `json:"tool_calls"`
	ToolResults []PostCallToolResult `json:"tool_results"`
}

// PostCallToolCall e PostCallToolResult seguem o formato de tool_calls/tool_results da ElevenLabs.
type PostCallToolCall struct {
	RequestID    string `json:"request_id"`
	ToolName     string `json:"tool_name"`
	ParamsAsJSON string `json:"params_as_json"`
}

type PostCallToolResult struct {
	RequestID   string `json:"request_id"`
	ToolName    string `json:"tool_name"`
	ResultValue string `json:"result_value"`
	IsError     bool   `json:"is_error"`
}

type EvaluationResult struct {
	CriteriaID string `json:"criteria_id"`
	Result     string `json:"result"` // success | failure | unknown
	Rationale  string `json:"rationale"`
}

type DataCollectionResult struct {
	DataCollectionID string `json:"data_collection_id"`
	Value            any    `json:"value"`
	Rationale        string `json:"rationale"`
}

type PostCallAnalysis struct {
	EvaluationCriteriaResults map[string]EvaluationResult     `json:"evaluation_criteria_results"`
	DataCollectionResults     map[string]DataCollectionResult `json:"data_collection_results"`
	CallSuccessful            string                          `json:"call_successful"` // success | failure | unknown
	TranscriptSummary         string                          `json:"transcript_summary"`
	CallSummaryTitle          string                          `json:"call_summary_title"`
	Model                    string                          `json:"model,omitempty"`
	Error                     string                          `json:"error,omitempty"`
	AnalyzedAt                string                          `json:"analyzed_at,omitempty"`
}

func postCallEnabled(pc *store.PostCallConfig) bool {
	return pc != nil && (len(pc.DataCollection) > 0 || len(pc.EvaluationCriteria) > 0 || strings.TrimSpace(pc.WebhookURL) != "")
}

// buildPostCallTranscript consolida os fragmentos de transcrição (deltas de streaming) em falas.
func buildPostCallTranscript(events []store.ConversationEvent, startedAt time.Time) []PostCallTurn {
	tt := assembleTranscript(events, startedAt, false)
	if tt == nil {
		return nil
	}
	turns := make([]PostCallTurn, len(tt))
	for i := range tt {
		turns[i] = tt[i].PostCallTurn
	}
	return turns
}

// BuildTranscriptWithTools é a mesma transcrição do webhook pós-chamada, com as ferramentas
// acionadas penduradas na fala do Agent (tool_calls e tool_results). Serve à API compatível.
func BuildTranscriptWithTools(events []store.ConversationEvent, startedAt time.Time) []ToolTurn {
	turns := assembleTranscript(events, startedAt, true)
	if turns == nil {
		return []ToolTurn{}
	}
	for i := range turns {
		if turns[i].ToolCalls == nil {
			turns[i].ToolCalls = []PostCallToolCall{}
		}
		if turns[i].ToolResults == nil {
			turns[i].ToolResults = []PostCallToolResult{}
		}
	}
	return turns
}

// assembleTranscript é o montador único das falas. Com withTools, tool_call e tool_result viram
// itens da última fala do Agent (ou de uma fala sem texto, quando não há uma logo antes). O
// resultado não traz o ID da chamada (o evento tool_result não o guarda): casa pelo nome, na
// ordem em que as chamadas aconteceram.
func assembleTranscript(events []store.ConversationEvent, startedAt time.Time, withTools bool) []ToolTurn {
	var turns []ToolTurn
	var cur strings.Builder
	curRole := ""
	var curAt time.Time
	secsAt := func(t time.Time) float64 {
		secs := t.Sub(startedAt).Seconds()
		if secs < 0 {
			secs = 0
		}
		return float64(int(secs*10)) / 10
	}
	flush := func() {
		if curRole != "" {
			if msg := strings.TrimSpace(cur.String()); msg != "" {
				turns = append(turns, ToolTurn{PostCallTurn: PostCallTurn{Role: curRole, Message: msg, TimeInCallSecs: secsAt(curAt)}})
			}
		}
		cur.Reset()
		curRole = ""
	}
	// agentTurn devolve o índice da fala do Agent que recebe as ferramentas.
	agentTurn := func(at time.Time) int {
		if n := len(turns); n > 0 && turns[n-1].Role == "agent" {
			return n - 1
		}
		turns = append(turns, ToolTurn{PostCallTurn: PostCallTurn{Role: "agent", TimeInCallSecs: secsAt(at)}})
		return len(turns) - 1
	}
	type openCall struct {
		turn int
		id   string
	}
	open := map[string][]openCall{} // chamadas sem resultado, por nome da ferramenta
	callN := 0
	for _, ev := range events {
		role := ""
		switch ev.Type {
		case "caller_transcript":
			role = "user"
		case "agent_transcript":
			role = "agent"
		case "tool_call", "tool_result":
			flush()
			if !withTools {
				continue
			}
			var p struct {
				ID     string         `json:"id"`
				Name   string         `json:"name"`
				Args   map[string]any `json:"args"`
				Status string         `json:"status"`
				Error  string         `json:"error"`
			}
			_ = json.Unmarshal(ev.Payload, &p)
			if ev.Type == "tool_call" {
				callN++
				id := p.ID
				if id == "" {
					id = fmt.Sprintf("call_%d", callN)
				}
				idx := agentTurn(ev.CreatedAt)
				args := "{}"
				if b, err := json.Marshal(p.Args); err == nil && p.Args != nil {
					args = string(b)
				}
				turns[idx].ToolCalls = append(turns[idx].ToolCalls, PostCallToolCall{RequestID: id, ToolName: p.Name, ParamsAsJSON: args})
				open[p.Name] = append(open[p.Name], openCall{turn: idx, id: id})
				continue
			}
			idx, id := -1, ""
			if q := open[p.Name]; len(q) > 0 {
				idx, id = q[0].turn, q[0].id
				open[p.Name] = q[1:]
			} else {
				callN++
				idx, id = agentTurn(ev.CreatedAt), fmt.Sprintf("call_%d", callN)
			}
			value := p.Error
			if value == "" {
				value = p.Status
			}
			turns[idx].ToolResults = append(turns[idx].ToolResults, PostCallToolResult{
				RequestID: id, ToolName: p.Name, ResultValue: value,
				IsError: p.Error != "" || (p.Status != "" && p.Status != "success"),
			})
			continue
		case "procedure_activated", "interruption", "language_changed":
			flush()
			continue
		default:
			continue
		}
		var p struct {
			Text string `json:"text"`
		}
		if err := json.Unmarshal(ev.Payload, &p); err != nil || p.Text == "" {
			continue
		}
		if role != curRole {
			flush()
			curRole = role
			curAt = ev.CreatedAt
		}
		appendStreamDelta(&cur, p.Text)
	}
	flush()
	return turns
}

func renderTranscriptForAnalysis(turns []PostCallTurn) string {
	var sb strings.Builder
	for _, t := range turns {
		who := "Cliente"
		if t.Role == "agent" {
			who = "Agente"
		}
		sb.WriteString(who)
		sb.WriteString(": ")
		sb.WriteString(t.Message)
		sb.WriteString("\n")
	}
	out := sb.String()
	if len(out) > postCallMaxTranscript {
		// Mantém o início e o fim da conversa, que concentram identificação e desfecho.
		head := out[:postCallMaxTranscript/2]
		tail := out[len(out)-postCallMaxTranscript/2:]
		out = head + "\n[... trecho intermediário omitido ...]\n" + tail
	}
	return out
}

func buildAnalysisPrompt(pc store.PostCallConfig, turns []PostCallTurn) string {
	var sb strings.Builder
	sb.WriteString("Você é um analista de qualidade de atendimentos por voz. Analise a transcrição abaixo, entre um Agente de IA e um Cliente, e responda SOMENTE com um objeto JSON válido, sem markdown.\n\n")
	sb.WriteString("Formato exato da resposta:\n{\n")
	sb.WriteString(`  "call_summary_title": "título de 2 a 5 palavras com o assunto da conversa, no idioma da conversa, sem ponto final",` + "\n")
	sb.WriteString(`  "transcript_summary": "resumo objetivo da conversa em 2 a 4 frases, no idioma da conversa",` + "\n")
	sb.WriteString(`  "call_successful": "success" | "failure" | "unknown",` + "\n")
	sb.WriteString(`  "evaluation_criteria_results": { "<id do critério>": { "result": "success" | "failure" | "unknown", "rationale": "justificativa curta" } },` + "\n")
	sb.WriteString(`  "data_collection_results": { "<identificador>": { "value": <valor extraído ou null>, "rationale": "de onde o valor foi tirado" } }` + "\n}\n\n")
	sb.WriteString("Regras:\n")
	sb.WriteString("- Baseie-se apenas no que está na transcrição. Não invente dados.\n")
	sb.WriteString("- Critério: \"success\" se foi atendido, \"failure\" se foi violado, \"unknown\" se a transcrição não permite concluir ou o critério não se aplica.\n")
	sb.WriteString("- Dado não mencionado na conversa: value = null.\n")
	sb.WriteString("- Respeite o tipo de cada dado (string, boolean, integer, number). Quando houver lista de valores permitidos, use exatamente um deles ou null.\n")
	sb.WriteString("- \"call_successful\": o objetivo do cliente foi atendido de forma adequada?\n")
	sb.WriteString("- Inclua TODOS os ids de critérios e TODOS os identificadores de dados listados, mesmo que o resultado seja unknown/null.\n\n")

	if len(pc.EvaluationCriteria) > 0 {
		sb.WriteString("## CRITÉRIOS DE AVALIAÇÃO\n")
		for _, c := range pc.EvaluationCriteria {
			sb.WriteString(fmt.Sprintf("- id: %q | nome: %q\n  critério: %s\n", c.ID, c.Name, strings.TrimSpace(c.Prompt)))
		}
		sb.WriteString("\n")
	} else {
		sb.WriteString("## CRITÉRIOS DE AVALIAÇÃO\n(nenhum — devolva \"evaluation_criteria_results\": {})\n\n")
	}
	if len(pc.DataCollection) > 0 {
		sb.WriteString("## DADOS A COLETAR\n")
		for _, d := range pc.DataCollection {
			typ := d.Type
			if typ == "" {
				typ = "string"
			}
			sb.WriteString(fmt.Sprintf("- identificador: %q | tipo: %s\n  descrição: %s\n", d.Identifier, typ, strings.TrimSpace(d.Description)))
			if len(d.Enum) > 0 {
				enumJSON, _ := json.Marshal(d.Enum)
				sb.WriteString(fmt.Sprintf("  valores permitidos: %s\n", enumJSON))
			}
		}
		sb.WriteString("\n")
	} else {
		sb.WriteString("## DADOS A COLETAR\n(nenhum — devolva \"data_collection_results\": {})\n\n")
	}
	sb.WriteString("## TRANSCRIÇÃO\n")
	sb.WriteString(renderTranscriptForAnalysis(turns))
	return sb.String()
}

type rawAnalysis struct {
	CallSummaryTitle          string `json:"call_summary_title"`
	TranscriptSummary         string `json:"transcript_summary"`
	CallSuccessful            string `json:"call_successful"`
	EvaluationCriteriaResults map[string]struct {
		Result    string `json:"result"`
		Rationale string `json:"rationale"`
	} `json:"evaluation_criteria_results"`
	DataCollectionResults map[string]struct {
		Value     any    `json:"value"`
		Rationale string `json:"rationale"`
	} `json:"data_collection_results"`
}

func normalizeResult(s string) string {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "success", "sucesso", "true":
		return "success"
	case "failure", "fail", "falha", "false":
		return "failure"
	}
	return "unknown"
}

// coerceCollectedValue ajusta o valor extraído ao tipo e à lista de valores permitidos do item.
func coerceCollectedValue(item store.DataCollectionItem, v any) any {
	if v == nil {
		return nil
	}
	if s, ok := v.(string); ok {
		s = strings.TrimSpace(s)
		if s == "" || strings.EqualFold(s, "null") {
			return nil
		}
		v = s
	}
	switch item.Type {
	case "boolean":
		switch tv := v.(type) {
		case bool:
			return tv
		case string:
			switch strings.ToLower(tv) {
			case "true", "sim", "yes":
				return true
			case "false", "não", "nao", "no":
				return false
			}
		}
		return nil
	case "integer", "number":
		var f float64
		switch tv := v.(type) {
		case float64:
			f = tv
		case string:
			parsed, err := strconv.ParseFloat(strings.ReplaceAll(tv, ",", "."), 64)
			if err != nil {
				return nil
			}
			f = parsed
		default:
			return nil
		}
		if item.Type == "integer" {
			return int64(f)
		}
		return f
	default:
		s, ok := v.(string)
		if !ok {
			s = fmt.Sprintf("%v", v)
		}
		if len(item.Enum) > 0 {
			for _, allowed := range item.Enum {
				if strings.EqualFold(strings.TrimSpace(allowed), s) {
					return allowed
				}
			}
			return nil
		}
		return s
	}
}

// cleanCallTitle limita o título gerado a uma linha curta, sem aspas nem ponto final.
func cleanCallTitle(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	s = strings.Trim(s, "\"'“”. ")
	if r := []rune(s); len(r) > 60 {
		s = strings.TrimSpace(string(r[:60]))
	}
	return s
}

// parseAnalysis valida a resposta do modelo e garante uma entrada por critério/dado configurado.
func parseAnalysis(pc store.PostCallConfig, modelText string) (PostCallAnalysis, error) {
	text := strings.TrimSpace(modelText)
	if i := strings.Index(text, "{"); i > 0 {
		text = text[i:]
	}
	if j := strings.LastIndex(text, "}"); j >= 0 && j < len(text)-1 {
		text = text[:j+1]
	}
	var raw rawAnalysis
	if err := json.Unmarshal([]byte(text), &raw); err != nil {
		return PostCallAnalysis{}, fmt.Errorf("resposta do modelo de análise não é JSON válido: %w", err)
	}

	out := PostCallAnalysis{
		EvaluationCriteriaResults: map[string]EvaluationResult{},
		DataCollectionResults:     map[string]DataCollectionResult{},
		TranscriptSummary:         strings.TrimSpace(raw.TranscriptSummary),
		CallSummaryTitle:          cleanCallTitle(raw.CallSummaryTitle),
	}
	successes, failures := 0, 0
	for _, c := range pc.EvaluationCriteria {
		r := raw.EvaluationCriteriaResults[c.ID]
		res := EvaluationResult{CriteriaID: c.ID, Result: normalizeResult(r.Result), Rationale: strings.TrimSpace(r.Rationale)}
		switch res.Result {
		case "success":
			successes++
		case "failure":
			failures++
		}
		out.EvaluationCriteriaResults[c.ID] = res
	}
	for _, d := range pc.DataCollection {
		r := raw.DataCollectionResults[d.Identifier]
		out.DataCollectionResults[d.Identifier] = DataCollectionResult{
			DataCollectionID: d.Identifier,
			Value:            coerceCollectedValue(d, r.Value),
			Rationale:        strings.TrimSpace(r.Rationale),
		}
	}
	// Com critérios configurados, o sucesso da chamada deriva deles: qualquer falha reprova;
	// critérios "unknown" (não se aplicam à conversa) não impedem o sucesso dos demais.
	// Sem critérios, vale o julgamento geral do modelo.
	switch {
	case failures > 0:
		out.CallSuccessful = "failure"
	case successes > 0:
		out.CallSuccessful = "success"
	case len(pc.EvaluationCriteria) > 0:
		out.CallSuccessful = "unknown"
	default:
		out.CallSuccessful = normalizeResult(raw.CallSuccessful)
	}
	return out, nil
}

// Analyze executa a análise da transcrição no modelo de texto.
func (a *PostCallAnalyzer) Analyze(ctx context.Context, pc store.PostCallConfig, turns []PostCallTurn) (PostCallAnalysis, error) {
	if !a.Configured() {
		return PostCallAnalysis{}, errors.New("modelo de análise não configurado (GEMINI_API_KEY ausente)")
	}
	model := strings.TrimSpace(a.Model)
	if model == "" {
		model = DefaultPostCallModel
	}
	endpoint := a.Endpoint
	if endpoint == "" {
		endpoint = geminiGenerateEndpoint
	}
	body, _ := json.Marshal(map[string]any{
		"contents": []map[string]any{
			{"role": "user", "parts": []map[string]any{{"text": buildAnalysisPrompt(pc, turns)}}},
		},
		"generationConfig": map[string]any{
			"temperature":      0,
			"responseMimeType": "application/json",
		},
	})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		fmt.Sprintf("%s/%s:generateContent", strings.TrimRight(endpoint, "/"), url.PathEscape(model)), bytes.NewReader(body))
	if err != nil {
		return PostCallAnalysis{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("x-goog-api-key", strings.TrimSpace(a.APIKey))

	client := a.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: 90 * time.Second}
	}
	resp, err := client.Do(req)
	if err != nil {
		return PostCallAnalysis{}, err
	}
	defer resp.Body.Close()
	respBody, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if resp.StatusCode >= 300 {
		snippet := string(respBody)
		if len(snippet) > 400 {
			snippet = snippet[:400]
		}
		return PostCallAnalysis{}, fmt.Errorf("modelo de análise %s respondeu HTTP %d: %s", model, resp.StatusCode, snippet)
	}
	var parsed struct {
		Candidates []struct {
			Content struct {
				Parts []struct {
					Text string `json:"text"`
				} `json:"parts"`
			} `json:"content"`
		} `json:"candidates"`
	}
	if err := json.Unmarshal(respBody, &parsed); err != nil {
		return PostCallAnalysis{}, fmt.Errorf("resposta inesperada do modelo de análise: %w", err)
	}
	var text strings.Builder
	for _, c := range parsed.Candidates {
		for _, p := range c.Content.Parts {
			text.WriteString(p.Text)
		}
		break
	}
	if strings.TrimSpace(text.String()) == "" {
		return PostCallAnalysis{}, errors.New("modelo de análise devolveu resposta vazia")
	}
	out, err := parseAnalysis(pc, text.String())
	if err != nil {
		return PostCallAnalysis{}, err
	}
	out.Model = model
	return out, nil
}

// emptyAnalysis devolve o resultado "unknown" com uma entrada por critério/dado configurado.
func emptyAnalysis(pc store.PostCallConfig, errMsg string) PostCallAnalysis {
	out := PostCallAnalysis{
		EvaluationCriteriaResults: map[string]EvaluationResult{},
		DataCollectionResults:     map[string]DataCollectionResult{},
		CallSuccessful:            "unknown",
		Error:                     errMsg,
	}
	for _, c := range pc.EvaluationCriteria {
		out.EvaluationCriteriaResults[c.ID] = EvaluationResult{CriteriaID: c.ID, Result: "unknown"}
	}
	for _, d := range pc.DataCollection {
		out.DataCollectionResults[d.Identifier] = DataCollectionResult{DataCollectionID: d.Identifier}
	}
	return out
}

// signPostCallWebhook gera o cabeçalho de assinatura no formato ElevenLabs:
// "t=<unix>,v0=<hmac-sha256 hex de '<unix>.<corpo>'>".
func signPostCallWebhook(secret string, ts int64, body []byte) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(strconv.FormatInt(ts, 10)))
	mac.Write([]byte("."))
	mac.Write(body)
	return fmt.Sprintf("t=%d,v0=%s", ts, hex.EncodeToString(mac.Sum(nil)))
}

// buildPostCallWebhookPayload monta o corpo no formato do webhook post_call_transcription da ElevenLabs.
func buildPostCallWebhookPayload(conv store.Conversation, agentName string, turns []PostCallTurn, analysis PostCallAnalysis, vars map[string]string, now time.Time) map[string]any {
	if turns == nil {
		turns = []PostCallTurn{}
	}
	if vars == nil {
		vars = map[string]string{}
	}
	durSecs := int64(0)
	if conv.DurationMs != nil {
		durSecs = *conv.DurationMs / 1000
	}
	return map[string]any{
		"type":            "post_call_transcription",
		"event_timestamp": now.Unix(),
		"data": map[string]any{
			"agent_id":        ids.Encode(ids.Agent, conv.AgentID),
			"agent_name":      agentName,
			"conversation_id": ids.Encode(ids.Conversation, conv.ID),
			"status":          "done",
			"transcript":      turns,
			"metadata": map[string]any{
				"start_time_unix_secs": conv.StartedAt.Unix(),
				"call_duration_secs":   durSecs,
				"cost_usd":             conv.CostUSD,
				"cost_brl":             conv.CostBRL,
				"termination_reason":   conv.EndedReason,
				"is_test":              conv.IsTest,
				"provider":             conv.Provider,
				"model":                conv.Model,
				"phone_call": map[string]any{
					"direction":       conv.Direction,
					"external_number": conv.FromNumber,
					"agent_number":    conv.ToNumber,
				},
			},
			"analysis": analysis,
			"conversation_initiation_client_data": map[string]any{
				"dynamic_variables": vars,
			},
		},
	}
}

func (rt *Runtime) sendPostCallWebhook(ctx context.Context, pc store.PostCallConfig, payload map[string]any) (int, error) {
	body, err := json.Marshal(payload)
	if err != nil {
		return 0, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimSpace(pc.WebhookURL), bytes.NewReader(body))
	if err != nil {
		return 0, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "VoiceAgentRuntime/1.0")
	if secret := strings.TrimSpace(pc.WebhookSecret); secret != "" {
		req.Header.Set("ElevenLabs-Signature", signPostCallWebhook(secret, time.Now().Unix(), body))
	}
	client := &http.Client{Timeout: 20 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode >= 300 {
		return resp.StatusCode, fmt.Errorf("webhook respondeu HTTP %d", resp.StatusCode)
	}
	return resp.StatusCode, nil
}

// runPostCall roda em background após o fim da Conversation: analisa a transcrição, grava o
// resultado em conversations.metadata.analysis e dispara o webhook pós-chamada.
func (rt *Runtime) runPostCall(orgID, convID, agentName string, pc store.PostCallConfig) {
	defer func() {
		if r := recover(); r != nil && rt.Log != nil {
			rt.Log.Error("post_call_panic", "conversation_id", convID, "panic", fmt.Sprint(r))
		}
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()

	conv, events, err := rt.Store.GetConversation(ctx, orgID, convID)
	if err != nil {
		if rt.Log != nil {
			rt.Log.Warn("post_call_load_failed", "conversation_id", convID, "error", err)
		}
		return
	}
	turns := buildPostCallTranscript(events, conv.StartedAt)

	var analysis PostCallAnalysis
	needsAnalysis := len(pc.DataCollection) > 0 || len(pc.EvaluationCriteria) > 0
	switch {
	case len(turns) == 0:
		analysis = emptyAnalysis(pc, "")
	case !needsAnalysis && !rt.PostCall.Configured():
		analysis = emptyAnalysis(pc, "")
	default:
		analysis, err = rt.PostCall.Analyze(ctx, pc, turns)
		if err != nil {
			if rt.Log != nil {
				rt.Log.Warn("post_call_analysis_failed", "conversation_id", convID, "error", err)
			}
			analysis = emptyAnalysis(pc, err.Error())
		}
	}
	analysis.AnalyzedAt = time.Now().UTC().Format(time.RFC3339)

	rawAnalysis, _ := json.Marshal(analysis)
	if _, err := rt.Store.Pool.Exec(ctx,
		`UPDATE conversations SET metadata = COALESCE(metadata, '{}'::jsonb) || jsonb_build_object('analysis', $3::jsonb)
		 WHERE organization_id = $1 AND id = $2`, orgID, convID, string(rawAnalysis)); err != nil && rt.Log != nil {
		rt.Log.Warn("post_call_save_failed", "conversation_id", convID, "error", err)
	}
	_ = rt.Store.RecordEvent(ctx, orgID, convID, "post_call_analysis", map[string]any{
		"call_successful": analysis.CallSuccessful,
		"model":           analysis.Model,
		"error":           analysis.Error,
	})

	if strings.TrimSpace(pc.WebhookURL) == "" {
		return
	}
	vars := map[string]string{}
	_ = json.Unmarshal(conv.Variables, &vars)
	payload := buildPostCallWebhookPayload(conv, agentName, turns, analysis, vars, time.Now())
	var status int
	var sendErr error
	for attempt := 0; attempt < 3; attempt++ {
		if attempt > 0 {
			time.Sleep(time.Duration(attempt) * 2 * time.Second)
		}
		status, sendErr = rt.sendPostCallWebhook(ctx, pc, payload)
		if sendErr == nil {
			break
		}
	}
	evPayload := map[string]any{"status_code": status, "success": sendErr == nil}
	if sendErr != nil {
		evPayload["error"] = sendErr.Error()
		if rt.Log != nil {
			rt.Log.Warn("post_call_webhook_failed", "conversation_id", convID, "error", sendErr)
		}
	}
	_ = rt.Store.RecordEvent(ctx, orgID, convID, "post_call_webhook", evPayload)
}
