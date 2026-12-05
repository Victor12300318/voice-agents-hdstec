// Package agents concentra as regras de domínio do Agent: o que é aceito ao salvar
// o Draft e o que é exigido para Publish.
package agents

import (
	"fmt"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"

	"voiceagent/internal/store"
	"voiceagent/internal/variables"
	"voiceagent/internal/voice"
)

// SystemTools disponíveis na plataforma.
var SystemTools = []string{
	"encerrar_conversa",
	"end_call",
	"transferir_numero",
	"transferir_agente",
	"transfer_to_agent",
	"detectar_idioma",
	"language_detection",
	"pular_vez",
	"skip_turn",
	"atualizar_estado",
	"update_state",
	"reproduzir_dtmf",
	"play_keypad_touch_tone",
	"detectar_correio_voz",
	"guardiao_jev",
	"jev_guardian",
}

// ResolveVoice confere a voz contra o Catalog do provider e, se ele tiver uma, contra a biblioteca
// de vozes. Devolve o ID na grafia do provider e, quando a voz não pode ser usada, o motivo.
//
// Voz errada não falha na conexão: o provider aceita a sessão e a derruba na primeira fala, ou
// (nos modelos que não usam a biblioteca) troca a voz em silêncio. Por isso, na dúvida, recusa.
func ResolveVoice(p voice.Provider, model, id string) (canonical string, problem string) {
	id = strings.TrimSpace(id)
	cat := p.Catalog()
	for _, v := range cat.Voices {
		if strings.EqualFold(v.ID, id) {
			return v.ID, ""
		}
	}
	lib, ok := p.(voice.VoiceLibrarian)
	if !ok || id == "" {
		return id, fmt.Sprintf("voz %q não existe em %s", id, cat.Label)
	}
	voices, loaded := lib.LibraryVoices()
	v, found := voice.FindLibraryVoice(voices, id)
	switch {
	case found:
		for _, m := range lib.LibraryModels() {
			if m == model {
				return v.ID, ""
			}
		}
		return v.ID, fmt.Sprintf("a voz %q é da biblioteca de vozes e só funciona com %s; troque o modelo ou escolha uma voz clássica",
			v.Name, strings.Join(lib.LibraryModels(), ", "))
	case !loaded:
		return id, fmt.Sprintf("a biblioteca de vozes de %s ainda não carregou; tente de novo em instantes", cat.Label)
	}
	return id, fmt.Sprintf("voz %q não existe em %s", id, cat.Label)
}

// ValidateDraft checa formato ao salvar. Compatibilidade com o provider é checada só no Publish,
// para permitir trocar o provider e ajustar modelo/voz depois.
func ValidateDraft(u *store.AgentUpdate, reg *voice.Registry) []string {
	var errs []string
	add := func(f string, a ...any) { errs = append(errs, fmt.Sprintf(f, a...)) }

	u.Name = strings.TrimSpace(u.Name)
	if u.Name == "" || utf8.RuneCountInString(u.Name) > 100 {
		add("nome é obrigatório (máx. 100 caracteres)")
	}
	if utf8.RuneCountInString(u.Description) > 500 {
		add("descrição: máx. 500 caracteres")
	}
	if u.Provider != "" {
		if p, err := reg.Get(u.Provider); err != nil {
			add("provider desconhecido: %s", u.Provider)
		} else if canonical, problem := ResolveVoice(p, u.Model, u.Voice); problem == "" {
			// Guarda a voz na grafia do provider ("kore" -> "Kore"); voz incompatível só barra o Publish.
			u.Voice = canonical
		}
	}
	if _, err := time.LoadLocation(u.Timezone); err != nil || u.Timezone == "" {
		add("fuso horário inválido: %q", u.Timezone)
	}
	if len(u.SystemPrompt) > 100_000 {
		add("System Prompt: máx. 100.000 caracteres")
	}
	if utf8.RuneCountInString(u.FirstMessage) > 2000 {
		add("First Message: máx. 2.000 caracteres")
	}
	if u.MaxDurationSeconds < 30 || u.MaxDurationSeconds > 3600 {
		add("duração máxima deve estar entre 30 e 3600 segundos")
	}
	seen := map[string]bool{}
	for i := range u.Variables {
		v := &u.Variables[i]
		v.Name = strings.TrimSpace(v.Name)
		switch {
		case !variables.ValidName(v.Name):
			add("Variable %q: use letras minúsculas, números e _ (começando por letra ou _)", v.Name)
		case variables.IsSystem(v.Name):
			add("Variable %q é uma System Variable reservada", v.Name)
		case seen[v.Name]:
			add("Variable %q declarada mais de uma vez", v.Name)
		}
		seen[v.Name] = true
	}
	if u.InitiationWebhookURL != "" {
		if p, err := url.Parse(u.InitiationWebhookURL); err != nil || (p.Scheme != "http" && p.Scheme != "https") || p.Host == "" {
			add("Initiation Webhook: URL http(s) inválida")
		}
	}
	if u.InitiationWebhookTimeout == 0 {
		u.InitiationWebhookTimeout = 3000
	} else if u.InitiationWebhookTimeout < 500 || u.InitiationWebhookTimeout > 10_000 {
		add("timeout do Initiation Webhook deve estar entre 500 e 10000 ms")
	}
	for _, t := range u.SystemTools {
		if !contains(SystemTools, t) {
			add("System Tool desconhecida: %s", t)
		}
	}
	errs = append(errs, validatePostCall(u.SystemToolsConfig.PostCall)...)
	errs = append(errs, validateNumberTransfers(u.SystemToolsConfig.TransferToNumber)...)
	errs = append(errs, validateConversationFlow(u.SystemToolsConfig.ConversationFlow)...)
	if l := u.SystemToolsConfig.CallLimits; l != nil {
		if l.ConcurrencyLimit < 0 || l.ConcurrencyLimit > 1000 {
			add("Limites de chamadas: simultâneas deve ficar entre 1 e 1.000 (ou vazio para sem limite)")
		}
		if l.DailyLimit < 0 || l.DailyLimit > 1_000_000 {
			add("Limites de chamadas: por dia deve ficar entre 1 e 1.000.000 (ou vazio para sem limite)")
		}
		l.BusyMessage = strings.TrimSpace(l.BusyMessage)
		if utf8.RuneCountInString(l.BusyMessage) > 300 {
			add("Limites de chamadas: mensagem de ocupado com até 300 caracteres")
		}
	}
	return errs
}

// validateConversationFlow checa os tempos de silêncio e as mensagens de encerramento.
func validateConversationFlow(f *store.ConversationFlowConfig) []string {
	if f == nil {
		return nil
	}
	var errs []string
	add := func(s string, a ...any) { errs = append(errs, fmt.Sprintf(s, a...)) }

	if f.TurnTimeoutSecs != 0 && (f.TurnTimeoutSecs < 3 || f.TurnTimeoutSecs > 120) {
		add("Fluxo da conversa: o tempo de silêncio até perguntar deve ficar entre 3 e 120 segundos")
	}
	if f.SilenceEndCallTimeoutSecs != 0 && (f.SilenceEndCallTimeoutSecs < 10 || f.SilenceEndCallTimeoutSecs > 600) {
		add("Fluxo da conversa: o tempo de silêncio até encerrar deve ficar entre 10 e 600 segundos")
	}
	if f.TurnTimeoutSecs > 0 && f.SilenceEndCallTimeoutSecs > 0 && f.SilenceEndCallTimeoutSecs <= f.TurnTimeoutSecs {
		add("Fluxo da conversa: o tempo até encerrar precisa ser maior que o tempo até perguntar")
	}
	f.MaxDurationMessage = strings.TrimSpace(f.MaxDurationMessage)
	f.VoicemailMessage = strings.TrimSpace(f.VoicemailMessage)
	if utf8.RuneCountInString(f.MaxDurationMessage) > 500 {
		add("Fluxo da conversa: mensagem de duração máxima com até 500 caracteres")
	}
	if utf8.RuneCountInString(f.VoicemailMessage) > 1000 {
		add("Fluxo da conversa: recado de caixa postal com até 1.000 caracteres")
	}
	return errs
}

// validateNumberTransfers checa e normaliza as regras de transfer_to_number.
func validateNumberTransfers(tc *store.TransferToNumberToolConfig) []string {
	if tc == nil {
		return nil
	}
	var errs []string
	add := func(f string, a ...any) { errs = append(errs, fmt.Sprintf(f, a...)) }

	if len(tc.Transfers) > 20 {
		add("Transferir para número: máx. 20 regras")
	}
	seen := map[string]bool{}
	for i := range tc.Transfers {
		r := &tc.Transfers[i]
		n := i + 1
		r.Condition = strings.TrimSpace(r.Condition)
		r.Destination = strings.TrimSpace(r.Destination)
		lower := strings.ToLower(r.Destination)
		isSIP := strings.HasPrefix(lower, "sip:") || strings.HasPrefix(lower, "sips:")
		hasVar := strings.Contains(r.Destination, "{{")
		// O tipo acompanha o que foi digitado; variável pura ({{ramal}}) mantém o tipo escolhido.
		if isSIP {
			r.DestinationType = "sip_uri"
		} else if r.DestinationType != "sip_uri" || !hasVar {
			r.DestinationType = "phone"
		}

		switch {
		case r.Destination == "":
			add("Transferir para número, regra %d: informe o destino", n)
		case strings.ContainsAny(r.Destination, " \t\r\n<>\"") && !hasVar:
			add("Transferir para número, regra %d: o destino não pode ter espaços nem < > \"", n)
		case isSIP && !hasVar && !strings.Contains(r.Destination, "@"):
			add("Transferir para número, regra %d: SIP URI inválida (ex.: sip:8016@pbx.exemplo.com:5060)", n)
		case !isSIP && !hasVar && !phoneLike(r.Destination):
			add("Transferir para número, regra %d: use um número (ex.: +5511999998888), um ramal ou uma SIP URI", n)
		}
		if seen[lower] && r.Destination != "" {
			add("Transferir para número, regra %d: destino repetido", n)
		}
		seen[lower] = true
		if r.Condition == "" && len(tc.Transfers) > 1 {
			add("Transferir para número, regra %d: descreva quando usar este destino", n)
		}
		if utf8.RuneCountInString(r.Condition) > 1000 {
			add("Transferir para número, regra %d: condição com máx. 1.000 caracteres", n)
		}

		if len(r.CustomSIPHeaders) > 20 {
			add("Transferir para número, regra %d: máx. 20 cabeçalhos SIP", n)
		}
		if len(r.CustomSIPHeaders) > 0 && !isSIP {
			add("Transferir para número, regra %d: cabeçalhos SIP só valem para destino SIP URI", n)
		}
		clean := r.CustomSIPHeaders[:0]
		for _, h := range r.CustomSIPHeaders {
			h.Key = strings.TrimSpace(h.Key)
			h.Value = strings.TrimSpace(h.Value)
			if h.Key == "" && h.Value == "" {
				continue
			}
			if h.Type != "dynamic" {
				h.Type = "static"
			}
			if !sipHeaderName(h.Key) {
				add("Transferir para número, regra %d: nome de cabeçalho SIP inválido %q (até 64 letras, números e hífens)", n, h.Key)
			}
			if h.Value == "" {
				add("Transferir para número, regra %d: cabeçalho %q sem valor", n, h.Key)
			}
			clean = append(clean, h)
		}
		r.CustomSIPHeaders = clean
	}
	return errs
}

func phoneLike(s string) bool {
	digits := 0
	for i, c := range s {
		switch {
		case c >= '0' && c <= '9':
			digits++
		case c == '+' && i == 0, c == '*', c == '#':
		default:
			return false
		}
	}
	return digits >= 2 && digits <= 20
}

func sipHeaderName(s string) bool {
	if s == "" || len(s) > 64 || strings.HasPrefix(s, "-") || strings.HasSuffix(s, "-") || strings.Contains(s, "--") {
		return false
	}
	for _, c := range s {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-') {
			return false
		}
	}
	return true
}

var dataCollectionTypes = []string{"string", "boolean", "integer", "number"}

// validatePostCall checa e normaliza a configuração de análise pós-chamada.
func validatePostCall(pc *store.PostCallConfig) []string {
	if pc == nil {
		return nil
	}
	var errs []string
	add := func(f string, a ...any) { errs = append(errs, fmt.Sprintf(f, a...)) }

	if len(pc.DataCollection) > 50 {
		add("Coleta de dados: máx. 50 itens")
	}
	seen := map[string]bool{}
	for i := range pc.DataCollection {
		d := &pc.DataCollection[i]
		d.Identifier = strings.TrimSpace(d.Identifier)
		d.Description = strings.TrimSpace(d.Description)
		if d.Type == "" {
			d.Type = "string"
		}
		switch {
		case d.Identifier == "" || utf8.RuneCountInString(d.Identifier) > 80:
			add("Coleta de dados: identificador é obrigatório (máx. 80 caracteres)")
		case seen[strings.ToLower(d.Identifier)]:
			add("Coleta de dados: identificador %q repetido", d.Identifier)
		}
		seen[strings.ToLower(d.Identifier)] = true
		if !contains(dataCollectionTypes, d.Type) {
			add("Coleta de dados %q: tipo inválido %q", d.Identifier, d.Type)
		}
		if d.Description == "" {
			add("Coleta de dados %q: descrição é obrigatória", d.Identifier)
		} else if utf8.RuneCountInString(d.Description) > 4000 {
			add("Coleta de dados %q: descrição com máx. 4.000 caracteres", d.Identifier)
		}
		cleanEnum := d.Enum[:0]
		for _, e := range d.Enum {
			if e = strings.TrimSpace(e); e != "" {
				cleanEnum = append(cleanEnum, e)
			}
		}
		d.Enum = cleanEnum
		if len(d.Enum) > 0 && d.Type != "string" {
			add("Coleta de dados %q: valores permitidos só se aplicam ao tipo string", d.Identifier)
		}
	}

	if len(pc.EvaluationCriteria) > 30 {
		add("Critérios de avaliação: máx. 30")
	}
	seenCrit := map[string]bool{}
	for i := range pc.EvaluationCriteria {
		c := &pc.EvaluationCriteria[i]
		c.ID = strings.TrimSpace(c.ID)
		c.Name = strings.TrimSpace(c.Name)
		c.Prompt = strings.TrimSpace(c.Prompt)
		if c.Name == "" {
			c.Name = c.ID
		}
		switch {
		case c.ID == "" || utf8.RuneCountInString(c.ID) > 80:
			add("Critério de avaliação: id é obrigatório (máx. 80 caracteres)")
		case seenCrit[strings.ToLower(c.ID)]:
			add("Critério de avaliação: id %q repetido", c.ID)
		}
		seenCrit[strings.ToLower(c.ID)] = true
		if c.Prompt == "" {
			add("Critério de avaliação %q: descrição do critério é obrigatória", c.ID)
		} else if utf8.RuneCountInString(c.Prompt) > 4000 {
			add("Critério de avaliação %q: descrição com máx. 4.000 caracteres", c.ID)
		}
	}

	pc.WebhookURL = strings.TrimSpace(pc.WebhookURL)
	if pc.WebhookURL != "" {
		if p, err := url.Parse(pc.WebhookURL); err != nil || (p.Scheme != "http" && p.Scheme != "https") || p.Host == "" {
			add("Webhook pós-chamada: URL http(s) inválida")
		}
	}
	return errs
}

// ValidatePublish lista o que impede transformar o Draft numa Agent Version.
func ValidatePublish(cfg store.AgentConfig, reg *voice.Registry) []string {
	var errs []string
	add := func(f string, a ...any) { errs = append(errs, fmt.Sprintf(f, a...)) }

	if cfg.Provider == "" {
		add("escolha um Voice Provider")
	} else if p, err := reg.Get(cfg.Provider); err != nil {
		add("Voice Provider indisponível: %s", cfg.Provider)
	} else {
		cat := p.Catalog()
		if !cat.HasModel(cfg.Model) {
			add("modelo %q não existe em %s", cfg.Model, cat.Label)
		}
		if _, problem := ResolveVoice(p, cfg.Model, cfg.Voice); problem != "" {
			add("%s", problem)
		}
		if !cat.HasLanguage(cfg.Language) {
			add("idioma %q não suportado por %s", cfg.Language, cat.Label)
		}
		if cfg.MaxDurationSeconds > cat.MaxSessionSeconds {
			add("duração máxima acima do limite de %s (%d s)", cat.Label, cat.MaxSessionSeconds)
		}
	}
	if strings.TrimSpace(cfg.SystemPrompt) == "" {
		add("System Prompt é obrigatório")
	}
	declared := map[string]bool{}
	for _, v := range cfg.Variables {
		declared[v.Name] = true
	}
	texts := []string{cfg.SystemPrompt, cfg.FirstMessage}
	for _, p := range cfg.Procedures {
		texts = append(texts, p.Content, p.Trigger)
		texts = append(texts, p.Guardrails...)
	}
	for _, name := range variables.References(texts...) {
		if !variables.IsSystem(name) && !declared[name] {
			add("{{%s}} é usada mas não foi declarada como Variable", name)
		}
	}
	if len(cfg.Variables) > 0 && cfg.InitiationWebhookURL == "" {
		add("há Dynamic Variables declaradas, mas nenhum Initiation Webhook configurado")
	}
	return errs
}

func contains(xs []string, x string) bool {
	for _, v := range xs {
		if v == x {
			return true
		}
	}
	return false
}
