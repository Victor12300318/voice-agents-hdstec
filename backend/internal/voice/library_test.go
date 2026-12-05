package voice

import (
	"reflect"
	"testing"
)

var testLibrary = []LibraryVoice{
	{ID: "pt-br-concierge-10", Name: "Concierge 10", Language: "pt-BR", Gender: "female", Pitch: "high", Context: "Enterprise Agent", Persona: "Concierge & EA (Hotel Concierge)", Description: "Warm and friendly."},
	{ID: "pt-br-concierge-2", Name: "Concierge 2", Language: "pt-BR", Gender: "male", Pitch: "low", Context: "Enterprise Agent | Conversational / Edu", Description: "Clear, calm voice."},
	{ID: "pt-br-narrator-1", Name: "Narrator 1", Language: "pt-BR", Gender: "male", Pitch: "medium", Context: "Content & Media", Description: "Storyteller."},
	{ID: "pt-pt-advisor-1", Name: "Advisor 1", Language: "pt-PT", Gender: "female", Pitch: "low", Context: "Enterprise Agent"},
	{ID: "en-us-advisor-1", Name: "Advisor 1", Language: "en-US", Gender: "female", Pitch: "low", Context: "Growth & Marketing"},
	{ID: "kore", Name: "Kore", Language: "en-US", Gender: "female", Pitch: "medium", Context: "Enterprise Agent"},
}

func ids(vs []LibraryVoice) []string {
	out := make([]string, len(vs))
	for i, v := range vs {
		out[i] = v.ID
	}
	return out
}

func TestFilterLibrary(t *testing.T) {
	cases := []struct {
		name string
		f    LibraryFilter
		want []string
	}{
		{"idioma exato, ordem natural pelo nome", LibraryFilter{Language: "pt-BR"}, []string{"pt-br-concierge-2", "pt-br-concierge-10", "pt-br-narrator-1"}},
		{"prefixo de idioma pega as variantes", LibraryFilter{Language: "pt"}, []string{"pt-br-concierge-2", "pt-br-concierge-10", "pt-br-narrator-1", "pt-pt-advisor-1"}},
		{"en casa com en-US", LibraryFilter{Language: "en"}, []string{"en-us-advisor-1", "kore"}},
		{"gênero", LibraryFilter{Language: "pt-BR", Gender: "female"}, []string{"pt-br-concierge-10"}},
		{"tom", LibraryFilter{Pitch: "low", Language: "pt"}, []string{"pt-br-concierge-2", "pt-pt-advisor-1"}},
		{"uso indicado, inclusive quando a voz tem dois", LibraryFilter{Language: "pt-BR", Context: "Conversational / Edu"}, []string{"pt-br-concierge-2"}},
		{"busca em português pelo gênero", LibraryFilter{Language: "pt-BR", Query: "feminina"}, []string{"pt-br-concierge-10"}},
		{"busca em português pelo tom, sem acento", LibraryFilter{Language: "pt-BR", Query: "médio"}, []string{"pt-br-narrator-1"}},
		{"busca em português pelo uso", LibraryFilter{Language: "pt-BR", Query: "narração"}, []string{"pt-br-narrator-1"}},
		{"todas as palavras precisam casar", LibraryFilter{Language: "pt-BR", Query: "concierge grave"}, []string{"pt-br-concierge-2"}},
		{"busca pelo texto original em inglês", LibraryFilter{Query: "storyteller"}, []string{"pt-br-narrator-1"}},
		{"sem resultado", LibraryFilter{Language: "pt-BR", Query: "inexistente"}, []string{}},
	}
	for _, c := range cases {
		if got := ids(FilterLibrary(testLibrary, c.f)); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: veio %v, queria %v", c.name, got, c.want)
		}
	}
}

func TestBuildLibraryFacets(t *testing.T) {
	f := BuildLibraryFacets(testLibrary, LibraryFilter{Language: "pt-BR"})
	if len(f.Languages) != 3 || f.Languages[0].ID != "pt-BR" || f.Languages[0].Count != 3 {
		t.Errorf("idiomas contam na biblioteca inteira, do mais usado ao menos: %+v", f.Languages)
	}
	if !reflect.DeepEqual(f.Genders, []LibraryFacet{{"male", 2}, {"female", 1}}) {
		t.Errorf("gêneros só do idioma escolhido: %+v", f.Genders)
	}
	// A voz com dois usos conta nos dois.
	if !reflect.DeepEqual(f.Contexts, []LibraryFacet{{"Enterprise Agent", 2}, {"Content & Media", 1}, {"Conversational / Edu", 1}}) {
		t.Errorf("usos: %+v", f.Contexts)
	}

	// Cada filtro só oferece o que existe junto com os outros: entre as masculinas de pt-BR não
	// há tom agudo, e o próprio gênero continua mostrando as duas opções.
	m := BuildLibraryFacets(testLibrary, LibraryFilter{Language: "pt-BR", Gender: "male"})
	if !reflect.DeepEqual(m.Pitches, []LibraryFacet{{"low", 1}, {"medium", 1}}) {
		t.Errorf("tons entre as masculinas: %+v", m.Pitches)
	}
	if !reflect.DeepEqual(m.Genders, []LibraryFacet{{"male", 2}, {"female", 1}}) {
		t.Errorf("o filtro de gênero não restringe as próprias opções: %+v", m.Genders)
	}
	// A busca por texto também entra na conta.
	q := BuildLibraryFacets(testLibrary, LibraryFilter{Language: "pt-BR", Query: "concierge"})
	if !reflect.DeepEqual(q.Pitches, []LibraryFacet{{"high", 1}, {"low", 1}}) {
		t.Errorf("tons entre os resultados da busca: %+v", q.Pitches)
	}
}

func TestFindLibraryVoice(t *testing.T) {
	if v, ok := FindLibraryVoice(testLibrary, "  KORE "); !ok || v.ID != "kore" {
		t.Errorf("a busca por ID ignora maiúsculas e espaços: %+v %v", v, ok)
	}
	if _, ok := FindLibraryVoice(testLibrary, ""); ok {
		t.Error("ID vazio não pode casar")
	}
}
