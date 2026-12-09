package store

import (
	"context"
	"time"
)

type Organization struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	CreatedAt time.Time `json:"created_at"`
}

// User é quem faz login no painel. OrganizationID guarda o último workspace usado; os workspaces
// de que o User participa, e o papel em cada um, estão em workspace_members.
type User struct {
	ID                  string     `json:"id"`
	OrganizationID      string     `json:"organization_id"`
	Email               string     `json:"email"`
	Name                string     `json:"name"`
	PasswordHash        string     `json:"-"`
	CanCreateWorkspaces bool       `json:"can_create_workspaces"`
	PasswordChangedAt   *time.Time `json:"-"`
	CreatedAt           time.Time  `json:"created_at"`
}

const userCols = `id, organization_id, email, name, password_hash, can_create_workspaces, password_changed_at, created_at`

func scanUser(row interface{ Scan(...any) error }) (User, error) {
	var u User
	err := row.Scan(&u.ID, &u.OrganizationID, &u.Email, &u.Name, &u.PasswordHash, &u.CanCreateWorkspaces, &u.PasswordChangedAt, &u.CreatedAt)
	return u, err
}

// CreateOrgWithAdmin cria uma Organization e seu primeiro User, administrador dela, numa
// transação. É o caminho do bootstrap e da linha de comando, então o User pode criar workspaces.
func (s *Store) CreateOrgWithAdmin(ctx context.Context, orgName, email, passwordHash string) (Organization, User, error) {
	var org Organization
	var u User
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return org, u, err
	}
	defer tx.Rollback(ctx)

	err = tx.QueryRow(ctx,
		`INSERT INTO organizations (name) VALUES ($1) RETURNING id, name, created_at`, orgName).
		Scan(&org.ID, &org.Name, &org.CreatedAt)
	if err != nil {
		return org, u, err
	}
	u, err = scanUser(tx.QueryRow(ctx,
		`INSERT INTO users (organization_id, email, password_hash, can_create_workspaces) VALUES ($1, $2, $3, true)
		 RETURNING `+userCols, org.ID, email, passwordHash))
	if err != nil {
		return org, u, err
	}
	if _, err = tx.Exec(ctx,
		`INSERT INTO workspace_members (organization_id, user_id, role) VALUES ($1, $2, $3)`, org.ID, u.ID, RoleAdmin); err != nil {
		return org, u, err
	}
	return org, u, tx.Commit(ctx)
}

func (s *Store) CountUsers(ctx context.Context) (int, error) {
	var n int
	err := s.Pool.QueryRow(ctx, `SELECT count(*) FROM users`).Scan(&n)
	return n, err
}

// ResetFirstUser troca e-mail e senha do User mais antigo (o admin do bootstrap).
func (s *Store) ResetFirstUser(ctx context.Context, email, passwordHash string) (User, error) {
	u, err := scanUser(s.Pool.QueryRow(ctx,
		`UPDATE users SET email = $1, password_hash = $2, password_changed_at = now()
		 WHERE id = (SELECT id FROM users ORDER BY created_at LIMIT 1)
		 RETURNING `+userCols, email, passwordHash))
	return u, notFound(err)
}

func (s *Store) UserByEmail(ctx context.Context, email string) (User, error) {
	u, err := scanUser(s.Pool.QueryRow(ctx,
		`SELECT `+userCols+` FROM users WHERE lower(email) = lower($1)`, email))
	return u, notFound(err)
}

func (s *Store) UserByID(ctx context.Context, id string) (User, error) {
	u, err := scanUser(s.Pool.QueryRow(ctx, `SELECT `+userCols+` FROM users WHERE id = $1`, id))
	return u, notFound(err)
}

func (s *Store) Organization(ctx context.Context, id string) (Organization, error) {
	var o Organization
	err := s.Pool.QueryRow(ctx,
		`SELECT id, name, created_at FROM organizations WHERE id = $1`, id).
		Scan(&o.ID, &o.Name, &o.CreatedAt)
	return o, notFound(err)
}
