package tools

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"voiceagent/internal/ids"
	"voiceagent/internal/store"
)

const (
	testOrg    = "11111111-1111-1111-1111-111111111111"
	testSecret = "22222222-2222-2222-2222-222222222222"
	testConn   = "33333333-3333-3333-3333-333333333333"
)

type fakeCreds struct {
	secrets map[string]store.WorkspaceSecret // por id
	conns   map[string]store.AuthConnection
}

func (f fakeCreds) GetSecret(_ context.Context, orgID, id string) (store.WorkspaceSecret, error) {
	if s, ok := f.secrets[id]; ok && orgID == testOrg {
		return s, nil
	}
	return store.WorkspaceSecret{}, store.ErrNotFound
}

func (f fakeCreds) GetSecretByName(_ context.Context, orgID, name string) (store.WorkspaceSecret, error) {
	for _, s := range f.secrets {
		if strings.EqualFold(s.Name, name) && orgID == testOrg {
			return s, nil
		}
	}
	return store.WorkspaceSecret{}, store.ErrNotFound
}

func (f fakeCreds) GetAuthConnection(_ context.Context, orgID, id string) (store.AuthConnection, error) {
	if c, ok := f.conns[id]; ok && orgID == testOrg {
		return c, nil
	}
	return store.AuthConnection{}, store.ErrNotFound
}

func credsFixture() fakeCreds {
	return fakeCreds{
		secrets: map[string]store.WorkspaceSecret{testSecret: {ID: testSecret, Name: "CHAVE_CRM", Value: "valor-secreto"}},
		conns:   map[string]store.AuthConnection{testConn: {ID: testConn, Name: "CRM", Kind: "basic", Username: "user", Secret: "pass"}},
	}
}

func credTool(url string, authConn any, secretID string) store.Tool {
	return store.Tool{
		OrganizationID: testOrg,
		Name:           "consultar",
		Kind:           "webhook",
		TimeoutMS:      2000,
		Config: store.WebhookConfig{URL: url, Method: "POST", APISchema: &store.ToolAPISchema{
			URL: url, Method: "POST", AuthConnection: authConn,
			RequestHeaders: []store.ToolHeaderSchema{
				{Type: "secret", Name: "X-Chave", SecretID: secretID, Value: "nunca-enviar"},
				{Type: "value", Name: "X-Fixo", Value: "abc"},
			},
		}},
	}
}

func TestWebhookSendsWorkspaceCredentials(t *testing.T) {
	// A referência vale nos dois formatos: UUID e ID com prefixo.
	for name, refs := range map[string][2]string{
		"uuid":     {testConn, testSecret},
		"prefixed": {ids.Encode(ids.AuthConn, testConn), ids.Encode(ids.Secret, testSecret)},
	} {
		t.Run(name, func(t *testing.T) {
			var got http.Header
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				got = r.Header.Clone()
				w.Write([]byte(`{"ok":true}`))
			}))
			defer srv.Close()

			exec := NewExecutor(http.DefaultClient)
			exec.Credentials = credsFixture()
			res := exec.Execute(context.Background(), credTool(srv.URL, refs[0], refs[1]), map[string]any{})
			if res.Status != "success" {
				t.Fatalf("esperava success, veio %s (%s)", res.Status, res.ErrorMessage)
			}
			// base64("user:pass") = dXNlcjpwYXNz
			if a := got.Get("Authorization"); a != "Basic dXNlcjpwYXNz" {
				t.Errorf("Authorization = %q", a)
			}
			if v := got.Get("X-Chave"); v != "valor-secreto" {
				t.Errorf("X-Chave = %q", v)
			}
			if v := got.Get("X-Fixo"); v != "abc" {
				t.Errorf("X-Fixo = %q", v)
			}
		})
	}
}

func TestAuthHeaderKinds(t *testing.T) {
	cases := []struct {
		conn        store.AuthConnection
		name, value string
	}{
		{store.AuthConnection{Kind: "bearer", Secret: "tok"}, "Authorization", "Bearer tok"},
		{store.AuthConnection{Kind: "basic", Username: "ana", Secret: "s3nha"}, "Authorization", "Basic YW5hOnMzbmhh"},
		{store.AuthConnection{Kind: "api_key", HeaderName: "X-API-Key", Secret: "k"}, "X-API-Key", "k"},
	}
	for _, c := range cases {
		name, value, err := AuthHeader(c.conn)
		if err != nil || name != c.name || value != c.value {
			t.Errorf("%s: %q %q %v", c.conn.Kind, name, value, err)
		}
	}
	if _, _, err := AuthHeader(store.AuthConnection{Kind: "oauth2"}); err == nil {
		t.Error("tipo desconhecido deveria falhar")
	}
}

// Uma referência que sumiu, ou um executor sem acesso às credenciais, não pode virar uma chamada
// sem autenticação: a requisição nem sai.
func TestMissingCredentialsFailClosed(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.Write([]byte(`{}`))
	}))
	defer srv.Close()

	other := "44444444-4444-4444-4444-444444444444"
	cases := map[string]struct {
		src  CredentialSource
		tool store.Tool
	}{
		"conexão apagada":  {credsFixture(), credTool(srv.URL, other, testSecret)},
		"segredo apagado":  {credsFixture(), credTool(srv.URL, testConn, other)},
		"referência vazia": {credsFixture(), credTool(srv.URL, nil, "")},
		"valor legado":     {credsFixture(), credTool(srv.URL, "basic", testSecret)},
		"sem fonte":        {nil, credTool(srv.URL, testConn, testSecret)},
	}
	for name, c := range cases {
		exec := NewExecutor(http.DefaultClient)
		exec.Credentials = c.src
		res := exec.Execute(context.Background(), c.tool, map[string]any{})
		if res.Status != "error" {
			t.Errorf("%s: esperava error, veio %s", name, res.Status)
		}
		if raw, _ := json.Marshal(res.Result); strings.Contains(string(raw), "valor-secreto") || strings.Contains(string(raw), "pass") {
			t.Errorf("%s: o resultado enviado ao modelo expõe a credencial: %s", name, raw)
		}
	}
	if hits.Load() != 0 {
		t.Fatalf("%d requisições saíram sem credencial", hits.Load())
	}

	mcp := credTool(srv.URL, testConn, testSecret)
	mcp.Kind = "mcp"
	if _, _, err := ConnectMCPSession(context.Background(), http.DefaultClient, mcp, nil); err == nil {
		t.Error("MCP com credenciais não resolvidas deveria falhar antes de conectar")
	}
	if hits.Load() != 0 {
		t.Fatalf("o MCP conectou sem credencial")
	}
}

func TestCodeToolSecretsByName(t *testing.T) {
	tool := store.Tool{OrganizationID: testOrg, Kind: "code", Config: store.WebhookConfig{
		ContextObject: &store.ToolCodeContext{Secrets: []string{"CHAVE_CRM"}},
	}}
	if err := ResolveCredentials(context.Background(), credsFixture(), &tool); err != nil {
		t.Fatal(err)
	}
	if tool.ResolvedSecrets["CHAVE_CRM"] != "valor-secreto" {
		t.Fatalf("segredos: %+v", tool.ResolvedSecrets)
	}
	// Nada do que foi resolvido aparece quando a ferramenta é serializada.
	raw, _ := json.Marshal(tool)
	if strings.Contains(string(raw), "valor-secreto") {
		t.Fatalf("a ferramenta serializada expõe o segredo: %s", raw)
	}
}
