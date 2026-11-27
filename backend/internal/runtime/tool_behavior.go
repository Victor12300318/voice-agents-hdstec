package runtime

import (
	"math"
	"strings"

	"voiceagent/internal/store"
)

// Comportamentos por Tool no padrão ElevenLabs (configurados na gaveta da ferramenta) que o
// runtime aplica em volta da execução: fala antes da ferramenta, som enquanto ela roda,
// bloqueio de Interruption, momento da execução e tratamento de erros.

// toolBehavior é a leitura normalizada da configuração de uma Tool.
type toolBehavior struct {
	BlockInterruptions bool   // não deixa o Caller interromper enquanto a Tool roda
	BlockThroughTurn   bool   // ...e também durante a fala do Agent com o resultado
	Sound              string // "" | "typing" | "processing"
	SoundAlways        bool   // true: toca desde o início; false: só se a Tool demorar
	WaitForSpeech      bool   // post_tool_speech: só executa depois que a fala atual terminar
	ErrorMode          string // auto | summarized | passthrough | hide
}

func newToolBehavior(cfg store.WebhookConfig) toolBehavior {
	b := toolBehavior{ErrorMode: strings.ToLower(strings.TrimSpace(cfg.ToolErrorHandlingMode))}

	// Aceita os valores do painel ("allow" | "block") e os da ElevenLabs
	// ("disable_during_tool", "disable_during_tool_and_turn").
	mode := strings.ToLower(strings.TrimSpace(cfg.InterruptionMode))
	if mode != "" && mode != "allow" {
		b.BlockInterruptions = true
		b.BlockThroughTurn = strings.Contains(mode, "turn")
	}

	if cfg.ToolCallSound != nil {
		switch strings.ToLower(strings.TrimSpace(*cfg.ToolCallSound)) {
		case "typing":
			b.Sound = "typing"
		case "processing":
			b.Sound = "processing"
		}
	}
	b.SoundAlways = strings.EqualFold(strings.TrimSpace(cfg.ToolCallSoundBehavior), "always")
	b.WaitForSpeech = strings.EqualFold(strings.TrimSpace(cfg.ExecutionMode), "post_tool_speech")
	return b
}

// toolSoundAutoDelayMS: no modo "auto", o som só começa se a Tool ainda estiver rodando após este tempo.
const toolSoundAutoDelayMS = 900

// preToolSpeechInstruction devolve a orientação anexada à descrição da Tool. Os modelos
// speech-to-speech decidem sozinhos quando falar, então a fala prévia é dirigida por instrução.
func preToolSpeechInstruction(mode string) string {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case "force":
		return "ANTES de chamar esta ferramenta, diga obrigatoriamente uma frase curta avisando o cliente de que vai verificar (ex.: \"Só um instante, vou verificar.\") e chame a ferramenta no mesmo turno."
	case "none", "off":
		return "Chame esta ferramenta em silêncio: NÃO diga nada antes de chamá-la; fale apenas depois de receber o resultado."
	}
	return ""
}

func describeToolForModel(t store.Tool) string {
	desc := strings.TrimSpace(t.Description)
	if extra := preToolSpeechInstruction(t.Config.PreToolSpeech); extra != "" {
		if desc != "" {
			desc += "\n\n"
		}
		desc += extra
	}
	return desc
}

// applyToolErrorMode ajusta o que o modelo recebe quando a Tool falha.
//   - hide: o modelo só sabe que falhou, sem detalhes técnicos (não vaza URL, status HTTP etc.)
//   - summarized: mensagem de erro encurtada
//   - auto / passthrough: resultado original
func applyToolErrorMode(mode, status string, result map[string]any) map[string]any {
	if status == "success" {
		return result
	}
	switch mode {
	case "hide":
		return map[string]any{
			"success": false,
			"error":   "A operação não pôde ser concluída agora. Informe o cliente de forma cordial, sem citar detalhes técnicos.",
		}
	case "summarized":
		msg, _ := result["error"].(string)
		msg = strings.Join(strings.Fields(msg), " ")
		if r := []rune(msg); len(r) > 160 {
			msg = string(r[:160]) + "…"
		}
		if msg == "" {
			msg = "falha ao executar a ferramenta"
		}
		return map[string]any{"success": false, "error": msg}
	}
	return result
}

// toolSoundLoop sintetiza ~2 s de som de espera em PCM16 mono little-endian, pensado para tocar
// em loop sem emenda audível. Volume baixo: é pano de fundo, não deve competir com a fala.
func toolSoundLoop(kind string, sampleRate int) []byte {
	if sampleRate <= 0 {
		sampleRate = 24000
	}
	n := sampleRate * 2
	samples := make([]float64, n)

	switch kind {
	case "typing":
		// Teclas: estalos curtos de ruído filtrado, em intervalos irregulares (padrão fixo de 2 s).
		onsetsMS := []int{40, 170, 290, 470, 560, 700, 910, 1010, 1180, 1330, 1420, 1610, 1760, 1850}
		seed := uint32(0x9E3779B9)
		next := func() float64 {
			seed = seed*1664525 + 1013904223
			return float64(int32(seed)) / float64(math.MaxInt32)
		}
		for i, ms := range onsetsMS {
			start := sampleRate * ms / 1000
			dur := sampleRate * 22 / 1000
			gain := 0.75 + 0.25*math.Sin(float64(i)*1.7)
			var lp float64
			for k := 0; k < dur && start+k < n; k++ {
				env := math.Exp(-float64(k) / (float64(sampleRate) * 0.0045))
				// passa-banda simples: ruído menos sua própria média móvel
				noise := next()
				lp += 0.35 * (noise - lp)
				samples[start+k] += (noise - lp) * env * gain * 5200
			}
		}
	case "processing":
		// Dois "blips" suaves por segundo, com envelope em sino para não dar clique.
		for _, ms := range []int{120, 620, 1120, 1620} {
			start := sampleRate * ms / 1000
			dur := sampleRate * 110 / 1000
			for k := 0; k < dur && start+k < n; k++ {
				t := float64(k) / float64(sampleRate)
				env := math.Sin(math.Pi * float64(k) / float64(dur))
				samples[start+k] += env * env * 1500 * (math.Sin(2*math.Pi*660*t) + 0.4*math.Sin(2*math.Pi*990*t))
			}
		}
	default:
		return nil
	}

	out := make([]byte, n*2)
	for i, v := range samples {
		if v > 12000 {
			v = 12000
		} else if v < -12000 {
			v = -12000
		}
		s := int16(v)
		out[i*2] = byte(s)
		out[i*2+1] = byte(uint16(s) >> 8)
	}
	return out
}
