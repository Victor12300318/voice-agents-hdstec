package runtime

import "strings"

// Encerramento de segurança: o modelo às vezes se despede sem chamar end_call (no GPT-Live o
// Speaker fala a despedida sozinho, sem delegar ao Reasoner, que é quem tem as ferramentas).
// Quando o Caller já encerrou o assunto e o Agent respondeu com uma despedida, o runtime
// desliga depois que a fala termina de tocar.

// Frases de despedida do Agent. "boa noite"/"bom dia" sozinhos ficam de fora: são saudação.
var agentFarewellMarkers = []string{
	"tenha um otimo", "tenha uma otima", "tenha um bom", "tenha uma boa", "tenha um excelente", "tenha uma excelente",
	"tchau", "ate logo", "ate mais", "ate a proxima", "ate breve",
	"obrigada por ligar", "obrigado por ligar", "agradece a sua ligacao", "agradece sua ligacao",
	"agradece o seu contato", "agradece seu contato", "agradecemos a sua ligacao", "agradecemos o seu contato",
	"precisando, e so chama", "precisando e so chama",
}

// Sinais de que o Caller deu o atendimento por encerrado.
var callerClosingMarkers = []string{
	"tchau", "obrigad", "valeu", "so isso", "nada mais", "mais nada", "ate logo", "ate mais", "era isso",
}

// Se o Agent ainda está perguntando algo, a conversa não acabou.
var agentStillAskingMarkers = []string{
	"posso ajudar", "posso te ajudar", "mais alguma", "algo mais", "ainda esta", "me ouvindo",
}

func containsAny(text string, markers []string) bool {
	for _, m := range markers {
		if strings.Contains(text, m) {
			return true
		}
	}
	return false
}

// isClosingExchange diz se a última fala do Caller encerrou o assunto e a resposta do Agent
// foi uma despedida.
func isClosingExchange(callerTurn, agentTurn string) bool {
	caller := foldDiacriticsPT(callerTurn)
	agent := foldDiacriticsPT(agentTurn)
	if strings.TrimSpace(caller) == "" || strings.TrimSpace(agent) == "" {
		return false
	}
	if strings.Contains(agent, "?") || containsAny(agent, agentStillAskingMarkers) {
		return false
	}
	return containsAny(caller, callerClosingMarkers) && containsAny(agent, agentFarewellMarkers)
}
