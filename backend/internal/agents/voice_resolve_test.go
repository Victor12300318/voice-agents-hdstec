package agents

import (
	"context"
	"strings"
	"testing"

	"voiceagent/internal/voice"
)

type libProvider struct {
	loaded bool
}

func (p *libProvider) Catalog() voice.Catalog {
	return voice.Catalog{Provider: "x", Label: "Provedor X",
		Models: []voice.Option{{ID: "novo", Default: true}, {ID: "antigo"}},
		Voices: []voice.Option{{ID: "Kore", Default: true}}}
}
func (p *libProvider) Connect(context.Context, voice.SessionConfig) (voice.Session, error) {
	return nil, nil
}
func (p *libProvider) LibraryVoices() ([]voice.LibraryVoice, bool) {
	if !p.loaded {
		return nil, false
	}
	return []voice.LibraryVoice{{ID: "kore", Name: "Kore", Language: "en-US"}, {ID: "pt-br-concierge-9", Name: "Concierge 9", Language: "pt-BR"}}, true
}
func (p *libProvider) LibraryModels() []string { return []string{"novo"} }

func TestResolveVoice(t *testing.T) {
	lib := &libProvider{loaded: true}
	cases := []struct {
		name            string
		p               voice.Provider
		model, id       string
		want, problemIn string
	}{
		{"voz clássica fica na grafia do catálogo", lib, "antigo", "kore", "Kore", ""},
		{"voz clássica com espaços", lib, "novo", "  KORE ", "Kore", ""},
		{"voz da biblioteca no modelo que a aceita", lib, "novo", "PT-BR-Concierge-9", "pt-br-concierge-9", ""},
		{"voz da biblioteca em modelo que não a fala", lib, "antigo", "pt-br-concierge-9", "pt-br-concierge-9", "só funciona com novo"},
		{"voz que não existe em lugar nenhum", lib, "novo", "inventada", "inventada", "não existe"},
		{"voz vazia", lib, "novo", "", "", "não existe"},
		{"biblioteca ainda não carregou: recusa em vez de aceitar no escuro", &libProvider{}, "novo", "pt-br-concierge-9", "pt-br-concierge-9", "ainda não carregou"},
		{"biblioteca não carregou, mas voz clássica passa", &libProvider{}, "novo", "Kore", "Kore", ""},
	}
	for _, c := range cases {
		got, problem := ResolveVoice(c.p, c.model, c.id)
		if got != c.want || (c.problemIn == "") != (problem == "") || !strings.Contains(problem, c.problemIn) {
			t.Errorf("%s: veio (%q, %q), queria (%q, contendo %q)", c.name, got, problem, c.want, c.problemIn)
		}
	}
}
