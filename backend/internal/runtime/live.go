package runtime

import (
	"encoding/json"
	"errors"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

// Limites do monitoramento ao vivo.
const (
	liveMaxEvents       = 2000 // eventos guardados por chamada (os mais antigos saem primeiro)
	liveMaxSubscribers  = 10   // monitores simultâneos por chamada
	liveSubscriberQueue = 256  // fila de cada monitor; se encher, o monitor é derrubado
	liveLastTextRunes   = 160  // tamanho do último trecho falado exposto na lista
)

var (
	// ErrLiveNotFound: a chamada não está ao vivo (ou é de outra organização, que é igual).
	ErrLiveNotFound = errors.New("chamada não encontrada ao vivo")
	// ErrLiveTooManyMonitors: a chamada já tem o máximo de monitores.
	ErrLiveTooManyMonitors = errors.New("limite de monitores desta chamada atingido")
)

// LiveCall são os metadados de uma chamada ao vivo.
type LiveCall struct {
	ConversationID string    `json:"conversation_id"`
	AgentID        string    `json:"agent_id"`
	AgentName      string    `json:"agent_name"`
	IsTest         bool      `json:"is_test"`
	Direction      string    `json:"direction"`
	FromNumber     string    `json:"from_number"`
	ToNumber       string    `json:"to_number"`
	Channel        string    `json:"channel"`
	Provider       string    `json:"provider"`
	Model          string    `json:"model"`
	StartedAt      time.Time `json:"started_at"`
	Status         string    `json:"status"`
	LastEventAt    time.Time `json:"last_event_at"`
	Monitors       int       `json:"monitors"`
	LastSpeaker    string    `json:"last_speaker"`
	LastText       string    `json:"last_text"`
	// Capabilities diz o que o operador pode fazer agora na chamada (sempre presente no JSON).
	Capabilities LiveCapabilities `json:"capabilities"`
}

// LiveEvent é um evento da chamada, com a numeração própria dela (seq começa em 1).
type LiveEvent struct {
	Seq       int64           `json:"seq"`
	Type      string          `json:"type"`
	Payload   json.RawMessage `json:"payload"`
	CreatedAt time.Time       `json:"created_at"`
}

// LiveSnapshot é o retrato da chamada no instante da inscrição.
type LiveSnapshot struct {
	Call      LiveCall
	Events    []LiveEvent
	Truncated bool
}

// LiveOutcome diz por que a fila de um monitor foi fechada.
type LiveOutcome struct {
	Slow   bool // derrubado por não acompanhar
	Status string
	Reason string
}

// LiveSubscription entrega os eventos posteriores ao snapshot. O canal é fechado quando a chamada
// termina ou quando o monitor é derrubado; depois do fechamento, Outcome diz qual dos dois.
type LiveSubscription struct {
	C <-chan LiveEvent

	ch      chan LiveEvent
	hub     *LiveHub
	orgID   string
	convID  string
	mu      sync.Mutex
	closed  bool
	outcome LiveOutcome
}

// Outcome é válido depois que C for fechado.
func (s *LiveSubscription) Outcome() LiveOutcome {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.outcome
}

// Unsubscribe tira o monitor da chamada. Pode ser chamado mais de uma vez.
func (s *LiveSubscription) Unsubscribe() {
	s.hub.mu.Lock()
	defer s.hub.mu.Unlock()
	if lc := s.hub.calls[s.convID]; lc != nil {
		delete(lc.subs, s)
	}
	s.closeLocked(LiveOutcome{})
}

// closeLocked fecha a fila uma única vez. Quem chama segura o mutex do hub.
func (s *LiveSubscription) closeLocked(o LiveOutcome) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return
	}
	s.closed = true
	s.outcome = o
	close(s.ch)
}

type liveCall struct {
	orgID     string
	meta      LiveCall
	events    []LiveEvent
	nextSeq   int64
	truncated bool
	subs      map[*LiveSubscription]struct{}
	// ctl é registrado pela sessão quando ela já aceita comandos do operador; caps é o que a
	// configuração ativa permite (alvos de transferência).
	ctl  *LiveControl
	caps LiveCapabilities
	// Estado da montagem do último trecho falado (mesma regra do painel).
	lastTrailingSpace bool
}

// LiveHub é o registro em memória das chamadas ao vivo. O runtime é de uma instância só, então
// memória basta. Nenhuma operação faz I/O nem bloqueia esperando um monitor.
type LiveHub struct {
	mu    sync.Mutex
	calls map[string]*liveCall
}

func NewLiveHub() *LiveHub {
	return &LiveHub{calls: make(map[string]*liveCall)}
}

// Live devolve o hub do runtime, criando-o na primeira chamada.
func (rt *Runtime) Live() *LiveHub {
	rt.liveOnce.Do(func() { rt.live = NewLiveHub() })
	return rt.live
}

// Register coloca a chamada no hub. Registrar de novo o mesmo id substitui a entrada anterior.
func (h *LiveHub) Register(orgID string, meta LiveCall) {
	now := time.Now()
	if meta.StartedAt.IsZero() {
		meta.StartedAt = now
	}
	if meta.Status == "" {
		meta.Status = "starting"
	}
	meta.LastEventAt = meta.StartedAt
	meta.Monitors = 0
	meta.Capabilities = LiveCapabilities{}
	h.mu.Lock()
	defer h.mu.Unlock()
	h.calls[meta.ConversationID] = &liveCall{
		orgID: orgID, meta: meta, nextSeq: 1, subs: make(map[*LiveSubscription]struct{}),
	}
}

// SetStatus muda o status exposto (starting -> active).
func (h *LiveHub) SetStatus(convID, status string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if lc := h.calls[convID]; lc != nil {
		lc.meta.Status = status
	}
}

// Publish grava o evento no buffer da chamada e o entrega aos monitores. Nunca bloqueia: monitor
// com a fila cheia é derrubado e a chamada segue.
func (h *LiveHub) Publish(convID, evType string, payload any) {
	raw, err := json.Marshal(payload)
	if err != nil || len(raw) == 0 || string(raw) == "null" {
		raw = json.RawMessage("{}")
	}
	now := time.Now()
	h.mu.Lock()
	defer h.mu.Unlock()
	lc := h.calls[convID]
	if lc == nil {
		return
	}
	ev := LiveEvent{Seq: lc.nextSeq, Type: evType, Payload: raw, CreatedAt: now}
	lc.nextSeq++
	lc.events = append(lc.events, ev)
	if len(lc.events) > liveMaxEvents {
		lc.events = lc.events[len(lc.events)-liveMaxEvents:]
		lc.truncated = true
	}
	lc.meta.LastEventAt = now
	if evType == "caller_transcript" || evType == "agent_transcript" {
		var p struct {
			Text string `json:"text"`
		}
		if json.Unmarshal(raw, &p) == nil {
			lc.addTranscript(evType, p.Text)
		}
	}
	for s := range lc.subs {
		select {
		case s.ch <- ev:
		default:
			delete(lc.subs, s)
			s.closeLocked(LiveOutcome{Slow: true})
		}
	}
}

// End avisa os monitores de que a chamada acabou, fecha as filas deles e remove a chamada.
// Idempotente.
func (h *LiveHub) End(convID, status, reason string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	lc := h.calls[convID]
	if lc == nil {
		return
	}
	delete(h.calls, convID)
	for s := range lc.subs {
		s.closeLocked(LiveOutcome{Status: status, Reason: reason})
	}
	lc.subs = nil
	if lc.ctl != nil {
		close(lc.ctl.done) // quem espera por um comando recebe a resposta de chamada encerrada
	}
}

// Subscribe devolve o snapshot e a inscrição de forma atômica: a fila só traz eventos com seq maior
// que o do último evento do snapshot. Chamada de outra organização é igual a chamada inexistente.
func (h *LiveHub) Subscribe(orgID, convID string) (LiveSnapshot, *LiveSubscription, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	lc := h.calls[convID]
	if lc == nil || lc.orgID != orgID {
		return LiveSnapshot{}, nil, ErrLiveNotFound
	}
	if len(lc.subs) >= liveMaxSubscribers {
		return LiveSnapshot{}, nil, ErrLiveTooManyMonitors
	}
	ch := make(chan LiveEvent, liveSubscriberQueue)
	sub := &LiveSubscription{C: ch, ch: ch, hub: h, orgID: orgID, convID: convID}
	lc.subs[sub] = struct{}{}
	snap := LiveSnapshot{
		Call:      lc.snapshotMeta(),
		Events:    append([]LiveEvent(nil), lc.events...),
		Truncated: lc.truncated,
	}
	return snap, sub, nil
}

// List devolve as chamadas ao vivo da organização, da mais antiga para a mais nova.
func (h *LiveHub) List(orgID string) []LiveCall {
	h.mu.Lock()
	defer h.mu.Unlock()
	out := make([]LiveCall, 0)
	for _, lc := range h.calls {
		if lc.orgID == orgID {
			out = append(out, lc.snapshotMeta())
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].StartedAt.Equal(out[j].StartedAt) {
			return out[i].ConversationID < out[j].ConversationID
		}
		return out[i].StartedAt.Before(out[j].StartedAt)
	})
	return out
}

// Count é quantas chamadas da organização estão ao vivo.
func (h *LiveHub) Count(orgID string) int {
	h.mu.Lock()
	defer h.mu.Unlock()
	n := 0
	for _, lc := range h.calls {
		if lc.orgID == orgID {
			n++
		}
	}
	return n
}

func (lc *liveCall) snapshotMeta() LiveCall {
	m := lc.meta
	m.Monitors = len(lc.subs)
	m.Capabilities = LiveCapabilities{TransferTargets: []LiveTransferTarget{}}
	// Os comandos só valem depois que a sessão os aceita e a chamada está ativa.
	if lc.ctl != nil && lc.meta.Status == "active" {
		m.Capabilities.EndCall = true
		m.Capabilities.TransferTargets = append(m.Capabilities.TransferTargets, lc.caps.TransferTargets...)
	}
	return m
}

// addTranscript junta fragmentos consecutivos do mesmo falante, como o painel faz na tela da
// conversa. Outro falante recomeça o texto.
func (lc *liveCall) addTranscript(evType, rawOrig string) {
	speaker := "caller"
	if evType == "agent_transcript" {
		speaker = "agent"
	}
	hasLeading := len(rawOrig) > 0 && isSpaceRune(firstRune(rawOrig))
	hasTrailing := len(rawOrig) > 0 && isSpaceRune(lastRune(rawOrig))
	text := strings.TrimSpace(rawOrig)
	same := lc.meta.LastSpeaker == speaker
	if text == "" {
		if same {
			lc.lastTrailingSpace = true
		}
		return
	}
	if speaker == "agent" && liveAgentNoise.MatchString(text) {
		return
	}
	if same {
		boundary := lc.lastTrailingSpace || hasLeading
		lc.meta.LastText = appendTranscriptFragment(lc.meta.LastText, text, boundary)
	} else {
		lc.meta.LastSpeaker = speaker
		lc.meta.LastText = text
	}
	lc.lastTrailingSpace = hasTrailing
	lc.meta.LastText = tailRunes(lc.meta.LastText, liveLastTextRunes)
}

var liveAgentNoise = regexp.MustCompile(`(?i)call has been terminated|call is terminated|ending the call|\*\*|\*   `)

func firstRune(s string) rune { r, _ := utf8.DecodeRuneInString(s); return r }
func lastRune(s string) rune  { r, _ := utf8.DecodeLastRuneInString(s); return r }
func isSpaceRune(r rune) bool { return strings.TrimSpace(string(r)) == "" }

// tailRunes mantém os últimos n caracteres, cortando sempre em limite de caractere.
func tailRunes(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	r := []rune(s)
	return string(r[len(r)-n:])
}

var standalonePTWords = map[string]bool{}

func init() {
	for _, w := range strings.Fields("a as o os um uma de da do das dos em na no nas nos por para pra pro com sem sob sobre que se mas ou e é não sim já só mais bem bom boa muito como quando onde eu tu ele ela nós você vocês eles elas me te lhe meu minha seu sua seus suas esse essa isso este esta isto hoje agora então lá aqui aí ali vou vai foi são está tá tem ter falar internet dados confirmados encontra saber plano gigas") {
		standalonePTWords[w] = true
	}
}

var (
	reLeadPunct = regexp.MustCompile(`^[.,!?;:)\]]`)
	reEndWord   = regexp.MustCompile(`([a-záàâãéêíóôõúçA-ZÁÀÂÃÉÊÍÓÔÕÚÇ]+)$`)
	reStartWord = regexp.MustCompile(`^([a-záàâãéêíóôõúçA-ZÁÀÂÃÉÊÍÓÔÕÚÇ]+)`)
	reEndLetter = regexp.MustCompile(`[a-záàâãéêíóôõúçA-ZÁÀÂÃÉÊÍÓÔÕÚÇ]$`)
	reStartLow  = regexp.MustCompile(`^[a-záàâãéêíóôõúç]`)
)

// appendTranscriptFragment espelha a função de mesmo nome da tela de conversa do painel.
func appendTranscriptFragment(existing, fragment string, hasSpaceBoundary bool) string {
	prev := strings.TrimRight(existing, " \t\r\n")
	next := strings.TrimSpace(fragment)
	if prev == "" {
		return next
	}
	if next == "" {
		return prev
	}
	if reLeadPunct.MatchString(next) {
		return prev + next
	}
	if hasSpaceBoundary {
		return prev + " " + next
	}
	lw := reEndWord.FindStringSubmatch(prev)
	fw := reStartWord.FindStringSubmatch(next)
	if lw != nil && fw != nil {
		if standalonePTWords[strings.ToLower(lw[1])] || standalonePTWords[strings.ToLower(fw[1])] {
			return prev + " " + next
		}
	}
	if reEndLetter.MatchString(prev) && reStartLow.MatchString(next) {
		return prev + next
	}
	return prev + " " + next
}
