package gemini

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"sync"
	"time"

	"voiceagent/internal/voice"
)

// A biblioteca de vozes prontas do Gemini (mais de 2.000, em dezenas de idiomas) vale só para o
// Gemini Live 1 e o Gemini 4 Live. Ela é carregada na subida e mantida em memória: a validação do
// Agent roda a cada leitura e não pode depender de uma chamada externa.
const (
	voiceLibraryURL     = "https://generativelanguage.googleapis.com/v1beta/voices"
	voiceLibraryRefresh = 6 * time.Hour
	voiceLibraryRetry   = time.Minute
)

type voiceLibrary struct {
	mu     sync.RWMutex
	voices []voice.LibraryVoice
	loaded bool
}

func (l *voiceLibrary) get() ([]voice.LibraryVoice, bool) {
	l.mu.RLock()
	defer l.mu.RUnlock()
	return l.voices, l.loaded
}

func (l *voiceLibrary) set(vs []voice.LibraryVoice) {
	l.mu.Lock()
	l.voices, l.loaded = vs, true
	l.mu.Unlock()
}

// LibraryVoices devolve a biblioteca em memória (não chama o provider).
func (p *Provider) LibraryVoices() ([]voice.LibraryVoice, bool) { return p.library.get() }

// LibraryModels: só o Gemini Live 1 e o Gemini 4 Live falam com as vozes da biblioteca. Os
// modelos 3.8 aceitam qualquer nome sem erro e trocam a voz em silêncio.
func (p *Provider) LibraryModels() []string { return []string{modelGeminiLive1, modelGemini4Live} }

// keepVoiceLibrary carrega a biblioteca e a renova de tempos em tempos. Se o provider falhar,
// a cópia anterior continua valendo.
func (p *Provider) keepVoiceLibrary(ctx context.Context) {
	for {
		wait := voiceLibraryRefresh
		fetchCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
		vs, err := fetchVoiceLibrary(fetchCtx, http.DefaultClient, voiceLibraryURL, p.apiKey)
		cancel()
		if err == nil && len(vs) > 0 {
			p.library.set(vs)
		} else {
			wait = voiceLibraryRetry
			if _, loaded := p.library.get(); loaded {
				wait = 30 * time.Minute
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
	}
}

// fetchVoiceLibrary lê todas as páginas da lista de vozes prontas. A chave vai no cabeçalho,
// nunca na URL, para não aparecer em mensagens de erro.
func fetchVoiceLibrary(ctx context.Context, client *http.Client, baseURL, apiKey string) ([]voice.LibraryVoice, error) {
	var out []voice.LibraryVoice
	token := ""
	for page := 0; page < 20; page++ {
		q := url.Values{"type": {"prebuilt"}, "page_size": {"1000"}}
		if token != "" {
			q.Set("page_token", token)
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, baseURL+"?"+q.Encode(), nil)
		if err != nil {
			return nil, err
		}
		req.Header.Set("x-goog-api-key", apiKey)
		res, err := client.Do(req)
		if err != nil {
			return nil, fmt.Errorf("lista de vozes: %w", err)
		}
		var body struct {
			Voices []struct {
				ID          string `json:"id"`
				DisplayName string `json:"display_name"`
				Language    string `json:"language_code"`
				Region      string `json:"region_code"`
				Accent      string `json:"accent"`
				Persona     string `json:"persona"`
				Context     string `json:"context"`
				Gender      string `json:"gender"`
				Pitch       string `json:"pitch"`
				Description string `json:"description"`
			} `json:"voices"`
			NextPageToken string `json:"next_page_token"`
		}
		err = json.NewDecoder(res.Body).Decode(&body)
		res.Body.Close()
		if res.StatusCode != http.StatusOK {
			return nil, fmt.Errorf("lista de vozes: HTTP %d", res.StatusCode)
		}
		if err != nil {
			return nil, fmt.Errorf("lista de vozes: resposta inválida: %w", err)
		}
		for _, v := range body.Voices {
			if v.ID == "" {
				continue
			}
			name := v.DisplayName
			if name == "" {
				name = v.ID
			}
			out = append(out, voice.LibraryVoice{
				ID: v.ID, Name: name, Language: v.Language, Region: v.Region, Accent: v.Accent,
				Persona: v.Persona, Context: v.Context, Gender: v.Gender, Pitch: v.Pitch, Description: v.Description,
			})
		}
		if token = body.NextPageToken; token == "" {
			return out, nil
		}
	}
	return out, nil
}
