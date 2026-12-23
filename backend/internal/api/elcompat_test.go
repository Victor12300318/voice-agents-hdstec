package api

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"voiceagent/internal/auth"
	"voiceagent/internal/ids"
	"voiceagent/internal/runtime"
	"voiceagent/internal/store"
)

// elGet chama uma rota /v1 com os cabeçalhos dados e devolve o status e o corpo JSON.
func (e *liveEnv) elGet(t *testing.T, path string, hdr map[string]string) (int, map[string]any) {
	t.Helper()
	req, _ := http.NewRequest("GET", e.ts.URL+path, nil)
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("corpo não é JSON (%d): %s", resp.StatusCode, raw)
	}
	return resp.StatusCode, out
}

func (e *liveEnv) xi(token string) map[string]string { return map[string]string{"xi-api-key": token} }

// elConv grava uma conversa do banco. status: active (em andamento no banco), completed ou failed.
func (e *liveEnv) elConv(t *testing.T, org store.Organization, agentID, direction, from, to, status string) store.Conversation {
	t.Helper()
	ctx := context.Background()
	c, err := e.st.CreateConversation(ctx, org.ID, agentID, nil, false, "fake", "m1", store.AgentConfig{}, map[string]string{"cliente": "Maria"}, direction, from, to)
	if err != nil {
		t.Fatal(err)
	}
	switch status {
	case "active":
		if err := e.st.MarkConversationActive(ctx, org.ID, c.ID); err != nil {
			t.Fatal(err)
		}
	case "completed", "failed":
		reason := "caller_hangup"
		if status == "failed" {
			reason = "provider_error"
		}
		if err := e.st.EndConversation(ctx, org.ID, c.ID, status, reason, 65_000, 0.02, 0.1234, map[string]any{}); err != nil {
			t.Fatal(err)
		}
	}
	return c
}

func (e *liveEnv) elEvent(t *testing.T, org store.Organization, convID, typ string, payload any) {
	t.Helper()
	if err := e.st.RecordEvent(context.Background(), org.ID, convID, typ, payload); err != nil {
		t.Fatal(err)
	}
}

func elItems(t *testing.T, body map[string]any, key string) []map[string]any {
	t.Helper()
	raw, _ := body[key].([]any)
	out := make([]map[string]any, len(raw))
	for i, v := range raw {
		out[i] = v.(map[string]any)
	}
	return out
}

func TestELAuth(t *testing.T) {
	e := newLiveEnv(t)
	for _, path := range []string{"/v1/user", "/v1/convai/agents", "/v1/convai/conversations", "/v1/convai/conversations/" + ids.Encode(ids.Conversation, e.convA)} {
		// Sem chave e com chave inválida: 401 com o corpo no estilo ElevenLabs.
		for name, hdr := range map[string]map[string]string{
			"sem chave": nil, "chave ruim": e.xi("qualquer-coisa"), "token desconhecido": e.xi(store.APITokenPrefix + "nao-existe"),
			"Bearer ruim": {"Authorization": "Bearer xyz"}, "Authorization sem Bearer": {"Authorization": e.tokenRW},
			// Cookie sozinho nunca vale nestas rotas.
			"só cookie": {"Cookie": auth.CookieName + "=" + e.cookieA},
		} {
			code, body := e.elGet(t, path, hdr)
			detail, _ := body["detail"].(map[string]any)
			if code != 401 || detail["status"] != "invalid_api_key" || detail["message"] == "" || detail["message"] == nil {
				t.Fatalf("%s %s: %d %v", path, name, code, body)
			}
		}
		// xi-api-key e Bearer funcionam, com token de leitura e de escrita.
		for name, hdr := range map[string]map[string]string{
			"xi leitura": e.xi(e.tokenA), "xi escrita": e.xi(e.tokenRW),
			"Bearer leitura": {"Authorization": "Bearer " + e.tokenA}, "Bearer escrita": {"Authorization": "Bearer " + e.tokenRW},
		} {
			if code, body := e.elGet(t, path, hdr); code != 200 {
				t.Fatalf("%s %s: %d %v", path, name, code, body)
			}
		}
	}
	// A chave do cabeçalho xi-api-key vale mais que o Authorization.
	if code, _ := e.elGet(t, "/v1/user", map[string]string{"xi-api-key": e.tokenRW, "Authorization": "Bearer lixo"}); code != 200 {
		t.Fatalf("xi-api-key com Authorization ruim: %d", code)
	}
}

func TestELUser(t *testing.T) {
	e := newLiveEnv(t)
	code, body := e.elGet(t, "/v1/user", e.xi(e.tokenA))
	sub, _ := body["subscription"].(map[string]any)
	if code != 200 || body["first_name"] != "Org Live A" || body["last_name"] != "" || sub["tier"] != "inexx" {
		t.Fatalf("%d %v", code, body)
	}
	if _, has := body["email"]; has || len(body) != 3 {
		t.Fatalf("o /v1/user não pode trazer e-mail nem outros campos: %v", body)
	}
}

// elFixture monta o cenário da lista: uma chamada ao vivo (Twilio), uma terminada em tronco SIP com
// análise, uma web, uma que falhou, uma órfã (ativa no banco, fora do hub) e uma de outra organização.
type elFixture struct {
	live, done, web, failed, orphan, other store.Conversation
}

func (e *liveEnv) elFixture(t *testing.T) elFixture {
	t.Helper()
	ctx := context.Background()
	num := fmt.Sprintf("+5511%08d", time.Now().UnixNano()%100_000_000)
	did := fmt.Sprintf("+5521%08d", time.Now().UnixNano()%100_000_000)
	if _, err := e.st.CreatePhoneNumber(ctx, e.orgA.ID, store.CreatePhoneNumberParams{E164: did, Provider: "sip", AgentID: e.agentA.ID}); err != nil {
		t.Fatal(err)
	}
	var f elFixture
	f.done = e.elConv(t, e.orgA, e.agentA.ID, "inbound", "+5511999990001", did, "completed")
	f.web = e.elConv(t, e.orgA, e.agentA.ID, "web", "", "", "completed")
	f.failed = e.elConv(t, e.orgA, e.agentA.ID, "inbound", "+5511999990002", num, "failed")
	f.orphan = e.elConv(t, e.orgA, e.agentA.ID, "inbound", "+5511999990003", num, "active")
	f.live = e.elConv(t, e.orgA, e.agentA.ID, "inbound", "+5511999990004", num, "active")
	agentB, err := e.st.CreateAgent(ctx, e.orgB.ID, "Agente B", "d", "fake", "m1", "v1")
	if err != nil {
		t.Fatal(err)
	}
	f.other = e.elConv(t, e.orgB, agentB.ID, "web", "", "", "completed")
	e.rt.Live().Register(e.orgA.ID, runtime.LiveCall{ConversationID: f.live.ID, AgentID: e.agentA.ID, Direction: "inbound",
		FromNumber: "+5511999990004", ToNumber: num, Channel: "twilio", Status: "active", StartedAt: f.live.StartedAt})
	t.Cleanup(func() { e.rt.Live().End(f.live.ID, "completed", "") })

	for _, p := range [][2]string{{"caller_transcript", "oi"}, {"agent_transcript", "olá"}, {"agent_transcript", " tudo bem"}, {"caller_transcript", "sim"}} {
		e.elEvent(t, e.orgA, f.done.ID, p[0], map[string]string{"text": p[1]})
	}
	if _, err := e.st.Pool.Exec(ctx, `UPDATE conversations SET metadata = jsonb_build_object('analysis',
		jsonb_build_object('call_successful','success','transcript_summary','Cliente pediu saldo.'))
		WHERE id = $1`, f.done.ID); err != nil {
		t.Fatal(err)
	}
	return f
}

func convIDs(items []map[string]any) []string {
	out := make([]string, len(items))
	for i, it := range items {
		out[i] = it["conversation_id"].(string)
	}
	return out
}

func TestELListConversations(t *testing.T) {
	e := newLiveEnv(t)
	f := e.elFixture(t)
	enc := func(c store.Conversation) string { return ids.Encode(ids.Conversation, c.ID) }

	code, body := e.elGet(t, "/v1/convai/conversations", e.xi(e.tokenA))
	if code != 200 || body["has_more"] != false || body["next_cursor"] != nil {
		t.Fatalf("%d %v", code, body)
	}
	items := elItems(t, body, "conversations")
	// Mais nova primeiro; nada da outra organização.
	want := []string{enc(f.live), enc(f.orphan), enc(f.failed), enc(f.web), enc(f.done)}
	if got := convIDs(items); fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("ordem:\n%v\n%v", got, want)
	}
	by := map[string]map[string]any{}
	for _, it := range items {
		by[it["conversation_id"].(string)] = it
	}
	live := by[enc(f.live)]
	if live["status"] != "in-progress" || live["conversation_initiation_source"] != "twilio" || live["direction"] != "inbound" ||
		live["agent_id"] != ids.Encode(ids.Agent, e.agentA.ID) || live["agent_name"] != "Agente Ao Vivo" ||
		live["start_time_unix_secs"] != float64(f.live.StartedAt.Unix()) || live["call_successful"] != "unknown" {
		t.Fatalf("ao vivo: %v", live)
	}
	if d := live["call_duration_secs"].(float64); d < 0 || d > 30 {
		t.Fatalf("duração corrida: %v", d)
	}
	done := by[enc(f.done)]
	if done["status"] != "done" || done["call_successful"] != "success" || done["call_duration_secs"] != float64(65) ||
		done["conversation_initiation_source"] != "sip_trunk" || done["message_count"] != float64(3) || done["direction"] != "inbound" {
		t.Fatalf("encerrada: %v", done)
	}
	if w := by[enc(f.web)]; w["conversation_initiation_source"] != "web" || w["direction"] != nil || w["status"] != "done" {
		t.Fatalf("web: %v", w)
	}
	if by[enc(f.failed)]["status"] != "failed" {
		t.Fatalf("falhou: %v", by[enc(f.failed)])
	}
	// O hub decide: a linha ativa no banco que o hub não conhece é "failed".
	if by[enc(f.orphan)]["status"] != "failed" {
		t.Fatalf("órfã: %v", by[enc(f.orphan)])
	}

	// O que o console pede para as chamadas ao vivo: exclude_statuses repetido.
	q := "/v1/convai/conversations?page_size=100&exclude_statuses=done&exclude_statuses=processing&exclude_statuses=failed&exclude_statuses=initiated"
	_, body = e.elGet(t, q, e.xi(e.tokenA))
	if got := convIDs(elItems(t, body, "conversations")); fmt.Sprint(got) != fmt.Sprint([]string{enc(f.live)}) {
		t.Fatalf("só ao vivo: %v", got)
	}
	// Filtro de agente (prefixado e UUID); outro agente não tem nada.
	for _, a := range []string{ids.Encode(ids.Agent, e.agentA.ID), e.agentA.ID} {
		_, body = e.elGet(t, "/v1/convai/conversations?agent_id="+a+"&exclude_statuses=failed", e.xi(e.tokenA))
		if got := convIDs(elItems(t, body, "conversations")); len(got) != 3 {
			t.Fatalf("agent_id %s: %v", a, got)
		}
	}
	_, body = e.elGet(t, "/v1/convai/conversations?agent_id="+ids.Encode(ids.Agent, newUUID()), e.xi(e.tokenA))
	if len(elItems(t, body, "conversations")) != 0 {
		t.Fatalf("agente sem conversas: %v", body)
	}
	if body["conversations"] == nil {
		t.Fatal("conversations deve ser [] e não null")
	}
	// Sem ninguém ao vivo, a lista "só ao vivo" é vazia.
	e.rt.Live().End(f.live.ID, "completed", "caller_hangup")
	_, body = e.elGet(t, q, e.xi(e.tokenA))
	if len(elItems(t, body, "conversations")) != 0 {
		t.Fatalf("depois do fim: %v", body)
	}
	// Agora ela é "done" no banco? Não: a linha continua active e o hub não a tem -> failed.
	_, body = e.elGet(t, "/v1/convai/conversations?page_size=1", e.xi(e.tokenA))
	if it := elItems(t, body, "conversations")[0]; it["conversation_id"] != enc(f.live) || it["status"] != "failed" {
		t.Fatalf("fora do hub: %v", it)
	}
	// A outra organização vê só a dela.
	if _, body = e.elGet(t, "/v1/convai/conversations", e.xi(e.tokenA)); strings.Contains(fmt.Sprint(body), enc(f.other)) {
		t.Fatal("vazou conversa de outra organização")
	}
}

func TestELListPagination(t *testing.T) {
	e := newLiveEnv(t)
	f := e.elFixture(t)
	enc := func(c store.Conversation) string { return ids.Encode(ids.Conversation, c.ID) }
	var got []string
	cursor := ""
	for page := 0; page < 10; page++ {
		path := "/v1/convai/conversations?page_size=2"
		if cursor != "" {
			path += "&cursor=" + cursor
		}
		code, body := e.elGet(t, path, e.xi(e.tokenRW))
		if code != 200 {
			t.Fatalf("%d %v", code, body)
		}
		items := elItems(t, body, "conversations")
		if len(items) > 2 {
			t.Fatalf("página grande demais: %d", len(items))
		}
		got = append(got, convIDs(items)...)
		if body["has_more"] == false {
			if body["next_cursor"] != nil {
				t.Fatalf("última página com cursor: %v", body)
			}
			break
		}
		next, _ := body["next_cursor"].(string)
		if next == "" {
			t.Fatalf("has_more sem cursor: %v", body)
		}
		cursor = next
	}
	want := []string{enc(f.live), enc(f.orphan), enc(f.failed), enc(f.web), enc(f.done)}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("paginação:\n%v\n%v", got, want)
	}
	if code, body := e.elGet(t, "/v1/convai/conversations?cursor=lixo", e.xi(e.tokenA)); code != 422 || body["detail"] == nil {
		t.Fatalf("cursor inválido: %d %v", code, body)
	}
	// page_size fora da faixa vira o limite mais próximo (não derruba o console).
	if code, _ := e.elGet(t, "/v1/convai/conversations?page_size=9999", e.xi(e.tokenA)); code != 200 {
		t.Fatalf("page_size grande: %d", code)
	}
}

func TestELListAgents(t *testing.T) {
	e := newLiveEnv(t)
	ctx := context.Background()
	for _, n := range []string{"Beta", "alfa", "Zeta"} {
		if _, err := e.st.CreateAgent(ctx, e.orgA.ID, n, "d", "fake", "m1", "v1"); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := e.st.CreateAgent(ctx, e.orgB.ID, "Agente da B", "d", "fake", "m1", "v1"); err != nil {
		t.Fatal(err)
	}
	c := e.elConv(t, e.orgA, e.agentA.ID, "web", "", "", "completed")

	var names []string
	var calls = map[string]any{}
	cursor := ""
	for page := 0; page < 5; page++ {
		path := "/v1/convai/agents?page_size=2"
		if cursor != "" {
			path += "&cursor=" + cursor
		}
		code, body := e.elGet(t, path, e.xi(e.tokenA))
		if code != 200 {
			t.Fatalf("%d %v", code, body)
		}
		for _, a := range elItems(t, body, "agents") {
			if !strings.HasPrefix(a["agent_id"].(string), "agent_") {
				t.Fatalf("agent_id sem prefixo: %v", a)
			}
			names = append(names, a["name"].(string))
			calls[a["name"].(string)] = a["last_call_time_unix_secs"]
		}
		if body["has_more"] == false {
			break
		}
		cursor = body["next_cursor"].(string)
	}
	if fmt.Sprint(names) != "[Agente Ao Vivo alfa Beta Zeta]" {
		t.Fatalf("nomes: %v", names)
	}
	if calls["Agente Ao Vivo"] != float64(c.StartedAt.Unix()) || calls["alfa"] != nil {
		t.Fatalf("last_call_time_unix_secs: %v", calls)
	}
	if code, _ := e.elGet(t, "/v1/convai/agents?cursor=lixo", e.xi(e.tokenA)); code != 422 {
		t.Fatalf("cursor inválido: %d", code)
	}
}

func TestELConversationDetailEnded(t *testing.T) {
	e := newLiveEnv(t)
	f := e.elFixture(t)
	for _, ev := range []struct {
		typ string
		p   map[string]any
	}{
		{"tool_call", map[string]any{"id": "r1", "name": "saldo", "args": map[string]any{"cpf": "1"}}},
		{"tool_result", map[string]any{"name": "saldo", "status": "success"}},
		{"agent_transcript", map[string]any{"text": "O saldo é 10."}},
	} {
		e.elEvent(t, e.orgA, f.done.ID, ev.typ, ev.p)
	}
	for _, id := range []string{ids.Encode(ids.Conversation, f.done.ID), f.done.ID} { // prefixado e UUID
		code, body := e.elGet(t, "/v1/convai/conversations/"+id, e.xi(e.tokenA))
		if code != 200 {
			t.Fatalf("%d %v", code, body)
		}
		if body["conversation_id"] != ids.Encode(ids.Conversation, f.done.ID) || body["agent_id"] != ids.Encode(ids.Agent, e.agentA.ID) ||
			body["agent_name"] != "Agente Ao Vivo" || body["status"] != "done" || body["environment"] != "production" {
			t.Fatalf("topo: %v", body)
		}
		turns := elItems(t, body, "transcript")
		if len(turns) != 5 || turns[0]["role"] != "user" || turns[0]["message"] != "oi" || turns[1]["role"] != "agent" ||
			turns[1]["message"] != "olá tudo bem" || turns[2]["role"] != "user" || turns[3]["message"] != "" || turns[4]["message"] != "O saldo é 10." {
			t.Fatalf("transcript: %v", turns)
		}
		if _, ok := turns[0]["time_in_call_secs"].(float64); !ok {
			t.Fatalf("time_in_call_secs: %v", turns[0])
		}
		meta := body["metadata"].(map[string]any)
		cost := meta["cost_fiat"].(map[string]any)
		phone := meta["phone_call"].(map[string]any)
		if meta["start_time_unix_secs"] != float64(f.done.StartedAt.Unix()) || meta["call_duration_secs"] != float64(65) ||
			cost["amount"] != 0.1234 || cost["currency"] != "BRL" || meta["termination_reason"] != "caller_hangup" ||
			meta["conversation_initiation_source"] != "sip_trunk" ||
			phone["type"] != "sip_trunking" || phone["direction"] != "inbound" || phone["external_number"] != "+5511999990001" ||
			phone["agent_number"] != f.done.ToNumber || phone["call_sid"] != nil {
			t.Fatalf("metadata: %v", meta)
		}
		an := body["analysis"].(map[string]any)
		if an["call_successful"] != "success" || an["transcript_summary"] != "Cliente pediu saldo." ||
			an["evaluation_criteria_results"] == nil || an["data_collection_results"] == nil {
			t.Fatalf("analysis: %v", an)
		}
		vars := body["conversation_initiation_client_data"].(map[string]any)["dynamic_variables"].(map[string]any)
		if vars["cliente"] != "Maria" {
			t.Fatalf("dynamic_variables: %v", vars)
		}
		if body["user_message_count"] != float64(2) || body["agent_message_count"] != float64(2) {
			t.Fatalf("contagens: %v %v", body["user_message_count"], body["agent_message_count"])
		}
	}
	// A ferramenta fica numa fala do agente sem texto (o usuário falou por último).
	_, body := e.elGet(t, "/v1/convai/conversations/"+ids.Encode(ids.Conversation, f.done.ID), e.xi(e.tokenA))
	turns := elItems(t, body, "transcript")
	var tool map[string]any
	for _, tn := range turns {
		if calls := tn["tool_calls"].([]any); len(calls) > 0 {
			tool = tn
		}
	}
	if tool == nil {
		t.Fatalf("sem tool_calls: %v", turns)
	}
	tc := tool["tool_calls"].([]any)[0].(map[string]any)
	tr := tool["tool_results"].([]any)[0].(map[string]any)
	if tc["request_id"] != "r1" || tc["tool_name"] != "saldo" || tc["params_as_json"] != `{"cpf":"1"}` ||
		tr["request_id"] != "r1" || tr["tool_name"] != "saldo" || tr["result_value"] != "success" || tr["is_error"] != false {
		t.Fatalf("ferramenta: %v / %v", tc, tr)
	}

	// Sem análise gravada: unknown. Web não tem phone_call. Órfã: failed.
	_, body = e.elGet(t, "/v1/convai/conversations/"+ids.Encode(ids.Conversation, f.web.ID), e.xi(e.tokenA))
	if body["analysis"].(map[string]any)["call_successful"] != "unknown" || body["metadata"].(map[string]any)["phone_call"] != nil ||
		body["metadata"].(map[string]any)["conversation_initiation_source"] != "web" || len(elItems(t, body, "transcript")) != 0 {
		t.Fatalf("web: %v", body)
	}
	if _, body = e.elGet(t, "/v1/convai/conversations/"+ids.Encode(ids.Conversation, f.orphan.ID), e.xi(e.tokenA)); body["status"] != "failed" {
		t.Fatalf("órfã: %v", body["status"])
	}
}

func TestELConversationDetailNotFound(t *testing.T) {
	e := newLiveEnv(t)
	f := e.elFixture(t)
	for name, id := range map[string]string{
		"inexistente": ids.Encode(ids.Conversation, newUUID()), "outra org (banco)": ids.Encode(ids.Conversation, f.other.ID),
		"outra org (ao vivo)": ids.Encode(ids.Conversation, e.convB), "lixo": "conv_lixo", "texto": "abc",
	} {
		code, body := e.elGet(t, "/v1/convai/conversations/"+id, e.xi(e.tokenA))
		detail, _ := body["detail"].(map[string]any)
		if code != 404 || detail["status"] != "conversation_not_found" || detail["message"] == "" {
			t.Fatalf("%s: %d %v", name, code, body)
		}
	}
}

func TestELConversationDetailLiveComesFromHub(t *testing.T) {
	e := newLiveEnv(t)
	f := e.elFixture(t)
	hub := e.rt.Live()
	// Os eventos só existem na memória do hub: a resposta não pode depender da leitura de eventos do banco.
	hub.Publish(f.live.ID, "caller_transcript", map[string]string{"text": "Quero falar"})
	hub.Publish(f.live.ID, "caller_transcript", map[string]string{"text": " com o financeiro"})
	hub.Publish(f.live.ID, "agent_transcript", map[string]string{"text": "Claro, um instante."})
	hub.Publish(f.live.ID, "tool_call", map[string]any{"id": "x1", "name": "buscar", "args": map[string]any{}})

	code, body := e.elGet(t, "/v1/convai/conversations/"+ids.Encode(ids.Conversation, f.live.ID), e.xi(e.tokenA))
	if code != 200 || body["status"] != "in-progress" || body["agent_name"] != "Agente Ao Vivo" || body["environment"] != "production" {
		t.Fatalf("%d %v", code, body)
	}
	turns := elItems(t, body, "transcript")
	if len(turns) != 2 || turns[0]["role"] != "user" || turns[0]["message"] != "Quero falar com o financeiro" ||
		turns[1]["message"] != "Claro, um instante." || len(turns[1]["tool_calls"].([]any)) != 1 {
		t.Fatalf("transcrição do hub: %v", turns)
	}
	meta := body["metadata"].(map[string]any)
	phone := meta["phone_call"].(map[string]any)
	if meta["conversation_initiation_source"] != "twilio" || phone["type"] != "twilio" || phone["direction"] != "inbound" ||
		phone["external_number"] != "+5511999990004" || meta["call_duration_secs"].(float64) > 30 || meta["cost_fiat"] != nil {
		t.Fatalf("metadata ao vivo: %v", meta)
	}
	// call_successful vazio: o console mostra o status em andamento.
	if an := body["analysis"].(map[string]any); an["call_successful"] != nil || an["transcript_summary"] != "" {
		t.Fatalf("analysis ao vivo: %v", an)
	}
	if vars := body["conversation_initiation_client_data"].(map[string]any)["dynamic_variables"].(map[string]any); vars["cliente"] != "Maria" {
		t.Fatalf("variáveis: %v", vars)
	}
	// Chamada que só existe no hub (sem linha no banco, como a do ambiente de teste) também responde.
	if code, body = e.elGet(t, "/v1/convai/conversations/"+ids.Encode(ids.Conversation, e.convA), e.xi(e.tokenA)); code != 200 || body["status"] != "in-progress" {
		t.Fatalf("só no hub: %d %v", code, body)
	}
}

func TestELRoutesAreOutsideTheMCPAndTheIDBoundary(t *testing.T) {
	for _, p := range []string{"/v1/user", "/v1/convai/conversations", "/v1/convai/conversations/conv_x/monitor", "/v1/convai/agents"} {
		if mcpPathAllowed(p) {
			t.Fatalf("o MCP não pode chamar %s", p)
		}
	}
	for _, r := range apiCatalog {
		if strings.HasPrefix(r.Path, "/v1/") {
			t.Fatalf("rota /v1 no catálogo do MCP: %v", r)
		}
	}
	// Os ids saem prefixados mesmo sem passar pelo idBoundary; X-ID-Format: uuid não os altera (a API é fixa).
	e := newLiveEnv(t)
	f := e.elFixture(t)
	_, body := e.elGet(t, "/v1/convai/conversations", map[string]string{"xi-api-key": e.tokenA, "X-ID-Format": "uuid"})
	if id := elItems(t, body, "conversations")[0]["conversation_id"]; id != ids.Encode(ids.Conversation, f.live.ID) {
		t.Fatalf("id: %v", id)
	}
}

func TestELListStartingCallIsInitiated(t *testing.T) {
	e := newLiveEnv(t)
	c := e.elConv(t, e.orgA, e.agentA.ID, "inbound", "+5511999990009", "+551130000000", "active")
	e.rt.Live().Register(e.orgA.ID, runtime.LiveCall{ConversationID: c.ID, AgentID: e.agentA.ID, Direction: "inbound", Channel: "jambonz", Status: "starting", StartedAt: c.StartedAt})
	t.Cleanup(func() { e.rt.Live().End(c.ID, "failed", "") })
	_, body := e.elGet(t, "/v1/convai/conversations?exclude_statuses=failed&exclude_statuses=done", e.xi(e.tokenA))
	items := elItems(t, body, "conversations")
	if len(items) != 1 || items[0]["status"] != "initiated" || items[0]["conversation_initiation_source"] != "sip_trunk" {
		t.Fatalf("iniciando: %v", items)
	}
	// O console exclui "initiated" para listar só as em andamento: a chamada iniciando some.
	_, body = e.elGet(t, "/v1/convai/conversations?exclude_statuses=failed&exclude_statuses=done&exclude_statuses=initiated", e.xi(e.tokenA))
	if len(elItems(t, body, "conversations")) != 0 {
		t.Fatalf("exclude initiated: %v", body)
	}
	// Quando a sessão fica ativa, passa a in-progress.
	e.rt.Live().SetStatus(c.ID, "active")
	_, body = e.elGet(t, "/v1/convai/conversations?exclude_statuses=failed&exclude_statuses=done&exclude_statuses=initiated", e.xi(e.tokenA))
	if items := elItems(t, body, "conversations"); len(items) != 1 || items[0]["status"] != "in-progress" {
		t.Fatalf("ativa: %v", items)
	}
}
