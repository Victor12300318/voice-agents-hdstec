package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"voiceagent/internal/auth"
	"voiceagent/internal/runtime"
	"voiceagent/internal/store"
	"voiceagent/internal/telephony/sipserver"
)

// validateSIPTrunk exige que um número de tronco SIP tenha ao menos uma proteção: origens
// liberadas (IP, faixa ou domínio do PBX) ou usuário e senha.
func validateSIPTrunk(sources []string, username string, hasPassword bool) ([]string, error) {
	username = strings.TrimSpace(username)
	if username != "" && !hasPassword {
		return nil, fmt.Errorf("informe a senha do tronco SIP")
	}
	clean, err := sipserver.NormalizeSources(sources, username != "")
	if err != nil {
		return nil, err
	}
	if len(clean) == 0 && username == "" {
		return nil, fmt.Errorf("informe o domínio ou IP do PBX, ou um usuário e senha para o tronco")
	}
	return clean, nil
}

// FindNumbers implementa sipserver.App.
func (s *Server) FindNumbers(ctx context.Context, dialed string) ([]sipserver.Number, error) {
	list, err := s.Store.FindSIPNumbers(ctx, dialed)
	return sipNumbers(list), err
}

// FindByUsername implementa sipserver.App.
func (s *Server) FindByUsername(ctx context.Context, username string) ([]sipserver.Number, error) {
	list, err := s.Store.FindSIPNumbersByUsername(ctx, username)
	return sipNumbers(list), err
}

func sipNumbers(list []store.PhoneNumber) []sipserver.Number {
	out := make([]sipserver.Number, 0, len(list))
	for _, p := range list {
		out = append(out, sipserver.Number{
			ID: p.ID, OrgID: p.OrganizationID, E164: p.E164,
			AllowedSources: p.SIPAllowedSources, Username: p.SIPUsername, Password: p.SIPPassword,
		})
	}
	return out
}

// Accept implementa sipserver.App: mesmas regras do ingresso Twilio (agente ativo, versão
// publicada, limites de chamadas), e devolve a sessão pronta para rodar.
func (s *Server) Accept(ctx context.Context, n sipserver.Number, from, callID string) (*sipserver.Call, int, string) {
	phone, err := s.Store.GetPhoneNumber(ctx, n.OrgID, n.ID)
	if err != nil || phone.AgentID == "" {
		return nil, 480, "número sem agente vinculado"
	}
	ag, err := s.Store.GetAgent(ctx, n.OrgID, phone.AgentID)
	if err != nil || !ag.Active {
		return nil, 480, "agente inativo"
	}
	cfg, versionID, err := s.resolveAgentConfigForCall(ctx, n.OrgID, ag, callID)
	if err != nil || versionID == nil {
		return nil, 480, "agente sem versão publicada"
	}
	if s.Runtime == nil {
		return nil, 503, "runtime indisponível"
	}
	if limitErr := s.Runtime.CheckCallLimits(ctx, n.OrgID, ag.ID, cfg, false); limitErr != nil {
		return nil, 486, "limite de chamadas do agente atingido"
	}
	prov, err := s.Voices.Get(cfg.Provider)
	if err != nil {
		return nil, 503, "provedor de voz indisponível"
	}
	s.Runtime.PrewarmCall(callID, n.OrgID, ag.ID, from, phone.E164, cfg, prov)

	cat := prov.Catalog()
	return &sipserver.Call{
		InputRate:  cat.InputSampleRate,
		OutputRate: cat.OutputSampleRate,
		Ready:      s.Runtime.PrewarmReady(callID),
		Run: func(runCtx context.Context, tr runtime.CallTransport) {
			s.Log.Info("sip_session_starting", "call_sid", callID, "from", from, "to", phone.E164, "agent", ag.Name)
			s.Runtime.RunSessionWithOptions(runCtx, runtime.SessionOptions{
				OrgID: n.OrgID, AgentID: ag.ID, VersionID: versionID,
				Caller: from, Direction: "inbound", FromNumber: from, ToNumber: phone.E164,
				CallSid: callID, Transport: tr, Channel: "sip",
			}, cfg, prov)
		},
	}, 0, ""
}

var _ sipserver.App = (*Server)(nil)

// sipInfo diz ao painel se o SIP direto está ligado e para onde o PBX deve enviar as chamadas.
func (s *Server) sipInfo(w http.ResponseWriter, r *http.Request) {
	if s.SIP == nil {
		writeJSON(w, http.StatusOK, map[string]any{"enabled": false})
		return
	}
	host := s.SIPPublicHost
	if host == "" {
		host = s.SIP.PublicIP()
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"enabled": true, "host": host, "ip": s.SIP.PublicIP(), "port": s.SIP.Port(),
		"transports": []string{"udp", "tcp"}, "codecs": []string{"PCMU", "PCMA"},
	})
}

// sipResolveSources mostra para quais IPs cada origem (domínio do PBX) aponta agora.
func (s *Server) sipResolveSources(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Sources []string `json:"sources"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid json")
		return
	}
	clean, err := sipserver.NormalizeSources(req.Sources, true)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	resolver := sipserver.NewResolver()
	if s.SIP != nil {
		resolver = s.SIP.Resolver
	}
	writeJSON(w, http.StatusOK, resolver.Describe(r.Context(), clean))
}

// sipEvents devolve o histórico recente de sinalização SIP da organização, para diagnosticar um
// tronco que não conecta. Fica em memória: zera quando o servidor reinicia.
func (s *Server) sipEvents(w http.ResponseWriter, r *http.Request) {
	if s.SIP == nil {
		writeJSON(w, http.StatusOK, []sipserver.Event{})
		return
	}
	orgID := auth.FromContext(r.Context()).OrganizationID
	phones, err := s.Store.ListPhoneNumbers(r.Context(), orgID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to list phone numbers")
		return
	}
	var sources []string
	for _, p := range phones {
		if p.Provider == "sip" {
			sources = append(sources, p.SIPAllowedSources...)
		}
	}
	writeJSON(w, http.StatusOK, s.SIP.Events(r.Context(), orgID, sources))
}

// sipRejection anexa à resposta de um número a última chamada SIP recusada, para diagnóstico.
type phoneNumberView struct {
	store.PhoneNumberWithAgent
	SIPLastRejection *sipserver.Rejection `json:"sip_last_rejection,omitempty"`
}

func (s *Server) phoneView(p store.PhoneNumberWithAgent) phoneNumberView {
	v := phoneNumberView{PhoneNumberWithAgent: p}
	if s.SIP != nil && p.Provider == "sip" {
		if rej, ok := s.SIP.LastRejection(p.ID); ok {
			v.SIPLastRejection = &rej
		}
	}
	return v
}
