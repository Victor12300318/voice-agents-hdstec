package api

import (
	"errors"
	"net/http"
	"net/mail"
	"strings"
	"time"

	"voiceagent/internal/auth"
	"voiceagent/internal/store"
)

const (
	inviteTTL       = 7 * 24 * time.Hour
	passwordLinkTTL = 24 * time.Hour
)

// cleanWorkspaceName valida o nome de um workspace; "" quando não serve.
func cleanWorkspaceName(name string) string {
	name = strings.TrimSpace(name)
	if name == "" || len(name) > 80 {
		return ""
	}
	return name
}

func (s *Server) listWorkspaces(w http.ResponseWriter, r *http.Request) {
	sess := auth.FromContext(r.Context())
	list, err := s.Store.UserWorkspaces(r.Context(), sess.UserID)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"workspaces": list, "current": map[string]string{"organization_id": sess.OrganizationID},
		"can_create": sess.CanCreateWorkspaces,
	})
}

// moveSession passa a sessão atual para outro workspace do User.
func (s *Server) moveSession(r *http.Request, sess auth.Session, orgID string) error {
	c, err := r.Cookie(auth.CookieName)
	if err != nil {
		return err
	}
	sess.OrganizationID = orgID
	if err := s.Sessions.Update(r.Context(), c.Value, sess); err != nil {
		return err
	}
	return s.Store.SetLastWorkspace(r.Context(), sess.UserID, orgID)
}

// createWorkspace cria um workspace vazio e já entra nele. Um workspace novo usa as chaves de voz
// da plataforma, então só cria quem tem a permissão.
func (s *Server) createWorkspace(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name string `json:"name"`
	}
	if !decode(w, r, &req) {
		return
	}
	sess := auth.FromContext(r.Context())
	if !sess.CanCreateWorkspaces {
		writeError(w, http.StatusForbidden, "sua conta não tem permissão para criar workspaces")
		return
	}
	name := cleanWorkspaceName(req.Name)
	if name == "" {
		writeError(w, http.StatusBadRequest, "dê um nome ao workspace (até 80 caracteres)")
		return
	}
	org, err := s.Store.CreateWorkspace(r.Context(), name, sess.UserID)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	if err := s.moveSession(r, sess, org.ID); err != nil {
		s.internalError(w, r, err)
		return
	}
	s.Log.Info("workspace_created", "organization_id", org.ID, "user_id", sess.UserID)
	writeJSON(w, http.StatusCreated, map[string]any{"organization": org})
}

func (s *Server) switchWorkspace(w http.ResponseWriter, r *http.Request) {
	var req struct {
		OrganizationID string `json:"organization_id"`
	}
	if !decode(w, r, &req) {
		return
	}
	sess := auth.FromContext(r.Context())
	if !isUUID(req.OrganizationID) {
		writeError(w, http.StatusNotFound, "workspace não encontrado")
		return
	}
	// Só entra em workspace de que participa.
	if _, err := s.Store.SessionAccess(r.Context(), req.OrganizationID, sess.UserID); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "workspace não encontrado")
			return
		}
		s.internalError(w, r, err)
		return
	}
	org, err := s.Store.Organization(r.Context(), req.OrganizationID)
	if err != nil {
		s.notFoundOr(w, r, err)
		return
	}
	if err := s.moveSession(r, sess, org.ID); err != nil {
		s.internalError(w, r, err)
		return
	}
	s.Log.Info("workspace_switched", "organization_id", org.ID, "user_id", sess.UserID)
	writeJSON(w, http.StatusOK, map[string]any{"organization": org})
}

func (s *Server) renameWorkspace(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name string `json:"name"`
	}
	if !decode(w, r, &req) {
		return
	}
	name := cleanWorkspaceName(req.Name)
	if name == "" {
		writeError(w, http.StatusBadRequest, "dê um nome ao workspace (até 80 caracteres)")
		return
	}
	sess := auth.FromContext(r.Context())
	org, err := s.Store.RenameOrganization(r.Context(), sess.OrganizationID, name)
	if err != nil {
		s.notFoundOr(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"organization": org})
}

// listMembers: todo membro vê quem participa do workspace; convites pendentes, só administradores.
func (s *Server) listMembers(w http.ResponseWriter, r *http.Request) {
	sess := auth.FromContext(r.Context())
	members, err := s.Store.ListMembers(r.Context(), sess.OrganizationID, sess.UserID)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	invites := []store.Invite{}
	if sess.Role == store.RoleAdmin {
		if invites, err = s.Store.ListInvites(r.Context(), sess.OrganizationID); err != nil {
			s.internalError(w, r, err)
			return
		}
	} else {
		for i := range members {
			members[i].CanResetPassword = false
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"members": members, "invites": invites})
}

func (s *Server) updateMember(w http.ResponseWriter, r *http.Request) {
	userID := r.PathValue("user_id")
	if !isUUID(userID) {
		writeError(w, http.StatusNotFound, "não encontrado")
		return
	}
	var req struct {
		Role                string `json:"role"`
		CanCreateWorkspaces *bool  `json:"can_create_workspaces"`
	}
	if !decode(w, r, &req) {
		return
	}
	sess := auth.FromContext(r.Context())
	if _, err := s.Store.SessionAccess(r.Context(), sess.OrganizationID, userID); err != nil {
		s.notFoundOr(w, r, err)
		return
	}
	if req.Role != "" {
		if !store.ValidRole(req.Role) {
			writeError(w, http.StatusBadRequest, "papel inválido: use admin ou member")
			return
		}
		err := s.Store.SetMemberRole(r.Context(), sess.OrganizationID, userID, req.Role)
		if errors.Is(err, store.ErrLastAdmin) {
			writeError(w, http.StatusConflict, "o workspace precisa de pelo menos um administrador")
			return
		}
		if err != nil {
			s.notFoundOr(w, r, err)
			return
		}
		s.Log.Info("member_role_changed", "organization_id", sess.OrganizationID, "user_id", userID, "role", req.Role, "by", sess.UserID)
	}
	if req.CanCreateWorkspaces != nil {
		// Só quem pode criar workspaces concede (ou tira) essa permissão, e nunca a própria.
		if !sess.CanCreateWorkspaces || userID == sess.UserID {
			writeError(w, http.StatusForbidden, "você não pode mudar essa permissão")
			return
		}
		if err := s.Store.SetCanCreateWorkspaces(r.Context(), userID, *req.CanCreateWorkspaces); err != nil {
			s.internalError(w, r, err)
			return
		}
		s.Log.Info("member_can_create_workspaces", "user_id", userID, "allowed", *req.CanCreateWorkspaces, "by", sess.UserID)
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) removeMember(w http.ResponseWriter, r *http.Request) {
	userID := r.PathValue("user_id")
	if !isUUID(userID) {
		writeError(w, http.StatusNotFound, "não encontrado")
		return
	}
	sess := auth.FromContext(r.Context())
	if userID == sess.UserID {
		writeError(w, http.StatusBadRequest, "você não pode remover a si mesmo; peça a outro administrador")
		return
	}
	revoked, err := s.Store.RemoveMember(r.Context(), sess.OrganizationID, userID)
	if errors.Is(err, store.ErrLastAdmin) {
		writeError(w, http.StatusConflict, "o workspace precisa de pelo menos um administrador")
		return
	}
	if err != nil {
		s.notFoundOr(w, r, err)
		return
	}
	s.Log.Info("member_removed", "organization_id", sess.OrganizationID, "user_id", userID, "tokens_revoked", revoked, "by", sess.UserID)
	writeJSON(w, http.StatusOK, map[string]int{"tokens_revoked": revoked})
}

// memberPasswordLink gera um link de uso único para o membro definir uma senha nova. Só vale
// quando quem pede administra todos os workspaces daquela conta (ver store.CanResetPassword).
func (s *Server) memberPasswordLink(w http.ResponseWriter, r *http.Request) {
	userID := r.PathValue("user_id")
	if !isUUID(userID) {
		writeError(w, http.StatusNotFound, "não encontrado")
		return
	}
	sess := auth.FromContext(r.Context())
	if userID == sess.UserID {
		writeError(w, http.StatusBadRequest, "para trocar a sua senha, use Minha conta")
		return
	}
	if _, err := s.Store.SessionAccess(r.Context(), sess.OrganizationID, userID); err != nil {
		s.notFoundOr(w, r, err)
		return
	}
	ok, err := s.Store.CanResetPassword(r.Context(), userID, sess.UserID)
	if err != nil {
		s.notFoundOr(w, r, err)
		return
	}
	if !ok {
		writeError(w, http.StatusForbidden, "esta conta também participa de workspaces que você não administra; a própria pessoa precisa trocar a senha em Minha conta")
		return
	}
	token, expires, err := s.Store.CreatePasswordLink(r.Context(), userID, sess.UserID, passwordLinkTTL)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	s.Log.Info("password_link_created", "user_id", userID, "by", sess.UserID)
	writeJSON(w, http.StatusCreated, map[string]any{"link_token": token, "expires_at": expires})
}

func (s *Server) createInvite(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Email string `json:"email"`
		Role  string `json:"role"`
	}
	if !decode(w, r, &req) {
		return
	}
	req.Email = strings.ToLower(strings.TrimSpace(req.Email))
	if addr, err := mail.ParseAddress(req.Email); err != nil || addr.Address != req.Email || len(req.Email) > 254 {
		writeError(w, http.StatusBadRequest, "e-mail inválido")
		return
	}
	if req.Role == "" {
		req.Role = store.RoleMember
	}
	if !store.ValidRole(req.Role) {
		writeError(w, http.StatusBadRequest, "papel inválido: use admin ou member")
		return
	}
	sess := auth.FromContext(r.Context())
	inv, token, err := s.Store.CreateInvite(r.Context(), sess.OrganizationID, req.Email, req.Role, sess.UserID, inviteTTL)
	if errors.Is(err, store.ErrAlreadyMember) {
		writeError(w, http.StatusConflict, "esta pessoa já participa do workspace")
		return
	}
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	s.Log.Info("invite_created", "invite_id", inv.ID, "organization_id", sess.OrganizationID, "role", inv.Role, "by", sess.UserID)
	writeJSON(w, http.StatusCreated, map[string]any{"invite": inv, "link_token": token})
}

func (s *Server) revokeInvite(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !isUUID(id) {
		writeError(w, http.StatusNotFound, "não encontrado")
		return
	}
	sess := auth.FromContext(r.Context())
	if err := s.Store.RevokeInvite(r.Context(), sess.OrganizationID, id); err != nil {
		s.notFoundOr(w, r, err)
		return
	}
	s.Log.Info("invite_revoked", "invite_id", id, "organization_id", sess.OrganizationID, "by", sess.UserID)
	w.WriteHeader(http.StatusNoContent)
}

const invalidInviteMsg = "este convite não vale mais: expirou, foi cancelado ou já foi usado. Peça outro a um administrador."

// lookupInvite mostra a quem abriu o link para qual workspace e e-mail é o convite. O valor do
// link vem no corpo, nunca na URL, para não ficar nos logs de acesso.
func (s *Server) lookupInvite(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Token string `json:"token"`
	}
	if !decode(w, r, &req) {
		return
	}
	inv, err := s.Store.InviteByToken(r.Context(), strings.TrimSpace(req.Token))
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, invalidInviteMsg)
		return
	}
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	org, err := s.Store.Organization(r.Context(), inv.OrganizationID)
	if err != nil {
		s.notFoundOr(w, r, err)
		return
	}
	_, err = s.Store.UserByEmail(r.Context(), inv.Email)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		s.internalError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"workspace_name": org.Name, "email": inv.Email, "role": inv.Role,
		"account_exists": err == nil, "expires_at": inv.ExpiresAt,
	})
}

// acceptInvite: quem ainda não tem conta cria a senha aqui; quem já tem confirma a senha da
// conta. O convite nunca troca a senha de uma conta existente.
func (s *Server) acceptInvite(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Token    string `json:"token"`
		Name     string `json:"name"`
		Password string `json:"password"`
	}
	if !decode(w, r, &req) {
		return
	}
	inv, err := s.Store.InviteByToken(r.Context(), strings.TrimSpace(req.Token))
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, invalidInviteMsg)
		return
	}
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	u, err := s.Store.UserByEmail(r.Context(), inv.Email)
	switch {
	case err == nil:
		if !auth.CheckPassword(u.PasswordHash, req.Password) {
			s.Log.Warn("invite_accept_wrong_password", "invite_id", inv.ID)
			writeError(w, http.StatusUnauthorized, "senha incorreta para "+inv.Email)
			return
		}
		err = s.Store.AcceptInviteExisting(r.Context(), inv, u.ID)
	case errors.Is(err, store.ErrNotFound):
		name := strings.TrimSpace(req.Name)
		if len(name) > 80 {
			writeError(w, http.StatusBadRequest, "o nome pode ter até 80 caracteres")
			return
		}
		if len(req.Password) < minPasswordLen {
			writeError(w, http.StatusBadRequest, "a senha precisa ter pelo menos 8 caracteres")
			return
		}
		var hash string
		if hash, err = auth.HashPassword(req.Password); err != nil {
			s.internalError(w, r, err)
			return
		}
		u, err = s.Store.AcceptInviteNewUser(r.Context(), inv, name, hash)
	}
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, invalidInviteMsg)
		return
	}
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	if !s.startSession(w, r, u, inv.OrganizationID) {
		return
	}
	s.Log.Info("invite_accepted", "invite_id", inv.ID, "organization_id", inv.OrganizationID, "user_id", u.ID)
	writeJSON(w, http.StatusOK, map[string]string{"user_id": u.ID, "organization_id": inv.OrganizationID, "email": u.Email})
}

const invalidPasswordLinkMsg = "este link não vale mais: expirou ou já foi usado. Peça outro a um administrador."

func (s *Server) lookupPasswordLink(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Token string `json:"token"`
	}
	if !decode(w, r, &req) {
		return
	}
	u, err := s.Store.PasswordLinkUser(r.Context(), strings.TrimSpace(req.Token))
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, invalidPasswordLinkMsg)
		return
	}
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"email": u.Email})
}

// usePasswordLink grava a senha nova, derruba as sessões antigas da conta e já faz o login.
func (s *Server) usePasswordLink(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Token    string `json:"token"`
		Password string `json:"password"`
	}
	if !decode(w, r, &req) {
		return
	}
	if len(req.Password) < minPasswordLen {
		writeError(w, http.StatusBadRequest, "a senha precisa ter pelo menos 8 caracteres")
		return
	}
	hash, err := auth.HashPassword(req.Password)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	u, err := s.Store.UsePasswordLink(r.Context(), strings.TrimSpace(req.Token), hash, time.Now())
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, invalidPasswordLinkMsg)
		return
	}
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	s.Log.Info("password_link_used", "user_id", u.ID)
	s.loginUser(w, r, u)
}
