package runtime

import (
	"context"
	"errors"
	"strings"
	"time"

	"voiceagent/internal/store"
)

// Limites de chamadas por Agent (padrão ElevenLabs "call limits"): simultâneas e por dia.
// Valem para chamadas reais; Test Conversations não contam nem são bloqueadas.

var (
	ErrConcurrencyLimit = errors.New("limite de chamadas simultâneas do agente atingido")
	ErrDailyLimit       = errors.New("limite diário de chamadas do agente atingido")
)

const defaultBusyMessage = "No momento todos os nossos atendentes estão ocupados. Por favor, ligue novamente em alguns instantes."

// BusyMessage devolve a frase dita a quem liga quando um limite foi atingido.
func BusyMessage(cfg store.AgentConfig) string {
	if l := cfg.SystemToolsConfig.CallLimits; l != nil && strings.TrimSpace(l.BusyMessage) != "" {
		return strings.TrimSpace(l.BusyMessage)
	}
	return defaultBusyMessage
}

// evaluateCallLimits decide se uma nova chamada cabe nos limites, dadas as contagens atuais
// (que ainda não incluem a chamada que está chegando).
func evaluateCallLimits(limits *store.CallLimitsConfig, active, today int, isTest bool) error {
	if limits == nil || isTest {
		return nil
	}
	if limits.ConcurrencyLimit > 0 && active >= limits.ConcurrencyLimit {
		return ErrConcurrencyLimit
	}
	if limits.DailyLimit > 0 && today >= limits.DailyLimit {
		return ErrDailyLimit
	}
	return nil
}

// startOfDay devolve a meia-noite de hoje no fuso do Agent.
func startOfDay(now time.Time, timezone string) time.Time {
	loc, err := time.LoadLocation(timezone)
	if err != nil || timezone == "" {
		loc = time.UTC
	}
	n := now.In(loc)
	return time.Date(n.Year(), n.Month(), n.Day(), 0, 0, 0, 0, loc)
}

// CheckCallLimits verifica se o Agent pode atender mais uma chamada agora. Se a contagem
// falhar (banco indisponível), a chamada é liberada: o limite nunca derruba o atendimento.
func (rt *Runtime) CheckCallLimits(ctx context.Context, orgID, agentID string, cfg store.AgentConfig, isTest bool) error {
	limits := cfg.SystemToolsConfig.CallLimits
	if limits == nil || isTest || (limits.ConcurrencyLimit <= 0 && limits.DailyLimit <= 0) {
		return nil
	}
	// Uma chamada "em andamento" mais velha que a duração máxima do Agent é sobra de reinício.
	window := time.Duration(cfg.MaxDurationSeconds)*time.Second + 2*time.Minute
	if cfg.MaxDurationSeconds <= 0 {
		window = 62 * time.Minute
	}
	active, today, err := rt.Store.AgentCallCounts(ctx, orgID, agentID, window, startOfDay(time.Now(), cfg.Timezone))
	if err != nil {
		if rt.Log != nil {
			rt.Log.Warn("call_limits_count_failed", "agent_id", agentID, "error", err)
		}
		return nil
	}
	return evaluateCallLimits(limits, active, today, isTest)
}
