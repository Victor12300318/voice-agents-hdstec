package store

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
)

// Integration é a configuração de uma integração externa da Organization. Config guarda também
// os segredos, então nunca vai direto para uma resposta da API.
type Integration struct {
	OrganizationID string
	Kind           string
	Enabled        bool
	Config         json.RawMessage
	LastStatus     json.RawMessage
	UpdatedAt      time.Time
}

// GetIntegration devolve a integração; se não existir, devolve uma desligada e vazia.
func (s *Store) GetIntegration(ctx context.Context, orgID, kind string) (Integration, error) {
	in := Integration{OrganizationID: orgID, Kind: kind, Config: json.RawMessage(`{}`), LastStatus: json.RawMessage(`{}`)}
	err := s.Pool.QueryRow(ctx, `
		SELECT enabled, config, last_status, updated_at FROM org_integrations
		WHERE organization_id = $1 AND kind = $2`, orgID, kind).
		Scan(&in.Enabled, &in.Config, &in.LastStatus, &in.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return in, nil
	}
	return in, err
}

// SaveIntegration grava a configuração e o estado ligado/desligado.
func (s *Store) SaveIntegration(ctx context.Context, orgID, kind string, enabled bool, config any) error {
	raw, err := json.Marshal(config)
	if err != nil {
		return err
	}
	_, err = s.Pool.Exec(ctx, `
		INSERT INTO org_integrations (organization_id, kind, enabled, config)
		VALUES ($1, $2, $3, $4)
		ON CONFLICT (organization_id, kind)
		DO UPDATE SET enabled = EXCLUDED.enabled, config = EXCLUDED.config, updated_at = now()`,
		orgID, kind, enabled, raw)
	return err
}

// SetIntegrationStatus grava o resultado do último envio, sem tocar na configuração.
func (s *Store) SetIntegrationStatus(ctx context.Context, orgID, kind string, status any) error {
	raw, err := json.Marshal(status)
	if err != nil {
		return err
	}
	_, err = s.Pool.Exec(ctx, `
		UPDATE org_integrations SET last_status = $3 WHERE organization_id = $1 AND kind = $2`,
		orgID, kind, raw)
	return err
}

// ConversationLabels devolve os nomes que o trace de uma conversa mostra: agente, versão e branch.
func (s *Store) ConversationLabels(ctx context.Context, orgID, agentID string, versionID *string) (agentName, versionCode string, versionNumber int, branchName string, err error) {
	if err = s.Pool.QueryRow(ctx, `SELECT name FROM agents WHERE organization_id = $1 AND id = $2`, orgID, agentID).Scan(&agentName); err != nil {
		if !errors.Is(err, pgx.ErrNoRows) {
			return
		}
		err = nil
	}
	if versionID == nil || *versionID == "" {
		return
	}
	err = s.Pool.QueryRow(ctx, `
		SELECT v.version_code, v.version, coalesce(b.name, '')
		FROM agent_versions v LEFT JOIN agent_branches b ON b.id = v.branch_id
		WHERE v.id = $1`, *versionID).Scan(&versionCode, &versionNumber, &branchName)
	if errors.Is(err, pgx.ErrNoRows) {
		err = nil
	}
	return
}

// MarkConversationExported registra em conversations.metadata que a conversa já foi enviada a
// uma integração, para não enviar de novo.
func (s *Store) MarkConversationExported(ctx context.Context, orgID, convID, kind string, info any) error {
	raw, err := json.Marshal(info)
	if err != nil {
		return err
	}
	_, err = s.Pool.Exec(ctx, `
		UPDATE conversations SET metadata = COALESCE(metadata, '{}'::jsonb) || jsonb_build_object($3::text, $4::jsonb)
		WHERE organization_id = $1 AND id = $2`, orgID, convID, kind, string(raw))
	return err
}

// ListUnexportedConversations lista conversas encerradas dos últimos dias que ainda não foram
// enviadas ao destino atual da integração (target, ex.: a chave pública do projeto), da mais
// recente para a mais antiga.
func (s *Store) ListUnexportedConversations(ctx context.Context, orgID, kind, target string, days, limit int, includeTests bool) ([]string, error) {
	rows, err := s.Pool.Query(ctx, `
		SELECT id FROM conversations
		WHERE organization_id = $1 AND status IN ('completed', 'failed')
		  AND started_at >= now() - make_interval(days => $3)
		  AND COALESCE(metadata -> $2::text ->> 'public_key', '') <> $6
		  AND ($5 OR NOT is_test)
		ORDER BY started_at DESC LIMIT $4`, orgID, kind, days, limit, includeTests, target)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}
