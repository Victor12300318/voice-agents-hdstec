package knowledge

import (
	"fmt"
	"math"
	"sort"
	"strings"
	"unicode"
)

// Index é a forma pesquisável de uma Knowledge Base.
type Index struct {
	KBID     string
	Name     string
	Hash     string
	Sections []Section
	Chunks   []Chunk
	// Searchable é false quando a base é pequena e continua inteira no prompt.
	Searchable bool
	// vectorsReady indica que os Chunks já têm embedding (busca híbrida); sem isso a busca é
	// só por palavras.
	vectorsReady  bool
	lastTopCosine float64
}

const (
	maxResultChars = 3500
	maxResultHits  = 60
	// Trechos com pontuação abaixo desta fração da melhor não são devolvidos.
	relativeCutoff = 0.6
	semanticTopK   = 6
	semanticWindow = 0.06
	// Abaixo desta similaridade o trecho mais próximo não tem relação com a pergunta.
	semanticMinCosine = 0.66
	weakLexicalFloor  = 0.45
)

var foldReplacer = strings.NewReplacer(
	"á", "a", "à", "a", "â", "a", "ã", "a", "ä", "a",
	"é", "e", "è", "e", "ê", "e", "ë", "e",
	"í", "i", "ì", "i", "î", "i", "ï", "i",
	"ó", "o", "ò", "o", "ô", "o", "õ", "o", "ö", "o",
	"ú", "u", "ù", "u", "û", "u", "ü", "u",
	"ç", "c", "ñ", "n",
)

func fold(s string) string {
	return foldReplacer.Replace(strings.ToLower(s))
}

var stopwords = map[string]bool{
	"de": true, "da": true, "do": true, "das": true, "dos": true, "e": true, "a": true, "o": true,
	"as": true, "os": true, "em": true, "no": true, "na": true, "nos": true, "nas": true,
	"um": true, "uma": true, "para": true, "por": true, "com": true, "que": true, "se": true,
	"ao": true, "aos": true, "ou": true, "qual": true, "quais": true, "como": true, "é": true,
	"the": true, "of": true, "and": true, "to": true, "in": true, "for": true,
}

func tokenize(s string) []string {
	var out []string
	seen := map[string]bool{}
	for _, tok := range strings.FieldsFunc(fold(s), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	}) {
		if stopwords[tok] || seen[tok] {
			continue
		}
		if len(tok) < 2 && !(tok[0] >= '0' && tok[0] <= '9') {
			continue
		}
		seen[tok] = true
		out = append(out, tok)
	}
	return out
}

// tokenMatch: 1 para palavra igual; 0,8 para o mesmo radical de 5 letras ("pediatra" e
// "pediatria", "cardiologista" e "cardiologia"). Números só casam se forem iguais.
func tokenMatch(q, c string) float64 {
	if q == c {
		return 1
	}
	if len(q) >= 5 && len(c) >= 5 && q[:5] == c[:5] && !isNumber(q) && !isNumber(c) {
		return 0.8
	}
	return 0
}

func isNumber(s string) bool {
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return s != ""
}

func bestMatch(q string, tokens []string) float64 {
	best := 0.0
	for _, t := range tokens {
		if m := tokenMatch(q, t); m > best {
			best = m
			if best == 1 {
				break
			}
		}
	}
	return best
}

func cosine(a, b []float32) float64 {
	if len(a) == 0 || len(a) != len(b) {
		return 0
	}
	var dot, na, nb float64
	for i := range a {
		dot += float64(a[i]) * float64(b[i])
		na += float64(a[i]) * float64(a[i])
		nb += float64(b[i]) * float64(b[i])
	}
	if na == 0 || nb == 0 {
		return 0
	}
	return dot / math.Sqrt(na*nb)
}

type hit struct {
	idx   int
	score float64
}

// rank pontua os Chunks pesquisáveis. A base é o casamento de palavras (termos raros pesam
// mais); o embedding da pergunta, quando disponível, acrescenta os trechos semanticamente
// próximos, o que cobre paráfrases ("médico do coração" → cardiologia).
func (ix *Index) rank(query string, queryVec []float32) []hit {
	qTokens := tokenize(query)
	n := len(ix.Chunks)
	if n == 0 {
		return nil
	}
	scores := make([]float64, n)

	if len(qTokens) > 0 {
		weights := make([]float64, len(qTokens))
		matches := make([][]float64, len(qTokens))
		totalWeight := 0.0
		for qi, q := range qTokens {
			matches[qi] = make([]float64, n)
			df := 0
			for ci := range ix.Chunks {
				m := bestMatch(q, ix.Chunks[ci].tokens)
				matches[qi][ci] = m
				if m > 0 {
					df++
				}
			}
			idf := math.Log(1 + float64(n)/float64(max(df, 1)))
			if df == 0 {
				idf = math.Log(1 + float64(n))
			}
			weights[qi] = idf * idf
			totalWeight += weights[qi]
		}
		for ci := range ix.Chunks {
			s := 0.0
			matched := 0
			for qi := range qTokens {
				if m := matches[qi][ci]; m > 0 {
					s += weights[qi] * m
					matched++
				}
			}
			if s == 0 {
				continue
			}
			s /= totalWeight
			// Entre trechos empatados, prefere o que tem menos coisa além do que foi pedido.
			unmatched := min(max(len(ix.Chunks[ci].tokens)-matched, 0), 8)
			scores[ci] = s / (1 + 0.03*float64(unmatched))
		}
	}

	lexTop := 0.0
	for _, v := range scores {
		lexTop = max(lexTop, v)
	}
	bonus := make([]float64, n)
	semantic := false
	if len(queryVec) > 0 && ix.vectorsReady {
		sem := make([]hit, 0, n)
		for ci := range ix.Chunks {
			if c := cosine(queryVec, ix.Chunks[ci].vec); c > 0 {
				sem = append(sem, hit{ci, c})
			}
		}
		sort.SliceStable(sem, func(i, j int) bool { return sem[i].score > sem[j].score })
		if len(sem) > 0 {
			ix.lastTopCosine = sem[0].score
		}
		for rank, h := range sem {
			if rank >= semanticTopK || h.score < sem[0].score-semanticWindow || h.score < semanticMinCosine {
				break
			}
			bonus[h.idx] = 0.6 - 0.05*float64(rank)
			semantic = true
		}
	}

	// Um trecho entra por casar as palavras da pergunta ou por proximidade semântica. As duas
	// portas são avaliadas em separado: o bônus semântico de um trecho não pode expulsar outro
	// que casou todas as palavras.
	lexFloor := lexTop * relativeCutoff
	if semantic {
		// Com a busca semântica cobrindo paráfrases, casamento parcial fraco é só ruído.
		lexFloor = max(lexFloor, weakLexicalFloor)
	}
	semTop := 0.0
	for ci := range scores {
		if bonus[ci] > 0 {
			semTop = max(semTop, scores[ci]+bonus[ci])
		}
	}
	var kept []hit
	for ci, s := range scores {
		byWords := s > 0 && s >= lexFloor
		byMeaning := bonus[ci] > 0 && s+bonus[ci] >= semTop*relativeCutoff
		if byWords || byMeaning {
			kept = append(kept, hit{ci, s + bonus[ci]})
		}
	}
	sort.SliceStable(kept, func(i, j int) bool { return kept[i].score > kept[j].score })
	return kept
}

// Result é o que a ferramenta de busca devolve ao modelo.
type Result struct {
	Text      string
	Hits      int
	Omitted   int // trechos relevantes que não couberam
	Mode      string
	Bases     []string
	ElapsedMS int64
}

// render monta o texto de resposta: os trechos escolhidos, na ordem do documento, agrupados
// por seção e com o cabeçalho da tabela repetido uma vez por grupo.
func (ix *Index) render(hits []hit, budget int) (string, int, int) {
	chosen := make([]int, 0, len(hits))
	used := 0
	for _, h := range hits {
		size := len(ix.Chunks[h.idx].Text) + 1
		if len(chosen) >= maxResultHits || (used+size > budget && len(chosen) > 0) {
			break
		}
		chosen = append(chosen, h.idx)
		used += size
	}
	omitted := len(hits) - len(chosen)
	sort.Ints(chosen)

	var b strings.Builder
	lastSection, lastHeader := -1, ""
	for _, ci := range chosen {
		c := ix.Chunks[ci]
		if c.Section != lastSection {
			sec := ix.Sections[c.Section]
			title := sec.Title
			if title == "" {
				title = sec.Doc
			}
			fmt.Fprintf(&b, "\n[Base %q — seção %q]\n", ix.Name, title)
			lastSection, lastHeader = c.Section, ""
		}
		if c.Header != "" && c.Header != lastHeader {
			b.WriteString(c.Header + "\n")
			lastHeader = c.Header
		}
		b.WriteString(c.Text + "\n")
	}
	return strings.TrimSpace(b.String()), len(chosen), omitted
}

// PointerText é o que entra no prompt no lugar do texto completo da base: as seções curtas
// inteiras e a lista das seções que só podem ser lidas pela ferramenta de busca.
func (ix *Index) PointerText(toolName string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "\n--- BASE DE CONHECIMENTO: %s (parte dela é consultada por busca) ---\n", ix.Name)
	var searchable []string
	seenTitle := map[string]bool{}
	for si, s := range ix.Sections {
		if s.Inline {
			if s.Title != "" {
				b.WriteString("### " + s.Title + "\n")
			}
			b.WriteString(s.Body + "\n\n")
			continue
		}
		title := s.Title
		if title == "" {
			title = s.Doc
		}
		if seenTitle[title] {
			continue
		}
		seenTitle[title] = true
		line := fmt.Sprintf("- Seção %q", title)
		for _, c := range ix.Chunks {
			if c.Section == si && c.Header != "" {
				line += " — tabela com as colunas " + c.Header
				break
			}
		}
		if s.Lead != "" {
			line += "\n  Regras desta seção: " + strings.ReplaceAll(s.Lead, "\n", "\n  ")
		}
		searchable = append(searchable, line)
	}
	b.WriteString("O CONTEÚDO DAS SEÇÕES ABAIXO NÃO ESTÁ NESTE TEXTO (só o título, as colunas e as regras). Para obter qualquer dado delas, chame a ferramenta " + toolName +
		" passando em \"pergunta\" o termo procurado (por exemplo, o nome que o cliente falou). " +
		"Use exatamente os valores devolvidos pela ferramenta; nunca deduza nem invente um valor dessas seções. " +
		"Se a busca não trouxer o que precisa, tente de novo com um sinônimo ou com o nome oficial.\n")
	b.WriteString(strings.Join(searchable, "\n"))
	fmt.Fprintf(&b, "\n--- FIM DA BASE %s ---\n", ix.Name)
	return b.String()
}
