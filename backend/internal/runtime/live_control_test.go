package runtime

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func withCommandTimeout(t *testing.T, d time.Duration) {
	t.Helper()
	old := liveCommandTimeout
	liveCommandTimeout = d
	t.Cleanup(func() { liveCommandTimeout = old })
}

var testTargets = []LiveTransferTarget{{RuleIndex: 0, Label: "financeiro", Destination: "+5511911112222"}}

// activeCall registra uma chamada ativa que já aceita comandos.
func activeCall(h *LiveHub, org, conv string, ended *atomic.Int32) *LiveControl {
	h.Register(org, LiveCall{ConversationID: conv, Status: "active"})
	ctl := NewLiveControl(func(LiveActor) error {
		if ended != nil {
			ended.Add(1)
		}
		return nil
	})
	h.AttachControl(conv, ctl, LiveCapabilities{EndCall: true, TransferTargets: testTargets})
	return ctl
}

func transferCmd(idx int) LiveCommand {
	return LiveCommand{Type: CommandTransferToNumber, RuleIndex: idx, Actor: LiveActor{Type: "user", Name: "Ana"}}
}

func TestCommandNotFoundAndOrgIsolation(t *testing.T) {
	h := NewLiveHub()
	activeCall(h, "org-a", "c1", nil)
	for _, org := range []string{"org-a", "org-b"} {
		conv := "inexistente"
		if org == "org-b" {
			conv = "c1" // existe, mas é de outra organização
		}
		_, err := h.Command(context.Background(), org, conv, LiveCommand{Type: CommandEndCall})
		if !errors.Is(err, ErrLiveNotFound) {
			t.Fatalf("org %s: esperava ErrLiveNotFound, veio %v", org, err)
		}
	}
}

func TestCommandNotReady(t *testing.T) {
	h := NewLiveHub()
	// Sem gancho registrado.
	h.Register("o", LiveCall{ConversationID: "c1", Status: "active"})
	if _, err := h.Command(context.Background(), "o", "c1", LiveCommand{Type: CommandEndCall}); !errors.Is(err, ErrLiveNotReady) {
		t.Fatalf("sem gancho: %v", err)
	}
	// Com gancho, mas a chamada ainda está iniciando.
	h.Register("o", LiveCall{ConversationID: "c2"})
	var ended atomic.Int32
	h.AttachControl("c2", NewLiveControl(func(LiveActor) error { ended.Add(1); return nil }), LiveCapabilities{EndCall: true})
	if _, err := h.Command(context.Background(), "o", "c2", LiveCommand{Type: CommandEndCall}); !errors.Is(err, ErrLiveNotReady) {
		t.Fatalf("iniciando: %v", err)
	}
	if ended.Load() != 0 {
		t.Fatal("end_call não pode rodar em chamada que ainda inicia")
	}
	h.SetStatus("c2", "active")
	if _, err := h.Command(context.Background(), "o", "c2", LiveCommand{Type: CommandEndCall}); err != nil || ended.Load() != 1 {
		t.Fatalf("ativa: %v (%d)", err, ended.Load())
	}
}

func TestCommandEndCallDirectAndUnknownType(t *testing.T) {
	h := NewLiveHub()
	var got atomic.Value
	h.Register("o", LiveCall{ConversationID: "c1", Status: "active"})
	h.AttachControl("c1", NewLiveControl(func(a LiveActor) error { got.Store(a); return nil }), LiveCapabilities{EndCall: true})
	// O gancho roda na hora, sem ninguém lendo o canal de transferências.
	if _, err := h.Command(context.Background(), "o", "c1", LiveCommand{Type: CommandEndCall, Actor: LiveActor{Type: "token", Name: "ci"}}); err != nil {
		t.Fatal(err)
	}
	if a, _ := got.Load().(LiveActor); a.Type != "token" || a.Name != "ci" {
		t.Fatalf("ator: %+v", a)
	}
	if _, err := h.Command(context.Background(), "o", "c1", LiveCommand{Type: CommandContextualUpdate}); !errors.Is(err, ErrCommandUnavailable) {
		t.Fatalf("contextual_update: %v", err)
	}
	// O gancho pode recusar (chamada já encerrando).
	h.Register("o", LiveCall{ConversationID: "c3", Status: "active"})
	h.AttachControl("c3", NewLiveControl(func(LiveActor) error { return commandUnavailable("já encerrando") }), LiveCapabilities{EndCall: true})
	_, err := h.Command(context.Background(), "o", "c3", LiveCommand{Type: CommandEndCall})
	if !errors.Is(err, ErrCommandUnavailable) || err.Error() != "já encerrando" {
		t.Fatalf("recusa do gancho: %v", err)
	}
}

func TestCommandTransferAccepted(t *testing.T) {
	h := NewLiveHub()
	ctl := activeCall(h, "o", "c1", nil)
	go func() {
		tc := <-ctl.Transfers()
		if !tc.Claim() || tc.RuleIndex != 0 || tc.Actor.Name != "Ana" {
			tc.Reply(LiveCommandResult{}, errors.New("pedido inesperado"))
			return
		}
		tc.Reply(LiveCommandResult{Destination: "+5511911112222", Label: "financeiro"}, nil)
	}()
	res, err := h.Command(context.Background(), "o", "c1", transferCmd(0))
	if err != nil || res.Destination != "+5511911112222" || res.Label != "financeiro" {
		t.Fatalf("%+v %v", res, err)
	}
}

func TestCommandTransferUnavailable(t *testing.T) {
	h := NewLiveHub()
	activeCall(h, "o", "c1", nil)
	// Índice que não existe nos alvos: indisponível, sem nem chegar à sessão.
	for _, idx := range []int{1, 7} {
		if _, err := h.Command(context.Background(), "o", "c1", transferCmd(idx)); !errors.Is(err, ErrCommandUnavailable) {
			t.Fatalf("índice %d: %v", idx, err)
		}
	}
	// Sem alvos (transporte sem transferência, ferramenta desligada, sem regras).
	h.SetCapabilities("c1", LiveCapabilities{EndCall: true, TransferTargets: []LiveTransferTarget{}})
	if _, err := h.Command(context.Background(), "o", "c1", transferCmd(0)); !errors.Is(err, ErrCommandUnavailable) {
		t.Fatalf("sem alvos: %v", err)
	}
}

// Sem ninguém lendo (goroutine A ocupada), a API desiste no prazo e o comando fica cancelado: se a
// sessão olhar depois, não pode rodá-lo.
func TestCommandTimeoutCancelsForGood(t *testing.T) {
	withCommandTimeout(t, 50*time.Millisecond)
	h := NewLiveHub()
	ctl := activeCall(h, "o", "c1", nil)
	began := time.Now()
	_, err := h.Command(context.Background(), "o", "c1", transferCmd(0))
	if !errors.Is(err, ErrCommandTimeout) || time.Since(began) > 2*time.Second {
		t.Fatalf("esperava timeout rápido: %v (%v)", err, time.Since(began))
	}
	select {
	case tc := <-ctl.Transfers():
		if tc.Claim() {
			t.Fatal("o comando que estourou o prazo não pode ser executado depois")
		}
	default:
		t.Fatal("o pedido deveria ter ficado no canal, já cancelado")
	}
	// A fila está livre para um novo comando.
	go func() {
		tc := <-ctl.Transfers()
		if tc.Claim() {
			tc.Reply(LiveCommandResult{Destination: "x"}, nil)
		}
	}()
	if res, err := h.Command(context.Background(), "o", "c1", transferCmd(0)); err != nil || res.Destination != "x" {
		t.Fatalf("depois do timeout: %+v %v", res, err)
	}
}

// Se a sessão já pegou o comando quando o prazo acaba, vale a resposta dela (o comando está rodando).
func TestCommandTakenBeforeDeadlineStillAnswers(t *testing.T) {
	withCommandTimeout(t, 50*time.Millisecond)
	h := NewLiveHub()
	ctl := activeCall(h, "o", "c1", nil)
	go func() {
		tc := <-ctl.Transfers()
		tc.Claim()
		time.Sleep(150 * time.Millisecond) // transferência demorada
		tc.Reply(LiveCommandResult{Destination: "d"}, &CommandError{Kind: ErrCommandFailed, Msg: "PBX recusou"})
	}()
	_, err := h.Command(context.Background(), "o", "c1", transferCmd(0))
	if !errors.Is(err, ErrCommandFailed) {
		t.Fatalf("esperava a resposta da sessão, veio %v", err)
	}
}

func TestCommandSecondTransferWhileFirstQueued(t *testing.T) {
	withCommandTimeout(t, 300*time.Millisecond)
	h := NewLiveHub()
	ctl := activeCall(h, "o", "c1", nil)
	first := make(chan error, 1)
	go func() {
		_, err := h.Command(context.Background(), "o", "c1", transferCmd(0))
		first <- err
	}()
	for i := 0; i < 100 && len(ctl.transfers) == 0; i++ {
		time.Sleep(5 * time.Millisecond)
	}
	if _, err := h.Command(context.Background(), "o", "c1", transferCmd(0)); !errors.Is(err, ErrCommandUnavailable) {
		t.Fatalf("o segundo pedido deveria ser recusado: %v", err)
	}
	if err := <-first; !errors.Is(err, ErrCommandTimeout) {
		t.Fatalf("o primeiro expira: %v", err)
	}
}

func TestCommandCallEndsWithCommandInFlight(t *testing.T) {
	h := NewLiveHub()
	ctl := activeCall(h, "o", "c1", nil)
	res := make(chan error, 1)
	go func() {
		_, err := h.Command(context.Background(), "o", "c1", transferCmd(0))
		res <- err
	}()
	for i := 0; i < 200 && len(ctl.transfers) == 0; i++ {
		time.Sleep(5 * time.Millisecond)
	}
	h.End("c1", "completed", "caller_hangup")
	select {
	case err := <-res:
		if !errors.Is(err, ErrLiveNotFound) {
			t.Fatalf("esperava ErrLiveNotFound, veio %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("o comando em voo não recebeu resposta quando a chamada acabou")
	}
	select {
	case tc := <-ctl.Transfers():
		if tc.Claim() {
			t.Fatal("comando de chamada encerrada não pode rodar")
		}
	default:
	}
	// E depois de encerrada, qualquer comando é "não encontrada".
	if _, err := h.Command(context.Background(), "o", "c1", LiveCommand{Type: CommandEndCall}); !errors.Is(err, ErrLiveNotFound) {
		t.Fatalf("depois do fim: %v", err)
	}
}

func TestCommandContextCancelled(t *testing.T) {
	h := NewLiveHub()
	ctl := activeCall(h, "o", "c1", nil)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := h.Command(ctx, "o", "c1", transferCmd(0)); !errors.Is(err, ErrCommandTimeout) {
		t.Fatalf("contexto cancelado: %v", err)
	}
	select {
	case tc := <-ctl.Transfers():
		if tc.Claim() {
			t.Fatal("comando cancelado não pode rodar")
		}
	default:
	}
}

func TestCapabilitiesInListAndJSON(t *testing.T) {
	h := NewLiveHub()
	h.Register("o", LiveCall{ConversationID: "c1"})
	raw := func() string {
		b, _ := json.Marshal(h.List("o")[0])
		return string(b)
	}
	if !strings.Contains(raw(), `"capabilities":{"end_call":false,"transfer_targets":[]}`) {
		t.Fatalf("sem gancho: %s", raw())
	}
	h.AttachControl("c1", NewLiveControl(func(LiveActor) error { return nil }), LiveCapabilities{EndCall: true, TransferTargets: testTargets})
	// Iniciando: nada disponível ainda.
	if c := h.List("o")[0].Capabilities; c.EndCall || len(c.TransferTargets) != 0 {
		t.Fatalf("iniciando: %+v", c)
	}
	h.SetStatus("c1", "active")
	c := h.List("o")[0].Capabilities
	if !c.EndCall || len(c.TransferTargets) != 1 || c.TransferTargets[0] != testTargets[0] {
		t.Fatalf("ativa: %+v", c)
	}
	// Troca de Agent: recalculado, e a lista devolvida é cópia.
	c.TransferTargets[0].Destination = "mexido"
	h.SetCapabilities("c1", LiveCapabilities{EndCall: true, TransferTargets: []LiveTransferTarget{}})
	if got := h.List("o")[0].Capabilities; len(got.TransferTargets) != 0 || !strings.Contains(raw(), `"transfer_targets":[]`) {
		t.Fatalf("após troca: %+v %s", got, raw())
	}
	snap, sub, err := h.Subscribe("o", "c1")
	if err != nil {
		t.Fatal(err)
	}
	defer sub.Unsubscribe()
	if !snap.Call.Capabilities.EndCall || snap.Call.Capabilities.TransferTargets == nil {
		t.Fatalf("snapshot: %+v", snap.Call.Capabilities)
	}
}
