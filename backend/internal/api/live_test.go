package api

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/redis/go-redis/v9"

	"voiceagent/internal/auth"
	"voiceagent/internal/ids"
	"voiceagent/internal/runtime"
	"voiceagent/internal/store"
	"voiceagent/internal/voice"
)

func newUUID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:])
}

type liveEnv struct {
	ts           *httptest.Server
	rt           *runtime.Runtime
	orgA, orgB   store.Organization
	agentA       store.Agent
	cookieA      string
	cookieB      string
	tokenA       string
	tokenRW      string
	st           *store.Store
	sessions     *auth.Sessions
	convA, convB string
	// revoked faz o tokenRW deixar de existir (teste de revogação com o socket aberto).
	revoked atomic.Bool
}

func newLiveEnv(t *testing.T) *liveEnv {
	t.Helper()
	dbURL, redisURL := os.Getenv("TEST_DATABASE_URL"), os.Getenv("TEST_REDIS_URL")
	if dbURL == "" || redisURL == "" {
		t.Skip("TEST_DATABASE_URL/TEST_REDIS_URL não definidos")
	}
	ctx := context.Background()
	st, err := store.Open(ctx, dbURL)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(st.Close)
	opt, _ := redis.ParseURL(redisURL)
	rdb := redis.NewClient(opt)
	t.Cleanup(func() { rdb.Close() })
	sessions := &auth.Sessions{Redis: rdb}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))

	e := &liveEnv{st: st, sessions: sessions}
	hash, _ := auth.HashPassword("senha12345")
	mk := func(name string) (store.Organization, string) {
		org, u, err := st.CreateOrgWithAdmin(ctx, name, "live-"+randSuffix()+"@test.local", hash)
		if err != nil {
			t.Fatal(err)
		}
		c, err := sessions.Create(ctx, auth.Session{UserID: u.ID, OrganizationID: org.ID, Email: u.Email})
		if err != nil {
			t.Fatal(err)
		}
		return org, c
	}
	e.orgA, e.cookieA = mk("Org Live A")
	e.orgB, e.cookieB = mk("Org Live B")
	e.tokenA = store.APITokenPrefix + "live" + randSuffix()
	e.tokenRW = store.APITokenPrefix + "livew" + randSuffix()
	var err2 error
	e.agentA, err2 = st.CreateAgent(ctx, e.orgA.ID, "Agente Ao Vivo", "d", "fake", "m1", "v1")
	if err2 != nil {
		t.Fatal(err2)
	}

	e.rt = &runtime.Runtime{Store: st, Log: log}
	srv := &Server{Store: st, Sessions: sessions, Voices: voice.NewRegistry(fakeProvider{}), Runtime: e.rt,
		HTTPClient: http.DefaultClient, Log: log}
	srv.TokenLookup = func(_ context.Context, v string) (store.APIToken, error) {
		if v == e.tokenA {
			return store.APIToken{OrganizationID: e.orgA.ID, Name: "ro", Scope: store.APITokenScopeRead}, nil
		}
		if v == e.tokenRW && !e.revoked.Load() {
			return store.APIToken{OrganizationID: e.orgA.ID, Name: "automacao", Scope: store.APITokenScopeReadWrite}, nil
		}
		return store.APIToken{}, store.ErrNotFound
	}
	e.ts = httptest.NewServer(srv.Handler())
	t.Cleanup(e.ts.Close)

	e.convA, e.convB = newUUID(), newUUID()
	hub := e.rt.Live()
	hub.Register(e.orgA.ID, runtime.LiveCall{ConversationID: e.convA, AgentID: e.agentA.ID, Direction: "inbound",
		FromNumber: "+5511999990000", ToNumber: "+551130000000", Channel: "sip", Provider: "fake", Model: "m1", Status: "active"})
	hub.Register(e.orgB.ID, runtime.LiveCall{ConversationID: e.convB, AgentID: newUUID(), Direction: "web", Channel: "web"})
	t.Cleanup(func() { hub.End(e.convA, "completed", ""); hub.End(e.convB, "completed", "") })
	return e
}

func (e *liveEnv) get(t *testing.T, path, cookie, bearer string) (*http.Response, []byte) {
	t.Helper()
	req, _ := http.NewRequest("GET", e.ts.URL+path, nil)
	if cookie != "" {
		req.Header.Set("Cookie", auth.CookieName+"="+cookie)
	}
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp, b
}

func TestListLiveCalls(t *testing.T) {
	e := newLiveEnv(t)
	resp, body := e.get(t, "/api/conversations/live", e.cookieA, "")
	if resp.StatusCode != 200 {
		t.Fatalf("status %d: %s", resp.StatusCode, body)
	}
	var out struct {
		Calls []map[string]any `json:"calls"`
	}
	if err := json.Unmarshal(body, &out); err != nil {
		t.Fatal(err)
	}
	if len(out.Calls) != 1 {
		t.Fatalf("org A deveria ver 1 chamada: %s", body)
	}
	c := out.Calls[0]
	if c["conversation_id"] != ids.Encode(ids.Conversation, e.convA) || !strings.HasPrefix(c["conversation_id"].(string), "conv_") {
		t.Fatalf("conversation_id sem prefixo: %v", c["conversation_id"])
	}
	if c["agent_id"] != ids.Encode(ids.Agent, e.agentA.ID) {
		t.Fatalf("agent_id sem prefixo: %v", c["agent_id"])
	}
	if c["agent_name"] != "Agente Ao Vivo" || c["channel"] != "sip" || c["status"] != "active" || c["monitors"] != float64(0) {
		t.Fatalf("campos: %v", c)
	}
	// Org B vê só a dela, com agente inexistente -> nome vazio; org sem chamadas -> [] e não null.
	_, body = e.get(t, "/api/conversations/live", e.cookieB, "")
	if !strings.Contains(string(body), `"agent_name":""`) || strings.Contains(string(body), ids.Encode(ids.Conversation, e.convA)) {
		t.Fatalf("org B: %s", body)
	}
	e.rt.Live().End(e.convB, "completed", "")
	_, body = e.get(t, "/api/conversations/live", e.cookieB, "")
	if strings.TrimSpace(string(body)) != `{"calls":[]}` {
		t.Fatalf("vazio deveria ser calls:[]: %s", body)
	}
	// Token somente leitura passa; sem credencial é 401; a rota {id} continua funcionando.
	if resp, _ := e.get(t, "/api/conversations/live", "", e.tokenA); resp.StatusCode != 200 {
		t.Fatalf("token de leitura: %d", resp.StatusCode)
	}
	if resp, _ := e.get(t, "/api/conversations/live", "", ""); resp.StatusCode != 401 {
		t.Fatalf("sem login: %d", resp.StatusCode)
	}
	if resp, _ := e.get(t, "/api/conversations/"+newUUID(), e.cookieA, ""); resp.StatusCode != 404 {
		t.Fatalf("GET /api/conversations/{id} inexistente: %d", resp.StatusCode)
	}
}

func (e *liveEnv) dial(t *testing.T, convID, cookie, bearer, origin string) (*websocket.Conn, *http.Response, error) {
	t.Helper()
	h := http.Header{}
	if cookie != "" {
		h.Set("Cookie", auth.CookieName+"="+cookie)
	}
	if bearer != "" {
		h.Set("Authorization", "Bearer "+bearer)
	}
	if origin != "" {
		h.Set("Origin", origin)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	t.Cleanup(cancel)
	return websocket.Dial(ctx, "ws"+strings.TrimPrefix(e.ts.URL, "http")+"/ws/conversations/"+convID+"/monitor",
		&websocket.DialOptions{HTTPHeader: h})
}

func readFrame(t *testing.T, c *websocket.Conn) map[string]any {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	typ, data, err := c.Read(ctx)
	if err != nil {
		t.Fatalf("lendo frame: %v", err)
	}
	if typ != websocket.MessageText {
		t.Fatalf("frame não é texto")
	}
	var m map[string]any
	if err := json.Unmarshal(data, &m); err != nil {
		t.Fatal(err)
	}
	return m
}

func TestMonitorWebSocketFlow(t *testing.T) {
	e := newLiveEnv(t)
	hub := e.rt.Live()
	hub.Publish(e.convA, "caller_transcript", map[string]string{"text": "oi"})

	c, _, err := e.dial(t, ids.Encode(ids.Conversation, e.convA), e.cookieA, "", "")
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer c.CloseNow()

	snap := readFrame(t, c)
	if snap["type"] != "snapshot" || snap["truncated"] != false {
		t.Fatalf("snapshot: %v", snap)
	}
	call := snap["call"].(map[string]any)
	if call["conversation_id"] != ids.Encode(ids.Conversation, e.convA) || call["agent_id"] != ids.Encode(ids.Agent, e.agentA.ID) ||
		call["agent_name"] != "Agente Ao Vivo" || call["monitors"] != float64(1) {
		t.Fatalf("call: %v", call)
	}
	evs := snap["events"].([]any)
	if len(evs) != 1 || evs[0].(map[string]any)["seq"] != float64(1) || evs[0].(map[string]any)["type"] != "caller_transcript" {
		t.Fatalf("events: %v", evs)
	}

	hub.Publish(e.convA, "agent_transcript", map[string]string{"text": "olá"})
	f := readFrame(t, c)
	ev := f["event"].(map[string]any)
	if f["type"] != "event" || ev["seq"] != float64(2) || ev["type"] != "agent_transcript" ||
		ev["payload"].(map[string]any)["text"] != "olá" || ev["created_at"] == "" {
		t.Fatalf("evento: %v", f)
	}

	hub.End(e.convA, "completed", "caller_hangup")
	f = readFrame(t, c)
	if f["type"] != "ended" || f["status"] != "completed" || f["reason"] != "caller_hangup" {
		t.Fatalf("ended: %v", f)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, _, err = c.Read(ctx)
	if websocket.CloseStatus(err) != websocket.StatusNormalClosure {
		t.Fatalf("esperava fechamento 1000, veio %v", err)
	}
}

func TestMonitorWebSocketRejections(t *testing.T) {
	e := newLiveEnv(t)
	convA := ids.Encode(ids.Conversation, e.convA)

	// Sem credencial: 401 antes do upgrade.
	if _, resp, err := e.dial(t, convA, "", "", ""); err == nil || resp == nil || resp.StatusCode != 401 {
		t.Fatalf("sem login: %v %v", err, resp)
	}
	// Chamada que não está ao vivo, ou de outra organização: 404.
	if _, resp, err := e.dial(t, ids.Encode(ids.Conversation, newUUID()), e.cookieA, "", ""); err == nil || resp.StatusCode != 404 {
		t.Fatalf("id inexistente: %v %v", err, resp)
	}
	if _, resp, err := e.dial(t, convA, e.cookieB, "", ""); err == nil || resp.StatusCode != 404 {
		t.Fatalf("outra organização: %v %v", err, resp)
	}
	// Cookie com Origin de outro site: recusado. Com a mesma origem: aceito.
	if _, resp, err := e.dial(t, convA, e.cookieA, "", "https://evil.example"); err == nil || resp == nil || resp.StatusCode != 403 {
		t.Fatalf("origem estranha com cookie deveria dar 403: %v %v", err, resp)
	}
	c, _, err := e.dial(t, convA, e.cookieA, "", e.ts.URL)
	if err != nil {
		t.Fatalf("mesma origem: %v", err)
	}
	c.CloseNow()
	// Token no cabeçalho não depende de Origin.
	c, _, err = e.dial(t, convA, "", e.tokenA, "https://qualquer.example")
	if err != nil {
		t.Fatalf("token: %v", err)
	}
	c.CloseNow()
}

func TestMonitorWebSocketTooManyMonitors(t *testing.T) {
	e := newLiveEnv(t)
	convA := ids.Encode(ids.Conversation, e.convA)
	for i := 0; i < 10; i++ {
		c, _, err := e.dial(t, convA, e.cookieA, "", "")
		if err != nil {
			t.Fatalf("monitor %d: %v", i, err)
		}
		defer c.CloseNow()
	}
	_, resp, err := e.dial(t, convA, e.cookieA, "", "")
	if err == nil || resp == nil || resp.StatusCode != 429 {
		t.Fatalf("11º monitor deveria dar 429: %v %v", err, resp)
	}
}

func TestMonitorWebSocketClientLeavesFreesSlot(t *testing.T) {
	e := newLiveEnv(t)
	c, _, err := e.dial(t, ids.Encode(ids.Conversation, e.convA), e.cookieA, "", "")
	if err != nil {
		t.Fatal(err)
	}
	readFrame(t, c)
	c.Close(websocket.StatusNormalClosure, "")
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if e.rt.Live().List(e.orgA.ID)[0].Monitors == 0 {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("o monitor que saiu continuou contado")
}
