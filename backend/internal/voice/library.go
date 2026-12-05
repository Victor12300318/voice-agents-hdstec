package voice

import (
	"sort"
	"strconv"
	"strings"
	"unicode"
)

// LibraryVoice é uma voz da biblioteca estendida de um provider (além das vozes fixas do
// Catalog), com os atributos que o provider publica para busca e filtro.
type LibraryVoice struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Language    string `json:"language"` // BCP-47, ex.: pt-BR
	Region      string `json:"region,omitempty"`
	Accent      string `json:"accent,omitempty"`
	Persona     string `json:"persona,omitempty"`
	Context     string `json:"context,omitempty"` // uso indicado; pode trazer mais de um, separados por " | "
	Gender      string `json:"gender,omitempty"`  // female | male
	Pitch       string `json:"pitch,omitempty"`   // low | medium | high
	Description string `json:"description,omitempty"`
}

// VoiceLibrarian é implementado pelo Provider que tem uma biblioteca de vozes além do Catalog.
type VoiceLibrarian interface {
	// LibraryVoices devolve a biblioteca em memória. loaded=false enquanto ela ainda não foi
	// carregada do provider nenhuma vez.
	LibraryVoices() (voices []LibraryVoice, loaded bool)
	// LibraryModels são os modelos que aceitam as vozes da biblioteca.
	LibraryModels() []string
}

// FindLibraryVoice procura uma voz pelo ID, sem diferenciar maiúsculas de minúsculas.
func FindLibraryVoice(vs []LibraryVoice, id string) (LibraryVoice, bool) {
	id = strings.TrimSpace(id)
	if id == "" {
		return LibraryVoice{}, false
	}
	for _, v := range vs {
		if strings.EqualFold(v.ID, id) {
			return v, true
		}
	}
	return LibraryVoice{}, false
}

// LibraryFilter são os filtros da busca de vozes. Campo vazio não filtra.
type LibraryFilter struct {
	Language string // "pt-BR" casa só com pt-BR; "pt", "en" ou "es" casam com todas as variantes
	Gender   string
	Pitch    string
	Context  string
	Query    string // palavras soltas; todas precisam aparecer
}

// LibraryFacet é um valor de filtro com a quantidade de vozes que o têm.
type LibraryFacet struct {
	ID    string `json:"id"`
	Count int    `json:"count"`
}

// LibraryFacets são os valores disponíveis para cada filtro.
type LibraryFacets struct {
	Languages []LibraryFacet `json:"languages"` // sobre a biblioteca inteira
	Genders   []LibraryFacet `json:"genders"`   // estes três, entre as vozes que atendem aos outros filtros
	Pitches   []LibraryFacet `json:"pitches"`
	Contexts  []LibraryFacet `json:"contexts"`
}

// languageMatches diz se o idioma da voz atende ao filtro (exato, ou prefixo como "en" -> "en-US").
func languageMatches(voiceLang, filter string) bool {
	if filter == "" {
		return true
	}
	vl, f := strings.ToLower(voiceLang), strings.ToLower(strings.TrimSpace(filter))
	return vl == f || strings.HasPrefix(vl, f+"-")
}

// voiceContexts separa os usos indicados de uma voz ("A | B" -> A, B).
func voiceContexts(v LibraryVoice) []string {
	var out []string
	for _, c := range strings.Split(v.Context, "|") {
		if c = strings.TrimSpace(c); c != "" {
			out = append(out, c)
		}
	}
	return out
}

// Os atributos vêm em inglês do provider; estes termos deixam a busca funcionar em português.
var searchSynonyms = map[string]string{
	"female": "feminina feminino mulher", "male": "masculina masculino homem",
	"low": "grave", "medium": "medio media", "high": "agudo aguda",
	"enterprise agent":       "atendimento empresa corporativo call center suporte",
	"content & media":        "conteudo midia narracao locucao",
	"conversational / edu":   "conversa educacao ensino assistente",
	"growth & marketing":     "marketing vendas propaganda comercial",
	"wellness & culture":     "bem-estar bem estar cultura",
	"entertainment & gaming": "entretenimento jogos games",
}

// foldText deixa o texto em minúsculas e sem acentos, para a busca não depender deles.
func foldText(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(s) {
		switch r {
		case 'á', 'à', 'â', 'ã', 'ä':
			r = 'a'
		case 'é', 'è', 'ê', 'ë':
			r = 'e'
		case 'í', 'ì', 'î', 'ï':
			r = 'i'
		case 'ó', 'ò', 'ô', 'õ', 'ö':
			r = 'o'
		case 'ú', 'ù', 'û', 'ü':
			r = 'u'
		case 'ç':
			r = 'c'
		case 'ñ':
			r = 'n'
		}
		b.WriteRune(r)
	}
	return b.String()
}

func searchText(v LibraryVoice) string {
	parts := []string{v.ID, v.Name, v.Language, v.Accent, v.Persona, v.Context, v.Gender, v.Pitch, v.Description,
		searchSynonyms[strings.ToLower(v.Gender)], searchSynonyms[strings.ToLower(v.Pitch)]}
	for _, c := range voiceContexts(v) {
		parts = append(parts, searchSynonyms[strings.ToLower(c)])
	}
	return foldText(strings.Join(parts, " "))
}

// matchVoice diz se a voz atende ao filtro; words são as palavras da busca, já normalizadas.
func matchVoice(v LibraryVoice, f LibraryFilter, words []string) bool {
	if !languageMatches(v.Language, f.Language) {
		return false
	}
	if f.Gender != "" && !strings.EqualFold(v.Gender, f.Gender) {
		return false
	}
	if f.Pitch != "" && !strings.EqualFold(v.Pitch, f.Pitch) {
		return false
	}
	if f.Context != "" {
		found := false
		for _, c := range voiceContexts(v) {
			found = found || strings.EqualFold(c, f.Context)
		}
		if !found {
			return false
		}
	}
	if len(words) > 0 {
		text := searchText(v)
		for _, w := range words {
			if !strings.Contains(text, w) {
				return false
			}
		}
	}
	return true
}

// FilterLibrary devolve as vozes que atendem ao filtro, ordenadas por idioma e nome ("Advisor 2"
// antes de "Advisor 10").
func FilterLibrary(vs []LibraryVoice, f LibraryFilter) []LibraryVoice {
	words := strings.Fields(foldText(f.Query))
	out := make([]LibraryVoice, 0, 64)
	for _, v := range vs {
		if matchVoice(v, f, words) {
			out = append(out, v)
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Language != out[j].Language {
			return out[i].Language < out[j].Language
		}
		return naturalLess(out[i].Name, out[j].Name)
	})
	return out
}

// naturalLess compara nomes tratando o número final como número.
func naturalLess(a, b string) bool {
	ap, an := splitTrailingNumber(a)
	bp, bn := splitTrailingNumber(b)
	if ap != bp {
		return ap < bp
	}
	return an < bn
}

func splitTrailingNumber(s string) (string, int) {
	i := len(s)
	for i > 0 && unicode.IsDigit(rune(s[i-1])) {
		i--
	}
	n, _ := strconv.Atoi(s[i:])
	return strings.ToLower(strings.TrimSpace(s[:i])), n
}

// BuildLibraryFacets conta os valores de cada filtro. Idiomas contam na biblioteca inteira; cada
// um dos demais conta entre as vozes que atendem aos OUTROS filtros, para a lista só oferecer
// combinações que existem (com "masculina" escolhido, o tom "agudo" some se não houver nenhuma).
func BuildLibraryFacets(vs []LibraryVoice, f LibraryFilter) LibraryFacets {
	words := strings.Fields(foldText(f.Query))
	noGender, noPitch, noContext := f, f, f
	noGender.Gender, noPitch.Pitch, noContext.Context = "", "", ""
	langs, genders, pitches, contexts := map[string]int{}, map[string]int{}, map[string]int{}, map[string]int{}
	for _, v := range vs {
		langs[v.Language]++
		if v.Gender != "" && matchVoice(v, noGender, words) {
			genders[strings.ToLower(v.Gender)]++
		}
		if v.Pitch != "" && matchVoice(v, noPitch, words) {
			pitches[strings.ToLower(v.Pitch)]++
		}
		if matchVoice(v, noContext, words) {
			for _, c := range voiceContexts(v) {
				contexts[c]++
			}
		}
	}
	return LibraryFacets{Languages: sortedFacets(langs), Genders: sortedFacets(genders), Pitches: sortedFacets(pitches), Contexts: sortedFacets(contexts)}
}

func sortedFacets(m map[string]int) []LibraryFacet {
	out := make([]LibraryFacet, 0, len(m))
	for id, n := range m {
		if id != "" {
			out = append(out, LibraryFacet{ID: id, Count: n})
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Count != out[j].Count {
			return out[i].Count > out[j].Count
		}
		return out[i].ID < out[j].ID
	})
	return out
}
