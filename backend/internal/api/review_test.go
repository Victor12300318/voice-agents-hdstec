package api

import (
	"strings"
	"testing"
)

func TestNormalizeReview(t *testing.T) {
	got, msg := normalizeReview(ConversationReview{
		Tags:    []string{"  Retenção ", "retenção", "", "Boleto   2ª via"},
		Rating:  "good",
		Comment: "  ótimo atendimento  ",
	})
	if msg != "" {
		t.Fatal(msg)
	}
	if len(got.Tags) != 2 || got.Tags[0] != "Retenção" || got.Tags[1] != "Boleto 2ª via" {
		t.Fatalf("tags deveriam ser limpas e sem repetição: %#v", got.Tags)
	}
	if got.Rating != "good" || got.Comment != "ótimo atendimento" {
		t.Fatalf("revisão inesperada: %#v", got)
	}
	// Sem tags devolve lista vazia (nunca null no JSON).
	if empty, msg := normalizeReview(ConversationReview{}); msg != "" || empty.Tags == nil || len(empty.Tags) != 0 {
		t.Fatalf("revisão vazia: %#v %q", empty, msg)
	}

	bad := []ConversationReview{
		{Rating: "excelente"},
		{Tags: []string{strings.Repeat("x", 41)}},
		{Tags: []string{"1", "2", "3", "4", "5", "6", "7", "8", "9", "10", "11"}},
		{Comment: strings.Repeat("ç", 1001)},
	}
	for i, in := range bad {
		if _, msg := normalizeReview(in); msg == "" {
			t.Errorf("caso %d deveria ser rejeitado", i)
		}
	}
}
