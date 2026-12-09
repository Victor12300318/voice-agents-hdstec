// Package ids dá aos identificadores um prefixo que diz o que eles são: tool_…, agent_…, conv_….
//
// O banco continua guardando UUID. O formato com prefixo é uma codificação reversível do mesmo
// UUID (base32 dos 16 bytes), aplicada só na borda da API: a saída codifica, a entrada aceita os
// dois formatos. Nada do que está gravado muda.
package ids

import (
	"encoding/base32"
	"encoding/hex"
	"regexp"
	"strings"
)

const (
	Agent         = "agent"
	Tool          = "tool"
	Conversation  = "conv"
	Procedure     = "proc"
	KnowledgeBase = "kb"
	Document      = "kbdoc"
	PhoneNumber   = "phnum"
	Execution     = "exec"
	Token         = "tok"
	Organization  = "org"
	User          = "user"
	MCPServer     = "mcp"
	Secret        = "secret"
	AuthConn      = "authconn"
	Invite        = "invite"
)

var enc = base32.NewEncoding("abcdefghijklmnopqrstuvwxyz234567").WithPadding(base32.NoPadding)

var (
	uuidRe = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)
	// kbdoc vem antes de kb para a alternância casar o prefixo mais longo.
	prefixedRe = regexp.MustCompile(`\b(?:agent|tool|conv|proc|kbdoc|kb|phnum|exec|tok|org|user|mcp|secret|authconn|invite)_([a-z2-7]{26})\b`)
	// Referências dentro do conteúdo de procedimentos e prompts.
	bracketRefRe = regexp.MustCompile(`(\[(tool|kb|knowledge|procedure)\s+id=")([0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12})(")`)
	atRefRe      = regexp.MustCompile(`(@\[(tool|kb|knowledge|procedure):)([0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12})(\])`)
)

var refKinds = map[string]string{"tool": Tool, "kb": KnowledgeBase, "knowledge": KnowledgeBase, "procedure": Procedure}

// IsUUID diz se s é um UUID canônico em minúsculas, o único formato que Encode aceita. Exigir
// minúsculas garante que decodificar devolve exatamente os mesmos bytes.
func IsUUID(s string) bool { return uuidRe.MatchString(s) }

// Encode devolve o ID com prefixo. Se s não for um UUID canônico, devolve s sem mexer.
func Encode(kind, s string) string {
	if kind == "" || !IsUUID(s) {
		return s
	}
	raw, err := hex.DecodeString(strings.ReplaceAll(s, "-", ""))
	if err != nil {
		return s
	}
	return kind + "_" + enc.EncodeToString(raw)
}

func decodeBody(body string) (string, bool) {
	raw, err := enc.DecodeString(body)
	if err != nil || len(raw) != 16 || enc.EncodeToString(raw) != body {
		return "", false
	}
	h := hex.EncodeToString(raw)
	return h[0:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:32], true
}

// Decode devolve o UUID de um ID com prefixo. Qualquer outro texto (um UUID, um nome, um código
// de branch) volta como veio. O prefixo não é conferido: ele é só um rótulo para quem lê.
func Decode(s string) string {
	m := prefixedRe.FindStringSubmatch(s)
	if m == nil || m[0] != s {
		return s
	}
	if u, ok := decodeBody(m[1]); ok {
		return u
	}
	return s
}

// DecodeAll troca por UUID todo ID com prefixo que aparecer dentro de um texto.
func DecodeAll(text string) string {
	if !strings.Contains(text, "_") {
		return text
	}
	return prefixedRe.ReplaceAllStringFunc(text, func(m string) string {
		if u, ok := decodeBody(m[strings.LastIndex(m, "_")+1:]); ok {
			return u
		}
		return m
	})
}

// EncodeRefs codifica os IDs das referências [tool id="…"], [procedure id="…"], [kb id="…"] e
// @[tool:…] de um texto. DecodeAll desfaz e devolve o texto original byte a byte.
func EncodeRefs(text string) string {
	if !strings.Contains(text, "[") {
		return text
	}
	for _, re := range []*regexp.Regexp{bracketRefRe, atRefRe} {
		text = re.ReplaceAllStringFunc(text, func(m string) string {
			p := re.FindStringSubmatch(m)
			return p[1] + Encode(refKinds[p[2]], p[3]) + p[4]
		})
	}
	return text
}
