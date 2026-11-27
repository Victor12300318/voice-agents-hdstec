package runtime

import (
	"fmt"
	"math"
	"strings"
	"time"

	"voiceagent/internal/store"
	"voiceagent/internal/variables"
	"voiceagent/internal/voice"
)

// System Tools no padrão ElevenLabs Agents que funcionam com qualquer Voice Provider
// speech-to-speech (Gemini Live, GPT Realtime, GPT Live): o runtime as executa localmente,
// sem depender de recursos específicos do provider.
//
// Cada tool é exposta com o id do painel (pt-BR) e com o nome ElevenLabs, seguindo a
// convenção já usada por encerrar_conversa/end_call, para que prompts migrados funcionem.

// skipTurnMaxSuppress limita por quanto tempo a fala do Agent é descartada após skip_turn,
// caso o Caller não volte a falar (o runtime pode precisar falar de novo, ex.: aviso de silêncio).
const skipTurnMaxSuppressMS = 10_000

// skipTurnSilenceGrace é quanto o aviso de silêncio do Guardião espera depois de um skip_turn,
// em vez dos 13s normais: o Caller pediu um tempo, então não deve ser cobrado logo em seguida.
const skipTurnSilenceGrace = 45 * time.Second

func isSkipTurnTool(name string) bool { return name == "pular_vez" || name == "skip_turn" }
func isLanguageDetectionTool(name string) bool {
	return name == "detectar_idioma" || name == "language_detection"
}
func isDTMFTool(name string) bool {
	return name == "reproduzir_dtmf" || name == "play_keypad_touch_tone"
}
func isUpdateStateTool(name string) bool {
	return name == "atualizar_estado" || name == "update_state"
}

// extraSystemToolSpecs declara as System Tools executadas localmente pelo runtime que estão
// habilitadas no Agent. Usada tanto na sessão inicial quanto ao trocar de Agent numa transferência.
func extraSystemToolSpecs(cfg store.AgentConfig, cat voice.Catalog) []voice.ToolSpec {
	var specs []voice.ToolSpec
	seen := map[string]bool{}
	addPair := func(ptName, enName, desc string, params []voice.Param) {
		if seen[ptName] {
			return
		}
		seen[ptName] = true
		specs = append(specs,
			voice.ToolSpec{Name: ptName, Description: desc, Parameters: params},
			voice.ToolSpec{Name: enName, Description: desc, Parameters: params},
		)
	}

	for _, st := range cfg.SystemTools {
		switch {
		case isSkipTurnTool(st):
			addPair("pular_vez", "skip_turn",
				"Fica em silêncio e aguarda o Caller voltar a falar, sem responder neste turno. Use quando o Caller pedir um momento (ex.: \"só um instante\", \"deixa eu pensar\", \"vou pegar o documento\") ou claramente precisar de tempo. Chame a ferramenta SEM falar nada antes ou depois.",
				[]voice.Param{
					{Name: "reason", Type: "string", Description: "Motivo da pausa (ex.: Caller pediu um instante)", Required: false},
				})

		case isLanguageDetectionTool(st):
			if len(cat.Languages) < 2 {
				continue
			}
			codes := make([]string, 0, len(cat.Languages))
			for _, l := range cat.Languages {
				codes = append(codes, l.ID)
			}
			addPair("detectar_idioma", "language_detection",
				"Troca o idioma da conversa. Use quando o Caller falar em um idioma diferente do atual ou pedir explicitamente para mudar de idioma. Idiomas suportados: "+strings.Join(codes, ", ")+".",
				[]voice.Param{
					{Name: "reason", Type: "string", Description: "Motivo da troca de idioma", Required: true},
					{Name: "language", Type: "string", Description: "Código do idioma de destino (deve estar na lista de idiomas suportados)", Required: true},
				})

		case isDTMFTool(st):
			addPair("reproduzir_dtmf", "play_keypad_touch_tone",
				"Reproduz tons de teclado telefônico (DTMF) na ligação, para navegar em menus de URA, digitar ramais ou códigos.",
				[]voice.Param{
					{Name: "dtmf_tones", Type: "string", Description: "Sequência DTMF a reproduzir. Caracteres válidos: 0-9, *, #, w (pausa de 0,5s), W (pausa de 1s)", Required: true},
					{Name: "reason", Type: "string", Description: "Motivo (ex.: navegar até o ramal, digitar o código)", Required: false},
				})

		case isUpdateStateTool(st):
			params := updateStateParams(cfg.Variables)
			if len(params) == 0 {
				continue
			}
			addPair("atualizar_estado", "update_state",
				"Atualiza o valor de uma ou mais Variables da conversa com informações obtidas durante o atendimento. Informe apenas as variáveis cujo valor mudou; as omitidas mantêm o valor atual.",
				params)
		}
	}
	return specs
}

// updateStateParams gera um parâmetro opcional por Dynamic Variable declarada no Agent.
func updateStateParams(declared []variables.Declared) []voice.Param {
	var params []voice.Param
	seen := map[string]bool{}
	for _, d := range declared {
		if d.Name == "" || seen[d.Name] || variables.IsSystem(d.Name) || !variables.ValidName(d.Name) {
			continue
		}
		seen[d.Name] = true
		desc := strings.TrimSpace(d.Description)
		if desc == "" {
			desc = "Novo valor da variável " + d.Name
		}
		params = append(params, voice.Param{Name: d.Name, Type: "string", Description: desc, Required: false})
	}
	return params
}

// stateUpdatesFromArgs filtra os argumentos de update_state: só Variables declaradas são aceitas.
func stateUpdatesFromArgs(declared []variables.Declared, args map[string]any) (updates map[string]string, ignored []string) {
	allowed := map[string]bool{}
	for _, p := range updateStateParams(declared) {
		allowed[p.Name] = true
	}
	updates = map[string]string{}
	for k, v := range args {
		if !allowed[k] {
			ignored = append(ignored, k)
			continue
		}
		if v == nil {
			continue
		}
		switch tv := v.(type) {
		case string:
			updates[k] = tv
		case float64:
			if tv == math.Trunc(tv) && math.Abs(tv) < 1e15 {
				updates[k] = fmt.Sprintf("%d", int64(tv))
			} else {
				updates[k] = fmt.Sprintf("%v", tv)
			}
		default:
			updates[k] = fmt.Sprintf("%v", tv)
		}
	}
	return updates, ignored
}

// resolveCatalogLanguage casa o idioma pedido pelo modelo ("es", "ES-es", "en_us") com um
// idioma do catálogo do provider: primeiro pelo código exato, depois pelo prefixo de língua.
func resolveCatalogLanguage(cat voice.Catalog, requested string) (voice.Option, bool) {
	norm := func(s string) string {
		return strings.ToLower(strings.ReplaceAll(strings.TrimSpace(s), "_", "-"))
	}
	req := norm(requested)
	if req == "" {
		return voice.Option{}, false
	}
	for _, l := range cat.Languages {
		if norm(l.ID) == req {
			return l, true
		}
	}
	base := strings.SplitN(req, "-", 2)[0]
	for _, l := range cat.Languages {
		if strings.SplitN(norm(l.ID), "-", 2)[0] == base {
			return l, true
		}
	}
	return voice.Option{}, false
}

var dtmfFrequencies = map[rune][2]float64{
	'1': {697, 1209}, '2': {697, 1336}, '3': {697, 1477},
	'4': {770, 1209}, '5': {770, 1336}, '6': {770, 1477},
	'7': {852, 1209}, '8': {852, 1336}, '9': {852, 1477},
	'*': {941, 1209}, '0': {941, 1336}, '#': {941, 1477},
}

const (
	dtmfMaxSymbols = 64
	dtmfToneMS     = 160
	dtmfGapMS      = 90
)

// normalizeDTMFSequence valida a sequência e descarta separadores comuns (espaço, hífen, vírgula).
func normalizeDTMFSequence(seq string) (string, error) {
	var out []rune
	for _, r := range seq {
		switch {
		case r == ' ' || r == '-' || r == ',' || r == '.' || r == '(' || r == ')':
			continue
		case r == 'w' || r == 'W':
			out = append(out, r)
		default:
			if _, ok := dtmfFrequencies[r]; !ok {
				return "", fmt.Errorf("caractere DTMF inválido: %q (use 0-9, *, #, w, W)", string(r))
			}
			out = append(out, r)
		}
	}
	if len(out) == 0 {
		return "", fmt.Errorf("sequência DTMF vazia")
	}
	if len(out) > dtmfMaxSymbols {
		return "", fmt.Errorf("sequência DTMF longa demais (máx. %d caracteres)", dtmfMaxSymbols)
	}
	return string(out), nil
}

// generateDTMF sintetiza a sequência como áudio PCM16 mono little-endian (tons in-band),
// que atravessa qualquer transporte: Twilio/Jambonz (G.711) e navegador.
func generateDTMF(seq string, sampleRate int) ([]byte, error) {
	clean, err := normalizeDTMFSequence(seq)
	if err != nil {
		return nil, err
	}
	if sampleRate <= 0 {
		sampleRate = 24000
	}
	samplesFor := func(ms int) int { return sampleRate * ms / 1000 }
	const amplitude = 0.35 * 32767 // por tom; a soma dos dois fica abaixo do fundo de escala
	fade := samplesFor(5)

	var pcm []byte
	appendSilence := func(ms int) {
		pcm = append(pcm, make([]byte, samplesFor(ms)*2)...)
	}
	appendSilence(60)
	for _, r := range clean {
		switch r {
		case 'w':
			appendSilence(500)
			continue
		case 'W':
			appendSilence(1000)
			continue
		}
		f := dtmfFrequencies[r]
		n := samplesFor(dtmfToneMS)
		for i := 0; i < n; i++ {
			t := float64(i) / float64(sampleRate)
			v := amplitude * (math.Sin(2*math.Pi*f[0]*t) + math.Sin(2*math.Pi*f[1]*t))
			// Fade curto nas bordas evita cliques audíveis.
			if fade > 0 {
				if i < fade {
					v *= float64(i) / float64(fade)
				} else if i >= n-fade {
					v *= float64(n-1-i) / float64(fade)
				}
			}
			s := int16(v)
			pcm = append(pcm, byte(s), byte(uint16(s)>>8))
		}
		appendSilence(dtmfGapMS)
	}
	return pcm, nil
}
