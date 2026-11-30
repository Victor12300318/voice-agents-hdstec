package openai

import (
	"strings"
	"testing"

	"voiceagent/internal/voice"
)

// Um Speaker Prompt longo vai inteiro, e quem escreveu a própria política de delegação não
// recebe a genérica por cima.
func TestSpeakerPromptKeptWholeWithOwnDelegationPolicy(t *testing.T) {
	own := strings.Repeat("Regra de fala da atendente. ", 200) + "\nDelegation policy:\nDelegate to the backend when:\n- sempre.\n\nFIM-DO-PROMPT"
	cfg := voice.SessionConfig{Model: "gpt-live-1.1", Language: "pt-BR", SpeakerPrompt: own,
		Tools: []voice.ToolSpec{{Name: "encerrar_conversa", Description: "Encerra."}}}
	out := buildLiveSpeakerInstructions(cfg, "")
	if !strings.Contains(out, "FIM-DO-PROMPT") {
		t.Fatal("o Speaker Prompt foi cortado")
	}
	if strings.Count(out, "Delegate to the backend when:") != 1 || strings.Contains(out, "boleto") {
		t.Fatal("a política genérica foi acrescentada por cima da política do usuário")
	}
	cfg.SpeakerPrompt = "Você é a atendente."
	if out := buildLiveSpeakerInstructions(cfg, ""); !strings.Contains(out, "Delegate to the backend when:") {
		t.Fatal("sem política própria, a genérica deve continuar")
	}
}
