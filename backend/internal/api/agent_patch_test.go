package api

import (
	"encoding/json"
	"testing"

	"voiceagent/internal/store"
)

// O corpo que o PATCH usa como base precisa reproduzir o rascunho sem perder campo nenhum.
func TestUpdateFromAgentKeepsDraft(t *testing.T) {
	a := store.Agent{
		Name: "A", Description: "d", Active: true, Provider: "p", Model: "m", Voice: "v", Language: "pt-BR",
		Timezone: "America/Sao_Paulo", SystemPrompt: "prompt", FirstMessage: "oi", FirstMessageInterruptible: true,
		MaxDurationSeconds: 600, RecordingEnabled: true, InitiationWebhookURL: "https://x", InitiationWebhookTimeout: 3000,
		Variables:   json.RawMessage(`[{"name":"nome","description":"n"}]`),
		SystemTools: json.RawMessage(`["end_call"]`),
		Tools:       json.RawMessage(`["11111111-2222-3333-4444-555555555555"]`),
	}
	u := updateFromAgent(a)
	if u.Name != "A" || !u.Active || u.SystemPrompt != "prompt" || u.FirstMessage != "oi" || !u.FirstMessageInterruptible ||
		u.MaxDurationSeconds != 600 || !u.RecordingEnabled || u.InitiationWebhookURL != "https://x" || u.InitiationWebhookTimeout != 3000 ||
		u.Timezone != "America/Sao_Paulo" || u.Voice != "v" || u.Model != "m" || u.Provider != "p" || u.Language != "pt-BR" || u.Description != "d" {
		t.Errorf("campo simples perdido: %+v", u)
	}
	if len(u.Variables) != 1 || u.Variables[0].Name != "nome" || len(u.SystemTools) != 1 || len(u.Tools) != 1 {
		t.Errorf("lista perdida: %+v", u)
	}
}
