package api

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strings"

	"voiceagent/internal/ids"
)

// idsOutputDefault liga os IDs com prefixo (tool_…, agent_…) nas respostas. O cabeçalho
// X-ID-Format: prefixed | uuid escolhe o formato de uma requisição específica.
const idsOutputDefault = true

const idFormatHeader = "X-ID-Format"

// idWriter marca a resposta de uma rota da API para o writeJSON codificar os IDs.
type idWriter struct {
	http.ResponseWriter
	kind string
}

func (w *idWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

// idBoundary traduz os IDs na borda: na entrada, todo ID com prefixo vira UUID (caminho, query e
// corpo JSON), então os handlers e o banco só enxergam UUID; na saída, o writeJSON devolve o
// formato com prefixo. UUIDs puros continuam aceitos.
func (s *Server) idBoundary(mux *http.ServeMux) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := r.URL.Path
		if !strings.HasPrefix(p, "/api/") && !strings.HasPrefix(p, "/ws/conversations/") {
			mux.ServeHTTP(w, r)
			return
		}
		if strings.HasPrefix(p, "/api/telephony/") || p == "/api/mcp" {
			mux.ServeHTTP(w, r)
			return
		}

		if dec := ids.DecodeAll(p); dec != p {
			r.URL.Path = dec
			r.URL.RawPath = ""
		}
		if r.URL.RawQuery != "" {
			if q, err := url.ParseQuery(r.URL.RawQuery); err == nil {
				changed := false
				for _, vals := range q {
					for i, v := range vals {
						if d := ids.DecodeAll(v); d != v {
							vals[i] = d
							changed = true
						}
					}
				}
				if changed {
					r.URL.RawQuery = q.Encode()
				}
			}
		}
		// Corpos que carregam credenciais não são reescritos: um valor secreto pode, por acaso,
		// ter a forma de um ID com prefixo. Nessas rotas o ID vem só no caminho.
		credentialBody := strings.HasPrefix(p, "/api/secrets") || strings.HasPrefix(p, "/api/auth-connections") ||
			(r.Method == http.MethodPut && strings.HasPrefix(p, "/api/integrations/")) ||
			strings.HasPrefix(p, "/api/auth/") || strings.HasPrefix(p, "/api/invites/") || strings.HasPrefix(p, "/api/password-links/")
		if r.Body != nil && !credentialBody && strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
			raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 4<<20))
			if err == nil {
				raw = decodeIDsInJSON(raw)
				r.ContentLength = int64(len(raw))
			}
			r.Body = io.NopCloser(bytes.NewReader(raw))
		}

		if strings.HasPrefix(p, "/ws/") {
			mux.ServeHTTP(w, r)
			return
		}
		encode := idsOutputDefault
		switch strings.ToLower(strings.TrimSpace(r.Header.Get(idFormatHeader))) {
		case "prefixed":
			encode = true
		case "uuid":
			encode = false
		}
		if !encode {
			mux.ServeHTTP(w, r)
			return
		}
		_, pattern := mux.Handler(r)
		mux.ServeHTTP(&idWriter{ResponseWriter: w, kind: rootIDKind(pattern)}, r)
	})
}

// decodeIDsInJSON troca por UUID os IDs com prefixo de todas as strings de um corpo JSON. Corpo
// que não é JSON ou não tem ID com prefixo volta intacto.
func decodeIDsInJSON(raw []byte) []byte {
	if !bytes.Contains(raw, []byte("_")) {
		return raw
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var tree any
	if err := dec.Decode(&tree); err != nil {
		return raw
	}
	changed := false
	var walk func(v any) any
	walk = func(v any) any {
		switch t := v.(type) {
		case string:
			if d := ids.DecodeAll(t); d != t {
				changed = true
				return d
			}
		case []any:
			for i := range t {
				t[i] = walk(t[i])
			}
		case map[string]any:
			for k, val := range t {
				t[k] = walk(val)
			}
		}
		return v
	}
	tree = walk(tree)
	if !changed {
		return raw
	}
	var buf bytes.Buffer
	e := json.NewEncoder(&buf)
	e.SetEscapeHTML(false)
	if err := e.Encode(tree); err != nil {
		return raw
	}
	return buf.Bytes()
}

// rootIDKind diz de que tipo é o "id" da raiz da resposta de uma rota, pelo último segmento fixo
// do caminho. Rotas de ação ou de versões não têm tipo: o "id" delas sai como está.
func rootIDKind(pattern string) string {
	if i := strings.Index(pattern, " "); i >= 0 {
		pattern = pattern[i+1:]
	}
	last := ""
	for _, seg := range strings.Split(strings.Trim(pattern, "/"), "/") {
		if seg != "" && !strings.HasPrefix(seg, "{") {
			last = seg
		}
	}
	switch last {
	case "agents", "duplicate":
		return ids.Agent
	case "tools":
		return ids.Tool
	case "procedures":
		return ids.Procedure
	case "knowledge-bases":
		return ids.KnowledgeBase
	case "documents":
		return ids.Document
	case "conversations":
		return ids.Conversation
	case "phone-numbers":
		return ids.PhoneNumber
	case "tokens":
		return ids.Token
	case "secrets":
		return ids.Secret
	case "auth-connections":
		return ids.AuthConn
	case "workspaces", "workspace":
		return ids.Organization
	}
	return ""
}

// idKindOfKey dá o tipo dos IDs guardados sob uma chave: o próprio valor (agent_id), os itens de
// uma lista de IDs (tools) ou o "id" dos objetos aninhados (procedures).
var idKindOfKey = map[string]string{
	"agent_id": ids.Agent, "agent": ids.Agent, "agents": ids.Agent,
	"tool_id": ids.Tool, "tool": ids.Tool, "tools": ids.Tool, "tool_ids": ids.Tool, "referenced_tool_ids": ids.Tool,
	"procedure_id": ids.Procedure, "procedure": ids.Procedure, "procedures": ids.Procedure, "referenced_procedure_ids": ids.Procedure,
	"conversation_id": ids.Conversation, "conversation": ids.Conversation, "conversations": ids.Conversation, "recent_conversations": ids.Conversation,
	"knowledge_base_id": ids.KnowledgeBase, "knowledge_base": ids.KnowledgeBase, "knowledge_bases": ids.KnowledgeBase,
	"knowledge_base_ids": ids.KnowledgeBase, "referenced_kb_ids": ids.KnowledgeBase,
	"documents": ids.Document, "document_id": ids.Document,
	"executions": ids.Execution, "execution_id": ids.Execution, "tool_executions": ids.Execution,
	"phone_numbers": ids.PhoneNumber, "phone_number_id": ids.PhoneNumber,
	"api_token":       ids.Token,
	"organization_id": ids.Organization, "organization": ids.Organization, "workspaces": ids.Organization,
	"user_id": ids.User, "published_by": ids.User, "created_by": ids.User, "reviewed_by": ids.User, "invited_by": ids.User,
	"invite": ids.Invite, "invites": ids.Invite,
	"mcp_server_id": ids.MCPServer,
	"secret_id":     ids.Secret, "auth_connection_id": ids.AuthConn,
}

// idOpaqueKeys são subárvores com dados de terceiros (o que o modelo enviou, o que o webhook
// respondeu, configuração livre). Nada dentro delas é reescrito.
var idOpaqueKeys = map[string]bool{
	"request": true, "response": true, "config": true, "input_schema": true, "secret_headers": true,
	"variables": true, "dynamic_variables": true, "payload": true, "headers": true, "mocks": true,
	"arguments": true, "result": true, "tokens_usage": true, "metadata": true,
}

// encodeIDs devolve v com os IDs no formato com prefixo. Se algo falhar, devolve v como veio.
func encodeIDs(v any, rootKind string) any {
	raw, err := json.Marshal(v)
	if err != nil {
		return v
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var tree any
	if err := dec.Decode(&tree); err != nil {
		return v
	}
	return encodeIDTree(tree, rootKind)
}

func encodeIDTree(v any, kind string) any {
	switch t := v.(type) {
	case string:
		if kind != "" && ids.IsUUID(t) {
			return ids.Encode(kind, t)
		}
		return ids.EncodeRefs(t)
	case []any:
		for i := range t {
			t[i] = encodeIDTree(t[i], kind)
		}
	case map[string]any:
		for k, val := range t {
			if idOpaqueKeys[k] {
				continue
			}
			if k == "id" {
				if s, ok := val.(string); ok {
					t[k] = ids.Encode(kind, s)
				}
				continue
			}
			t[k] = encodeIDTree(val, idKindOfKey[k])
		}
	}
	return v
}
