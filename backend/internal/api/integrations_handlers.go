package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"voiceagent/internal/auth"
	"voiceagent/internal/langfuse"
	"voiceagent/internal/runtime"
)

// Integração com o Langfuse (observabilidade). Todas as rotas são só do painel: um token de API
// não pode mudar para onde as conversas são enviadas.

type langfuseSettings struct {
	Enabled      bool            `json:"enabled"`
	Host         string          `json:"host"`
	PublicKey    string          `json:"public_key"`
	HasSecretKey bool            `json:"has_secret_key"`
	SendContent  bool            `json:"send_content"`
	IncludeTests bool            `json:"include_tests"`
	LastStatus   json.RawMessage `json:"last_status"`
}

type langfuseSettingsInput struct {
	Enabled      bool   `json:"enabled"`
	Host         string `json:"host"`
	PublicKey    string `json:"public_key"`
	SecretKey    string `json:"secret_key"` // vazio mantém a chave já gravada
	SendContent  bool   `json:"send_content"`
	IncludeTests bool   `json:"include_tests"`
}

func (s *Server) loadLangfuse(ctx context.Context, orgID string) (langfuse.Config, bool, json.RawMessage, error) {
	in, err := s.Store.GetIntegration(ctx, orgID, runtime.LangfuseKind)
	if err != nil {
		return langfuse.Config{}, false, nil, err
	}
	var cfg langfuse.Config
	_ = json.Unmarshal(in.Config, &cfg)
	return cfg, in.Enabled, in.LastStatus, nil
}

func (s *Server) getLangfuse(w http.ResponseWriter, r *http.Request) {
	sess := auth.FromContext(r.Context())
	cfg, enabled, last, err := s.loadLangfuse(r.Context(), sess.OrganizationID)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, langfuseSettings{
		Enabled: enabled, Host: cfg.Host, PublicKey: cfg.PublicKey, HasSecretKey: cfg.SecretKey != "",
		SendContent: cfg.SendContent, IncludeTests: cfg.IncludeTests, LastStatus: last,
	})
}

// mergeLangfuseInput aplica o formulário sobre a configuração gravada, mantendo a chave secreta
// quando o campo vem vazio.
func mergeLangfuseInput(stored langfuse.Config, in langfuseSettingsInput) (langfuse.Config, error) {
	cfg := langfuse.Config{
		Host: strings.TrimSpace(in.Host), PublicKey: strings.TrimSpace(in.PublicKey), SecretKey: strings.TrimSpace(in.SecretKey),
		SendContent: in.SendContent, IncludeTests: in.IncludeTests,
	}
	// Campo vazio mantém a chave gravada; apagar host e chave pública apaga a secreta também.
	if cfg.SecretKey == "" && (cfg.Host != "" || cfg.PublicKey != "") {
		cfg.SecretKey = stored.SecretKey
	}
	// As duas chaves são fáceis de trocar de lugar; o Langfuse só responderia "credenciais inválidas".
	if strings.HasPrefix(cfg.PublicKey, "sk-") {
		return cfg, errors.New("o campo Chave pública recebeu uma chave secreta (sk-...); a chave pública começa com pk-")
	}
	if strings.HasPrefix(strings.TrimSpace(in.SecretKey), "pk-") {
		return cfg, errors.New("o campo Chave secreta recebeu uma chave pública (pk-...); a chave secreta começa com sk-")
	}
	if cfg.Host != "" {
		host, err := langfuse.BaseURL(cfg.Host)
		if err != nil {
			return cfg, err
		}
		cfg.Host = host
	}
	return cfg, nil
}

func (s *Server) saveLangfuse(w http.ResponseWriter, r *http.Request) {
	sess := auth.FromContext(r.Context())
	var in langfuseSettingsInput
	if !decode(w, r, &in) {
		return
	}
	stored, _, _, err := s.loadLangfuse(r.Context(), sess.OrganizationID)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	cfg, err := mergeLangfuseInput(stored, in)
	if err != nil {
		writeError(w, http.StatusUnprocessableEntity, err.Error())
		return
	}
	if in.Enabled && (cfg.Host == "" || cfg.PublicKey == "" || cfg.SecretKey == "") {
		writeError(w, http.StatusUnprocessableEntity, "para ligar, informe o host, a chave pública e a chave secreta")
		return
	}
	if err := s.Store.SaveIntegration(r.Context(), sess.OrganizationID, runtime.LangfuseKind, in.Enabled, cfg); err != nil {
		s.internalError(w, r, err)
		return
	}
	s.Log.Info("langfuse_settings_saved", "user_id", sess.UserID, "enabled", in.Enabled, "host", cfg.Host, "send_content", cfg.SendContent)
	s.getLangfuse(w, r)
}

// testLangfuse confere host e chaves do formulário (ou os gravados) sem salvar nada.
func (s *Server) testLangfuse(w http.ResponseWriter, r *http.Request) {
	sess := auth.FromContext(r.Context())
	var in langfuseSettingsInput
	if !decode(w, r, &in) {
		return
	}
	stored, _, _, err := s.loadLangfuse(r.Context(), sess.OrganizationID)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	cfg, err := mergeLangfuseInput(stored, in)
	if err == nil && (cfg.Host == "" || cfg.PublicKey == "" || cfg.SecretKey == "") {
		err = errors.New("informe o host, a chave pública e a chave secreta")
	}
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	project, err := (&langfuse.Client{HTTP: s.HTTPClient, Cfg: cfg}).Ping(ctx)
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "project": project})
}

// sendLangfuse envia conversas já encerradas: uma específica (na hora, com o resultado) ou as
// ainda não enviadas dos últimos dias (em segundo plano).
func (s *Server) sendLangfuse(w http.ResponseWriter, r *http.Request) {
	sess := auth.FromContext(r.Context())
	var in struct {
		ConversationID string `json:"conversation_id"`
		Days           int    `json:"days"`
		Limit          int    `json:"limit"`
	}
	if !decode(w, r, &in) {
		return
	}
	if s.Runtime == nil {
		writeError(w, http.StatusServiceUnavailable, "runtime indisponível")
		return
	}
	orgID := sess.OrganizationID

	if id := strings.TrimSpace(in.ConversationID); id != "" {
		if !isUUID(id) {
			writeError(w, http.StatusBadRequest, "conversation_id inválido")
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 45*time.Second)
		defer cancel()
		if err := s.Runtime.ExportLangfuse(ctx, orgID, id, true); err != nil {
			writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "sent": 1})
		return
	}

	cfg, enabled, _, err := s.loadLangfuse(r.Context(), orgID)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	if !enabled {
		writeError(w, http.StatusUnprocessableEntity, "ligue a integração antes de enviar conversas")
		return
	}
	if in.Days <= 0 || in.Days > 90 {
		in.Days = 7
	}
	if in.Limit <= 0 || in.Limit > 500 {
		in.Limit = 200
	}
	list, err := s.Store.ListUnexportedConversations(r.Context(), orgID, runtime.LangfuseKind, cfg.PublicKey, in.Days, in.Limit, cfg.IncludeTests)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	s.Log.Info("langfuse_backfill_started", "user_id", sess.UserID, "days", in.Days, "conversations", len(list))
	go func() {
		defer func() { _ = recover() }()
		failures := 0
		for _, id := range list {
			ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
			err := s.Runtime.ExportLangfuse(ctx, orgID, id, false)
			cancel()
			switch {
			case err == nil || errors.Is(err, runtime.ErrLangfuseSkipped):
				failures = 0
			case errors.Is(err, runtime.ErrLangfuseDisabled):
				return
			default:
				// Três falhas seguidas indicam host ou chaves com problema: para em vez de insistir.
				if failures++; failures >= 3 {
					s.Log.Warn("langfuse_backfill_aborted", "error", err)
					return
				}
			}
			time.Sleep(250 * time.Millisecond)
		}
	}()
	writeJSON(w, http.StatusAccepted, map[string]any{"ok": true, "queued": len(list)})
}
