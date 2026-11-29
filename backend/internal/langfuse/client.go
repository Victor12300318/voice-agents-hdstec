package langfuse

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"
)

// rootSpanID é o span raiz de todo trace (a conversa). O Langfuse só cria o trace se houver raiz.
const rootSpanID = "ffffffffffffff00"

// Client fala com um projeto do Langfuse. Traces vão pelo endpoint OpenTelemetry (o único que o
// Langfuse aceita desde a v4) e as notas pelo endpoint de scores.
type Client struct {
	HTTP *http.Client
	Cfg  Config
}

// BaseURL valida e normaliza o host: precisa ser http(s) e não ter caminho além da raiz.
func BaseURL(host string) (string, error) {
	host = strings.TrimRight(strings.TrimSpace(host), "/")
	u, err := url.Parse(host)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
		return "", errors.New("host inválido: use algo como https://cloud.langfuse.com")
	}
	return host, nil
}

func (c *Client) do(ctx context.Context, method, path string, body any, headers map[string]string) (int, []byte, error) {
	base, err := BaseURL(c.Cfg.Host)
	if err != nil {
		return 0, nil, err
	}
	var rd io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return 0, nil, err
		}
		rd = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, base+path, rd)
	if err != nil {
		return 0, nil, err
	}
	req.SetBasicAuth(c.Cfg.PublicKey, c.Cfg.SecretKey)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	hc := c.HTTP
	if hc == nil {
		hc = http.DefaultClient
	}
	resp, err := hc.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	out, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	return resp.StatusCode, out, nil
}

func httpError(what string, status int, body []byte) error {
	msg := strings.TrimSpace(string(body))
	if len(msg) > 300 {
		msg = msg[:300]
	}
	switch status {
	case http.StatusUnauthorized, http.StatusForbidden:
		return fmt.Errorf("%s: chaves recusadas pelo Langfuse (HTTP %d) %s", what, status, msg)
	case http.StatusNotFound:
		return fmt.Errorf("%s: endereço não encontrado (HTTP 404); confira o host", what)
	}
	return fmt.Errorf("%s: Langfuse respondeu HTTP %d %s", what, status, msg)
}

// Ping confere host e chaves e devolve o nome do projeto do Langfuse.
func (c *Client) Ping(ctx context.Context) (string, error) {
	status, body, err := c.do(ctx, http.MethodGet, "/api/public/projects", nil, nil)
	if err != nil {
		return "", err
	}
	if status != http.StatusOK {
		return "", httpError("teste de conexão", status, body)
	}
	var out struct {
		Data []struct {
			Name string `json:"name"`
		} `json:"data"`
	}
	_ = json.Unmarshal(body, &out)
	if len(out.Data) > 0 {
		return out.Data[0].Name, nil
	}
	return "", nil
}

// Send envia o trace e depois as notas. O endpoint OpenTelemetry não atualiza spans já enviados,
// então cada conversa deve ser enviada uma vez só; as notas podem ser reenviadas.
func (c *Client) Send(ctx context.Context, t Trace) error {
	status, body, err := c.do(ctx, http.MethodPost, "/api/public/otel/v1/traces", otlpPayload(t),
		map[string]string{"x-langfuse-ingestion-version": "4"})
	if err != nil {
		return err
	}
	if status < 200 || status >= 300 {
		return httpError("envio do trace", status, body)
	}
	if len(t.Scores) == 0 {
		return nil
	}
	status, body, err = c.do(ctx, http.MethodPost, "/api/public/scores", scoresPayload(t), nil)
	if err != nil {
		return fmt.Errorf("trace enviado, notas não: %w", err)
	}
	if status != http.StatusOK && status != http.StatusAccepted {
		// 207 significa que parte das notas foi recusada; o corpo diz quais.
		return httpError("trace enviado, notas recusadas", status, body)
	}
	return nil
}

func scoresPayload(t Trace) []map[string]any {
	out := make([]map[string]any, 0, len(t.Scores))
	for _, s := range t.Scores {
		m := map[string]any{
			"id": s.ID, "traceId": t.ID, "name": s.Name, "environment": t.Environment,
			"timestamp": t.End.UTC().Format(time.RFC3339Nano),
		}
		if s.Text != "" {
			m["value"], m["dataType"] = s.Text, "CATEGORICAL"
		} else {
			m["value"], m["dataType"] = s.Value, "NUMERIC"
		}
		if s.Comment != "" {
			m["comment"] = s.Comment
		}
		out = append(out, m)
	}
	return out
}

type kv = map[string]any

func strAttr(k, v string) kv { return kv{"key": k, "value": kv{"stringValue": v}} }

func jsonString(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	raw, err := json.Marshal(v)
	if err != nil {
		return fmt.Sprint(v)
	}
	return string(raw)
}

func nanos(t time.Time) string { return strconv.FormatInt(t.UnixNano(), 10) }

// usageDetails devolve os tokens em faixas que não se sobrepõem, como o Langfuse exige: a parte
// em cache sai da entrada e vai para uma faixa própria.
func usageDetails(u map[string]int64) map[string]int64 {
	cached := u["cached"]
	input := u["input"] - cached
	if input < 0 {
		input, cached = u["input"], 0
	}
	out := map[string]int64{"input": input, "output": u["output"], "total": u["total"]}
	if cached > 0 {
		out["cache_read_input_tokens"] = cached
	}
	return out
}

// otlpPayload monta o ExportTraceServiceRequest (OTLP/JSON). Os atributos do trace vão em todos
// os spans, como o Langfuse pede.
func otlpPayload(t Trace) kv {
	traceAttrs := []kv{
		strAttr("langfuse.trace.name", t.Name),
		strAttr("langfuse.environment", t.Environment),
	}
	if t.Release != "" {
		traceAttrs = append(traceAttrs, strAttr("langfuse.release", t.Release))
	}
	if t.UserID != "" {
		traceAttrs = append(traceAttrs, strAttr("user.id", t.UserID))
	}
	if t.SessionID != "" {
		traceAttrs = append(traceAttrs, strAttr("session.id", t.SessionID))
	}
	if len(t.Tags) > 0 {
		vals := make([]kv, 0, len(t.Tags))
		for _, tag := range t.Tags {
			vals = append(vals, kv{"stringValue": tag})
		}
		traceAttrs = append(traceAttrs, kv{"key": "langfuse.trace.tags", "value": kv{"arrayValue": kv{"values": vals}}})
	}
	keys := make([]string, 0, len(t.Metadata))
	for k := range t.Metadata {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		traceAttrs = append(traceAttrs, strAttr("langfuse.trace.metadata."+k, jsonString(t.Metadata[k])))
	}

	span := func(id, parent, name string, start, end time.Time, attrs []kv) kv {
		if end.Before(start) {
			end = start
		}
		s := kv{
			"traceId": t.ID, "spanId": id, "name": name, "kind": 1,
			"startTimeUnixNano": nanos(start), "endTimeUnixNano": nanos(end),
			"attributes": append(append([]kv{}, traceAttrs...), attrs...),
		}
		if parent != "" {
			s["parentSpanId"] = parent
		}
		return s
	}

	rootAttrs := []kv{strAttr("langfuse.observation.type", TypeSpan)}
	if t.Input != nil {
		in := jsonString(t.Input)
		rootAttrs = append(rootAttrs, strAttr("langfuse.trace.input", in), strAttr("langfuse.observation.input", in))
	}
	if t.Output != nil {
		out := jsonString(t.Output)
		rootAttrs = append(rootAttrs, strAttr("langfuse.trace.output", out), strAttr("langfuse.observation.output", out))
	}
	spans := []kv{span(rootSpanID, "", t.Name, t.Start, t.End, rootAttrs)}

	for _, o := range t.Observations {
		attrs := []kv{strAttr("langfuse.observation.type", o.Type)}
		if o.Input != nil {
			attrs = append(attrs, strAttr("langfuse.observation.input", jsonString(o.Input)))
		}
		if o.Output != nil {
			attrs = append(attrs, strAttr("langfuse.observation.output", jsonString(o.Output)))
		}
		if o.Level != "" {
			attrs = append(attrs, strAttr("langfuse.observation.level", o.Level))
		}
		if o.StatusMessage != "" {
			attrs = append(attrs, strAttr("langfuse.observation.status_message", o.StatusMessage))
		}
		mk := make([]string, 0, len(o.Metadata))
		for k := range o.Metadata {
			mk = append(mk, k)
		}
		sort.Strings(mk)
		for _, k := range mk {
			attrs = append(attrs, strAttr("langfuse.observation.metadata."+k, jsonString(o.Metadata[k])))
		}
		if o.Type == TypeGeneration {
			if o.Model != "" {
				attrs = append(attrs, strAttr("langfuse.observation.model.name", o.Model))
			}
			attrs = append(attrs, strAttr("langfuse.observation.usage_details", jsonString(usageDetails(o.Usage))))
			// Custo calculado pela plataforma: o Langfuse usa este valor em vez de estimar pelo modelo.
			attrs = append(attrs, strAttr("langfuse.observation.cost_details", jsonString(map[string]float64{"total": o.CostUSD})))
			if !o.CompletionStart.IsZero() {
				attrs = append(attrs, strAttr("langfuse.observation.completion_start_time", o.CompletionStart.UTC().Format(time.RFC3339Nano)))
			}
		}
		end := o.End
		if end.IsZero() {
			end = o.Start
		}
		spans = append(spans, span(o.ID, rootSpanID, o.Name, o.Start, end, attrs))
	}

	return kv{"resourceSpans": []kv{{
		"resource":   kv{"attributes": []kv{strAttr("service.name", "inexx-agents")}},
		"scopeSpans": []kv{{"scope": kv{"name": "inexx-agents"}, "spans": spans}},
	}}}
}
