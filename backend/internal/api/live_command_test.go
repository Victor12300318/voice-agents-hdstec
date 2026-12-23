package api

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"voiceagent/internal/auth"
	"voiceagent/internal/ids"
	"voiceagent/internal/runtime"
)

func (e *liveEnv) post(t *testing.T, path, cookie, bearer, body string) (*http.Response, map[string]any) {
	t.Helper()
	req, _ := http.NewRequest("POST", e.ts.URL+path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	if cookie != "" {
		req.Header.Set("Cookie", auth.CookieName+"="+cookie)
	}
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	var out map[string]any
	_ = json.Unmarshal(raw, &out)
	if out == nil {
		out = map[string]any{"_raw": string(raw)}
	}
	return resp, out
}

// commandCall liga a chamada da org A a ganchos de mentira: conta os end_call e responde as
// transferências com o resultado escolhido (transferErr).
type commandCall struct {
	ended       atomic.Int32
	lastActor   atomic.Value
	transferErr atomic.Value // error
	transfers   atomic.Int32
}

func (e *liveEnv) armCall(t *testing.T) *commandCall {
	t.Helper()
	cc := &commandCall{}
	ctl := runtime.NewLiveControl(func(a runtime.LiveActor) error {
		cc.lastActor.Store(a)
		cc.ended.Add(1)
		return nil
	})
	e.rt.Live().AttachControl(e.convA, ctl, runtime.LiveCapabilities{EndCall: true, TransferTargets: []runtime.LiveTransferTarget{
		{RuleIndex: 0, Label: "financeiro", Destination: "+5511911112222"},
	}})
	go func() {
		for tc := range ctl.Transfers() {
			if !tc.Claim() {
				continue
			}
			cc.transfers.Add(1)
			cc.lastActor.Store(tc.Actor)
			if err, _ := cc.transferErr.Load().(error); err != nil {
				tc.Reply(runtime.LiveCommandResult{}, &runtime.CommandError{Kind: runtime.ErrCommandFailed, Msg: "a transferência falhou: " + err.Error()})
				continue
			}
			tc.Reply(runtime.LiveCommandResult{Destination: "+5511911112222", Label: "financeiro"}, nil)
		}
	}()
	return cc
}

func (e *liveEnv) memberCookie(t *testing.T) string {
	t.Helper()
	ctx := context.Background()
	hash, _ := auth.HashPassword("senha12345")
	_, u, err := e.st.CreateOrgWithAdmin(ctx, "Org do membro", "membro-"+randSuffix()+"@test.local", hash)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.st.Pool.Exec(ctx, `INSERT INTO workspace_members (organization_id, user_id, role) VALUES ($1, $2, 'member')`, e.orgA.ID, u.ID); err != nil {
		t.Fatal(err)
	}
	c, err := e.sessions.Create(ctx, auth.Session{UserID: u.ID, OrganizationID: e.orgA.ID, Email: u.Email})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestLiveCommandAuthorization(t *testing.T) {
	e := newLiveEnv(t)
	cc := e.armCall(t)
	path := "/api/conversations/" + ids.Encode(ids.Conversation, e.convA) + "/commands"
	body := `{"command_type":"end_call"}`

	if resp, _ := e.post(t, path, "", "", body); resp.StatusCode != 401 {
		t.Fatalf("sem login: %d", resp.StatusCode)
	}
	// Membro (não administrador) com cookie: 403 e nada acontece.
	resp, out := e.post(t, path, e.memberCookie(t), "", body)
	if resp.StatusCode != 403 || out["error"] != "só administradores do workspace podem enviar comandos a uma chamada" {
		t.Fatalf("membro: %d %v", resp.StatusCode, out)
	}
	// Token somente leitura: 403 do middleware.
	if resp, _ := e.post(t, path, "", e.tokenA, body); resp.StatusCode != 403 {
		t.Fatalf("token de leitura: %d", resp.StatusCode)
	}
	if cc.ended.Load() != 0 {
		t.Fatal("nenhum desses pedidos pode encerrar a chamada")
	}
	// Administrador: 202.
	resp, out = e.post(t, path, e.cookieA, "", body)
	if resp.StatusCode != 202 || out["status"] != "accepted" || out["command_type"] != "end_call" || out["destination"] != nil {
		t.Fatalf("admin: %d %v", resp.StatusCode, out)
	}
	if a, _ := cc.lastActor.Load().(runtime.LiveActor); a.Type != "user" || a.Name == "" || strings.Contains(a.Name, "@") {
		t.Fatalf("ator do painel: %+v", a)
	}
	// Token de leitura e escrita: 202, com o nome do token (sem o prefixo "token:" e sem o valor).
	resp, out = e.post(t, path, "", e.tokenRW, body)
	if resp.StatusCode != 202 {
		t.Fatalf("token de escrita: %d %v", resp.StatusCode, out)
	}
	if a, _ := cc.lastActor.Load().(runtime.LiveActor); a.Type != "token" || a.Name != "automacao" {
		t.Fatalf("ator do token: %+v", a)
	}
	if cc.ended.Load() != 2 {
		t.Fatalf("end_call executados: %d", cc.ended.Load())
	}
}

func TestLiveCommandTransfer(t *testing.T) {
	e := newLiveEnv(t)
	cc := e.armCall(t)
	path := "/api/conversations/" + ids.Encode(ids.Conversation, e.convA) + "/commands"

	resp, out := e.post(t, path, e.cookieA, "", `{"command_type":"transfer_to_number","parameters":{"rule_index":0}}`)
	if resp.StatusCode != 202 || out["command_type"] != "transfer_to_number" || out["destination"] != "+5511911112222" {
		t.Fatalf("transferência: %d %v", resp.StatusCode, out)
	}
	// Índice fora da faixa: 422, e a sessão nem é consultada.
	before := cc.transfers.Load()
	resp, out = e.post(t, path, e.cookieA, "", `{"command_type":"transfer_to_number","parameters":{"rule_index":3}}`)
	if resp.StatusCode != 422 || out["error"] == "" || cc.transfers.Load() != before {
		t.Fatalf("índice fora: %d %v", resp.StatusCode, out)
	}
	// Recusa da operadora/PBX: 502 com o motivo.
	cc.transferErr.Store(errors.New("o PBX recusou a transferência: 603 Decline"))
	resp, out = e.post(t, path, e.cookieA, "", `{"command_type":"transfer_to_number","parameters":{"rule_index":0}}`)
	if resp.StatusCode != 502 || !strings.Contains(out["error"].(string), "603 Decline") {
		t.Fatalf("recusa: %d %v", resp.StatusCode, out)
	}
}

func TestLiveCommandRejections(t *testing.T) {
	e := newLiveEnv(t)
	e.armCall(t)
	path := "/api/conversations/" + ids.Encode(ids.Conversation, e.convA) + "/commands"

	for _, body := range []string{
		``, `{`, `[]`, `{"command_type":"explodir"}`, `{}`,
		`{"command_type":"transfer_to_number"}`,
		`{"command_type":"transfer_to_number","parameters":{}}`,
		`{"command_type":"transfer_to_number","parameters":{"rule_index":-1}}`,
		`{"command_type":"transfer_to_number","parameters":{"rule_index":1.5}}`,
		`{"command_type":"transfer_to_number","parameters":{"rule_index":"0"}}`,
		`{"command_type":"transfer_to_number","parameters":{"rule_index":null}}`,
	} {
		if resp, out := e.post(t, path, e.cookieA, "", body); resp.StatusCode != 400 || out["error"] == nil || out["error"] == "" {
			t.Fatalf("corpo %q: %d %v", body, resp.StatusCode, out)
		}
	}
	// contextual_update ainda não existe.
	resp, out := e.post(t, path, e.cookieA, "", `{"command_type":"contextual_update","parameters":{"text":"oi"}}`)
	if resp.StatusCode != 422 || !strings.Contains(out["error"].(string), "ainda não") {
		t.Fatalf("contextual_update: %d %v", resp.StatusCode, out)
	}
}

func TestLiveCommandNotLive(t *testing.T) {
	e := newLiveEnv(t)
	cc := e.armCall(t)
	body := `{"command_type":"end_call"}`
	// Id que não existe.
	resp, out := e.post(t, "/api/conversations/"+ids.Encode(ids.Conversation, newUUID())+"/commands", e.cookieA, "", body)
	if resp.StatusCode != 409 || out["error"] != "esta chamada não está em andamento" {
		t.Fatalf("inexistente: %d %v", resp.StatusCode, out)
	}
	// Chamada de outra organização: igual a inexistente.
	other := "/api/conversations/" + ids.Encode(ids.Conversation, e.convB) + "/commands"
	if resp, _ := e.post(t, other, e.cookieA, "", body); resp.StatusCode != 409 {
		t.Fatalf("de outra org: %d", resp.StatusCode)
	}
	if resp, _ := e.post(t, "/api/conversations/"+ids.Encode(ids.Conversation, e.convA)+"/commands", e.cookieB, "", body); resp.StatusCode != 409 {
		t.Fatalf("admin de outra org na minha chamada: %d", resp.StatusCode)
	}
	// Já encerrada.
	e.rt.Live().End(e.convA, "completed", "caller_hangup")
	if resp, _ := e.post(t, "/api/conversations/"+ids.Encode(ids.Conversation, e.convA)+"/commands", e.cookieA, "", body); resp.StatusCode != 409 {
		t.Fatalf("encerrada: %d", resp.StatusCode)
	}
	if cc.ended.Load() != 0 {
		t.Fatal("nada pode ter sido encerrado")
	}
}

func TestLiveCommandCallStillStarting(t *testing.T) {
	e := newLiveEnv(t)
	// Chamada da org A registrada como "starting" e sem gancho.
	e.rt.Live().Register(e.orgA.ID, runtime.LiveCall{ConversationID: newUUID(), Status: "starting"})
	id := e.rt.Live().List(e.orgA.ID)
	for _, c := range id {
		if c.Status == "starting" {
			resp, out := e.post(t, "/api/conversations/"+ids.Encode(ids.Conversation, c.ConversationID)+"/commands", e.cookieA, "", `{"command_type":"end_call"}`)
			if resp.StatusCode != 422 {
				t.Fatalf("iniciando: %d %v", resp.StatusCode, out)
			}
			e.rt.Live().End(c.ConversationID, "failed", "")
			return
		}
	}
	t.Fatal("chamada em início não encontrada")
}

func TestLiveListHasCapabilities(t *testing.T) {
	e := newLiveEnv(t)
	_, body := e.get(t, "/api/conversations/live", e.cookieA, "")
	if !strings.Contains(string(body), `"capabilities":{"end_call":false,"transfer_targets":[]}`) {
		t.Fatalf("sem ganchos: %s", body)
	}
	e.armCall(t)
	_, body = e.get(t, "/api/conversations/live", e.cookieA, "")
	var out struct {
		Calls []struct {
			Capabilities struct {
				EndCall         bool `json:"end_call"`
				TransferTargets []struct {
					RuleIndex   int    `json:"rule_index"`
					Label       string `json:"label"`
					Destination string `json:"destination"`
				} `json:"transfer_targets"`
			} `json:"capabilities"`
		} `json:"calls"`
	}
	if err := json.Unmarshal(body, &out); err != nil || len(out.Calls) != 1 {
		t.Fatalf("%v %s", err, body)
	}
	c := out.Calls[0].Capabilities
	if !c.EndCall || len(c.TransferTargets) != 1 || c.TransferTargets[0].Label != "financeiro" || c.TransferTargets[0].Destination != "+5511911112222" {
		t.Fatalf("capabilities: %+v", c)
	}
}
