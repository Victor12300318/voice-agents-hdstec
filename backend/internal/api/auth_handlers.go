package api

import (
	"errors"
	"net/http"
	"strings"
	"time"

	"voiceagent/internal/auth"
	"voiceagent/internal/store"
)

const minPasswordLen = 8

// startSession abre uma sessão do User no workspace orgID e grava o cookie.
func (s *Server) startSession(w http.ResponseWriter, r *http.Request, u store.User, orgID string) bool {
	token, err := s.Sessions.Create(r.Context(), auth.Session{UserID: u.ID, OrganizationID: orgID, Email: u.Email})
	if err != nil {
		s.internalError(w, r, err)
		return false
	}
	http.SetCookie(w, &http.Cookie{
		Name: auth.CookieName, Value: token, Path: "/", HttpOnly: true,
		Secure: s.CookieSecure, SameSite: http.SameSiteLaxMode, MaxAge: 7 * 24 * 3600,
	})
	if orgID != u.OrganizationID {
		if err := s.Store.SetLastWorkspace(r.Context(), u.ID, orgID); err != nil {
			s.Log.Warn("set_last_workspace_failed", "user_id", u.ID, "error", err)
		}
	}
	return true
}

// loginUser abre a sessão no último workspace usado pelo User, ou responde 403 quando ele não
// participa de nenhum.
func (s *Server) loginUser(w http.ResponseWriter, r *http.Request, u store.User) {
	orgID, err := s.Store.LoginWorkspace(r.Context(), u)
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusForbidden, "sua conta não participa de nenhum workspace. Peça um convite a um administrador.")
		return
	}
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	if !s.startSession(w, r, u, orgID) {
		return
	}
	s.Log.Info("login", "user_id", u.ID, "organization_id", orgID)
	writeJSON(w, http.StatusOK, map[string]string{"user_id": u.ID, "organization_id": orgID, "email": u.Email})
}

func (s *Server) login(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Email    string `json:"email"`
		Password string `json:"password"`
	}
	if !decode(w, r, &req) {
		return
	}
	req.Email = strings.TrimSpace(req.Email)
	if req.Email == "" || req.Password == "" {
		writeError(w, http.StatusBadRequest, "e-mail e senha são obrigatórios")
		return
	}
	u, err := s.Store.UserByEmail(r.Context(), req.Email)
	if errors.Is(err, store.ErrNotFound) || (err == nil && !auth.CheckPassword(u.PasswordHash, req.Password)) {
		s.Log.Warn("login_failed", "email", req.Email)
		writeError(w, http.StatusUnauthorized, "e-mail ou senha inválidos")
		return
	}
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	s.loginUser(w, r, u)
}

func (s *Server) logout(w http.ResponseWriter, r *http.Request) {
	if c, err := r.Cookie(auth.CookieName); err == nil {
		s.Sessions.Delete(r.Context(), c.Value)
	}
	http.SetCookie(w, &http.Cookie{Name: auth.CookieName, Value: "", Path: "/", MaxAge: -1, HttpOnly: true})
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) me(w http.ResponseWriter, r *http.Request) {
	sess := auth.FromContext(r.Context())
	org, err := s.Store.Organization(r.Context(), sess.OrganizationID)
	if err != nil {
		s.notFoundOr(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"user_id": sess.UserID, "email": sess.Email, "name": sess.Name, "role": sess.Role,
		"can_create_workspaces": sess.CanCreateWorkspaces, "organization": org,
	})
}

func (s *Server) updateProfile(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name string `json:"name"`
	}
	if !decode(w, r, &req) {
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	if len(req.Name) > 80 {
		writeError(w, http.StatusBadRequest, "o nome pode ter até 80 caracteres")
		return
	}
	sess := auth.FromContext(r.Context())
	if err := s.Store.SetUserName(r.Context(), sess.UserID, req.Name); err != nil {
		s.internalError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"name": req.Name})
}

// changePassword troca a senha de quem está logado. As outras sessões da conta caem; esta é
// substituída por uma nova.
func (s *Server) changePassword(w http.ResponseWriter, r *http.Request) {
	var req struct {
		CurrentPassword string `json:"current_password"`
		NewPassword     string `json:"new_password"`
	}
	if !decode(w, r, &req) {
		return
	}
	if len(req.NewPassword) < minPasswordLen {
		writeError(w, http.StatusBadRequest, "a senha nova precisa ter pelo menos 8 caracteres")
		return
	}
	sess := auth.FromContext(r.Context())
	u, err := s.Store.UserByID(r.Context(), sess.UserID)
	if err != nil {
		s.notFoundOr(w, r, err)
		return
	}
	if !auth.CheckPassword(u.PasswordHash, req.CurrentPassword) {
		writeError(w, http.StatusForbidden, "a senha atual não confere")
		return
	}
	hash, err := auth.HashPassword(req.NewPassword)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	if err := s.Store.SetPassword(r.Context(), u.ID, hash, time.Now()); err != nil {
		s.internalError(w, r, err)
		return
	}
	if c, err := r.Cookie(auth.CookieName); err == nil {
		s.Sessions.Delete(r.Context(), c.Value)
	}
	if !s.startSession(w, r, u, sess.OrganizationID) {
		return
	}
	s.Log.Info("password_changed", "user_id", u.ID)
	w.WriteHeader(http.StatusNoContent)
}
