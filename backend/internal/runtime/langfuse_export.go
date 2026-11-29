package runtime

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"voiceagent/internal/ids"
	"voiceagent/internal/langfuse"
)

// LangfuseKind é o tipo da integração em org_integrations e a chave em conversations.metadata.
const LangfuseKind = "langfuse"

// LangfuseStatus é o resultado do último envio, mostrado no painel.
type LangfuseStatus struct {
	OK             bool   `json:"ok"`
	At             string `json:"at"`
	ConversationID string `json:"conversation_id,omitempty"`
	Error          string `json:"error,omitempty"`
}

// Erros que explicam por que uma conversa não foi enviada.
var (
	ErrLangfuseDisabled = errors.New("integração com o Langfuse desligada")
	ErrLangfuseSkipped  = errors.New("conversa fora do envio")
)

// exportLangfuseAsync envia a conversa encerrada ao Langfuse sem nunca afetar a chamada: roda
// depois do fim, com tempo limite próprio, e engole qualquer falha (que fica no status).
func (rt *Runtime) exportLangfuseAsync(orgID, convID string) {
	defer func() {
		if r := recover(); r != nil && rt.Log != nil {
			rt.Log.Error("langfuse_export_panic", "conversation_id", convID, "panic", fmt.Sprint(r))
		}
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	err := rt.ExportLangfuse(ctx, orgID, convID, false)
	if err != nil && !errors.Is(err, ErrLangfuseDisabled) && !errors.Is(err, ErrLangfuseSkipped) && rt.Log != nil {
		rt.Log.Warn("langfuse_export_failed", "conversation_id", convID, "error", err)
	}
}

// ExportLangfuse envia uma conversa encerrada ao Langfuse da Organization. Cada conversa vai uma
// vez só, porque o Langfuse não atualiza um trace já enviado. includeTest força o envio de uma
// conversa de teste mesmo com "enviar testes" desligado (pedido explícito pelo painel).
func (rt *Runtime) ExportLangfuse(ctx context.Context, orgID, convID string, includeTest bool) error {
	err := rt.exportLangfuse(ctx, orgID, convID, includeTest)
	if err != nil && !errors.Is(err, ErrLangfuseDisabled) && !errors.Is(err, ErrLangfuseSkipped) {
		// Qualquer falha fica visível no painel, não só no log.
		saveCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = rt.Store.SetIntegrationStatus(saveCtx, orgID, LangfuseKind, LangfuseStatus{
			At: time.Now().UTC().Format(time.RFC3339), ConversationID: ids.Encode(ids.Conversation, convID), Error: err.Error(),
		})
	}
	return err
}

func (rt *Runtime) exportLangfuse(ctx context.Context, orgID, convID string, includeTest bool) error {
	in, err := rt.Store.GetIntegration(ctx, orgID, LangfuseKind)
	if err != nil {
		return err
	}
	if !in.Enabled {
		return ErrLangfuseDisabled
	}
	var cfg langfuse.Config
	if err := json.Unmarshal(in.Config, &cfg); err != nil || cfg.Host == "" || cfg.PublicKey == "" || cfg.SecretKey == "" {
		return ErrLangfuseDisabled
	}

	conv, events, err := rt.Store.GetConversation(ctx, orgID, convID)
	if err != nil {
		return err
	}
	if conv.Status != "completed" && conv.Status != "failed" {
		return fmt.Errorf("%w: ainda em andamento", ErrLangfuseSkipped)
	}
	if conv.IsTest && !cfg.IncludeTests && !includeTest {
		return fmt.Errorf("%w: conversa de teste", ErrLangfuseSkipped)
	}
	// A marca guarda para qual projeto (chave pública) a conversa foi. Trocar de projeto libera o
	// envio de novo; marcas antigas, sem a chave, contam como "outro projeto".
	var md map[string]json.RawMessage
	_ = json.Unmarshal(conv.Metadata, &md)
	if raw, ok := md[LangfuseKind]; ok {
		var mark struct {
			PublicKey string `json:"public_key"`
		}
		_ = json.Unmarshal(raw, &mark)
		if mark.PublicKey == cfg.PublicKey {
			return fmt.Errorf("%w: já enviada", ErrLangfuseSkipped)
		}
	}

	execs, err := rt.Store.ListToolExecutions(ctx, orgID, convID)
	if err != nil {
		return err
	}
	var meta langfuseMeta
	meta.AgentName, meta.VersionCode, meta.VersionNumber, meta.BranchName, err = rt.Store.ConversationLabels(ctx, orgID, conv.AgentID, conv.AgentVersionID)
	if err != nil {
		return err
	}

	trace := buildLangfuseTrace(conv, events, execs, meta, cfg)
	client := &langfuse.Client{HTTP: rt.HTTPClient, Cfg: cfg}
	sendErr := client.Send(ctx, trace)

	if sendErr != nil {
		return sendErr
	}
	status := LangfuseStatus{OK: true, At: time.Now().UTC().Format(time.RFC3339), ConversationID: ids.Encode(ids.Conversation, convID)}
	// A marca e o status usam um contexto próprio: se o envio consumiu o tempo todo, ainda gravam.
	saveCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_ = rt.Store.SetIntegrationStatus(saveCtx, orgID, LangfuseKind, status)
	return rt.Store.MarkConversationExported(saveCtx, orgID, convID, LangfuseKind, map[string]any{
		"exported_at": status.At, "trace_id": trace.ID, "public_key": cfg.PublicKey,
	})
}
