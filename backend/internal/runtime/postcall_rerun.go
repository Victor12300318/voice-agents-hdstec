package runtime

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"voiceagent/internal/store"
)

// ErrNoTranscript indica que a Conversation não tem falas para analisar.
var ErrNoTranscript = errors.New("a conversa não tem transcrição para analisar")

// RerunAnalysis analisa de novo uma Conversation já encerrada com a configuração informada
// (normalmente a atual do Agent) e substitui o resultado gravado. Não reenvia o webhook
// pós-chamada: reanalisar é uma ação de quem está revisando a conversa no painel.
func (rt *Runtime) RerunAnalysis(ctx context.Context, orgID, convID string, pc store.PostCallConfig) (PostCallAnalysis, error) {
	conv, events, err := rt.Store.GetConversation(ctx, orgID, convID)
	if err != nil {
		return PostCallAnalysis{}, err
	}
	turns := buildPostCallTranscript(events, conv.StartedAt)
	if len(turns) == 0 {
		return PostCallAnalysis{}, ErrNoTranscript
	}
	analysis, err := rt.PostCall.Analyze(ctx, pc, turns)
	if err != nil {
		return PostCallAnalysis{}, err
	}
	analysis.AnalyzedAt = time.Now().UTC().Format(time.RFC3339)

	raw, _ := json.Marshal(analysis)
	if _, err := rt.Store.Pool.Exec(ctx,
		`UPDATE conversations SET metadata = COALESCE(metadata, '{}'::jsonb) || jsonb_build_object('analysis', $3::jsonb)
		 WHERE organization_id = $1 AND id = $2`, orgID, convID, string(raw)); err != nil {
		return PostCallAnalysis{}, err
	}
	_ = rt.Store.RecordEvent(ctx, orgID, convID, "post_call_analysis", map[string]any{
		"call_successful": analysis.CallSuccessful,
		"model":           analysis.Model,
		"rerun":           true,
	})
	return analysis, nil
}
