package runtime

import (
	"errors"
	"testing"
	"time"

	"voiceagent/internal/store"
)

func TestEvaluateCallLimits(t *testing.T) {
	both := &store.CallLimitsConfig{ConcurrencyLimit: 2, DailyLimit: 10}
	cases := []struct {
		name          string
		limits        *store.CallLimitsConfig
		active, today int
		isTest        bool
		want          error
	}{
		{"sem configuração", nil, 99, 999, false, nil},
		{"limites zerados = sem limite", &store.CallLimitsConfig{}, 99, 999, false, nil},
		{"abaixo dos dois limites", both, 1, 9, false, nil},
		{"simultâneas no limite", both, 2, 0, false, ErrConcurrencyLimit},
		{"diárias no limite", both, 0, 10, false, ErrDailyLimit},
		{"os dois estourados: simultâneas primeiro", both, 5, 50, false, ErrConcurrencyLimit},
		{"conversa de teste nunca é bloqueada", both, 5, 50, true, nil},
		{"só diário configurado", &store.CallLimitsConfig{DailyLimit: 1}, 50, 0, false, nil},
	}
	for _, c := range cases {
		if got := evaluateCallLimits(c.limits, c.active, c.today, c.isTest); !errors.Is(got, c.want) || (c.want == nil && got != nil) {
			t.Errorf("%s: veio %v; esperava %v", c.name, got, c.want)
		}
	}
}

func TestStartOfDayAndBusyMessage(t *testing.T) {
	// 01:30 UTC de 2 de março ainda é 22:30 de 1º de março em São Paulo.
	now := time.Date(2026, 3, 2, 1, 30, 0, 0, time.UTC)
	sp := startOfDay(now, "America/Sao_Paulo")
	if want := time.Date(2026, 3, 1, 3, 0, 0, 0, time.UTC); !sp.Equal(want) {
		t.Errorf("início do dia em São Paulo = %v; esperava %v", sp.UTC(), want)
	}
	if utc := startOfDay(now, "Fuso/Invalido"); !utc.Equal(time.Date(2026, 3, 2, 0, 0, 0, 0, time.UTC)) {
		t.Errorf("fuso inválido deveria cair em UTC: %v", utc)
	}

	if got := BusyMessage(store.AgentConfig{}); got != defaultBusyMessage {
		t.Errorf("mensagem padrão: %q", got)
	}
	custom := store.AgentConfig{SystemToolsConfig: store.SystemToolsConfig{CallLimits: &store.CallLimitsConfig{BusyMessage: "  Linhas ocupadas.  "}}}
	if got := BusyMessage(custom); got != "Linhas ocupadas." {
		t.Errorf("mensagem configurada: %q", got)
	}
}
