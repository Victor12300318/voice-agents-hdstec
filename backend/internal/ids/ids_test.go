package ids

import (
	"crypto/rand"
	"fmt"
	"testing"
)

func randomUUID(t *testing.T) string {
	t.Helper()
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		t.Fatal(err)
	}
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}

func TestRoundTrip(t *testing.T) {
	for i := 0; i < 2000; i++ {
		u := randomUUID(t)
		e := Encode(Tool, u)
		if len(e) != len("tool_")+26 {
			t.Fatalf("tamanho inesperado: %q", e)
		}
		if got := Decode(e); got != u {
			t.Fatalf("Decode(%q) = %q, queria %q", e, got, u)
		}
	}
}

func TestEncodeLeavesOtherTextAlone(t *testing.T) {
	for _, s := range []string{"", "consultar_cpf", "agtbrch_04d0e9adf9b4", "71AB81A5-0000-0000-0000-000000000000", "tool_abc"} {
		if got := Encode(Tool, s); got != s {
			t.Errorf("Encode(%q) = %q", s, got)
		}
		if got := Decode(s); got != s {
			t.Errorf("Decode(%q) = %q", s, got)
		}
	}
	u := "71ab81a5-1111-4222-8333-444455556666"
	if Encode("", u) != u {
		t.Error("sem tipo não deve codificar")
	}
	if Decode(u) != u {
		t.Error("UUID deve passar direto")
	}
}

func TestDecodeRejectsInvalidBody(t *testing.T) {
	// 26 caracteres válidos do alfabeto, mas com bits sobrando no último: não é um ID nosso.
	s := "tool_" + "abcdefghijklmnopqrstuvwxyz"[:25] + "7"
	if got := Decode(s); got != s {
		t.Errorf("Decode(%q) = %q", s, got)
	}
	// IDs da ElevenLabs têm outro tamanho e não podem ser confundidos.
	el := "tool_4501m3sv78qpem4vqggwwe67gw5d"
	if got := DecodeAll("use " + el + " aqui"); got != "use "+el+" aqui" {
		t.Errorf("DecodeAll mexeu em ID externo: %q", got)
	}
}

func TestRefsRoundTripByteIdentical(t *testing.T) {
	a, b, c := randomUUID(t), randomUUID(t), randomUUID(t)
	content := "## Passo 1\n- Chame [tool id=\"" + a + "\"] e depois [procedure id=\"" + b + "\" name=\"Ident\"].\n" +
		"- Consulte @[knowledge:" + c + "] ou @[tool:consultar_cpf].\n" +
		"- [system_tool id=\"end_call\"] encerra. UUID solto " + a + " fica como está.\n" +
		"\t[kb id=\"" + c + "\"]\r\n"
	encd := EncodeRefs(content)
	for _, want := range []string{
		"[tool id=\"" + Encode(Tool, a) + "\"]",
		"[procedure id=\"" + Encode(Procedure, b) + "\" name=\"Ident\"]",
		"@[knowledge:" + Encode(KnowledgeBase, c) + "]",
		"[kb id=\"" + Encode(KnowledgeBase, c) + "\"]",
		"UUID solto " + a + " fica",
		"@[tool:consultar_cpf]",
	} {
		if !contains(encd, want) {
			t.Errorf("faltou %q em:\n%s", want, encd)
		}
	}
	if got := DecodeAll(encd); got != content {
		t.Fatalf("ida e volta alterou o conteúdo:\n%q\n%q", content, got)
	}
}

func TestDecodeAllWordBoundary(t *testing.T) {
	u := randomUUID(t)
	e := Encode(Tool, u)
	if got := DecodeAll("system_" + e); got != "system_"+e {
		t.Errorf("não devia decodificar no meio de outro identificador: %q", got)
	}
	if got := DecodeAll("a\n" + e + "\tb"); got != "a\n"+u+"\tb" {
		t.Errorf("DecodeAll = %q", got)
	}
	d := Encode(Document, u)
	if got := Decode(d); got != u {
		t.Errorf("kbdoc: %q", got)
	}
}

func contains(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}
