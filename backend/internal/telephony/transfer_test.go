package telephony

import (
	"encoding/xml"
	"strings"
	"testing"

	"voiceagent/internal/runtime"
)

func TestBuildTwilioTransferTwiML(t *testing.T) {
	// Telefone
	got := BuildTwilioTransferTwiML(runtime.TransferRequest{Destination: " +551150284084 "})
	if got != "<Response><Dial><Number>+551150284084</Number></Dial></Response>" {
		t.Fatalf("telefone: %s", got)
	}

	// SIP URI com cabeçalhos: prefixo X- quando falta, ordem estável, valores codificados.
	got = BuildTwilioTransferTwiML(runtime.TransferRequest{
		Destination: "sip:8016@headset.pbx.exemplo.com:5060",
		SIPHeaders:  map[string]string{"CPF": "123 456", "X-Origem": "agente&ia", "User-to-User": "abc"},
	})
	want := "<Response><Dial><Sip>sip:8016@headset.pbx.exemplo.com:5060?X-CPF=123+456&amp;User-to-User=abc&amp;X-Origem=agente%26ia</Sip></Dial></Response>"
	if got != want {
		t.Fatalf("sip:\n got: %s\nwant: %s", got, want)
	}
	// URI que já tem parâmetros de cabeçalho usa "&".
	got = BuildTwilioTransferTwiML(runtime.TransferRequest{Destination: "sip:1@x?X-A=1", SIPHeaders: map[string]string{"X-B": "2"}})
	if !strings.Contains(got, "sip:1@x?X-A=1&amp;X-B=2") {
		t.Fatalf("uri com query: %s", got)
	}

	// Destino malicioso não pode injetar TwiML, e o resultado continua sendo XML válido.
	evil := BuildTwilioTransferTwiML(runtime.TransferRequest{Destination: `+5511</Number></Dial><Redirect>http://evil</Redirect><Dial><Number>`})
	if strings.Contains(evil, "<Redirect>") {
		t.Fatalf("injeção de TwiML: %s", evil)
	}
	for _, doc := range []string{got, evil, want} {
		if err := xml.Unmarshal([]byte(doc), new(struct{})); err != nil {
			t.Fatalf("TwiML inválido (%v): %s", err, doc)
		}
	}
}

func TestJambonzDialVerb(t *testing.T) {
	phone := jambonzDialVerb(runtime.TransferRequest{Destination: "+551150284084"})
	target := phone["target"].([]map[string]any)[0]
	if target["type"] != "phone" || target["number"] != "+551150284084" || phone["headers"] != nil {
		t.Fatalf("telefone: %#v", phone)
	}
	sip := jambonzDialVerb(runtime.TransferRequest{Destination: "sip:8016@pbx.exemplo.com", SIPHeaders: map[string]string{"CPF": "1"}})
	target = sip["target"].([]map[string]any)[0]
	if target["type"] != "sip" || target["sipUri"] != "sip:8016@pbx.exemplo.com" {
		t.Fatalf("sip: %#v", sip)
	}
	if h, ok := sip["headers"].(map[string]string); !ok || h["CPF"] != "1" {
		t.Fatalf("cabeçalhos: %#v", sip["headers"])
	}
}
