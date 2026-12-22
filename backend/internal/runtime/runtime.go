// Package runtime gerencia as Conversations ativas: conexão WebSocket com o navegador,
// sessão com o Voice Provider, variáveis, transcrições e interrupções.
package runtime

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"

	"voiceagent/internal/auth"
	"voiceagent/internal/guardian"
	"voiceagent/internal/knowledge"
	"voiceagent/internal/storage"
	"voiceagent/internal/store"
	"voiceagent/internal/variables"
	"voiceagent/internal/voice"
)

type initiationPrefetchEntry struct {
	done chan struct{}
	res  variables.InitiationResult
	err  error
}

type prewarmCallEntry struct {
	done chan struct{}
	ps   *preparedSession
	err  error
}

type Runtime struct {
	Store        *store.Store
	Voices       *voice.Registry
	Sessions     *auth.Sessions
	Storage      *storage.Storage
	HTTPClient   *http.Client
	Guardian     *guardian.Evaluator
	PostCall     *PostCallAnalyzer
	Knowledge    *knowledge.Service
	Log          *slog.Logger
	prefetchMu   sync.Mutex
	prefetchByID map[string]*initiationPrefetchEntry
	prewarmByID  map[string]*prewarmCallEntry
	liveOnce     sync.Once
	live         *LiveHub
}

// PrewarmCall prepara antecipadamente o Initiation Webhook, prompt, procedures, MCP tools e
// a conexão WebSocket com o Voice Provider (incluindo disparo da FirstMessage) já durante o
// webhook HTTP inicial da Twilio/Jambonz, eliminando o tempo morto quando o Media Stream conecta.
func (rt *Runtime) PrewarmCall(
	callSid, orgID, agentID, callerID, calledNumber string,
	cfg store.AgentConfig,
	prov voice.Provider,
) {
	if rt == nil || callSid == "" || prov == nil {
		return
	}
	rt.prefetchMu.Lock()
	if rt.prewarmByID == nil {
		rt.prewarmByID = make(map[string]*prewarmCallEntry)
	}
	if _, exists := rt.prewarmByID[callSid]; exists {
		rt.prefetchMu.Unlock()
		return
	}
	entry := &prewarmCallEntry{done: make(chan struct{})}
	rt.prewarmByID[callSid] = entry
	rt.prefetchMu.Unlock()

	go func() {
		lifeCtx, cancelLife := context.WithCancel(context.Background())
		setupTimer := time.AfterFunc(15*time.Second, cancelLife)
		ps, err := rt.prepareSession(lifeCtx, time.Now(), orgID, agentID, callSid, callerID, calledNumber, callSid, cfg, prov, true)
		setupTimer.Stop()
		if err != nil {
			cancelLife()
		} else if ps != nil {
			ps.cancelLifetime = cancelLife
		}

		entry.ps = ps
		entry.err = err
		close(entry.done)

		// Se o Media Stream WebSocket não consumir em até 20s (ex: desistência no toque), fecha recursos sem vazar
		time.AfterFunc(20*time.Second, func() {
			var orphan *preparedSession
			rt.prefetchMu.Lock()
			if cur, ok := rt.prewarmByID[callSid]; ok && cur == entry {
				delete(rt.prewarmByID, callSid)
				orphan = cur.ps
			}
			rt.prefetchMu.Unlock()
			if orphan != nil {
				orphan.cleanup()
			}
		})
	}()
}

// PrewarmReady devolve um canal que fecha quando a sessão pré-aquecida desta chamada está pronta
// (ou falhou). Sem pré-aquecimento em andamento, devolve um canal já fechado.
func (rt *Runtime) PrewarmReady(callSid string) <-chan struct{} {
	rt.prefetchMu.Lock()
	defer rt.prefetchMu.Unlock()
	if entry, ok := rt.prewarmByID[callSid]; ok {
		return entry.done
	}
	done := make(chan struct{})
	close(done)
	return done
}

// WaitPrewarm espera a sessão pré-aquecida desta chamada ficar pronta (ou falhar), no máximo max.
// A telefonia usa isto para só atender quando o Agent já pode falar: quem liga ouve o toque de
// chamada em vez de silêncio. Devolve false se o tempo acabou ou o pedido foi cancelado.
func (rt *Runtime) WaitPrewarm(ctx context.Context, callSid string, max time.Duration) bool {
	if rt == nil || callSid == "" {
		return false
	}
	timer := time.NewTimer(max)
	defer timer.Stop()
	select {
	case <-rt.PrewarmReady(callSid):
		return true
	case <-timer.C:
		return false
	case <-ctx.Done():
		return false
	}
}

func (rt *Runtime) consumePrewarmedCall(ctx context.Context, callSid string) (*preparedSession, bool, error) {
	if rt == nil || callSid == "" {
		return nil, false, nil
	}
	rt.prefetchMu.Lock()
	entry, ok := rt.prewarmByID[callSid]
	if ok {
		delete(rt.prewarmByID, callSid)
	}
	rt.prefetchMu.Unlock()
	if !ok {
		return nil, false, nil
	}
	select {
	case <-entry.done:
		return entry.ps, true, entry.err
	case <-ctx.Done():
		go func() {
			<-entry.done
			if entry.ps != nil {
				entry.ps.cleanup()
			}
		}()
		return nil, true, ctx.Err()
	}
}

// PrefetchInitiation dispara em paralelo a busca do Initiation Webhook durante o ringing/conexão da Twilio
// (conforme a especificação Twilio Personalization da ElevenLabs), para que os dados já estejam prontos
// quando o Media Stream WebSocket abrir.
func (rt *Runtime) PrefetchInitiation(
	callSid, agentID, callerID, calledNumber string,
	cfg store.AgentConfig,
) {
	if rt == nil || callSid == "" || cfg.InitiationWebhookURL == "" {
		return
	}
	rt.prefetchMu.Lock()
	if rt.prefetchByID == nil {
		rt.prefetchByID = make(map[string]*initiationPrefetchEntry)
	}
	if _, exists := rt.prefetchByID[callSid]; exists {
		rt.prefetchMu.Unlock()
		return
	}
	entry := &initiationPrefetchEntry{done: make(chan struct{})}
	rt.prefetchByID[callSid] = entry
	rt.prefetchMu.Unlock()

	go func() {
		timeout := time.Duration(cfg.InitiationWebhookTimeout) * time.Millisecond
		if timeout <= 0 {
			timeout = 3 * time.Second
		}
		client := rt.HTTPClient
		if client == nil {
			client = http.DefaultClient
		}
		res, err := variables.FetchInitiationData(
			context.Background(),
			client,
			cfg.InitiationWebhookURL,
			timeout,
			variables.InitiationRequest{
				CallerID:       callerID,
				AgentID:        agentID,
				CalledNumber:   calledNumber,
				CallSid:        callSid,
				ConversationID: callSid,
				Caller:         callerID,
				Metadata:       map[string]any{},
			},
			cfg.Variables,
		)
		entry.res = res
		entry.err = err
		close(entry.done)

		// Limpa a entrada após 30s caso o WebSocket não consuma
		time.AfterFunc(30*time.Second, func() {
			rt.prefetchMu.Lock()
			delete(rt.prefetchByID, callSid)
			rt.prefetchMu.Unlock()
		})
	}()
}

func (rt *Runtime) consumePrefetchedInitiation(ctx context.Context, callSid string) (variables.InitiationResult, bool, error) {
	if callSid == "" {
		return variables.InitiationResult{}, false, nil
	}
	rt.prefetchMu.Lock()
	entry, ok := rt.prefetchByID[callSid]
	if ok {
		delete(rt.prefetchByID, callSid)
	}
	rt.prefetchMu.Unlock()
	if !ok {
		return variables.InitiationResult{}, false, nil
	}
	select {
	case <-entry.done:
		return entry.res, true, entry.err
	case <-ctx.Done():
		return variables.InitiationResult{}, true, ctx.Err()
	}
}

type clientMessage struct {
	Type string `json:"type"` // hangup
}

type ServerMessage struct {
	Type             string            `json:"type"`
	ConversationID   string            `json:"conversation_id,omitempty"`
	InputSampleRate  int               `json:"input_sample_rate,omitempty"`
	OutputSampleRate int               `json:"output_sample_rate,omitempty"`
	Text             string            `json:"text,omitempty"`
	Reason           string            `json:"reason,omitempty"`
	Message          string            `json:"message,omitempty"`
	Variables        map[string]string `json:"variables,omitempty"`
	CostUSD          float64           `json:"cost_usd,omitempty"`
	CostBRL          float64           `json:"cost_brl,omitempty"`
}

type serverMessage = ServerMessage

// ServeWS atende o WebSocket de voz do navegador:
// GET /ws/conversations/{agent_id}?version=draft|latest|<int>&caller=<string>
func (rt *Runtime) ServeWS(w http.ResponseWriter, r *http.Request) {
	if rt.Log == nil {
		rt.Log = slog.Default()
	}
	// 1. Autenticação via cookie de sessão
	c, err := r.Cookie(auth.CookieName)
	if err != nil {
		http.Error(w, "não autenticado", http.StatusUnauthorized)
		return
	}
	userSess, err := rt.Sessions.Get(r.Context(), c.Value)
	if err != nil {
		http.Error(w, "sessão inválida", http.StatusUnauthorized)
		return
	}
	// Mesma conferência das rotas da API: o User precisa continuar no workspace da sessão.
	access, err := rt.Store.SessionAccess(r.Context(), userSess.OrganizationID, userSess.UserID)
	if err != nil || !userSess.ValidAfter(access.PasswordChangedAt) {
		http.Error(w, "sessão inválida", http.StatusUnauthorized)
		return
	}

	agentID := r.PathValue("agent_id")
	agent, err := rt.Store.GetAgent(r.Context(), userSess.OrganizationID, agentID)
	if err != nil {
		http.Error(w, "agente não encontrado", http.StatusNotFound)
		return
	}

	// 2. Resolve versão: draft, branch tip, roteamento determinístico de tráfego (latest) ou versão específica (agtvrsn_xxxx / número)
	versionParam := strings.TrimSpace(r.URL.Query().Get("version"))
	branchParam := strings.TrimSpace(r.URL.Query().Get("branch_id"))
	if versionParam == "" && branchParam == "" {
		versionParam = "draft"
	}

	var isTest bool
	var versionID *string
	var cfg store.AgentConfig

	if versionParam == "draft" {
		isTest = true
		cfg, err = rt.Store.DraftConfig(r.Context(), userSess.OrganizationID, agent)
		if err != nil {
			http.Error(w, "erro ao carregar draft", http.StatusInternalServerError)
			return
		}
		liveProcs := cfg.Procedures
		if agent.VersioningEnabled && branchParam != "" {
			if draftCfg, _, dErr := rt.Store.GetBranchDraft(r.Context(), userSess.OrganizationID, agent.ID, branchParam, userSess.UserID); dErr == nil && draftCfg != nil {
				cfg = *draftCfg
			} else if b, bErr := rt.Store.GetBranch(r.Context(), userSess.OrganizationID, agent.ID, branchParam, userSess.UserID); bErr == nil && b.HeadVersionID != nil {
				if hv, vErr := rt.Store.GetVersionByRef(r.Context(), userSess.OrganizationID, agent.ID, *b.HeadVersionID); vErr == nil {
					cfg = hv.Snapshot
				}
			}
			if len(liveProcs) > 0 {
				cfg.Procedures = liveProcs
			}
		}
	} else if branchParam != "" && (versionParam == "" || versionParam == "tip") {
		isTest = false
		b, bErr := rt.Store.GetBranch(r.Context(), userSess.OrganizationID, agent.ID, branchParam, userSess.UserID)
		if bErr != nil || b.HeadVersionID == nil {
			http.Error(w, "branch ou versão da branch não encontrada", http.StatusUnprocessableEntity)
			return
		}
		hv, vErr := rt.Store.GetVersionByRef(r.Context(), userSess.OrganizationID, agent.ID, *b.HeadVersionID)
		if vErr != nil {
			http.Error(w, "versão da branch não encontrada", http.StatusUnprocessableEntity)
			return
		}
		versionID = &hv.ID
		cfg = hv.Snapshot
		if len(cfg.Procedures) == 0 {
			if draftCfg, dErr := rt.Store.DraftConfig(r.Context(), userSess.OrganizationID, agent); dErr == nil && len(draftCfg.Procedures) > 0 {
				cfg.Procedures = draftCfg.Procedures
			}
		}
	} else {
		isTest = false
		if versionParam == "latest" {
			routingKey := r.URL.Query().Get("caller")
			if routingKey == "" {
				routingKey = time.Now().Format(time.RFC3339Nano)
			}
			var rErr error
			cfg, versionID, _, rErr = rt.Store.RouteVersionForConversation(r.Context(), userSess.OrganizationID, agent, routingKey)
			if rErr != nil || versionID == nil {
				http.Error(w, "nenhuma versão publicada disponível para este agente", http.StatusUnprocessableEntity)
				return
			}
		} else {
			v, vErr := rt.Store.GetVersionByRef(r.Context(), userSess.OrganizationID, agent.ID, versionParam)
			if vErr != nil {
				http.Error(w, "nenhuma versão publicada disponível para este agente", http.StatusUnprocessableEntity)
				return
			}
			versionID = &v.ID
			cfg = v.Snapshot
		}
		if len(cfg.Procedures) == 0 {
			if draftCfg, dErr := rt.Store.DraftConfig(r.Context(), userSess.OrganizationID, agent); dErr == nil && len(draftCfg.Procedures) > 0 {
				cfg.Procedures = draftCfg.Procedures
			}
		}
	}

	// Agente precisa estar ativo para conversas não-teste
	if !isTest && !agent.Active {
		http.Error(w, "agente inativo", http.StatusForbidden)
		return
	}

	// Validação mínima de prontidão
	if cfg.Provider == "" {
		http.Error(w, "agente não possui Voice Provider configurado", http.StatusUnprocessableEntity)
		return
	}
	prov, err := rt.Voices.Get(cfg.Provider)
	if err != nil {
		http.Error(w, "Voice Provider indisponível", http.StatusUnprocessableEntity)
		return
	}

	// 3. Aceita conexão WebSocket
	// A origem é conferida antes, na rota (api.requireSameOrigin): aqui o Host pode já ter passado
	// por proxies, então a conferência padrão da biblioteca recusaria o próprio painel.
	ws, err := websocket.Accept(w, r, &websocket.AcceptOptions{
		InsecureSkipVerify: true,
	})
	if err != nil {
		rt.Log.Error("ws_accept_error", "error", err)
		return
	}
	defer ws.Close(websocket.StatusInternalError, "fechando")

	// Permite chunks de áudio de até 10 MB sem estourar o limite padrão de 32 KB
	ws.SetReadLimit(10 * 1024 * 1024)

	caller := r.URL.Query().Get("caller")
	rt.runSession(r.Context(), ws, userSess.OrganizationID, agent.ID, versionID, isTest, cfg, prov, caller)
}

func (rt *Runtime) getSpecificVersion(ctx context.Context, orgID, agentID string, version int) (store.AgentVersion, error) {
	var v store.AgentVersion
	var raw []byte
	err := rt.Store.Pool.QueryRow(ctx, `
		SELECT id, agent_id, version, snapshot, published_by, created_at
		FROM agent_versions
		WHERE organization_id=$1 AND agent_id=$2 AND version=$3`, orgID, agentID, version).
		Scan(&v.ID, &v.AgentID, &v.Version, &raw, &v.PublishedBy, &v.CreatedAt)
	if err != nil {
		return v, err
	}
	return v, json.Unmarshal(raw, &v.Snapshot)
}
