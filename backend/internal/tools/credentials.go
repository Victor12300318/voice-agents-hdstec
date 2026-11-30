package tools

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"

	"voiceagent/internal/ids"
	"voiceagent/internal/store"
)

// CredentialSource lê segredos do workspace e conexões de autenticação. *store.Store implementa.
type CredentialSource interface {
	GetSecret(ctx context.Context, orgID, id string) (store.WorkspaceSecret, error)
	GetSecretByName(ctx context.Context, orgID, name string) (store.WorkspaceSecret, error)
	GetAuthConnection(ctx context.Context, orgID, id string) (store.AuthConnection, error)
}

// AuthConnectionID devolve o UUID da conexão referenciada em api_schema.auth_connection, que
// pode vir como texto (UUID ou authconn_…) ou como {"auth_connection_id": "..."}.
func AuthConnectionID(v any) string {
	switch x := v.(type) {
	case string:
		return ids.Decode(strings.TrimSpace(x))
	case map[string]any:
		if s, ok := x["auth_connection_id"].(string); ok {
			return ids.Decode(strings.TrimSpace(s))
		}
	}
	return ""
}

// SecretRefs lista os segredos que a ferramenta referencia: IDs nos cabeçalhos do tipo "secret"
// e nomes em context_object.secrets (Code Tools).
func SecretRefs(t store.Tool) (headerIDs, names []string) {
	if t.Config.APISchema != nil {
		for _, h := range t.Config.APISchema.RequestHeaders {
			if h.Type == "secret" && strings.TrimSpace(h.Name) != "" {
				headerIDs = append(headerIDs, ids.Decode(strings.TrimSpace(h.SecretID)))
			}
		}
	}
	if t.Kind == "code" && t.Config.ContextObject != nil {
		for _, n := range t.Config.ContextObject.Secrets {
			if n = strings.TrimSpace(n); n != "" {
				names = append(names, n)
			}
		}
	}
	return headerIDs, names
}

// ToolAuthConnectionID é a conexão de autenticação da ferramenta ("" se não tiver).
func ToolAuthConnectionID(t store.Tool) string {
	if t.Config.APISchema == nil {
		return ""
	}
	return AuthConnectionID(t.Config.APISchema.AuthConnection)
}

// NeedsCredentials diz se a ferramenta depende de segredo ou conexão de autenticação.
func NeedsCredentials(t store.Tool) bool {
	headerIDs, names := SecretRefs(t)
	return len(headerIDs) > 0 || len(names) > 0 || ToolAuthConnectionID(t) != ""
}

// AuthHeader monta o cabeçalho que a conexão envia.
func AuthHeader(c store.AuthConnection) (name, value string, err error) {
	switch c.Kind {
	case "bearer":
		return "Authorization", "Bearer " + c.Secret, nil
	case "basic":
		return "Authorization", "Basic " + base64.StdEncoding.EncodeToString([]byte(c.Username+":"+c.Secret)), nil
	case "api_key":
		if strings.TrimSpace(c.HeaderName) == "" {
			return "", "", fmt.Errorf("conexão %q sem nome de cabeçalho", c.Name)
		}
		return strings.TrimSpace(c.HeaderName), c.Secret, nil
	}
	return "", "", fmt.Errorf("conexão %q tem tipo desconhecido: %s", c.Name, c.Kind)
}

// ResolveCredentials lê os segredos e a conexão que a ferramenta referencia e guarda os valores
// em campos que nunca são serializados. Qualquer referência que não exista mais é erro: a
// chamada não sai sem autenticação.
func ResolveCredentials(ctx context.Context, src CredentialSource, t *store.Tool) error {
	if t.CredentialsResolved || !NeedsCredentials(*t) {
		return nil
	}
	if src == nil {
		return errors.New("a ferramenta usa credenciais do workspace, mas elas não estão disponíveis aqui")
	}
	headers := map[string]string{}
	if t.Config.APISchema != nil {
		for _, h := range t.Config.APISchema.RequestHeaders {
			name := strings.TrimSpace(h.Name)
			if h.Type != "secret" || name == "" {
				continue
			}
			id := ids.Decode(strings.TrimSpace(h.SecretID))
			if !ids.IsUUID(id) {
				return fmt.Errorf("cabeçalho %q não aponta para um segredo do workspace", name)
			}
			sec, err := src.GetSecret(ctx, t.OrganizationID, id)
			if err != nil {
				return fmt.Errorf("segredo do cabeçalho %q não encontrado", name)
			}
			headers[name] = sec.Value
		}
	}
	if id := ToolAuthConnectionID(*t); id != "" {
		if !ids.IsUUID(id) {
			return errors.New("conexão de autenticação inválida")
		}
		conn, err := src.GetAuthConnection(ctx, t.OrganizationID, id)
		if err != nil {
			return errors.New("conexão de autenticação não encontrada")
		}
		name, value, err := AuthHeader(conn)
		if err != nil {
			return err
		}
		headers[name] = value
	}
	secrets := map[string]string{}
	_, names := SecretRefs(*t)
	for _, n := range names {
		sec, err := src.GetSecretByName(ctx, t.OrganizationID, n)
		if err != nil {
			return fmt.Errorf("segredo %q não encontrado", n)
		}
		secrets[n] = sec.Value
	}
	t.ResolvedHeaders, t.ResolvedSecrets, t.CredentialsResolved = headers, secrets, true
	return nil
}

// credentialsReady impede que uma ferramenta com credenciais seja chamada sem elas.
func credentialsReady(t store.Tool) error {
	if NeedsCredentials(t) && !t.CredentialsResolved {
		return errors.New("credenciais da ferramenta não foram carregadas")
	}
	return nil
}
