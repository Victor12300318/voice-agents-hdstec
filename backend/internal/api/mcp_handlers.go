package api

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sort"
	"strings"

	"voiceagent/internal/ids"
)

// Servidor MCP do painel (POST /api/mcp, JSON-RPC sem estado).
//
// Em vez de uma ferramenta por rota, expõe só duas: search_api (acha a rota no catálogo) e
// call_api (chama a rota). As definições ficam pequenas no contexto do modelo, e call_api
// recorta a resposta no servidor (fields / filter / max_chars) para não devolver JSON inteiro.

type apiRoute struct {
	Method string
	Path   string
	Desc   string
}

// apiCatalog lista as rotas que o MCP pode chamar. O teste TestCatalogCoversProtectedRoutes
// falha quando uma rota protegida nova não entra aqui nem em mcpDeniedRoutes.
var apiCatalog = []apiRoute{
	{"GET", "/api/auth/me", "Usuário e organização do token."},
	{"GET", "/api/providers", "Provedores de voz com modelos, vozes e idiomas disponíveis."},
	{"GET", "/api/dashboard", "Resumo: active_conversations (chamadas ao vivo agora), totais e custos."},

	{"GET", "/api/agents", "Lista os agentes."},
	{"POST", "/api/agents", "Cria agente. Body: name, provider, model, voice, language, system_prompt, first_message."},
	{"GET", "/api/voices/library", "Busca na biblioteca de vozes do provider (vozes prontas do Gemini Live 1 e do Gemini 4 Live). Query: provider, language (pt-BR, ou prefixo como en), gender (female|male), pitch (low|medium|high), context, q (texto livre, aceita português), id (uma voz), limit, offset. Devolve total, voices e facets com os valores de cada filtro."},
	{"GET", "/api/agents/{id}", "Agente completo (prompt, system_tools_config, tools, branch atual). Query: branch_id para ler o rascunho de uma branch."},
	{"PUT", "/api/agents/{id}", "Salva o rascunho. Body completo: name, description, active, provider, model, voice, language, timezone, system_prompt, first_message, first_message_interruptible, max_duration_seconds, recording_enabled, variables, initiation_webhook_url, initiation_webhook_timeout_ms, system_tools, system_tools_config, tools. Leia o GET antes e devolva tudo. Query: branch_id em agentes versionados."},
	{"PATCH", "/api/agents/{id}", "Altera só os campos enviados do rascunho (mesmos nomes do PUT), mantendo o resto. Ex.: {\"tools\": [\"tool_...\"]} liga ferramentas ao agente sem reenviar o prompt. A lista enviada substitui a atual. Query: branch_id em agentes versionados."},
	{"POST", "/api/agents/{id}/publish", "Publica o rascunho como nova versão (afeta chamadas reais). Body: branch_id, commit_message."},
	{"GET", "/api/agents/{id}/versions", "Versões publicadas do agente."},
	{"GET", "/api/agents/{id}/versions/{version_id}/compare", "Snapshot de uma versão e da versão de comparação. Query: with=previous (padrão), live ou o id de outra versão. Grande: use fields."},
	{"GET", "/api/agents/{id}/history", "Histórico de versões com autor, tipo (publish, merge, branch_created, rebase) e campos alterados em cada uma."},
	{"POST", "/api/agents/{id}/versioning/enable", "Liga o controle de versão do agente."},
	{"POST", "/api/agents/{id}/duplicate", "Duplica o agente."},
	{"GET", "/api/agents/{id}/branches", "Branches do agente. Query: include_archived."},
	{"POST", "/api/agents/{id}/branches", "Cria branch. Body: name, description."},
	{"GET", "/api/agents/{id}/branches/{branch_id}", "Detalhe da branch e do rascunho."},
	{"PUT", "/api/agents/{id}/branches/{branch_id}", "Atualiza nome, descrição ou arquivamento da branch."},
	{"PATCH", "/api/agents/{id}/branches/{branch_id}", "Igual ao PUT da branch."},
	{"DELETE", "/api/agents/{id}/branches/{branch_id}/draft", "Descarta o rascunho da branch."},
	{"POST", "/api/agents/{id}/branches/{branch_id}/preview-merge", "Prévia do merge da branch na principal."},
	{"POST", "/api/agents/{id}/branches/{branch_id}/merge", "Faz o merge da branch na principal."},
	{"POST", "/api/agents/{id}/branches/{branch_id}/preview-rebase", "Prévia do rebase da branch."},
	{"POST", "/api/agents/{id}/branches/{branch_id}/rebase", "Faz o rebase da branch."},
	{"GET", "/api/agents/{id}/deployments", "Distribuição de tráfego entre branches."},
	{"POST", "/api/agents/{id}/deployments", "Define a distribuição de tráfego entre branches."},
	{"POST", "/api/agents/{id}/initiation-webhook/test", "Dispara o webhook de início do agente (chama o sistema externo do cliente)."},

	{"GET", "/api/agents/{id}/procedures", "Procedimentos (skills) do agente: nome, gatilho, conteúdo."},
	{"POST", "/api/agents/{id}/procedures", "Cria procedimento. Body: name, type (free_form|deterministic), trigger, guardrails[], content, active."},
	{"POST", "/api/agents/{id}/procedures/import-sop", "Gera procedimentos a partir de um documento. Body: document."},
	{"GET", "/api/agents/{id}/procedures/{proc_id}", "Um procedimento."},
	{"PUT", "/api/agents/{id}/procedures/{proc_id}", "Atualiza procedimento. Mesmo body da criação."},
	{"DELETE", "/api/agents/{id}/procedures/{proc_id}", "Apaga procedimento."},

	{"GET", "/api/tools", "Ferramentas (webhooks e MCPs) da organização, com estatísticas."},
	{"GET", "/api/secrets", "Segredos do workspace (id, name, used_by). O valor nunca é devolvido; criar e editar é só pelo painel."},
	{"GET", "/api/auth-connections", "Conexões de autenticação (id, name, kind bearer|basic|api_key, header_name, username, used_by). O segredo nunca é devolvido; criar e editar é só pelo painel."},
	{"POST", "/api/tools", "Cria ferramenta. Body: name, description, kind (webhook|mcp), input_schema, config, secret_headers, timeout_ms, active. Credenciais: config.api_schema.auth_connection = id de uma conexão; cabeçalho secreto = {type: secret, name, secret_id}."},
	{"POST", "/api/tools/mcp/discover", "Lista as ferramentas de um servidor MCP externo."},
	{"GET", "/api/tools/{id}", "Uma ferramenta (cabeçalhos secretos não são devolvidos)."},
	{"PUT", "/api/tools/{id}", "Atualiza ferramenta. Mesmo body da criação."},
	{"DELETE", "/api/tools/{id}", "Apaga ferramenta."},
	{"POST", "/api/tools/{id}/test", "Executa a ferramenta de verdade (chama o sistema externo)."},
	{"GET", "/api/tools/{id}/executions", "Histórico de execuções da ferramenta, com agente, branch, pedido e resposta. Query: status, from, to, limit, offset. Use fields."},
	{"GET", "/api/tools/{id}/stats", "Uso da ferramenta: total de chamadas, latência média, série diária e agentes que dependem dela. Query: days."},

	{"GET", "/api/knowledge-bases", "Bases de conhecimento da organização."},
	{"POST", "/api/knowledge-bases", "Cria base. Body: name, description."},
	{"GET", "/api/knowledge-bases/{id}", "Base com seus documentos."},
	{"PUT", "/api/knowledge-bases/{id}", "Atualiza base. Body: name, description."},
	{"DELETE", "/api/knowledge-bases/{id}", "Apaga base e documentos."},
	{"POST", "/api/knowledge-bases/{id}/documents", "Adiciona documento. Body: name e content (texto, até 200 KB), ou url para importar uma página, PDF ou DOCX público (name opcional). Arquivos locais vão como multipart (campo file), fora do MCP."},
	{"POST", "/api/knowledge-bases/{id}/search", "Testa a busca da base como o agente faz na chamada. Body: query. Devolve searchable (false = base pequena, entra inteira no prompt), text, hits, omitted, mode e inline_sections (seções curtas que ficam sempre no prompt, fora da busca)."},
	{"DELETE", "/api/knowledge-bases/{id}/documents/{doc_id}", "Apaga documento."},

	{"GET", "/api/conversations", "Lista conversas (chamadas). Query: agent_id, limit, offset, from e to (RFC3339, pelo início da conversa), include_test. Traz config_snapshot inteiro: use fields, ex. id,started_at,duration_ms,provider,model,status,ended_reason."},
	{"GET", "/api/conversations/live", "Chamadas ao vivo agora (calls[]): agente, canal, status, último trecho falado e quantos monitores acompanham, e capabilities (end_call e transfer_targets[] com rule_index, label e destination: o que dá para fazer na chamada agora). Só leitura."},
	{"POST", "/api/conversations/{id}/commands", "AGE EM UMA CHAMADA REAL EM ANDAMENTO. Body: {\"command_type\":\"end_call\"} encerra a chamada na hora; {\"command_type\":\"transfer_to_number\",\"parameters\":{\"rule_index\":0}} transfere a chamada para o destino da regra de transferência configurada (veja capabilities.transfer_targets em /api/conversations/live). Exige token de leitura e escrita. 202 aceito; 409 chamada não está em andamento; 422 comando indisponível; 502 a operadora/PBX recusou (a chamada continua); 504 a chamada não respondeu (comando cancelado)."},
	{"GET", "/api/conversations/{id}", "Conversa completa: conversation, agent, events[] (type, payload, created_at) e tool_executions[]. Grande: use fields e filter, ex. filter {path:events, field:type, in:[usage,tool_call,procedure_loaded]}."},
	{"POST", "/api/conversations/{id}/analysis/run", "Refaz a análise pós-chamada."},
	{"PUT", "/api/conversations/{id}/review", "Salva a revisão humana da conversa."},

	{"GET", "/api/phone-numbers", "Números de telefone e o agente de cada um."},
	{"POST", "/api/phone-numbers", "Cadastra número."},
	{"POST", "/api/phone-numbers/twilio/available", "Lista números da conta Twilio."},
	{"PUT", "/api/phone-numbers/{id}", "Atualiza número (agente, rótulo, ativo; em tronco SIP: sip_allowed_sources, sip_username, sip_password)."},
	{"GET", "/api/phone-numbers/sip", "Se o SIP direto está ligado e para onde o PBX envia as chamadas."},
	{"POST", "/api/phone-numbers/sip/resolve", "IPs para os quais cada origem (domínio do PBX) aponta agora. Corpo: {sources: []}."},
	{"GET", "/api/phone-numbers/sip/events", "Histórico recente de sinalização SIP (INVITE, recusas, ACK, áudio RTP, encerramento), do mais novo para o mais antigo. Em memória."},
	{"DELETE", "/api/phone-numbers/{id}", "Remove número."},
}

// mcpDeniedRoutes: rotas protegidas que o MCP não chama (binárias ou de gestão de acesso).
var mcpDeniedRoutes = map[string]bool{
	"POST /api/voices/preview":          true, // devolve áudio
	"GET /api/conversations/{id}/audio": true, // devolve áudio
	"GET /api/tokens":                   true,
	"POST /api/tokens":                  true,
	"DELETE /api/tokens/{id}":           true,
	// Integrações definem para onde as conversas são enviadas: só pelo painel.
	"GET /api/integrations/langfuse":       true,
	"PUT /api/integrations/langfuse":       true,
	"POST /api/integrations/langfuse/test": true,
	"POST /api/integrations/langfuse/send": true,
	// Valores de segredos e conexões só entram pelo painel.
	"POST /api/secrets":                  true,
	"PUT /api/secrets/{id}":              true,
	"DELETE /api/secrets/{id}":           true,
	"POST /api/auth-connections":         true,
	"PUT /api/auth-connections/{id}":     true,
	"DELETE /api/auth-connections/{id}":  true,
	// Conta, workspaces, membros e convites: gestão de acesso, só pelo painel.
	"PUT /api/auth/me":                                      true,
	"POST /api/auth/password":                               true,
	"GET /api/workspaces":                                   true,
	"POST /api/workspaces":                                  true,
	"POST /api/workspaces/switch":                           true,
	"PUT /api/workspace":                                    true,
	"GET /api/workspace/members":                            true,
	"PUT /api/workspace/members/{user_id}":                  true,
	"DELETE /api/workspace/members/{user_id}":               true,
	"POST /api/workspace/members/{user_id}/password-link":   true,
	"POST /api/workspace/invites":                           true,
	"DELETE /api/workspace/invites/{id}":                    true,
}

func mcpPathAllowed(path string) bool {
	if !strings.HasPrefix(path, "/api/") || strings.Contains(path, "..") {
		return false
	}
	for _, p := range []string{"/api/tokens", "/api/integrations/", "/api/telephony/", "/api/mcp", "/api/auth/login", "/api/auth/logout", "/api/auth/password", "/api/voices/preview",
		"/api/workspace", "/api/invites", "/api/password-links"} {
		if strings.HasPrefix(path, p) {
			return false
		}
	}
	return !strings.HasSuffix(path, "/audio")
}

const mcpDefaultMaxChars, mcpHardMaxChars = 8000, 60000

var mcpTools = []map[string]any{
	{
		"name":        "search_api",
		"description": "Procura rotas da API do Inexx Agents (agentes, procedimentos, ferramentas, bases de conhecimento, conversas, números). Devolve método, caminho e o que a rota faz. Sem query, lista todas.",
		"inputSchema": map[string]any{
			"type":       "object",
			"properties": map[string]any{"query": map[string]any{"type": "string", "description": "Palavras-chave, ex.: \"conversas\", \"publicar agente\"."}},
		},
	},
	{
		"name":        "call_api",
		"description": "Chama uma rota da API com as permissões do token. Use fields e filter para receber só o necessário; respostas longas são cortadas em max_chars.",
		"inputSchema": map[string]any{
			"type":     "object",
			"required": []string{"method", "path"},
			"properties": map[string]any{
				"method": map[string]any{"type": "string", "enum": []string{"GET", "POST", "PUT", "PATCH", "DELETE"}},
				"path":   map[string]any{"type": "string", "description": "Caminho com os ids já preenchidos, ex.: /api/agents/<id>."},
				"query":  map[string]any{"type": "object", "description": "Parâmetros de query.", "additionalProperties": map[string]any{"type": "string"}},
				"body":   map[string]any{"description": "Corpo JSON para POST/PUT/PATCH."},
				"fields": map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "Campos a manter, com ponto para aninhados (ex.: id, name, events.type). Em listas vale para cada item."},
				"filter": map[string]any{
					"type":        "object",
					"description": "Filtra uma lista da resposta antes de fields.",
					"properties": map[string]any{
						"path":  map[string]any{"type": "string", "description": "Onde está a lista, ex.: events. Vazio = a própria resposta."},
						"field": map[string]any{"type": "string", "description": "Campo comparado em cada item."},
						"in":    map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "Valores aceitos."},
						"last":  map[string]any{"type": "integer", "description": "Mantém só os N últimos itens."},
					},
				},
				"max_chars": map[string]any{"type": "integer", "description": fmt.Sprintf("Limite da resposta (padrão %d, máximo %d).", mcpDefaultMaxChars, mcpHardMaxChars)},
			},
		},
	},
}

type mcpRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

var mcpProtocolVersions = []string{"2025-06-18", "2025-03-26", "2024-11-05"}

func (s *Server) handleMCP(w http.ResponseWriter, r *http.Request) {
	a, ok := s.authenticate(r)
	if !ok {
		w.Header().Set("WWW-Authenticate", `Bearer realm="inexx-agents"`)
		writeError(w, http.StatusUnauthorized, "envie Authorization: Bearer <token de API>")
		return
	}
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 2<<20))
	if err != nil {
		writeError(w, http.StatusBadRequest, "corpo inválido")
		return
	}
	var req mcpRequest
	if err := json.Unmarshal(raw, &req); err != nil || req.Method == "" {
		writeJSON(w, http.StatusOK, map[string]any{"jsonrpc": "2.0", "id": nil, "error": map[string]any{"code": -32700, "message": "JSON-RPC inválido"}})
		return
	}
	if len(req.ID) == 0 { // notificação: sem resposta
		w.WriteHeader(http.StatusAccepted)
		return
	}
	reply := func(result any) {
		writeJSON(w, http.StatusOK, map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": result})
	}
	fail := func(code int, msg string) {
		writeJSON(w, http.StatusOK, map[string]any{"jsonrpc": "2.0", "id": req.ID, "error": map[string]any{"code": code, "message": msg}})
	}
	switch req.Method {
	case "initialize":
		var p struct {
			ProtocolVersion string `json:"protocolVersion"`
		}
		_ = json.Unmarshal(req.Params, &p)
		version := mcpProtocolVersions[0]
		for _, v := range mcpProtocolVersions {
			if v == p.ProtocolVersion {
				version = v
			}
		}
		reply(map[string]any{
			"protocolVersion": version,
			"capabilities":    map[string]any{"tools": map[string]any{}},
			"serverInfo":      map[string]any{"name": "inexx-agents", "version": "1.0.0"},
			"instructions":    "API do painel Inexx Agents. Use search_api para achar a rota e call_api para chamá-la, sempre com fields/filter para respostas curtas. POST em publish afeta chamadas reais.",
		})
	case "ping":
		reply(map[string]any{})
	case "tools/list":
		reply(map[string]any{"tools": mcpTools})
	case "tools/call":
		var p struct {
			Name      string          `json:"name"`
			Arguments json.RawMessage `json:"arguments"`
		}
		if err := json.Unmarshal(req.Params, &p); err != nil {
			fail(-32602, "parâmetros inválidos")
			return
		}
		var text string
		var isErr bool
		switch p.Name {
		case "search_api":
			var args struct {
				Query string `json:"query"`
			}
			_ = json.Unmarshal(p.Arguments, &args)
			text = searchCatalog(args.Query)
		case "call_api":
			text, isErr = s.mcpCallAPI(r, a, p.Arguments)
		default:
			fail(-32602, "ferramenta desconhecida: "+p.Name)
			return
		}
		reply(map[string]any{"content": []map[string]any{{"type": "text", "text": text}}, "isError": isErr})
	default:
		fail(-32601, "método não suportado: "+req.Method)
	}
}

func searchCatalog(query string) string {
	terms := strings.Fields(strings.ToLower(query))
	var b strings.Builder
	if len(terms) == 0 {
		for _, rt := range apiCatalog {
			fmt.Fprintf(&b, "%s %s\n", rt.Method, rt.Path)
		}
		b.WriteString("Busque por palavra-chave para ver a descrição e o body de cada rota.")
		return b.String()
	}
	type hit struct {
		rt    apiRoute
		score int
	}
	var hits []hit
	for _, rt := range apiCatalog {
		hay := strings.ToLower(rt.Method + " " + rt.Path + " " + rt.Desc)
		score := 0
		for _, t := range terms {
			// compara pelo radical, para "publicar" achar "publica" e "conversas" achar "conversa"
			if r := []rune(t); len(r) > 5 {
				t = string(r[:len(r)-2])
			}
			if strings.Contains(hay, t) {
				score++
			}
		}
		if score > 0 {
			hits = append(hits, hit{rt, score})
		}
	}
	if len(hits) == 0 {
		return "Nenhuma rota encontrada. Chame search_api sem query para ver todas."
	}
	sort.SliceStable(hits, func(i, j int) bool { return hits[i].score > hits[j].score })
	if len(hits) > 12 {
		hits = hits[:12]
	}
	for _, h := range hits {
		fmt.Fprintf(&b, "%s %s — %s\n", h.rt.Method, h.rt.Path, h.rt.Desc)
	}
	return strings.TrimRight(b.String(), "\n")
}

type mcpFilter struct {
	Path  string   `json:"path"`
	Field string   `json:"field"`
	In    []string `json:"in"`
	Last  int      `json:"last"`
}

// mcpCallAPI despacha a chamada pelo próprio roteador da API, com a sessão do token, de modo
// que validação e isolamento por organização são os mesmos de qualquer requisição.
func (s *Server) mcpCallAPI(r *http.Request, a apiAuth, rawArgs json.RawMessage) (string, bool) {
	var args struct {
		Method   string            `json:"method"`
		Path     string            `json:"path"`
		Query    map[string]string `json:"query"`
		Body     json.RawMessage   `json:"body"`
		Fields   []string          `json:"fields"`
		Filter   *mcpFilter        `json:"filter"`
		MaxChars int               `json:"max_chars"`
	}
	if err := json.Unmarshal(rawArgs, &args); err != nil {
		return "argumentos inválidos: " + err.Error(), true
	}
	method := strings.ToUpper(strings.TrimSpace(args.Method))
	switch method {
	case "GET", "POST", "PUT", "PATCH", "DELETE":
	default:
		return "method inválido", true
	}
	u, err := url.Parse(strings.TrimSpace(args.Path))
	if err != nil || u.Host != "" || u.Scheme != "" {
		return "path inválido: use só o caminho, ex. /api/agents", true
	}
	if !mcpPathAllowed(u.Path) {
		return "esta rota não está disponível pelo MCP", true
	}
	if a.readOnly && method != http.MethodGet {
		return "este token é somente leitura", true
	}
	q := u.Query()
	for k, v := range args.Query {
		q.Set(k, v)
	}
	u.RawQuery = q.Encode()

	var body io.Reader
	if len(args.Body) > 0 && string(args.Body) != "null" {
		body = bytes.NewReader(args.Body)
	}
	inner, err := http.NewRequestWithContext(contextWithAuth(r, a), method, u.String(), body)
	if err != nil {
		return "requisição inválida: " + err.Error(), true
	}
	inner.Header.Set("Content-Type", "application/json")
	if f := r.Header.Get(idFormatHeader); f != "" {
		inner.Header.Set(idFormatHeader, f)
	}
	rec := httptest.NewRecorder()
	s.mux.ServeHTTP(rec, inner)

	status := rec.Code
	out := rec.Body.Bytes()
	if status == http.StatusNoContent || len(bytes.TrimSpace(out)) == 0 {
		return fmt.Sprintf("HTTP %d (sem corpo)", status), status >= 400
	}
	var parsed any
	if err := json.Unmarshal(out, &parsed); err != nil {
		return fmt.Sprintf("HTTP %d: resposta não é JSON", status), true
	}
	if status < 400 {
		if args.Filter != nil {
			parsed = applyFilter(parsed, *args.Filter)
		}
		if len(args.Fields) > 0 {
			parsed = project(parsed, fieldTree(args.Fields))
		}
	}
	compact, _ := json.Marshal(parsed)
	text := string(compact)
	limit := args.MaxChars
	if limit <= 0 {
		limit = mcpDefaultMaxChars
	}
	if limit > mcpHardMaxChars {
		limit = mcpHardMaxChars
	}
	if len(text) > limit {
		cut := limit
		for cut > 0 && cut < len(text) && (text[cut]&0xC0) == 0x80 { // não parte um caractere UTF-8
			cut--
		}
		text = fmt.Sprintf("%s\n[cortado: %d de %d caracteres. Use fields/filter para reduzir ou aumente max_chars.]", text[:cut], cut, len(compact))
	}
	if status >= 400 {
		return fmt.Sprintf("HTTP %d: %s", status, text), true
	}
	return text, false
}

type fieldNode map[string]fieldNode

func fieldTree(fields []string) fieldNode {
	root := fieldNode{}
	for _, f := range fields {
		node := root
		for _, part := range strings.Split(strings.TrimSpace(f), ".") {
			if part == "" {
				continue
			}
			if node[part] == nil {
				node[part] = fieldNode{}
			}
			node = node[part]
		}
	}
	return root
}

// project mantém só os campos da árvore; um nó sem filhos mantém o valor inteiro.
func project(v any, tree fieldNode) any {
	if len(tree) == 0 {
		return v
	}
	switch t := v.(type) {
	case []any:
		out := make([]any, len(t))
		for i, item := range t {
			out[i] = project(item, tree)
		}
		return out
	case map[string]any:
		out := map[string]any{}
		for k, sub := range tree {
			if val, ok := t[k]; ok {
				out[k] = project(val, sub)
			}
		}
		return out
	}
	return v
}

func applyFilter(v any, f mcpFilter) any {
	var parts []string
	for _, p := range strings.Split(f.Path, ".") {
		if p != "" {
			parts = append(parts, p)
		}
	}
	return filterAt(v, parts, f)
}

func filterAt(v any, path []string, f mcpFilter) any {
	if len(path) > 0 {
		m, ok := v.(map[string]any)
		if !ok {
			return v
		}
		if child, ok := m[path[0]]; ok {
			m[path[0]] = filterAt(child, path[1:], f)
		}
		return m
	}
	list, ok := v.([]any)
	if !ok {
		return v
	}
	if f.Field != "" && len(f.In) > 0 {
		allowed := map[string]bool{}
		for _, s := range f.In {
			// O filtro aceita o ID com prefixo ou o UUID, qualquer que seja o formato da resposta.
			allowed[ids.Decode(s)] = true
		}
		kept := make([]any, 0, len(list))
		for _, item := range list {
			if m, ok := item.(map[string]any); ok && allowed[ids.Decode(fmt.Sprint(m[f.Field]))] {
				kept = append(kept, item)
			}
		}
		list = kept
	}
	if f.Last > 0 && len(list) > f.Last {
		list = list[len(list)-f.Last:]
	}
	return list
}
