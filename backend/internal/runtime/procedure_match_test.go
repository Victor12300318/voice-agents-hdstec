package runtime

import (
	"sort"
	"strings"
	"testing"

	"voiceagent/internal/store"
)

// Gatilhos reais do agente da conversa em que um pedido de boleto ativou 7 Procedures.
func liviaProcedures() []store.ProcedureSnapshot {
	mk := func(name, trigger string) store.ProcedureSnapshot {
		return store.ProcedureSnapshot{ID: name, Name: name, Trigger: trigger, Active: true}
	}
	return []store.ProcedureSnapshot{
		mk("Segunda Via de Boletos e Financeiro", "Quando o cliente pedir segunda via de boleto, código de barras, fatura do mês, detalhamento de cobrança, motivo de não desconto em folha, explicação de coparticipação/participação ou extrato de participação. Também quando o cliente perguntar por que o boleto ou a mensalidade aumentou, veio mais caro ou teve reajuste. NÃO acione durante uma negociação/parcelamento em andamento."),
		mk("Identificação/Autorização", "Quando o cliente solicitar um serviço que exija consulta cadastral ou fornecer o CPF."),
		mk("Negociação de Parcelamento", "Quando o cliente solicitar negociação de dívida, parcelamento de débitos, acordo financeiro ou parcelar faturas pendentes, cliente \"minha dívida\""),
		mk("Alerta de Golpe e Contatos Suspeitos", "Quando o cliente relatar que recebeu uma ligação, mensagem ou contato em nome da GEAP pedindo atualização cadastral, dados pessoais, senhas ou leitura biométrica, ou oferecendo envio de boletos, cobrança ou pagamento. Também quando perguntar se um contato desses é verdadeiro ou se pode ser golpe. NÃO acione quando o cliente só pedir a segunda via de um boleto, sem relatar contato suspeito."),
		mk("Identificaçãos", "Quando o cliente solicitar um serviço que exija consulta cadastral ou fornecer o CPF."),
		mk("Situação do Plano", "Quando o cliente perguntar sobre o status, situação cadastral, se o plano está ativo, suspenso, bloqueado ou se pode utilizar o convênio."),
		mk("Atendimento Humano e Transferência Direta", "Quando o cliente solicitar Pilates, Cancelamento, Reclamação, Contestação, Troca de Titularidade ou pedir Atendente Humano. NÃO acione quando o cliente apenas perguntar por que o boleto ou a mensalidade aumentou, veio mais caro ou teve reajuste: isso é atendido no procedimento de Segunda Via de Boletos e Financeiro."),
		mk("Consulta de Autorizações", "Quando o cliente solicitar status de autorização de procedimento ou se contexto contiver \"3\" ou \"Autorização\"."),
		mk("Consulta de Rede Credenciada", "Quando o cliente solicitar busca por médicos, clínicas, exames, laboratórios ou se contexto contiver \"2\" ou \"Rede Credenciada\"."),
	}
}

func matchedNames(caller string) string {
	var names []string
	for _, p := range matchProceduresByCallerTranscript(caller, liviaProcedures()) {
		names = append(names, p.Name)
	}
	sort.Strings(names)
	return strings.Join(names, " | ")
}

func TestMatchProceduresByCallerTranscript(t *testing.T) {
	cases := []struct{ caller, want string }{
		{"É, eu queria... a segunda via do meu boleto.", "Segunda Via de Boletos e Financeiro"},
		{"Claro... 212... 943... 232", "Identificação/Autorização | Identificaçãos"},
		{"Claro... 212", ""},
		{"quero falar com um atendente humano", "Atendimento Humano e Transferência Direta"},
		{"meu plano está ativo ou bloqueado?", "Situação do Plano"},
		{"quero parcelar a minha dívida", "Negociação de Parcelamento"},
		{"recebi uma ligação pedindo minha senha, acho que é golpe", "Alerta de Golpe e Contatos Suspeitos"},
		{"queria saber da autorização do meu exame", "Consulta de Autorizações"},
		{"Oi, tudo bem. Lívia, aqui é a Antônia.", ""},
		{"Tá, calma aí, deixa eu pegar aqui", ""},
		// Falas de uma consulta de rede credenciada que ativaram boleto, parcelamento, situação
		// do plano e alerta de golpe por causa de "não" e "pode".
		{"Não", ""},
		{"Não, nossa, cê pode me falá duas opções", ""},
		{"Pode falá", ""},
		{"Sim", ""},
		{"Não, não, tá bom", ""},
		{"Eu queria negociar meu valor em aberto.", "Negociação de Parcelamento"},
		{"queria ver onde tem um médico ortopedista aqui na minha cidade", "Consulta de Rede Credenciada"},
	}
	for _, c := range cases {
		if got := matchedNames(c.caller); got != c.want {
			t.Errorf("fala %q:\n  esperava: %s\n  veio:     %s", c.caller, c.want, got)
		}
	}
}
