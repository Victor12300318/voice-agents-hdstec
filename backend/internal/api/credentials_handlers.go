package api

import (
	"context"
	"errors"
	"net/http"
	"regexp"
	"strings"

	"voiceagent/internal/auth"
	"voiceagent/internal/ids"
	"voiceagent/internal/store"
	"voiceagent/internal/tools"
)

// Segredos do workspace e conexões de autenticação. As ferramentas guardam só a referência; o
// valor é escrito aqui pelo painel e nenhuma rota o devolve.

var (
	secretNameRe = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_.-]{0,63}$`)
	headerNameRe = regexp.MustCompile(`^[A-Za-z0-9!#$%&'*+.^_|~-]{1,128}$`)
)

// credentialUsage diz quais ferramentas usam cada segredo (por id e por nome) e cada conexão.
type credentialUsage struct {
	secretByID, secretByName, conn map[string][]string
}

func (s *Server) credentialUsage(ctx context.Context, orgID string) (credentialUsage, error) {
	u := credentialUsage{map[string][]string{}, map[string][]string{}, map[string][]string{}}
	list, err := s.Store.ListTools(ctx, orgID)
	if err != nil {
		return u, err
	}
	for _, t := range list {
		headerIDs, names := tools.SecretRefs(t.Tool)
		for _, id := range headerIDs {
			u.secretByID[id] = appendUnique(u.secretByID[id], t.Name)
		}
		for _, n := range names {
			n = strings.ToLower(n)
			u.secretByName[n] = appendUnique(u.secretByName[n], t.Name)
		}
		if id := tools.ToolAuthConnectionID(t.Tool); id != "" {
			u.conn[id] = appendUnique(u.conn[id], t.Name)
		}
	}
	return u, nil
}

func appendUnique(list []string, v string) []string {
	for _, x := range list {
		if x == v {
			return list
		}
	}
	return append(list, v)
}

func (u credentialUsage) ofSecret(sec store.WorkspaceSecret) []string {
	out := append([]string{}, u.secretByID[sec.ID]...)
	for _, n := range u.secretByName[strings.ToLower(sec.Name)] {
		out = appendUnique(out, n)
	}
	return out
}

type secretView struct {
	store.WorkspaceSecret
	UsedBy []string `json:"used_by"` // nomes das ferramentas que usam o segredo
}

type authConnView struct {
	store.AuthConnection
	UsedBy []string `json:"used_by"`
}

func (s *Server) listSecrets(w http.ResponseWriter, r *http.Request) {
	orgID := auth.FromContext(r.Context()).OrganizationID
	list, err := s.Store.ListSecrets(r.Context(), orgID)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	usage, err := s.credentialUsage(r.Context(), orgID)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	out := make([]secretView, 0, len(list))
	for _, sec := range list {
		out = append(out, secretView{sec, usage.ofSecret(sec)})
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) createSecret(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name  string `json:"name"`
		Value string `json:"value"`
	}
	if !decode(w, r, &req) {
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	if !secretNameRe.MatchString(req.Name) {
		writeError(w, http.StatusUnprocessableEntity, "nome inválido: use letras, números, _ . ou -, começando por letra (máx. 64)")
		return
	}
	if req.Value == "" {
		writeError(w, http.StatusUnprocessableEntity, "informe o valor do segredo")
		return
	}
	orgID := auth.FromContext(r.Context()).OrganizationID
	sec, err := s.Store.CreateSecret(r.Context(), orgID, req.Name, req.Value)
	if errors.Is(err, store.ErrDuplicateName) {
		writeError(w, http.StatusConflict, "já existe um segredo com esse nome")
		return
	}
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, secretView{sec, []string{}})
}

func (s *Server) updateSecret(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !isUUID(id) {
		writeError(w, http.StatusNotFound, "não encontrado")
		return
	}
	var req struct {
		Value string `json:"value"`
	}
	if !decode(w, r, &req) {
		return
	}
	if req.Value == "" {
		writeError(w, http.StatusUnprocessableEntity, "informe o novo valor do segredo")
		return
	}
	orgID := auth.FromContext(r.Context()).OrganizationID
	sec, err := s.Store.UpdateSecret(r.Context(), orgID, id, req.Value)
	if err != nil {
		s.notFoundOr(w, r, err)
		return
	}
	usage, _ := s.credentialUsage(r.Context(), orgID)
	writeJSON(w, http.StatusOK, secretView{sec, usage.ofSecret(sec)})
}

func (s *Server) deleteSecret(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !isUUID(id) {
		writeError(w, http.StatusNotFound, "não encontrado")
		return
	}
	orgID := auth.FromContext(r.Context()).OrganizationID
	sec, err := s.Store.GetSecret(r.Context(), orgID, id)
	if err != nil {
		s.notFoundOr(w, r, err)
		return
	}
	usage, err := s.credentialUsage(r.Context(), orgID)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	if used := usage.ofSecret(sec); len(used) > 0 {
		writeError(w, http.StatusConflict, "segredo em uso pelas ferramentas: "+strings.Join(used, ", "))
		return
	}
	if err := s.Store.DeleteSecret(r.Context(), orgID, id); err != nil {
		s.notFoundOr(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) listAuthConnections(w http.ResponseWriter, r *http.Request) {
	orgID := auth.FromContext(r.Context()).OrganizationID
	list, err := s.Store.ListAuthConnections(r.Context(), orgID)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	usage, err := s.credentialUsage(r.Context(), orgID)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	out := make([]authConnView, 0, len(list))
	for _, c := range list {
		out = append(out, authConnView{c, append([]string{}, usage.conn[c.ID]...)})
	}
	writeJSON(w, http.StatusOK, out)
}

type authConnPayload struct {
	Name       string `json:"name"`
	Kind       string `json:"kind"`
	HeaderName string `json:"header_name"`
	Username   string `json:"username"`
	Secret     string `json:"secret"`
}

// conn valida o corpo. Na edição (secretRequired = false) o segredo vazio mantém o guardado.
func (p authConnPayload) conn(secretRequired bool) (store.AuthConnection, string) {
	c := store.AuthConnection{
		Name:   strings.TrimSpace(p.Name),
		Kind:   strings.TrimSpace(p.Kind),
		Secret: p.Secret,
	}
	if c.Name == "" || len([]rune(c.Name)) > 64 {
		return c, "nome é obrigatório (máx. 64 caracteres)"
	}
	switch c.Kind {
	case "bearer":
	case "basic":
		c.Username = p.Username
		if c.Username == "" || strings.Contains(c.Username, ":") {
			return c, "informe o usuário (sem dois-pontos)"
		}
	case "api_key":
		c.HeaderName = strings.TrimSpace(p.HeaderName)
		if !headerNameRe.MatchString(c.HeaderName) {
			return c, "informe um nome de cabeçalho válido (ex.: X-API-Key)"
		}
	default:
		return c, "tipo inválido (use: bearer, basic ou api_key)"
	}
	if secretRequired && c.Secret == "" {
		return c, "informe o token, a senha ou a chave"
	}
	if strings.ContainsAny(c.Secret+c.Username, "\r\n") {
		return c, "o valor não pode ter quebra de linha"
	}
	return c, ""
}

func (s *Server) createAuthConnection(w http.ResponseWriter, r *http.Request) {
	var req authConnPayload
	if !decode(w, r, &req) {
		return
	}
	c, msg := req.conn(true)
	if msg != "" {
		writeError(w, http.StatusUnprocessableEntity, msg)
		return
	}
	orgID := auth.FromContext(r.Context()).OrganizationID
	created, err := s.Store.CreateAuthConnection(r.Context(), orgID, c)
	if errors.Is(err, store.ErrDuplicateName) {
		writeError(w, http.StatusConflict, "já existe uma conexão com esse nome")
		return
	}
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, authConnView{created, []string{}})
}

func (s *Server) updateAuthConnection(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !isUUID(id) {
		writeError(w, http.StatusNotFound, "não encontrado")
		return
	}
	var req authConnPayload
	if !decode(w, r, &req) {
		return
	}
	c, msg := req.conn(false)
	if msg != "" {
		writeError(w, http.StatusUnprocessableEntity, msg)
		return
	}
	orgID := auth.FromContext(r.Context()).OrganizationID
	updated, err := s.Store.UpdateAuthConnection(r.Context(), orgID, id, c)
	if errors.Is(err, store.ErrDuplicateName) {
		writeError(w, http.StatusConflict, "já existe uma conexão com esse nome")
		return
	}
	if err != nil {
		s.notFoundOr(w, r, err)
		return
	}
	usage, _ := s.credentialUsage(r.Context(), orgID)
	writeJSON(w, http.StatusOK, authConnView{updated, append([]string{}, usage.conn[updated.ID]...)})
}

func (s *Server) deleteAuthConnection(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !isUUID(id) {
		writeError(w, http.StatusNotFound, "não encontrado")
		return
	}
	orgID := auth.FromContext(r.Context()).OrganizationID
	usage, err := s.credentialUsage(r.Context(), orgID)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	if used := usage.conn[strings.ToLower(id)]; len(used) > 0 {
		writeError(w, http.StatusConflict, "conexão em uso pelas ferramentas: "+strings.Join(used, ", "))
		return
	}
	if err := s.Store.DeleteAuthConnection(r.Context(), orgID, id); err != nil {
		s.notFoundOr(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// normalizeToolCredentialRefs deixa as referências da ferramenta no formato gravado (UUID),
// tira qualquer valor em texto dos cabeçalhos secretos e confere que cada referência existe.
func (s *Server) normalizeToolCredentialRefs(ctx context.Context, orgID string, cfg *store.WebhookConfig) []string {
	var errs []string
	if api := cfg.APISchema; api != nil {
		for i := range api.RequestHeaders {
			h := &api.RequestHeaders[i]
			if h.Type != "secret" {
				h.SecretID = ""
				continue
			}
			h.Value = "" // o valor de um cabeçalho secreto nunca fica na configuração
			h.SecretID = ids.Decode(strings.TrimSpace(h.SecretID))
			if strings.TrimSpace(h.Name) == "" {
				continue
			}
			if !ids.IsUUID(h.SecretID) {
				errs = append(errs, "cabeçalho "+h.Name+": escolha um segredo do workspace")
			} else if _, err := s.Store.GetSecret(ctx, orgID, h.SecretID); err != nil {
				errs = append(errs, "cabeçalho "+h.Name+": segredo não encontrado")
			}
		}
		switch v := api.AuthConnection.(type) {
		case nil:
		case string:
			if strings.TrimSpace(v) == "" {
				api.AuthConnection = nil
				break
			}
			id := tools.AuthConnectionID(v)
			api.AuthConnection = id
			if !ids.IsUUID(id) {
				errs = append(errs, "conexão de autenticação inválida")
			} else if _, err := s.Store.GetAuthConnection(ctx, orgID, id); err != nil {
				errs = append(errs, "conexão de autenticação não encontrada")
			}
		default:
			id := tools.AuthConnectionID(v)
			api.AuthConnection = id
			if !ids.IsUUID(id) {
				errs = append(errs, "conexão de autenticação inválida")
			} else if _, err := s.Store.GetAuthConnection(ctx, orgID, id); err != nil {
				errs = append(errs, "conexão de autenticação não encontrada")
			}
		}
	}
	if co := cfg.ContextObject; co != nil {
		co.AuthConnections = nil
		names := co.Secrets[:0]
		for _, n := range co.Secrets {
			if n = strings.TrimSpace(n); n == "" {
				continue
			}
			if _, err := s.Store.GetSecretByName(ctx, orgID, n); err != nil {
				errs = append(errs, "segredo "+n+" não encontrado")
			}
			names = append(names, n)
		}
		co.Secrets = names
	}
	return errs
}
