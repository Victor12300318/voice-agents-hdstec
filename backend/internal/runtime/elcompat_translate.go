package runtime

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

// Tradutor dos eventos nativos da chamada ao vivo para o formato do WebSocket de monitoramento da
// ElevenLabs (API compatível, para consoles externos escritos contra essa API).
//
// O console externo SOMA os eventos que recebe e descarta repetidos pelo response_id: ele nunca
// troca um texto por outro. Por isso a fala (que chega em fragmentos) sai em UM evento por bloco,
// nunca como uma frase que cresce. Um bloco fecha quando chega o outro falante, qualquer evento
// que não é fala (ferramenta, uso, interrupção, comando, transferência, fim) ou quando passam
// elIdleFlush sem fragmento novo. O event_id do bloco é o seq nativo do primeiro fragmento, então
// quem reconecta e recebe o histórico traduzido de novo obtém os mesmos blocos e os mesmos ids.

// elIdleFlush é o silêncio de fala que fecha o bloco aberto.
const elIdleFlush = 1200 * time.Millisecond

// ELFrame é um evento já no formato de saída, pronto para json.Marshal.
type ELFrame map[string]any

// ELTranslator é uma máquina de estados por conexão. Não é seguro para uso concorrente: quem a
// usa (o laço do WebSocket) é a única goroutine que a toca.
type ELTranslator struct {
	idle time.Duration

	// Bloco de fala aberto.
	open          bool
	speaker       string // user | agent
	text          string
	trailingSpace bool
	firstSeq      int64
	firstAt       time.Time
	lastAt        time.Time // CreatedAt do último fragmento

	lastSeq   int64
	endedSent bool
	// Ids das chamadas de ferramenta ainda sem resultado, por nome (o tool_result não traz o id).
	openCalls map[string][]string
}

func NewELTranslator() *ELTranslator {
	return &ELTranslator{idle: elIdleFlush, openCalls: map[string][]string{}}
}

// Push traduz um evento nativo. Devolve os eventos prontos, na ordem de envio.
func (t *ELTranslator) Push(ev LiveEvent) []ELFrame {
	if ev.Seq > t.lastSeq {
		t.lastSeq = ev.Seq
	}
	// O silêncio é medido pelos horários dos próprios eventos, não pelo relógio: o histórico
	// reenviado fecha os blocos nos mesmos pontos em que a transmissão ao vivo os fechou.
	var out []ELFrame
	if t.open && ev.CreatedAt.Sub(t.lastAt) >= t.idle {
		out = append(out, t.flush())
	}
	var p map[string]any
	_ = json.Unmarshal(ev.Payload, &p)
	str := func(k string) string { s, _ := p[k].(string); return s }

	switch ev.Type {
	case "caller_transcript", "agent_transcript":
		speaker := "user"
		if ev.Type == "agent_transcript" {
			speaker = "agent"
		}
		raw := str("text")
		hasLeading := raw != "" && isSpaceRune(firstRune(raw))
		hasTrailing := raw != "" && isSpaceRune(lastRune(raw))
		text := strings.TrimSpace(raw)
		if text == "" {
			if t.open && t.speaker == speaker {
				t.trailingSpace = true
			}
			return out
		}
		if speaker == "agent" && liveAgentNoise.MatchString(text) {
			return out
		}
		if t.open && t.speaker == speaker {
			t.text = appendTranscriptFragment(t.text, text, t.trailingSpace || hasLeading)
			t.trailingSpace = hasTrailing
			t.lastAt = ev.CreatedAt
			return out
		}
		if t.open {
			out = append(out, t.flush())
		}
		t.open, t.speaker, t.text, t.trailingSpace = true, speaker, text, hasTrailing
		t.firstSeq, t.firstAt, t.lastAt = ev.Seq, ev.CreatedAt, ev.CreatedAt
		return out

	case "tool_call":
		out = t.flushInto(out)
		id := str("id")
		if id == "" {
			id = fmt.Sprintf("call_%d", ev.Seq)
		}
		name := str("name")
		t.openCalls[name] = append(t.openCalls[name], id)
		return out

	case "tool_result":
		out = t.flushInto(out)
		name := str("name")
		id := ""
		if q := t.openCalls[name]; len(q) > 0 {
			id, t.openCalls[name] = q[0], q[1:]
		} else {
			id = fmt.Sprintf("call_%d", ev.Seq)
		}
		status, errMsg := str("status"), str("error")
		dur, _ := p["duration_ms"].(float64)
		tr := map[string]any{
			"tool_name":         name,
			"tool_call_id":      id,
			"tool_type":         elToolType(name, p),
			"is_error":          errMsg != "" || (status != "" && status != "success"),
			"status":            status,
			"execution_time_ms": int64(dur),
		}
		if errMsg != "" {
			tr["error_message"] = errMsg
		}
		return append(out, t.frame("agent_tool_response", ev.Seq, ev.CreatedAt, map[string]any{"agent_tool_response": tr}))

	case "interruption":
		out = t.flushInto(out)
		return append(out, t.frame("interruption", ev.Seq, ev.CreatedAt, map[string]any{
			"interruption_event": map[string]any{"event_id": ev.Seq},
		}))

	case "monitor_command":
		out = t.flushInto(out)
		return append(out, t.system(ev.Seq, ev.CreatedAt, monitorCommandText(p)))

	case "transfer_to_agent":
		out = t.flushInto(out)
		to := str("to_agent_name")
		if to == "" {
			to = "outro agente"
		}
		return append(out, t.system(ev.Seq, ev.CreatedAt, "Conversa transferida para "+to))

	case "ended":
		out = t.flushInto(out)
		if t.endedSent {
			return out
		}
		t.endedSent = true
		return append(out, t.system(ev.Seq, ev.CreatedAt, endedText(str("reason"))))

	case "usage", "turn_complete", "procedure_activated":
		// Não viram evento, mas separam as falas: o painel também abre um bloco novo aqui.
		return t.flushInto(out)
	}
	return out
}

// Tick fecha o bloco aberto quando já passou o silêncio de fala. now é o relógio de quem chama.
func (t *ELTranslator) Tick(now time.Time) []ELFrame {
	if t.open && now.Sub(t.lastAt) >= t.idle {
		return []ELFrame{t.flush()}
	}
	return nil
}

// NextFlush diz quando o bloco aberto fecha por silêncio; false se não há bloco aberto.
func (t *ELTranslator) NextFlush() (time.Time, bool) {
	if !t.open {
		return time.Time{}, false
	}
	return t.lastAt.Add(t.idle), true
}

// Finish fecha o que estiver aberto e, se o fim da chamada ainda não foi avisado, avisa.
func (t *ELTranslator) Finish(reason string, now time.Time) []ELFrame {
	out := t.flushInto(nil)
	if !t.endedSent {
		t.endedSent = true
		out = append(out, t.system(t.lastSeq+1, now, endedText(reason)))
	}
	return out
}

func (t *ELTranslator) flushInto(out []ELFrame) []ELFrame {
	if t.open {
		out = append(out, t.flush())
	}
	return out
}

func (t *ELTranslator) flush() ELFrame {
	t.open = false
	if t.speaker == "agent" {
		return t.frame("agent_response", t.firstSeq, t.firstAt, map[string]any{
			"agent_response_event": map[string]any{
				"agent_response": t.text,
				"response_id":    fmt.Sprintf("resp_%d", t.firstSeq),
				"event_id":       t.firstSeq,
			},
		})
	}
	return t.frame("user_transcript", t.firstSeq, t.firstAt, map[string]any{
		"user_transcription_event": map[string]any{
			"user_transcript": t.text,
			"event_id":        t.firstSeq,
		},
	})
}

func (t *ELTranslator) system(seq int64, at time.Time, text string) ELFrame {
	return t.frame("monitoring_system_event", seq, at, map[string]any{"text": sanitizeSystemText(text)})
}

func (t *ELTranslator) frame(typ string, seq int64, at time.Time, body map[string]any) ELFrame {
	f := ELFrame{"type": typ, "event_id": seq, "timestamp_unix": ELUnix(at)}
	for k, v := range body {
		f[k] = v
	}
	return f
}

// ELUnix é o horário em segundos Unix, com fração (milissegundos).
func ELUnix(t time.Time) float64 { return float64(t.UnixMilli()) / 1000 }

// ELErrorFrame é o evento de erro que só o socket que mandou o comando recebe. O console mostra o
// campo "error" (e só na falta dele o "message"), então os dois levam o mesmo texto legível.
func ELErrorFrame(code, msg string, now time.Time) ELFrame {
	return ELFrame{"type": "error", "event_id": int64(0), "timestamp_unix": ELUnix(now), "error": msg, "message": msg, "code": code}
}

// O console externo usa estas duas frases como chave (liga e desliga o takeover humano). Texto de
// terceiros (nome de token, rótulo de destino, erro da operadora) nunca pode acioná-las.
var takeoverPhrases = []string{"Takeover humano ativado", "Takeover humano encerrado"}

func sanitizeSystemText(s string) string {
	for _, ph := range takeoverPhrases {
		for strings.Contains(s, ph) {
			s = strings.ReplaceAll(s, ph, strings.Replace(ph, "humano ", "humano (", 1)+")")
		}
	}
	return s
}

// elSystemTools são as ferramentas do sistema do Agent (o resto é webhook ou MCP).
var elSystemTools = map[string]bool{
	"end_call": true, "encerrar_conversa": true,
	"transfer_to_agent": true, "transferir_agente": true,
	"transfer_to_number": true, "transferir_numero": true,
	"ativar_procedure": true,
	"skip_turn":        true, "pular_vez": true,
	"language_detection": true, "detectar_idioma": true,
	"voicemail_detection": true, "detectar_correio_voz": true,
	"update_state": true, "atualizar_estado": true,
	"play_keypad_touch_tone": true, "reproduzir_dtmf": true,
	"jev_guardian": true, "guardiao_jev": true,
}

func elToolType(name string, p map[string]any) string {
	if _, ok := p["mcp_server"]; ok {
		return "mcp"
	}
	if _, ok := p["remote_tool"]; ok {
		return "mcp"
	}
	if elSystemTools[name] {
		return "system"
	}
	return "webhook"
}

// elEndedReasons espelha ENDED_REASONS da tela de conversas do painel.
var elEndedReasons = map[string]string{
	"caller_hangup":               "Cliente desligou",
	"agent_ended":                 "Agente encerrou",
	"transferred":                 "Transferida",
	"max_duration":                "Duração máxima atingida",
	"voicemail_detected":          "Caixa postal detectada",
	"caller_silent":               "Cliente em silêncio",
	"provider_error":              "Erro do provedor de voz",
	"initiation_failed":           "Falha ao iniciar",
	"internal_error":              "Erro interno",
	"guardian_hallucination_stop": "Encerrada pelo Guardião",
	"server_restart":              "Interrompida por reinício do servidor",
	"operator_ended":              "Encerrada pelo operador",
}

// EndedReasonLabel é o motivo de encerramento em português (o código, se não houver tradução).
func EndedReasonLabel(reason string) string {
	if l, ok := elEndedReasons[reason]; ok {
		return l
	}
	return reason
}

func endedText(reason string) string {
	if l := EndedReasonLabel(reason); l != "" {
		return "Chamada encerrada: " + l
	}
	return "Chamada encerrada"
}

// monitorCommandText usa as mesmas palavras da linha do tempo do painel.
func monitorCommandText(p map[string]any) string {
	actor, _ := p["actor"].(map[string]any)
	name, _ := actor["name"].(string)
	who := "pelo operador " + name
	if typ, _ := actor["type"].(string); typ == "token" {
		who = "por token de API " + name
	}
	params, _ := p["parameters"].(map[string]any)
	dest, _ := params["destination"].(string)
	label, _ := params["label"].(string)
	target := "outro número"
	if dest != "" {
		target = dest
		if label != "" {
			target += " (" + label + ")"
		}
	}
	command, _ := p["command"].(string)
	status, _ := p["status"].(string)
	errMsg, _ := p["error"].(string)
	isEnd := command == CommandEndCall
	var text string
	switch {
	case status == "failed" && isEnd:
		text = "Encerramento " + who + " não concluído"
		if errMsg != "" {
			text += ": " + errMsg
		}
	case status == "failed":
		text = "Transferência " + who + " não concluída"
		if errMsg != "" {
			text += ": " + errMsg
		}
	case isEnd:
		text = "Chamada encerrada " + who
	default:
		text = "Transferida " + who + " para " + target
	}
	return strings.Join(strings.Fields(text), " ")
}
