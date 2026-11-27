package runtime

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"voiceagent/internal/store"
)

func ev(typ, text string, at time.Time) store.ConversationEvent {
	payload, _ := json.Marshal(map[string]any{"text": text})
	return store.ConversationEvent{Type: typ, Payload: payload, CreatedAt: at}
}

func TestBuildPostCallTranscript(t *testing.T) {
	start := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	events := []store.ConversationEvent{
		{Type: "first_message_sent", Payload: []byte(`{"text":"ignorado"}`), CreatedAt: start},
		ev("agent_transcript", "Central Affix,", start.Add(1*time.Second)),
		ev("agent_transcript", " sou a Clara.", start.Add(2*time.Second)),
		ev("caller_transcript", "Quero a segunda via", start.Add(5*time.Second)),
		ev("caller_transcript", " do boleto.", start.Add(6*time.Second)),
		ev("agent_transcript", "Vou verificar.", start.Add(8*time.Second)),
		{Type: "tool_call", Payload: []byte(`{"name":"consultar_cpf"}`), CreatedAt: start.Add(9 * time.Second)},
		ev("agent_transcript", "Encontrei seu cadastro.", start.Add(12*time.Second)),
		ev("caller_transcript", "   ", start.Add(13*time.Second)),
	}
	turns := buildPostCallTranscript(events, start)
	want := []PostCallTurn{
		{Role: "agent", Message: "Central Affix, sou a Clara.", TimeInCallSecs: 1},
		{Role: "user", Message: "Quero a segunda via do boleto.", TimeInCallSecs: 5},
		{Role: "agent", Message: "Vou verificar.", TimeInCallSecs: 8},
		{Role: "agent", Message: "Encontrei seu cadastro.", TimeInCallSecs: 12},
	}
	if len(turns) != len(want) {
		t.Fatalf("esperava %d falas, veio %d: %#v", len(want), len(turns), turns)
	}
	for i := range want {
		if turns[i] != want[i] {
			t.Errorf("fala %d = %#v; esperava %#v", i, turns[i], want[i])
		}
	}
	if got := buildPostCallTranscript(nil, start); len(got) != 0 {
		t.Fatalf("sem eventos deveria dar transcrição vazia, veio %#v", got)
	}
}

var testPostCallCfg = store.PostCallConfig{
	DataCollection: []store.DataCollectionItem{
		{Identifier: "Cpf", Type: "string", Description: "CPF informado, apenas números"},
		{Identifier: "Status_chamada", Type: "string", Description: "Desfecho", Enum: []string{"Retido", "Solicitação de cancelamento"}},
		{Identifier: "qtd_boletos", Type: "integer", Description: "Quantidade de boletos enviados"},
		{Identifier: "titular", Type: "boolean", Description: "Quem ligou é o titular?"},
	},
	EvaluationCriteria: []store.EvaluationCriterion{
		{ID: "confirmacao_de_dados", Name: "Confirmação de Dados", Prompt: "Agente confirmou o CPF."},
		{ID: "transferencia", Name: "Transferência", Prompt: "Só transferiu quando necessário."},
	},
}

func TestParseAnalysis(t *testing.T) {
	modelText := "```json\n" + `{
	  "call_summary_title": " \"Segunda via   de boleto.\" ",
	  "transcript_summary": " Cliente pediu segunda via. ",
	  "call_successful": "success",
	  "evaluation_criteria_results": {
	    "confirmacao_de_dados": {"result": "SUCCESS", "rationale": "Confirmou."},
	    "inventado": {"result": "failure", "rationale": "não configurado"}
	  },
	  "data_collection_results": {
	    "Cpf": {"value": "12345678901", "rationale": "dito pelo cliente"},
	    "Status_chamada": {"value": "retido", "rationale": "desistiu"},
	    "qtd_boletos": {"value": "2", "rationale": ""},
	    "titular": {"value": "sim", "rationale": ""}
	  }
	}` + "\n```"
	got, err := parseAnalysis(testPostCallCfg, modelText)
	if err != nil {
		t.Fatal(err)
	}
	if got.CallSummaryTitle != "Segunda via de boleto" {
		t.Errorf("título = %q", got.CallSummaryTitle)
	}
	if got.TranscriptSummary != "Cliente pediu segunda via." {
		t.Errorf("resumo = %q", got.TranscriptSummary)
	}
	if len(got.EvaluationCriteriaResults) != 2 {
		t.Fatalf("deveria ter exatamente os 2 critérios configurados: %#v", got.EvaluationCriteriaResults)
	}
	if got.EvaluationCriteriaResults["confirmacao_de_dados"].Result != "success" {
		t.Errorf("confirmacao_de_dados = %#v", got.EvaluationCriteriaResults["confirmacao_de_dados"])
	}
	if got.EvaluationCriteriaResults["transferencia"].Result != "unknown" {
		t.Errorf("critério ausente na resposta deveria ser unknown: %#v", got.EvaluationCriteriaResults["transferencia"])
	}
	// Um sucesso + um unknown (critério que não se aplica): a chamada conta como sucesso.
	if got.CallSuccessful != "success" {
		t.Errorf("call_successful = %q; esperava success", got.CallSuccessful)
	}
	allUnknown, _ := parseAnalysis(testPostCallCfg, `{"call_successful":"success","evaluation_criteria_results":{}}`)
	if allUnknown.CallSuccessful != "unknown" {
		t.Errorf("todos os critérios unknown: call_successful = %q; esperava unknown", allUnknown.CallSuccessful)
	}
	dc := got.DataCollectionResults
	if dc["Cpf"].Value != "12345678901" {
		t.Errorf("Cpf = %#v", dc["Cpf"].Value)
	}
	if dc["Status_chamada"].Value != "Retido" {
		t.Errorf("enum deveria normalizar para o valor permitido: %#v", dc["Status_chamada"].Value)
	}
	if dc["qtd_boletos"].Value != int64(2) {
		t.Errorf("qtd_boletos = %#v", dc["qtd_boletos"].Value)
	}
	if dc["titular"].Value != true {
		t.Errorf("titular = %#v", dc["titular"].Value)
	}

	// Qualquer falha derruba a chamada; todos sucesso = sucesso.
	fail, _ := parseAnalysis(testPostCallCfg, `{"evaluation_criteria_results":{"confirmacao_de_dados":{"result":"success"},"transferencia":{"result":"failure"}}}`)
	if fail.CallSuccessful != "failure" {
		t.Errorf("call_successful = %q; esperava failure", fail.CallSuccessful)
	}
	ok, _ := parseAnalysis(testPostCallCfg, `{"evaluation_criteria_results":{"confirmacao_de_dados":{"result":"success"},"transferencia":{"result":"success"}}}`)
	if ok.CallSuccessful != "success" {
		t.Errorf("call_successful = %q; esperava success", ok.CallSuccessful)
	}
	// Valor fora da lista permitida e dado ausente viram null.
	off, _ := parseAnalysis(testPostCallCfg, `{"data_collection_results":{"Status_chamada":{"value":"Outro"}}}`)
	if off.DataCollectionResults["Status_chamada"].Value != nil || off.DataCollectionResults["Cpf"].Value != nil {
		t.Errorf("esperava null: %#v", off.DataCollectionResults)
	}
	// Sem critérios, vale o julgamento do modelo.
	noCrit, _ := parseAnalysis(store.PostCallConfig{}, `{"call_successful":"failure"}`)
	if noCrit.CallSuccessful != "failure" {
		t.Errorf("call_successful = %q", noCrit.CallSuccessful)
	}
	if _, err := parseAnalysis(testPostCallCfg, "não sou json"); err == nil {
		t.Error("resposta inválida deveria falhar")
	}
}

func TestAnalyzeCallsModel(t *testing.T) {
	var gotPath, gotKey, gotPrompt string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath, gotKey = r.URL.Path, r.Header.Get("x-goog-api-key")
		var body struct {
			Contents []struct {
				Parts []struct {
					Text string `json:"text"`
				} `json:"parts"`
			} `json:"contents"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		gotPrompt = body.Contents[0].Parts[0].Text
		inner := `{"transcript_summary":"ok","evaluation_criteria_results":{"confirmacao_de_dados":{"result":"success","rationale":"r"},"transferencia":{"result":"success","rationale":"r"}},"data_collection_results":{"Cpf":{"value":"1","rationale":"r"}}}`
		_ = json.NewEncoder(w).Encode(map[string]any{
			"candidates": []map[string]any{{"content": map[string]any{"parts": []map[string]any{{"text": inner}}}}},
		})
	}))
	defer srv.Close()

	a := &PostCallAnalyzer{APIKey: "k", Model: "modelo-x", Endpoint: srv.URL}
	turns := []PostCallTurn{{Role: "user", Message: "Meu CPF é 1"}, {Role: "agent", Message: "Certo"}}
	got, err := a.Analyze(context.Background(), testPostCallCfg, turns)
	if err != nil {
		t.Fatal(err)
	}
	if gotPath != "/modelo-x:generateContent" || gotKey != "k" {
		t.Errorf("requisição inesperada: path=%q key=%q", gotPath, gotKey)
	}
	for _, want := range []string{"Cliente: Meu CPF é 1", "Agente: Certo", `"confirmacao_de_dados"`, `"Status_chamada"`, "Solicitação de cancelamento"} {
		if !strings.Contains(gotPrompt, want) {
			t.Errorf("prompt deveria conter %q", want)
		}
	}
	if got.CallSuccessful != "success" || got.Model != "modelo-x" || got.DataCollectionResults["Cpf"].Value != "1" {
		t.Errorf("análise inesperada: %#v", got)
	}

	// Erro HTTP do modelo vira erro; sem chave nem tenta.
	bad := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { http.Error(w, "quota", 429) }))
	defer bad.Close()
	if _, err := (&PostCallAnalyzer{APIKey: "k", Endpoint: bad.URL}).Analyze(context.Background(), testPostCallCfg, turns); err == nil {
		t.Error("HTTP 429 deveria virar erro")
	}
	if _, err := (&PostCallAnalyzer{}).Analyze(context.Background(), testPostCallCfg, turns); err == nil {
		t.Error("sem API key deveria falhar")
	}
	var nilAnalyzer *PostCallAnalyzer
	if nilAnalyzer.Configured() {
		t.Error("analyzer nil não está configurado")
	}
}

func TestPostCallWebhookPayloadAndSignature(t *testing.T) {
	dur := int64(22_500)
	conv := store.Conversation{
		ID: "conv1", AgentID: "agent1", StartedAt: time.Unix(1_700_000_000, 0), DurationMs: &dur,
		EndedReason: "agent_ended", Direction: "inbound", FromNumber: "+5511999990000", ToNumber: "+551130000000",
	}
	analysis := emptyAnalysis(testPostCallCfg, "")
	payload := buildPostCallWebhookPayload(conv, "Clara", nil, analysis, nil, time.Unix(1_700_000_100, 0))

	raw, _ := json.Marshal(payload)
	var decoded struct {
		Type           string `json:"type"`
		EventTimestamp int64  `json:"event_timestamp"`
		Data           struct {
			AgentID        string         `json:"agent_id"`
			ConversationID string         `json:"conversation_id"`
			Status         string         `json:"status"`
			Transcript     []PostCallTurn `json:"transcript"`
			Metadata       struct {
				CallDurationSecs  int64  `json:"call_duration_secs"`
				TerminationReason string `json:"termination_reason"`
			} `json:"metadata"`
			Analysis struct {
				CallSuccessful            string                          `json:"call_successful"`
				EvaluationCriteriaResults map[string]EvaluationResult     `json:"evaluation_criteria_results"`
				DataCollectionResults     map[string]DataCollectionResult `json:"data_collection_results"`
			} `json:"analysis"`
			ClientData struct {
				DynamicVariables map[string]string `json:"dynamic_variables"`
			} `json:"conversation_initiation_client_data"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatal(err)
	}
	d := decoded.Data
	if decoded.Type != "post_call_transcription" || decoded.EventTimestamp != 1_700_000_100 ||
		d.AgentID != "agent1" || d.ConversationID != "conv1" || d.Status != "done" ||
		d.Metadata.CallDurationSecs != 22 || d.Metadata.TerminationReason != "agent_ended" {
		t.Fatalf("payload inesperado: %s", raw)
	}
	if d.Transcript == nil || d.ClientData.DynamicVariables == nil {
		t.Fatalf("transcript e dynamic_variables devem ser [] / {} e nunca null: %s", raw)
	}
	if d.Analysis.CallSuccessful != "unknown" || len(d.Analysis.EvaluationCriteriaResults) != 2 || len(d.Analysis.DataCollectionResults) != 4 {
		t.Fatalf("analysis inesperada: %s", raw)
	}

	// Assinatura no formato ElevenLabs: t=<ts>,v0=hmac_sha256("<ts>.<body>").
	body := []byte(`{"a":1}`)
	sig := signPostCallWebhook("segredo", 1700000000, body)
	mac := hmac.New(sha256.New, []byte("segredo"))
	mac.Write([]byte("1700000000." + string(body)))
	if want := "t=1700000000,v0=" + hex.EncodeToString(mac.Sum(nil)); sig != want {
		t.Fatalf("assinatura = %q; esperava %q", sig, want)
	}
}

func TestSendPostCallWebhook(t *testing.T) {
	var gotSig, gotCT string
	var gotBody []byte
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotSig, gotCT = r.Header.Get("ElevenLabs-Signature"), r.Header.Get("Content-Type")
		gotBody, _ = io.ReadAll(r.Body)
		w.WriteHeader(200)
	}))
	defer srv.Close()

	rt := &Runtime{}
	status, err := rt.sendPostCallWebhook(context.Background(), store.PostCallConfig{WebhookURL: srv.URL, WebhookSecret: "s"}, map[string]any{"type": "post_call_transcription"})
	if err != nil || status != 200 {
		t.Fatalf("status=%d err=%v", status, err)
	}
	if gotCT != "application/json" || !strings.HasPrefix(gotSig, "t=") || !strings.Contains(gotSig, ",v0=") {
		t.Errorf("cabeçalhos inesperados: ct=%q sig=%q", gotCT, gotSig)
	}
	if !strings.Contains(string(gotBody), "post_call_transcription") {
		t.Errorf("corpo inesperado: %s", gotBody)
	}

	fail := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(500) }))
	defer fail.Close()
	if status, err := rt.sendPostCallWebhook(context.Background(), store.PostCallConfig{WebhookURL: fail.URL}, map[string]any{}); err == nil || status != 500 {
		t.Errorf("HTTP 500 deveria virar erro (status=%d err=%v)", status, err)
	}
}

func TestPostCallEnabled(t *testing.T) {
	if postCallEnabled(nil) || postCallEnabled(&store.PostCallConfig{}) || postCallEnabled(&store.PostCallConfig{WebhookSecret: "x"}) {
		t.Error("configuração vazia não deve habilitar o pós-chamada")
	}
	if !postCallEnabled(&store.PostCallConfig{WebhookURL: "https://x"}) || !postCallEnabled(&testPostCallCfg) {
		t.Error("webhook ou itens configurados devem habilitar o pós-chamada")
	}
}

// TestAnalyzeLive chama o Gemini de verdade; só roda com POSTCALL_LIVE_KEY definido.
func TestAnalyzeLive(t *testing.T) {
	key := os.Getenv("POSTCALL_LIVE_KEY")
	if key == "" {
		t.Skip("POSTCALL_LIVE_KEY não definido")
	}
	a := &PostCallAnalyzer{APIKey: key, Model: os.Getenv("POSTCALL_LIVE_MODEL")}
	turns := []PostCallTurn{
		{Role: "agent", Message: "Central Affix, sou a Clara. Como posso te ajudar?"},
		{Role: "user", Message: "Oi, eu quero cancelar meu plano, tá muito caro."},
		{Role: "agent", Message: "Entendo. Pode me informar seu CPF, por favor?"},
		{Role: "user", Message: "É um dois três, quatro cinco seis, sete oito nove, zero um."},
		{Role: "agent", Message: "Confirmando: um dois três, quatro cinco seis, sete oito nove, zero um. Está correto?"},
		{Role: "user", Message: "Isso. Sou eu mesmo o titular."},
		{Role: "agent", Message: "Consigo te oferecer vinte por cento de desconto por seis meses. Aceita continuar com a gente?"},
		{Role: "user", Message: "Ah, assim eu fico. Pode aplicar."},
		{Role: "agent", Message: "Desconto aplicado. Obrigada e tenha um ótimo dia!"},
	}
	got, err := a.Analyze(context.Background(), testPostCallCfg, turns)
	if err != nil {
		t.Fatal(err)
	}
	out, _ := json.MarshalIndent(got, "", "  ")
	t.Logf("análise real:\n%s", out)
	if got.DataCollectionResults["Cpf"].Value != "12345678901" {
		t.Errorf("Cpf = %#v", got.DataCollectionResults["Cpf"].Value)
	}
	if got.DataCollectionResults["Status_chamada"].Value != "Retido" {
		t.Errorf("Status_chamada = %#v", got.DataCollectionResults["Status_chamada"].Value)
	}
	if got.DataCollectionResults["titular"].Value != true {
		t.Errorf("titular = %#v", got.DataCollectionResults["titular"].Value)
	}
	if got.EvaluationCriteriaResults["confirmacao_de_dados"].Result != "success" {
		t.Errorf("confirmacao_de_dados = %#v", got.EvaluationCriteriaResults["confirmacao_de_dados"])
	}
	if got.TranscriptSummary == "" {
		t.Error("resumo vazio")
	}
}
