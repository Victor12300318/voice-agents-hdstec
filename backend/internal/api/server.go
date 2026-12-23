package api

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"regexp"
	"time"

	"voiceagent/internal/auth"
	"voiceagent/internal/runtime"
	"voiceagent/internal/storage"
	"voiceagent/internal/store"
	"voiceagent/internal/telephony/sipserver"
	"voiceagent/internal/voice"
)

type Server struct {
	Store             *store.Store
	Sessions          *auth.Sessions
	Voices            *voice.Registry
	Runtime           *runtime.Runtime
	Storage           *storage.Storage
	HTTPClient        *http.Client
	CookieSecure      bool
	Log               *slog.Logger
	JambonzAPIURL     string
	JambonzAPIKey     string
	JambonzAccountSid string
	// SIP é o servidor de tronco SIP direto; nil quando SIP_PUBLIC_IP não está configurado.
	SIP           *sipserver.Server
	SIPPublicHost string
	PublicWSURL       string
	// TokenLookup substitui a consulta de tokens de API nos testes.
	TokenLookup func(ctx context.Context, value string) (store.APIToken, error)
	mux         http.Handler
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	protected := func(h http.HandlerFunc) http.Handler { return s.requireAuth(h) }
	s.mux = s.idBoundary(mux)

	mux.HandleFunc("GET /api/health", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	})
	mux.HandleFunc("POST /api/auth/login", s.login)
	mux.HandleFunc("POST /api/auth/logout", s.logout)
	mux.Handle("GET /api/auth/me", protected(s.me))
	mux.Handle("PUT /api/auth/me", s.requirePanel(http.HandlerFunc(s.updateProfile)))
	mux.Handle("POST /api/auth/password", s.requirePanel(http.HandlerFunc(s.changePassword)))

	// Workspaces do usuário (trocar, criar) e o workspace atual (membros e convites)
	mux.Handle("GET /api/workspaces", s.requirePanel(http.HandlerFunc(s.listWorkspaces)))
	mux.Handle("POST /api/workspaces", s.requirePanel(http.HandlerFunc(s.createWorkspace)))
	mux.Handle("POST /api/workspaces/switch", s.requirePanel(http.HandlerFunc(s.switchWorkspace)))
	mux.Handle("PUT /api/workspace", s.requireAdmin(http.HandlerFunc(s.renameWorkspace)))
	mux.Handle("GET /api/workspace/members", s.requirePanel(http.HandlerFunc(s.listMembers)))
	mux.Handle("PUT /api/workspace/members/{user_id}", s.requireAdmin(http.HandlerFunc(s.updateMember)))
	mux.Handle("DELETE /api/workspace/members/{user_id}", s.requireAdmin(http.HandlerFunc(s.removeMember)))
	mux.Handle("POST /api/workspace/members/{user_id}/password-link", s.requireAdmin(http.HandlerFunc(s.memberPasswordLink)))
	mux.Handle("POST /api/workspace/invites", s.requireAdmin(http.HandlerFunc(s.createInvite)))
	mux.Handle("DELETE /api/workspace/invites/{id}", s.requireAdmin(http.HandlerFunc(s.revokeInvite)))
	// Quem abre um link de convite ou de senha ainda não tem login: o próprio link autentica.
	mux.HandleFunc("POST /api/invites/lookup", s.lookupInvite)
	mux.HandleFunc("POST /api/invites/accept", s.acceptInvite)
	mux.HandleFunc("POST /api/password-links/lookup", s.lookupPasswordLink)
	mux.HandleFunc("POST /api/password-links/use", s.usePasswordLink)

	mux.Handle("GET /api/providers", protected(s.listProviders))
	mux.Handle("POST /api/voices/preview", protected(s.previewVoice))
	mux.Handle("GET /api/voices/library", protected(s.listVoiceLibrary))
	mux.Handle("GET /api/agents", protected(s.listAgents))
	mux.Handle("POST /api/agents", protected(s.createAgent))
	mux.Handle("GET /api/agents/{id}", protected(s.getAgent))
	mux.Handle("PUT /api/agents/{id}", protected(s.updateAgent))
	mux.Handle("PATCH /api/agents/{id}", protected(s.updateAgent))
	mux.Handle("POST /api/agents/{id}/publish", protected(s.publishAgent))
	mux.Handle("GET /api/agents/{id}/versions", protected(s.listVersions))
	mux.Handle("GET /api/agents/{id}/versions/{version_id}/compare", protected(s.compareVersion))
	mux.Handle("GET /api/agents/{id}/history", protected(s.versionHistory))
	mux.Handle("POST /api/agents/{id}/versioning/enable", protected(s.enableVersioning))
	mux.Handle("POST /api/agents/{id}/duplicate", protected(s.duplicateAgent))
	mux.Handle("GET /api/agents/{id}/branches", protected(s.listBranches))
	mux.Handle("POST /api/agents/{id}/branches", protected(s.createBranch))
	mux.Handle("GET /api/agents/{id}/branches/{branch_id}", protected(s.getBranch))
	mux.Handle("PUT /api/agents/{id}/branches/{branch_id}", protected(s.updateBranch))
	mux.Handle("PATCH /api/agents/{id}/branches/{branch_id}", protected(s.updateBranch))
	mux.Handle("DELETE /api/agents/{id}/branches/{branch_id}/draft", protected(s.deleteBranchDraft))
	mux.Handle("POST /api/agents/{id}/branches/{branch_id}/preview-merge", protected(s.previewMergeBranch))
	mux.Handle("POST /api/agents/{id}/branches/{branch_id}/merge", protected(s.mergeBranch))
	mux.Handle("POST /api/agents/{id}/branches/{branch_id}/preview-rebase", protected(s.previewRebaseBranch))
	mux.Handle("POST /api/agents/{id}/branches/{branch_id}/rebase", protected(s.rebaseBranch))
	mux.Handle("GET /api/agents/{id}/deployments", protected(s.listBranches))
	mux.Handle("POST /api/agents/{id}/deployments", protected(s.deployTraffic))
	mux.Handle("POST /api/agents/{id}/initiation-webhook/test", protected(s.testInitiationWebhook))

	// Tokens de API (gestão só pelo painel, por administradores) e servidor MCP
	mux.Handle("GET /api/tokens", s.requireAdmin(http.HandlerFunc(s.listAPITokens)))
	mux.Handle("POST /api/tokens", s.requireAdmin(http.HandlerFunc(s.createAPIToken)))
	mux.Handle("DELETE /api/tokens/{id}", s.requireAdmin(http.HandlerFunc(s.revokeAPIToken)))
	mux.HandleFunc("POST /api/mcp", s.handleMCP)

	// Integração com o Langfuse (observabilidade), só pelo painel, por administradores
	mux.Handle("GET /api/integrations/langfuse", s.requireAdmin(http.HandlerFunc(s.getLangfuse)))
	mux.Handle("PUT /api/integrations/langfuse", s.requireAdmin(http.HandlerFunc(s.saveLangfuse)))
	mux.Handle("POST /api/integrations/langfuse/test", s.requireAdmin(http.HandlerFunc(s.testLangfuse)))
	mux.Handle("POST /api/integrations/langfuse/send", s.requireAdmin(http.HandlerFunc(s.sendLangfuse)))

	// Ferramentas (Tools) da Organization
	// Segredos e conexões de autenticação: a lista (sem valores) é de leitura geral; escrever é só
	// pelo painel, por administradores.
	mux.Handle("GET /api/secrets", protected(s.listSecrets))
	mux.Handle("POST /api/secrets", s.requireAdmin(http.HandlerFunc(s.createSecret)))
	mux.Handle("PUT /api/secrets/{id}", s.requireAdmin(http.HandlerFunc(s.updateSecret)))
	mux.Handle("DELETE /api/secrets/{id}", s.requireAdmin(http.HandlerFunc(s.deleteSecret)))
	mux.Handle("GET /api/auth-connections", protected(s.listAuthConnections))
	mux.Handle("POST /api/auth-connections", s.requireAdmin(http.HandlerFunc(s.createAuthConnection)))
	mux.Handle("PUT /api/auth-connections/{id}", s.requireAdmin(http.HandlerFunc(s.updateAuthConnection)))
	mux.Handle("DELETE /api/auth-connections/{id}", s.requireAdmin(http.HandlerFunc(s.deleteAuthConnection)))

	mux.Handle("GET /api/tools", protected(s.listTools))
	mux.Handle("POST /api/tools", protected(s.createTool))
	mux.Handle("POST /api/tools/mcp/discover", protected(s.discoverMCPTools))
	mux.Handle("GET /api/tools/{id}", protected(s.getTool))
	mux.Handle("PUT /api/tools/{id}", protected(s.updateTool))
	mux.Handle("DELETE /api/tools/{id}", protected(s.deleteTool))
	mux.Handle("POST /api/tools/{id}/test", protected(s.testTool))
	mux.Handle("GET /api/tools/{id}/executions", protected(s.toolExecutions))
	mux.Handle("GET /api/tools/{id}/stats", protected(s.toolStats))

	// Procedures do Agent (Draft)
	mux.Handle("GET /api/agents/{id}/procedures", protected(s.listProcedures))
	mux.Handle("POST /api/agents/{id}/procedures", protected(s.createProcedure))
	mux.Handle("POST /api/agents/{id}/procedures/import-sop", protected(s.importSOPProcedures))
	mux.Handle("GET /api/agents/{id}/procedures/{proc_id}", protected(s.getProcedure))
	mux.Handle("PUT /api/agents/{id}/procedures/{proc_id}", protected(s.updateProcedure))
	mux.Handle("DELETE /api/agents/{id}/procedures/{proc_id}", protected(s.deleteProcedure))

	// Bases de Conhecimento (Knowledge Bases) da Organization
	mux.Handle("GET /api/knowledge-bases", protected(s.listKnowledgeBases))
	mux.Handle("POST /api/knowledge-bases", protected(s.createKnowledgeBase))
	mux.Handle("GET /api/knowledge-bases/{id}", protected(s.getKnowledgeBase))
	mux.Handle("PUT /api/knowledge-bases/{id}", protected(s.updateKnowledgeBase))
	mux.Handle("DELETE /api/knowledge-bases/{id}", protected(s.deleteKnowledgeBase))
	mux.Handle("POST /api/knowledge-bases/{id}/documents", protected(s.addDocument))
	mux.Handle("POST /api/knowledge-bases/{id}/search", protected(s.searchKnowledgeBase))
	mux.Handle("DELETE /api/knowledge-bases/{id}/documents/{doc_id}", protected(s.deleteDocument))

	// Dashboard e Histórico de Conversas
	mux.Handle("GET /api/dashboard", protected(s.getDashboard))
	mux.Handle("GET /api/conversations", protected(s.listConversations))
	mux.Handle("GET /api/conversations/live", protected(s.listLiveCalls))
	mux.Handle("POST /api/conversations/{id}/commands", protected(s.sendLiveCommand))
	mux.Handle("GET /api/conversations/{id}", protected(s.getConversation))
	mux.Handle("GET /api/conversations/{id}/audio", protected(s.getConversationAudio))
	mux.Handle("POST /api/conversations/{id}/analysis/run", protected(s.rerunConversationAnalysis))
	mux.Handle("PUT /api/conversations/{id}/review", protected(s.saveConversationReview))

	// Gerenciamento de Números de Telefone (DIDs da Organization)
	mux.Handle("GET /api/phone-numbers", protected(s.listPhoneNumbers))
	mux.Handle("POST /api/phone-numbers", protected(s.createPhoneNumber))
	mux.Handle("POST /api/phone-numbers/twilio/available", protected(s.listTwilioAvailableNumbers))
	mux.Handle("PUT /api/phone-numbers/{id}", protected(s.updatePhoneNumber))
	mux.Handle("DELETE /api/phone-numbers/{id}", protected(s.deletePhoneNumber))
	mux.Handle("GET /api/phone-numbers/sip", protected(s.sipInfo))
	mux.Handle("POST /api/phone-numbers/sip/resolve", protected(s.sipResolveSources))
	mux.Handle("GET /api/phone-numbers/sip/events", protected(s.sipEvents))

	// Telefonia SIP (Jambonz Ingress)
	mux.HandleFunc("POST /api/telephony/jambonz/webhook", s.handleJambonzWebhook)
	mux.HandleFunc("POST /api/telephony/jambonz/status", s.handleJambonzStatus)
	if s.Runtime != nil {
		mux.HandleFunc("GET /ws/telephony/jambonz/audio", s.handleJambonzAudioWS)
	}

	// Telefonia Twilio (Twilio Voice & Media Streams Ingress)
	mux.HandleFunc("POST /api/telephony/twilio/webhook", s.handleTwilioWebhook)
	mux.HandleFunc("POST /api/telephony/twilio/status", s.handleTwilioStatus)
	if s.Runtime != nil {
		mux.HandleFunc("GET /ws/telephony/twilio/audio", s.handleTwilioAudioWS)
	}

	// WebSocket de voz do navegador
	if s.Runtime != nil {
		mux.HandleFunc("GET /ws/conversations/{agent_id}", s.requireSameOrigin(s.Runtime.ServeWS))
		mux.HandleFunc("GET /ws/conversations/{id}/monitor", s.monitorCall)
	}

	// API compatível com a da ElevenLabs (/v1/…), só com token de API; ver elcompat_auth.go
	s.registerELCompat(mux)

	return s.logRequests(s.mux)
}

func (s *Server) logRequests(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		rec := &statusRecorder{ResponseWriter: w, status: 200}
		next.ServeHTTP(rec, r)
		s.Log.Info("http_request", "method", r.Method, "path", r.URL.Path,
			"status", rec.status, "duration_ms", time.Since(start).Milliseconds())
	})
}

type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (r *statusRecorder) WriteHeader(code int) {
	r.status = code
	r.ResponseWriter.WriteHeader(code)
}

// Unwrap permite que http.ResponseController (e upgrades de WebSocket) alcancem o writer original.
func (r *statusRecorder) Unwrap() http.ResponseWriter { return r.ResponseWriter }

func writeJSON(w http.ResponseWriter, status int, v any) {
	if iw, ok := w.(*idWriter); ok {
		v = encodeIDs(v, iw.kind)
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}

func (s *Server) internalError(w http.ResponseWriter, r *http.Request, err error) {
	s.Log.Error("internal_error", "path", r.URL.Path, "error", err)
	writeError(w, http.StatusInternalServerError, "erro interno")
}

func decode(w http.ResponseWriter, r *http.Request, v any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		writeError(w, http.StatusBadRequest, "JSON invÃ¡lido: "+err.Error())
		return false
	}
	return true
}

var uuidRe = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

func isUUID(s string) bool { return uuidRe.MatchString(s) }

// notFoundOr responde 404 para ErrNotFound e 500 para o resto.
func (s *Server) notFoundOr(w http.ResponseWriter, r *http.Request, err error) {
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "nÃ£o encontrado")
		return
	}
	s.internalError(w, r, err)
}
