package api

import (
	"net"
	"net/http"
	"net/url"
	"strings"
)

// hostOnly devolve o nome do host sem a porta, em minúsculas.
func hostOnly(hostport string) string {
	hostport = strings.TrimSpace(hostport)
	if h, _, err := net.SplitHostPort(hostport); err == nil {
		hostport = h
	}
	return strings.ToLower(strings.Trim(hostport, "[]"))
}

// sameOrigin diz se a requisição veio do próprio painel. Protege os WebSockets autenticados por
// cookie: o navegador anexa o cookie em qualquer site, então sem isto uma página de terceiros
// conseguiria abrir o socket em nome do usuário logado.
//
// Requisição sem cabeçalho Origin não vem de navegador e é aceita. Com Origin, o nome do host
// precisa bater com o Host recebido, com o X-Forwarded-Host ou com o PUBLIC_WS_URL configurado.
// A porta não entra na comparação: o nginx repassa o Host sem ela, e o cookie também não
// distingue portas.
func (s *Server) sameOrigin(r *http.Request) bool {
	origin := r.Header.Get("Origin")
	if origin == "" {
		return true
	}
	u, err := url.Parse(origin)
	if err != nil || u.Hostname() == "" {
		return false
	}
	want := strings.ToLower(u.Hostname())
	candidates := []string{hostOnly(r.Host)}
	for _, fh := range strings.Split(r.Header.Get("X-Forwarded-Host"), ",") {
		candidates = append(candidates, hostOnly(fh))
	}
	if s.PublicWSURL != "" {
		if pu, err := url.Parse(s.PublicWSURL); err == nil {
			candidates = append(candidates, strings.ToLower(pu.Hostname()))
		}
	}
	for _, c := range candidates {
		if c != "" && c == want {
			return true
		}
	}
	return false
}

// requireSameOrigin recusa, antes de qualquer outra coisa, o WebSocket aberto por outro site.
func (s *Server) requireSameOrigin(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !s.sameOrigin(r) {
			s.Log.Warn("ws_origin_rejected", "origin", r.Header.Get("Origin"), "host", r.Host)
			writeError(w, http.StatusForbidden, "origem não permitida")
			return
		}
		next(w, r)
	}
}
