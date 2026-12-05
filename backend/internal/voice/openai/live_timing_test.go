package openai

import (
	"strings"
	"testing"

	"voiceagent/internal/voice"
)

// A linha do tempo do áudio enviado devolve a hora em que cada posição saiu daqui.
func TestSentAudioTimeline(t *testing.T) {
	s := &openAILiveSession{}
	if got := s.sentWallMS(100); got != 0 {
		t.Fatalf("sem marcos deveria devolver 0, veio %d", got)
	}
	s.sentMarks = []sentMark{{100, 5000}, {200, 5100}, {300, 5230}}
	for audio, want := range map[int64]int64{100: 5000, 150: 5050, 200: 5100, 299: 5199, 300: 5230, 340: 5270} {
		if got := s.sentWallMS(audio); got != want {
			t.Errorf("sentWallMS(%d) = %d, queria %d", audio, got, want)
		}
	}
	if got := s.sentWallMS(50); got != 0 {
		t.Errorf("posição anterior à janela deveria devolver 0, veio %d", got)
	}

	n := &openAILiveSession{}
	for i := 0; i < 5000; i++ {
		n.noteAudioSent(20)
	}
	if n.sentAudioMS.Load() != 100000 {
		t.Errorf("total enviado = %d", n.sentAudioMS.Load())
	}
	if len(n.sentMarks) > 1200 {
		t.Errorf("a janela de marcos cresceu sem limite: %d", len(n.sentMarks))
	}
	if n.sentWallMS(99990) == 0 {
		t.Error("a posição mais recente precisa estar na janela")
	}
}

// A confirmação durante a delegação é pedida na hora e precisa ser curta: o prompt do Speaker
// não pode mais sugerir "só um instante" como resposta padrão.
func TestLiveWaitRuleIsShortAcknowledgement(t *testing.T) {
	if liveAckDelayMS != 0 {
		t.Errorf("liveAckDelayMS = %d, queria 0", liveAckDelayMS)
	}
	p := buildLiveSpeakerInstructions(voice.SessionConfig{
		Model: "gpt-live-1.1", Language: "pt-BR", SpeakerPrompt: "Você é a Ana.",
		Tools: []voice.ToolSpec{{Name: "consultar", Description: "Consulta."}},
	}, "")
	if !strings.Contains(p, liveWaitRule) {
		t.Error("o prompt do Speaker não traz a regra de espera")
	}
	if strings.Contains(p, "Só um instante enquanto verifico") {
		t.Error("o prompt ainda sugere a frase de espera antiga")
	}
}
