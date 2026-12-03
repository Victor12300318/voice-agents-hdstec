package api

import (
	"encoding/json"
	"net/http"
	"strings"

	"voiceagent/internal/auth"
	"voiceagent/internal/store"
	"voiceagent/internal/telephony"
)

type createPhoneNumberRequest struct {
	E164                string `json:"e164"`
	Label               string `json:"label"`
	AgentID             string `json:"agent_id"`
	Direction           string `json:"direction"`
	Provider            string `json:"provider"`
	TwilioAccountSid    string `json:"twilio_account_sid"`
	TwilioAuthToken     string `json:"twilio_auth_token"`
	TwilioPhoneSid      string `json:"twilio_phone_sid"`
	ConfigureWebhookURL string `json:"configure_webhook_url"`
	SIPAllowedSources   []string `json:"sip_allowed_sources"`
	SIPUsername         string   `json:"sip_username"`
	SIPPassword         string   `json:"sip_password"`
}

type updatePhoneNumberRequest struct {
	Label            *string `json:"label"`
	AgentID          *string `json:"agent_id"`
	Direction        *string `json:"direction"`
	Provider         *string `json:"provider"`
	TwilioAccountSid *string `json:"twilio_account_sid"`
	TwilioAuthToken  *string `json:"twilio_auth_token"`
	TwilioPhoneSid   *string `json:"twilio_phone_sid"`
	Active           *bool   `json:"active"`
	SIPAllowedSources *[]string `json:"sip_allowed_sources"`
	SIPUsername       *string   `json:"sip_username"`
	SIPPassword       *string   `json:"sip_password"`
}

type twilioAvailableRequest struct {
	AccountSid string `json:"account_sid"`
	AuthToken  string `json:"auth_token"`
}

func (s *Server) listPhoneNumbers(w http.ResponseWriter, r *http.Request) {
	orgID := auth.FromContext(r.Context()).OrganizationID
	list, err := s.Store.ListPhoneNumbers(r.Context(), orgID)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	views := make([]phoneNumberView, 0, len(list))
	for _, p := range list {
		views = append(views, s.phoneView(p))
	}
	writeJSON(w, http.StatusOK, views)
}

func (s *Server) listTwilioAvailableNumbers(w http.ResponseWriter, r *http.Request) {
	var req twilioAvailableRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid json"})
		return
	}
	if strings.TrimSpace(req.AccountSid) == "" || strings.TrimSpace(req.AuthToken) == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "Account SID e Auth Token da Twilio são obrigatórios"})
		return
	}

	numbers, err := telephony.ListTwilioIncomingNumbers(r.Context(), s.HTTPClient, req.AccountSid, req.AuthToken)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, numbers)
}

func (s *Server) createPhoneNumber(w http.ResponseWriter, r *http.Request) {
	orgID := auth.FromContext(r.Context()).OrganizationID
	var req createPhoneNumberRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid json"})
		return
	}

	req.E164 = strings.TrimSpace(req.E164)
	if req.E164 == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "e164 é obrigatório"})
		return
	}

	req.AgentID = strings.TrimSpace(req.AgentID)
	if req.AgentID != "" {
		if _, err := s.Store.GetAgent(r.Context(), orgID, req.AgentID); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "agente não encontrado"})
			return
		}
	}

	// Se o usuário pediu para configurar automaticamente o VoiceUrl na Twilio
	if req.Provider == "twilio" && req.ConfigureWebhookURL != "" && req.TwilioAccountSid != "" && req.TwilioAuthToken != "" && req.TwilioPhoneSid != "" {
		if err := telephony.ConfigureTwilioNumberWebhook(
			r.Context(),
			s.HTTPClient,
			req.TwilioAccountSid,
			req.TwilioAuthToken,
			req.TwilioPhoneSid,
			req.ConfigureWebhookURL,
		); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
	}

	if req.Provider == "sip" {
		sources, err := validateSIPTrunk(req.SIPAllowedSources, req.SIPUsername, req.SIPPassword != "")
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		req.SIPAllowedSources = sources
	} else {
		req.SIPAllowedSources, req.SIPUsername, req.SIPPassword = nil, "", ""
	}

	created, err := s.Store.CreatePhoneNumber(r.Context(), orgID, store.CreatePhoneNumberParams{
		E164:             req.E164,
		Label:            req.Label,
		AgentID:          req.AgentID,
		Direction:        req.Direction,
		Provider:         req.Provider,
		TwilioAccountSid: req.TwilioAccountSid,
		TwilioAuthToken:  req.TwilioAuthToken,
		TwilioPhoneSid:   req.TwilioPhoneSid,
		SIPAllowedSources: req.SIPAllowedSources,
		SIPUsername:       req.SIPUsername,
		SIPPassword:       req.SIPPassword,
	})
	if err != nil {
		s.internalError(w, r, err)
		return
	}

	writeJSON(w, http.StatusCreated, s.phoneView(created))
}

func (s *Server) updatePhoneNumber(w http.ResponseWriter, r *http.Request) {
	sess := auth.FromContext(r.Context())
	orgID := sess.OrganizationID
	id := r.PathValue("id")
	if !isUUID(id) {
		writeError(w, http.StatusNotFound, "não encontrado")
		return
	}

	var req updatePhoneNumberRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid json"})
		return
	}

	prev, err := s.Store.GetPhoneNumber(r.Context(), orgID, id)
	if err != nil {
		s.notFoundOr(w, r, err)
		return
	}

	if req.AgentID != nil {
		aid := strings.TrimSpace(*req.AgentID)
		if aid != "" {
			if _, err := s.Store.GetAgent(r.Context(), orgID, aid); err != nil {
				writeJSON(w, http.StatusBadRequest, map[string]string{"error": "agente não encontrado"})
				return
			}
		}
	}

	provider := prev.Provider
	if req.Provider != nil && strings.TrimSpace(*req.Provider) != "" {
		provider = strings.TrimSpace(*req.Provider)
	}
	if provider == "sip" && (req.SIPAllowedSources != nil || req.SIPUsername != nil || req.SIPPassword != nil || prev.Provider != "sip") {
		sources, username := prev.SIPAllowedSources, prev.SIPUsername
		if req.SIPAllowedSources != nil {
			sources = *req.SIPAllowedSources
		}
		if req.SIPUsername != nil {
			username = *req.SIPUsername
		}
		hasPassword := (req.SIPPassword != nil && *req.SIPPassword != "") || (prev.HasSIPPassword && strings.TrimSpace(username) != "")
		clean, err := validateSIPTrunk(sources, username, hasPassword)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		req.SIPAllowedSources = &clean
	}

	updated, err := s.Store.UpdatePhoneNumber(r.Context(), orgID, id, store.UpdatePhoneNumberParams{
		Label:            req.Label,
		AgentID:          req.AgentID,
		Direction:        req.Direction,
		Provider:         req.Provider,
		TwilioAccountSid: req.TwilioAccountSid,
		TwilioAuthToken:  req.TwilioAuthToken,
		TwilioPhoneSid:   req.TwilioPhoneSid,
		Active:           req.Active,
		SIPAllowedSources: req.SIPAllowedSources,
		SIPUsername:       req.SIPUsername,
		SIPPassword:       req.SIPPassword,
	})
	if err != nil {
		s.notFoundOr(w, r, err)
		return
	}

	s.Log.Info("phone_number_updated",
		"org_id", orgID,
		"user_id", sess.UserID,
		"phone_id", id,
		"e164", updated.E164,
		"previous_agent_id", prev.AgentID,
		"new_agent_id", updated.AgentID,
	)

	writeJSON(w, http.StatusOK, s.phoneView(updated))
}

func (s *Server) deletePhoneNumber(w http.ResponseWriter, r *http.Request) {
	orgID := auth.FromContext(r.Context()).OrganizationID
	id := r.PathValue("id")

	if err := s.Store.DeletePhoneNumber(r.Context(), orgID, id); err != nil {
		s.notFoundOr(w, r, err)
		return
	}

	w.WriteHeader(http.StatusNoContent)
}
