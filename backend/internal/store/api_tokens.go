package store

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"time"
)

const (
	APITokenScopeRead      = "read"
	APITokenScopeReadWrite = "read_write"
	// APITokenPrefix identifica os tokens do painel (API e MCP).
	APITokenPrefix = "inx_"
)

// APIToken é um token de acesso à API e ao MCP. O valor do token só existe na resposta da
// criação; no banco fica apenas o hash.
type APIToken struct {
	ID             string     `json:"id"`
	OrganizationID string     `json:"organization_id"`
	CreatedBy      *string    `json:"created_by,omitempty"`
	Name           string     `json:"name"`
	TokenPrefix    string     `json:"token_prefix"`
	Scope          string     `json:"scope"`
	LastUsedAt     *time.Time `json:"last_used_at"`
	ExpiresAt      *time.Time `json:"expires_at"`
	RevokedAt      *time.Time `json:"revoked_at"`
	CreatedAt      time.Time  `json:"created_at"`
}

// HashAPIToken devolve o SHA-256 (hex) de um token.
func HashAPIToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

// NewAPITokenValue gera um token novo: prefixo + 48 caracteres hex aleatórios.
func NewAPITokenValue() (string, error) {
	buf := make([]byte, 24)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return APITokenPrefix + hex.EncodeToString(buf), nil
}

const apiTokenCols = `id, organization_id, created_by, name, token_prefix, scope, last_used_at, expires_at, revoked_at, created_at`

func scanAPIToken(row interface{ Scan(...any) error }) (APIToken, error) {
	var t APIToken
	err := row.Scan(&t.ID, &t.OrganizationID, &t.CreatedBy, &t.Name, &t.TokenPrefix, &t.Scope, &t.LastUsedAt, &t.ExpiresAt, &t.RevokedAt, &t.CreatedAt)
	return t, err
}

// CreateAPIToken cria o token e devolve o registro junto com o valor, que não pode ser lido depois.
func (s *Store) CreateAPIToken(ctx context.Context, orgID, userID, name, scope string, expiresAt *time.Time) (APIToken, string, error) {
	value, err := NewAPITokenValue()
	if err != nil {
		return APIToken{}, "", err
	}
	var createdBy any
	if userID != "" {
		createdBy = userID
	}
	t, err := scanAPIToken(s.Pool.QueryRow(ctx,
		`INSERT INTO api_tokens (organization_id, created_by, name, token_hash, token_prefix, scope, expires_at)
		 VALUES ($1, $2, $3, $4, $5, $6, $7) RETURNING `+apiTokenCols,
		orgID, createdBy, name, HashAPIToken(value), value[:len(APITokenPrefix)+6], scope, expiresAt))
	if err != nil {
		return APIToken{}, "", err
	}
	return t, value, nil
}

func (s *Store) ListAPITokens(ctx context.Context, orgID string) ([]APIToken, error) {
	rows, err := s.Pool.Query(ctx,
		`SELECT `+apiTokenCols+` FROM api_tokens WHERE organization_id = $1 ORDER BY created_at DESC`, orgID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []APIToken{}
	for rows.Next() {
		t, err := scanAPIToken(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// RevokeAPIToken marca o token como revogado; ele deixa de autenticar na hora.
func (s *Store) RevokeAPIToken(ctx context.Context, orgID, id string) error {
	tag, err := s.Pool.Exec(ctx,
		`UPDATE api_tokens SET revoked_at = now() WHERE organization_id = $1 AND id = $2 AND revoked_at IS NULL`, orgID, id)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// APITokenByValue devolve o token válido (não revogado, não expirado) que corresponde ao valor
// e registra o uso. ErrNotFound para qualquer token que não autentica.
func (s *Store) APITokenByValue(ctx context.Context, value string) (APIToken, error) {
	t, err := scanAPIToken(s.Pool.QueryRow(ctx,
		`UPDATE api_tokens SET last_used_at = now()
		 WHERE token_hash = $1 AND revoked_at IS NULL AND (expires_at IS NULL OR expires_at > now())
		 RETURNING `+apiTokenCols, HashAPIToken(value)))
	return t, notFound(err)
}
