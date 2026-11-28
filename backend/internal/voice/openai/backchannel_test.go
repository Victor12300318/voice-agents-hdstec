package openai

import "testing"

func TestIsBackchannel(t *testing.T) {
	for _, s := range []string{"Ok.", " É", "Uhum", "Tá bom", "Sim, certo.", "ah, entendi", ""} {
		if !isBackchannel(s) {
			t.Errorf("%q deveria ser só acompanhamento", s)
		}
	}
	for _, s := range []string{"Não", "Espera", "Não, não, eu quero anotar", "com Antônia", "Sim, mas eu queria outra coisa", "calma aí", "vinte e"} {
		if isBackchannel(s) {
			t.Errorf("%q deveria interromper", s)
		}
	}
}
