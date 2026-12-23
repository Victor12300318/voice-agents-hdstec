package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/coder/websocket"

	"voiceagent/internal/auth"
	"voiceagent/internal/ids"
	"voiceagent/internal/runtime"
	"voiceagent/internal/store"
)

const (
	monitorPingEvery    = 25 * time.Second
	monitorWriteTimeout = 10 * time.Second
)

// agentNames devolve o nome dos Agents da organização, numa única consulta.
func (s *Server) agentNames(ctx context.Context, orgID string) map[string]string {
	names := map[string]string{}
	list, err := s.Store.ListAgents(ctx, orgID)
	if err != nil {
		s.Log.Error("live_agent_names_failed", "error", err)
		return names
	}
	for _, a := range list {
		names[a.ID] = a.Name
	}
	return names
}

// listLiveCalls devolve as chamadas que estão acontecendo agora na organização.
func (s *Server) listLiveCalls(w http.ResponseWriter, r *http.Request) {
	orgID := auth.FromContext(r.Context()).OrganizationID
	calls := []runtime.LiveCall{}
	if s.Runtime != nil {
		calls = s.Runtime.Live().List(orgID)
	}
	if len(calls) > 0 {
		names := s.agentNames(r.Context(), orgID)
		for i := range calls {
			calls[i].AgentName = names[calls[i].AgentID]
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"calls": calls})
}

// monitorCall é o WebSocket de acompanhamento de uma chamada ao vivo (só leitura, servidor -> cliente).
func (s *Server) monitorCall(w http.ResponseWriter, r *http.Request) {
	// Com cookie, só o próprio painel pode abrir o socket (o navegador anexa o cookie sozinho em
	// qualquer site). Com token no cabeçalho Authorization nenhum site de terceiros consegue forjar
	// a requisição, então a origem não importa.
	if r.Header.Get("Authorization") == "" && !s.sameOrigin(r) {
		writeError(w, http.StatusForbidden, "origem não permitida")
		return
	}
	a, ok := s.authenticate(r)
	if !ok {
		writeError(w, http.StatusUnauthorized, "não autenticado")
		return
	}
	if s.Runtime == nil {
		writeError(w, http.StatusNotFound, "chamada não encontrada ao vivo")
		return
	}
	orgID := a.sess.OrganizationID
	convID := r.PathValue("id")
	snap, sub, err := s.Runtime.Live().Subscribe(orgID, convID)
	switch {
	case errors.Is(err, runtime.ErrLiveNotFound):
		writeError(w, http.StatusNotFound, "essa chamada não está ao vivo")
		return
	case errors.Is(err, runtime.ErrLiveTooManyMonitors):
		writeError(w, http.StatusTooManyRequests, "esta chamada já está sendo acompanhada pelo número máximo de pessoas (10)")
		return
	case err != nil:
		s.internalError(w, r, err)
		return
	}
	defer sub.Unsubscribe()

	// A origem já foi conferida acima (sameOrigin), com tolerância aos proxies da frente.
	conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true})
	if err != nil {
		return // Accept já respondeu
	}
	defer conn.CloseNow()

	// CloseRead mantém uma leitura rodando (responde pings/pongs e detecta a saída do cliente).
	ctx := conn.CloseRead(r.Context())
	write := func(v any) error {
		b, err := json.Marshal(v)
		if err != nil {
			return err
		}
		wctx, cancel := context.WithTimeout(ctx, monitorWriteTimeout)
		defer cancel()
		return conn.Write(wctx, websocket.MessageText, b)
	}

	call := snap.Call
	call.AgentName = s.agentNames(ctx, orgID)[call.AgentID]
	if err := write(map[string]any{
		"type":      "snapshot",
		"call":      encodeLiveCall(call),
		"events":    nonNilEvents(snap.Events),
		"truncated": snap.Truncated,
	}); err != nil {
		return
	}

	ping := time.NewTicker(monitorPingEvery)
	defer ping.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case ev, open := <-sub.C:
			if !open {
				out := sub.Outcome()
				if out.Slow {
					_ = conn.Close(websocket.StatusTryAgainLater, "acompanhamento lento demais; reconecte")
					return
				}
				if err := write(map[string]any{"type": "ended", "status": out.Status, "reason": out.Reason}); err != nil {
					return
				}
				_ = conn.Close(websocket.StatusNormalClosure, "chamada encerrada")
				return
			}
			if err := write(map[string]any{"type": "event", "event": ev}); err != nil {
				return
			}
		case <-ping.C:
			pctx, cancel := context.WithTimeout(ctx, monitorWriteTimeout)
			err := conn.Ping(pctx)
			cancel()
			if err != nil {
				return
			}
		}
	}
}

// commandActor diz quem mandou o comando, para a linha do tempo da chamada. Nunca devolve e-mail
// nem valor de token: esses eventos podem sair da plataforma (webhook pós-chamada, Langfuse).
func commandActor(a apiAuth) runtime.LiveActor {
	if a.viaToken {
		name := strings.TrimSpace(strings.TrimPrefix(a.sess.Email, "token:"))
		if name == "" || strings.Contains(name, "@") {
			name = "token de API"
		}
		return runtime.LiveActor{Type: "token", Name: name}
	}
	name := strings.TrimSpace(a.sess.Name)
	if name == "" || strings.Contains(name, "@") {
		name = "administrador"
	}
	return runtime.LiveActor{Type: "user", Name: name}
}

// sendLiveCommand é o POST /api/conversations/{id}/commands: age numa chamada em andamento
// (encerrar ou transferir para um número configurado). Cookie: só administrador. Token: só com
// escopo de escrita (somente leitura já foi barrado pelo middleware).
func (s *Server) sendLiveCommand(w http.ResponseWriter, r *http.Request) {
	a, ok := s.authenticate(r)
	if !ok {
		writeError(w, http.StatusUnauthorized, "não autenticado")
		return
	}
	if !a.viaToken && a.sess.Role != store.RoleAdmin {
		writeError(w, http.StatusForbidden, "só administradores do workspace podem enviar comandos a uma chamada")
		return
	}
	var req struct {
		CommandType string                     `json:"command_type"`
		Parameters  map[string]json.RawMessage `json:"parameters"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "corpo inválido: envie JSON com command_type")
		return
	}
	cmd := runtime.LiveCommand{Type: req.CommandType, Actor: commandActor(a)}
	switch req.CommandType {
	case runtime.CommandEndCall:
	case runtime.CommandTransferToNumber:
		n, err := strconv.ParseInt(strings.TrimSpace(string(req.Parameters["rule_index"])), 10, 32)
		if err != nil || n < 0 {
			writeError(w, http.StatusBadRequest, "parameters.rule_index deve ser um número inteiro maior ou igual a zero")
			return
		}
		cmd.RuleIndex = int(n)
	case runtime.CommandContextualUpdate:
		writeError(w, http.StatusUnprocessableEntity, "o comando contextual_update ainda não está disponível")
		return
	default:
		writeError(w, http.StatusBadRequest, "command_type desconhecido; use end_call ou transfer_to_number")
		return
	}
	if s.Runtime == nil {
		writeError(w, http.StatusConflict, "esta chamada não está em andamento")
		return
	}
	convID := r.PathValue("id")
	res, err := s.Runtime.Live().Command(r.Context(), a.sess.OrganizationID, convID, cmd)
	if err != nil {
		var ce *runtime.CommandError
		msg := err.Error()
		if errors.As(err, &ce) {
			msg = ce.Msg
		}
		switch {
		case errors.Is(err, runtime.ErrLiveNotFound):
			writeError(w, http.StatusConflict, "esta chamada não está em andamento")
		case errors.Is(err, runtime.ErrLiveNotReady), errors.Is(err, runtime.ErrCommandUnavailable):
			writeError(w, http.StatusUnprocessableEntity, msg)
		case errors.Is(err, runtime.ErrCommandTimeout):
			writeError(w, http.StatusGatewayTimeout, msg)
		case errors.Is(err, runtime.ErrCommandFailed):
			writeError(w, http.StatusBadGateway, msg)
		default:
			s.internalError(w, r, err)
		}
		return
	}
	s.Log.Info("live_command", "conversation_id", convID, "command", cmd.Type, "actor_type", cmd.Actor.Type)
	out := map[string]any{"status": "accepted", "command_type": cmd.Type}
	if cmd.Type == runtime.CommandTransferToNumber {
		out["destination"] = res.Destination
	}
	writeJSON(w, http.StatusAccepted, out)
}

func nonNilEvents(evs []runtime.LiveEvent) []runtime.LiveEvent {
	if evs == nil {
		return []runtime.LiveEvent{}
	}
	return evs
}

// encodeLiveCall troca os UUIDs pelos IDs com prefixo, como as rotas REST. Os frames do WebSocket
// não passam pelo writeJSON.
func encodeLiveCall(c runtime.LiveCall) runtime.LiveCall {
	c.ConversationID = ids.Encode(ids.Conversation, c.ConversationID)
	c.AgentID = ids.Encode(ids.Agent, c.AgentID)
	return c
}
