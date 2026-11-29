package runtime

import "testing"

func TestIsClosingExchange(t *testing.T) {
	cases := []struct {
		name, caller, agent string
		want                bool
	}{
		{"despedida real da conversa", "Anotado. Não, não, obrigado, tá", "Tá bom. De nada, Antônio. Precisando, é só chama. Tenha uma boa noite.", true},
		{"tchau dos dois", "Tá bom, tchau", "Tchau.", true},
		{"só isso + ótimo dia", "não, era só isso mesmo", "Perfeito! A GEAP agradece o seu contato. Tenha um ótimo dia!", true},
		{"saudação inicial não é despedida", "Oi, tudo bem", "Boa noite, sou a Livia, assistente virtual da GEAP. Com quem eu falo?", false},
		{"cliente agradece no meio, agente segue", "obrigado", "De nada! Posso ajudar em mais alguma coisa?", false},
		{"cliente agradece, agente pede dado", "tá, obrigada", "Por nada. Agora me informe o CPF do beneficiário.", false},
		{"agente se despede mas cliente pediu outra coisa", "eu também queria um ortopedista", "Claro. Tenha uma boa noite.", false},
		{"cliente mudo", "", "Tenha uma boa noite.", false},
		{"pergunta de silêncio", "tchau", "Alô, você ainda está me ouvindo?", false},
		{"agente anuncia que desligou", "Tchau", "Ligação encerrada.", true},
		{"tchau + ligação encerrada", "Tcha Tchau", "Tchau. Ligação encerrada.", true},
		{"oferta de despedida não é pergunta", "Não, não, obrigado, tá? Essas já servem", "Certo, se precisar de algo mais, é só falar. Boa noite.", true},
		{"oferta com pergunta segue a conversa", "obrigado", "Se precisar de algo mais, é só falar. Posso ajudar em mais alguma coisa?", false},
		{"agente vai encerrar mas cliente não fechou", "espera, tenho outra dúvida", "Vou encerrar a ligação.", false},
		{"transcrição do cliente ainda incompleta", "Tcha", "Tchau.", false},
	}
	for _, c := range cases {
		if got := isClosingExchange(c.caller, c.agent); got != c.want {
			t.Errorf("%s: esperava %v, veio %v", c.name, c.want, got)
		}
	}
}

func TestIsAgentFarewell(t *testing.T) {
	cases := map[string]bool{
		"Tchau.":                                 true,
		"Ligação encerrada.":                     true,
		"A GEAP agradece o seu contato.":         true,
		"Boa noite.":                             false,
		"Posso te ajudar com mais alguma coisa?": false,
		"Um momento.":                            false,
		"":                                       false,
	}
	for agent, want := range cases {
		if got := isAgentFarewell(agent); got != want {
			t.Errorf("%q: esperava %v, veio %v", agent, want, got)
		}
	}
}
