package gemini

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// A lista de vozes vem paginada; a chave vai no cabeçalho, nunca na URL.
func TestFetchVoiceLibraryFollowsPages(t *testing.T) {
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.Header.Get("x-goog-api-key") != "chave" || strings.Contains(r.URL.RawQuery, "chave") {
			t.Errorf("a chave precisa ir só no cabeçalho: %q %q", r.Header.Get("x-goog-api-key"), r.URL.RawQuery)
		}
		if r.URL.Query().Get("type") != "prebuilt" {
			t.Errorf("type = %q", r.URL.Query().Get("type"))
		}
		switch r.URL.Query().Get("page_token") {
		case "":
			fmt.Fprint(w, `{"voices":[{"id":"kore","display_name":"Kore","language_code":"en-US","gender":"female","pitch":"medium","context":"Enterprise Agent"}],"next_page_token":"p2"}`)
		case "p2":
			fmt.Fprint(w, `{"voices":[{"id":"pt-br-concierge-9","display_name":"Concierge 9","language_code":"pt-BR","region_code":"BR","accent":"Brazilian Portuguese","persona":"Concierge","gender":"male","pitch":"low","description":"Clear."},{"id":""}]}`)
		}
	}))
	defer srv.Close()

	vs, err := fetchVoiceLibrary(context.Background(), srv.Client(), srv.URL, "chave")
	if err != nil {
		t.Fatal(err)
	}
	if calls != 2 || len(vs) != 2 {
		t.Fatalf("chamadas=%d vozes=%d (voz sem ID é descartada)", calls, len(vs))
	}
	if v := vs[1]; v.ID != "pt-br-concierge-9" || v.Name != "Concierge 9" || v.Language != "pt-BR" || v.Gender != "male" || v.Accent != "Brazilian Portuguese" {
		t.Errorf("voz mal lida: %+v", v)
	}
}

func TestFetchVoiceLibraryReportsHTTPError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, `{"error":"quota"}`, http.StatusTooManyRequests)
	}))
	defer srv.Close()
	if _, err := fetchVoiceLibrary(context.Background(), srv.Client(), srv.URL, "segredo"); err == nil || strings.Contains(err.Error(), "segredo") {
		t.Fatalf("esperava erro sem a chave no texto, veio %v", err)
	}
}

func TestLibraryStartsUnloaded(t *testing.T) {
	p := &Provider{}
	if vs, loaded := p.LibraryVoices(); loaded || len(vs) != 0 {
		t.Error("antes da primeira carga a biblioteca precisa dizer que não carregou")
	}
	if ms := p.LibraryModels(); len(ms) != 2 || ms[0] != modelGeminiLive1 || ms[1] != modelGemini4Live {
		t.Errorf("modelos da biblioteca: %v", ms)
	}
}
