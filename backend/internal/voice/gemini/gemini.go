// Package gemini implementa voice.Provider sobre a Gemini Live API usando o SDK
// oficial google.golang.org/genai.
package gemini

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"google.golang.org/genai"

	"voiceagent/internal/voice"
)

const ProviderID = "gemini_live"

// Modelos Live com saída de áudio nativa (docs: ai.google.dev/gemini-api/docs/live-api/capabilities).
// modelGemini4Live reúne numa só os dois modelos 3.8: responde rápido por padrão e raciocina em
// segundo plano quando o Agent pede um nível de raciocínio (baixo, médio ou alto).
// modelGeminiLive1 é o sucessor dele (dezembro de 2026), com a mesma configuração de sessão.
const (
	modelGeminiLive1 = "gemini-live-1"
	modelGemini4Live = "gemini-4-live"
)

// unifiedLive diz se o modelo é da geração que junta modo rápido e raciocínio opcional num só
// endpoint (Gemini Live 1 e Gemini 4 Live). Eles compartilham nível de raciocínio, Tools
// bloqueantes no modo rápido, áudio de telefone em 8 kHz e a biblioteca de vozes.
func unifiedLive(model string) bool {
	return model == modelGeminiLive1 || model == modelGemini4Live
}

var models = []voice.Option{
	{ID: modelGeminiLive1, Label: "Gemini Live 1", Description: "Mais recente: conclui melhor tarefas de várias etapas com ferramentas e mantém a voz estável em ligações longas", Default: true},
	{ID: modelGemini4Live, Label: "Gemini 4 Live", Description: "Geração anterior, mesma configuração e mesmo preço do Gemini Live 1"},
	{ID: "gemini-3.8-live", Label: "Gemini 3.8 Live", Description: "Geração anterior, voz de baixa latência"},
	{ID: "gemini-3.8-live-extended-thinking", Label: "Gemini 3.8 Live Extended Thinking", Description: "Geração anterior, com raciocínio contínuo em segundo plano"},
	{ID: "gemini-3.1-flash-live-preview", Label: "Gemini 3.1 Flash Live (preview, legado)"},
}

// Vozes pré-configuradas (docs: ai.google.dev/gemini-api/docs/speech-generation#voices).
var voices = []voice.Option{
	{ID: "Kore", Label: "Kore", Description: "Firme", Default: true},
	{ID: "Zephyr", Label: "Zephyr", Description: "Brilhante"},
	{ID: "Puck", Label: "Puck", Description: "Animada"},
	{ID: "Charon", Label: "Charon", Description: "Informativa"},
	{ID: "Fenrir", Label: "Fenrir", Description: "Empolgada"},
	{ID: "Leda", Label: "Leda", Description: "Jovem"},
	{ID: "Orus", Label: "Orus", Description: "Firme"},
	{ID: "Aoede", Label: "Aoede", Description: "Leve"},
	{ID: "Callirrhoe", Label: "Callirrhoe", Description: "Tranquila"},
	{ID: "Autonoe", Label: "Autonoe", Description: "Brilhante"},
	{ID: "Enceladus", Label: "Enceladus", Description: "Sussurrada"},
	{ID: "Iapetus", Label: "Iapetus", Description: "Clara"},
	{ID: "Umbriel", Label: "Umbriel", Description: "Tranquila"},
	{ID: "Algieba", Label: "Algieba", Description: "Suave"},
	{ID: "Despina", Label: "Despina", Description: "Suave"},
	{ID: "Erinome", Label: "Erinome", Description: "Clara"},
	{ID: "Algenib", Label: "Algenib", Description: "Rouca"},
	{ID: "Rasalgethi", Label: "Rasalgethi", Description: "Informativa"},
	{ID: "Laomedeia", Label: "Laomedeia", Description: "Animada"},
	{ID: "Achernar", Label: "Achernar", Description: "Macia"},
	{ID: "Alnilam", Label: "Alnilam", Description: "Firme"},
	{ID: "Schedar", Label: "Schedar", Description: "Equilibrada"},
	{ID: "Gacrux", Label: "Gacrux", Description: "Madura"},
	{ID: "Pulcherrima", Label: "Pulcherrima", Description: "Direta"},
	{ID: "Achird", Label: "Achird", Description: "Amigável"},
	{ID: "Zubenelgenubi", Label: "Zubenelgenubi", Description: "Casual"},
	{ID: "Vindemiatrix", Label: "Vindemiatrix", Description: "Gentil"},
	{ID: "Sadachbia", Label: "Sadachbia", Description: "Vivaz"},
	{ID: "Sadaltager", Label: "Sadaltager", Description: "Conhecedora"},
	{ID: "Sulafat", Label: "Sulafat", Description: "Calorosa"},
}

// Modelos de áudio nativo escolhem o idioma sozinhos (não aceitam language code);
// o runtime instrui o idioma pelo System Prompt.
var languages = []voice.Option{
	{ID: "pt-BR", Label: "Português (Brasil)", Default: true},
	{ID: "pt-PT", Label: "Português (Portugal)"},
	{ID: "en", Label: "Inglês"},
	{ID: "es", Label: "Espanhol"},
}

type Provider struct {
	client  *genai.Client
	apiKey  string
	library voiceLibrary
}

func New(ctx context.Context, apiKey string) (*Provider, error) {
	if strings.TrimSpace(apiKey) == "" {
		return &Provider{client: nil}, nil
	}
	c, err := genai.NewClient(ctx, &genai.ClientConfig{APIKey: strings.TrimSpace(apiKey), Backend: genai.BackendGeminiAPI})
	if err != nil {
		return nil, err
	}
	p := &Provider{client: c, apiKey: strings.TrimSpace(apiKey)}
	go p.keepVoiceLibrary(ctx)
	return p, nil
}

func (p *Provider) Catalog() voice.Catalog {
	return voice.Catalog{
		Provider: ProviderID,
		Label:    "Gemini Live",
		Models:   models,
		Voices:   voices,
		// Conexões Live duram ~10 min e não usamos session resumption no MVP.
		MaxSessionSeconds: 540,
		Languages:         languages,
		InputSampleRate:   16000,
		OutputSampleRate:  24000,
	}
}

func (p *Provider) Connect(ctx context.Context, cfg voice.SessionConfig) (voice.Session, error) {
	if p.client == nil {
		return nil, errors.New("GEMINI_API_KEY não configurada")
	}
	sysPrompt := cfg.SystemPrompt
	if strings.HasPrefix(strings.ToLower(strings.TrimSpace(cfg.Language)), "pt") || cfg.Language == "" {
		sysPrompt += "\n\nATENÇÃO DE ÁUDIO E ESCUTA (PT-BR): O usuário está falando EXCLUSIVAMENTE em Português do Brasil (pt-BR) em uma ligação telefônica. Interprete todas as falas curtas em português do Brasil (ex: 'Sim', 'Não', 'Pode sim', 'Já', 'Dá conta', 'WhatsApp', dígitos numéricos). Nunca interprete respostas curtas como espanhol ('¿Sí?'), inglês ('Now', 'boxing') ou alemão ('Ja')."
	}
	langCode := strings.TrimSpace(cfg.Language)
	if langCode == "" {
		langCode = "pt-BR"
	}
	conf := &genai.LiveConnectConfig{
		ResponseModalities: []genai.Modality{genai.ModalityAudio},
		SpeechConfig: &genai.SpeechConfig{
			LanguageCode: langCode,
			VoiceConfig: &genai.VoiceConfig{
				PrebuiltVoiceConfig: &genai.PrebuiltVoiceConfig{VoiceName: cfg.Voice},
			},
		},
		SystemInstruction:        &genai.Content{Parts: []*genai.Part{{Text: sysPrompt}}},
		InputAudioTranscription:  &genai.AudioTranscriptionConfig{},
		OutputAudioTranscription: &genai.AudioTranscriptionConfig{},
	}
	level, thinking := thinkingLevel(cfg.Model, cfg.ThinkingLevel)
	if thinking {
		conf.ThinkingConfig = &genai.ThinkingConfig{ThinkingLevel: level}
	}
	if len(cfg.Tools) > 0 {
		conf.Tools = []*genai.Tool{{FunctionDeclarations: declarations(cfg.Model, thinking, cfg.Tools)}}
	}
	s, err := p.client.Live.Connect(ctx, cfg.Model, conf)
	if err != nil {
		return nil, fmt.Errorf("gemini live connect: %w", err)
	}
	sess := &session{s: s, events: make(chan voice.Event, 256), startedTime: time.Now(),
		phone8k: cfg.TelephonyAudio && unifiedLive(cfg.Model), midSpeechTools: unifiedLive(cfg.Model)}
	go sess.readLoop()
	return sess, nil
}

// thinkingLevel resolve o raciocínio em segundo plano do modelo.
//   - gemini-live-1 e gemini-4-live: só raciocinam quando o Agent pede baixo, médio ou alto; sem
//     nível (ou com "none"/"minimal") ficam no modo rápido, que é o padrão do modelo.
//   - gemini-3.8-live-extended-thinking: sempre raciocina (médio quando não há nível).
//   - demais modelos: não aceitam nível.
func thinkingLevel(model, level string) (genai.ThinkingLevel, bool) {
	lv := strings.ToUpper(strings.TrimSpace(level))
	switch {
	case unifiedLive(model):
		switch lv {
		case "LOW":
			return genai.ThinkingLevelLow, true
		case "MEDIUM":
			return genai.ThinkingLevelMedium, true
		case "HIGH", "XHIGH":
			return genai.ThinkingLevelHigh, true
		}
		return "", false
	case strings.Contains(model, "extended-thinking"):
		switch lv {
		case "LOW", "NONE", "MINIMAL":
			return genai.ThinkingLevelLow, true
		case "HIGH", "XHIGH":
			return genai.ThinkingLevelHigh, true
		}
		return genai.ThinkingLevelMedium, true
	}
	return "", false
}

func declarations(model string, thinking bool, tools []voice.ToolSpec) []*genai.FunctionDeclaration {
	// Os modelos Live chamam Tools de forma assíncrona por padrão. No modo rápido pedimos o modo
	// bloqueante, para o Agent esperar o resultado antes de responder. Com raciocínio em segundo
	// plano a API só aceita chamadas assíncronas (bloqueante dá erro).
	blocking := !thinking && (unifiedLive(model) || strings.HasPrefix(model, "gemini-3.8-live"))
	out := make([]*genai.FunctionDeclaration, 0, len(tools))
	for _, t := range tools {
		var schema map[string]any
		if len(t.ParametersSchema) > 0 {
			schema = voice.SanitizeToolJSONSchema(t.ParametersSchema)
		} else {
			props := map[string]any{}
			required := []string{}
			for _, p := range t.Parameters {
				props[p.Name] = map[string]any{"type": p.Type, "description": p.Description}
				if p.Required {
					required = append(required, p.Name)
				}
			}
			schema = map[string]any{
				"type": "object", "properties": props, "required": required,
			}
		}
		d := &genai.FunctionDeclaration{
			Name:                 t.Name,
			Description:          t.Description,
			ParametersJsonSchema: schema,
		}
		isTerminalSystemTool := t.Name == "transfer_to_agent" ||
			t.Name == "transferir_agente" ||
			t.Name == "encerrar_conversa" ||
			t.Name == "end_call" ||
			t.Name == "transferir_numero"
		if blocking && !isTerminalSystemTool {
			d.Behavior = genai.BehaviorBlocking
		}
		out = append(out, d)
	}
	return out
}

type session struct {
	s      *genai.Session
	events chan voice.Event

	// sendMu serializa os envios: o SDK escreve direto no WebSocket, que não aceita escritas
	// simultâneas (áudio do Caller e resultado de Tool saem de goroutines diferentes) e
	// derruba o processo com "concurrent write to websocket connection".
	sendMu sync.Mutex

	mu                       sync.Mutex
	closed                   bool
	firstMessagePrimed       bool
	startedTime              time.Time
	firstOutputAudioReceived atomic.Bool
	// phone8k: chamada telefônica no Gemini Live 1 ou 4 Live. O áudio vai na taxa original da linha (8 kHz),
	// que é quando o modelo usa a detecção de fala ajustada para telefone.
	phone8k bool
	rem16k  []byte // amostra de 16 kHz que sobrou sem par (protegido por sendMu)
	// midSpeechTools: o Gemini Live 1 e o 4 Live entregam o áudio no ritmo da fala e chamam a Tool
	// no meio da frase (medido: a de encerrar chega com ~1 s de uma despedida de ~4 s).
	midSpeechTools bool
}

func (s *session) FirstMessagePrimed() bool { return s.firstMessagePrimed }

// CallsToolsMidSpeech implementa voice.MidSpeechToolCaller.
func (s *session) CallsToolsMidSpeech() bool { return s.midSpeechTools }

func (s *session) TriggerFirstMessage(firstMessage string) error {
	fm := strings.TrimSpace(firstMessage)
	if fm == "" {
		return nil
	}
	s.startedTime = time.Now()
	s.firstMessagePrimed = true
	instruction := fmt.Sprintf("ATENÇÃO (PRIMEIRO TURNO DA LIGAÇÃO): Diga agora APENAS e EXATAMENTE a seguinte frase de saudação e aguarde em silêncio o cliente responder (NÃO fale a apresentação da empresa ainda neste turno):\n%q", fm)
	if err := s.SendText(instruction); err != nil {
		s.firstMessagePrimed = false
		return err
	}
	return nil
}

func (s *session) SendAudio(pcm []byte) error {
	if s.firstMessagePrimed && !s.firstOutputAudioReceived.Load() && time.Since(s.startedTime) < 2500*time.Millisecond {
		pcm = make([]byte, len(pcm))
	}
	s.sendMu.Lock()
	defer s.sendMu.Unlock()
	if s.phone8k {
		// Só pares completos de amostras são reduzidos; o que sobra espera o próximo quadro, para a
		// redução não trocar de fase no meio do áudio.
		buf := append(s.rem16k, pcm...)
		usable := len(buf) / 4 * 4
		s.rem16k = append(s.rem16k[:0], buf[usable:]...)
		if usable == 0 {
			return nil
		}
		return s.s.SendRealtimeInput(genai.LiveRealtimeInput{
			Audio: &genai.Blob{Data: halveRate(buf[:usable]), MIMEType: "audio/pcm;rate=8000"},
		})
	}
	return s.s.SendRealtimeInput(genai.LiveRealtimeInput{
		Audio: &genai.Blob{Data: pcm, MIMEType: "audio/pcm;rate=16000"},
	})
}

// halveRate devolve o PCM16 de 16 kHz em 8 kHz, ficando com uma amostra a cada duas. O áudio de
// telefone chega aqui já limitado à faixa de 4 kHz (foi reamostrado de 8 para 16 kHz), então
// não precisa de filtro antes de descartar as amostras.
func halveRate(pcm16k []byte) []byte {
	n := len(pcm16k) / 4
	out := make([]byte, n*2)
	for i := 0; i < n; i++ {
		out[i*2] = pcm16k[i*4]
		out[i*2+1] = pcm16k[i*4+1]
	}
	return out
}

func (s *session) SendText(text string) error {
	complete := true
	s.sendMu.Lock()
	defer s.sendMu.Unlock()
	return s.s.SendClientContent(genai.LiveClientContentInput{
		Turns:        []*genai.Content{{Role: "user", Parts: []*genai.Part{{Text: text}}}},
		TurnComplete: &complete,
	})
}

func (s *session) SendToolResult(call voice.ToolCall, result map[string]any) error {
	s.sendMu.Lock()
	defer s.sendMu.Unlock()
	return s.s.SendToolResponse(genai.LiveToolResponseInput{
		FunctionResponses: []*genai.FunctionResponse{{ID: call.ID, Name: call.Name, Response: result}},
	})
}

func (s *session) Events() <-chan voice.Event { return s.events }

func (s *session) Close() error {
	s.mu.Lock()
	s.closed = true
	s.mu.Unlock()
	// Fecha o socket sem esperar sendMu: um envio travado não pode segurar o encerramento.
	return s.s.Close()
}

func (s *session) isClosed() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.closed
}

func (s *session) readLoop() {
	defer close(s.events)
	for {
		msg, err := s.s.Receive()
		if err != nil {
			if s.isClosed() {
				s.events <- voice.Event{Type: voice.EventClosed}
			} else {
				s.events <- voice.Event{Type: voice.EventClosed, Err: err}
			}
			return
		}
		s.dispatch(msg)
	}
}

func (s *session) dispatch(msg *genai.LiveServerMessage) {
	if va := msg.VoiceActivity; va != nil && va.VoiceActivityType == genai.VoiceActivityTypeActivityEnd {
		s.events <- voice.Event{Type: voice.EventCallerSpeechEnd}
	}
	if sc := msg.ServerContent; sc != nil {
		// Um evento pode trazer várias partes ao mesmo tempo (áudio + transcrição).
		if sc.InputTranscription != nil && sc.InputTranscription.Text != "" {
			s.events <- voice.Event{Type: voice.EventCallerTranscript, Text: sc.InputTranscription.Text}
		}
		if sc.ModelTurn != nil {
			for _, part := range sc.ModelTurn.Parts {
				if part.InlineData != nil && len(part.InlineData.Data) > 0 {
					s.firstOutputAudioReceived.Store(true)
					s.events <- voice.Event{Type: voice.EventAudio, Audio: part.InlineData.Data}
				}
			}
		}
		if sc.OutputTranscription != nil && sc.OutputTranscription.Text != "" {
			s.events <- voice.Event{Type: voice.EventAgentTranscript, Text: sc.OutputTranscription.Text}
		}
		if sc.Interrupted {
			s.events <- voice.Event{Type: voice.EventInterrupted}
		}
		if sc.TurnComplete {
			// Se o servidor enviou interactionStatus (como no extended-thinking),
			// só encerra o turno se o status for IDLE.
			if sc.InteractionStatus == "" || sc.InteractionStatus == genai.InteractionStatusIdle {
				s.events <- voice.Event{Type: voice.EventTurnComplete}
			}
		} else if sc.InteractionStatus == genai.InteractionStatusIdle {
			s.events <- voice.Event{Type: voice.EventTurnComplete}
		}
	}
	if tc := msg.ToolCall; tc != nil {
		for _, fc := range tc.FunctionCalls {
			s.events <- voice.Event{Type: voice.EventToolCall, ToolCall: &voice.ToolCall{ID: fc.ID, Name: fc.Name, Args: fc.Args}}
		}
	}
	if c := msg.ToolCallCancellation; c != nil {
		s.events <- voice.Event{Type: voice.EventToolCallCancelled, CallIDs: c.IDs}
	}
	if um := msg.UsageMetadata; um != nil {
		u := voice.Usage{
			PromptTokens:   int64(um.PromptTokenCount),
			ResponseTokens: int64(um.ResponseTokenCount),
			TotalTokens:    int64(um.TotalTokenCount),
		}
		for _, d := range um.PromptTokensDetails {
			if d.Modality == genai.MediaModalityAudio {
				u.InputAudioTokens += int64(d.TokenCount)
			} else if d.Modality == genai.MediaModalityText {
				u.InputTextTokens += int64(d.TokenCount)
			}
		}
		for _, d := range um.ResponseTokensDetails {
			if d.Modality == genai.MediaModalityAudio {
				u.OutputAudioTokens += int64(d.TokenCount)
			} else if d.Modality == genai.MediaModalityText {
				u.OutputTextTokens += int64(d.TokenCount)
			}
		}
		s.events <- voice.Event{Type: voice.EventUsage, Usage: &u}
	}
}
