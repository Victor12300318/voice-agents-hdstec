package api

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"voiceagent/internal/ids"
	"voiceagent/internal/store"
)

const (
	uTool  = "71ab81a5-1111-4222-8333-444455556666"
	uAgent = "fe90ec3c-2b11-4fe7-a714-0a12712e7681"
	uProc  = "0a0b0c0d-aaaa-4bbb-8ccc-ddddeeeeffff"
	uVer   = "11111111-2222-4333-8444-555555555555"
)

func boundaryServer(t *testing.T, seen *struct{ path, query, body string }) http.Handler {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("PUT /api/agents/{id}/procedures/{proc_id}", func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		seen.path, seen.query, seen.body = r.URL.Path, r.URL.RawQuery, string(b)
		if !isUUID(r.PathValue("id")) || !isUUID(r.PathValue("proc_id")) {
			writeError(w, http.StatusBadRequest, "id inválido")
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"id":                  uProc,
			"agent_id":            uAgent,
			"content":             "Chame [tool id=\"" + uTool + "\"] e " + uTool,
			"referenced_tool_ids": []string{uTool},
			"count":               json.Number("12345678901234567890"),
		})
	})
	mux.HandleFunc("GET /api/agents/{id}/versions", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{"versions": []map[string]any{{
			"id": uVer, "agent_id": uAgent,
			"snapshot": map[string]any{"tools": []string{uTool}, "procedures": []map[string]any{{"id": uProc}}},
		}}})
	})
	mux.HandleFunc("GET /api/tools/{id}/executions", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{"executions": []map[string]any{{
			"id": uVer, "tool_id": uTool, "request": map[string]any{"id": uProc, "agent_id": uAgent},
		}}})
	})
	return (&Server{}).idBoundary(mux)
}

func TestIDBoundaryDecodesInputAndEncodesOutput(t *testing.T) {
	var seen struct{ path, query, body string }
	h := boundaryServer(t, &seen)

	body := `{"content":"Chame [tool id=\"` + ids.Encode(ids.Tool, uTool) + `\"]\n` + ids.Encode(ids.Tool, uTool) + `","tools":["` + ids.Encode(ids.Tool, uTool) + `"],"n":12345678901234567890,"html":"<b>&</b>"}`
	req := httptest.NewRequest("PUT", "/api/agents/"+ids.Encode(ids.Agent, uAgent)+"/procedures/"+ids.Encode(ids.Procedure, uProc)+"?tool_id="+ids.Encode(ids.Tool, uTool), strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(idFormatHeader, "prefixed")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("status %d: %s", rec.Code, rec.Body)
	}
	if seen.path != "/api/agents/"+uAgent+"/procedures/"+uProc {
		t.Errorf("caminho não decodificado: %s", seen.path)
	}
	if seen.query != "tool_id="+uTool {
		t.Errorf("query não decodificada: %s", seen.query)
	}
	var in map[string]any
	if err := json.Unmarshal([]byte(seen.body), &in); err != nil {
		t.Fatal(err)
	}
	if in["content"] != "Chame [tool id=\""+uTool+"\"]\n"+uTool || in["tools"].([]any)[0] != uTool || in["html"] != "<b>&</b>" {
		t.Errorf("corpo errado: %s", seen.body)
	}
	if !strings.Contains(seen.body, "12345678901234567890") {
		t.Errorf("número perdeu precisão: %s", seen.body)
	}

	var out map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if out["id"] != ids.Encode(ids.Procedure, uProc) || out["agent_id"] != ids.Encode(ids.Agent, uAgent) {
		t.Errorf("ids da raiz: %v", out)
	}
	if out["content"] != "Chame [tool id=\""+ids.Encode(ids.Tool, uTool)+"\"] e "+uTool {
		t.Errorf("conteúdo: %v", out["content"])
	}
	if out["referenced_tool_ids"].([]any)[0] != ids.Encode(ids.Tool, uTool) {
		t.Errorf("lista de ids: %v", out["referenced_tool_ids"])
	}
	if !strings.Contains(rec.Body.String(), "12345678901234567890") {
		t.Errorf("número perdeu precisão na saída: %s", rec.Body)
	}
}

func TestIDBoundaryLegacyAndOpaque(t *testing.T) {
	var seen struct{ path, query, body string }
	h := boundaryServer(t, &seen)

	// Com X-ID-Format: uuid e UUID puro, nada é reescrito (formato antigo, para scripts).
	body := `{"content":"x"}`
	req := httptest.NewRequest("PUT", "/api/agents/"+uAgent+"/procedures/"+uProc, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(idFormatHeader, "uuid")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 200 || seen.body != body || !strings.Contains(rec.Body.String(), `"id":"`+uProc+`"`) {
		t.Fatalf("legado alterado: %d %s / %s", rec.Code, seen.body, rec.Body)
	}

	get := func(path string) string {
		r := httptest.NewRequest("GET", path, nil)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w.Body.String()
	}
	// Versão: o id da versão fica como está; o resto do snapshot ganha prefixo.
	v := get("/api/agents/" + uAgent + "/versions")
	for _, want := range []string{`"id":"` + uVer + `"`, ids.Encode(ids.Agent, uAgent), ids.Encode(ids.Tool, uTool), ids.Encode(ids.Procedure, uProc)} {
		if !strings.Contains(v, want) {
			t.Errorf("versões: faltou %s em %s", want, v)
		}
	}
	// Execução: request/response são dados de terceiros e não são reescritos.
	e := get("/api/tools/" + uTool + "/executions")
	for _, want := range []string{ids.Encode(ids.Execution, uVer), ids.Encode(ids.Tool, uTool), `"id":"` + uProc + `"`, `"agent_id":"` + uAgent + `"`} {
		if !strings.Contains(e, want) {
			t.Errorf("execuções: faltou %s em %s", want, e)
		}
	}
}

func TestRootIDKind(t *testing.T) {
	cases := map[string]string{
		"GET /api/agents":                           ids.Agent,
		"PUT /api/agents/{id}":                      ids.Agent,
		"POST /api/agents/{id}/duplicate":           ids.Agent,
		"POST /api/agents/{id}/publish":             "",
		"GET /api/agents/{id}/versions":             "",
		"GET /api/agents/{id}/branches/{branch_id}": "",
		"GET /api/agents/{id}/procedures/{proc_id}": ids.Procedure,
		"GET /api/tools/{id}":                       ids.Tool,
		"GET /api/tools/{id}/stats":                 "",
		"GET /api/knowledge-bases/{id}":             ids.KnowledgeBase,
		"POST /api/knowledge-bases/{id}/documents":  ids.Document,
		"GET /api/conversations/{id}":               ids.Conversation,
		"PUT /api/phone-numbers/{id}":               ids.PhoneNumber,
		"GET /api/tokens":                           ids.Token,
		"GET /api/secrets":                          ids.Secret,
		"PUT /api/auth-connections/{id}":            ids.AuthConn,
		"GET /api/dashboard":                        "",
	}
	for pattern, want := range cases {
		if got := rootIDKind(pattern); got != want {
			t.Errorf("rootIDKind(%q) = %q, queria %q", pattern, got, want)
		}
	}
}

// O valor de um segredo chega ao handler exatamente como foi digitado, mesmo com cara de ID.
func TestIDBoundaryLeavesCredentialBodiesAlone(t *testing.T) {
	value := ids.Encode(ids.Secret, "11111111-2222-3333-4444-555555555555")
	body := `{"name":"X","value":"` + value + `"}`
	var got string
	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/secrets", func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		got = string(raw)
	})
	s := &Server{}
	req := httptest.NewRequest("POST", "/api/secrets", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	s.idBoundary(mux).ServeHTTP(httptest.NewRecorder(), req)
	if got != body {
		t.Fatalf("corpo reescrito: %s", got)
	}
}

// Só os corpos com credenciais ficam de fora: o reenvio ao Langfuse recebe conversation_id e
// precisa dele traduzido.
func TestIDBoundaryStillDecodesIntegrationActions(t *testing.T) {
	conv := "11111111-2222-4333-8444-555555555555"
	var got string
	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/integrations/langfuse/send", func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		got = string(raw)
	})
	s := &Server{}
	req := httptest.NewRequest("POST", "/api/integrations/langfuse/send",
		strings.NewReader(`{"conversation_id":"`+ids.Encode(ids.Conversation, conv)+`"}`))
	req.Header.Set("Content-Type", "application/json")
	s.idBoundary(mux).ServeHTTP(httptest.NewRecorder(), req)
	if !strings.Contains(got, conv) {
		t.Fatalf("conversation_id não foi traduzido: %s", got)
	}
}

// As referências a credenciais ficam dentro de config, que a saída não reescreve; a resposta
// da ferramenta as devolve com prefixo mesmo assim.
func TestToolCredentialRefsAreEncoded(t *testing.T) {
	cfg := store.WebhookConfig{APISchema: &store.ToolAPISchema{
		AuthConnection: uVer,
		RequestHeaders: []store.ToolHeaderSchema{{Type: "secret", Name: "X-K", SecretID: uProc}, {Type: "value", Name: "X-V", Value: "v"}},
	}}
	encodeToolRefs(&idWriter{}, &cfg)
	if cfg.APISchema.AuthConnection != ids.Encode(ids.AuthConn, uVer) || cfg.APISchema.RequestHeaders[0].SecretID != ids.Encode(ids.Secret, uProc) {
		t.Fatalf("referências sem prefixo: %+v", cfg.APISchema)
	}
	raw := store.WebhookConfig{APISchema: &store.ToolAPISchema{AuthConnection: uVer}}
	encodeToolRefs(httptest.NewRecorder(), &raw) // X-ID-Format: uuid
	if raw.APISchema.AuthConnection != uVer {
		t.Fatalf("formato uuid deveria ficar como está: %v", raw.APISchema.AuthConnection)
	}
}
