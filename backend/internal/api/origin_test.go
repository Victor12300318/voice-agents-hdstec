package api

import (
	"net/http/httptest"
	"testing"
)

func TestSameOrigin(t *testing.T) {
	cases := []struct {
		name, host, origin, fwdHost, publicWS string
		want                                  bool
	}{
		{"sem Origin (não é navegador)", "painel.exemplo.com", "", "", "", true},
		{"mesmo host", "painel.exemplo.com", "https://painel.exemplo.com", "", "", true},
		{"maiúsculas", "Painel.Exemplo.com", "https://painel.exemplo.COM", "", "", true},
		{"porta só na origem (nginx repassa o Host sem porta)", "10.0.0.1", "http://10.0.0.1:8088", "", "", true},
		{"porta nos dois", "localhost:5173", "http://localhost:5173", "", "", true},
		{"outro site", "painel.exemplo.com", "https://evil.example", "", "", false},
		{"subdomínio parecido", "painel.exemplo.com", "https://painel.exemplo.com.evil.example", "", "", false},
		{"Host interno, X-Forwarded-Host público", "va-frontend", "https://painel.exemplo.com", "painel.exemplo.com", "", true},
		{"Host interno, PUBLIC_WS_URL público", "va-frontend", "https://painel.exemplo.com", "", "wss://painel.exemplo.com", true},
		{"Host interno e nada mais", "va-frontend", "https://painel.exemplo.com", "", "", false},
		{"Origin inválido", "painel.exemplo.com", "null", "", "", false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			s := &Server{PublicWSURL: c.publicWS}
			r := httptest.NewRequest("GET", "http://"+c.host+"/ws/conversations/x", nil)
			r.Host = c.host
			if c.origin != "" {
				r.Header.Set("Origin", c.origin)
			}
			if c.fwdHost != "" {
				r.Header.Set("X-Forwarded-Host", c.fwdHost)
			}
			if got := s.sameOrigin(r); got != c.want {
				t.Fatalf("sameOrigin = %v, queria %v", got, c.want)
			}
		})
	}
}
