package runtime

import (
	"context"
	"strings"
	"testing"

	"voiceagent/internal/store"
)

func cfgWithTransfers(rules ...store.NumberTransferRule) store.AgentConfig {
	return store.AgentConfig{SystemToolsConfig: store.SystemToolsConfig{
		TransferToNumber: &store.TransferToNumberToolConfig{Transfers: rules},
	}}
}

func TestNumberTransferSpecs(t *testing.T) {
	// Sem regras: modo legado, o modelo informa o número.
	legacy := numberTransferSpecs(store.AgentConfig{})
	if len(legacy) != 1 || legacy[0].Name != "transferir_numero" || legacy[0].Parameters[0].Name != "numero" {
		t.Fatalf("modo legado inesperado: %#v", legacy)
	}
	// Regra sem destino é ignorada (continua legado).
	if s := numberTransferSpecs(cfgWithTransfers(store.NumberTransferRule{Condition: "x"})); s[0].Parameters[0].Name != "numero" {
		t.Fatal("regra sem destino não deveria ativar o modo por regras")
	}

	cfg := cfgWithTransfers(
		store.NumberTransferRule{Condition: "Cliente pede atendente humano", Destination: "sip:8016@pbx.exemplo.com:5060"},
		store.NumberTransferRule{Condition: "Assunto financeiro", Destination: "+551150284084"},
	)
	specs := numberTransferSpecs(cfg)
	if len(specs) != 2 || specs[0].Name != "transferir_numero" || specs[1].Name != "transfer_to_number" {
		t.Fatalf("esperava os dois nomes da tool: %#v", specs)
	}
	for _, s := range specs {
		if s.Parameters[0].Name != "transfer_number" || s.Parameters[0].Type != "integer" || !s.Parameters[0].Required {
			t.Fatalf("parâmetro de índice inesperado: %#v", s.Parameters)
		}
		if !strings.Contains(s.Description, "transfer_number = 0: Cliente pede atendente humano") ||
			!strings.Contains(s.Description, "transfer_number = 1: Assunto financeiro") {
			t.Fatalf("descrição deveria listar as regras: %q", s.Description)
		}
		// O modelo nunca deve ver os destinos, só as condições.
		if strings.Contains(s.Description, "8016") || strings.Contains(s.Description, "5028") {
			t.Fatalf("descrição vazou o destino: %q", s.Description)
		}
	}
}

func TestResolveNumberTransfer(t *testing.T) {
	vars := map[string]string{"cpf": "12345678901", "ramal": "8016", "vazio": ""}

	// Modo legado
	if req, err := resolveNumberTransfer(store.AgentConfig{}, map[string]any{"numero": " +5511999998888 "}, vars); err != nil || req.Destination != "+5511999998888" {
		t.Fatalf("legado: %#v %v", req, err)
	}
	if _, err := resolveNumberTransfer(store.AgentConfig{}, map[string]any{}, vars); err == nil {
		t.Fatal("legado sem número deveria falhar")
	}

	cfg := cfgWithTransfers(
		store.NumberTransferRule{
			Condition:   "Atendente humano",
			Destination: "sip:{{ramal}}@pbx.exemplo.com:5060",
			CustomSIPHeaders: []store.SIPHeader{
				{Type: "dynamic", Key: "CPF", Value: "cpf"},
				{Type: "dynamic", Key: "X-Outro", Value: "{{cpf}}"},
				{Type: "static", Key: "X-Origem", Value: "agente-{{ramal}}"},
				{Type: "dynamic", Key: "X-Vazio", Value: "vazio"},
				{Type: "static", Key: " ", Value: "sem chave"},
			},
		},
		store.NumberTransferRule{Condition: "Financeiro", Destination: "+551150284084"},
	)

	req, err := resolveNumberTransfer(cfg, map[string]any{"transfer_number": float64(0), "numero": "+5500000000"}, vars)
	if err != nil {
		t.Fatal(err)
	}
	if req.Destination != "sip:8016@pbx.exemplo.com:5060" || !req.IsSIP() {
		t.Fatalf("destino deveria vir da regra, não do modelo: %#v", req)
	}
	if len(req.SIPHeaders) != 3 || req.SIPHeaders["CPF"] != "12345678901" || req.SIPHeaders["X-Outro"] != "12345678901" || req.SIPHeaders["X-Origem"] != "agente-8016" {
		t.Fatalf("cabeçalhos inesperados: %#v", req.SIPHeaders)
	}

	if req, err := resolveNumberTransfer(cfg, map[string]any{"transfer_number": "1"}, vars); err != nil || req.Destination != "+551150284084" || req.IsSIP() || req.RuleIndex != 1 {
		t.Fatalf("regra 1: %#v %v", req, err)
	}
	// Índice fora do intervalo com várias regras: erro (não escolhe sozinho).
	for _, bad := range []any{float64(5), float64(-1), "abc", nil, 1.5} {
		if _, err := resolveNumberTransfer(cfg, map[string]any{"transfer_number": bad}, vars); err == nil {
			t.Errorf("índice %v deveria falhar", bad)
		}
	}
	// Com uma única regra, qualquer chamada usa essa regra.
	one := cfgWithTransfers(store.NumberTransferRule{Destination: "+551150284084"})
	if req, err := resolveNumberTransfer(one, map[string]any{}, vars); err != nil || req.Destination != "+551150284084" {
		t.Fatalf("regra única: %#v %v", req, err)
	}
	// Destino que fica vazio após substituir variáveis: erro.
	empty := cfgWithTransfers(store.NumberTransferRule{Destination: "{{vazio}}"})
	if _, err := resolveNumberTransfer(empty, map[string]any{"transfer_number": float64(0)}, vars); err == nil {
		t.Fatal("destino vazio deveria falhar")
	}
}

type plainTransport struct {
	CallTransport
	got string
}

func (p *plainTransport) OnTransfer(_ context.Context, target string) error {
	p.got = target
	return nil
}

type richTransport struct {
	plainTransport
	req TransferRequest
}

func (r *richTransport) OnTransferRequest(_ context.Context, req TransferRequest) error {
	r.req = req
	return nil
}

func TestExecuteTransfer(t *testing.T) {
	req := TransferRequest{Destination: "sip:1@x", SIPHeaders: map[string]string{"X-A": "1"}}
	plain := &plainTransport{}
	if err := executeTransfer(context.Background(), plain, req); err != nil || plain.got != "sip:1@x" {
		t.Fatalf("transporte simples deveria receber só o destino: %q %v", plain.got, err)
	}
	rich := &richTransport{}
	if err := executeTransfer(context.Background(), rich, req); err != nil || rich.req.SIPHeaders["X-A"] != "1" || rich.got != "" {
		t.Fatalf("transporte rico deveria receber a requisição completa: %#v", rich.req)
	}
}
