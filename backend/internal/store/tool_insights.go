package store

import (
	"context"
	"time"
)

// ToolExecutionLog é uma execução da ferramenta com o agente e a branch que a chamaram.
type ToolExecutionLog struct {
	ToolExecution
	AgentName  string `json:"agent_name"`
	BranchName string `json:"branch_name"`
}

// ToolLogFilter restringe o histórico de execuções. Status vazio traz todos.
type ToolLogFilter struct {
	Status string
	From   *time.Time
	To     *time.Time
	Limit  int
	Offset int
}

// ListToolExecutionLogs lista as execuções de uma ferramenta, da mais recente para a mais antiga.
func (s *Store) ListToolExecutionLogs(ctx context.Context, orgID, toolID string, f ToolLogFilter) ([]ToolExecutionLog, error) {
	if f.Limit <= 0 || f.Limit > 200 {
		f.Limit = 50
	}
	rows, err := s.Pool.Query(ctx, `
		SELECT e.id, e.organization_id, e.agent_id, e.conversation_id, e.tool_id, e.tool_name, e.procedure_id,
		       e.request, e.response, e.status, e.execution_time_ms, e.created_at,
		       coalesce(a.name, ''), coalesce(b.name, '')
		FROM tool_executions e
		LEFT JOIN agents a ON a.id = e.agent_id
		LEFT JOIN conversations c ON c.id = e.conversation_id
		LEFT JOIN agent_versions v ON v.id = c.agent_version_id
		LEFT JOIN agent_branches b ON b.id = v.branch_id
		WHERE e.organization_id = $1 AND e.tool_id = $2
		  AND ($3 = '' OR e.status = $3)
		  AND ($4::timestamptz IS NULL OR e.created_at >= $4)
		  AND ($5::timestamptz IS NULL OR e.created_at < $5)
		ORDER BY e.created_at DESC
		LIMIT $6 OFFSET $7`, orgID, toolID, f.Status, f.From, f.To, f.Limit, f.Offset)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ToolExecutionLog{}
	for rows.Next() {
		var e ToolExecutionLog
		if err := rows.Scan(&e.ID, &e.OrganizationID, &e.AgentID, &e.ConversationID, &e.ToolID, &e.ToolName, &e.ProcedureID,
			&e.Request, &e.Response, &e.Status, &e.ExecutionTimeMS, &e.CreatedAt, &e.AgentName, &e.BranchName); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// ToolDayStats é um dia do gráfico de uso da ferramenta.
type ToolDayStats struct {
	Day          string  `json:"day"`
	Calls        int     `json:"calls"`
	Errors       int     `json:"errors"`
	AvgLatencyMS float64 `json:"avg_latency_ms"`
}

// ToolAgentRef é um agente que usa a ferramenta.
type ToolAgentRef struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// ToolStats resume o uso de uma ferramenta: totais de sempre, série diária do período e os
// agentes que dependem dela (vinculada ao agente ou citada em um procedimento).
type ToolStats struct {
	Calls        int            `json:"calls"`
	AvgLatencyMS float64        `json:"avg_latency_ms"`
	PeriodDays   int            `json:"period_days"`
	PeriodCalls  int            `json:"period_calls"`
	PeriodErrors int            `json:"period_errors"`
	PeriodAvgMS  float64        `json:"period_avg_latency_ms"`
	Days         []ToolDayStats `json:"days"`
	Agents       []ToolAgentRef `json:"agents"`
}

func (s *Store) ToolStats(ctx context.Context, orgID, toolID string, days int, tz string) (ToolStats, error) {
	if days <= 0 || days > 90 {
		days = 7
	}
	if tz == "" {
		tz = "America/Sao_Paulo"
	}
	st := ToolStats{PeriodDays: days, Days: []ToolDayStats{}, Agents: []ToolAgentRef{}}
	if err := s.Pool.QueryRow(ctx, `
		SELECT count(*), coalesce(avg(execution_time_ms), 0)
		FROM tool_executions WHERE organization_id=$1 AND tool_id=$2`, orgID, toolID).
		Scan(&st.Calls, &st.AvgLatencyMS); err != nil {
		return st, err
	}

	rows, err := s.Pool.Query(ctx, `
		SELECT to_char(d.day, 'YYYY-MM-DD'), count(e.id),
		       count(e.id) FILTER (WHERE e.status <> 'success'),
		       coalesce(avg(e.execution_time_ms), 0)
		FROM generate_series(
		         date_trunc('day', now() AT TIME ZONE $4) - make_interval(days => $3 - 1),
		         date_trunc('day', now() AT TIME ZONE $4), interval '1 day') AS d(day)
		LEFT JOIN tool_executions e
		       ON e.organization_id = $1 AND e.tool_id = $2
		      AND date_trunc('day', e.created_at AT TIME ZONE $4) = d.day
		GROUP BY d.day ORDER BY d.day`, orgID, toolID, days, tz)
	if err != nil {
		return st, err
	}
	var latencySum float64
	for rows.Next() {
		var d ToolDayStats
		if err := rows.Scan(&d.Day, &d.Calls, &d.Errors, &d.AvgLatencyMS); err != nil {
			rows.Close()
			return st, err
		}
		st.Days = append(st.Days, d)
		st.PeriodCalls += d.Calls
		st.PeriodErrors += d.Errors
		latencySum += d.AvgLatencyMS * float64(d.Calls)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return st, err
	}
	if st.PeriodCalls > 0 {
		st.PeriodAvgMS = latencySum / float64(st.PeriodCalls)
	}

	aRows, err := s.Pool.Query(ctx, `
		SELECT a.id, a.name FROM agents a
		WHERE a.organization_id = $1
		  AND (a.tools @> to_jsonb($2::text)
		       OR EXISTS (SELECT 1 FROM procedures p
		                  WHERE p.agent_id = a.id AND p.active AND position($2::text in p.content) > 0))
		ORDER BY a.name`, orgID, toolID)
	if err != nil {
		return st, err
	}
	defer aRows.Close()
	for aRows.Next() {
		var a ToolAgentRef
		if err := aRows.Scan(&a.ID, &a.Name); err != nil {
			return st, err
		}
		st.Agents = append(st.Agents, a)
	}
	return st, aRows.Err()
}
