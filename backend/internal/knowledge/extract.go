package knowledge

import (
	"archive/zip"
	"bytes"
	"encoding/csv"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/ledongthuc/pdf"
	"golang.org/x/net/html"
	"golang.org/x/net/html/charset"
	"golang.org/x/text/encoding/charmap"
)

// Importação de documentos: transforma arquivo ou página em texto no formato que o índice
// entende — títulos como "# Título" e tabelas com uma linha "| a | b |" por registro, para que
// cada linha de tabela vire um trecho pesquisável.

const (
	// MaxFileBytes é o maior arquivo aceito na importação.
	MaxFileBytes = 10 << 20
	// MaxDocumentChars é o maior texto de um documento. Com a busca desligada no Agent a base
	// entra inteira no prompt, então o limite continua o dos documentos colados.
	MaxDocumentChars = 200_000

	pdfTimeout = 30 * time.Second
)

// SupportedFileTypes são as extensões aceitas por ExtractFile.
var SupportedFileTypes = []string{".txt", ".md", ".csv", ".html", ".htm", ".docx", ".pdf"}

// ExtractFile devolve o texto de um arquivo, escolhendo o extrator pela extensão.
func ExtractFile(filename string, data []byte) (string, error) {
	var text string
	var err error
	switch ext := strings.ToLower(filepath.Ext(filename)); ext {
	case ".txt", ".md", ".markdown":
		text = decodeText(data)
	case ".csv":
		text, err = csvToText(data)
	case ".html", ".htm":
		_, text, err = ExtractHTML(data, "")
	case ".docx":
		text, err = docxToText(data)
	case ".pdf":
		text, err = pdfToText(data)
	default:
		return "", fmt.Errorf("tipo de arquivo não aceito (%s). Use: %s", ext, strings.Join(SupportedFileTypes, ", "))
	}
	if err != nil {
		return "", err
	}
	text = CleanText(text)
	if text == "" {
		return "", errors.New("nenhum texto encontrado no arquivo")
	}
	return text, nil
}

// decodeText devolve o conteúdo como UTF-8. Arquivos salvos no Windows costumam vir em
// windows-1252; quando o conteúdo não é UTF-8 válido, é convertido a partir dele.
func decodeText(data []byte) string {
	data = bytes.TrimPrefix(data, []byte("\xef\xbb\xbf"))
	if utf8.Valid(data) {
		return string(data)
	}
	if out, err := charmap.Windows1252.NewDecoder().Bytes(data); err == nil {
		return string(out)
	}
	return strings.ToValidUTF8(string(data), "")
}

var blankRunRe = regexp.MustCompile(`\n{3,}`)

// CleanText deixa o texto pronto para gravar: UTF-8 válido, sem NUL (o Postgres recusa), sem
// espaços no fim das linhas e sem sequências longas de linhas em branco.
func CleanText(s string) string {
	s = strings.ToValidUTF8(s, "")
	s = strings.NewReplacer("\x00", "", "\r\n", "\n", "\r", "\n", " ", " ", "​", "").Replace(s)
	lines := strings.Split(s, "\n")
	for i := range lines {
		lines[i] = strings.TrimRight(lines[i], " \t")
	}
	return strings.TrimSpace(blankRunRe.ReplaceAllString(strings.Join(lines, "\n"), "\n\n"))
}

var spaceRunRe = regexp.MustCompile(`\s+`)

func oneLine(s string) string { return strings.TrimSpace(spaceRunRe.ReplaceAllString(s, " ")) }

// tableRow escreve uma linha de tabela no formato do índice. Célula vazia vira "-": duas
// células vazias seguidas seriam lidas como quebra de linha de uma tabela achatada.
func tableRow(cells []string) string {
	out := make([]string, len(cells))
	for i, c := range cells {
		c = strings.ReplaceAll(oneLine(c), "|", "/")
		if c == "" {
			c = "-"
		}
		out[i] = c
	}
	return "| " + strings.Join(out, " | ") + " |"
}

// writeTable escreve as linhas com o separador de cabeçalho depois da primeira.
func writeTable(b *strings.Builder, rows [][]string) {
	wrote := 0
	for _, cells := range rows {
		empty := true
		for _, c := range cells {
			if oneLine(c) != "" {
				empty = false
				break
			}
		}
		if empty {
			continue
		}
		if wrote == 0 {
			b.WriteString("\n")
		}
		b.WriteString(tableRow(cells) + "\n")
		if wrote == 0 {
			b.WriteString("|" + strings.Repeat(" --- |", len(cells)) + "\n")
		}
		wrote++
	}
	if wrote > 0 {
		b.WriteString("\n")
	}
}

func csvToText(data []byte) (string, error) {
	text := decodeText(data)
	r := csv.NewReader(strings.NewReader(text))
	r.LazyQuotes = true
	r.FieldsPerRecord = -1
	if first, _, _ := strings.Cut(text, "\n"); strings.Count(first, ";") > strings.Count(first, ",") {
		r.Comma = ';'
	}
	rows, err := r.ReadAll()
	if err != nil {
		return "", fmt.Errorf("CSV inválido: %v", err)
	}
	var b strings.Builder
	writeTable(&b, rows)
	return b.String(), nil
}

// ---------------- HTML ----------------

var (
	htmlSkip = map[string]bool{
		"script": true, "style": true, "noscript": true, "svg": true, "template": true, "iframe": true,
		"nav": true, "footer": true, "head": true, "button": true, "select": true,
	}
	htmlBlock = map[string]bool{
		"p": true, "div": true, "section": true, "article": true, "main": true, "header": true, "aside": true,
		"ul": true, "ol": true, "blockquote": true, "pre": true, "dl": true, "dt": true, "dd": true,
		"figure": true, "figcaption": true, "address": true, "hr": true, "form": true, "body": true, "html": true,
	}
)

// ExtractHTML devolve o título e o texto de uma página. contentType (o cabeçalho HTTP, se
// houver) ajuda a descobrir a codificação.
func ExtractHTML(data []byte, contentType string) (title, text string, err error) {
	r, err := charset.NewReader(bytes.NewReader(data), contentType)
	if err != nil {
		r = bytes.NewReader(data)
	}
	doc, err := html.Parse(r)
	if err != nil {
		return "", "", fmt.Errorf("HTML inválido: %v", err)
	}
	var b strings.Builder
	var inline strings.Builder
	flush := func(prefix string) {
		if line := oneLine(inline.String()); line != "" {
			b.WriteString(prefix + line + "\n")
		}
		inline.Reset()
	}
	var innerText func(n *html.Node) string
	innerText = func(n *html.Node) string {
		if n.Type == html.TextNode {
			return n.Data
		}
		if n.Type == html.ElementNode && htmlSkip[n.Data] {
			return ""
		}
		var s strings.Builder
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			s.WriteString(innerText(c))
			s.WriteString(" ")
		}
		return s.String()
	}
	var tableRowsOf func(n *html.Node, rows *[][]string)
	tableRowsOf = func(n *html.Node, rows *[][]string) {
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			if c.Type != html.ElementNode {
				continue
			}
			if c.Data == "tr" {
				var cells []string
				for td := c.FirstChild; td != nil; td = td.NextSibling {
					if td.Type == html.ElementNode && (td.Data == "td" || td.Data == "th") {
						cells = append(cells, innerText(td))
					}
				}
				if len(cells) > 0 {
					*rows = append(*rows, cells)
				}
				continue
			}
			tableRowsOf(c, rows) // thead, tbody, tfoot
		}
	}
	var walk func(n *html.Node)
	walk = func(n *html.Node) {
		switch n.Type {
		case html.TextNode:
			inline.WriteString(n.Data)
			return
		case html.ElementNode:
			if n.Data == "title" && title == "" {
				title = oneLine(innerText(n))
			}
			if htmlSkip[n.Data] {
				if n.Data == "head" {
					for c := n.FirstChild; c != nil; c = c.NextSibling {
						if c.Type == html.ElementNode && c.Data == "title" {
							title = oneLine(innerText(c))
						}
					}
				}
				return
			}
			switch n.Data {
			case "br":
				flush("")
				return
			case "h1", "h2", "h3", "h4", "h5", "h6":
				flush("")
				if t := oneLine(innerText(n)); t != "" {
					b.WriteString("\n" + strings.Repeat("#", int(n.Data[1]-'0')) + " " + t + "\n\n")
				}
				return
			case "li":
				flush("")
				for c := n.FirstChild; c != nil; c = c.NextSibling {
					walk(c)
				}
				flush("- ")
				return
			case "table":
				flush("")
				var rows [][]string
				tableRowsOf(n, &rows)
				writeTable(&b, rows)
				return
			}
		}
		block := n.Type == html.ElementNode && htmlBlock[n.Data]
		if block {
			flush("")
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
		if block {
			flush("")
			b.WriteString("\n")
		}
	}
	walk(doc)
	flush("")
	return title, b.String(), nil
}

// ---------------- DOCX ----------------

var docxHeadingRe = regexp.MustCompile(`(?i)^(?:heading|t[ií]?tulo)\s*([1-6])$`)

func docxToText(data []byte) (string, error) {
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return "", errors.New("arquivo DOCX inválido")
	}
	var f *zip.File
	for _, zf := range zr.File {
		if zf.Name == "word/document.xml" {
			f = zf
		}
	}
	if f == nil {
		return "", errors.New("arquivo DOCX inválido: sem word/document.xml")
	}
	rc, err := f.Open()
	if err != nil {
		return "", err
	}
	defer rc.Close()
	dec := xml.NewDecoder(io.LimitReader(rc, 64<<20))

	var b strings.Builder
	var para strings.Builder // parágrafo atual
	var cell strings.Builder // célula atual (parágrafos juntos)
	var row []string
	var rows [][]string
	tableDepth, inText := 0, false
	heading, listItem := 0, false

	endParagraph := func() {
		text := oneLine(para.String())
		para.Reset()
		if tableDepth > 0 {
			if text != "" {
				cell.WriteString(text + " ")
			}
		} else if text != "" {
			switch {
			case heading > 0:
				b.WriteString("\n" + strings.Repeat("#", heading) + " " + text + "\n\n")
			case listItem:
				b.WriteString("- " + text + "\n")
			default:
				b.WriteString(text + "\n\n")
			}
		}
		heading, listItem = 0, false
	}
	for {
		tok, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return "", errors.New("arquivo DOCX inválido: " + err.Error())
		}
		switch t := tok.(type) {
		case xml.StartElement:
			switch t.Name.Local {
			case "tbl":
				tableDepth++
				if tableDepth == 1 {
					rows = nil
				}
			case "tr":
				if tableDepth == 1 {
					row = nil
				}
			case "tc":
				if tableDepth == 1 {
					cell.Reset()
				}
			case "t":
				inText = true
			case "tab", "br", "cr":
				para.WriteString(" ")
			case "pStyle":
				for _, a := range t.Attr {
					if a.Name.Local == "val" {
						if m := docxHeadingRe.FindStringSubmatch(a.Value); m != nil {
							heading = int(m[1][0] - '0')
						}
					}
				}
			case "numPr":
				listItem = true
			}
		case xml.EndElement:
			switch t.Name.Local {
			case "t":
				inText = false
			case "p":
				endParagraph()
			case "tc":
				if tableDepth == 1 {
					row = append(row, cell.String())
				}
			case "tr":
				if tableDepth == 1 && len(row) > 0 {
					rows = append(rows, row)
				}
			case "tbl":
				tableDepth--
				if tableDepth == 0 {
					writeTable(&b, rows)
				}
			}
		case xml.CharData:
			if inText {
				para.Write(t)
			}
		}
	}
	return b.String(), nil
}

// ---------------- PDF ----------------

// pdfToText lê o texto do PDF linha a linha. A biblioteca roda no mesmo processo das chamadas
// de voz: um arquivo malformado não pode derrubar nem prender o servidor, então ela roda com
// recover e com tempo limite.
func pdfToText(data []byte) (string, error) {
	type result struct {
		text string
		err  error
	}
	done := make(chan result, 1)
	go func() {
		defer func() {
			if r := recover(); r != nil {
				done <- result{err: errors.New("não foi possível ler o PDF (arquivo malformado)")}
			}
		}()
		text, err := pdfRows(data)
		done <- result{text, err}
	}()
	select {
	case r := <-done:
		if r.err != nil {
			return "", r.err
		}
		if oneLine(r.text) == "" {
			return "", errors.New("o PDF não tem texto selecionável (parece digitalizado). Converta com OCR ou cole o texto")
		}
		return r.text, nil
	case <-time.After(pdfTimeout):
		return "", errors.New("o PDF demorou demais para ser lido")
	}
}

func pdfRows(data []byte) (string, error) {
	r, err := pdf.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return "", errors.New("não foi possível abrir o PDF: " + err.Error())
	}
	var b strings.Builder
	for i := 1; i <= r.NumPage(); i++ {
		p := r.Page(i)
		if p.V.IsNull() {
			continue
		}
		for _, line := range pdfLines(pdfPageGlyphs(p)) {
			b.WriteString(line + "\n")
		}
		b.WriteString("\n")
	}
	return b.String(), nil
}
