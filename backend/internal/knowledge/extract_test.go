package knowledge

import (
	"archive/zip"
	"bytes"
	"context"
	"fmt"
	"strings"
	"testing"

	"voiceagent/internal/store"
)

// Tabela grande o bastante para a base deixar de ser inline e virar pesquisável.
func fixtureRows(n int) [][]string {
	rows := [][]string{{"Especialidade", "Código", "Observação"}}
	for i := 0; i < n; i++ {
		obs := ""
		if i%3 == 0 {
			obs = "Exige encaminhamento | guia"
		}
		rows = append(rows, []string{fmt.Sprintf("Especialidade %03d de atendimento", i), fmt.Sprintf("%05d", 10000+i), obs})
	}
	return rows
}

// tableChunks indexa o texto e devolve os trechos que são linhas de tabela.
func tableChunks(t *testing.T, text string) []Chunk {
	t.Helper()
	ix := buildIndex(store.KnowledgeBase{ID: "kb", Name: "Teste"}, []store.KnowledgeDocument{{ID: "d", Name: "doc", Content: text}})
	if !ix.Searchable {
		t.Fatalf("a base deveria ser pesquisável; texto com %d caracteres", len(text))
	}
	var out []Chunk
	for _, c := range ix.Chunks {
		if c.Header != "" {
			if strings.Count(c.Text, "|") != strings.Count(c.Header, "|") {
				t.Fatalf("linha com número de colunas diferente do cabeçalho: %q / %q", c.Text, c.Header)
			}
			out = append(out, c)
		}
	}
	return out
}

func assertRows(t *testing.T, text string, rows [][]string) {
	t.Helper()
	chunks := tableChunks(t, text)
	if len(chunks) != len(rows)-1 {
		t.Fatalf("linhas de tabela = %d, esperado %d\n%s", len(chunks), len(rows)-1, text[:min(len(text), 600)])
	}
	if !strings.Contains(chunks[0].Header, "Especialidade") || !strings.Contains(chunks[5].Text, "10005") {
		t.Fatalf("conteúdo inesperado: %q / %q", chunks[0].Header, chunks[5].Text)
	}
}

func TestExtractHTMLTable(t *testing.T) {
	rows := fixtureRows(120)
	var b strings.Builder
	b.WriteString(`<html><head><title>Rede credenciada</title><style>p{color:red}</style></head><body>
<nav>Menu Início Contato</nav><h1>Tabela de especialidades</h1><p>Consulte o <b>código</b> antes de agendar.</p>
<script>var x = "não deve aparecer"</script><table><thead><tr>`)
	for _, h := range rows[0] {
		b.WriteString("<th>" + h + "</th>")
	}
	b.WriteString("</tr></thead><tbody>")
	for _, r := range rows[1:] {
		b.WriteString("<tr><td>" + r[0] + "</td><td><span>" + r[1] + "</span></td><td>" + r[2] + "</td></tr>\n")
	}
	b.WriteString("</tbody></table><ul><li>Item um</li><li>Item dois</li></ul><footer>Rodapé</footer></body></html>")

	text, err := ExtractFile("rede.html", []byte(b.String()))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"# Tabela de especialidades", "Consulte o código antes de agendar.", "- Item um"} {
		if !strings.Contains(text, want) {
			t.Errorf("faltou %q em:\n%s", want, text[:400])
		}
	}
	for _, bad := range []string{"não deve aparecer", "Menu Início", "Rodapé", "color:red"} {
		if strings.Contains(text, bad) {
			t.Errorf("%q não deveria estar no texto", bad)
		}
	}
	assertRows(t, text, rows)

	title, _, err := ExtractHTML([]byte(b.String()), "text/html")
	if err != nil || title != "Rede credenciada" {
		t.Fatalf("título = %q (%v)", title, err)
	}
}

// Página em windows-1252 declarada só no cabeçalho HTTP.
func TestExtractHTMLCharset(t *testing.T) {
	page := []byte("<html><body><p>Autoriza\xe7\xe3o pr\xe9via</p></body></html>")
	_, text, err := ExtractHTML(page, "text/html; charset=windows-1252")
	if err != nil || !strings.Contains(text, "Autorização prévia") {
		t.Fatalf("texto = %q (%v)", text, err)
	}
}

func docxFixture(t *testing.T, rows [][]string) []byte {
	t.Helper()
	var x strings.Builder
	x.WriteString(`<?xml version="1.0" encoding="UTF-8"?><w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"><w:body>`)
	x.WriteString(`<w:p><w:pPr><w:pStyle w:val="Ttulo1"/></w:pPr><w:r><w:t>Tabela de </w:t></w:r><w:r><w:t>especialidades</w:t></w:r></w:p>`)
	x.WriteString(`<w:p><w:r><w:t xml:space="preserve">Consulte o código </w:t></w:r><w:r><w:t>antes de agendar.</w:t></w:r></w:p>`)
	x.WriteString(`<w:p><w:pPr><w:numPr><w:ilvl w:val="0"/></w:numPr></w:pPr><w:r><w:t>Item um</w:t></w:r></w:p><w:tbl>`)
	for _, r := range rows {
		x.WriteString("<w:tr>")
		for _, c := range r {
			c = strings.NewReplacer("&", "&amp;", "<", "&lt;").Replace(c)
			x.WriteString("<w:tc><w:p><w:r><w:t>" + c + "</w:t></w:r></w:p></w:tc>")
		}
		x.WriteString("</w:tr>")
	}
	x.WriteString(`</w:tbl></w:body></w:document>`)
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	f, _ := zw.Create("word/document.xml")
	f.Write([]byte(x.String()))
	zw.Close()
	return buf.Bytes()
}

func TestExtractDOCXTable(t *testing.T) {
	rows := fixtureRows(120)
	text, err := ExtractFile("Rede.DOCX", docxFixture(t, rows))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"# Tabela de especialidades", "Consulte o código antes de agendar.", "- Item um"} {
		if !strings.Contains(text, want) {
			t.Errorf("faltou %q em:\n%s", want, text[:300])
		}
	}
	assertRows(t, text, rows)
}

func TestExtractCSV(t *testing.T) {
	rows := fixtureRows(120)
	var b strings.Builder
	for _, r := range rows {
		b.WriteString(`"` + strings.Join(r, `";"`) + "\"\r\n")
	}
	text, err := ExtractFile("rede.csv", []byte(b.String()))
	if err != nil {
		t.Fatal(err)
	}
	assertRows(t, text, rows)
}

func TestExtractTextEncodingAndCleanup(t *testing.T) {
	// windows-1252, com NUL e muitas linhas em branco.
	text, err := ExtractFile("regras.txt", []byte("Car\xeancia de 30 dias\x00\r\n\r\n\r\n\r\n\r\nSegunda linha   \r\n"))
	if err != nil {
		t.Fatal(err)
	}
	if text != "Carência de 30 dias\n\nSegunda linha" {
		t.Fatalf("texto = %q", text)
	}
}

// pdfFixture monta um PDF mínimo de uma página com as linhas dadas.
func pdfFixture(lines []string) []byte {
	var content strings.Builder
	content.WriteString("BT /F1 12 Tf 72 720 Td 14 TL\n")
	for _, l := range lines {
		l = strings.NewReplacer(`\`, `\\`, "(", `\(`, ")", `\)`).Replace(l)
		content.WriteString("(" + l + ") Tj T*\n")
	}
	content.WriteString("ET")
	objs := []string{
		"<< /Type /Catalog /Pages 2 0 R >>",
		"<< /Type /Pages /Kids [3 0 R] /Count 1 >>",
		"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /Contents 4 0 R /Resources << /Font << /F1 5 0 R >> >> >>",
		fmt.Sprintf("<< /Length %d >>\nstream\n%s\nendstream", content.Len(), content.String()),
		"<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica /Encoding /WinAnsiEncoding >>",
	}
	var b bytes.Buffer
	b.WriteString("%PDF-1.4\n")
	offsets := make([]int, len(objs))
	for i, o := range objs {
		offsets[i] = b.Len()
		fmt.Fprintf(&b, "%d 0 obj\n%s\nendobj\n", i+1, o)
	}
	xref := b.Len()
	fmt.Fprintf(&b, "xref\n0 %d\n0000000000 65535 f \n", len(objs)+1)
	for _, off := range offsets {
		fmt.Fprintf(&b, "%010d 00000 n \n", off)
	}
	fmt.Fprintf(&b, "trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(objs)+1, xref)
	return b.Bytes()
}

func TestExtractPDF(t *testing.T) {
	text, err := ExtractFile("regras.pdf", pdfFixture([]string{"Regras de carencia do plano", "Consultas: 30 dias", "Internacao: 180 dias"}))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"Regras de carencia do plano", "Consultas: 30 dias", "Internacao: 180 dias"} {
		if !strings.Contains(text, want) {
			t.Errorf("faltou %q em %q", want, text)
		}
	}
	if strings.Count(text, "\n") < 2 {
		t.Errorf("as linhas do PDF deveriam ficar separadas: %q", text)
	}
}

// Arquivo malformado, vazio ou de tipo não aceito devolve erro; nunca derruba o processo.
func TestExtractRejectsBadFiles(t *testing.T) {
	cases := map[string][]byte{
		"lixo.pdf":      []byte("%PDF-1.4\nisto não é um pdf de verdade"),
		"vazio.pdf":     pdfFixture(nil),
		"lixo.docx":     []byte("PK\x03\x04 quebrado"),
		"vazio.txt":     []byte("   \n\n"),
		"planilha.xlsx": []byte("PK"),
		"sem-extensao":  []byte("texto"),
	}
	for name, data := range cases {
		if text, err := ExtractFile(name, data); err == nil {
			t.Errorf("%s: esperava erro, veio %q", name, text)
		}
	}
}

// Um PDF grande o bastante para sair do prompt é pesquisável: a linha com o código volta.
func TestPDFTextIsSearchable(t *testing.T) {
	lines := []string{"Tabela de especialidades da rede"}
	for i := 0; i < 160; i++ {
		lines = append(lines, fmt.Sprintf("Especialidade %03d de atendimento codigo %05d", i, 10000+i))
	}
	text, err := ExtractFile("rede.pdf", pdfFixture(lines[:45]))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(text, "Especialidade 011 de atendimento codigo 10011") {
		t.Fatalf("linha do PDF corrompida:\n%s", text[:400])
	}
	// Várias páginas equivalem a um documento maior; aqui o texto é repetido para passar do limite inline.
	var doc strings.Builder
	for _, l := range lines {
		doc.WriteString(l + "\n")
	}
	svc := newFixtureService(text + "\n" + doc.String())
	res := svc.Search(context.Background(), "org", []string{"kb1"}, "especialidade 137")
	if !strings.Contains(res.Text, "10137") {
		t.Fatalf("a busca não devolveu a linha pedida: %q", res.Text)
	}
}
