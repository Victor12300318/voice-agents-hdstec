package runtime

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"time"

	"voiceagent/internal/store"
	"voiceagent/internal/variables"
)

// Comandos do operador sobre uma chamada ao vivo (fase 2 do monitoramento).
//
//   - end_call roda direto no gancho da sessão: terminate e a gravação de eventos são seguros de
//     qualquer goroutine, e o comando não pode esperar a goroutine A, que às vezes fica segundos
//     dentro de uma tool ou esperando o áudio terminar de tocar.
//   - transfer_to_number mexe no estado que só a goroutine A toca (cfg, variáveis, transferência
//     pendente): vai por um canal que ela lê no select. Um comando que estourou o prazo da API é
//     cancelado por CAS e nunca roda depois.

// Tipos de comando aceitos.
const (
	CommandEndCall          = "end_call"
	CommandTransferToNumber = "transfer_to_number"
	// CommandContextualUpdate existe no contrato, mas ainda não é executado.
	CommandContextualUpdate = "contextual_update"
)

const (
	// operatorTransferTimeout limita a execução da transferência (o REFER do SIP já tem 8 s).
	operatorTransferTimeout = 20 * time.Second
)

// liveCommandTimeout é quanto a API espera a chamada pegar o comando (variável só para os testes).
var liveCommandTimeout = 5 * time.Second

var (
	// ErrLiveNotReady: a chamada ainda não aceita comandos (está iniciando).
	ErrLiveNotReady = errors.New("a chamada ainda está iniciando")
	// ErrCommandUnavailable: o comando não está disponível nesta chamada agora.
	ErrCommandUnavailable = errors.New("comando indisponível nesta chamada")
	// ErrCommandTimeout: a chamada não pegou o comando a tempo; ele foi cancelado e não roda mais.
	ErrCommandTimeout = errors.New("a chamada não respondeu ao comando a tempo")
	// ErrCommandFailed: o comando foi tentado e a operadora/PBX recusou ou não respondeu.
	ErrCommandFailed = errors.New("o comando falhou")
)

// CommandError carrega a mensagem para o operador e a categoria (para errors.Is).
type CommandError struct {
	Kind error
	Msg  string
}

func (e *CommandError) Error() string { return e.Msg }
func (e *CommandError) Unwrap() error { return e.Kind }

func commandUnavailable(format string, a ...any) error {
	return &CommandError{Kind: ErrCommandUnavailable, Msg: fmt.Sprintf(format, a...)}
}

// TransferCapable é implementado pelos transportes que de fato conseguem transferir a chamada
// (Twilio com credenciais, SIP direto). Quem não implementa não oferece transferência ao operador.
type TransferCapable interface {
	CanTransfer() bool
}

func transportCanTransfer(tr CallTransport) bool {
	c, ok := tr.(TransferCapable)
	return ok && c.CanTransfer()
}

// LiveTransferTarget é um destino que o operador pode escolher (uma regra de transferência).
type LiveTransferTarget struct {
	RuleIndex   int    `json:"rule_index"`
	Label       string `json:"label"`
	Destination string `json:"destination"`
}

// LiveCapabilities é o que o operador pode fazer agora na chamada.
type LiveCapabilities struct {
	EndCall         bool                 `json:"end_call"`
	TransferTargets []LiveTransferTarget `json:"transfer_targets"`
}

// LiveActor é quem mandou o comando: um usuário do painel ou um token de API.
type LiveActor struct {
	Type string `json:"type"` // user | token
	Name string `json:"name"`
}

// LiveCommand é um comando do operador.
type LiveCommand struct {
	Type      string
	RuleIndex int // só em transfer_to_number
	Actor     LiveActor
}

// LiveCommandResult é o que a sessão devolve quando aceita o comando.
type LiveCommandResult struct {
	Destination string
	Label       string
}

type liveTransferReply struct {
	res LiveCommandResult
	err error
}

const (
	transferPending int32 = iota
	transferTaken
	transferCancelled
)

// LiveTransferCall é um pedido de transferência a caminho da goroutine A da sessão.
type LiveTransferCall struct {
	RuleIndex int
	Actor     LiveActor
	state     atomic.Int32
	reply     chan liveTransferReply
}

// Claim marca o pedido como em execução. Devolve false se a API já desistiu dele: nesse caso a
// sessão o descarta sem rodar.
func (c *LiveTransferCall) Claim() bool {
	return c.state.CompareAndSwap(transferPending, transferTaken)
}

// Reply entrega a resposta a quem espera. Nunca bloqueia (o canal tem espaço para uma resposta).
func (c *LiveTransferCall) Reply(res LiveCommandResult, err error) {
	select {
	case c.reply <- liveTransferReply{res: res, err: err}:
	default:
	}
}

// LiveControl liga uma chamada ao vivo aos comandos do operador. É criado pela sessão.
type LiveControl struct {
	// EndCall encerra a chamada; é chamado direto, de qualquer goroutine.
	EndCall   func(actor LiveActor) error
	transfers chan *LiveTransferCall
	done      chan struct{}
}

// NewLiveControl cria o gancho. O canal de transferências tem espaço para um pedido: um segundo
// enquanto o primeiro não foi pego é recusado.
func NewLiveControl(endCall func(actor LiveActor) error) *LiveControl {
	return &LiveControl{
		EndCall:   endCall,
		transfers: make(chan *LiveTransferCall, 1),
		done:      make(chan struct{}),
	}
}

// Transfers é o canal que a goroutine A da sessão lê.
func (c *LiveControl) Transfers() <-chan *LiveTransferCall { return c.transfers }

// AttachControl registra os ganchos da sessão e o que a configuração ativa permite. Depois disso,
// e com a chamada ativa, o hub passa a aceitar comandos.
func (h *LiveHub) AttachControl(convID string, ctl *LiveControl, caps LiveCapabilities) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if lc := h.calls[convID]; lc != nil {
		lc.ctl = ctl
		lc.caps = caps
	}
}

// SetCapabilities recalcula o que o operador pode fazer (a chamada passou para outro Agent).
func (h *LiveHub) SetCapabilities(convID string, caps LiveCapabilities) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if lc := h.calls[convID]; lc != nil {
		lc.caps = caps
	}
}

// Command entrega um comando do operador à chamada. Erros: ErrLiveNotFound (não está ao vivo para
// esta organização, ou acabou no meio), ErrLiveNotReady, ErrCommandUnavailable, ErrCommandTimeout,
// ErrCommandFailed (use errors.Is; o texto de *CommandError serve de mensagem).
// Nunca segura o mutex do hub enquanto espera a sessão.
func (h *LiveHub) Command(ctx context.Context, orgID, convID string, cmd LiveCommand) (LiveCommandResult, error) {
	h.mu.Lock()
	lc := h.calls[convID]
	if lc == nil || lc.orgID != orgID {
		h.mu.Unlock()
		return LiveCommandResult{}, ErrLiveNotFound
	}
	ctl := lc.ctl
	ready := ctl != nil && lc.meta.Status == "active"
	targets := append([]LiveTransferTarget(nil), lc.caps.TransferTargets...)
	h.mu.Unlock()

	if !ready {
		return LiveCommandResult{}, &CommandError{Kind: ErrLiveNotReady, Msg: "a chamada ainda está iniciando; tente de novo em instantes"}
	}
	switch cmd.Type {
	case CommandEndCall:
		if err := ctl.EndCall(cmd.Actor); err != nil {
			return LiveCommandResult{}, err
		}
		return LiveCommandResult{}, nil
	case CommandTransferToNumber:
		if len(targets) == 0 {
			return LiveCommandResult{}, commandUnavailable("esta chamada não pode ser transferida para um número")
		}
		found := false
		for _, t := range targets {
			if t.RuleIndex == cmd.RuleIndex {
				found = true
				break
			}
		}
		if !found {
			return LiveCommandResult{}, commandUnavailable("a regra de transferência %d não existe nesta chamada", cmd.RuleIndex)
		}
		return h.sendTransfer(ctx, ctl, cmd)
	default:
		return LiveCommandResult{}, commandUnavailable("comando %q não disponível", cmd.Type)
	}
}

func (h *LiveHub) sendTransfer(ctx context.Context, ctl *LiveControl, cmd LiveCommand) (LiveCommandResult, error) {
	tc := &LiveTransferCall{RuleIndex: cmd.RuleIndex, Actor: cmd.Actor, reply: make(chan liveTransferReply, 1)}
	select {
	case ctl.transfers <- tc:
	default:
		return LiveCommandResult{}, commandUnavailable("já existe um comando de transferência em andamento nesta chamada")
	}
	timer := time.NewTimer(liveCommandTimeout)
	defer timer.Stop()

	// cancel tenta tirar o pedido da fila: se der certo ele nunca roda; se a sessão já o pegou, a
	// resposta dela é a que vale.
	cancel := func(notRun error) (LiveCommandResult, error) {
		if tc.state.CompareAndSwap(transferPending, transferCancelled) {
			return LiveCommandResult{}, notRun
		}
		select {
		case r := <-tc.reply:
			return r.res, r.err
		case <-ctl.done:
			select {
			case r := <-tc.reply:
				return r.res, r.err
			default:
				return LiveCommandResult{}, ErrLiveNotFound
			}
		}
	}
	select {
	case r := <-tc.reply:
		return r.res, r.err
	case <-timer.C:
		return cancel(&CommandError{Kind: ErrCommandTimeout, Msg: "a chamada não respondeu em 5 segundos; o comando foi cancelado e não será executado"})
	case <-ctl.done:
		return cancel(ErrLiveNotFound)
	case <-ctx.Done():
		return cancel(&CommandError{Kind: ErrCommandTimeout, Msg: "o pedido foi interrompido; o comando foi cancelado e não será executado"})
	}
}

// numberTransferToolEnabled diz se o Agent tem a tool de transferência para número ligada.
func numberTransferToolEnabled(cfg store.AgentConfig) bool {
	for _, st := range cfg.SystemTools {
		if isNumberTransferTool(st) {
			return true
		}
	}
	return false
}

// liveCapabilitiesFor calcula o que o operador pode pedir com a configuração ativa e o transporte.
// O índice é o da lista de regras com destino (o mesmo que resolveNumberTransfer usa).
func liveCapabilitiesFor(cfg store.AgentConfig, vars map[string]string, tr CallTransport) LiveCapabilities {
	caps := LiveCapabilities{TransferTargets: []LiveTransferTarget{}}
	if !transportCanTransfer(tr) || !numberTransferToolEnabled(cfg) {
		return caps
	}
	for i, r := range numberTransferRules(cfg) {
		caps.TransferTargets = append(caps.TransferTargets, LiveTransferTarget{
			RuleIndex:   i,
			Label:       strings.TrimSpace(r.Condition),
			Destination: strings.TrimSpace(variables.Render(r.Destination, vars)),
		})
	}
	return caps
}

// planOperatorTransfer valida o índice com rigor (sem o atalho da regra única de
// resolveNumberTransfer) e resolve o destino com a configuração e as variáveis de agora.
func planOperatorTransfer(cfg store.AgentConfig, vars map[string]string, tr CallTransport, idx int) (TransferRequest, error) {
	if !transportCanTransfer(tr) || !numberTransferToolEnabled(cfg) {
		return TransferRequest{}, commandUnavailable("esta chamada não pode ser transferida para um número")
	}
	rules := numberTransferRules(cfg)
	if len(rules) == 0 {
		return TransferRequest{}, commandUnavailable("este Agent não tem regras de transferência com destino")
	}
	if idx < 0 || idx >= len(rules) {
		return TransferRequest{}, commandUnavailable("a regra de transferência %d não existe nesta chamada", idx)
	}
	req, err := resolveNumberTransfer(cfg, map[string]any{"transfer_number": float64(idx)}, vars)
	if err != nil {
		return TransferRequest{}, commandUnavailable("%s", err.Error())
	}
	return req, nil
}

// monitorCommandPayload monta o evento monitor_command da linha do tempo. Nunca leva e-mail nem
// valor de token: o ator é só o nome.
func monitorCommandPayload(command string, actor LiveActor, status string, req *TransferRequest, errMsg string) map[string]any {
	p := map[string]any{
		"command": command,
		"status":  status,
		"actor":   map[string]any{"type": actor.Type, "name": actor.Name},
	}
	if req != nil {
		p["parameters"] = map[string]any{"rule_index": req.RuleIndex, "destination": req.Destination, "label": req.Condition}
	}
	if errMsg != "" {
		p["error"] = errMsg
	}
	return p
}

func truncateRunes(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}
