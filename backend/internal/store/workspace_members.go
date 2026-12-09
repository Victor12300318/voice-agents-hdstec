package store

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
)

const (
	RoleAdmin  = "admin"
	RoleMember = "member"
)

var (
	// ErrLastAdmin: a mudança deixaria o workspace sem nenhum administrador.
	ErrLastAdmin = errors.New("last admin")
	// ErrAlreadyMember: o e-mail convidado já participa do workspace.
	ErrAlreadyMember = errors.New("already member")
)

// ValidRole diz se role é um papel de workspace conhecido.
func ValidRole(role string) bool { return role == RoleAdmin || role == RoleMember }

// SessionAccess é o que uma sessão do painel precisa conferir a cada requisição.
type SessionAccess struct {
	Role                string
	Email               string
	Name                string
	CanCreateWorkspaces bool
	PasswordChangedAt   *time.Time
}

// SessionAccess lê o papel do User no workspace. ErrNotFound quando ele não participa (mais) do
// workspace: é isso que faz a remoção de um membro valer na hora, mesmo com a sessão aberta.
func (s *Store) SessionAccess(ctx context.Context, orgID, userID string) (SessionAccess, error) {
	var a SessionAccess
	err := s.Pool.QueryRow(ctx, `
		SELECT m.role, u.email, u.name, u.can_create_workspaces, u.password_changed_at
		FROM workspace_members m JOIN users u ON u.id = m.user_id
		WHERE m.organization_id = $1 AND m.user_id = $2`, orgID, userID).
		Scan(&a.Role, &a.Email, &a.Name, &a.CanCreateWorkspaces, &a.PasswordChangedAt)
	return a, notFound(err)
}

// Workspace é um workspace visto por um de seus membros.
type Workspace struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	Role      string    `json:"role"`
	Members   int       `json:"members"`
	CreatedAt time.Time `json:"created_at"`
}

// UserWorkspaces lista os workspaces de que o User participa, do mais antigo para o mais novo.
func (s *Store) UserWorkspaces(ctx context.Context, userID string) ([]Workspace, error) {
	rows, err := s.Pool.Query(ctx, `
		SELECT o.id, o.name, m.role, o.created_at,
		       (SELECT count(*) FROM workspace_members x WHERE x.organization_id = o.id)
		FROM workspace_members m JOIN organizations o ON o.id = m.organization_id
		WHERE m.user_id = $1
		ORDER BY m.created_at, o.name`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Workspace{}
	for rows.Next() {
		var w Workspace
		if err := rows.Scan(&w.ID, &w.Name, &w.Role, &w.CreatedAt, &w.Members); err != nil {
			return nil, err
		}
		out = append(out, w)
	}
	return out, rows.Err()
}

// LoginWorkspace escolhe o workspace em que o User entra: o último usado, se ele ainda participa
// dele, ou o mais antigo dos seus. ErrNotFound quando ele não participa de nenhum.
func (s *Store) LoginWorkspace(ctx context.Context, u User) (string, error) {
	var orgID string
	err := s.Pool.QueryRow(ctx, `
		SELECT organization_id FROM workspace_members WHERE user_id = $1
		ORDER BY (organization_id = $2) DESC, created_at LIMIT 1`, u.ID, u.OrganizationID).Scan(&orgID)
	return orgID, notFound(err)
}

// SetLastWorkspace grava o workspace em que o User está, para o próximo login abrir nele.
func (s *Store) SetLastWorkspace(ctx context.Context, userID, orgID string) error {
	_, err := s.Pool.Exec(ctx, `UPDATE users SET organization_id = $2 WHERE id = $1`, userID, orgID)
	return err
}

// CreateWorkspace cria um workspace vazio com o User como administrador.
func (s *Store) CreateWorkspace(ctx context.Context, name, userID string) (Organization, error) {
	var org Organization
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return org, err
	}
	defer tx.Rollback(ctx)
	err = tx.QueryRow(ctx, `INSERT INTO organizations (name) VALUES ($1) RETURNING id, name, created_at`, name).
		Scan(&org.ID, &org.Name, &org.CreatedAt)
	if err != nil {
		return org, err
	}
	if _, err = tx.Exec(ctx,
		`INSERT INTO workspace_members (organization_id, user_id, role) VALUES ($1, $2, $3)`, org.ID, userID, RoleAdmin); err != nil {
		return org, err
	}
	return org, tx.Commit(ctx)
}

func (s *Store) RenameOrganization(ctx context.Context, orgID, name string) (Organization, error) {
	var o Organization
	err := s.Pool.QueryRow(ctx,
		`UPDATE organizations SET name = $2 WHERE id = $1 RETURNING id, name, created_at`, orgID, name).
		Scan(&o.ID, &o.Name, &o.CreatedAt)
	return o, notFound(err)
}

// Member é um User dentro de um workspace.
type Member struct {
	UserID              string    `json:"user_id"`
	Email               string    `json:"email"`
	Name                string    `json:"name"`
	Role                string    `json:"role"`
	CanCreateWorkspaces bool      `json:"can_create_workspaces"`
	JoinedAt            time.Time `json:"joined_at"`
	// CanResetPassword: quem pediu a lista pode gerar um link de senha para este membro.
	CanResetPassword bool `json:"can_reset_password"`
}

// manageableSQL é verdadeiro quando $2 (quem pede) administra TODOS os workspaces de que o User
// u participa. Só assim ele pode trocar a senha de u: do contrário, um administrador de um
// workspace ganharia acesso aos outros workspaces daquela conta.
const manageableSQL = `NOT EXISTS (
	SELECT 1 FROM workspace_members o
	WHERE o.user_id = u.id AND NOT EXISTS (
		SELECT 1 FROM workspace_members a
		WHERE a.organization_id = o.organization_id AND a.user_id = $2 AND a.role = 'admin'))`

// ListMembers lista os membros do workspace; viewerID é quem está pedindo.
func (s *Store) ListMembers(ctx context.Context, orgID, viewerID string) ([]Member, error) {
	rows, err := s.Pool.Query(ctx, `
		SELECT u.id, u.email, u.name, m.role, u.can_create_workspaces, m.created_at, `+manageableSQL+`
		FROM workspace_members m JOIN users u ON u.id = m.user_id
		WHERE m.organization_id = $1
		ORDER BY m.created_at, u.email`, orgID, viewerID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Member{}
	for rows.Next() {
		var m Member
		if err := rows.Scan(&m.UserID, &m.Email, &m.Name, &m.Role, &m.CanCreateWorkspaces, &m.JoinedAt, &m.CanResetPassword); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// CanResetPassword diz se adminID pode gerar um link de senha para userID (ver manageableSQL).
func (s *Store) CanResetPassword(ctx context.Context, userID, adminID string) (bool, error) {
	var ok bool
	err := s.Pool.QueryRow(ctx, `SELECT `+manageableSQL+` FROM users u WHERE u.id = $1`, userID, adminID).Scan(&ok)
	return ok, notFound(err)
}

// lockAdmins trava os administradores do workspace e devolve seus IDs, para que duas mudanças
// simultâneas não deixem o workspace sem administrador.
func lockAdmins(ctx context.Context, tx pgx.Tx, orgID string) (map[string]bool, error) {
	rows, err := tx.Query(ctx,
		`SELECT user_id FROM workspace_members WHERE organization_id = $1 AND role = 'admin' FOR UPDATE`, orgID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	admins := map[string]bool{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		admins[id] = true
	}
	return admins, rows.Err()
}

// SetMemberRole muda o papel de um membro. ErrLastAdmin se ele for o único administrador.
func (s *Store) SetMemberRole(ctx context.Context, orgID, userID, role string) error {
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	admins, err := lockAdmins(ctx, tx, orgID)
	if err != nil {
		return err
	}
	if role != RoleAdmin && admins[userID] && len(admins) == 1 {
		return ErrLastAdmin
	}
	tag, err := tx.Exec(ctx,
		`UPDATE workspace_members SET role = $3 WHERE organization_id = $1 AND user_id = $2`, orgID, userID, role)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return tx.Commit(ctx)
}

// SetCanCreateWorkspaces liga ou desliga a permissão de criar workspaces de um User.
func (s *Store) SetCanCreateWorkspaces(ctx context.Context, userID string, allowed bool) error {
	_, err := s.Pool.Exec(ctx, `UPDATE users SET can_create_workspaces = $2 WHERE id = $1`, userID, allowed)
	return err
}

// RemoveMember tira o User do workspace. A conta continua existindo (o histórico de versões
// aponta para ela), mas os tokens de API que ele criou neste workspace são revogados, senão o
// acesso continuaria por eles. Devolve quantos tokens foram revogados.
func (s *Store) RemoveMember(ctx context.Context, orgID, userID string) (int, error) {
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback(ctx)
	admins, err := lockAdmins(ctx, tx, orgID)
	if err != nil {
		return 0, err
	}
	if admins[userID] && len(admins) == 1 {
		return 0, ErrLastAdmin
	}
	tag, err := tx.Exec(ctx, `DELETE FROM workspace_members WHERE organization_id = $1 AND user_id = $2`, orgID, userID)
	if err != nil {
		return 0, err
	}
	if tag.RowsAffected() == 0 {
		return 0, ErrNotFound
	}
	revoked, err := tx.Exec(ctx,
		`UPDATE api_tokens SET revoked_at = now() WHERE organization_id = $1 AND created_by = $2 AND revoked_at IS NULL`, orgID, userID)
	if err != nil {
		return 0, err
	}
	// O próximo login abre em outro workspace do User, se ele tiver algum.
	if _, err = tx.Exec(ctx, `
		UPDATE users SET organization_id = m.organization_id
		FROM (SELECT organization_id FROM workspace_members WHERE user_id = $2 ORDER BY created_at LIMIT 1) m
		WHERE users.id = $2 AND users.organization_id = $1`, orgID, userID); err != nil {
		return 0, err
	}
	return int(revoked.RowsAffected()), tx.Commit(ctx)
}

// newLinkToken gera o valor de um link de uso único (64 caracteres hex).
func newLinkToken() (string, error) {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return hex.EncodeToString(buf), nil
}

// Invite é um convite pendente para um workspace.
type Invite struct {
	ID             string    `json:"id"`
	OrganizationID string    `json:"organization_id"`
	Email          string    `json:"email"`
	Role           string    `json:"role"`
	InvitedBy      *string   `json:"invited_by,omitempty"`
	ExpiresAt      time.Time `json:"expires_at"`
	CreatedAt      time.Time `json:"created_at"`
}

const inviteCols = `id, organization_id, email, role, invited_by, expires_at, created_at`

func scanInvite(row interface{ Scan(...any) error }) (Invite, error) {
	var i Invite
	err := row.Scan(&i.ID, &i.OrganizationID, &i.Email, &i.Role, &i.InvitedBy, &i.ExpiresAt, &i.CreatedAt)
	return i, err
}

// CreateInvite cria o convite e devolve o valor do link, que não pode ser lido depois. Um convite
// pendente para o mesmo e-mail é substituído (o link antigo deixa de valer).
func (s *Store) CreateInvite(ctx context.Context, orgID, email, role, invitedBy string, ttl time.Duration) (Invite, string, error) {
	token, err := newLinkToken()
	if err != nil {
		return Invite{}, "", err
	}
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return Invite{}, "", err
	}
	defer tx.Rollback(ctx)
	var member bool
	err = tx.QueryRow(ctx, `
		SELECT EXISTS (SELECT 1 FROM workspace_members m JOIN users u ON u.id = m.user_id
		               WHERE m.organization_id = $1 AND lower(u.email) = lower($2))`, orgID, email).Scan(&member)
	if err != nil {
		return Invite{}, "", err
	}
	if member {
		return Invite{}, "", ErrAlreadyMember
	}
	if _, err = tx.Exec(ctx, `
		UPDATE workspace_invites SET revoked_at = now()
		WHERE organization_id = $1 AND lower(email) = lower($2) AND accepted_at IS NULL AND revoked_at IS NULL`, orgID, email); err != nil {
		return Invite{}, "", err
	}
	inv, err := scanInvite(tx.QueryRow(ctx, `
		INSERT INTO workspace_invites (organization_id, email, role, token_hash, invited_by, expires_at)
		VALUES ($1, $2, $3, $4, $5, $6) RETURNING `+inviteCols,
		orgID, email, role, HashAPIToken(token), invitedBy, time.Now().Add(ttl)))
	if err != nil {
		return Invite{}, "", err
	}
	return inv, token, tx.Commit(ctx)
}

// ListInvites lista os convites pendentes do workspace (os vencidos também, para o admin ver).
func (s *Store) ListInvites(ctx context.Context, orgID string) ([]Invite, error) {
	rows, err := s.Pool.Query(ctx, `
		SELECT `+inviteCols+` FROM workspace_invites
		WHERE organization_id = $1 AND accepted_at IS NULL AND revoked_at IS NULL
		ORDER BY created_at DESC`, orgID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Invite{}
	for rows.Next() {
		i, err := scanInvite(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, i)
	}
	return out, rows.Err()
}

func (s *Store) RevokeInvite(ctx context.Context, orgID, id string) error {
	tag, err := s.Pool.Exec(ctx, `
		UPDATE workspace_invites SET revoked_at = now()
		WHERE organization_id = $1 AND id = $2 AND accepted_at IS NULL AND revoked_at IS NULL`, orgID, id)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// InviteByToken devolve o convite que ainda vale (não aceito, não revogado, não vencido).
func (s *Store) InviteByToken(ctx context.Context, token string) (Invite, error) {
	inv, err := scanInvite(s.Pool.QueryRow(ctx, `
		SELECT `+inviteCols+` FROM workspace_invites
		WHERE token_hash = $1 AND accepted_at IS NULL AND revoked_at IS NULL AND expires_at > now()`, HashAPIToken(token)))
	return inv, notFound(err)
}

// claimInvite marca o convite como aceito; ErrNotFound se outro pedido já o usou.
func claimInvite(ctx context.Context, tx pgx.Tx, inviteID string) error {
	tag, err := tx.Exec(ctx, `
		UPDATE workspace_invites SET accepted_at = now()
		WHERE id = $1 AND accepted_at IS NULL AND revoked_at IS NULL AND expires_at > now()`, inviteID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// AcceptInviteNewUser cria a conta do convidado e o coloca no workspace do convite.
func (s *Store) AcceptInviteNewUser(ctx context.Context, inv Invite, name, passwordHash string) (User, error) {
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return User{}, err
	}
	defer tx.Rollback(ctx)
	if err := claimInvite(ctx, tx, inv.ID); err != nil {
		return User{}, err
	}
	u, err := scanUser(tx.QueryRow(ctx, `
		INSERT INTO users (organization_id, email, name, password_hash) VALUES ($1, $2, $3, $4)
		RETURNING `+userCols, inv.OrganizationID, inv.Email, name, passwordHash))
	if err != nil {
		return User{}, err
	}
	if _, err = tx.Exec(ctx,
		`INSERT INTO workspace_members (organization_id, user_id, role) VALUES ($1, $2, $3)`, inv.OrganizationID, u.ID, inv.Role); err != nil {
		return User{}, err
	}
	return u, tx.Commit(ctx)
}

// AcceptInviteExisting coloca uma conta que já existe no workspace do convite.
func (s *Store) AcceptInviteExisting(ctx context.Context, inv Invite, userID string) error {
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if err := claimInvite(ctx, tx, inv.ID); err != nil {
		return err
	}
	if _, err = tx.Exec(ctx, `
		INSERT INTO workspace_members (organization_id, user_id, role) VALUES ($1, $2, $3)
		ON CONFLICT DO NOTHING`, inv.OrganizationID, userID, inv.Role); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// SetPassword grava a senha nova. As sessões abertas antes de changedAt deixam de valer.
func (s *Store) SetPassword(ctx context.Context, userID, passwordHash string, changedAt time.Time) error {
	_, err := s.Pool.Exec(ctx,
		`UPDATE users SET password_hash = $2, password_changed_at = $3 WHERE id = $1`, userID, passwordHash, changedAt)
	return err
}

func (s *Store) SetUserName(ctx context.Context, userID, name string) error {
	_, err := s.Pool.Exec(ctx, `UPDATE users SET name = $2 WHERE id = $1`, userID, name)
	return err
}

// CreatePasswordLink gera um link de uso único para o User definir uma senha nova. Os links
// anteriores dele que ainda não foram usados deixam de valer.
func (s *Store) CreatePasswordLink(ctx context.Context, userID, createdBy string, ttl time.Duration) (string, time.Time, error) {
	token, err := newLinkToken()
	if err != nil {
		return "", time.Time{}, err
	}
	expires := time.Now().Add(ttl)
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return "", time.Time{}, err
	}
	defer tx.Rollback(ctx)
	if _, err = tx.Exec(ctx, `DELETE FROM password_links WHERE user_id = $1 AND used_at IS NULL`, userID); err != nil {
		return "", time.Time{}, err
	}
	if _, err = tx.Exec(ctx, `
		INSERT INTO password_links (user_id, token_hash, created_by, expires_at) VALUES ($1, $2, $3, $4)`,
		userID, HashAPIToken(token), createdBy, expires); err != nil {
		return "", time.Time{}, err
	}
	return token, expires, tx.Commit(ctx)
}

// PasswordLinkUser devolve o User de um link de senha que ainda vale.
func (s *Store) PasswordLinkUser(ctx context.Context, token string) (User, error) {
	var userID string
	err := s.Pool.QueryRow(ctx, `
		SELECT user_id FROM password_links
		WHERE token_hash = $1 AND used_at IS NULL AND expires_at > now()`, HashAPIToken(token)).Scan(&userID)
	if err != nil {
		return User{}, notFound(err)
	}
	return s.UserByID(ctx, userID)
}

// UsePasswordLink consome o link e grava a senha nova. ErrNotFound se o link não vale mais.
func (s *Store) UsePasswordLink(ctx context.Context, token, passwordHash string, changedAt time.Time) (User, error) {
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return User{}, err
	}
	defer tx.Rollback(ctx)
	var userID string
	err = tx.QueryRow(ctx, `
		UPDATE password_links SET used_at = now()
		WHERE token_hash = $1 AND used_at IS NULL AND expires_at > now()
		RETURNING user_id`, HashAPIToken(token)).Scan(&userID)
	if err != nil {
		return User{}, notFound(err)
	}
	u, err := scanUser(tx.QueryRow(ctx, `
		UPDATE users SET password_hash = $2, password_changed_at = $3 WHERE id = $1
		RETURNING `+userCols, userID, passwordHash, changedAt))
	if err != nil {
		return User{}, err
	}
	return u, tx.Commit(ctx)
}
