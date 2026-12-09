package api

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"strings"
	"testing"

	"voiceagent/internal/store"
)

const (
	rwToken = store.APITokenPrefix + "rw"
	roToken = store.APITokenPrefix + "ro"
)

// tokenServer não usa banco: só rotas que não tocam o Store são chamadas.
func tokenServer() (*Server, http.Handler) {
	s := &Server{Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	s.TokenLookup = func(_ context.Context, v string) (store.APIToken, error) {
		switch v {
		case rwToken:
			return store.APIToken{OrganizationID: "org", Name: "rw", Scope: store.APITokenScopeReadWrite}, nil
		case roToken:
			return store.APIToken{OrganizationID: "org", Name: "ro", Scope: store.APITokenScopeRead}, nil
		}
		return store.APIToken{}, store.ErrNotFound // revogado, expirado ou inexistente
	}
	return s, s.Handler()
}

func do(h http.Handler, method, path, token, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestRequireAuthWithTokens(t *testing.T) {
	s, _ := tokenServer()
	ok := s.requireAuth(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(204) }))
	cases := []struct {
		method, token string
		want          int
	}{
		{"GET", "", 401},
		{"GET", store.APITokenPrefix + "revogado", 401},
		{"GET", "outro-formato", 401},
		{"GET", roToken, 204},
		{"POST", roToken, 403},
		{"POST", rwToken, 204},
	}
	for _, c := range cases {
		if got := do(ok, c.method, "/api/x", c.token, "").Code; got != c.want {
			t.Errorf("%s com token %q: veio %d, esperava %d", c.method, c.token, got, c.want)
		}
	}
	// token na query string não autentica
	if got := do(ok, "GET", "/api/x?token="+rwToken+"&access_token="+rwToken, "", "").Code; got != 401 {
		t.Errorf("token na query string autenticou: %d", got)
	}
}

func TestTokenRoutesRejectBearer(t *testing.T) {
	_, h := tokenServer()
	for _, r := range [][2]string{{"GET", "/api/tokens"}, {"POST", "/api/tokens"}, {"DELETE", "/api/tokens/5b8c2a52-7f0e-4c7a-9a43-0d0f6c1f2a11"}} {
		if got := do(h, r[0], r[1], rwToken, `{"name":"x"}`).Code; got != 401 {
			t.Errorf("%s %s com token: veio %d, esperava 401", r[0], r[1], got)
		}
	}
}

func rpc(t *testing.T, h http.Handler, token, method string, params any) map[string]any {
	t.Helper()
	body, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": method, "params": params})
	rec := do(h, "POST", "/api/mcp", token, string(body))
	if rec.Code != 200 {
		t.Fatalf("%s: HTTP %d %s", method, rec.Code, rec.Body.String())
	}
	var out map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func callTool(t *testing.T, h http.Handler, token, name string, args map[string]any) (string, bool) {
	t.Helper()
	res := rpc(t, h, token, "tools/call", map[string]any{"name": name, "arguments": args})["result"].(map[string]any)
	text := res["content"].([]any)[0].(map[string]any)["text"].(string)
	isErr, _ := res["isError"].(bool)
	return text, isErr
}

func TestMCPProtocol(t *testing.T) {
	_, h := tokenServer()
	if got := do(h, "POST", "/api/mcp", "", `{"jsonrpc":"2.0","id":1,"method":"ping"}`).Code; got != 401 {
		t.Fatalf("sem token: %d", got)
	}
	init := rpc(t, h, roToken, "initialize", map[string]any{"protocolVersion": "2025-03-26"})["result"].(map[string]any)
	if init["protocolVersion"] != "2025-03-26" {
		t.Errorf("protocolVersion: %v", init["protocolVersion"])
	}
	if got := do(h, "POST", "/api/mcp", roToken, `{"jsonrpc":"2.0","method":"notifications/initialized"}`).Code; got != 202 {
		t.Errorf("notificação: %d", got)
	}
	list, _ := json.Marshal(rpc(t, h, roToken, "tools/list", nil)["result"])
	if !bytes.Contains(list, []byte("search_api")) || !bytes.Contains(list, []byte("call_api")) {
		t.Errorf("tools/list sem as ferramentas: %s", list)
	}
	// As definições das ferramentas são o custo fixo no contexto do modelo.
	if len(list) > 3500 {
		t.Errorf("tools/list com %d bytes; mantenha abaixo de 3500", len(list))
	}
	t.Logf("tools/list: %d bytes", len(list))
}

func TestMCPCallAPI(t *testing.T) {
	_, h := tokenServer()
	text, isErr := callTool(t, h, roToken, "call_api", map[string]any{"method": "GET", "path": "/api/health", "fields": []string{"status"}})
	if isErr || text != `{"status":"ok"}` {
		t.Errorf("health: %q erro=%v", text, isErr)
	}
	for _, p := range []string{"/api/tokens", "/api/auth/login", "/api/telephony/twilio/webhook", "/api/mcp", "/ws/conversations/x", "/api/conversations/x/audio", "https://example.com/api/agents"} {
		if text, isErr := callTool(t, h, rwToken, "call_api", map[string]any{"method": "POST", "path": p}); !isErr {
			t.Errorf("%s deveria ser recusado: %q", p, text)
		}
	}
	if text, isErr := callTool(t, h, roToken, "call_api", map[string]any{"method": "POST", "path": "/api/agents"}); !isErr || !strings.Contains(text, "somente leitura") {
		t.Errorf("token de leitura fez POST: %q", text)
	}
	if text, _ := callTool(t, h, roToken, "search_api", map[string]any{"query": "publicar"}); !strings.Contains(text, "/api/agents/{id}/publish") {
		t.Errorf("busca por publicar: %q", text)
	}
}

func TestProjectAndFilter(t *testing.T) {
	var v any
	_ = json.Unmarshal([]byte(`{"conversation":{"id":"c1","config_snapshot":{"big":1}},"events":[{"type":"usage","payload":{"prompt_tokens":10,"x":1}},{"type":"agent_transcript","payload":{"text":"oi"}},{"type":"usage","payload":{"prompt_tokens":20,"x":2}}]}`), &v)
	v = applyFilter(v, mcpFilter{Path: "events", Field: "type", In: []string{"usage"}, Last: 1})
	v = project(v, fieldTree([]string{"conversation.id", "events.payload.prompt_tokens"}))
	got, _ := json.Marshal(v)
	if want := `{"conversation":{"id":"c1"},"events":[{"payload":{"prompt_tokens":20}}]}`; string(got) != want {
		t.Errorf("veio %s\nesperava %s", got, want)
	}
}

// Toda rota protegida precisa estar no catálogo do MCP ou na lista de recusadas.
func TestCatalogCoversProtectedRoutes(t *testing.T) {
	src, err := os.ReadFile("server.go")
	if err != nil {
		t.Fatal(err)
	}
	known := map[string]bool{}
	for _, r := range apiCatalog {
		known[r.Method+" "+r.Path] = true
	}
	routes := regexp.MustCompile(`mux\.Handle\("([A-Z]+ /api/[^"]+)", (?:protected|s\.requirePanel|s\.requireAdmin)\(`).FindAllStringSubmatch(string(src), -1)
	if len(routes) < 40 {
		t.Fatalf("só %d rotas encontradas em server.go; o padrão mudou?", len(routes))
	}
	for _, m := range routes {
		if !known[m[1]] && !mcpDeniedRoutes[m[1]] {
			t.Errorf("rota %q não está em apiCatalog nem em mcpDeniedRoutes", m[1])
		}
	}
}
