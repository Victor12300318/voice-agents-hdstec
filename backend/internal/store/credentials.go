package store

import (
	"context"
	"errors"
	"strings"
	"time"
)

// ErrDuplicateName: já existe um registro com esse nome na Organization.
var ErrDuplicateName = errors.New("nome já em uso")

func duplicateName(err error) error {
	if err != nil && strings.Contains(err.Error(), "23505") {
		return ErrDuplicateName
	}
	return notFound(err)
}

// WorkspaceSecret é um valor secreto com nome, referenciado pelas ferramentas. Value nunca vai
// para uma resposta da API.
type WorkspaceSecret struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	Value     string    `json:"-"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

// AuthConnection é uma forma de autenticação reutilizável (bearer, basic ou api_key). Secret
// nunca vai para uma resposta da API.
type AuthConnection struct {
	ID         string    `json:"id"`
	Name       string    `json:"name"`
	Kind       string    `json:"kind"`
	HeaderName string    `json:"header_name"`
	Username   string    `json:"username"`
	Secret     string    `json:"-"`
	CreatedAt  time.Time `json:"created_at"`
	UpdatedAt  time.Time `json:"updated_at"`
}

const secretCols = `id, name, value, created_at, updated_at`

func scanSecret(r scanner) (WorkspaceSecret, error) {
	var x WorkspaceSecret
	err := r.Scan(&x.ID, &x.Name, &x.Value, &x.CreatedAt, &x.UpdatedAt)
	return x, err
}

func (s *Store) ListSecrets(ctx context.Context, orgID string) ([]WorkspaceSecret, error) {
	rows, err := s.Pool.Query(ctx, `SELECT `+secretCols+` FROM workspace_secrets WHERE organization_id=$1 ORDER BY lower(name)`, orgID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []WorkspaceSecret{}
	for rows.Next() {
		x, err := scanSecret(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, x)
	}
	return out, rows.Err()
}

func (s *Store) GetSecret(ctx context.Context, orgID, id string) (WorkspaceSecret, error) {
	x, err := scanSecret(s.Pool.QueryRow(ctx, `SELECT `+secretCols+` FROM workspace_secrets WHERE organization_id=$1 AND id=$2`, orgID, id))
	return x, notFound(err)
}

func (s *Store) GetSecretByName(ctx context.Context, orgID, name string) (WorkspaceSecret, error) {
	x, err := scanSecret(s.Pool.QueryRow(ctx, `SELECT `+secretCols+` FROM workspace_secrets WHERE organization_id=$1 AND lower(name)=lower($2)`, orgID, name))
	return x, notFound(err)
}

func (s *Store) CreateSecret(ctx context.Context, orgID, name, value string) (WorkspaceSecret, error) {
	x, err := scanSecret(s.Pool.QueryRow(ctx, `
		INSERT INTO workspace_secrets (organization_id, name, value) VALUES ($1, $2, $3)
		RETURNING `+secretCols, orgID, name, value))
	return x, duplicateName(err)
}

// UpdateSecret troca o valor. O nome não muda: Code Tools referenciam o segredo pelo nome.
func (s *Store) UpdateSecret(ctx context.Context, orgID, id, value string) (WorkspaceSecret, error) {
	x, err := scanSecret(s.Pool.QueryRow(ctx, `
		UPDATE workspace_secrets SET value=$3, updated_at=now()
		WHERE organization_id=$1 AND id=$2 RETURNING `+secretCols, orgID, id, value))
	return x, notFound(err)
}

func (s *Store) DeleteSecret(ctx context.Context, orgID, id string) error {
	tag, err := s.Pool.Exec(ctx, `DELETE FROM workspace_secrets WHERE organization_id=$1 AND id=$2`, orgID, id)
	if err == nil && tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return err
}

const authConnCols = `id, name, kind, header_name, username, secret, created_at, updated_at`

func scanAuthConn(r scanner) (AuthConnection, error) {
	var x AuthConnection
	err := r.Scan(&x.ID, &x.Name, &x.Kind, &x.HeaderName, &x.Username, &x.Secret, &x.CreatedAt, &x.UpdatedAt)
	return x, err
}

func (s *Store) ListAuthConnections(ctx context.Context, orgID string) ([]AuthConnection, error) {
	rows, err := s.Pool.Query(ctx, `SELECT `+authConnCols+` FROM auth_connections WHERE organization_id=$1 ORDER BY lower(name)`, orgID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []AuthConnection{}
	for rows.Next() {
		x, err := scanAuthConn(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, x)
	}
	return out, rows.Err()
}

func (s *Store) GetAuthConnection(ctx context.Context, orgID, id string) (AuthConnection, error) {
	x, err := scanAuthConn(s.Pool.QueryRow(ctx, `SELECT `+authConnCols+` FROM auth_connections WHERE organization_id=$1 AND id=$2`, orgID, id))
	return x, notFound(err)
}

func (s *Store) CreateAuthConnection(ctx context.Context, orgID string, c AuthConnection) (AuthConnection, error) {
	x, err := scanAuthConn(s.Pool.QueryRow(ctx, `
		INSERT INTO auth_connections (organization_id, name, kind, header_name, username, secret)
		VALUES ($1, $2, $3, $4, $5, $6) RETURNING `+authConnCols,
		orgID, c.Name, c.Kind, c.HeaderName, c.Username, c.Secret))
	return x, duplicateName(err)
}

// UpdateAuthConnection grava a conexão; com c.Secret vazio, o segredo guardado é mantido.
func (s *Store) UpdateAuthConnection(ctx context.Context, orgID, id string, c AuthConnection) (AuthConnection, error) {
	x, err := scanAuthConn(s.Pool.QueryRow(ctx, `
		UPDATE auth_connections
		SET name=$3, kind=$4, header_name=$5, username=$6, secret=CASE WHEN $7 = '' THEN secret ELSE $7 END, updated_at=now()
		WHERE organization_id=$1 AND id=$2 RETURNING `+authConnCols,
		orgID, id, c.Name, c.Kind, c.HeaderName, c.Username, c.Secret))
	return x, duplicateName(err)
}

func (s *Store) DeleteAuthConnection(ctx context.Context, orgID, id string) error {
	tag, err := s.Pool.Exec(ctx, `DELETE FROM auth_connections WHERE organization_id=$1 AND id=$2`, orgID, id)
	if err == nil && tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return err
}
