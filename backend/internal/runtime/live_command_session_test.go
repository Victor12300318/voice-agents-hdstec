package runtime

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"voiceagent/internal/auth"
	"voiceagent/internal/store"
	"voiceagent/internal/voice"
)

// opTransport é uma ponta de telefonia que (conforme o teste) sabe transferir e guarda o destino.
type opTransport struct {
	*phoneTransport
	can bool
	err error
	mu  sync.Mutex
	got []string
}

func (t *opTransport) CanTransfer() bool { return t.can }
func (t *opTransport) OnTransfer(_ context.Context, target string) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.got = append(t.got, target)
	return t.err
}
func (t *opTransport) transfers() []string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return append([]string(nil), t.got...)
}

type opCall struct {
	t      *testing.T
	st     *store.Store
	rt     *Runtime
	org    store.Organization
	conv   string
	tr     *opTransport
	prov   *mockProvider
	done   chan struct{}
	hub    *LiveHub
	cancel context.CancelFunc
}

var opCallSeq int

func transferCfg(name string, withTool bool, rules ...store.NumberTransferRule) store.AgentConfig {
	cfg := store.AgentConfig{
		Name: name, Provider: "mock", Model: "m1", Voice: "v1", Language: "pt-BR", Timezone: "America/Sao_Paulo",
		SystemPrompt: "Você é um assistente.", MaxDurationSeconds: 60,
	}
	if withTool {
		cfg.SystemTools = []string{"transfer_to_number"}
	}
	if len(rules) > 0 {
		cfg.SystemToolsConfig.TransferToNumber = &store.TransferToNumberToolConfig{Transfers: rules}
	}
	return cfg
}

// startOperatorCall sobe uma sessão real (provider de mentira) e espera ela aceitar comandos.
func startOperatorCall(t *testing.T, tr *opTransport, cfg store.AgentConfig) *opCall {
	t.Helper()
	dbURL := os.Getenv("TEST_DATABASE_URL")
	if dbURL == "" {
		t.Skip("TEST_DATABASE_URL não definido")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	st, err := store.Open(ctx, dbURL)
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	t.Cleanup(st.Close)
	prov := &mockProvider{}
	rt := &Runtime{
		Store: st, Voices: voice.NewRegistry(prov), HTTPClient: http.DefaultClient,
		Log: slog.New(slog.NewTextHandler(io.Discard, nil)),
	}
	hash, _ := auth.HashPassword("senha12345")
	tok, _ := auth.NewToken()
	org, _, err := st.CreateOrgWithAdmin(ctx, "Org Comandos", "cmd-"+tok[:8]+"@test.local", hash)
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	agent, err := st.CreateAgent(ctx, org.ID, "Agente Comandos", "Desc", "mock", "m1", "v1")
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	opCallSeq++
	c := &opCall{t: t, st: st, rt: rt, org: org, tr: tr, prov: prov, done: make(chan struct{}), hub: rt.Live(), cancel: cancel}
	go func() {
		defer close(c.done)
		rt.RunSessionWithOptions(ctx, SessionOptions{
			OrgID: org.ID, AgentID: agent.ID, Caller: "+5511999990000", Direction: "inbound",
			FromNumber: "+5511999990000", ToNumber: "+551150000000", CallSid: fmt.Sprintf("CA-op-%s-%d", tok[:6], opCallSeq), Transport: tr,
		}, cfg, prov)
	}()
	t.Cleanup(func() {
		tr.Close("teste")
		select {
		case <-tr.hangup:
		default:
			close(tr.hangup)
		}
		select {
		case <-c.done:
		case <-time.After(5 * time.Second):
		}
		cancel()
	})
	// Espera a chamada aparecer no hub e aceitar comandos.
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if l := c.hub.List(org.ID); len(l) == 1 && l[0].Capabilities.EndCall {
			c.conv = l[0].ConversationID
			return c
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("a chamada não ficou pronta para comandos")
	return nil
}

func (c *opCall) cmd(cmd LiveCommand) (LiveCommandResult, error) {
	return c.hub.Command(context.Background(), c.org.ID, c.conv, cmd)
}

func (c *opCall) waitEnded() {
	c.t.Helper()
	select {
	case <-c.done:
	case <-time.After(10 * time.Second):
		c.t.Fatal("a sessão não terminou")
	}
}

// dbTypes devolve a conversa e os tipos dos eventos, na ordem em que foram gravados.
func (c *opCall) dbEvents() (store.Conversation, []store.ConversationEvent) {
	c.t.Helper()
	time.Sleep(200 * time.Millisecond)
	conv, evs, err := c.st.GetConversation(context.Background(), c.org.ID, c.conv)
	if err != nil {
		c.t.Fatal(err)
	}
	return conv, evs
}

// compact tira os espaços que o jsonb do Postgres coloca, para comparar trechos do payload.
func compact(raw []byte) string {
	var v any
	if json.Unmarshal(raw, &v) != nil {
		return string(raw)
	}
	b, _ := json.Marshal(v)
	return string(b)
}

func indexOfType(evs []store.ConversationEvent, typ string) int {
	for i, e := range evs {
		if e.Type == typ {
			return i
		}
	}
	return -1
}

var twoRules = []store.NumberTransferRule{
	{Condition: " cliente pede financeiro ", Destination: "+5511911112222"},
	{Condition: "suporte", Destination: "sip:8016@pbx.exemplo.com"},
}

func TestOperatorEndCallEndsSessionWithMonitorCommandFirst(t *testing.T) {
	tr := &opTransport{phoneTransport: newPhoneTransport(), can: false}
	c := startOperatorCall(t, tr, transferCfg("a", false))
	snap, sub, err := c.hub.Subscribe(c.org.ID, c.conv)
	if err != nil {
		t.Fatal(err)
	}
	defer sub.Unsubscribe()
	var seen []LiveEvent
	seen = append(seen, snap.Events...)

	if _, err := c.cmd(LiveCommand{Type: CommandEndCall, Actor: LiveActor{Type: "user", Name: "Ana"}}); err != nil {
		t.Fatal(err)
	}
	c.waitEnded()
	for e := range sub.C {
		seen = append(seen, e)
	}
	if out := sub.Outcome(); out.Status != "completed" || out.Reason != "operator_ended" {
		t.Fatalf("fim visto pelo monitor: %+v", out)
	}
	iMon, iEnd := -1, -1
	for i, e := range seen {
		switch e.Type {
		case "monitor_command":
			iMon = i
			if !strings.Contains(string(e.Payload), `"command":"end_call"`) || !strings.Contains(string(e.Payload), `"status":"accepted"`) ||
				!strings.Contains(string(e.Payload), `"name":"Ana"`) || strings.Contains(string(e.Payload), "@") {
				t.Fatalf("payload: %s", e.Payload)
			}
		case "ended":
			iEnd = i
		}
	}
	if iMon < 0 || iEnd < 0 || iMon > iEnd {
		t.Fatalf("monitor_command deve vir antes de ended no monitor: %d %d", iMon, iEnd)
	}
	conv, evs := c.dbEvents()
	if conv.Status != "completed" || conv.EndedReason != "operator_ended" {
		t.Fatalf("conversa: %s/%s", conv.Status, conv.EndedReason)
	}
	if m, e := indexOfType(evs, "monitor_command"), indexOfType(evs, "ended"); m < 0 || e < 0 || m > e {
		t.Fatalf("no banco monitor_command deve vir antes de ended: %d %d", m, e)
	}
	if c.hub.Count(c.org.ID) != 0 {
		t.Fatal("o hub deveria esvaziar")
	}
	if len(tr.transfers()) != 0 {
		t.Fatal("end_call não transfere")
	}
	// Depois do fim: a chamada não existe mais.
	if _, err := c.cmd(LiveCommand{Type: CommandEndCall}); !errors.Is(err, ErrLiveNotFound) {
		t.Fatalf("depois do fim: %v", err)
	}
}

func TestOperatorTransferSuccess(t *testing.T) {
	tr := &opTransport{phoneTransport: newPhoneTransport(), can: true}
	c := startOperatorCall(t, tr, transferCfg("a", true, twoRules...))

	caps := c.hub.List(c.org.ID)[0].Capabilities
	if !caps.EndCall || len(caps.TransferTargets) != 2 ||
		caps.TransferTargets[0] != (LiveTransferTarget{RuleIndex: 0, Label: "cliente pede financeiro", Destination: "+5511911112222"}) ||
		caps.TransferTargets[1].RuleIndex != 1 || caps.TransferTargets[1].Destination != "sip:8016@pbx.exemplo.com" {
		t.Fatalf("capabilities: %+v", caps)
	}

	res, err := c.cmd(LiveCommand{Type: CommandTransferToNumber, RuleIndex: 1, Actor: LiveActor{Type: "token", Name: "ci"}})
	if err != nil || res.Destination != "sip:8016@pbx.exemplo.com" || res.Label != "suporte" {
		t.Fatalf("%+v %v", res, err)
	}
	c.waitEnded()
	if got := tr.transfers(); len(got) != 1 || got[0] != "sip:8016@pbx.exemplo.com" {
		t.Fatalf("destino recebido pelo transporte: %v", got)
	}
	conv, evs := c.dbEvents()
	if conv.Status != "completed" || conv.EndedReason != "transferred" {
		t.Fatalf("conversa: %s/%s", conv.Status, conv.EndedReason)
	}
	m := indexOfType(evs, "monitor_command")
	if m < 0 || m > indexOfType(evs, "ended") {
		t.Fatal("monitor_command ausente ou depois de ended")
	}
	p := compact(evs[m].Payload)
	for _, want := range []string{`"command":"transfer_to_number"`, `"status":"accepted"`, `"rule_index":1`, `"destination":"sip:8016@pbx.exemplo.com"`, `"label":"suporte"`, `"type":"token"`} {
		if !strings.Contains(p, want) {
			t.Fatalf("payload sem %s: %s", want, p)
		}
	}
}

func TestOperatorTransferFailureKeepsCallAlive(t *testing.T) {
	tr := &opTransport{phoneTransport: newPhoneTransport(), can: true, err: errors.New("o PBX recusou a transferência: 603 Decline")}
	c := startOperatorCall(t, tr, transferCfg("a", true, twoRules...))

	_, err := c.cmd(LiveCommand{Type: CommandTransferToNumber, RuleIndex: 0, Actor: LiveActor{Type: "user", Name: "Ana"}})
	if !errors.Is(err, ErrCommandFailed) || !strings.Contains(err.Error(), "603 Decline") {
		t.Fatalf("esperava ErrCommandFailed com o motivo: %v", err)
	}
	select {
	case <-c.done:
		t.Fatal("a chamada deveria continuar depois da transferência recusada")
	case <-time.After(300 * time.Millisecond):
	}
	if l := c.hub.List(c.org.ID); len(l) != 1 || !l[0].Capabilities.EndCall || len(l[0].Capabilities.TransferTargets) != 2 {
		t.Fatalf("a chamada deveria seguir ao vivo e com comandos: %+v", l)
	}
	// Nada ficou pendente: o operador ainda consegue encerrar a chamada.
	if _, err := c.cmd(LiveCommand{Type: CommandEndCall, Actor: LiveActor{Type: "user", Name: "Ana"}}); err != nil {
		t.Fatal(err)
	}
	c.waitEnded()
	conv, evs := c.dbEvents()
	if conv.Status != "completed" || conv.EndedReason != "operator_ended" {
		t.Fatalf("conversa: %s/%s", conv.Status, conv.EndedReason)
	}
	var failed, accepted int
	for _, e := range evs {
		if e.Type != "monitor_command" {
			continue
		}
		s := compact(e.Payload)
		if strings.Contains(s, `"transfer_to_number"`) && strings.Contains(s, `"status":"failed"`) && strings.Contains(s, "603 Decline") {
			failed++
		}
		if strings.Contains(s, `"end_call"`) && strings.Contains(s, `"status":"accepted"`) {
			accepted++
		}
	}
	if failed != 1 || accepted != 1 {
		t.Fatalf("eventos monitor_command: falha=%d aceito=%d", failed, accepted)
	}
	if got := tr.transfers(); len(got) != 1 || got[0] != "+5511911112222" {
		t.Fatalf("tentativas no transporte: %v", got)
	}
}

func TestOperatorTransferRetryAfterFailureThenSuccess(t *testing.T) {
	tr := &opTransport{phoneTransport: newPhoneTransport(), can: true, err: errors.New("sem resposta do PBX")}
	c := startOperatorCall(t, tr, transferCfg("a", true, twoRules[0]))
	if _, err := c.cmd(LiveCommand{Type: CommandTransferToNumber, RuleIndex: 0}); !errors.Is(err, ErrCommandFailed) {
		t.Fatalf("1ª tentativa: %v", err)
	}
	tr.mu.Lock()
	tr.err = nil
	tr.mu.Unlock()
	if _, err := c.cmd(LiveCommand{Type: CommandTransferToNumber, RuleIndex: 0}); err != nil {
		t.Fatalf("2ª tentativa: %v", err)
	}
	c.waitEnded()
	if conv, _ := c.dbEvents(); conv.EndedReason != "transferred" {
		t.Fatalf("motivo: %s", conv.EndedReason)
	}
}

func TestOperatorTransferUnavailable(t *testing.T) {
	cases := []struct {
		name string
		can  bool
		cfg  store.AgentConfig
		idx  int
	}{
		{"transporte sem transferência", false, transferCfg("a", true, twoRules...), 0},
		{"tool desligada", true, transferCfg("a", false, twoRules...), 0},
		{"sem regras", true, transferCfg("a", true), 0},
		{"índice fora da faixa", true, transferCfg("a", true, twoRules...), 2},
		{"índice negativo", true, transferCfg("a", true, twoRules...), -1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tr := &opTransport{phoneTransport: newPhoneTransport(), can: tc.can}
			c := startOperatorCall(t, tr, tc.cfg)
			wantTargets := 0
			if tc.can && tc.cfg.SystemTools != nil && tc.cfg.SystemToolsConfig.TransferToNumber != nil {
				wantTargets = 2
			}
			if caps := c.hub.List(c.org.ID)[0].Capabilities; !caps.EndCall || len(caps.TransferTargets) != wantTargets {
				t.Fatalf("capabilities: %+v", caps)
			}
			if _, err := c.cmd(LiveCommand{Type: CommandTransferToNumber, RuleIndex: tc.idx}); !errors.Is(err, ErrCommandUnavailable) {
				t.Fatalf("esperava indisponível: %v", err)
			}
			if len(tr.transfers()) != 0 {
				t.Fatal("nada pode ser transferido")
			}
			select {
			case <-c.done:
				t.Fatal("a chamada não pode acabar")
			default:
			}
		})
	}
}

// A validação feita pela goroutine A não aceita índice errado nem com uma única regra (o atalho da
// regra única existe só para o modelo).
func TestPlanOperatorTransferIsStrict(t *testing.T) {
	tr := &opTransport{phoneTransport: newPhoneTransport(), can: true}
	one := transferCfg("a", true, store.NumberTransferRule{Condition: "x", Destination: "+5511{{ddd}}"})
	vars := map[string]string{"ddd": "999"}
	for _, idx := range []int{-1, 1, 5} {
		if _, err := planOperatorTransfer(one, vars, tr, idx); !errors.Is(err, ErrCommandUnavailable) {
			t.Fatalf("índice %d deveria ser recusado: %v", idx, err)
		}
	}
	req, err := planOperatorTransfer(one, vars, tr, 0)
	if err != nil || req.Destination != "+5511999" || req.RuleIndex != 0 || req.Condition != "x" {
		t.Fatalf("%+v %v", req, err)
	}
	if _, err := planOperatorTransfer(one, vars, &opTransport{phoneTransport: newPhoneTransport()}, 0); !errors.Is(err, ErrCommandUnavailable) {
		t.Fatalf("transporte sem transferência: %v", err)
	}
	// Regras sem destino não contam (o índice vale para a lista filtrada, como no modelo).
	mixed := transferCfg("a", true, store.NumberTransferRule{Condition: "vazia"}, store.NumberTransferRule{Condition: "b", Destination: "+551100"})
	if req, err := planOperatorTransfer(mixed, nil, tr, 0); err != nil || req.Destination != "+551100" {
		t.Fatalf("índice da lista filtrada: %+v %v", req, err)
	}
	caps := liveCapabilitiesFor(mixed, nil, tr)
	if len(caps.TransferTargets) != 1 || caps.TransferTargets[0].RuleIndex != 0 || caps.TransferTargets[0].Label != "b" {
		t.Fatalf("alvos: %+v", caps)
	}
	if c := liveCapabilitiesFor(one, vars, tr); c.TransferTargets[0].Destination != "+5511999" {
		t.Fatalf("variáveis no destino: %+v", c)
	}
	if c := liveCapabilitiesFor(transferCfg("a", false, twoRules...), nil, tr); c.TransferTargets == nil || len(c.TransferTargets) != 0 {
		t.Fatalf("sem a tool: %+v", c)
	}
}

func TestMonitorCommandPayloadHasNoEmail(t *testing.T) {
	p := monitorCommandPayload(CommandEndCall, LiveActor{Type: "user", Name: "Ana"}, "accepted", nil, "")
	if _, ok := p["parameters"]; ok {
		t.Fatal("end_call não leva parameters")
	}
	if _, ok := p["error"]; ok {
		t.Fatal("aceito não leva error")
	}
	req := TransferRequest{Destination: "+55", RuleIndex: 2, Condition: "x"}
	p = monitorCommandPayload(CommandTransferToNumber, LiveActor{Type: "token", Name: "ci"}, "failed", &req, "boom")
	if p["error"] != "boom" || p["parameters"].(map[string]any)["rule_index"] != 2 {
		t.Fatalf("%v", p)
	}
}
