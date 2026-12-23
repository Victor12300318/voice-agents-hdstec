package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/coder/websocket"

	"voiceagent/internal/runtime"
)

const (
	// elMaxInFlight limita os comandos em andamento por socket (uma transferência leva até ~20 s).
	elMaxInFlight = 4
	elReadLimit   = 8 << 10
)

// elMonitor é GET /v1/convai/conversations/{conversation_id}/monitor: o mesmo acompanhamento da
// rota nativa (mesma inscrição no hub, mesmos limites), com os eventos traduzidos para o formato da
// ElevenLabs (runtime.ELTranslator) e os comandos no formato {"command_type","parameters"}.
// Só token de API (xi-api-key ou Bearer); cookie nunca vale aqui.
func (s *Server) elMonitor(w http.ResponseWriter, r *http.Request) {
	a, token, ok := s.elAuthenticate(r)
	if !ok {
		writeELError(w, http.StatusUnauthorized, "invalid_api_key", "chave de API inválida ou ausente: envie um token de API no cabeçalho xi-api-key")
		return
	}
	convID, ok := elID(r.PathValue("conversation_id"))
	if !ok {
		writeELError(w, http.StatusNotFound, "conversation_not_found", "essa chamada não está ao vivo")
		return
	}
	orgID := a.sess.OrganizationID
	snap, sub, err := s.Runtime.Live().Subscribe(orgID, convID)
	switch {
	case errors.Is(err, runtime.ErrLiveNotFound):
		writeELError(w, http.StatusNotFound, "conversation_not_found", "essa chamada não está ao vivo")
		return
	case errors.Is(err, runtime.ErrLiveTooManyMonitors):
		writeELError(w, http.StatusTooManyRequests, "too_many_monitors", "esta chamada já está sendo acompanhada pelo número máximo de pessoas (10)")
		return
	case err != nil:
		s.internalError(w, r, err)
		return
	}
	defer sub.Unsubscribe()

	// Sem cookie não há risco de requisição forjada por outro site: a origem não importa.
	conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true})
	if err != nil {
		return // Accept já respondeu
	}
	defer conn.CloseNow()
	conn.SetReadLimit(elReadLimit)

	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()

	// Todas as escritas no socket acontecem neste laço (uma goroutine só); os comandos, que rodam
	// em goroutines próprias, devolvem o erro por errCh.
	write := func(v any) error {
		b, err := json.Marshal(v)
		if err != nil {
			return err
		}
		wctx, wcancel := context.WithTimeout(ctx, monitorWriteTimeout)
		defer wcancel()
		return conn.Write(wctx, websocket.MessageText, b)
	}
	writeAll := func(frames []runtime.ELFrame) error {
		for _, f := range frames {
			if err := write(f); err != nil {
				return err
			}
		}
		return nil
	}

	errCh := make(chan runtime.ELFrame, 16)
	reply := func(code, msg string) {
		select {
		case errCh <- runtime.ELErrorFrame(code, msg, time.Now()):
		default: // fila de erros cheia: o cliente já tem muito o que ler
		}
	}
	inflight := make(chan struct{}, elMaxInFlight)
	go func() {
		defer cancel()
		for {
			typ, data, err := conn.Read(ctx)
			if err != nil {
				return
			}
			if typ != websocket.MessageText {
				reply("invalid_command", "comando inválido: envie um quadro de texto com JSON")
				continue
			}
			select {
			case inflight <- struct{}{}:
				go func() {
					defer func() { <-inflight }()
					s.elRunCommand(ctx, orgID, convID, token, data, reply)
				}()
			default:
				reply("busy", "há comandos demais em andamento nesta chamada; aguarde o anterior terminar")
			}
		}
	}()

	// Histórico traduzido, depois o aviso de que ele acabou.
	tr := runtime.NewELTranslator()
	var frames []runtime.ELFrame
	for _, ev := range snap.Events {
		frames = append(frames, tr.Push(ev)...)
	}
	frames = append(frames, tr.Tick(time.Now())...)
	if err := writeAll(frames); err != nil {
		return
	}
	if err := write(map[string]string{"type": "history_complete"}); err != nil {
		return
	}

	idle := time.NewTimer(time.Hour)
	idle.Stop()
	defer idle.Stop()
	armIdle := func() {
		if at, ok := tr.NextFlush(); ok {
			idle.Reset(max(0, time.Until(at)))
		} else {
			idle.Stop()
		}
	}
	armIdle()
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
				if err := writeAll(tr.Finish(out.Reason, time.Now())); err != nil {
					return
				}
				_ = conn.Close(websocket.StatusNormalClosure, "chamada encerrada")
				return
			}
			if err := writeAll(tr.Push(ev)); err != nil {
				return
			}
			armIdle()
		case <-idle.C:
			if err := writeAll(tr.Tick(time.Now())); err != nil {
				return
			}
			armIdle()
		case f := <-errCh:
			if err := write(f); err != nil {
				return
			}
		case <-ping.C:
			pctx, pcancel := context.WithTimeout(ctx, monitorWriteTimeout)
			err := conn.Ping(pctx)
			pcancel()
			if err != nil {
				return
			}
		}
	}
}

// elRunCommand executa um comando recebido pelo socket. Toda recusa ou falha volta por reply
// (evento "error"): o console mostra "comando enviado" assim que escreve o quadro, então sem esse
// aviso o operador veria sucesso onde nada aconteceu. Sucesso não precisa de resposta privada: o
// monitor_command que a chamada grava chega a todos os monitores como monitoring_system_event.
func (s *Server) elRunCommand(ctx context.Context, orgID, convID, token string, data []byte, reply func(code, msg string)) {
	var req struct {
		CommandType string                     `json:"command_type"`
		Parameters  map[string]json.RawMessage `json:"parameters"`
	}
	if err := json.Unmarshal(data, &req); err != nil || strings.TrimSpace(req.CommandType) == "" {
		reply("invalid_command", `comando inválido: envie JSON no formato {"command_type":"…","parameters":{…}}`)
		return
	}
	// O upgrade é um GET: o middleware de token somente leitura não protege os comandos. O escopo
	// é conferido de novo a cada comando (o token pode ter sido revogado ou trocado de escopo).
	a, ok := s.elAuthFromToken(ctx, token)
	if !ok || a.sess.OrganizationID != orgID {
		reply("invalid_api_key", "token de API inválido ou revogado")
		return
	}
	if a.readOnly {
		reply("read_only", "este token é somente leitura")
		return
	}
	hub := s.Runtime.Live()
	cmd := runtime.LiveCommand{Actor: commandActor(a)}
	switch req.CommandType {
	case runtime.CommandEndCall:
		cmd.Type = runtime.CommandEndCall
	case runtime.CommandTransferToNumber:
		var phone string
		if raw, ok := req.Parameters["phone_number"]; !ok || json.Unmarshal(raw, &phone) != nil || strings.TrimSpace(phone) == "" {
			reply("invalid_command", "transfer_to_number exige parameters.phone_number (texto)")
			return
		}
		meta, ok := hub.CallMeta(orgID, convID)
		if !ok {
			reply("call_not_live", "esta chamada não está em andamento")
			return
		}
		if meta.Status != "active" {
			reply("call_starting", "a chamada ainda está iniciando; tente de novo em instantes")
			return
		}
		targets := meta.Capabilities.TransferTargets
		if len(targets) == 0 {
			reply("transfer_unavailable", "esta chamada não pode ser transferida para um número")
			return
		}
		want := elNormDestination(phone)
		found := -1
		for _, t := range targets {
			if elNormDestination(t.Destination) == want {
				found = t.RuleIndex
				break
			}
		}
		if found < 0 {
			allowed := make([]string, len(targets))
			for i, t := range targets {
				allowed[i] = t.Destination
				if t.Label != "" {
					allowed[i] += " (" + t.Label + ")"
				}
			}
			reply("number_not_allowed", fmt.Sprintf("o número %s não é um dos destinos de transferência configurados no agente. Destinos permitidos: %s",
				strings.TrimSpace(phone), strings.Join(allowed, "; ")))
			return
		}
		cmd.Type, cmd.RuleIndex = runtime.CommandTransferToNumber, found
	case runtime.CommandContextualUpdate:
		reply("not_available", "o comando contextual_update ainda não está disponível")
		return
	case "enable_human_takeover", "send_human_message", "disable_human_takeover":
		reply("not_available", "o comando "+req.CommandType+" ainda não está disponível nesta plataforma")
		return
	default:
		reply("unknown_command", fmt.Sprintf("comando não suportado: %q", req.CommandType))
		return
	}
	if _, err := hub.Command(ctx, orgID, convID, cmd); err != nil {
		code, msg := elCommandError(err)
		if code == "internal_error" {
			s.Log.Error("el_command_failed", "conversation_id", convID, "command", cmd.Type, "error", err)
		}
		reply(code, msg)
		return
	}
	s.Log.Info("live_command", "conversation_id", convID, "command", cmd.Type, "actor_type", cmd.Actor.Type, "via", "elevenlabs_compat")
}

// elCommandError traduz o erro do hub em código e texto para o operador.
func elCommandError(err error) (string, string) {
	msg := err.Error()
	var ce *runtime.CommandError
	if errors.As(err, &ce) {
		msg = ce.Msg
	}
	switch {
	case errors.Is(err, runtime.ErrLiveNotFound):
		return "call_not_live", "esta chamada não está em andamento"
	case errors.Is(err, runtime.ErrLiveNotReady):
		return "call_starting", msg
	case errors.Is(err, runtime.ErrCommandUnavailable):
		return "command_unavailable", msg
	case errors.Is(err, runtime.ErrCommandTimeout):
		return "command_timeout", msg
	case errors.Is(err, runtime.ErrCommandFailed):
		return "command_failed", msg
	}
	return "internal_error", "erro interno ao executar o comando"
}

// elNormDestination normaliza um destino de transferência para comparar: URIs sip:/sips: sem
// diferença de caixa e sem espaços nas pontas; números sem espaços, parênteses e hífens (o "+" do
// início fica).
func elNormDestination(s string) string {
	s = strings.TrimSpace(s)
	if l := strings.ToLower(s); strings.HasPrefix(l, "sip:") || strings.HasPrefix(l, "sips:") {
		return l
	}
	return strings.Map(func(r rune) rune {
		switch r {
		case ' ', '(', ')', '-', '\t':
			return -1
		}
		return r
	}, s)
}
