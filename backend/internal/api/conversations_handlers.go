package api

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"voiceagent/internal/auth"
	"voiceagent/internal/runtime"
	"voiceagent/internal/store"
)

type DashboardMetrics struct {
	TotalAgents         int                    `json:"total_agents"`
	ActiveConversations int                    `json:"active_conversations"`
	TotalConversations  int                    `json:"total_conversations"`
	FailedConversations int                    `json:"failed_conversations"`
	AvgDurationMS       int64                  `json:"avg_duration_ms"`
	AvgLatencyMS        int64                  `json:"avg_latency_ms"`
	TotalCostUSD        float64                `json:"total_cost_usd"`
	TotalCostBRL        float64                `json:"total_cost_brl"`
	RecentConversations []ConversationListItem `json:"recent_conversations"`
}

type ConversationListItem struct {
	store.Conversation
	AgentName string `json:"agent_name"`
}

func (s *Server) getDashboard(w http.ResponseWriter, r *http.Request) {
	orgID := auth.FromContext(r.Context()).OrganizationID
	ctx := r.Context()

	var metrics DashboardMetrics
	// 1. Total de agentes
	_ = s.Store.Pool.QueryRow(ctx, `SELECT count(*) FROM agents WHERE organization_id = $1`, orgID).
		Scan(&metrics.TotalAgents)

	// 2. Métricas de conversas da organização
	_ = s.Store.Pool.QueryRow(ctx, `
		SELECT count(*),
		       0, -- chamadas em andamento vêm do hub ao vivo, abaixo
		       count(*) FILTER (WHERE status = 'failed'),
		       coalesce(round(avg(duration_ms))::bigint, 0),
		       coalesce(sum(cost_usd), 0),
		       coalesce(sum(cost_brl), 0)
		FROM conversations
		WHERE organization_id = $1`, orgID).
		Scan(&metrics.TotalConversations, &metrics.ActiveConversations, &metrics.FailedConversations, &metrics.AvgDurationMS, &metrics.TotalCostUSD, &metrics.TotalCostBRL)
	// Em andamento = o que o runtime tem ao vivo agora (o SQL contava linhas órfãs de reinícios).
	if s.Runtime != nil {
		metrics.ActiveConversations = s.Runtime.Live().Count(orgID)
	}

	// 3. Média de Response Latency (sem chamadas de tool para não misturar lentidão externa)
	_ = s.Store.Pool.QueryRow(ctx, `
		SELECT coalesce(round(avg((payload->>'latency_ms')::numeric))::bigint, 0)
		FROM conversation_events
		WHERE organization_id = $1
		  AND type = 'response_latency'
		  AND (payload->>'had_tool_call')::boolean = false`, orgID).
		Scan(&metrics.AvgLatencyMS)

	// 4. Últimas conversas
	list, _ := s.queryConversations(ctx, orgID, true, 20, "")
	metrics.RecentConversations = list

	writeJSON(w, http.StatusOK, metrics)
}

func (s *Server) listConversations(w http.ResponseWriter, r *http.Request) {
	orgID := auth.FromContext(r.Context()).OrganizationID
	includeTest := strings.EqualFold(r.URL.Query().Get("include_test"), "true")
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	if limit <= 0 || limit > 500 {
		limit = 100
	}

	// agent_id opcional: histórico de um único agente (aba Conversas do editor do agente).
	agentID := r.URL.Query().Get("agent_id")
	if !isUUID(agentID) {
		agentID = ""
	}
	// from / to (RFC3339) restringem pelo início da conversa; offset pagina além do limite.
	f := conversationFilter{}
	if v := r.URL.Query().Get("from"); v != "" {
		t, err := time.Parse(time.RFC3339, v)
		if err != nil {
			writeError(w, http.StatusBadRequest, "from inválido: use data e hora em RFC3339")
			return
		}
		f.From = &t
	}
	if v := r.URL.Query().Get("to"); v != "" {
		t, err := time.Parse(time.RFC3339, v)
		if err != nil {
			writeError(w, http.StatusBadRequest, "to inválido: use data e hora em RFC3339")
			return
		}
		f.To = &t
	}
	if f.Offset, _ = strconv.Atoi(r.URL.Query().Get("offset")); f.Offset < 0 {
		f.Offset = 0
	}
	list, err := s.queryConversationsFiltered(r.Context(), orgID, includeTest, limit, agentID, f)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, list)
}

// conversationFilter são os filtros opcionais da lista de conversas.
type conversationFilter struct {
	From   *time.Time
	To     *time.Time
	Offset int
}

func (s *Server) queryConversations(ctx context.Context, orgID string, includeTest bool, limit int, agentID string) ([]ConversationListItem, error) {
	return s.queryConversationsFiltered(ctx, orgID, includeTest, limit, agentID, conversationFilter{})
}

func (s *Server) queryConversationsFiltered(ctx context.Context, orgID string, includeTest bool, limit int, agentID string, f conversationFilter) ([]ConversationListItem, error) {
	query := `
		SELECT c.id, c.organization_id, c.agent_id, c.agent_version_id, c.is_test, c.session_id, c.provider, c.model,
		       c.status, c.ended_reason, c.started_at, c.ended_at, c.duration_ms, c.config_snapshot, c.variables, c.metadata, c.recording_key,
		       c.cost_usd, c.cost_brl, c.tokens_usage, c.direction, c.from_number, c.to_number,
		       coalesce(a.name, 'Agente Excluído') as agent_name
		FROM conversations c
		LEFT JOIN agents a ON a.id = c.agent_id
		WHERE c.organization_id = $1 AND ($3::text = '' OR c.agent_id::text = $3::text)
		  AND ($4::timestamptz IS NULL OR c.started_at >= $4)
		  AND ($5::timestamptz IS NULL OR c.started_at < $5) `
	if !includeTest {
		query += `AND c.is_test = false `
	}
	query += `ORDER BY c.started_at DESC LIMIT $2 OFFSET $6`

	rows, err := s.Store.Pool.Query(ctx, query, orgID, limit, agentID, f.From, f.To, f.Offset)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := []ConversationListItem{}
	for rows.Next() {
		var item ConversationListItem
		err := rows.Scan(&item.ID, &item.OrganizationID, &item.AgentID, &item.AgentVersionID, &item.IsTest,
			&item.SessionID, &item.Provider, &item.Model, &item.Status, &item.EndedReason,
			&item.StartedAt, &item.EndedAt, &item.DurationMs, &item.ConfigSnapshot, &item.Variables,
			&item.Metadata, &item.RecordingKey,
			&item.CostUSD, &item.CostBRL, &item.TokensUsage, &item.Direction, &item.FromNumber, &item.ToNumber,
			&item.AgentName)
		if err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	return out, rows.Err()
}

func (s *Server) getConversation(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !isUUID(id) {
		writeError(w, http.StatusNotFound, "não encontrado")
		return
	}
	orgID := auth.FromContext(r.Context()).OrganizationID
	conv, events, err := s.Store.GetConversation(r.Context(), orgID, id)
	if err != nil {
		s.notFoundOr(w, r, err)
		return
	}

	execs, _ := s.Store.ListToolExecutions(r.Context(), orgID, id)
	agent, _ := s.Store.GetAgent(r.Context(), orgID, conv.AgentID)

	writeJSON(w, http.StatusOK, map[string]any{
		"conversation":    conv,
		"agent":           agent,
		"events":          events,
		"tool_executions": execs,
	})
}

// POST /api/conversations/{id}/analysis/run — analisa de novo a conversa com os critérios e a
// coleta de dados atuais do Agent (rascunho), e devolve o resultado gravado.
func (s *Server) rerunConversationAnalysis(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !isUUID(id) {
		writeError(w, http.StatusNotFound, "não encontrado")
		return
	}
	if s.Runtime == nil || !s.Runtime.PostCall.Configured() {
		writeError(w, http.StatusServiceUnavailable, "a análise não está disponível: falta a chave do modelo de análise (GEMINI_API_KEY)")
		return
	}
	orgID := auth.FromContext(r.Context()).OrganizationID
	conv, _, err := s.Store.GetConversation(r.Context(), orgID, id)
	if err != nil {
		s.notFoundOr(w, r, err)
		return
	}
	if conv.Status != "completed" && conv.Status != "failed" {
		writeError(w, http.StatusConflict, "a conversa ainda está em andamento")
		return
	}

	var pc store.PostCallConfig
	if agent, aErr := s.Store.GetAgent(r.Context(), orgID, conv.AgentID); aErr == nil {
		if cfg, cErr := s.Store.DraftConfig(r.Context(), orgID, agent); cErr == nil && cfg.SystemToolsConfig.PostCall != nil {
			pc = *cfg.SystemToolsConfig.PostCall
		}
	}

	ctx, cancel := context.WithTimeout(r.Context(), 100*time.Second)
	defer cancel()
	analysis, err := s.Runtime.RerunAnalysis(ctx, orgID, id, pc)
	switch {
	case errors.Is(err, runtime.ErrNoTranscript):
		writeError(w, http.StatusUnprocessableEntity, "esta conversa não tem falas para analisar")
		return
	case err != nil:
		s.Log.Warn("rerun_analysis_failed", "conversation_id", id, "error", err)
		writeError(w, http.StatusBadGateway, "o modelo de análise não respondeu; tente de novo em instantes")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"analysis": analysis})
}

// ConversationReview é a revisão humana de uma conversa: tags, avaliação e comentário.
type ConversationReview struct {
	Tags      []string `json:"tags"`
	Rating    string   `json:"rating"` // "" | "good" | "bad"
	Comment   string   `json:"comment"`
	UpdatedAt string   `json:"updated_at,omitempty"`
	UpdatedBy string   `json:"updated_by,omitempty"`
}

// normalizeReview limpa e valida a revisão; devolve a mensagem de erro para o usuário, se houver.
func normalizeReview(in ConversationReview) (ConversationReview, string) {
	out := ConversationReview{Tags: []string{}, Comment: strings.TrimSpace(in.Comment)}
	switch in.Rating {
	case "", "good", "bad":
		out.Rating = in.Rating
	default:
		return out, "avaliação inválida: use good, bad ou vazio"
	}
	seen := map[string]bool{}
	for _, t := range in.Tags {
		t = strings.Join(strings.Fields(t), " ")
		key := strings.ToLower(t)
		if t == "" || seen[key] {
			continue
		}
		if len([]rune(t)) > 40 {
			return out, "cada tag pode ter até 40 caracteres"
		}
		seen[key] = true
		out.Tags = append(out.Tags, t)
	}
	if len(out.Tags) > 10 {
		return out, "use até 10 tags por conversa"
	}
	if len([]rune(out.Comment)) > 1000 {
		return out, "o comentário pode ter até 1.000 caracteres"
	}
	return out, ""
}

// PUT /api/conversations/{id}/review — grava tags, avaliação e comentário da conversa.
func (s *Server) saveConversationReview(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !isUUID(id) {
		writeError(w, http.StatusNotFound, "não encontrado")
		return
	}
	var in ConversationReview
	if !decode(w, r, &in) {
		return
	}
	review, msg := normalizeReview(in)
	if msg != "" {
		writeError(w, http.StatusBadRequest, msg)
		return
	}
	sess := auth.FromContext(r.Context())
	review.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
	review.UpdatedBy = sess.Email

	raw, _ := json.Marshal(review)
	tag, err := s.Store.Pool.Exec(r.Context(),
		`UPDATE conversations SET metadata = COALESCE(metadata, '{}'::jsonb) || jsonb_build_object('review', $3::jsonb)
		 WHERE organization_id = $1 AND id = $2`, sess.OrganizationID, id, string(raw))
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	if tag.RowsAffected() == 0 {
		writeError(w, http.StatusNotFound, "não encontrado")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"review": review})
}

func (s *Server) getConversationAudio(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !isUUID(id) {
		writeError(w, http.StatusNotFound, "não encontrado")
		return
	}
	orgID := auth.FromContext(r.Context()).OrganizationID
	conv, _, err := s.Store.GetConversation(r.Context(), orgID, id)
	if err != nil {
		s.notFoundOr(w, r, err)
		return
	}

	if conv.RecordingKey == "" || s.Storage == nil {
		writeError(w, http.StatusNotFound, "gravação não encontrada para esta conversa")
		return
	}

	reader, size, err := s.Storage.GetRecording(r.Context(), conv.RecordingKey)
	if err != nil {
		s.Log.Warn("get_recording_error", "key", conv.RecordingKey, "error", err)
		writeError(w, http.StatusNotFound, "arquivo de áudio não encontrado no armazenamento")
		return
	}
	defer reader.Close()

	w.Header().Set("Content-Type", "audio/wav")
	w.Header().Set("Content-Length", strconv.FormatInt(size, 10))
	w.Header().Set("Accept-Ranges", "bytes")
	_, _ = io.Copy(w, reader)
}
