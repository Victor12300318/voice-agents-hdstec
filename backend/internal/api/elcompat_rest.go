package api

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"voiceagent/internal/ids"
	"voiceagent/internal/runtime"
	"voiceagent/internal/store"
)

// Rotas REST da API compatível com a da ElevenLabs. Ver elcompat_auth.go para o contexto.

const (
	elDefaultPage = 30
	elMaxPage     = 100
)

// elStatuses são os status que a API da ElevenLabs conhece (processing nunca é devolvido aqui, mas
// o console o manda em exclude_statuses).
var elStatuses = []string{"initiated", "in-progress", "processing", "done", "failed"}

// elPageSize lê page_size (1 a 100, padrão 30). Fora da faixa ou ilegível, vale o limite mais próximo.
func elPageSize(r *http.Request) int {
	n, err := strconv.Atoi(strings.TrimSpace(r.URL.Query().Get("page_size")))
	switch {
	case err != nil || n == 0:
		return elDefaultPage
	case n < 1:
		return 1
	case n > elMaxPage:
		return elMaxPage
	}
	return n
}

// elSourceFromChannel traduz o canal da chamada ao vivo para conversation_initiation_source.
func elSourceFromChannel(channel string) string {
	switch channel {
	case "twilio":
		return "twilio"
	case "sip", "jambonz":
		return "sip_trunk"
	}
	return "web"
}

// elSourceFromStored deduz a origem de uma chamada encerrada. O banco não guarda o canal: a
// direção "web" é navegador/teste; numa ligação, o provedor do número cadastrado (phone_numbers)
// diz Twilio ou tronco SIP. Sem número cadastrado (removido depois), assume tronco SIP, o canal
// mais comum em produção.
func elSourceFromStored(direction, provider string) string {
	if direction == "" || direction == "web" {
		return "web"
	}
	if provider == "twilio" {
		return "twilio"
	}
	return "sip_trunk"
}

func elDirection(d string) any {
	if d == "inbound" || d == "outbound" {
		return d
	}
	return nil
}

func elPhoneType(source string) string {
	if source == "twilio" {
		return "twilio"
	}
	return "sip_trunking"
}

// elPhoneProviders devolve o provedor de cada número cadastrado da organização (uma consulta). A
// chave é o número sem o "+": o cadastro guarda E.164, mas a operadora pode entregar sem ele.
func (s *Server) elPhoneProviders(ctx context.Context, orgID string, numbers []string) map[string]string {
	out := map[string]string{}
	var list []string
	seen := map[string]bool{}
	for _, n := range numbers {
		if k := strings.TrimPrefix(n, "+"); k != "" && !seen[k] {
			seen[k] = true
			list = append(list, k, "+"+k)
		}
	}
	if len(list) == 0 {
		return out
	}
	rows, err := s.Store.Pool.Query(ctx,
		`SELECT e164, provider FROM phone_numbers WHERE organization_id = $1 AND e164 = ANY($2::text[])`, orgID, list)
	if err != nil {
		s.Log.Warn("el_phone_providers_failed", "error", err)
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var n, p string
		if rows.Scan(&n, &p) == nil {
			out[strings.TrimPrefix(n, "+")] = p
		}
	}
	return out
}

// elProviderOf escolhe o provedor do número do Agent: o destino numa chamada recebida, a origem
// numa efetuada; se esse não estiver cadastrado, o outro.
func elProviderOf(provs map[string]string, direction, from, to string) string {
	first, second := to, from
	if direction == "outbound" {
		first, second = from, to
	}
	if p, ok := provs[strings.TrimPrefix(first, "+")]; ok && first != "" {
		return p
	}
	return provs[strings.TrimPrefix(second, "+")]
}

// ---- cursor ---------------------------------------------------------------------------------

func elEncodeCursor(parts ...string) string {
	return base64.RawURLEncoding.EncodeToString([]byte(strings.Join(parts, "\x00")))
}

func elDecodeCursor(c string, n int) ([]string, bool) {
	raw, err := base64.RawURLEncoding.DecodeString(c)
	if err != nil {
		return nil, false
	}
	parts := strings.SplitN(string(raw), "\x00", n)
	return parts, len(parts) == n
}

// ---- GET /v1/convai/conversations -----------------------------------------------------------

type elConvItem struct {
	ConversationID string `json:"conversation_id"`
	AgentID        string `json:"agent_id"`
	AgentName      string `json:"agent_name"`
	StartTime      int64  `json:"start_time_unix_secs"`
	DurationSecs   int64  `json:"call_duration_secs"`
	MessageCount   int    `json:"message_count"`
	Status         string `json:"status"`
	CallSuccessful string `json:"call_successful"`
	Direction      any    `json:"direction"`
	Source         string `json:"conversation_initiation_source"`
}

func elCallSuccessful(s string) string {
	switch s {
	case "success", "failure":
		return s
	}
	return "unknown"
}

func (s *Server) elListConversations(w http.ResponseWriter, r *http.Request, a apiAuth) {
	ctx := r.Context()
	orgID := a.sess.OrganizationID
	q := r.URL.Query()
	pageSize := elPageSize(r)

	// O hub, não o banco, diz o que está em andamento.
	liveStatus := map[string]string{}
	liveChannel := map[string]string{}
	var liveIDs []string
	if s.Runtime != nil {
		for _, c := range s.Runtime.Live().List(orgID) {
			st := "initiated"
			if c.Status == "active" {
				st = "in-progress"
			}
			liveStatus[c.ConversationID] = st
			liveChannel[c.ConversationID] = c.Channel
			liveIDs = append(liveIDs, c.ConversationID)
		}
	}

	excluded := map[string]bool{}
	for _, v := range q["exclude_statuses"] {
		for _, p := range strings.Split(v, ",") {
			if p = strings.ToLower(strings.TrimSpace(p)); p != "" {
				excluded[p] = true
			}
		}
	}
	excl := []string{}
	endedPossible := false
	for _, st := range elStatuses {
		if excluded[st] {
			excl = append(excl, st)
		} else if st == "done" || st == "failed" {
			endedPossible = true
		}
	}
	liveOnly := !endedPossible // só status ao vivo possíveis: nem precisa varrer o histórico

	agentID := ""
	if v := strings.TrimSpace(q.Get("agent_id")); v != "" {
		u, ok := elID(v)
		if !ok {
			s.elWriteConversations(w, nil, false, "")
			return
		}
		agentID = u
	}
	var curAt *time.Time
	curID := ""
	if c := q.Get("cursor"); c != "" {
		parts, ok := elDecodeCursor(c, 2)
		var micro int64
		var err error
		if ok {
			micro, err = strconv.ParseInt(parts[0], 10, 64)
		}
		if !ok || err != nil || !isUUID(parts[1]) {
			writeELError(w, http.StatusUnprocessableEntity, "invalid_cursor", "cursor inválido")
			return
		}
		t := time.UnixMicro(micro).UTC()
		curAt, curID = &t, parts[1]
	}

	type row struct {
		id, agentID, agentName, dbStatus, direction, from, to, cs string
		startedAt                                                 time.Time
		durationMs                                                *int64
		endedAt                                                   *time.Time
	}
	const sel = `
		SELECT c.id AS cid, c.agent_id, coalesce(a.name, 'Agente Excluído'), c.status, c.direction, c.from_number, c.to_number,
		       coalesce(c.metadata->'analysis'->>'call_successful', ''), c.started_at, c.duration_ms, c.ended_at,
		       CASE WHEN c.id = ANY(string_to_array($3, ',')::uuid[]) THEN CASE WHEN c.id = ANY(string_to_array($4, ',')::uuid[]) THEN 'in-progress' ELSE 'initiated' END
		            WHEN c.status = 'completed' THEN 'done' ELSE 'failed' END AS st
		FROM conversations c LEFT JOIN agents a ON a.id = c.agent_id
		WHERE c.organization_id = $1 AND ($2 = '' OR c.agent_id::text = $2)
		  AND ($5::timestamptz IS NULL OR (c.started_at, c.id) < ($5::timestamptz, $6::uuid))
		  AND (NOT $7::bool OR c.id = ANY(string_to_array($3, ',')::uuid[]))
	`
	// Aqui o status final é calculado pelo SQL para que o filtro e a paginação sejam exatos: filtrar
	// depois de ler a página deixaria uma chamada ao vivo antiga de fora, atrás de 100 encerradas.
	query := `SELECT * FROM (` + sel + `) x WHERE x.st <> ALL($8::text[]) ORDER BY x.started_at DESC, x.cid DESC LIMIT $9`
	var active []string
	for id, st := range liveStatus {
		if st == "in-progress" {
			active = append(active, id)
		}
	}
	rows, err := s.Store.Pool.Query(ctx, query, orgID, agentID,
		strings.Join(liveIDs, ","), strings.Join(active, ","), curAt, nullUUID(curID), liveOnly, excl, pageSize+1)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	defer rows.Close()
	var got []row
	var stat []string
	for rows.Next() {
		var x row
		var st string
		if err := rows.Scan(&x.id, &x.agentID, &x.agentName, &x.dbStatus, &x.direction, &x.from, &x.to, &x.cs,
			&x.startedAt, &x.durationMs, &x.endedAt, &st); err != nil {
			s.internalError(w, r, err)
			return
		}
		got = append(got, x)
		stat = append(stat, st)
	}
	if err := rows.Err(); err != nil {
		s.internalError(w, r, err)
		return
	}
	hasMore := len(got) > pageSize
	if hasMore {
		got, stat = got[:pageSize], stat[:pageSize]
	}

	// Uma consulta por página para o número de falas e outra para os provedores dos números.
	pageIDs := make([]string, len(got))
	var numbers []string
	for i, x := range got {
		pageIDs[i] = x.id
		numbers = append(numbers, x.from, x.to)
	}
	counts := s.elMessageCounts(ctx, orgID, pageIDs)
	provs := s.elPhoneProviders(ctx, orgID, numbers)

	now := time.Now()
	items := make([]elConvItem, len(got))
	for i, x := range got {
		it := elConvItem{
			ConversationID: ids.Encode(ids.Conversation, x.id),
			AgentID:        ids.Encode(ids.Agent, x.agentID),
			AgentName:      x.agentName,
			StartTime:      x.startedAt.Unix(),
			MessageCount:   counts[x.id],
			Status:         stat[i],
			CallSuccessful: "unknown",
			Direction:      elDirection(x.direction),
		}
		if _, live := liveStatus[x.id]; live {
			it.DurationSecs = max(0, int64(now.Sub(x.startedAt).Seconds()))
			it.Source = elSourceFromChannel(liveChannel[x.id])
		} else {
			it.DurationSecs = elEndedSecs(x.durationMs, x.endedAt, x.startedAt)
			it.CallSuccessful = elCallSuccessful(x.cs)
			it.Source = elSourceFromStored(x.direction, elProviderOf(provs, x.direction, x.from, x.to))
		}
		items[i] = it
	}
	next := ""
	if hasMore && len(got) > 0 {
		last := got[len(got)-1]
		next = elEncodeCursor(strconv.FormatInt(last.startedAt.UnixMicro(), 10), last.id)
	}
	s.elWriteConversations(w, items, hasMore, next)
}

// nullUUID passa "" como NULL no parâmetro uuid do cursor.
func nullUUID(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func elEndedSecs(durationMs *int64, endedAt *time.Time, startedAt time.Time) int64 {
	switch {
	case durationMs != nil:
		return *durationMs / 1000
	case endedAt != nil:
		return max(0, int64(endedAt.Sub(startedAt).Seconds()))
	}
	return 0
}

func (s *Server) elWriteConversations(w http.ResponseWriter, items []elConvItem, hasMore bool, next string) {
	if items == nil {
		items = []elConvItem{}
	}
	var cur any
	if next != "" {
		cur = next
	}
	writeJSON(w, http.StatusOK, map[string]any{"conversations": items, "has_more": hasMore, "next_cursor": cur})
}

// elMessageCounts estima o número de falas de cada conversa: quantos trechos seguidos do mesmo
// falante há nas transcrições gravadas (uma consulta para a página inteira). É uma aproximação:
// não separa duas falas do mesmo falante interrompidas por uma ferramenta, e o evento chega ao
// banco com pequeno atraso numa chamada ao vivo.
func (s *Server) elMessageCounts(ctx context.Context, orgID string, convIDs []string) map[string]int {
	out := map[string]int{}
	if len(convIDs) == 0 {
		return out
	}
	rows, err := s.Store.Pool.Query(ctx, `
		SELECT conversation_id::text, count(*) FILTER (WHERE prev IS DISTINCT FROM type)
		FROM (
			SELECT conversation_id, type, lag(type) OVER (PARTITION BY conversation_id ORDER BY id) AS prev
			FROM conversation_events
			WHERE organization_id = $1 AND conversation_id = ANY(string_to_array($2, ',')::uuid[])
			  AND type IN ('caller_transcript', 'agent_transcript')
		) t GROUP BY conversation_id`, orgID, strings.Join(convIDs, ","))
	if err != nil {
		s.Log.Warn("el_message_counts_failed", "error", err)
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		var n int
		if rows.Scan(&id, &n) == nil {
			out[id] = n
		}
	}
	return out
}

// ---- GET /v1/convai/agents ------------------------------------------------------------------

func (s *Server) elListAgents(w http.ResponseWriter, r *http.Request, a apiAuth) {
	ctx := r.Context()
	orgID := a.sess.OrganizationID
	pageSize := elPageSize(r)
	list, err := s.Store.ListAgents(ctx, orgID)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	// Ordem estável para a paginação: nome (sem caixa) e id.
	sort.Slice(list, func(i, j int) bool {
		ni, nj := strings.ToLower(list[i].Name), strings.ToLower(list[j].Name)
		if ni != nj {
			return ni < nj
		}
		return list[i].ID < list[j].ID
	})
	if c := r.URL.Query().Get("cursor"); c != "" {
		parts, ok := elDecodeCursor(c, 2)
		if !ok {
			writeELError(w, http.StatusUnprocessableEntity, "invalid_cursor", "cursor inválido")
			return
		}
		i := sort.Search(len(list), func(i int) bool {
			ni := strings.ToLower(list[i].Name)
			return ni > parts[0] || (ni == parts[0] && list[i].ID > parts[1])
		})
		list = list[i:]
	}
	hasMore := len(list) > pageSize
	if hasMore {
		list = list[:pageSize]
	}
	last := map[string]int64{}
	if len(list) > 0 {
		agentIDs := make([]string, len(list))
		for i, ag := range list {
			agentIDs[i] = ag.ID
		}
		rows, err := s.Store.Pool.Query(ctx, `
			SELECT agent_id::text, max(started_at) FROM conversations
			WHERE organization_id = $1 AND agent_id = ANY(string_to_array($2, ',')::uuid[]) GROUP BY agent_id`,
			orgID, strings.Join(agentIDs, ","))
		if err != nil {
			s.internalError(w, r, err)
			return
		}
		for rows.Next() {
			var id string
			var t time.Time
			if rows.Scan(&id, &t) == nil {
				last[id] = t.Unix()
			}
		}
		rows.Close()
	}
	type item struct {
		AgentID  string `json:"agent_id"`
		Name     string `json:"name"`
		LastCall *int64 `json:"last_call_time_unix_secs"`
	}
	out := make([]item, len(list))
	for i, ag := range list {
		out[i] = item{AgentID: ids.Encode(ids.Agent, ag.ID), Name: ag.Name}
		if t, ok := last[ag.ID]; ok {
			out[i].LastCall = &t
		}
	}
	var cur any
	if hasMore && len(list) > 0 {
		l := list[len(list)-1]
		cur = elEncodeCursor(strings.ToLower(l.Name), l.ID)
	}
	writeJSON(w, http.StatusOK, map[string]any{"agents": out, "has_more": hasMore, "next_cursor": cur})
}

// ---- GET /v1/user ---------------------------------------------------------------------------

func (s *Server) elUser(w http.ResponseWriter, r *http.Request, a apiAuth) {
	org, err := s.Store.Organization(r.Context(), a.sess.OrganizationID)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"first_name":   org.Name,
		"last_name":    "",
		"subscription": map[string]string{"tier": "inexx"},
	})
}

// ---- GET /v1/convai/conversations/{conversation_id} -----------------------------------------

func (s *Server) elGetConversation(w http.ResponseWriter, r *http.Request, a apiAuth) {
	ctx := r.Context()
	orgID := a.sess.OrganizationID
	convID, ok := elID(r.PathValue("conversation_id"))
	if !ok {
		writeELError(w, http.StatusNotFound, "conversation_not_found", "conversa não encontrada")
		return
	}

	// Chamada ao vivo: transcrição vinda da memória do hub; no banco vão só duas colunas leves
	// (nome do Agent e variáveis), nunca a leitura completa dos eventos.
	if s.Runtime != nil {
		if snap, live := s.Runtime.Live().Snapshot(orgID, convID); live {
			c := snap.Call
			var agentName string
			var rawVars []byte
			err := s.Store.Pool.QueryRow(ctx, `
				SELECT coalesce(a.name, ''), c.variables FROM conversations c LEFT JOIN agents a ON a.id = c.agent_id
				WHERE c.organization_id = $1 AND c.id = $2`, orgID, convID).Scan(&agentName, &rawVars)
			if err != nil && !errors.Is(err, pgx.ErrNoRows) {
				s.internalError(w, r, err)
				return
			}
			evs := make([]store.ConversationEvent, len(snap.Events))
			for i, e := range snap.Events {
				evs[i] = store.ConversationEvent{ID: e.Seq, Type: e.Type, Payload: e.Payload, CreatedAt: e.CreatedAt}
			}
			status := "initiated"
			if c.Status == "active" {
				status = "in-progress"
			}
			source := elSourceFromChannel(c.Channel)
			body := elDetailBase(convID, c.AgentID, agentName, status, runtime.BuildTranscriptWithTools(evs, c.StartedAt), rawVars)
			meta := body["metadata"].(map[string]any)
			meta["start_time_unix_secs"] = c.StartedAt.Unix()
			meta["call_duration_secs"] = max(0, int64(time.Since(c.StartedAt).Seconds()))
			meta["conversation_initiation_source"] = source
			if c.Direction != "web" && c.Direction != "" {
				meta["phone_call"] = elPhoneCall(source, c.Direction, c.FromNumber, c.ToNumber)
			}
			// Sem análise nem custo enquanto a chamada não termina: call_successful vazio faz o
			// console mostrar o status ("em andamento") no lugar do resultado.
			body["analysis"] = map[string]any{
				"call_successful": nil, "transcript_summary": "",
				"evaluation_criteria_results": map[string]any{}, "data_collection_results": map[string]any{},
			}
			writeJSON(w, http.StatusOK, body)
			return
		}
	}

	conv, events, err := s.Store.GetConversation(ctx, orgID, convID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeELError(w, http.StatusNotFound, "conversation_not_found", "conversa não encontrada")
			return
		}
		s.internalError(w, r, err)
		return
	}
	agentName := ""
	if ag, err := s.Store.GetAgent(ctx, orgID, conv.AgentID); err == nil {
		agentName = ag.Name
	}
	status := "failed" // linha ainda active/starting e fora do hub: a chamada já não existe
	if conv.Status == "completed" {
		status = "done"
	}
	// Chamada que o hub não conhece (por exemplo, reinício do servidor) nunca é "em andamento".
	body := elDetailBase(conv.ID, conv.AgentID, agentName, status, runtime.BuildTranscriptWithTools(events, conv.StartedAt), conv.Variables)
	provs := s.elPhoneProviders(ctx, orgID, []string{conv.FromNumber, conv.ToNumber})
	source := elSourceFromStored(conv.Direction, elProviderOf(provs, conv.Direction, conv.FromNumber, conv.ToNumber))
	meta := body["metadata"].(map[string]any)
	meta["start_time_unix_secs"] = conv.StartedAt.Unix()
	meta["call_duration_secs"] = elEndedSecs(conv.DurationMs, conv.EndedAt, conv.StartedAt)
	meta["cost_fiat"] = map[string]any{"amount": conv.CostBRL, "currency": "BRL"}
	meta["termination_reason"] = conv.EndedReason
	meta["conversation_initiation_source"] = source
	if conv.Direction != "web" && conv.Direction != "" {
		meta["phone_call"] = elPhoneCall(source, conv.Direction, conv.FromNumber, conv.ToNumber)
	}

	an := runtime.PostCallAnalysis{}
	var stored struct {
		Analysis json.RawMessage `json:"analysis"`
	}
	if json.Unmarshal(conv.Metadata, &stored) == nil && len(stored.Analysis) > 0 {
		_ = json.Unmarshal(stored.Analysis, &an)
	}
	if an.EvaluationCriteriaResults == nil {
		an.EvaluationCriteriaResults = map[string]runtime.EvaluationResult{}
	}
	if an.DataCollectionResults == nil {
		an.DataCollectionResults = map[string]runtime.DataCollectionResult{}
	}
	body["analysis"] = map[string]any{
		"call_successful":             elCallSuccessful(an.CallSuccessful),
		"transcript_summary":          an.TranscriptSummary,
		"call_summary_title":          an.CallSummaryTitle,
		"evaluation_criteria_results": an.EvaluationCriteriaResults,
		"data_collection_results":     an.DataCollectionResults,
	}
	writeJSON(w, http.StatusOK, body)
}

func elPhoneCall(source, direction, from, to string) map[string]any {
	external, agent := from, to
	if direction == "outbound" {
		external, agent = to, from
	}
	return map[string]any{
		"type": elPhoneType(source), "direction": direction,
		"external_number": external, "agent_number": agent, "call_sid": nil,
	}
}

// elDetailBase monta o que o detalhe tem em comum para chamadas ao vivo e encerradas.
func elDetailBase(convID, agentID, agentName, status string, turns []runtime.ToolTurn, rawVars []byte) map[string]any {
	vars := map[string]any{}
	if len(rawVars) > 0 {
		_ = json.Unmarshal(rawVars, &vars)
		if vars == nil {
			vars = map[string]any{}
		}
	}
	users, agents := 0, 0
	for _, t := range turns {
		if t.Message == "" {
			continue
		}
		if t.Role == "user" {
			users++
		} else {
			agents++
		}
	}
	return map[string]any{
		"agent_id":                            ids.Encode(ids.Agent, agentID),
		"agent_name":                          agentName,
		"conversation_id":                     ids.Encode(ids.Conversation, convID),
		"status":                              status,
		"environment":                         "production",
		"transcript":                          turns,
		"user_message_count":                  users,
		"agent_message_count":                 agents,
		"metadata":                            map[string]any{},
		"conversation_initiation_client_data": map[string]any{"dynamic_variables": vars},
	}
}
