package runtime

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/redis/go-redis/v9"

	"voiceagent/internal/auth"
	"voiceagent/internal/store"
	"voiceagent/internal/voice"
)

// Uma sessão real com o provider de mentira: a chamada aparece no hub enquanto dura, o monitor vê os
// mesmos eventos que vão para o banco, na mesma ordem, e o hub esvazia quando ela acaba.
func TestLiveMonitoringOfRealSession(t *testing.T) {
	dbURL, redisURL := os.Getenv("TEST_DATABASE_URL"), os.Getenv("TEST_REDIS_URL")
	if dbURL == "" || redisURL == "" {
		t.Skip("TEST_DATABASE_URL/TEST_REDIS_URL não definidos")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	st, err := store.Open(ctx, dbURL)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	opt, _ := redis.ParseURL(redisURL)
	rdb := redis.NewClient(opt)
	defer rdb.Close()

	sessions := &auth.Sessions{Redis: rdb}
	prov := &mockProvider{}
	rt := &Runtime{
		Store: st, Voices: voice.NewRegistry(prov), Sessions: sessions,
		HTTPClient: http.DefaultClient, Log: slog.New(slog.NewTextHandler(io.Discard, nil)),
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /ws/conversations/{agent_id}", rt.ServeWS)
	srv := httptest.NewServer(mux)
	defer srv.Close()

	hash, _ := auth.HashPassword("senha12345")
	tok, _ := auth.NewToken()
	org, u, err := st.CreateOrgWithAdmin(ctx, "Org Ao Vivo", "live-"+tok[:8]+"@test.local", hash)
	if err != nil {
		t.Fatal(err)
	}
	sessToken, err := sessions.Create(ctx, auth.Session{UserID: u.ID, OrganizationID: org.ID, Email: u.Email})
	if err != nil {
		t.Fatal(err)
	}
	agent, err := st.CreateAgent(ctx, org.ID, "Agente Ao Vivo", "Desc", "mock", "m1", "v1")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = st.UpdateAgent(ctx, org.ID, agent.ID, store.AgentUpdate{
		Name: agent.Name, Provider: "mock", Model: "m1", Voice: "v1", Language: "pt-BR", Timezone: "America/Sao_Paulo",
		SystemPrompt: "Você é um assistente.", FirstMessage: "Olá!", FirstMessageInterruptible: true,
		MaxDurationSeconds: 120,
	}); err != nil {
		t.Fatal(err)
	}

	header := http.Header{}
	header.Set("Cookie", auth.CookieName+"="+sessToken)
	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http") + "/ws/conversations/" + agent.ID + "?version=draft"
	ws, _, err := websocket.Dial(ctx, wsURL, &websocket.DialOptions{HTTPHeader: header})
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer ws.Close(websocket.StatusNormalClosure, "")
	ws.SetReadLimit(1 << 20)
	_, data, err := ws.Read(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var ready serverMessage
	if err := json.Unmarshal(data, &ready); err != nil || ready.Type != "ready" {
		t.Fatalf("esperava ready, veio %s (%v)", data, err)
	}
	select {
	case <-prov.sess.textIn:
	case <-time.After(2 * time.Second):
		t.Fatal("timeout aguardando a primeira mensagem")
	}

	hub := rt.Live()
	list := hub.List(org.ID)
	if len(list) != 1 || list[0].ConversationID != ready.ConversationID {
		t.Fatalf("a chamada deveria estar ao vivo: %+v", list)
	}
	if list[0].Channel != "web" || list[0].Direction != "web" || list[0].AgentID != agent.ID || list[0].Provider != "mock" {
		t.Fatalf("metadados: %+v", list[0])
	}
	if hub.Count("outra-org") != 0 {
		t.Fatal("outra organização não pode ver a chamada")
	}
	snap, sub, err := hub.Subscribe(org.ID, ready.ConversationID)
	if err != nil {
		t.Fatal(err)
	}
	defer sub.Unsubscribe()

	var seen []LiveEvent
	seen = append(seen, snap.Events...)

	ev := prov.sess.events
	ev <- voice.Event{Type: voice.EventCallerTranscript, Text: "Quero saber do meu plano"}
	ev <- voice.Event{Type: voice.EventAgentTranscript, Text: "Claro, um instante."}
	ev <- voice.Event{Type: voice.EventTurnComplete}

	// Espera as falas chegarem ao monitor antes de desligar.
	deadline := time.After(5 * time.Second)
	got := map[string]bool{}
	for !(got["caller_transcript"] && got["agent_transcript"]) {
		select {
		case e, ok := <-sub.C:
			if !ok {
				t.Fatal("fila fechada antes do fim")
			}
			seen = append(seen, e)
			got[e.Type] = true
		case <-deadline:
			t.Fatalf("falas não chegaram ao monitor: %v", got)
		}
	}
	// O status vira active numa goroutine, junto da gravação no banco.
	for i := 0; i < 100 && hub.List(org.ID)[0].Status != "active"; i++ {
		time.Sleep(20 * time.Millisecond)
	}
	if c := hub.List(org.ID)[0]; c.LastSpeaker != "agent" || c.LastText != "Claro, um instante." || c.Monitors != 1 || c.Status != "active" {
		t.Fatalf("estado da chamada: %+v", c)
	}

	if err := ws.Write(ctx, websocket.MessageText, []byte(`{"type":"hangup"}`)); err != nil {
		t.Fatal(err)
	}
	for e := range sub.C {
		seen = append(seen, e)
	}
	out := sub.Outcome()
	if out.Slow || out.Status != "completed" || out.Reason != "caller_hangup" {
		t.Fatalf("fim: %+v", out)
	}
	if hub.Count(org.ID) != 0 || len(hub.List(org.ID)) != 0 {
		t.Fatal("o hub deveria estar vazio depois da chamada")
	}
	for i, e := range seen {
		if e.Seq != int64(i+1) {
			t.Fatalf("seq %d na posição %d (buraco ou duplicata)", e.Seq, i)
		}
	}
	if seen[len(seen)-1].Type != "ended" {
		t.Fatalf("o último evento deveria ser ended, veio %s", seen[len(seen)-1].Type)
	}

	time.Sleep(300 * time.Millisecond)
	_, rows, err := st.GetConversation(context.Background(), org.ID, ready.ConversationID)
	if err != nil {
		t.Fatal(err)
	}
	var dbTypes, liveTypes []string
	for _, r := range rows {
		dbTypes = append(dbTypes, r.Type)
	}
	for _, e := range seen {
		liveTypes = append(liveTypes, e.Type)
	}
	if strings.Join(dbTypes, ",") != strings.Join(liveTypes, ",") {
		t.Fatalf("eventos divergem\n banco: %v\n vivo:  %v", dbTypes, liveTypes)
	}
}
