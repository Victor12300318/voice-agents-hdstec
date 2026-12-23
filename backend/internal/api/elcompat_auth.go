package api

import (
	"context"
	"net/http"
	"strings"

	"voiceagent/internal/auth"
	"voiceagent/internal/ids"
	"voiceagent/internal/store"
)

// API compatível com a da ElevenLabs (rotas /v1/…): permite que um console externo, escrito contra
// essa API, acompanhe e comande as chamadas desta plataforma sem alteração.
//
// Estas rotas ficam fora de /api/ de propósito: o MCP só chama caminhos /api/ (mcpPathAllowed) e o
// teste de catálogo só olha rotas /api/, então elas não são rotas do MCP e não entram no catálogo
// nem na lista de recusadas. Também ficam fora do idBoundary (que só reescreve /api/ e
// /ws/conversations/): os handlers decodificam e codificam os IDs com prefixo explicitamente.

// elHeader é o cabeçalho de chave da API da ElevenLabs; carrega um token de API desta plataforma.
const elHeader = "xi-api-key"

// elAuthenticate aceita só token de API (cabeçalho xi-api-key ou Authorization: Bearer), NUNCA o
// cookie do painel: sem cookie, nenhum site de terceiros consegue forjar a requisição.
func (s *Server) elAuthenticate(r *http.Request) (apiAuth, string, bool) {
	value := strings.TrimSpace(r.Header.Get(elHeader))
	if value == "" {
		if h := r.Header.Get("Authorization"); h != "" {
			v, ok := strings.CutPrefix(h, "Bearer ")
			if !ok {
				return apiAuth{}, "", false
			}
			value = strings.TrimSpace(v)
		}
	}
	a, ok := s.elAuthFromToken(r.Context(), value)
	return a, value, ok
}

// elAuthFromToken resolve o valor de um token de API (mesma regra de authenticate).
func (s *Server) elAuthFromToken(ctx context.Context, value string) (apiAuth, bool) {
	if !strings.HasPrefix(value, store.APITokenPrefix) {
		return apiAuth{}, false
	}
	t, err := s.lookupToken(ctx, value)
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

// writeELError responde no estilo de erro da ElevenLabs: {"detail":{"status":"…","message":"…"}}.
func writeELError(w http.ResponseWriter, status int, code, msg string) {
	writeJSON(w, status, map[string]any{"detail": map[string]string{"status": code, "message": msg}})
}

// elRoute protege uma rota REST compatível: exige o token e entrega a sessão no contexto.
func (s *Server) elRoute(h func(w http.ResponseWriter, r *http.Request, a apiAuth)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		a, _, ok := s.elAuthenticate(r)
		if !ok {
			writeELError(w, http.StatusUnauthorized, "invalid_api_key", "chave de API inválida ou ausente: envie um token de API no cabeçalho xi-api-key")
			return
		}
		h(w, r, a)
	}
}

// elID aceita o ID com prefixo (conv_…, agent_…) ou o UUID e devolve o UUID; false se não for um.
func elID(s string) (string, bool) {
	u := ids.Decode(s)
	return u, isUUID(u)
}

func (s *Server) registerELCompat(mux *http.ServeMux) {
	mux.HandleFunc("GET /v1/user", s.elRoute(s.elUser))
	mux.HandleFunc("GET /v1/convai/agents", s.elRoute(s.elListAgents))
	mux.HandleFunc("GET /v1/convai/conversations", s.elRoute(s.elListConversations))
	mux.HandleFunc("GET /v1/convai/conversations/{conversation_id}", s.elRoute(s.elGetConversation))
	if s.Runtime != nil {
		mux.HandleFunc("GET /v1/convai/conversations/{conversation_id}/monitor", s.elMonitor)
	}
}
