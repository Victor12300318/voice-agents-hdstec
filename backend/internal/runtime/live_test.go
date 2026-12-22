package runtime

import (
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"
)

func newLiveCall(h *LiveHub, org, id string, started time.Time) {
	h.Register(org, LiveCall{ConversationID: id, AgentID: "ag-" + id, Direction: "inbound", Channel: "sip", StartedAt: started})
}

func TestLiveHubOrderingAndSeq(t *testing.T) {
	h := NewLiveHub()
	newLiveCall(h, "org1", "c1", time.Now())
	for i := 0; i < 5; i++ {
		h.Publish("c1", "usage", map[string]int{"n": i})
	}
	snap, sub, err := h.Subscribe("org1", "c1")
	if err != nil {
		t.Fatal(err)
	}
	defer sub.Unsubscribe()
	if len(snap.Events) != 5 {
		t.Fatalf("snapshot com %d eventos", len(snap.Events))
	}
	for i, ev := range snap.Events {
		if ev.Seq != int64(i+1) {
			t.Fatalf("seq %d na posição %d", ev.Seq, i)
		}
	}
	if string(snap.Events[2].Payload) != `{"n":2}` {
		t.Fatalf("payload: %s", snap.Events[2].Payload)
	}
	h.Publish("c1", "usage", make(chan int)) // não serializa -> {}
	ev := <-sub.C
	if ev.Seq != 6 || string(ev.Payload) != `{}` {
		t.Fatalf("evento: %+v %s", ev, ev.Payload)
	}
}

func TestLiveHubSnapshotNoGapNoDuplicate(t *testing.T) {
	h := NewLiveHub()
	newLiveCall(h, "org1", "c1", time.Now())
	const total = 240 // cabe na fila de 256: o teste é do snapshot, não de monitor lento
	started := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; i < total; i++ {
			if i == 20 {
				close(started)
			}
			h.Publish("c1", "usage", map[string]int{"i": i})
		}
	}()
	<-started
	snap, sub, err := h.Subscribe("org1", "c1")
	if err != nil {
		t.Fatal(err)
	}
	seen := map[int64]int{}
	last := int64(0)
	for _, ev := range snap.Events {
		seen[ev.Seq]++
		last = ev.Seq
	}
	// O monitor lê em paralelo: com fila de 256 e leitor parado ele seria derrubado como lento.
	drained := make(chan struct{})
	go func() {
		defer close(drained)
		for ev := range sub.C {
			if ev.Seq <= last {
				t.Errorf("duplicado: seq %d <= %d do snapshot", ev.Seq, last)
			}
			seen[ev.Seq]++
		}
	}()
	wg.Wait()
	h.End("c1", "completed", "caller_hangup")
	<-drained
	if sub.Outcome().Slow {
		t.Fatal("o monitor não deveria ter sido derrubado")
	}
	for i := int64(1); i <= total; i++ {
		if seen[i] != 1 {
			t.Fatalf("seq %d visto %d vezes", i, seen[i])
		}
	}
}

func TestLiveHubSlowSubscriberDroppedWithoutBlocking(t *testing.T) {
	h := NewLiveHub()
	newLiveCall(h, "org1", "c1", time.Now())
	_, slow, _ := h.Subscribe("org1", "c1") // nunca lê
	_, fast, _ := h.Subscribe("org1", "c1")
	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := 0; i < liveSubscriberQueue*3; i++ {
			h.Publish("c1", "usage", map[string]int{"i": i})
			select { // o monitor rápido acompanha
			case <-fast.C:
			default:
			}
		}
	}()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("Publish bloqueou por causa de um monitor lento")
	}
	n := 0
	for range slow.C { // a fila foi fechada: o laço termina
		n++
	}
	if n != liveSubscriberQueue || !slow.Outcome().Slow {
		t.Fatalf("lento: %d eventos, outcome %+v", n, slow.Outcome())
	}
	if fast.Outcome().Slow {
		t.Fatal("o monitor rápido não podia ser derrubado")
	}
	if got := h.List("org1")[0].Monitors; got != 1 {
		t.Fatalf("monitors = %d, esperava 1", got)
	}
}

func TestLiveHubBufferCapTruncates(t *testing.T) {
	h := NewLiveHub()
	newLiveCall(h, "org1", "c1", time.Now())
	for i := 0; i < liveMaxEvents; i++ {
		h.Publish("c1", "usage", nil)
	}
	snap, sub, _ := h.Subscribe("org1", "c1")
	sub.Unsubscribe()
	if snap.Truncated || len(snap.Events) != liveMaxEvents {
		t.Fatalf("no limite: truncated=%v len=%d", snap.Truncated, len(snap.Events))
	}
	h.Publish("c1", "usage", nil)
	h.Publish("c1", "usage", nil)
	snap, sub, _ = h.Subscribe("org1", "c1")
	defer sub.Unsubscribe()
	if !snap.Truncated || len(snap.Events) != liveMaxEvents {
		t.Fatalf("estourou: truncated=%v len=%d", snap.Truncated, len(snap.Events))
	}
	if snap.Events[0].Seq != 3 || snap.Events[len(snap.Events)-1].Seq != liveMaxEvents+2 {
		t.Fatalf("faixa de seq: %d..%d", snap.Events[0].Seq, snap.Events[len(snap.Events)-1].Seq)
	}
}

func TestLiveHubOrganizationIsolation(t *testing.T) {
	h := NewLiveHub()
	newLiveCall(h, "org1", "c1", time.Now())
	newLiveCall(h, "org2", "c2", time.Now())
	if _, _, err := h.Subscribe("org2", "c1"); err != ErrLiveNotFound {
		t.Fatalf("outra organização deveria ser não encontrada, veio %v", err)
	}
	if _, _, err := h.Subscribe("org1", "nao-existe"); err != ErrLiveNotFound {
		t.Fatalf("id inexistente: %v", err)
	}
	if l := h.List("org1"); len(l) != 1 || l[0].ConversationID != "c1" {
		t.Fatalf("lista org1: %+v", l)
	}
	if h.Count("org1") != 1 || h.Count("org2") != 1 || h.Count("org3") != 0 {
		t.Fatal("contagem por organização errada")
	}
}

func TestLiveHubListSortedByStart(t *testing.T) {
	h := NewLiveHub()
	now := time.Now()
	newLiveCall(h, "o", "tarde", now)
	newLiveCall(h, "o", "cedo", now.Add(-time.Minute))
	newLiveCall(h, "o", "meio", now.Add(-time.Second))
	l := h.List("o")
	if l[0].ConversationID != "cedo" || l[1].ConversationID != "meio" || l[2].ConversationID != "tarde" {
		t.Fatalf("ordem: %v", l)
	}
	if len(h.List("vazio")) != 0 || h.List("vazio") == nil {
		t.Fatal("lista vazia deve ser slice não nulo")
	}
}

func TestLiveHubSubscriberLimit(t *testing.T) {
	h := NewLiveHub()
	newLiveCall(h, "o", "c1", time.Now())
	var subs []*LiveSubscription
	for i := 0; i < liveMaxSubscribers; i++ {
		_, s, err := h.Subscribe("o", "c1")
		if err != nil {
			t.Fatalf("inscrição %d: %v", i, err)
		}
		subs = append(subs, s)
	}
	if _, _, err := h.Subscribe("o", "c1"); err != ErrLiveTooManyMonitors {
		t.Fatalf("11ª inscrição: %v", err)
	}
	subs[0].Unsubscribe()
	subs[0].Unsubscribe() // idempotente
	if _, _, err := h.Subscribe("o", "c1"); err != nil {
		t.Fatalf("depois de sair um monitor: %v", err)
	}
}

func TestLiveHubEndIdempotentAndNotifies(t *testing.T) {
	h := NewLiveHub()
	newLiveCall(h, "o", "c1", time.Now())
	_, a, _ := h.Subscribe("o", "c1")
	_, b, _ := h.Subscribe("o", "c1")
	h.Publish("c1", "usage", nil)
	h.End("c1", "completed", "caller_hangup")
	h.End("c1", "failed", "outro") // sem efeito
	h.Publish("c1", "usage", nil)  // chamada já removida
	for _, s := range []*LiveSubscription{a, b} {
		n := 0
		for range s.C {
			n++
		}
		if n != 1 {
			t.Fatalf("eventos antes do fim: %d", n)
		}
		o := s.Outcome()
		if o.Slow || o.Status != "completed" || o.Reason != "caller_hangup" {
			t.Fatalf("outcome: %+v", o)
		}
	}
	if h.Count("o") != 0 || len(h.List("o")) != 0 {
		t.Fatal("a chamada deveria ter saído do hub")
	}
	if _, _, err := h.Subscribe("o", "c1"); err != ErrLiveNotFound {
		t.Fatalf("depois do fim: %v", err)
	}
}

func TestLiveHubStatusAndLastText(t *testing.T) {
	h := NewLiveHub()
	newLiveCall(h, "o", "c1", time.Now())
	get := func() LiveCall { return h.List("o")[0] }
	if get().Status != "starting" {
		t.Fatalf("status inicial %q", get().Status)
	}
	h.SetStatus("c1", "active")
	if get().Status != "active" {
		t.Fatal("status não mudou")
	}
	say := func(typ, text string) { h.Publish("c1", typ, map[string]string{"text": text}) }

	say("caller_transcript", "Olá, eu queria")
	say("caller_transcript", " saber do plano")
	if c := get(); c.LastSpeaker != "caller" || c.LastText != "Olá, eu queria saber do plano" {
		t.Fatalf("caller: %+v", c)
	}
	say("agent_transcript", "Claro")
	say("agent_transcript", ".")
	if c := get(); c.LastSpeaker != "agent" || c.LastText != "Claro." {
		t.Fatalf("outro falante deveria recomeçar: %+v", c)
	}
	h.Publish("c1", "usage", map[string]int{"x": 1})
	if get().LastText != "Claro." {
		t.Fatal("evento que não é fala não pode mexer no texto")
	}

	long := strings.Repeat("ação ", 100)
	say("agent_transcript", " "+long)
	c := get()
	if n := len([]rune(c.LastText)); n != liveLastTextRunes {
		t.Fatalf("last_text com %d caracteres", n)
	}
	if !strings.HasSuffix(c.LastText, "ação") {
		t.Fatalf("corte na fronteira de caractere: %q", c.LastText)
	}
	if c.LastEventAt.Before(c.StartedAt) {
		t.Fatal("last_event_at não avançou")
	}
	if _, err := json.Marshal(c); err != nil {
		t.Fatal(err)
	}
}
