package runtime

import (
	"testing"
	"time"

	"voiceagent/internal/store"
)

func TestPlanSilence(t *testing.T) {
	s := time.Second
	cases := []struct {
		name          string
		flow          *store.ConversationFlowConfig
		guardian      bool
		askedToWait   bool
		watch         bool
		prompt, final time.Duration
	}{
		{"sem config e sem guardião: não vigia", nil, false, false, false, 13 * s, 13 * s},
		{"sem config, com guardião: padrão antigo", nil, true, false, true, 13 * s, 13 * s},
		{"guardião + agente pediu para aguardar", nil, true, true, true, 28 * s, 28 * s},
		{"config vazia equivale a sem config", &store.ConversationFlowConfig{}, false, false, false, 13 * s, 13 * s},
		{"turn timeout liga a vigilância sem guardião", &store.ConversationFlowConfig{TurnTimeoutSecs: 7}, false, false, true, 7 * s, 7 * s},
		{"turn timeout curto não vence o pedido de aguardar", &store.ConversationFlowConfig{TurnTimeoutSecs: 7}, false, true, true, 28 * s, 28 * s},
		{"turn timeout longo é mantido ao aguardar", &store.ConversationFlowConfig{TurnTimeoutSecs: 40}, false, true, true, 40 * s, 40 * s},
		{"encerramento total de 30 s com pergunta aos 10 s", &store.ConversationFlowConfig{TurnTimeoutSecs: 10, SilenceEndCallTimeoutSecs: 30}, false, false, true, 10 * s, 20 * s},
		{"encerramento menor que a pergunta usa o mínimo", &store.ConversationFlowConfig{TurnTimeoutSecs: 20, SilenceEndCallTimeoutSecs: 10}, false, false, true, 20 * s, 4 * s},
		{"só encerramento: pergunta no padrão", &store.ConversationFlowConfig{SilenceEndCallTimeoutSecs: 45}, false, false, true, 13 * s, 32 * s},
	}
	for _, c := range cases {
		got := planSilence(c.flow, c.guardian, c.askedToWait)
		if got.Watch != c.watch || got.PromptWait != c.prompt || got.EndWait != c.final {
			t.Errorf("%s: veio %+v; esperava watch=%v prompt=%v end=%v", c.name, got, c.watch, c.prompt, c.final)
		}
	}
}
