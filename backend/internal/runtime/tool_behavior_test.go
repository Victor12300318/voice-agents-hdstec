package runtime

import (
	"encoding/binary"
	"strings"
	"testing"

	"voiceagent/internal/store"
)

func strPtr(s string) *string { return &s }

func TestNewToolBehavior(t *testing.T) {
	def := newToolBehavior(store.WebhookConfig{})
	if def.BlockInterruptions || def.Sound != "" || def.WaitForSpeech || def.SoundAlways {
		t.Fatalf("configuração vazia não deve mudar o comportamento: %#v", def)
	}
	// Valores do painel
	panel := newToolBehavior(store.WebhookConfig{InterruptionMode: "block", ToolCallSound: strPtr("typing"), ToolCallSoundBehavior: "always", ExecutionMode: "post_tool_speech", ToolErrorHandlingMode: "Hide"})
	if !panel.BlockInterruptions || panel.BlockThroughTurn || panel.Sound != "typing" || !panel.SoundAlways || !panel.WaitForSpeech || panel.ErrorMode != "hide" {
		t.Fatalf("leitura dos valores do painel: %#v", panel)
	}
	// Valores exportados da ElevenLabs
	el := newToolBehavior(store.WebhookConfig{InterruptionMode: "disable_during_tool_and_turn", ToolCallSound: strPtr("processing"), ToolCallSoundBehavior: "auto"})
	if !el.BlockInterruptions || !el.BlockThroughTurn || el.Sound != "processing" || el.SoundAlways {
		t.Fatalf("leitura dos valores da ElevenLabs: %#v", el)
	}
	if b := newToolBehavior(store.WebhookConfig{InterruptionMode: "allow", ToolCallSound: strPtr("desconhecido"), ExecutionMode: "async"}); b.BlockInterruptions || b.Sound != "" || b.WaitForSpeech {
		t.Fatalf("allow / som desconhecido / async não devem ativar nada: %#v", b)
	}
}

func TestDescribeToolForModel(t *testing.T) {
	base := store.Tool{Description: "Consulta o cadastro pelo CPF."}
	if got := describeToolForModel(base); got != "Consulta o cadastro pelo CPF." {
		t.Fatalf("auto não deve alterar a descrição: %q", got)
	}
	force := base
	force.Config.PreToolSpeech = "force"
	if got := describeToolForModel(force); !strings.HasPrefix(got, base.Description) || !strings.Contains(got, "ANTES de chamar") {
		t.Fatalf("force: %q", got)
	}
	none := base
	none.Config.PreToolSpeech = "none"
	if got := describeToolForModel(none); !strings.Contains(got, "em silêncio") {
		t.Fatalf("none: %q", got)
	}
}

func TestApplyToolErrorMode(t *testing.T) {
	raw := map[string]any{"success": false, "error": "HTTP 500 em https://n8n.interno/webhook/abc: " + strings.Repeat("x", 400)}
	ok := map[string]any{"success": true, "data": 1}
	for _, mode := range []string{"auto", "passthrough", "hide", "summarized", ""} {
		if got := applyToolErrorMode(mode, "success", ok); got["data"] != 1 {
			t.Fatalf("modo %q não pode alterar um resultado de sucesso", mode)
		}
	}
	if got := applyToolErrorMode("passthrough", "error", raw); got["error"] != raw["error"] {
		t.Fatal("passthrough deve manter o erro original")
	}
	hidden := applyToolErrorMode("hide", "error", raw)
	if msg := hidden["error"].(string); strings.Contains(msg, "n8n") || strings.Contains(msg, "500") || hidden["success"] != false {
		t.Fatalf("hide vazou detalhes: %v", hidden)
	}
	sum := applyToolErrorMode("summarized", "error", raw)
	if msg := sum["error"].(string); len([]rune(msg)) > 161 || !strings.HasPrefix(msg, "HTTP 500") {
		t.Fatalf("summarized: %q", msg)
	}
}

func TestToolSoundLoop(t *testing.T) {
	if toolSoundLoop("", 24000) != nil || toolSoundLoop("outro", 24000) != nil {
		t.Fatal("som não configurado deve devolver nil")
	}
	for _, kind := range []string{"typing", "processing"} {
		for _, rate := range []int{8000, 24000} {
			pcm := toolSoundLoop(kind, rate)
			if len(pcm) != rate*2*2 {
				t.Fatalf("%s@%d: esperava 2 s (%d bytes), veio %d", kind, rate, rate*4, len(pcm))
			}
			peak, nonZero := 0, 0
			for i := 0; i+1 < len(pcm); i += 2 {
				s := int(int16(binary.LittleEndian.Uint16(pcm[i:])))
				if s < 0 {
					s = -s
				}
				if s > peak {
					peak = s
				}
				if s > 200 {
					nonZero++
				}
			}
			// Audível, mas bem abaixo do volume da fala; e a maior parte do loop é silêncio.
			if peak < 1500 || peak > 12000 {
				t.Errorf("%s@%d: pico fora da faixa: %d", kind, rate, peak)
			}
			if frac := float64(nonZero) / float64(len(pcm)/2); frac > 0.5 {
				t.Errorf("%s@%d: som contínuo demais (%.0f%% do tempo)", kind, rate, frac*100)
			}
			// O loop precisa começar e terminar em silêncio para emendar sem clique.
			first := int16(binary.LittleEndian.Uint16(pcm[0:]))
			last := int16(binary.LittleEndian.Uint16(pcm[len(pcm)-2:]))
			if first != 0 || last != 0 {
				t.Errorf("%s@%d: bordas do loop não estão em silêncio (%d, %d)", kind, rate, first, last)
			}
		}
	}
}
