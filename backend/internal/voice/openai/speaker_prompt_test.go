package openai

import (
	"strings"
	"testing"

	"voiceagent/internal/voice"
)

// Um Speaker Prompt longo vai inteiro (antes era cortado em 4.000 caracteres), e a política de
// delegação do código continua sendo acrescentada: sem ela o GPT-Live 1.1 deixou de delegar.
func TestSpeakerPromptKeptWhole(t *testing.T) {
	own := strings.Repeat("Regra de fala da atendente. ", 200) + "\nDelegation policy:\nDelegate to the backend when:\n- sempre.\n\nFIM-DO-PROMPT"
	cfg := voice.SessionConfig{Model: "gpt-live-1.1", Language: "pt-BR", SpeakerPrompt: own,
		Tools: []voice.ToolSpec{{Name: "encerrar_conversa", Description: "Encerra."}}}
	out := buildLiveSpeakerInstructions(cfg, "")
	if !strings.Contains(out, "FIM-DO-PROMPT") {
		t.Fatal("o Speaker Prompt foi cortado")
	}
	if !strings.Contains(out, "Tool [encerrar_conversa]") {
		t.Fatal("a política de delegação do código deve continuar no prompt")
	}
}
