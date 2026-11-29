package langfuse

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func sampleTrace() Trace {
	start := time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)
	return Trace{
		ID: "ee216b271b13488f95847f77e31c7e63", Name: "Livia", Start: start, End: start.Add(time.Minute),
		Environment: "production", Release: "agtvrsn_abc", UserID: "+5511", Tags: []string{"agente:Livia", "falha"},
		Metadata: map[string]any{"conversation_id": "conv_x", "custo_usd": 0.9},
		Input:    "Oi", Output: "Resumo",
		Observations: []Observation{
			{ID: "0000000000000064", Type: TypeGeneration, Name: "resposta do agente", Start: start.Add(time.Second),
				CompletionStart: start.Add(1800 * time.Millisecond), End: start.Add(3 * time.Second),
				Input: "Oi", Output: "Olá", Model: "gpt-live-1.1", Level: LevelDefault,
				Usage: map[string]int64{"input": 100, "output": 20, "total": 120, "cached": 40}, CostUSD: 0.9,
				Metadata: map[string]any{"latencia_ms": int64(800)}},
			{ID: "0000000000000065", Type: TypeSpan, Name: "ferramenta: x", Start: start.Add(4 * time.Second), End: start.Add(5 * time.Second),
				Input: map[string]any{"cpf": "1"}, Level: LevelError, StatusMessage: "HTTP 500"},
			{ID: "0000000000000066", Type: TypeEvent, Name: "interrupção", Start: start.Add(6 * time.Second)},
		},
		Scores: []Score{{ID: "s1", Name: "latencia_media_ms", Value: 800}, {ID: "s2", Name: "resultado_da_chamada", Text: "success"}},
	}
}

func attrsOf(span map[string]any) map[string]any {
	out := map[string]any{}
	for _, a := range span["attributes"].([]any) {
		m := a.(map[string]any)
		v := m["value"].(map[string]any)
		if s, ok := v["stringValue"]; ok {
			out[m["key"].(string)] = s
		} else {
			out[m["key"].(string)] = v
		}
	}
	return out
}

func TestSendPostsOTLPAndScores(t *testing.T) {
	var otlp map[string]any
	var scores []map[string]any
	var auth, version string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		switch r.URL.Path {
		case "/api/public/otel/v1/traces":
			auth, version = r.Header.Get("Authorization"), r.Header.Get("x-langfuse-ingestion-version")
			_ = json.Unmarshal(body, &otlp)
			w.Write([]byte(`{}`))
		case "/api/public/scores":
			_ = json.Unmarshal(body, &scores)
			w.WriteHeader(http.StatusAccepted)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	c := &Client{Cfg: Config{Host: srv.URL + "/", PublicKey: "pk", SecretKey: "sk"}}
	if err := c.Send(context.Background(), sampleTrace()); err != nil {
		t.Fatal(err)
	}
	if auth != "Basic cGs6c2s=" || version != "4" {
		t.Errorf("cabeçalhos: %q %q", auth, version)
	}

	spans := otlp["resourceSpans"].([]any)[0].(map[string]any)["scopeSpans"].([]any)[0].(map[string]any)["spans"].([]any)
	if len(spans) != 4 {
		t.Fatalf("queria raiz + 3 observações, veio %d", len(spans))
	}
	root := spans[0].(map[string]any)
	if root["spanId"] != rootSpanID || root["parentSpanId"] != nil || root["traceId"] != "ee216b271b13488f95847f77e31c7e63" {
		t.Errorf("raiz: %v", root)
	}
	for i, s := range spans {
		sp := s.(map[string]any)
		a := attrsOf(sp)
		// Atributos do trace em todos os spans.
		if a["langfuse.trace.name"] != "Livia" || a["langfuse.environment"] != "production" || a["user.id"] != "+5511" ||
			a["langfuse.trace.metadata.conversation_id"] != "conv_x" || a["langfuse.release"] != "agtvrsn_abc" {
			t.Errorf("span %d sem atributos do trace: %v", i, a)
		}
		if i > 0 && sp["parentSpanId"] != rootSpanID {
			t.Errorf("span %d sem pai", i)
		}
		if _, ok := sp["startTimeUnixNano"].(string); !ok {
			t.Errorf("span %d: tempo deve ser string", i)
		}
	}
	gen := attrsOf(spans[1].(map[string]any))
	if gen["langfuse.observation.type"] != "generation" || gen["langfuse.observation.model.name"] != "gpt-live-1.1" ||
		gen["langfuse.observation.cost_details"] != `{"total":0.9}` ||
		gen["langfuse.observation.usage_details"] != `{"cache_read_input_tokens":40,"input":60,"output":20,"total":120}` ||
		gen["langfuse.observation.completion_start_time"] != "2026-11-29T12:00:01.8Z" ||
		gen["langfuse.observation.input"] != "Oi" || gen["langfuse.observation.metadata.latencia_ms"] != "800" {
		t.Errorf("generation: %v", gen)
	}
	tool := attrsOf(spans[2].(map[string]any))
	if tool["langfuse.observation.level"] != "ERROR" || tool["langfuse.observation.status_message"] != "HTTP 500" || tool["langfuse.observation.input"] != `{"cpf":"1"}` {
		t.Errorf("ferramenta: %v", tool)
	}
	if ev := spans[3].(map[string]any); ev["startTimeUnixNano"] != ev["endTimeUnixNano"] {
		t.Errorf("evento deve ter duração zero: %v", ev)
	}

	if len(scores) != 2 || scores[0]["dataType"] != "NUMERIC" || scores[0]["value"] != 800.0 ||
		scores[1]["dataType"] != "CATEGORICAL" || scores[1]["value"] != "success" || scores[1]["traceId"] != "ee216b271b13488f95847f77e31c7e63" {
		t.Errorf("notas: %v", scores)
	}
}

func TestSendAndPingReportErrors(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/public/projects" {
			if u, p, _ := r.BasicAuth(); u == "pk" && p == "sk" {
				w.Write([]byte(`{"data":[{"id":"p1","name":"Inexx"}]}`))
				return
			}
		}
		w.WriteHeader(http.StatusUnauthorized)
		w.Write([]byte(`{"message":"Invalid credentials"}`))
	}))
	defer srv.Close()

	ok := &Client{Cfg: Config{Host: srv.URL, PublicKey: "pk", SecretKey: "sk"}}
	if name, err := ok.Ping(context.Background()); err != nil || name != "Inexx" {
		t.Errorf("ping: %q %v", name, err)
	}
	bad := &Client{Cfg: Config{Host: srv.URL, PublicKey: "pk", SecretKey: "errada"}}
	if _, err := bad.Ping(context.Background()); err == nil || !strings.Contains(err.Error(), "chaves recusadas") {
		t.Errorf("ping com chave errada: %v", err)
	}
	if err := ok.Send(context.Background(), sampleTrace()); err == nil || !strings.Contains(err.Error(), "401") {
		t.Errorf("envio recusado devia falhar: %v", err)
	}
	if _, err := (&Client{Cfg: Config{Host: "cloud.langfuse.com"}}).Ping(context.Background()); err == nil {
		t.Error("host sem https devia ser recusado")
	}
}
