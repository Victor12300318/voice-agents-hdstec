package sipserver

import (
	"context"
	"log/slog"
	"net"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/emiago/sipgo/sip"
)

// Event é um passo de sinalização ou de áudio de uma tentativa de chamada SIP. Vai para o log do
// servidor e para um histórico em memória que o painel mostra.
type Event struct {
	At        time.Time `json:"at"`
	Kind      string    `json:"kind"`
	Level     string    `json:"level"` // info | warn
	SourceIP  string    `json:"source_ip,omitempty"`
	Transport string    `json:"transport,omitempty"`
	Dialed    string    `json:"dialed,omitempty"`
	From      string    `json:"from,omitempty"`
	UserAgent string    `json:"user_agent,omitempty"`
	CallID    string    `json:"call_id,omitempty"`
	NumberID  string    `json:"phone_id,omitempty"`
	Number    string    `json:"number,omitempty"`
	OrgID     string    `json:"-"`
	Status    int       `json:"status,omitempty"`
	Detail    string    `json:"detail,omitempty"`
}

const (
	eventRingSize = 300
	// Eventos sem número cadastrado (varredura de internet, OPTIONS de monitoramento) são
	// limitados por IP para não encher o log nem expulsar os eventos do PBX do cliente.
	unmatchedEvery = 10 * time.Second
	optionsEvery   = 60 * time.Second
)

type eventLog struct {
	mu        sync.Mutex
	matched   []Event
	unmatched []Event
	seen      map[string]time.Time
}

func pushRing(ring []Event, e Event) []Event {
	ring = append(ring, e)
	if len(ring) > eventRingSize {
		ring = ring[len(ring)-eventRingSize:]
	}
	return ring
}

// add guarda o evento; devolve false quando ele foi descartado pelo limite por IP.
func (l *eventLog) add(e Event) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if e.NumberID != "" {
		l.matched = pushRing(l.matched, e)
		return true
	}
	every := unmatchedEvery
	if e.Kind == "options" {
		every = optionsEvery
	}
	if l.seen == nil || len(l.seen) > 10000 {
		l.seen = map[string]time.Time{}
	}
	key := e.SourceIP + "|" + e.Kind
	if last, ok := l.seen[key]; ok && e.At.Sub(last) < every {
		return false
	}
	l.seen[key] = e.At
	l.unmatched = pushRing(l.unmatched, e)
	return true
}

// baseEvent preenche os campos que vêm da própria mensagem SIP.
func baseEvent(req *sip.Request) Event {
	e := Event{Transport: strings.ToLower(req.Transport()), Dialed: req.Recipient.User}
	if ip := sourceIP(req); ip != nil {
		e.SourceIP = ip.String()
	} else {
		e.SourceIP = req.Source()
	}
	if to := req.To(); to != nil && e.Dialed == "" {
		e.Dialed = to.Address.User
	}
	if from := req.From(); from != nil {
		e.From = from.Address.User
		if from.Address.Host != "" {
			e.From += "@" + from.Address.Host
		}
	}
	if id := req.CallID(); id != nil {
		e.CallID = id.Value()
	}
	if ua := req.GetHeader("User-Agent"); ua != nil {
		e.UserAgent = ua.Value()
	}
	return e
}

func (e Event) forNumber(n *Number) Event {
	if n != nil {
		e.NumberID, e.Number, e.OrgID = n.ID, n.E164, n.OrgID
	}
	return e
}

// emit registra o evento no log do servidor e no histórico do painel.
func (s *Server) emit(e Event, kind string, warn bool, status int, detail string) {
	e.At, e.Kind, e.Status, e.Detail = time.Now(), kind, status, detail
	e.Level = "info"
	if warn {
		e.Level = "warn"
	}
	if !s.evlog.add(e) {
		return
	}
	attrs := []any{"source_ip", e.SourceIP}
	add := func(k, v string) {
		if v != "" {
			attrs = append(attrs, k, v)
		}
	}
	add("transport", e.Transport)
	add("dialed", e.Dialed)
	add("from", e.From)
	add("user_agent", e.UserAgent)
	add("call_id", e.CallID)
	add("phone_id", e.NumberID)
	add("number", e.Number)
	if status > 0 {
		attrs = append(attrs, "status", status)
	}
	add("detail", detail)
	lvl := slog.LevelInfo
	if warn {
		lvl = slog.LevelWarn
	}
	s.log.Log(context.Background(), lvl, "sip_"+kind, attrs...)
}

// Events devolve o histórico recente visível para uma organização, do mais novo para o mais
// antigo: tudo que casou com um número dela e o que não casou com número nenhum (o PBX discando
// um número diferente do cadastrado, um aparelho saindo de um IP não liberado). Com
// HideUnlistedEvents, deste segundo grupo só aparece o que veio de uma origem que ela liberou.
func (s *Server) Events(ctx context.Context, orgID string, sources []string) []Event {
	s.evlog.mu.Lock()
	matched := append([]Event(nil), s.evlog.matched...)
	unmatched := append([]Event(nil), s.evlog.unmatched...)
	s.evlog.mu.Unlock()

	out := make([]Event, 0, len(matched))
	for _, e := range matched {
		if e.OrgID == orgID {
			out = append(out, e)
		}
	}
	allowed := map[string]bool{}
	for _, e := range unmatched {
		ok, done := allowed[e.SourceIP]
		if !s.cfg.HideUnlistedEvents {
			ok, done = true, true
		}
		if !done {
			if ip := net.ParseIP(e.SourceIP); ip != nil && len(sources) > 0 {
				ok = s.Resolver.Allowed(ctx, sources, ip)
			}
			allowed[e.SourceIP] = ok
		}
		if ok {
			out = append(out, e)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].At.After(out[j].At) })
	if len(out) > eventRingSize {
		out = out[:eventRingSize]
	}
	return out
}
