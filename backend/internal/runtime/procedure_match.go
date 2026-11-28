package runtime

import (
	"regexp"
	"strings"

	"voiceagent/internal/store"
)

// Casamento da fala do Caller com os gatilhos (Triggers) dos Procedures.
//
// A versão anterior ativava um Procedure por qualquer palavra em comum com o gatilho, inclusive
// palavras de cláusulas negativas ("NÃO acione quando o cliente só pedir a segunda via...") e
// palavras presentes em quase todos os gatilhos. Um pedido de boleto ativava 7 de 11 Procedures.
// Agora cada Procedure recebe uma pontuação e só os mais bem pontuados são ativados.

// Trechos do gatilho que dizem quando NÃO acionar não contam como palavra-chave.
var negativeTriggerClause = regexp.MustCompile(`(?i)\bn[ãa]o\s+(acione|acionar|use|usar|utilize|utilizar|ative|ativar|aplique|aplicar)\b[^.\n]*`)

func positiveTriggerText(trigger string) string {
	return negativeTriggerClause.ReplaceAllString(trigger, " ")
}

func tokensMatch(procToken, callerToken string) bool {
	if procToken == callerToken {
		return true
	}
	// Radical em comum (>= 5 letras): "boletos" <-> "boleto", "cadastral" <-> "cadastro".
	return len(procToken) >= 5 && len(callerToken) >= 5 && procToken[:5] == callerToken[:5]
}

var boletoCallerKeywords = []string{"boleto", "segunda via", "2 via", "2a via", "fatura", "mensalidade", "vencimento", "cobranca", "codigo de barras"}

// matchProceduresByCallerTranscript devolve os Procedures cujo gatilho melhor corresponde à fala.
func matchProceduresByCallerTranscript(callerText string, procs []store.ProcedureSnapshot) []store.ProcedureSnapshot {
	foldedCaller := foldDiacriticsPT(callerText)
	if len(foldedCaller) < 3 {
		return nil
	}
	callerTokens := tokenizeTriggerWords(callerText)
	digitCount := 0
	for _, r := range foldedCaller {
		if r >= '0' && r <= '9' {
			digitCount++
		}
	}

	type candidate struct {
		proc   store.ProcedureSnapshot
		spec   string
		tokens map[string]bool
	}
	var cands []candidate
	docFreq := map[string]int{}
	for _, p := range procs {
		if !p.Active {
			continue
		}
		specText := p.Name + " " + positiveTriggerText(p.Trigger)
		c := candidate{proc: p, spec: foldDiacriticsPT(specText), tokens: map[string]bool{}}
		for _, t := range tokenizeTriggerWords(specText) {
			c.tokens[t] = true
		}
		for t := range c.tokens {
			docFreq[t]++
		}
		cands = append(cands, c)
	}
	if len(cands) == 0 {
		return nil
	}
	// Palavra presente em muitos gatilhos não distingue nenhum deles.
	maxDocFreq := len(cands) / 3
	if maxDocFreq < 1 {
		maxDocFreq = 1
	}

	scores := make([]int, len(cands))
	top := 0
	for i, c := range cands {
		score := 0
		for pt := range c.tokens {
			if docFreq[pt] > maxDocFreq {
				continue
			}
			for _, ct := range callerTokens {
				if tokensMatch(pt, ct) {
					score++
					break
				}
			}
		}
		// Assuntos de boleto: sinônimos comuns que o gatilho pode não listar.
		if strings.Contains(c.spec, "boleto") || strings.Contains(c.spec, "segunda via") || strings.Contains(c.spec, "financeiro") {
			if containsAny(foldedCaller, boletoCallerKeywords) {
				score += 2
			}
		}
		// Identificação: o Caller está ditando um CPF (9+ dígitos) ou falou em CPF.
		if strings.Contains(c.spec, "cpf") || strings.Contains(c.spec, "identificac") {
			if digitCount >= 9 || strings.Contains(foldedCaller, "cpf") {
				score += 2
			}
		}
		scores[i] = score
		if score > top {
			top = score
		}
	}
	if top == 0 {
		return nil
	}
	// Só os que chegam perto do melhor: evita ativar quem casou por uma palavra solta.
	threshold := (top*6 + 9) / 10
	var matched []store.ProcedureSnapshot
	for i, c := range cands {
		if scores[i] >= threshold {
			matched = append(matched, c.proc)
		}
	}
	return matched
}

// buildOnDemandProcedureIndex monta o índice (nome + gatilho) usado quando os Procedures são
// carregados sob demanda: o texto de cada um só chega ao modelo por ativar_procedure.
func buildOnDemandProcedureIndex(procs []store.ProcedureSnapshot) string {
	var sb strings.Builder
	sb.WriteString("## PROCEDIMENTOS DE ATENDIMENTO (CARREGADOS SOB DEMANDA — PRIORIDADE MÁXIMA):\n")
	sb.WriteString("Abaixo está apenas o índice: nome e quando aplicar. O fluxo, as regras e as ferramentas de cada assunto estão dentro do procedimento.\n")
	sb.WriteString("REGRA OBRIGATÓRIA: assim que a solicitação do cliente corresponder a um gatilho abaixo, chame a ferramenta ativar_procedure com o nome exato ANTES de conduzir o assunto, e siga à risca as instruções devolvidas. ")
	sb.WriteString("Não improvise o fluxo, não chame ferramentas de negócio e não informe regras de um assunto cujo procedimento você ainda não recebeu. ")
	sb.WriteString("Procedimentos cujas instruções você já recebeu nesta chamada não precisam ser ativados de novo.\n")
	for _, p := range procs {
		if !p.Active {
			continue
		}
		trigger := strings.TrimSpace(p.Trigger)
		if trigger == "" {
			trigger = "Quando outro procedimento mandar seguir este."
		}
		sb.WriteString("\n- PROCEDIMENTO \"" + p.Name + "\": " + trigger)
	}
	sb.WriteString("\n")
	return sb.String()
}
