// Package sipserver recebe ligações SIP direto de um PBX (tronco), sem SBC intermediário:
// sinalização SIP em UDP/TCP e áudio RTP G.711.
package sipserver

import (
	"context"
	"fmt"
	"net"
	"regexp"
	"strings"
	"sync"
	"time"
)

var hostnameRe = regexp.MustCompile(`^([a-zA-Z0-9]([a-zA-Z0-9-]{0,61}[a-zA-Z0-9])?\.)+[a-zA-Z]{2,63}$`)

// NormalizeSources limpa e valida a lista de origens permitidas de um tronco. Cada item é um IP,
// uma faixa CIDR ou o domínio do PBX. "0.0.0.0/0" libera qualquer origem e só é aceito quando o
// chamador exige usuário e senha (allowAny).
func NormalizeSources(in []string, allowAny bool) ([]string, error) {
	seen := map[string]bool{}
	out := []string{}
	for _, raw := range in {
		for _, item := range strings.FieldsFunc(raw, func(r rune) bool { return r == ',' || r == ';' || r == '\n' || r == ' ' || r == '\t' || r == '\r' }) {
			item = strings.ToLower(strings.TrimSpace(item))
			item = strings.TrimPrefix(strings.TrimPrefix(item, "sips:"), "sip:")
			if h, _, err := net.SplitHostPort(item); err == nil {
				item = h
			}
			if item == "" || seen[item] {
				continue
			}
			switch {
			case net.ParseIP(item) != nil:
			case strings.Contains(item, "/"):
				_, n, err := net.ParseCIDR(item)
				if err != nil {
					return nil, fmt.Errorf("faixa de IP inválida: %s", item)
				}
				if ones, _ := n.Mask.Size(); ones == 0 && !allowAny {
					return nil, fmt.Errorf("%s libera qualquer origem; só é aceito junto com usuário e senha", item)
				}
			case hostnameRe.MatchString(item):
			default:
				return nil, fmt.Errorf("origem inválida: %s (use IP, faixa CIDR ou domínio)", item)
			}
			seen[item] = true
			out = append(out, item)
		}
	}
	if len(out) > 50 {
		return nil, fmt.Errorf("no máximo 50 origens por número")
	}
	return out, nil
}

// SourceResolution mostra para quais IPs uma origem aponta agora.
type SourceResolution struct {
	Source string   `json:"source"`
	IPs    []string `json:"ips"`
	Error  string   `json:"error,omitempty"`
}

// Resolver traduz domínios de PBX em IPs, com cache curto: a checagem de origem roda a cada INVITE.
type Resolver struct {
	TTL    time.Duration
	Lookup func(ctx context.Context, host string) ([]net.IP, error)

	mu    sync.Mutex
	cache map[string]resolved
}

type resolved struct {
	ips []net.IP
	at  time.Time
	err error
}

func NewResolver() *Resolver {
	return &Resolver{TTL: 60 * time.Second, Lookup: lookupHost, cache: map[string]resolved{}}
}

// lookupHost junta os registros A/AAAA do domínio com os alvos dos registros SRV de SIP, que é
// como muitos PBX em nuvem publicam seus servidores.
func lookupHost(ctx context.Context, host string) ([]net.IP, error) {
	var r net.Resolver
	var ips []net.IP
	addrs, err := r.LookupIPAddr(ctx, host)
	for _, a := range addrs {
		ips = append(ips, a.IP)
	}
	for _, svc := range [][2]string{{"sip", "udp"}, {"sip", "tcp"}, {"sips", "tcp"}} {
		_, srvs, sErr := r.LookupSRV(ctx, svc[0], svc[1], host)
		if sErr != nil {
			continue
		}
		for _, s := range srvs {
			tAddrs, tErr := r.LookupIPAddr(ctx, strings.TrimSuffix(s.Target, "."))
			if tErr != nil {
				continue
			}
			for _, a := range tAddrs {
				ips = append(ips, a.IP)
			}
		}
	}
	if len(ips) == 0 {
		if err == nil {
			err = fmt.Errorf("domínio sem endereço IP")
		}
		return nil, err
	}
	return ips, nil
}

func (r *Resolver) resolve(ctx context.Context, host string) ([]net.IP, error) {
	r.mu.Lock()
	c, ok := r.cache[host]
	r.mu.Unlock()
	if ok && time.Since(c.at) < r.TTL {
		return c.ips, c.err
	}
	lctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	ips, err := r.Lookup(lctx, host)
	// Falha de DNS não derruba um tronco que já estava resolvido: mantém os últimos IPs.
	if err != nil && ok && len(c.ips) > 0 {
		ips, err = c.ips, nil
	}
	r.mu.Lock()
	r.cache[host] = resolved{ips: ips, at: time.Now(), err: err}
	r.mu.Unlock()
	return ips, err
}

// Allowed informa se o IP de onde o INVITE chegou pertence a alguma das origens.
func (r *Resolver) Allowed(ctx context.Context, sources []string, ip net.IP) bool {
	if ip == nil {
		return false
	}
	for _, src := range sources {
		if lit := net.ParseIP(src); lit != nil {
			if lit.Equal(ip) {
				return true
			}
			continue
		}
		if strings.Contains(src, "/") {
			if _, n, err := net.ParseCIDR(src); err == nil && n.Contains(ip) {
				return true
			}
			continue
		}
		ips, _ := r.resolve(ctx, src)
		for _, cand := range ips {
			if cand.Equal(ip) {
				return true
			}
		}
	}
	return false
}

// Describe devolve os IPs atuais de cada origem, para o painel mostrar o que o domínio libera.
func (r *Resolver) Describe(ctx context.Context, sources []string) []SourceResolution {
	out := make([]SourceResolution, 0, len(sources))
	for _, src := range sources {
		item := SourceResolution{Source: src, IPs: []string{}}
		if net.ParseIP(src) != nil || strings.Contains(src, "/") {
			item.IPs = append(item.IPs, src)
		} else {
			ips, err := r.resolve(ctx, src)
			if err != nil {
				item.Error = "não foi possível resolver o domínio"
			}
			seen := map[string]bool{}
			for _, ip := range ips {
				if s := ip.String(); !seen[s] {
					seen[s] = true
					item.IPs = append(item.IPs, s)
				}
			}
		}
		out = append(out, item)
	}
	return out
}
