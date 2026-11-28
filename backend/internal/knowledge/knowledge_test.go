package knowledge

import (
	"context"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"voiceagent/internal/store"
)

type fakeSource struct {
	kb   store.KnowledgeBase
	docs []store.KnowledgeDocument
}

func (f *fakeSource) GetKnowledgeBase(context.Context, string, string) (store.KnowledgeBase, error) {
	return f.kb, nil
}
func (f *fakeSource) ListDocuments(context.Context, string, string) ([]store.KnowledgeDocument, error) {
	return f.docs, nil
}
func (f *fakeSource) ListKnowledgeBaseRefs(context.Context) ([]store.KnowledgeBaseRef, error) {
	return []store.KnowledgeBaseRef{{OrganizationID: "org", ID: f.kb.ID}}, nil
}

var fixtureSpecialties = []struct {
	name string
	id   int
	est  string
}{
	{"ACUPUNTURA", 1, "4"}, {"ALERGIA E IMUNOLOGIA", 2, "4"}, {"ANESTESIOLOGIA", 3, "1"}, {"ANGIOLOGIA", 4, "4"},
	{"CARDIOLOGIA", 8, "4"}, {"CARDIOLOGIA PEDIATRICA", 81, "4"}, {"CIRURGIA GERAL", 12, "1"}, {"CLINICA MEDICA", 15, "4"},
	{"DERMATOLOGIA", 18, "4"}, {"ENDOCRINOLOGIA", 20, "4"}, {"FISIOTERAPIA", 23, "4"}, {"GASTROENTEROLOGIA", 25, "4"},
	{"GINECOLOGIA", 27, "4"}, {"HEMATOLOGIA", 29, "4"}, {"MAMOGRAFIA", 35, "3"}, {"NEFROLOGIA", 40, "4"},
	{"NEFROLOGIA PEDIATRICA", 86, "4"}, {"NEUROLOGIA", 90, "4"}, {"NEUROLOGIA PEDIATRICA", 87, "4"}, {"NUTRICAO", 43, "4"},
	{"NUTROLOGIA (MEDICO)", 33, "4"}, {"OFTALMOLOGIA", 44, "4"}, {"ORTOPEDIA E TRAUMATOLOGIA", 45, "4"},
	{"OTORRINOLARINGOLOGIA", 46, "4"}, {"PEDIATRIA", 47, "4"}, {"PNEUMOLOGIA", 48, "4"}, {"PNEUMOLOGIA PEDIATRICA", 88, "4"},
	{"PSIQUIATRIA", 150, "4"}, {"RADIOLOGIA MEDICA", 91, "3"}, {"RESSONANCIA MAGNETICA", 92, "3"},
	{"REUMATOLOGIA", 54, "4"}, {"ULTRA-SONOGRAFIA", 52, "3"}, {"UROLOGIA", 55, "4"},
}

var fixtureEstablishments = []struct{ id, name, synonyms string }{
	{"1", "INTERNACAO HOSPITALAR", "Hospital, internar, leito"},
	{"2", "PRONTO SOCORRO", "Pronto socorro, urgencia, emergencia, PS"},
	{"3", "SERVICO DIAGNOSTICO/EXAMES", "Exames, laboratorio, imagem"},
	{"4", "CONSULTORIOS/CLINICAS ESPECIALIZADAS", "Consultorio, consulta eletiva"},
	{"8", "TELEMEDICINA", "Telemedicina, consulta online"},
}

// fixtureDoc reproduz o formato da base real "Especialidades": tabelas markdown achatadas em
// uma única linha, com as linhas separadas por "| |".
func fixtureDoc() string {
	estName := map[string]string{}
	var s1, s2, s3 []string
	s1 = append(s1, "| IdEstabelecimento | Nome_Estabelecimento | Sinonimos / Termos do Usuario |", "| :---: | :--- | :--- |")
	for _, e := range fixtureEstablishments {
		estName[e.id] = e.name
		s1 = append(s1, fmt.Sprintf("| \"%s\" | %s | %s |", e.id, e.name, e.synonyms))
	}
	s2 = append(s2, "| Nome_Especialidade | IdEspecialidade | IdEstabelecimento (Padrao) | Nome do Estabelecimento Padrao |", "| :--- | :---: | :---: | :--- |")
	for _, sp := range fixtureSpecialties {
		s2 = append(s2, fmt.Sprintf("| %s | %d | \"%s\" | %s (Consulta comum) |", sp.name, sp.id, sp.est, estName[sp.est]))
	}
	s3 = append(s3, "| IdEstabelecimento | Nome_Estabelecimento | IdEspecialidade | Nome_Especialidade |", "| :---: | :--- | :---: | :--- |")
	for _, e := range fixtureEstablishments {
		for _, sp := range fixtureSpecialties {
			s3 = append(s3, fmt.Sprintf("| \"%s\" | %s | %d | %s |", e.id, e.name, sp.id, sp.name))
		}
	}
	return "# Base de Conhecimento: Parametros para Ferramenta consultar_rede_credencia\n" +
		"Este documento serve para consulta do agente de voz sobre os IDs da ferramenta.\n\n" +
		"### Regra de Extracao para o Agente de Voz:\n" +
		"Ao identificar a especialidade, consulte a Secao 2 para extrair o IdEspecialidade e o IdEstabelecimento padrao.\n\n" +
		"## 1. Tipos de Estabelecimentos (IdEstabelecimento)\nUse os IDs desta tabela para sobrepor o estabelecimento padrao:\n" +
		strings.Join(s1, " ") + "\n\n" +
		"## 2. Especialidades Medicas (IdEspecialidade) e seu IdEstabelecimento Padrao\nTabela principal:\n" +
		strings.Join(s2, " ") + "\n\n" +
		"## 3. Todas as Relacoes Validas (Validacao e Alternativas)\nCombinacoes aceitas:\n" +
		strings.Join(s3, " ") + "\n"
}

func newFixtureService(content string) *Service {
	return &Service{Source: &fakeSource{
		kb:   store.KnowledgeBase{ID: "kb1", Name: "Especialidades"},
		docs: []store.KnowledgeDocument{{ID: "d1", Name: "Parametros", Content: content}},
	}}
}

func TestFlattenedTableBecomesOneChunkPerRow(t *testing.T) {
	svc := newFixtureService(fixtureDoc())
	ix, err := svc.Index(context.Background(), "org", "kb1")
	if err != nil {
		t.Fatal(err)
	}
	if !ix.Searchable {
		t.Fatal("base grande deveria ser pesquisável")
	}
	rows := 0
	for _, c := range ix.Chunks {
		if c.Header != "" {
			rows++
			if strings.Contains(c.Text, ":---") || strings.Count(c.Text, "|") != strings.Count(c.Header, "|") {
				t.Fatalf("linha mal separada: %q (cabeçalho %q)", c.Text, c.Header)
			}
		}
	}
	want := len(fixtureSpecialties) + len(fixtureSpecialties)*len(fixtureEstablishments)
	if rows != want {
		t.Fatalf("linhas de tabela = %d, esperado %d", rows, want)
	}
}

func TestPointerKeepsShortSectionsAndHidesBigTables(t *testing.T) {
	svc := newFixtureService(fixtureDoc())
	text, ok := svc.Pointer(context.Background(), "org", "kb1")
	if !ok {
		t.Fatal("esperava ponteiro para base grande")
	}
	for _, must := range []string{"Regra de Extracao", "PRONTO SOCORRO", "TELEMEDICINA", ToolName, "2. Especialidades Medicas", "3. Todas as Relacoes Validas", "Nome_Especialidade | IdEspecialidade", "Tabela principal:", "Combinacoes aceitas:"} {
		if !strings.Contains(text, must) {
			t.Errorf("ponteiro deveria conter %q", must)
		}
	}
	for _, mustNot := range []string{"NEFROLOGIA", "OTORRINOLARINGOLOGIA"} {
		if strings.Contains(text, mustNot) {
			t.Errorf("ponteiro não deveria conter a tabela grande (%q)", mustNot)
		}
	}
	if len(text) > len(fixtureDoc())/3 {
		t.Errorf("ponteiro com %d caracteres para um documento de %d", len(text), len(fixtureDoc()))
	}
}

func TestSmallKnowledgeBaseStaysInline(t *testing.T) {
	svc := newFixtureService("# Horarios\nAtendimento de segunda a sexta, das 8h as 18h.\n")
	if _, ok := svc.Pointer(context.Background(), "org", "kb1"); ok {
		t.Fatal("base pequena deveria continuar inteira no prompt")
	}
}

func TestSearchReturnsExactRows(t *testing.T) {
	svc := newFixtureService(fixtureDoc())
	cases := []struct {
		query   string
		must    []string
		mustNot []string
	}{
		{"cardiologia", []string{`| CARDIOLOGIA | 8 | "4" |`, `| "2" | PRONTO SOCORRO | 8 | CARDIOLOGIA |`, `| "8" | TELEMEDICINA | 8 | CARDIOLOGIA |`}, []string{"| UROLOGIA |", "DERMATOLOGIA"}},
		{"Cardiologista", []string{`| CARDIOLOGIA | 8 | "4" |`}, []string{"| UROLOGIA |"}},
		{"pediatra", []string{`| PEDIATRIA | 47 | "4" |`}, []string{"| UROLOGIA |", "| CARDIOLOGIA | 8 |"}},
		{"pronto socorro de cardiologia", []string{`| "2" | PRONTO SOCORRO | 8 | CARDIOLOGIA |`}, []string{"| UROLOGIA |"}},
		{"otorrino", []string{`| OTORRINOLARINGOLOGIA | 46 | "4" |`}, []string{"CARDIOLOGIA"}},
		{"ressonância magnética", []string{`| RESSONANCIA MAGNETICA | 92 | "3" |`}, []string{"CARDIOLOGIA"}},
	}
	for _, tc := range cases {
		res := svc.Search(context.Background(), "org", []string{"kb1"}, tc.query)
		for _, m := range tc.must {
			if !strings.Contains(res.Text, m) {
				t.Errorf("%q: faltou %q em:\n%s", tc.query, m, res.Text)
			}
		}
		for _, m := range tc.mustNot {
			if strings.Contains(res.Text, m) {
				t.Errorf("%q: não deveria trazer %q em:\n%s", tc.query, m, res.Text)
			}
		}
		if len(res.Text) > maxResultChars+400 {
			t.Errorf("%q: resposta com %d caracteres", tc.query, len(res.Text))
		}
	}
	if res := svc.Search(context.Background(), "org", []string{"kb1"}, "xyzabc"); res.Hits != 0 {
		t.Errorf("termo inexistente devolveu %d trechos", res.Hits)
	}
}

// biasedEmbedder devolve vetores em que a pergunta fica próxima de uma única linha que casa as
// palavras (cardiologia no pronto socorro) e de linhas sem relação (UROLOGIA): o bônus semântico
// vai para elas e não pode derrubar as demais linhas de cardiologia.
type biasedEmbedder struct{}

func (biasedEmbedder) Embed(_ context.Context, texts []string, query bool) ([][]float32, error) {
	out := make([][]float32, len(texts))
	for i, t := range texts {
		switch {
		case query, strings.Contains(t, "PRONTO SOCORRO | 8 | CARDIOLOGIA"), strings.Contains(t, "| UROLOGIA |"):
			out[i] = []float32{1, 0}
		default:
			out[i] = []float32{0, 1}
		}
	}
	return out, nil
}

// O bônus semântico de um trecho não pode tirar do resultado outro que casou todas as palavras.
func TestHybridKeepsEveryExactRow(t *testing.T) {
	svc := newFixtureService(fixtureDoc())
	svc.Embedder = biasedEmbedder{}
	ix, err := svc.Index(context.Background(), "org", "kb1")
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 200; i++ {
		svc.mu.Lock()
		ready := ix.vectorsReady
		svc.mu.Unlock()
		if ready {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	res := svc.Search(context.Background(), "org", []string{"kb1"}, "cardiologia")
	if res.Mode != "híbrida" {
		t.Fatalf("modo = %q, esperado híbrida", res.Mode)
	}
	must := []string{`| CARDIOLOGIA | 8 | "4" |`}
	for _, e := range fixtureEstablishments {
		must = append(must, fmt.Sprintf(`| "%s" | %s | 8 | CARDIOLOGIA |`, e.id, e.name))
	}
	for _, m := range must {
		if !strings.Contains(res.Text, m) {
			t.Errorf("faltou %q em:\n%s", m, res.Text)
		}
	}
}

func TestEmptyCellDoesNotSplitRow(t *testing.T) {
	rows, ok := tableRows(`| A | B | C | | :-- | :-- | :-- | | 1 | | 3 | | 4 | 5 | 6 |`)
	if !ok || len(rows) != 4 {
		t.Fatalf("rows = %v", rows)
	}
	if got := renderRow(rows[2]); got != "| 1 |  | 3 |" {
		t.Fatalf("linha com célula vazia = %q", got)
	}
}

// Teste opcional com o documento real e, se houver chave, com embeddings de verdade:
//
//	KB_REAL_DOC=caminho.md KB_GEMINI_KEY=... go test ./internal/knowledge/ -run Real -v
func TestRealDocument(t *testing.T) {
	path := os.Getenv("KB_REAL_DOC")
	if path == "" {
		t.Skip("KB_REAL_DOC não definido")
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	svc := newFixtureService(string(raw))
	if key := os.Getenv("KB_GEMINI_KEY"); key != "" {
		svc.Embedder = &GeminiEmbedder{APIKey: key}
	}
	ix, err := svc.Index(context.Background(), "org", "kb1")
	if err != nil {
		t.Fatal(err)
	}
	pointer, _ := svc.Pointer(context.Background(), "org", "kb1")
	t.Logf("documento: %d caracteres; ponteiro: %d; trechos: %d", len(raw), len(pointer), len(ix.Chunks))
	if os.Getenv("KB_SHOW_POINTER") != "" {
		t.Logf("ponteiro:\n%s", pointer)
	}
	if svc.Embedder != nil {
		for i := 0; i < 120; i++ {
			svc.mu.Lock()
			ready := ix.vectorsReady
			svc.mu.Unlock()
			if ready {
				break
			}
			time.Sleep(500 * time.Millisecond)
		}
		svc.mu.Lock()
		t.Logf("embeddings prontos: %v", ix.vectorsReady)
		svc.mu.Unlock()
	}
	queries := strings.Split(os.Getenv("KB_QUERIES"), ";")
	if os.Getenv("KB_QUERIES") == "" {
		queries = []string{"cardiologia", "pediatra", "pronto socorro de cardiologia", "médico do coração", "exame de mama", "dentista", "telemedicina psicólogo"}
	}
	for _, q := range queries {
		res := svc.Search(context.Background(), "org", []string{"kb1"}, q)
		t.Logf("=== %q cos=%.3f (%s, %d trechos, %d omitidos, %d ms, %d car.)\n%s", q, ix.lastTopCosine, res.Mode, res.Hits, res.Omitted, res.ElapsedMS, len(res.Text), res.Text)
	}
}
