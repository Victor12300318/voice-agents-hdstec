package api

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"voiceagent/internal/auth"
	"voiceagent/internal/runtime"
	"voiceagent/internal/store"
	"voiceagent/internal/voice"
)

// holdProvider demora para abrir a sessão, como um provider de voz real.
type holdProvider struct {
	delay time.Duration
}

func (holdProvider) Catalog() voice.Catalog {
	return voice.Catalog{
		Provider: "hold", Label: "Hold", MaxSessionSeconds: 540,
		Models:          []voice.Option{{ID: "m1", Default: true}},
		Voices:          []voice.Option{{ID: "v1", Default: true}},
		Languages:       []voice.Option{{ID: "pt-BR", Default: true}},
		InputSampleRate: 16000, OutputSampleRate: 24000,
	}
}

type holdSession struct{ events chan voice.Event }

func (s *holdSession) SendAudio([]byte) error                              { return nil }
func (s *holdSession) SendText(string) error                               { return nil }
func (s *holdSession) SendToolResult(voice.ToolCall, map[string]any) error { return nil }
func (s *holdSession) Events() <-chan voice.Event                          { return s.events }
func (s *holdSession) Close() error                                        { return nil }

func (p holdProvider) Connect(ctx context.Context, cfg voice.SessionConfig) (voice.Session, error) {
	select {
	case <-time.After(p.delay):
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	return &holdSession{events: make(chan voice.Event, 8)}, nil
}

// A Twilio atende a chamada quando recebe o TwiML. O webhook segura a resposta até a sessão de
// voz estar pronta (quem liga ouve o toque) e não passa do limite quando a preparação demora.
func TestTwilioWebhookHoldsAnswerUntilSessionIsReady(t *testing.T) {
	dbURL := os.Getenv("TEST_DATABASE_URL")
	if dbURL == "" {
		t.Skip("TEST_DATABASE_URL não definido")
	}
	ctx := context.Background()
	st, err := store.Open(ctx, dbURL)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	call := func(t *testing.T, delay, limit time.Duration) time.Duration {
		t.Helper()
		old := twilioAnswerWait
		twilioAnswerWait = limit
		defer func() { twilioAnswerWait = old }()

		prov := holdProvider{delay: delay}
		voices := voice.NewRegistry(prov)
		log := slog.New(slog.NewTextHandler(io.Discard, nil))
		srv := &Server{Store: st, Voices: voices, HTTPClient: http.DefaultClient, Log: log,
			Runtime: &runtime.Runtime{Store: st, Voices: voices, HTTPClient: http.DefaultClient, Log: log}}
		ts := httptest.NewServer(srv.Handler())
		defer ts.Close()

		suffix := randSuffix()
		hash, _ := auth.HashPassword("senha12345")
		org, u, err := st.CreateOrgWithAdmin(ctx, "Org Twilio", "tw-"+suffix+"@test.local", hash)
		if err != nil {
			t.Fatal(err)
		}
		agent, err := st.CreateAgent(ctx, org.ID, "Agente Twilio", "Desc", "hold", "m1", "v1")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := st.Publish(ctx, org.ID, agent.ID, u.ID, store.AgentConfig{
			Name: agent.Name, Provider: "hold", Model: "m1", Voice: "v1", Language: "pt-BR", Timezone: "America/Sao_Paulo",
			SystemPrompt: "Você é um assistente.", FirstMessage: "Olá!", MaxDurationSeconds: 60,
		}); err != nil {
			t.Fatal(err)
		}
		digits := ""
		for _, r := range suffix {
			digits += string(rune('0' + int(r)%10))
		}
		number := "+5511" + (digits + "00000000")[:8]
		if _, err := st.CreatePhoneNumber(ctx, org.ID, store.CreatePhoneNumberParams{
			E164: number, Label: "Teste", AgentID: agent.ID, Provider: "twilio",
		}); err != nil {
			t.Fatal(err)
		}

		form := url.Values{"CallSid": {"CA" + suffix}, "From": {"+5511999990000"}, "To": {number}}
		began := time.Now()
		resp, err := http.Post(ts.URL+"/api/telephony/twilio/webhook", "application/x-www-form-urlencoded", strings.NewReader(form.Encode()))
		if err != nil {
			t.Fatal(err)
		}
		took := time.Since(began)
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK || !strings.Contains(string(body), "<Stream") {
			t.Fatalf("resposta inesperada (%d): %s", resp.StatusCode, body)
		}
		return took
	}

	t.Run("espera a sessão ficar pronta", func(t *testing.T) {
		took := call(t, 500*time.Millisecond, 4*time.Second)
		if took < 450*time.Millisecond || took > 3*time.Second {
			t.Fatalf("o TwiML saiu em %v; a sessão leva 500 ms para abrir", took)
		}
		t.Logf("TwiML devolvido em %v", took.Round(time.Millisecond))
	})
	t.Run("não passa do limite quando a preparação demora", func(t *testing.T) {
		took := call(t, 3*time.Second, 300*time.Millisecond)
		if took < 250*time.Millisecond || took > 1500*time.Millisecond {
			t.Fatalf("o TwiML saiu em %v; o limite era 300 ms", took)
		}
		t.Logf("TwiML devolvido em %v", took.Round(time.Millisecond))
	})
}
