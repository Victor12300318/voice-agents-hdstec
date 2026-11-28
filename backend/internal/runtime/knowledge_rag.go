package runtime

import (
	"context"

	"voiceagent/internal/knowledge"
	"voiceagent/internal/procedures"
	"voiceagent/internal/voice"
)

// Busca nas Knowledge Bases (RAG): com a opção ligada no Agent, uma base grande citada no prompt
// ou em um Procedure deixa de ir inteira para o modelo. Entram as seções curtas e a instrução
// de consultar o restante pela ferramenta consultar_base_conhecimento.

// ragKnowledgeBases devolve as bases citadas nos textos que serão atendidas por busca.
func (rt *Runtime) ragKnowledgeBases(ctx context.Context, orgID string, enabled bool, texts ...string) []string {
	if !enabled || rt.Knowledge == nil {
		return nil
	}
	var ids []string
	for _, id := range procedures.ReferencedKnowledgeIDs(texts...) {
		if _, ok := rt.Knowledge.Pointer(ctx, orgID, id); ok {
			ids = append(ids, id)
		}
	}
	return ids
}

// knowledgeTextResolver é o gancho do Expander: troca o texto completo da base pelo ponteiro.
func (rt *Runtime) knowledgeTextResolver(enabled func() bool) func(ctx context.Context, orgID, kbID string) (string, bool) {
	return func(ctx context.Context, orgID, kbID string) (string, bool) {
		if rt.Knowledge == nil || !enabled() {
			return "", false
		}
		return rt.Knowledge.Pointer(ctx, orgID, kbID)
	}
}

func knowledgeSearchSpec() voice.ToolSpec {
	return voice.ToolSpec{
		Name: knowledge.ToolName,
		Description: "Consulta as bases de conhecimento do atendimento e devolve os trechos relevantes (por exemplo, a linha da tabela com os códigos de um item). " +
			"Use sempre que precisar de um dado das seções marcadas como consultadas por busca, antes de chamar a ferramenta que depende desse dado.",
		Parameters: []voice.Param{
			{Name: "pergunta", Type: "string", Description: "Termo ou pergunta a procurar, de preferência o nome do item como o cliente falou (ex.: \"cardiologia\", \"pronto socorro de pediatria\")", Required: true},
		},
	}
}
