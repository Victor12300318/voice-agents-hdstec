package runtime

import (
	"context"
	"fmt"
	"math"
	"strconv"
	"strings"

	"voiceagent/internal/store"
	"voiceagent/internal/variables"
	"voiceagent/internal/voice"
)

// transfer_to_number com regras de destino (padrão ElevenLabs "transfer rules").

// TransferRequest descreve uma transferência de chamada já resolvida pelo runtime.
type TransferRequest struct {
	// Destination é um número (E.164 ou ramal) ou uma SIP URI ("sip:8016@pbx.exemplo.com:5060").
	Destination string
	// SIPHeaders são cabeçalhos SIP personalizados enviados ao destino (só em destinos SIP).
	SIPHeaders map[string]string
	RuleIndex  int
	Condition  string
}

// IsSIP informa se o destino é uma SIP URI.
func (r TransferRequest) IsSIP() bool {
	d := strings.ToLower(strings.TrimSpace(r.Destination))
	return strings.HasPrefix(d, "sip:") || strings.HasPrefix(d, "sips:")
}

// RichTransferTransport é implementado pelos transportes que aceitam SIP URI e cabeçalhos SIP.
// Os demais recebem apenas o destino via CallTransport.OnTransfer.
type RichTransferTransport interface {
	OnTransferRequest(ctx context.Context, req TransferRequest) error
}

// executeTransfer entrega a transferência ao transporte, usando a forma rica quando disponível.
func executeTransfer(ctx context.Context, tr CallTransport, req TransferRequest) error {
	if rich, ok := tr.(RichTransferTransport); ok {
		return rich.OnTransferRequest(ctx, req)
	}
	return tr.OnTransfer(ctx, req.Destination)
}

func isNumberTransferTool(name string) bool {
	return name == "transferir_numero" || name == "transfer_to_number"
}

// numberTransferRules devolve as regras com destino preenchido configuradas no Agent.
func numberTransferRules(cfg store.AgentConfig) []store.NumberTransferRule {
	if cfg.SystemToolsConfig.TransferToNumber == nil {
		return nil
	}
	var rules []store.NumberTransferRule
	for _, r := range cfg.SystemToolsConfig.TransferToNumber.Transfers {
		if strings.TrimSpace(r.Destination) != "" {
			rules = append(rules, r)
		}
	}
	return rules
}

// numberTransferSpecs declara a tool de transferência. Com regras configuradas, o modelo só
// escolhe UMA das regras (pelo índice) e nunca informa o número: os destinos ficam restritos
// ao que foi cadastrado. Sem regras, mantém o modo legado (número livre informado pelo modelo).
func numberTransferSpecs(cfg store.AgentConfig) []voice.ToolSpec {
	rules := numberTransferRules(cfg)
	if len(rules) == 0 {
		return []voice.ToolSpec{{
			Name:        "transferir_numero",
			Description: "Transfere a chamada telefônica para outro número ou ramal após avisar o Caller.",
			Parameters: []voice.Param{
				{Name: "numero", Type: "string", Description: "Número de telefone de destino no formato E.164 ou ramal (ex: +5511999998888)", Required: true},
				{Name: "motivo", Type: "string", Description: "Motivo ou departamento da transferência (ex: financeiro, suporte humano)", Required: false},
			},
		}}
	}

	var sb strings.Builder
	sb.WriteString("Transfere a chamada telefônica para um atendente humano ou outro setor. ")
	if d := strings.TrimSpace(cfg.SystemToolsConfig.TransferToNumber.Description); d != "" {
		sb.WriteString(d)
		sb.WriteString(" ")
	}
	sb.WriteString("Avise o Caller da transferência em uma frase curta e chame a ferramenta no mesmo turno, passando em \"transfer_number\" o índice da regra que corresponde à situação:\n")
	for i, r := range rules {
		cond := strings.TrimSpace(r.Condition)
		if cond == "" {
			cond = "Transferência padrão"
		}
		sb.WriteString(fmt.Sprintf("- transfer_number = %d: %s\n", i, cond))
	}
	params := []voice.Param{
		{Name: "transfer_number", Type: "integer", Description: "Índice (0, 1, 2...) da regra de transferência que corresponde à situação", Required: true},
		{Name: "reason", Type: "string", Description: "Motivo da transferência", Required: false},
	}
	desc := strings.TrimSpace(sb.String())
	return []voice.ToolSpec{
		{Name: "transferir_numero", Description: desc, Parameters: params},
		{Name: "transfer_to_number", Description: desc, Parameters: params},
	}
}

// resolveNumberTransfer transforma os argumentos do modelo em um destino concreto.
// Com regras: usa a regra indicada e substitui {{variáveis}}. Sem regras: modo legado.
func resolveNumberTransfer(cfg store.AgentConfig, args map[string]any, vars map[string]string) (TransferRequest, error) {
	rules := numberTransferRules(cfg)
	if len(rules) == 0 {
		num, _ := args["numero"].(string)
		if num = strings.TrimSpace(num); num == "" {
			return TransferRequest{}, fmt.Errorf("número de destino não informado")
		}
		return TransferRequest{Destination: num}, nil
	}

	idx := -1
	switch v := args["transfer_number"].(type) {
	case float64:
		if v == math.Trunc(v) {
			idx = int(v)
		}
	case int:
		idx = v
	case string:
		if n, err := strconv.Atoi(strings.TrimSpace(v)); err == nil {
			idx = n
		}
	}
	if idx < 0 || idx >= len(rules) {
		if len(rules) != 1 {
			return TransferRequest{}, fmt.Errorf("regra de transferência inválida; use um índice entre 0 e %d", len(rules)-1)
		}
		idx = 0 // um único destino configurado: usa ele
	}

	rule := rules[idx]
	dest := strings.TrimSpace(variables.Render(rule.Destination, vars))
	if dest == "" {
		return TransferRequest{}, fmt.Errorf("o destino da regra %d ficou vazio após substituir as variáveis", idx)
	}
	req := TransferRequest{Destination: dest, RuleIndex: idx, Condition: strings.TrimSpace(rule.Condition)}
	for _, h := range rule.CustomSIPHeaders {
		key := strings.TrimSpace(h.Key)
		if key == "" {
			continue
		}
		val := h.Value
		if strings.EqualFold(h.Type, "dynamic") {
			// O valor é o nome de uma Variable (aceita "cpf" ou "{{cpf}}").
			val = vars[strings.TrimSpace(strings.Trim(strings.TrimSpace(val), "{}"))]
		} else {
			val = variables.Render(val, vars)
		}
		if strings.TrimSpace(val) == "" {
			continue
		}
		if req.SIPHeaders == nil {
			req.SIPHeaders = map[string]string{}
		}
		req.SIPHeaders[key] = strings.TrimSpace(val)
	}
	return req, nil
}
