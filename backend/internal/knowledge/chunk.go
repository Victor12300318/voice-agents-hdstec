// Package knowledge implementa a busca (RAG) nas Knowledge Bases: em vez de o texto inteiro de
// uma base ir no prompt, o modelo recebe só as seções curtas e consulta o restante por uma
// ferramenta, que devolve apenas os trechos relevantes.
package knowledge

import (
	"regexp"
	"strings"
)

// Section é um trecho do documento sob um mesmo título.
type Section struct {
	Doc    string
	Title  string
	Body   string
	Inline bool // seção curta: continua indo inteira no prompt
	// Lead é o texto corrido de uma seção pesquisável (as regras que acompanham a tabela).
	// Quando é curto, continua no prompt e só as linhas da tabela vão para a busca.
	Lead string
}

// Chunk é a unidade devolvida pela busca: uma linha de tabela ou um bloco de texto.
type Chunk struct {
	Section int
	Header  string // cabeçalho da tabela a que a linha pertence ("" para texto corrido)
	Text    string
	tokens  []string
	vec     []float32
}

const (
	proseChunkChars = 700
	// Bases até este tamanho continuam inteiras no prompt: buscar nelas não economiza nada.
	inlineWholeLimit = 4000
	// Seções até inlineSectionLimit continuam no prompt, enquanto a soma couber em inlineBudget.
	inlineSectionLimit = 2500
	inlineBudget       = 5000
	leadLimit          = 900
)

// sectionProse devolve o texto corrido da seção, sem as linhas de tabela.
func sectionProse(body string) string {
	var lines []string
	for _, line := range strings.Split(body, "\n") {
		if _, ok := tableRows(line); ok {
			continue
		}
		if strings.TrimSpace(line) != "" {
			lines = append(lines, strings.TrimSpace(line))
		}
	}
	return strings.Join(lines, "\n")
}

var (
	headingRe   = regexp.MustCompile(`^\s{0,3}#{1,6}\s+(.+?)\s*#*\s*$`)
	separatorRe = regexp.MustCompile(`^:?-{2,}:?$`)
)

func splitSections(docName, content string) []Section {
	content = strings.ReplaceAll(content, "\r\n", "\n")
	var out []Section
	cur := Section{Doc: docName}
	var body []string
	flush := func() {
		cur.Body = strings.TrimSpace(strings.Join(body, "\n"))
		if cur.Body != "" {
			out = append(out, cur)
		}
		body = nil
	}
	for _, line := range strings.Split(content, "\n") {
		if m := headingRe.FindStringSubmatch(line); m != nil {
			flush()
			cur = Section{Doc: docName, Title: m[1]}
			continue
		}
		body = append(body, line)
	}
	flush()
	return out
}

func splitCells(piece string) []string {
	piece = strings.TrimSpace(piece)
	piece = strings.TrimPrefix(piece, "|")
	piece = strings.TrimSuffix(piece, "|")
	if strings.TrimSpace(piece) == "" {
		return nil
	}
	cells := strings.Split(piece, "|")
	for i := range cells {
		cells[i] = strings.TrimSpace(cells[i])
	}
	return cells
}

func renderRow(cells []string) string {
	return "| " + strings.Join(cells, " | ") + " |"
}

func isSeparatorRow(cells []string) bool {
	if len(cells) == 0 {
		return false
	}
	for _, c := range cells {
		if !separatorRe.MatchString(c) {
			return false
		}
	}
	return true
}

// tableRows devolve as linhas de tabela contidas em uma linha de texto. Trata também tabelas
// markdown "achatadas" em uma única linha, em que as linhas da tabela ficam separadas por "| |".
func tableRows(line string) ([][]string, bool) {
	t := strings.TrimSpace(line)
	if !strings.HasPrefix(t, "|") || strings.Count(t, "|") < 2 {
		return nil, false
	}
	if strings.Count(t, "| |") < 2 {
		cells := splitCells(t)
		if cells == nil {
			return nil, false
		}
		return [][]string{cells}, true
	}
	pieces := strings.Split(t, "| |")
	var rows [][]string
	width := 0
	var cur []string
	pending := false
	for _, piece := range pieces {
		cells := splitCells(piece)
		if pending {
			// "| |" no meio de uma linha era uma célula vazia, não uma quebra de linha.
			cur = append(cur, "")
		}
		cur = append(cur, cells...)
		if width == 0 {
			width = len(cur)
		}
		if len(cur) >= width {
			rows = append(rows, cur)
			cur = nil
			pending = false
		} else {
			pending = true
		}
	}
	if len(cur) > 0 {
		rows = append(rows, cur)
	}
	return rows, len(rows) > 0
}

func splitLongParagraph(p string) []string {
	if len(p) <= proseChunkChars+300 {
		return []string{p}
	}
	var out []string
	var b strings.Builder
	for _, sentence := range strings.SplitAfter(p, ". ") {
		if b.Len() > 0 && b.Len()+len(sentence) > proseChunkChars {
			out = append(out, strings.TrimSpace(b.String()))
			b.Reset()
		}
		b.WriteString(sentence)
	}
	if strings.TrimSpace(b.String()) != "" {
		out = append(out, strings.TrimSpace(b.String()))
	}
	return out
}

// chunkSection quebra o corpo de uma seção: cada linha de tabela vira um Chunk (com o cabeçalho
// guardado à parte) e o texto corrido é agrupado em blocos de até proseChunkChars.
func chunkSection(sectionIdx int, body string, skipProse bool) []Chunk {
	var out []Chunk
	header := ""
	var prose strings.Builder
	flushProse := func() {
		text := strings.TrimSpace(prose.String())
		prose.Reset()
		if text == "" || skipProse {
			return
		}
		for _, part := range splitLongParagraph(text) {
			out = append(out, Chunk{Section: sectionIdx, Text: part})
		}
	}
	for _, line := range strings.Split(body, "\n") {
		if rows, ok := tableRows(line); ok {
			flushProse()
			for _, cells := range rows {
				if isSeparatorRow(cells) {
					continue
				}
				if header == "" {
					header = renderRow(cells)
					continue
				}
				out = append(out, Chunk{Section: sectionIdx, Header: header, Text: renderRow(cells)})
			}
			continue
		}
		header = ""
		if strings.TrimSpace(line) == "" {
			if prose.Len() >= proseChunkChars/2 {
				flushProse()
			} else if prose.Len() > 0 {
				prose.WriteString("\n")
			}
			continue
		}
		if prose.Len()+len(line) > proseChunkChars && prose.Len() > 0 {
			flushProse()
		}
		prose.WriteString(line)
		prose.WriteString("\n")
	}
	flushProse()
	return out
}

// markInline decide quais seções continuam no prompt. Devolve false quando a base inteira é
// pequena e deve continuar inline.
func markInline(sections []Section) bool {
	total := 0
	for _, s := range sections {
		total += len(s.Body)
	}
	if total <= inlineWholeLimit {
		return false
	}
	used := 0
	searchable := false
	for i := range sections {
		n := len(sections[i].Body)
		if n <= inlineSectionLimit && used+n <= inlineBudget {
			sections[i].Inline = true
			used += n
		} else {
			searchable = true
			if lead := sectionProse(sections[i].Body); len(lead) <= leadLimit && len(lead) < n {
				sections[i].Lead = lead
			}
		}
	}
	return searchable
}
