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
	}
	for _, c := range cases {
		if got := isClosingExchange(c.caller, c.agent); got != c.want {
			t.Errorf("%s: esperava %v, veio %v", c.name, c.want, got)
		}
	}
}
