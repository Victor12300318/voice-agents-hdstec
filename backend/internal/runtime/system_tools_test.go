package runtime

import (
	"encoding/binary"
	"math"
	"testing"

	"voiceagent/internal/store"
	"voiceagent/internal/variables"
	"voiceagent/internal/voice"
)

func specNames(specs []voice.ToolSpec) map[string]voice.ToolSpec {
	out := map[string]voice.ToolSpec{}
	for _, s := range specs {
		out[s.Name] = s
	}
	return out
}

func TestExtraSystemToolSpecs(t *testing.T) {
	multi := voice.Catalog{Languages: []voice.Option{{ID: "pt-BR"}, {ID: "en-US"}, {ID: "es-ES"}}}
	single := voice.Catalog{Languages: []voice.Option{{ID: "pt-BR"}}}

	cfg := store.AgentConfig{
		SystemTools: []string{"encerrar_conversa", "pular_vez", "detectar_idioma", "reproduzir_dtmf", "atualizar_estado", "skip_turn"},
		Variables:   []variables.Declared{{Name: "cpf", Description: "CPF do cliente"}, {Name: "nome"}},
	}

	got := specNames(extraSystemToolSpecs(cfg, multi))
	for _, name := range []string{
		"pular_vez", "skip_turn", "detectar_idioma", "language_detection",
		"reproduzir_dtmf", "play_keypad_touch_tone", "atualizar_estado", "update_state",
	} {
		if _, ok := got[name]; !ok {
			t.Errorf("esperava a tool %q declarada", name)
		}
	}
	if len(got) != 8 {
		t.Errorf("esperava 8 specs sem duplicar aliases, veio %d", len(got))
	}
	if _, ok := got["encerrar_conversa"]; ok {
		t.Error("encerrar_conversa não deve ser declarada por extraSystemToolSpecs")
	}
	if n := len(got["update_state"].Parameters); n != 2 {
		t.Errorf("update_state deveria ter 1 parâmetro por Variable declarada, veio %d", n)
	}
	for _, p := range got["update_state"].Parameters {
		if p.Required {
			t.Errorf("parâmetro %q de update_state deveria ser opcional", p.Name)
		}
	}

	// Provider com um único idioma não oferece troca de idioma.
	if _, ok := specNames(extraSystemToolSpecs(cfg, single))["language_detection"]; ok {
		t.Error("language_detection não deveria existir com catálogo de 1 idioma")
	}
	// Sem Variables declaradas não há o que atualizar.
	noVars := store.AgentConfig{SystemTools: []string{"atualizar_estado"}}
	if specs := extraSystemToolSpecs(noVars, multi); len(specs) != 0 {
		t.Errorf("update_state sem Variables não deveria ser declarada, veio %d specs", len(specs))
	}
	// Agent sem as tools habilitadas não ganha nenhuma.
	if specs := extraSystemToolSpecs(store.AgentConfig{SystemTools: []string{"encerrar_conversa"}}, multi); len(specs) != 0 {
		t.Errorf("esperava 0 specs, veio %d", len(specs))
	}
}

func TestStateUpdatesFromArgs(t *testing.T) {
	declared := []variables.Declared{{Name: "cpf"}, {Name: "tentativas"}, {Name: "ativo"}}
	updates, ignored := stateUpdatesFromArgs(declared, map[string]any{
		"cpf":        "12345678901",
		"tentativas": float64(3),
		"ativo":      true,
		"horario":    "x", // System Variable/indefinida: ignorada
		"nome":       nil,
	})
	if updates["cpf"] != "12345678901" || updates["tentativas"] != "3" || updates["ativo"] != "true" {
		t.Fatalf("updates inesperados: %#v", updates)
	}
	if len(updates) != 3 {
		t.Fatalf("esperava 3 updates, veio %#v", updates)
	}
	if len(ignored) != 2 {
		t.Fatalf("esperava 2 ignorados (horario, nome), veio %#v", ignored)
	}
}

func TestResolveCatalogLanguage(t *testing.T) {
	cat := voice.Catalog{Languages: []voice.Option{{ID: "pt-BR"}, {ID: "en-US"}, {ID: "es-ES"}}}
	cases := map[string]string{"en-US": "en-US", "EN_us": "en-US", "es": "es-ES", "pt-PT": "pt-BR", " en ": "en-US"}
	for in, want := range cases {
		got, ok := resolveCatalogLanguage(cat, in)
		if !ok || got.ID != want {
			t.Errorf("resolveCatalogLanguage(%q) = %q, %v; esperava %q", in, got.ID, ok, want)
		}
	}
	for _, in := range []string{"", "ja", "xx-YY"} {
		if _, ok := resolveCatalogLanguage(cat, in); ok {
			t.Errorf("resolveCatalogLanguage(%q) deveria falhar", in)
		}
	}
}

func TestNormalizeDTMFSequence(t *testing.T) {
	if got, err := normalizeDTMFSequence("1 2-3, *#w W"); err != nil || got != "123*#wW" {
		t.Fatalf("normalize = %q, %v", got, err)
	}
	for _, bad := range []string{"", "  ", "12a", "ABCD"} {
		if _, err := normalizeDTMFSequence(bad); err == nil {
			t.Errorf("normalizeDTMFSequence(%q) deveria falhar", bad)
		}
	}
	long := make([]byte, dtmfMaxSymbols+1)
	for i := range long {
		long[i] = '1'
	}
	if _, err := normalizeDTMFSequence(string(long)); err == nil {
		t.Error("sequência acima do limite deveria falhar")
	}
}

// goertzel mede a energia de uma frequência nas amostras.
func goertzel(samples []int16, sampleRate int, freq float64) float64 {
	w := 2 * math.Pi * freq / float64(sampleRate)
	coeff := 2 * math.Cos(w)
	var s0, s1, s2 float64
	for _, x := range samples {
		s0 = float64(x) + coeff*s1 - s2
		s2, s1 = s1, s0
	}
	return s1*s1 + s2*s2 - coeff*s1*s2
}

func TestGenerateDTMF(t *testing.T) {
	for _, rate := range []int{8000, 16000, 24000} {
		pcm, err := generateDTMF("5", rate)
		if err != nil {
			t.Fatal(err)
		}
		wantSamples := rate*60/1000 + rate*dtmfToneMS/1000 + rate*dtmfGapMS/1000
		if len(pcm) != wantSamples*2 {
			t.Fatalf("rate %d: esperava %d bytes, veio %d", rate, wantSamples*2, len(pcm))
		}
		samples := make([]int16, len(pcm)/2)
		peak := 0
		for i := range samples {
			samples[i] = int16(binary.LittleEndian.Uint16(pcm[i*2:]))
			if a := int(math.Abs(float64(samples[i]))); a > peak {
				peak = a
			}
		}
		if peak < 8000 || peak > 32767 {
			t.Fatalf("rate %d: pico fora do esperado: %d", rate, peak)
		}
		// "5" = 770 Hz + 1336 Hz; as demais frequências DTMF devem ter energia desprezível.
		on := math.Min(goertzel(samples, rate, 770), goertzel(samples, rate, 1336))
		for _, f := range []float64{697, 852, 941, 1209, 1477} {
			if off := goertzel(samples, rate, f); off > on/20 {
				t.Errorf("rate %d: energia em %v Hz alta demais (%.0f vs %.0f)", rate, f, off, on)
			}
		}
	}

	// Pausas: w = 0,5s e W = 1s de silêncio.
	a, _ := generateDTMF("1", 8000)
	b, _ := generateDTMF("1wW", 8000)
	if diff := len(b) - len(a); diff != 8000*1500/1000*2 {
		t.Fatalf("pausas w/W deveriam somar 1,5s, diferença de %d bytes", diff)
	}
	if _, err := generateDTMF("x", 8000); err == nil {
		t.Fatal("sequência inválida deveria falhar")
	}
}
