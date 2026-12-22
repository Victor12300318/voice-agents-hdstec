package openai

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"

	"voiceagent/internal/voice"
)

func TestOpenAICatalogCompliance(t *testing.T) {
	p := New("")
	voice.VerifyCatalogCompliance(t, p.Catalog())
}

func TestOpenAIConnectRequiresKey(t *testing.T) {
	p := New("")
	_, err := p.Connect(context.Background(), voice.SessionConfig{Model: "gpt-4o-realtime-preview"})
	if err == nil {
		t.Fatal("esperava erro sem chave de API")
	}
}

func TestOpenAIDispatchEvents(t *testing.T) {
	sess := &openAISession{events: make(chan voice.Event, 16)}

	// 1. Áudio delta (base64)
	fakePCM := []byte{0x01, 0x02, 0x03, 0x04}
	b64 := base64.StdEncoding.EncodeToString(fakePCM)
	audioMsg, _ := json.Marshal(map[string]string{
		"type":  "response.audio.delta",
		"delta": b64,
	})
	sess.dispatch(audioMsg)

	select {
	case ev := <-sess.events:
		if ev.Type != voice.EventAudio || len(ev.Audio) != 4 {
			t.Fatalf("evento de áudio incorreto: %+v", ev)
		}
	default:
		t.Fatal("evento de áudio não recebido")
	}

	// 2. Interrupção por detecção de fala
	speechStarted, _ := json.Marshal(map[string]string{"type": "input_audio_buffer.speech_started"})
	sess.dispatch(speechStarted)

	select {
	case ev := <-sess.events:
		if ev.Type != voice.EventInterrupted {
			t.Fatalf("esperava interrupção, veio %+v", ev)
		}
	default:
		t.Fatal("evento de interrupção não recebido")
	}

	// 3. Chamada de função
	funcCall, _ := json.Marshal(map[string]string{
		"type":      "response.function_call_arguments.done",
		"call_id":   "call_openai_123",
		"name":      "consultar_saldo",
		"arguments": `{"cpf":"12345678900"}`,
	})
	sess.dispatch(funcCall)

	select {
	case ev := <-sess.events:
		if ev.Type != voice.EventToolCall || ev.ToolCall.Name != "consultar_saldo" {
			t.Fatalf("evento de tool call incorreto: %+v", ev)
		}
		if ev.ToolCall.Args["cpf"] != "12345678900" {
			t.Fatalf("argumentos incorretos: %+v", ev.ToolCall.Args)
		}
	default:
		t.Fatal("evento de tool call não recebido")
	}
}

func TestOpenAIDelegationModelsCatalog(t *testing.T) {
	p := New("")
	cat := p.Catalog()
	if len(cat.DelegationModels) == 0 {
		t.Fatal("esperava DelegationModels preenchido no catálogo OpenAI")
	}
	foundDefault := false
	for _, dm := range cat.DelegationModels {
		if dm.Default {
			foundDefault = true
		}
	}
	if !foundDefault {
		t.Fatal("esperava um modelo de delegação padrão no catálogo OpenAI")
	}
}

func TestOpenAILiveDispatchMarksFirstOutputAudio(t *testing.T) {
	sess := &openAILiveSession{
		events:             make(chan voice.Event, 16),
		firstMessagePrimed: true,
	}
	// Silêncio puro antes da fala não deve marcar firstOutputAudioReceived
	silentMsg, _ := json.Marshal(map[string]string{
		"type":  "session.output_audio.delta",
		"delta": base64.StdEncoding.EncodeToString(make([]byte, 320)),
	})
	sess.dispatch(silentMsg)
	if sess.firstOutputAudioReceived.Load() {
		t.Fatal("silêncio puro não deveria marcar firstOutputAudioReceived")
	}

	// Áudio audível deve marcar firstOutputAudioReceived e emitir EventAudio
	audiblePCM := []byte{0x00, 0x02, 0x00, 0x02}
	audibleMsg, _ := json.Marshal(map[string]string{
		"type":  "session.output_audio.delta",
		"delta": base64.StdEncoding.EncodeToString(audiblePCM),
	})
	sess.dispatch(audibleMsg)
	if !sess.firstOutputAudioReceived.Load() {
		t.Fatal("esperava firstOutputAudioReceived=true após áudio audível")
	}
	if sess.turnTimer != nil {
		sess.turnTimer.Stop()
	}
}

func TestOpenAILiveSpawnThinkingPolicyAndModelResolution(t *testing.T) {
	if got := resolveDelegationModel(""); got != "gpt-5.6-terra" {
		t.Fatalf("esperava gpt-5.6-terra como padrão estilo Vapi, veio %s", got)
	}
	if got := resolveDelegationModel("gpt-4.1-nano"); got != "gpt-5.6-terra" {
		t.Fatalf("esperava redirecionamento de modelo encerrado para gpt-5.6-terra, veio %s", got)
	}

	classicPrompt := "# Personality\nVocê é a Lívia, assistente cordial da GEAP.\n\n# Actions\n1. Chame consultar_beneficiario_migracao passando o CPF."
	cfg := voice.SessionConfig{
		AgentName:      "Lívia",
		Language:       "pt-BR",
		VoicePrompt:    classicPrompt,
		ReasonerPrompt: "## SKILLS:\n### PROCEDIMENTO: Segunda Via\n1. Valide CPF em consultar_beneficiario_migracao\n\n" + classicPrompt,
		SkillSummaries: []voice.SkillSummary{
			{Name: "Segunda Via de Boletos", Description: "Quando o cliente pedir segunda via de boleto"},
		},
		PersonalityPacks: []string{"unhurried", "patient-numbers"},
		Tools: []voice.ToolSpec{
			{Name: "ativar_procedure", Description: "Interna"},
			{Name: "consultar_beneficiario_migracao", Description: "Consulta beneficiário pelo CPF"},
		},
	}

	speakerPrompt := buildLiveSpeakerInstructions(cfg, "Boa tarde, sou a Lívia.")
	reasonerPrompt := buildLiveReasonerInstructions(cfg)

	if !strings.Contains(speakerPrompt, "<|SpawnThinking|>") {
		t.Fatal("esperava token oficial <|SpawnThinking|> nas instruções do Speaker")
	}
	if strings.Contains(speakerPrompt, "# Actions") {
		t.Fatal("seção # Actions de regras/ferramentas não deve vazar para o Speaker")
	}
	if !strings.Contains(speakerPrompt, "Procedure [Segunda Via de Boletos]") {
		t.Fatal("esperava resumo curto de 1 linha da Skill no Speaker")
	}
	if !strings.Contains(reasonerPrompt, "PROCEDIMENTO: Segunda Via") {
		t.Fatal("esperava procedimento completo dentro do Reasoner")
	}
	liveTools := openAILiveTools(cfg.Tools, false)
	if len(liveTools) != 1 || liveTools[0]["name"] != "consultar_beneficiario_migracao" {
		t.Fatalf("esperava apenas ferramentas reais no Reasoner sem ativar_procedure, veio %+v", liveTools)
	}
}

// Cada modelo GPT-Live do catálogo abre a sessão com o próprio id (um id fora da lista cairia no
// gpt-live-1 sem avisar) e recebe a redação de delegação que o guia da OpenAI indica para ele.
func TestOpenAILiveModelsResolveAndDelegationWording(t *testing.T) {
	for model, want := range map[string]string{
		"gpt-live-1": "gpt-live-1", "gpt-live-1.1": "gpt-live-1.1", "gpt-live-1.2": "gpt-live-1.2",
		" GPT-Live-1.2 ": "gpt-live-1.2", "": "gpt-live-1", "gpt-live-9": "gpt-live-1",
	} {
		if got := resolveLiveModel(model); got != want {
			t.Errorf("resolveLiveModel(%q) = %q, queria %q", model, got, want)
		}
	}
	cat := New("").Catalog()
	for _, m := range cat.Models {
		if strings.HasPrefix(m.ID, "gpt-live") && resolveLiveModel(m.ID) != m.ID {
			t.Errorf("o modelo %s está no catálogo mas abriria a sessão como %s", m.ID, resolveLiveModel(m.ID))
		}
	}
	if !cat.HasModel("gpt-live-1.2") {
		t.Error("o catálogo precisa oferecer o GPT-Live 1.2")
	}
	tools := []voice.ToolSpec{{Name: "consultar", Description: "Consulta."}}
	for model, spawn := range map[string]bool{"gpt-live-1": true, "gpt-live-1.1": false, "gpt-live-1.2": false} {
		p := buildLiveSpeakerInstructions(voice.SessionConfig{Model: model, Language: "pt-BR", SpeakerPrompt: "Você é a Ana.", Tools: tools}, "")
		if got := strings.Contains(p, "<|SpawnThinking|>"); got != spawn {
			t.Errorf("%s: <|SpawnThinking|> no prompt = %v, queria %v", model, got, spawn)
		}
		if got := strings.Contains(p, "Delegate to the backend when:"); got == spawn {
			t.Errorf("%s: redação \"Delegate to the backend\" = %v, queria %v", model, got, !spawn)
		}
	}
}

// As vozes novas do GPT-Live só existem no protocolo Live: precisam constar nas duas listas, senão
// seriam trocadas pela voz padrão.
func TestOpenAILiveVoicesAreRegistered(t *testing.T) {
	for _, id := range []string{"senda", "lino", "aabha", "sandeul", "bailin", "tanyang", "yaz", "orkun", "yomna", "nader", "bossa", "noeul"} {
		if got := resolveLiveVoice(id); got != id {
			t.Errorf("resolveLiveVoice(%q) = %q", id, got)
		}
		if !liveOnlyVoices[id] {
			t.Errorf("%s precisa estar em liveOnlyVoices para a amostra de voz usar o protocolo Live", id)
		}
	}
	for id := range liveOnlyVoices {
		if resolveLiveVoice(id) != id {
			t.Errorf("%s está em liveOnlyVoices mas não no catálogo de vozes", id)
		}
	}
}
