package runtime

import (
	"time"

	"voiceagent/internal/store"
)

// Fluxo da conversa em silêncio (padrão ElevenLabs "turn timeout" e "silence end call timeout").
//
// Quando o Caller fica mudo depois de uma fala do Agent, o runtime primeiro pede ao Agent que
// pergunte se ele continua na linha e, se o silêncio persistir, encerra com uma despedida.

const (
	defaultSilencePromptWait = 13 * time.Second // padrão histórico da plataforma
	longSilencePromptWait    = 28 * time.Second // quando o Agent pediu para aguardar ("vou verificar")
	minSilenceEndWait        = 4 * time.Second  // tempo mínimo para o Caller responder à pergunta
)

// silencePlan diz se o silêncio é vigiado e quanto esperar em cada etapa.
type silencePlan struct {
	Watch      bool          // vigia o silêncio do Caller
	PromptWait time.Duration // até perguntar se o Caller continua na linha
	EndWait    time.Duration // depois da pergunta, até encerrar
}

// planSilence combina a configuração do Agent com o padrão. guardianWatch indica que o Guardião
// já vigia o silêncio (comportamento anterior à configuração); agentAskedToWait, que a última
// fala do Agent pediu para o Caller aguardar.
func planSilence(flow *store.ConversationFlowConfig, guardianWatch, agentAskedToWait bool) silencePlan {
	p := silencePlan{Watch: guardianWatch, PromptWait: defaultSilencePromptWait}
	configured := flow != nil && flow.TurnTimeoutSecs > 0
	if configured {
		p.Watch = true
		p.PromptWait = time.Duration(flow.TurnTimeoutSecs) * time.Second
	}
	// Quem pede para aguardar não deve cobrar resposta logo em seguida.
	if agentAskedToWait && p.PromptWait < longSilencePromptWait {
		p.PromptWait = longSilencePromptWait
	}
	p.EndWait = p.PromptWait
	if flow != nil && flow.SilenceEndCallTimeoutSecs > 0 {
		p.Watch = true
		p.EndWait = time.Duration(flow.SilenceEndCallTimeoutSecs)*time.Second - p.PromptWait
		if p.EndWait < minSilenceEndWait {
			p.EndWait = minSilenceEndWait
		}
	}
	return p
}
