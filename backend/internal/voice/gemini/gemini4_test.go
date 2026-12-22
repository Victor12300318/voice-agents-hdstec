package gemini

import (
	"testing"

	"google.golang.org/genai"

	"voiceagent/internal/voice"
)

func TestThinkingLevel(t *testing.T) {
	cases := []struct {
		model, level string
		want         genai.ThinkingLevel
		on           bool
	}{
		// Gemini Live 1: mesma regra do Gemini 4 Live.
		{modelGeminiLive1, "", "", false},
		{modelGeminiLive1, "minimal", "", false},
		{modelGeminiLive1, "low", genai.ThinkingLevelLow, true},
		{modelGeminiLive1, "medium", genai.ThinkingLevelMedium, true},
		{modelGeminiLive1, "high", genai.ThinkingLevelHigh, true},
		{modelGeminiLive1, "xhigh", genai.ThinkingLevelHigh, true}, // a API recusa XHIGH
		// Gemini 4 Live: rápido por padrão, raciocina só quando pedido.
		{modelGemini4Live, "", "", false},
		{modelGemini4Live, "none", "", false},
		{modelGemini4Live, "minimal", "", false},
		{modelGemini4Live, "low", genai.ThinkingLevelLow, true},
		{modelGemini4Live, "Medium", genai.ThinkingLevelMedium, true},
		{modelGemini4Live, "high", genai.ThinkingLevelHigh, true},
		{modelGemini4Live, "xhigh", genai.ThinkingLevelHigh, true}, // a API não aceita XHIGH
		// Extended Thinking antigo: sempre raciocina.
		{"gemini-3.8-live-extended-thinking", "", genai.ThinkingLevelMedium, true},
		{"gemini-3.8-live-extended-thinking", "low", genai.ThinkingLevelLow, true},
		{"gemini-3.8-live-extended-thinking", "high", genai.ThinkingLevelHigh, true},
		// Demais modelos não aceitam nível.
		{"gemini-3.8-live", "high", "", false},
		{"gemini-3.1-flash-live-preview", "low", "", false},
	}
	for _, c := range cases {
		got, on := thinkingLevel(c.model, c.level)
		if got != c.want || on != c.on {
			t.Errorf("thinkingLevel(%q, %q) = %q, %v; queria %q, %v", c.model, c.level, got, on, c.want, c.on)
		}
	}
}

// No modo rápido as Tools comuns bloqueiam a fala até o resultado; com raciocínio a API só
// aceita chamadas assíncronas, e as Tools que encerram a chamada nunca bloqueiam.
func TestDeclarationsBlockingMatrix(t *testing.T) {
	tools := []voice.ToolSpec{{Name: "consultar_boleto"}, {Name: "end_call"}, {Name: "transferir_numero"}}
	cases := []struct {
		model    string
		thinking bool
		blocking bool
	}{
		{modelGeminiLive1, false, true},
		{modelGeminiLive1, true, false},
		{modelGemini4Live, false, true},
		{modelGemini4Live, true, false},
		{"gemini-3.8-live", false, true},
		{"gemini-3.8-live-extended-thinking", true, false},
		{"gemini-3.1-flash-live-preview", false, false},
	}
	for _, c := range cases {
		ds := declarations(c.model, c.thinking, tools)
		if got := ds[0].Behavior == genai.BehaviorBlocking; got != c.blocking {
			t.Errorf("%s (raciocínio=%v): Tool comum bloqueante = %v, queria %v", c.model, c.thinking, got, c.blocking)
		}
		for _, d := range ds[1:] {
			if d.Behavior == genai.BehaviorBlocking {
				t.Errorf("%s: %s não pode ser bloqueante", c.model, d.Name)
			}
		}
	}
}

func TestHalveRate(t *testing.T) {
	// 16 kHz: amostras 1, 2, 3, 4, 5 (little-endian) -> 8 kHz: 1, 3 (a 5ª fica sem par e é descartada).
	in := []byte{1, 0, 2, 0, 3, 0, 4, 0, 5, 0}
	got := halveRate(in)
	want := []byte{1, 0, 3, 0}
	if string(got) != string(want) {
		t.Errorf("halveRate = %v, queria %v", got, want)
	}
	if len(halveRate(nil)) != 0 {
		t.Error("entrada vazia deve devolver vazio")
	}
}

func TestGeminiLive1IsDefaultModel(t *testing.T) {
	cat := (&Provider{}).Catalog()
	if !cat.HasModel(modelGeminiLive1) || !cat.HasModel(modelGemini4Live) || !cat.HasModel("gemini-3.8-live") {
		t.Fatal("o catálogo precisa oferecer o Gemini Live 1 sem tirar o 4 Live nem o 3.8")
	}
	for _, m := range cat.Models {
		if m.Default != (m.ID == modelGeminiLive1) {
			t.Errorf("modelo padrão errado: %+v", m)
		}
	}
}

// O áudio de telefone vai em 8 kHz nos dois modelos da geração atual, e só neles.
func TestUnifiedLiveModels(t *testing.T) {
	for model, want := range map[string]bool{
		modelGeminiLive1: true, modelGemini4Live: true,
		"gemini-3.8-live": false, "gemini-3.8-live-extended-thinking": false, "gemini-live-duplex-1": false, "": false,
	} {
		if got := unifiedLive(model); got != want {
			t.Errorf("unifiedLive(%q) = %v, queria %v", model, got, want)
		}
	}
}
