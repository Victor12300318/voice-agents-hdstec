package variables

import (
	"testing"
	"time"
)

// Webhooks e o modelo recebem os IDs com prefixo, os mesmos que o painel mostra.
func TestSystemVariablesUsePrefixedIDs(t *testing.T) {
	m := SystemForCall(time.Now(), time.UTC,
		"ee216b27-1b13-488f-9584-7f77e31c7e63", "fe90ec3c-2b11-4fe7-a714-0a12712e7681", "+5511", "+5521", "CA1", "UTC")
	want := map[string]string{
		"system__conversation_id":  "conv_5yqwwjy3cnei7fmep536ghd6mm",
		"id_conversa":              "conv_5yqwwjy3cnei7fmep536ghd6mm",
		"system__agent_id":         "agent_72ioypblcfh6pjyubijhcltwqe",
		"system__current_agent_id": "agent_72ioypblcfh6pjyubijhcltwqe",
	}
	for k, v := range want {
		if m[k] != v {
			t.Errorf("%s = %q, queria %q", k, m[k], v)
		}
	}
	// Sem conversa ainda (pré-aquecimento), o valor vazio continua vazio.
	if got := System(time.Now(), time.UTC, "")["system__conversation_id"]; got != "" {
		t.Errorf("vazio virou %q", got)
	}
}
