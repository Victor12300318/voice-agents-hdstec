package api

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"voiceagent/internal/auth"
	"voiceagent/internal/store"
)

// apiAuth é como a requisição foi autenticada.
type apiAuth struct {
	sess     auth.Session
	viaToken bool
	readOnly bool
}

type apiAuthKey struct{}

func contextWithAuth(r *http.Request, a apiAuth) context.Context {
	return context.WithValue(r.Context(), apiAuthKey{}, a)
}

// lookupToken resolve um token de API; trocável nos testes.
func (s *Server) lookupToken(ctx context.Context, value string) (store.APIToken, error) {
	if s.TokenLookup != nil {
		return s.TokenLookup(ctx, value)
	}
	return s.Store.APITokenByValue(ctx, value)
}

// authenticate aceita o cookie de sessão do painel ou "Authorization: Bearer <token de API>".
// O token nunca é lido da query string, para não ficar em logs e históricos.
func (s *Server) authenticate(r *http.Request) (apiAuth, bool) {
	if a, ok := r.Context().Value(apiAuthKey{}).(apiAuth); ok {
		return a, true // chamada interna do MCP, já autenticada
	}
	if h := r.Header.Get("Authorization"); h != "" {
		value, ok := strings.CutPrefix(h, "Bearer ")
		value = strings.TrimSpace(value)
		if !ok || !strings.HasPrefix(value, store.APITokenPrefix) {
			return apiAuth{}, false
		}
		t, err := s.lookupToken(r.Context(), value)
		if err != nil {
			return apiAuth{}, false
		}
		userID := ""
		if t.CreatedBy != nil {
			userID = *t.CreatedBy
		}
		return apiAuth{
			sess:     auth.Session{UserID: userID, OrganizationID: t.OrganizationID, Email: "token:" + t.Name},
			viaToken: true,
			readOnly: t.Scope != store.APITokenScopeReadWrite,
		}, true
	}
	if s.Sessions == nil {
		return apiAuth{}, false
	}
	c, err := r.Cookie(auth.CookieName)
	if err != nil {
		return apiAuth{}, false
	}
	sess, err := s.Sessions.Get(r.Context(), c.Value)
	if err != nil {
		return apiAuth{}, false
	}
	// O papel vem do banco a cada requisição: quem foi removido do workspace, ou trocou de senha
	// depois de abrir esta sessão, deixa de entrar na hora.
	acc, err := s.Store.SessionAccess(r.Context(), sess.OrganizationID, sess.UserID)
	if err != nil {
		if !errors.Is(err, store.ErrNotFound) {
			s.Log.Error("session_access_failed", "error", err)
		}
		return apiAuth{}, false
	}
	if !sess.ValidAfter(acc.PasswordChangedAt) {
		return apiAuth{}, false
	}
	sess.Role, sess.Email, sess.Name, sess.CanCreateWorkspaces = acc.Role, acc.Email, acc.Name, acc.CanCreateWorkspaces
	return apiAuth{sess: sess}, true
}

// requireAuth protege as rotas da API: cookie do painel ou token de API. Token só de leitura
// não passa de GET.
func (s *Server) requireAuth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		a, ok := s.authenticate(r)
		if !ok {
			writeError(w, http.StatusUnauthorized, "não autenticado")
			return
		}
		if a.readOnly && r.Method != http.MethodGet {
			writeError(w, http.StatusForbidden, "este token é somente leitura")
			return
		}
		next.ServeHTTP(w, r.WithContext(auth.WithSession(r.Context(), a.sess)))
	})
}

// requirePanel deixa entrar só a sessão do painel (login), nunca um token de API.
func (s *Server) requirePanel(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		a, ok := s.authenticate(r)
		if !ok || a.viaToken {
			writeError(w, http.StatusUnauthorized, "esta operação só pode ser feita pelo painel, com login")
			return
		}
		next.ServeHTTP(w, r.WithContext(auth.WithSession(r.Context(), a.sess)))
	})
}

// requireAdmin protege a gestão do workspace (membros, tokens de API, segredos, integrações): só
// a sessão do painel de um administrador entra. Um token de API nunca passa, para que um token
// vazado não consiga criar outros acessos.
func (s *Server) requireAdmin(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		a, ok := s.authenticate(r)
		if !ok || a.viaToken {
			writeError(w, http.StatusUnauthorized, "esta operação só pode ser feita pelo painel, com login")
			return
		}
		if a.sess.Role != store.RoleAdmin {
			writeError(w, http.StatusForbidden, "só administradores do workspace podem fazer isso")
			return
		}
		next.ServeHTTP(w, r.WithContext(auth.WithSession(r.Context(), a.sess)))
	})
}

func (s *Server) listAPITokens(w http.ResponseWriter, r *http.Request) {
	sess := auth.FromContext(r.Context())
	tokens, err := s.Store.ListAPITokens(r.Context(), sess.OrganizationID)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, tokens)
}

func (s *Server) createAPIToken(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name          string `json:"name"`
		Scope         string `json:"scope"`
		ExpiresInDays int    `json:"expires_in_days"`
	}
	if !decode(w, r, &req) {
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	if req.Name == "" || len(req.Name) > 80 {
		writeError(w, http.StatusBadRequest, "dê um nome ao token (até 80 caracteres)")
		return
	}
	if req.Scope == "" {
		req.Scope = store.APITokenScopeReadWrite
	}
	if req.Scope != store.APITokenScopeRead && req.Scope != store.APITokenScopeReadWrite {
		writeError(w, http.StatusBadRequest, "permissão inválida: use read ou read_write")
		return
	}
	if req.ExpiresInDays < 0 || req.ExpiresInDays > 3650 {
		writeError(w, http.StatusBadRequest, "validade inválida")
		return
	}
	var expiresAt *time.Time
	if req.ExpiresInDays > 0 {
		t := time.Now().Add(time.Duration(req.ExpiresInDays) * 24 * time.Hour)
		expiresAt = &t
	}
	sess := auth.FromContext(r.Context())
	tok, value, err := s.Store.CreateAPIToken(r.Context(), sess.OrganizationID, sess.UserID, req.Name, req.Scope, expiresAt)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	s.Log.Info("api_token_created", "token_id", tok.ID, "organization_id", sess.OrganizationID, "scope", tok.Scope)
	writeJSON(w, http.StatusCreated, map[string]any{"token": value, "api_token": tok})
}

func (s *Server) revokeAPIToken(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !isUUID(id) {
		writeError(w, http.StatusNotFound, "não encontrado")
		return
	}
	sess := auth.FromContext(r.Context())
	if err := s.Store.RevokeAPIToken(r.Context(), sess.OrganizationID, id); err != nil {
		s.notFoundOr(w, r, err)
		return
	}
	s.Log.Info("api_token_revoked", "token_id", id, "organization_id", sess.OrganizationID)
	w.WriteHeader(http.StatusNoContent)
}
