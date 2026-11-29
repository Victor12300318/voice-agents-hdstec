package store

import (
	"context"
	"encoding/json"
	"regexp"
	"strings"
)

// Tipos de entrada do histórico de versões.
const (
	VersionKindPublish       = "publish"
	VersionKindBranchCreated = "branch_created"
	VersionKindMerge         = "merge"
	VersionKindRebase        = "rebase"
)

// VersionHistoryEntry é uma versão no histórico, com autor, tipo e o que mudou em relação à
// versão anterior.
type VersionHistoryEntry struct {
	VersionSummary
	Kind        string   `json:"kind"`
	Author      string   `json:"author"`
	MergeSource string   `json:"merge_source,omitempty"`
	Changed     []string `json:"changed"`
}

var mergeCommitRe = regexp.MustCompile(`^Merge da branch '(.+)' \(agtbrch_[a-z0-9]+\) em '`)

// VersionKind deduz o tipo da versão pela mensagem que o sistema grava ao criar, mesclar e
// atualizar branches. Para merges devolve também o nome da branch de origem.
func VersionKind(commitMessage string) (kind, mergeSource string) {
	switch {
	case strings.HasPrefix(commitMessage, "Branch criada a partir de"):
		return VersionKindBranchCreated, ""
	case strings.HasPrefix(commitMessage, "Rebase com a branch Main"):
		return VersionKindRebase, ""
	case strings.HasPrefix(commitMessage, "Merge da branch '"):
		if m := mergeCommitRe.FindStringSubmatch(commitMessage); m != nil {
			return VersionKindMerge, m[1]
		}
		return VersionKindMerge, ""
	}
	return VersionKindPublish, ""
}

// Objeto JSON ou {} quando o campo não é um objeto (jsonb_object_keys falha em escalares).
func stcObject(alias string) string {
	field := alias + ".snapshot->'system_tools_config'"
	return "CASE WHEN jsonb_typeof(" + field + ") = 'object' THEN " + field + " ELSE '{}'::jsonb END"
}

// ListVersionHistory lista todas as versões do Agent com o que cada uma mudou em relação à
// anterior: os campos de primeiro nível do snapshot e, dentro de system_tools_config, cada chave
// (como "system_tools_config.speaker_prompt").
func (s *Store) ListVersionHistory(ctx context.Context, orgID, agentID string) ([]VersionHistoryEntry, error) {
	rows, err := s.Pool.Query(ctx, `
		SELECT v.id, v.version_code, v.branch_id, coalesce(b.name, 'Main'), v.parent_version_id, v.version,
		       v.commit_message, v.published_by, v.created_at, coalesce(u.email, ''),
		       CASE WHEN p.id IS NULL THEN '{}'::text[] ELSE ARRAY(
		           SELECT ks.k FROM (
		               SELECT jsonb_object_keys(v.snapshot) AS k
		               UNION
		               SELECT jsonb_object_keys(p.snapshot)
		           ) ks
		           WHERE ks.k <> 'system_tools_config' AND (v.snapshot->ks.k) IS DISTINCT FROM (p.snapshot->ks.k)
		           UNION ALL
		           SELECT 'system_tools_config.' || ks.k FROM (
		               SELECT jsonb_object_keys(`+stcObject("v")+`) AS k
		               UNION
		               SELECT jsonb_object_keys(`+stcObject("p")+`)
		           ) ks
		           WHERE (v.snapshot->'system_tools_config'->ks.k) IS DISTINCT FROM (p.snapshot->'system_tools_config'->ks.k)
		       ) END
		FROM agent_versions v
		LEFT JOIN agent_branches b ON b.id = v.branch_id
		LEFT JOIN users u ON u.id = v.published_by
		LEFT JOIN LATERAL (
		    SELECT pp.id, pp.snapshot FROM agent_versions pp
		    WHERE pp.organization_id = v.organization_id AND pp.agent_id = v.agent_id
		      AND (pp.id = v.parent_version_id
		           OR (v.parent_version_id IS NULL AND pp.branch_id IS NOT DISTINCT FROM v.branch_id AND pp.version < v.version))
		    ORDER BY (pp.id = v.parent_version_id) DESC NULLS LAST, pp.version DESC
		    LIMIT 1
		) p ON true
		WHERE v.organization_id = $1 AND v.agent_id = $2
		ORDER BY v.version DESC`, orgID, agentID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []VersionHistoryEntry{}
	for rows.Next() {
		var e VersionHistoryEntry
		if err := rows.Scan(&e.ID, &e.VersionCode, &e.BranchID, &e.BranchName, &e.ParentVersionID, &e.Version,
			&e.CommitMessage, &e.PublishedBy, &e.CreatedAt, &e.Author, &e.Changed); err != nil {
			return nil, err
		}
		if e.Changed == nil {
			e.Changed = []string{}
		}
		e.Kind, e.MergeSource = VersionKind(e.CommitMessage)
		out = append(out, e)
	}
	return out, rows.Err()
}

// PreviousVersion devolve a versão em que v se baseou: a versão pai ou, sem pai registrado, a
// anterior na mesma branch. ErrNotFound quando v é a primeira.
func (s *Store) PreviousVersion(ctx context.Context, orgID, agentID string, v AgentVersion) (AgentVersion, error) {
	if v.ParentVersionID != nil && *v.ParentVersionID != "" {
		return s.GetVersionByRef(ctx, orgID, agentID, *v.ParentVersionID)
	}
	var p AgentVersion
	var raw []byte
	err := s.Pool.QueryRow(ctx, `
		SELECT id, version_code, agent_id, branch_id, parent_version_id, version, commit_message, snapshot, published_by, created_at
		FROM agent_versions
		WHERE organization_id=$1 AND agent_id=$2 AND branch_id IS NOT DISTINCT FROM $3 AND version < $4
		ORDER BY version DESC LIMIT 1`, orgID, agentID, v.BranchID, v.Version).
		Scan(&p.ID, &p.VersionCode, &p.AgentID, &p.BranchID, &p.ParentVersionID, &p.Version, &p.CommitMessage, &raw, &p.PublishedBy, &p.CreatedAt)
	if err != nil {
		return p, notFound(err)
	}
	return p, json.Unmarshal(raw, &p.Snapshot)
}

// aheadBehind conta quantas versões a branch publicou depois do último merge (à frente) e
// quantas a Main publicou depois da base da branch (atrás).
func aheadBehind(b AgentBranch, mainVersions []VersionSummary) (ahead, behind int) {
	numberOf := func(list []VersionSummary, id *string) int {
		if id == nil {
			return 0
		}
		for _, v := range list {
			if v.ID == *id {
				return v.Version
			}
		}
		return 0
	}
	base := numberOf(mainVersions, b.BaseMainVersionID)
	for _, v := range mainVersions {
		if v.Version > base {
			behind++
		}
	}
	merged := numberOf(b.Versions, b.MergedVersionID)
	for _, v := range b.Versions {
		if kind, _ := VersionKind(v.CommitMessage); kind == VersionKindPublish && v.Version > merged {
			ahead++
		}
	}
	return ahead, behind
}

// branchStats preenche, em cada branch, quem criou, as conversas dos últimos 7 dias e quantas
// versões ela está à frente e atrás da Main. Falhas aqui não impedem a listagem.
func (s *Store) branchStats(ctx context.Context, orgID, agentID string, branches []AgentBranch) {
	byID := map[string]*AgentBranch{}
	var main *AgentBranch
	for i := range branches {
		byID[branches[i].ID] = &branches[i]
		if branches[i].IsMain {
			main = &branches[i]
		}
	}
	if len(byID) == 0 {
		return
	}

	if rows, err := s.Pool.Query(ctx, `
		SELECT DISTINCT ON (v.branch_id) v.branch_id, u.email
		FROM agent_versions v JOIN users u ON u.id = v.published_by
		WHERE v.organization_id=$1 AND v.agent_id=$2 AND v.branch_id IS NOT NULL
		ORDER BY v.branch_id, v.version ASC`, orgID, agentID); err == nil {
		for rows.Next() {
			var bid, email string
			if rows.Scan(&bid, &email) == nil {
				if b := byID[bid]; b != nil {
					b.CreatedBy = email
				}
			}
		}
		rows.Close()
	}

	// A conversa guarda a versão que a atendeu; a branch vem da versão. Sem versão, conta na Main.
	if rows, err := s.Pool.Query(ctx, `
		SELECT v.branch_id, count(*)
		FROM conversations c LEFT JOIN agent_versions v ON v.id = c.agent_version_id
		WHERE c.organization_id=$1 AND c.agent_id=$2 AND c.is_test = false AND c.started_at > now() - interval '7 days'
		GROUP BY v.branch_id`, orgID, agentID); err == nil {
		for rows.Next() {
			var bid *string
			var n int
			if rows.Scan(&bid, &n) != nil {
				continue
			}
			if bid == nil {
				if main != nil {
					main.Conversations7d += n
				}
			} else if b := byID[*bid]; b != nil {
				b.Conversations7d += n
			}
		}
		rows.Close()
	}

	if main == nil {
		return
	}
	for i := range branches {
		if !branches[i].IsMain {
			branches[i].AheadCount, branches[i].BehindCount = aheadBehind(branches[i], main.Versions)
		}
	}
}
