package tools

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"voiceagent/internal/store"
)

// Parâmetros do tipo "Variável dinâmica" precisam chegar no corpo: pelo nome exato, pelo nome
// curto de uma System Variable (caller_id -> system__caller_id) e, sem valor, como campo vazio.
func TestDynamicVariableBodyParams(t *testing.T) {
	var got map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = map[string]any{}
		_ = json.NewDecoder(r.Body).Decode(&got)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer srv.Close()

	tool := store.Tool{
		Name:      "consultar",
		TimeoutMS: 2000,
		Config: store.WebhookConfig{
			URL:    srv.URL,
			Method: "POST",
			APISchema: &store.ToolAPISchema{
				URL:    srv.URL,
				Method: "POST",
				RequestBodySchema: &store.ToolRequestBodySchema{
					Properties: []store.ToolParamSchema{
						{Name: "cpf", ValueType: "llm_prompt"},
						{Name: "telefone", ValueType: "dynamic_variable", DynamicVariable: "caller_id"},
						{Name: "IdConversa", ValueType: "dynamic_variable", DynamicVariable: "conversation_id"},
						{Name: "exato", ValueType: "dynamic_variable", DynamicVariable: "system__call_sid"},
						{Name: "inscricao", ValueType: "dynamic_variable", DynamicVariable: "nroInscricao"},
						{Name: "plano", ValueType: "dynamic_variable", DynamicVariable: "codPlano"},
					},
				},
			},
		},
	}
	vars := map[string]string{
		"system__caller_id":       "+5561999990000",
		"system__conversation_id": "conv-1",
		"system__call_sid":        "CA123",
		"codPlano":                "77",
		// Uma Variable própria com o nome curto tem prioridade sobre a System Variable.
		"system__codPlano": "errado",
	}
	res := NewExecutor(http.DefaultClient).ExecuteWithVars(context.Background(), tool, map[string]any{"cpf": "59561092204"}, vars)
	if res.Status != "success" {
		t.Fatalf("esperava success, veio %s (%s)", res.Status, res.ErrorMessage)
	}
	want := map[string]any{
		"cpf": "59561092204", "telefone": "+5561999990000", "IdConversa": "conv-1",
		"exato": "CA123", "inscricao": "", "plano": "77",
	}
	for k, v := range want {
		if gv, ok := got[k]; !ok || gv != v {
			t.Errorf("campo %q: esperava %q, veio %v (presente=%v); corpo=%v", k, v, gv, ok, got)
		}
	}
}
