package telephony

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"

	"voiceagent/internal/runtime"
)

func TestBuildTwilioStreamTwiML(t *testing.T) {
	twiml := BuildTwilioStreamTwiML("wss://example.com/ws/telephony/twilio/audio", map[string]string{
		"call_sid": "CA123456",
		"did":      "+551140041234",
	})

	if !strings.Contains(twiml, `<Connect>`) {
		t.Fatalf("expected <Connect> in TwiML, got: %s", twiml)
	}
	if !strings.Contains(twiml, `url="wss://example.com/ws/telephony/twilio/audio"`) {
		t.Fatalf("expected Stream URL in TwiML, got: %s", twiml)
	}
	if !strings.Contains(twiml, `name="call_sid" value="CA123456"`) {
		t.Fatalf("expected call_sid Parameter in TwiML, got: %s", twiml)
	}
}

func TestBuildTwilioRejectTwiML(t *testing.T) {
	twiml := BuildTwilioRejectTwiML("Número indisponível")
	if !strings.Contains(twiml, `<Say language="pt-BR">Número indisponível</Say>`) {
		t.Fatalf("expected <Say> in TwiML, got: %s", twiml)
	}
	if !strings.Contains(twiml, `<Hangup></Hangup>`) && !strings.Contains(twiml, `<Hangup/>`) {
		t.Fatalf("expected <Hangup> in TwiML, got: %s", twiml)
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// Uma transferência que falhou (erro de rede ou resposta que não é 2xx) não pode deixar a chamada
// marcada como transferida: o Close() precisa continuar desligando a chamada na Twilio.
func TestTwilioTransferFlagOnFailure(t *testing.T) {
	old := http.DefaultClient.Transport
	t.Cleanup(func() { http.DefaultClient.Transport = old })
	respond := func(status int) {
		http.DefaultClient.Transport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(`{"message":"x"}`)), Header: http.Header{}, Request: r}, nil
		})
	}
	tr := NewTwilioTransport(nil, 16000, 24000, "MZ1", "CA1", "AC1", "tok")
	if !tr.CanTransfer() {
		t.Fatal("com callSid, accountSid e authToken deveria poder transferir")
	}
	if NewTwilioTransport(nil, 16000, 24000, "MZ1", "CA1", "AC1", "").CanTransfer() ||
		NewTwilioTransport(nil, 16000, 24000, "MZ1", "", "AC1", "tok").CanTransfer() {
		t.Fatal("sem credenciais não pode transferir")
	}
	req := runtime.TransferRequest{Destination: "+5511911112222"}

	respond(500)
	if err := tr.OnTransferRequest(context.Background(), req); err == nil || tr.transferred.Load() {
		t.Fatalf("HTTP 500: err=%v transferred=%v", err, tr.transferred.Load())
	}
	respond(302)
	if err := tr.OnTransferRequest(context.Background(), req); err == nil || tr.transferred.Load() {
		t.Fatalf("HTTP 302: err=%v transferred=%v", err, tr.transferred.Load())
	}
	http.DefaultClient.Transport = roundTripFunc(func(*http.Request) (*http.Response, error) { return nil, errors.New("sem rede") })
	if err := tr.OnTransferRequest(context.Background(), req); err == nil || tr.transferred.Load() {
		t.Fatalf("erro de rede: err=%v transferred=%v", err, tr.transferred.Load())
	}
	respond(201)
	if err := tr.OnTransferRequest(context.Background(), req); err != nil || !tr.transferred.Load() {
		t.Fatalf("sucesso: err=%v transferred=%v", err, tr.transferred.Load())
	}
	// Uma falha depois de uma transferência que deu certo não desfaz a marca.
	respond(500)
	if err := tr.OnTransferRequest(context.Background(), req); err == nil || !tr.transferred.Load() {
		t.Fatalf("falha após sucesso: err=%v transferred=%v", err, tr.transferred.Load())
	}
}
