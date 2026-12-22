package runtime

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"os"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"voiceagent/internal/auth"
	"voiceagent/internal/store"
	"voiceagent/internal/voice"
)

// slowProvider demora para abrir a sessão, como um provider de voz real, e conta as conexões.
type slowProvider struct {
	mockProvider
	delay    time.Duration
	connects atomic.Int32
	mu       sync.Mutex
	last     *mockSession
}

func (p *slowProvider) Connect(ctx context.Context, cfg voice.SessionConfig) (voice.Session, error) {
	p.connects.Add(1)
	select {
	case <-time.After(p.delay):
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	s, err := p.mockProvider.Connect(ctx, cfg)
	if err != nil {
		return nil, err
	}
	p.mu.Lock()
	p.last = s.(*mockSession)
	p.mu.Unlock()
	return s, nil
}

// phoneTransport é a ponta da telefonia: guarda o que o Agent mandou e desliga quando pedirem.
type phoneTransport struct {
	hangup chan struct{}
	closed chan struct{}
	once   sync.Once
}

func newPhoneTransport() *phoneTransport {
	return &phoneTransport{hangup: make(chan struct{}), closed: make(chan struct{})}
}

func (t *phoneTransport) ReadEvent(ctx context.Context) (TransportEvent, error) {
	select {
	case <-t.hangup:
		return TransportEvent{Hangup: true}, nil
	case <-ctx.Done():
		return TransportEvent{}, ctx.Err()
	}
}
func (t *phoneTransport) SendAudio(ctx context.Context, data []byte) error         { return nil }
func (t *phoneTransport) SendMessage(ctx context.Context, msg ServerMessage) error { return nil }
func (t *phoneTransport) Close(reason string) error {
	t.once.Do(func() { close(t.closed) })
	return nil
}
func (t *phoneTransport) OnTransfer(ctx context.Context, target string) error {
	return ErrTransferNotSupported
}

// A telefonia prepara a sessão quando a chamada chega e só atende quando ela está pronta. A
// chamada atendida tem de reaproveitar essa sessão (uma conexão só com o provider) e falar a
// primeira mensagem sem esperar de novo.
func TestPrewarmedCallIsReusedAfterAnswerHold(t *testing.T) {
	dbURL := os.Getenv("TEST_DATABASE_URL")
	if dbURL == "" {
		t.Skip("TEST_DATABASE_URL não definido")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	st, err := store.Open(ctx, dbURL)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	prov := &slowProvider{delay: 400 * time.Millisecond}
	rt := &Runtime{
		Store: st, Voices: voice.NewRegistry(prov), HTTPClient: http.DefaultClient,
		Log: slog.New(slog.NewTextHandler(io.Discard, nil)),
	}
	hash, _ := auth.HashPassword("senha12345")
	tok, _ := auth.NewToken()
	org, _, err := st.CreateOrgWithAdmin(ctx, "Org Prewarm", "pw-"+tok[:8]+"@test.local", hash)
	if err != nil {
		t.Fatal(err)
	}
	agent, err := st.CreateAgent(ctx, org.ID, "Agente Telefone", "Desc", "mock", "m1", "v1")
	if err != nil {
		t.Fatal(err)
	}
	cfg := store.AgentConfig{
		Name: agent.Name, Provider: "mock", Model: "m1", Voice: "v1", Language: "pt-BR", Timezone: "America/Sao_Paulo",
		SystemPrompt: "Você é um assistente.", FirstMessage: "Olá!", MaxDurationSeconds: 60,
	}

	// Sem pré-aquecimento em andamento não há o que esperar.
	if began := time.Now(); !rt.WaitPrewarm(ctx, "CA-desconhecida", time.Second) || time.Since(began) > 200*time.Millisecond {
		t.Fatal("WaitPrewarm deveria voltar na hora para uma chamada sem pré-aquecimento")
	}

	// O limite de espera vale: a chamada é atendida mesmo com a sessão ainda sendo preparada.
	rt.PrewarmCall("CA-lenta", org.ID, agent.ID, "+5511999990000", "+551150000000", cfg, prov)
	if rt.WaitPrewarm(ctx, "CA-lenta", 50*time.Millisecond) {
		t.Fatal("WaitPrewarm deveria desistir no limite de 50 ms")
	}
	if warm, ok, _ := rt.consumePrewarmedCall(ctx, "CA-lenta"); ok && warm != nil {
		warm.cleanup()
	}
	prov.connects.Store(0)

	const sid = "CA-teste-1"
	began := time.Now()
	rt.PrewarmCall(sid, org.ID, agent.ID, "+5511999990000", "+551150000000", cfg, prov)
	if !rt.WaitPrewarm(ctx, sid, 4*time.Second) {
		t.Fatal("a sessão pré-aquecida não ficou pronta em 4 s")
	}
	held := time.Since(began)
	if held < 350*time.Millisecond || held > 3*time.Second {
		t.Fatalf("o atendimento esperou %v; a sessão leva 400 ms para abrir", held)
	}

	tr := newPhoneTransport()
	done := make(chan struct{})
	answered := time.Now()
	go func() {
		defer close(done)
		rt.RunSessionWithOptions(ctx, SessionOptions{
			OrgID: org.ID, AgentID: agent.ID, Caller: "+5511999990000", Direction: "inbound",
			FromNumber: "+5511999990000", ToNumber: "+551150000000", CallSid: sid, Transport: tr,
		}, cfg, prov)
	}()

	prov.mu.Lock()
	sess := prov.last
	prov.mu.Unlock()
	select {
	case <-sess.textIn:
	case <-time.After(3 * time.Second):
		t.Fatal("a primeira mensagem não foi disparada")
	}
	// Depois de atendida, a chamada só espera os 250 ms de segurança da linha, não a sessão.
	if greeted := time.Since(answered); greeted > 900*time.Millisecond {
		t.Fatalf("a primeira mensagem saiu %v depois do atendimento", greeted)
	}
	close(tr.hangup)
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("a sessão não terminou depois do desligamento")
	}
	if n := prov.connects.Load(); n != 1 {
		t.Fatalf("o provider foi conectado %d vezes; a sessão pré-aquecida não foi reaproveitada", n)
	}

	time.Sleep(300 * time.Millisecond)
	convs, err := st.ListConversations(ctx, org.ID, true, 5)
	if err != nil || len(convs) != 1 {
		t.Fatalf("conversas=%d err=%v", len(convs), err)
	}
	_, events, err := st.GetConversation(ctx, org.ID, convs[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	var setup map[string]any
	for _, e := range events {
		if e.Type == "call_setup" {
			_ = json.Unmarshal(e.Payload, &setup)
		}
	}
	if setup == nil {
		t.Fatal("evento call_setup ausente")
	}
	if setup["prewarmed"] != true || setup["connect_ms"].(float64) < 350 || setup["waited_ms"].(float64) > 200 {
		t.Fatalf("call_setup inesperado: %v", setup)
	}
	t.Logf("atendimento segurado por %v; call_setup=%v", held.Round(time.Millisecond), setup)
}
