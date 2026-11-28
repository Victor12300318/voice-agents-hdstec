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
