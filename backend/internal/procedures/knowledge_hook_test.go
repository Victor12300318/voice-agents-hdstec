package procedures

import (
	"context"
	"sort"
	"strings"
	"testing"

	"voiceagent/internal/store"
)

func TestReferencedKnowledgeIDs(t *testing.T) {
	got := ReferencedKnowledgeIDs(
		`Consulte [kb id="aaa"] e @[knowledge:bbb].`,
		`De novo [knowledge id="aaa"], e uma ferramenta [tool id="ccc"].`,
	)
	sort.Strings(got)
	if len(got) != 2 || got[0] != "aaa" || got[1] != "bbb" {
		t.Fatalf("ids = %v", got)
	}
}

func TestKnowledgeTextHookReplacesFullText(t *testing.T) {
	e := &Expander{KnowledgeText: func(_ context.Context, _, kbID string) (string, bool) {
		return "[PONTEIRO " + kbID + "]", kbID == "grande"
	}}
	p := store.ProcedureSnapshot{ID: "p1", Name: "Rede", Content: `Use [kb id="grande"] e [kb id="pequena"].`}
	exp, err := e.ExpandProcedure(context.Background(), "org", "agent", p, map[string]store.ProcedureSnapshot{"p1": p})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(exp.ExpandedContent, "[PONTEIRO grande]") {
		t.Errorf("base grande deveria virar ponteiro: %q", exp.ExpandedContent)
	}
	// Sem Store, a base que o gancho recusa fica como estava (com Store, entraria inteira).
	if !strings.Contains(exp.ExpandedContent, `[kb id="pequena"]`) {
		t.Errorf("base recusada pelo gancho não deveria ser alterada: %q", exp.ExpandedContent)
	}
}

// Com RefsInPrompt o Procedure citado não é copiado para dentro de quem o cita.
func TestRefsInPromptDoesNotInlineReferencedProcedure(t *testing.T) {
	ident := store.ProcedureSnapshot{ID: "id1", Name: "Identificação", Content: "PASSO SECRETO DA IDENTIFICACAO"}
	boleto := store.ProcedureSnapshot{ID: "b1", Name: "Boleto", Content: `Primeiro siga [procedure id="id1"]. Depois envie o boleto.`}
	all := map[string]store.ProcedureSnapshot{"id1": ident, "b1": boleto}

	inline, err := (&Expander{}).ExpandProcedure(context.Background(), "org", "agent", boleto, all)
	if err != nil || !strings.Contains(inline.ExpandedContent, "PASSO SECRETO") {
		t.Fatalf("modo antigo deveria copiar o procedimento citado: %q (%v)", inline.ExpandedContent, err)
	}
	ptr, err := (&Expander{PointerRefs: true, RefsInPrompt: true}).ExpandProcedure(context.Background(), "org", "agent", boleto, all)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(ptr.ExpandedContent, "PASSO SECRETO") {
		t.Errorf("procedimento citado não deveria ser copiado: %q", ptr.ExpandedContent)
	}
	if !strings.Contains(ptr.ExpandedContent, `"Identificação"`) || strings.Contains(ptr.ExpandedContent, "ativar_procedure") {
		t.Errorf("ponteiro deveria citar o nome e não pedir ativar_procedure: %q", ptr.ExpandedContent)
	}
}
