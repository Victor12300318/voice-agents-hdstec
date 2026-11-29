// Package langfuse envia as conversas para o Langfuse (observabilidade): um trace por conversa,
// com as respostas do agente, as ferramentas e os erros como observações.
package langfuse

import "time"

const (
	TypeSpan       = "span"
	TypeGeneration = "generation"
	TypeEvent      = "event"

	LevelDefault = "DEFAULT"
	LevelWarning = "WARNING"
	LevelError   = "ERROR"
)

// Config é a configuração da integração, guardada por Organization.
type Config struct {
	Host      string `json:"host"`
	PublicKey string `json:"public_key"`
	SecretKey string `json:"secret_key"`
	// SendContent envia transcrição, parâmetros e respostas das ferramentas. Desligado, vão só
	// nomes, tempos, situação, tokens e custos.
	SendContent bool `json:"send_content"`
	// IncludeTests envia também as conversas de teste.
	IncludeTests bool `json:"include_tests"`
}

// Trace é uma conversa pronta para envio.
type Trace struct {
	ID          string
	Name        string
	Start       time.Time
	End         time.Time
	UserID      string
	SessionID   string
	Environment string
	Release     string
	Tags        []string
	Metadata    map[string]any
	Input       any
	Output      any

	Observations []Observation
	Scores       []Score
}

// Observation é um passo da conversa: resposta do agente (generation), ferramenta (span) ou
// acontecimento pontual (event).
type Observation struct {
	ID              string
	Type            string
	Name            string
	Start           time.Time
	End             time.Time // zero em eventos
	CompletionStart time.Time // primeiro áudio/texto da resposta; zero se desconhecido
	Input           any
	Output          any
	Metadata        map[string]any
	Level           string
	StatusMessage   string

	// Só em generations.
	Model   string
	Usage   map[string]int64
	CostUSD float64
}

// Score é uma nota do trace: número ou categoria.
type Score struct {
	ID      string
	Name    string
	Value   float64
	Text    string // categoria; quando preenchido, o score é categórico
	Comment string
}
