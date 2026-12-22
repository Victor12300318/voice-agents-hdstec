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

// midSpeechProvider imita o Gemini Live 1: a sessão declara que o modelo chama a Tool no meio da
// fala, e o resto da frase chega depois da chamada.
type midSpeechProvider struct {
	mockProvider
	midSpeech bool
	sess      voice.Session
}

type midSpeechSession struct {
	*mockSession
	toolResults chan string
}

func (s *midSpeechSession) CallsToolsMidSpeech() bool { return true }

func (s *midSpeechSession) SendToolResult(call voice.ToolCall, res map[string]any) error {
	s.toolResults <- call.Name
	return nil
}

func (m *midSpeechProvider) Connect(ctx context.Context, cfg voice.SessionConfig) (voice.Session, error) {
	base, err := m.mockProvider.Connect(ctx, cfg)
	if err != nil {
		return nil, err
	}
	if m.midSpeech {
		m.sess = &midSpeechSession{mockSession: base.(*mockSession), toolResults: make(chan string, 4)}
	} else {
		m.sess = base
	}
	return m.sess, nil
}

// O Caller se despede, o Agent começa a despedida e chama end_call com 1 s de fala entregue; mais
// 0,5 s da mesma frase chega depois. Num modelo que chama a Tool no meio da fala o Caller tem de
// ouvir a frase inteira; nos outros, o que vem depois da chamada continua sendo descartado.
func TestEndCallMidSpeechPlaysWholeFarewell(t *testing.T) {
	dbURL, redisURL := os.Getenv("TEST_DATABASE_URL"), os.Getenv("TEST_REDIS_URL")
	if dbURL == "" || redisURL == "" {
		t.Skip("TEST_DATABASE_URL/TEST_REDIS_URL não definidos")
	}
	const second = 48000 // bytes de PCM16 a 24 kHz

	cases := []struct {
		name         string
		midSpeech    bool
		turnComplete bool
		wantBytes    int
		wantTail     bool
		maxWait      time.Duration
	}{
		{name: "modelo que chama a Tool no meio da fala", midSpeech: true, turnComplete: true, wantBytes: second + second/2, wantTail: true, maxWait: 6 * time.Second},
		{name: "no meio da fala, sem fim de turno", midSpeech: true, turnComplete: false, wantBytes: second + second/2, wantTail: true, maxWait: 9 * time.Second},
		{name: "modelo que entrega a frase antes da Tool", midSpeech: false, turnComplete: true, wantBytes: second, wantTail: false, maxWait: 6 * time.Second},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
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
			prov := &midSpeechProvider{midSpeech: tc.midSpeech}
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
			org, u, err := st.CreateOrgWithAdmin(ctx, "Org Despedida", "fw-"+tok[:8]+"@test.local", hash)
			if err != nil {
				t.Fatal(err)
			}
			sessToken, err := sessions.Create(ctx, auth.Session{UserID: u.ID, OrganizationID: org.ID, Email: u.Email})
			if err != nil {
				t.Fatal(err)
			}
			agent, err := st.CreateAgent(ctx, org.ID, "Agente Despedida", "Desc", "mock", "m1", "v1")
			if err != nil {
				t.Fatal(err)
			}
			if _, err = st.UpdateAgent(ctx, org.ID, agent.ID, store.AgentUpdate{
				Name: agent.Name, Provider: "mock", Model: "m1", Voice: "v1", Language: "pt-BR", Timezone: "America/Sao_Paulo",
				SystemPrompt: "Você é um assistente.", FirstMessage: "Olá!", FirstMessageInterruptible: true,
				MaxDurationSeconds: 120, RecordingEnabled: true, SystemTools: []string{"end_call"},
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
			ws.SetReadLimit(1 << 20) // os blocos de fala do teste passam do limite padrão de 32 KB

			_, data, err := ws.Read(ctx)
			if err != nil {
				t.Fatal(err)
			}
			var ready serverMessage
			if err := json.Unmarshal(data, &ready); err != nil || ready.Type != "ready" {
				t.Fatalf("esperava ready, veio %s (%v)", data, err)
			}
			select {
			case <-prov.mockProvider.sess.textIn:
			case <-time.After(2 * time.Second):
				t.Fatal("timeout aguardando a primeira mensagem")
			}

			ev := prov.mockProvider.sess.events
			ev <- voice.Event{Type: voice.EventCallerTranscript, Text: "Era só isso, obrigado. Tchau."}
			ev <- voice.Event{Type: voice.EventCallerSpeechEnd}
			ev <- voice.Event{Type: voice.EventAudio, Audio: make([]byte, second)}
			ev <- voice.Event{Type: voice.EventAgentTranscript, Text: "Por nada."}
			ev <- voice.Event{Type: voice.EventToolCall, ToolCall: &voice.ToolCall{ID: "c1", Name: "end_call", Args: map[string]any{}}}
			ev <- voice.Event{Type: voice.EventAudio, Audio: make([]byte, second/2)}
			ev <- voice.Event{Type: voice.EventAgentTranscript, Text: " Tenha um bom dia."}
			sent := time.Now()
			if tc.turnComplete {
				ev <- voice.Event{Type: voice.EventTurnComplete}
			}

			gotBytes := 0
			for {
				readCtx, stop := context.WithTimeout(ctx, tc.maxWait)
				typ, msg, err := ws.Read(readCtx)
				stop()
				if err != nil {
					break
				}
				if typ == websocket.MessageBinary {
					gotBytes += len(msg)
				}
			}
			took := time.Since(sent)
			if gotBytes != tc.wantBytes {
				t.Fatalf("o Caller recebeu %d bytes de fala, esperava %d", gotBytes, tc.wantBytes)
			}
			// A fala entregue dura até 1,5 s: desligar antes disso cortaria a despedida, e o
			// desligamento não pode ficar preso esperando o modelo.
			if took < time.Second || took > tc.maxWait {
				t.Fatalf("a chamada terminou %.1f s depois da despedida", took.Seconds())
			}

			time.Sleep(300 * time.Millisecond)
			conv, events, err := st.GetConversation(context.Background(), org.ID, ready.ConversationID)
			if err != nil {
				t.Fatal(err)
			}
			if conv.Status != "completed" || conv.EndedReason != "agent_ended" {
				t.Fatalf("fim inesperado: status=%s motivo=%s", conv.Status, conv.EndedReason)
			}
			tail := false
			for _, e := range events {
				if e.Type == "agent_transcript" && strings.Contains(string(e.Payload), "Tenha um bom dia") {
					tail = true
				}
			}
			if tail != tc.wantTail {
				t.Fatalf("fim da despedida na transcrição = %v, esperava %v", tail, tc.wantTail)
			}
			if ms, ok := prov.sess.(*midSpeechSession); ok {
				// Devolver o resultado daria ao modelo um turno novo, com uma segunda despedida.
				select {
				case name := <-ms.toolResults:
					t.Fatalf("o resultado de %s foi devolvido ao modelo", name)
				default:
				}
			}
			t.Logf("fala recebida=%.1f s, chamada encerrada %.1f s depois", float64(gotBytes)/second, took.Seconds())
		})
	}
}
