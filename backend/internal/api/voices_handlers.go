package api

import (
	"net/http"
	"strconv"
	"strings"
	"sync"

	"voiceagent/internal/voice"
)

// listVoiceLibrary busca na biblioteca de vozes de um provider (hoje, as vozes prontas do
// Gemini Live 1 e do Gemini 4 Live), com filtros por idioma, gênero, tom, uso indicado e texto livre.
func (s *Server) listVoiceLibrary(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	provID := strings.TrimSpace(q.Get("provider"))
	if provID == "" {
		provID = "gemini_live"
	}
	type response struct {
		Loaded bool                 `json:"loaded"`
		Models []string             `json:"models"`
		Total  int                  `json:"total"`
		Voices []voice.LibraryVoice `json:"voices"`
		Facets voice.LibraryFacets  `json:"facets"`
	}
	empty := response{Loaded: true, Models: []string{}, Voices: []voice.LibraryVoice{}}
	prov, err := s.Voices.Get(provID)
	if err != nil {
		writeError(w, http.StatusNotFound, "provider desconhecido: "+provID)
		return
	}
	lib, ok := prov.(voice.VoiceLibrarian)
	if !ok {
		writeJSON(w, http.StatusOK, empty)
		return
	}
	all, loaded := lib.LibraryVoices()
	out := response{Loaded: loaded, Models: lib.LibraryModels(), Voices: []voice.LibraryVoice{}}

	// ?id= devolve só aquela voz (o editor usa para mostrar o nome da voz já escolhida).
	if id := strings.TrimSpace(q.Get("id")); id != "" {
		if v, found := voice.FindLibraryVoice(all, id); found {
			out.Voices, out.Total = []voice.LibraryVoice{v}, 1
		}
		writeJSON(w, http.StatusOK, out)
		return
	}

	filter := voice.LibraryFilter{
		Language: strings.TrimSpace(q.Get("language")), Gender: q.Get("gender"), Pitch: q.Get("pitch"),
		Context: q.Get("context"), Query: q.Get("q"),
	}
	matched := voice.FilterLibrary(all, filter)
	out.Total = len(matched)
	out.Facets = voice.BuildLibraryFacets(all, filter)

	limit, _ := strconv.Atoi(q.Get("limit"))
	if limit <= 0 {
		limit = 60
	}
	if limit > 300 {
		limit = 300
	}
	offset, _ := strconv.Atoi(q.Get("offset"))
	if offset < 0 {
		offset = 0
	}
	if offset < len(matched) {
		end := offset + limit
		if end > len(matched) {
			end = len(matched)
		}
		out.Voices = matched[offset:end]
	}
	writeJSON(w, http.StatusOK, out)
}

// previewCache guarda as amostras de voz já geradas. Com milhares de vozes na biblioteca ele
// precisa de teto: ao encher, esvazia e recomeça.
type previewCache struct {
	mu    sync.Mutex
	items map[string][]byte
	max   int
}

func (c *previewCache) get(key string) ([]byte, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	b, ok := c.items[key]
	return b, ok
}

func (c *previewCache) put(key string, wav []byte) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.items == nil || len(c.items) >= c.max {
		c.items = make(map[string][]byte)
	}
	c.items[key] = wav
}
