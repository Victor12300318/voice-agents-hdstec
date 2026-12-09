package api

import (
	"context"
	"net/http"
	"testing"

	"voiceagent/internal/store"
)

type meResp struct {
	UserID              string `json:"user_id"`
	Email               string `json:"email"`
	Role                string `json:"role"`
	CanCreateWorkspaces bool   `json:"can_create_workspaces"`
	Organization        struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	} `json:"organization"`
}

type membersResp struct {
	Members []struct {
		UserID           string `json:"user_id"`
		Email            string `json:"email"`
		Role             string `json:"role"`
		CanResetPassword bool   `json:"can_reset_password"`
	} `json:"members"`
	Invites []struct {
		ID    string `json:"id"`
		Email string `json:"email"`
	} `json:"invites"`
}

type inviteResp struct {
	Invite struct {
		ID string `json:"id"`
	} `json:"invite"`
	LinkToken string `json:"link_token"`
}

func login(t *testing.T, base, email, pw string) *client {
	t.Helper()
	c := newClient(t, base)
	if code := c.do("POST", "/api/auth/login", map[string]string{"email": email, "password": pw}, nil); code != http.StatusOK {
		t.Fatalf("login %s: %d", email, code)
	}
	return c
}

// invite convida o e-mail para o workspace atual de admin e devolve o valor do link.
func invite(t *testing.T, admin *client, email, role string) inviteResp {
	t.Helper()
	var out inviteResp
	if code := admin.do("POST", "/api/workspace/invites", map[string]string{"email": email, "role": role}, &out); code != http.StatusCreated {
		t.Fatalf("convidar %s: %d", email, code)
	}
	if len(out.LinkToken) != 64 {
		t.Fatalf("link do convite com tamanho %d", len(out.LinkToken))
	}
	return out
}

func memberID(t *testing.T, c *client, email string) string {
	t.Helper()
	var list membersResp
	if code := c.do("GET", "/api/workspace/members", nil, &list); code != http.StatusOK {
		t.Fatalf("listar membros: %d", code)
	}
	for _, m := range list.Members {
		if m.Email == email {
			return m.UserID
		}
	}
	t.Fatalf("%s não está entre os membros", email)
	return ""
}

func TestInviteMemberRolesAndRemoval(t *testing.T) {
	ts, st := newTestServer(t)
	sfx := randSuffix()
	adminEmail, memberEmail := "adm-"+sfx+"@test.local", "mem-"+sfx+"@test.local"
	createOrg(t, st, "WS "+sfx, adminEmail, "senha-admin-1")
	admin := login(t, ts.URL, adminEmail, "senha-admin-1")

	var me meResp
	admin.do("GET", "/api/auth/me", nil, &me)
	if me.Role != store.RoleAdmin || !me.CanCreateWorkspaces {
		t.Fatalf("o primeiro usuário deveria ser admin e poder criar workspaces: %+v", me)
	}
	var agent store.Agent
	if code := admin.do("POST", "/api/agents", map[string]string{"name": "Agente " + sfx}, &agent); code != http.StatusCreated {
		t.Fatalf("criar agente: %d", code)
	}

	inv := invite(t, admin, memberEmail, store.RoleMember)

	// O link mostra o workspace e o e-mail, sem login.
	anon := newClient(t, ts.URL)
	var info struct {
		WorkspaceName string `json:"workspace_name"`
		Email         string `json:"email"`
		AccountExists bool   `json:"account_exists"`
	}
	if code := anon.do("POST", "/api/invites/lookup", map[string]string{"token": inv.LinkToken}, &info); code != http.StatusOK {
		t.Fatalf("consultar convite: %d", code)
	}
	if info.WorkspaceName != "WS "+sfx || info.Email != memberEmail || info.AccountExists {
		t.Fatalf("dados do convite: %+v", info)
	}
	if code := anon.do("POST", "/api/invites/accept", map[string]string{"token": inv.LinkToken, "password": "curta"}, nil); code != http.StatusBadRequest {
		t.Fatalf("senha curta: esperado 400, veio %d", code)
	}
	member := newClient(t, ts.URL)
	if code := member.do("POST", "/api/invites/accept", map[string]string{"token": inv.LinkToken, "name": "Membro", "password": "senha-membro-1"}, nil); code != http.StatusOK {
		t.Fatalf("aceitar convite: %d", code)
	}
	if code := anon.do("POST", "/api/invites/accept", map[string]string{"token": inv.LinkToken, "password": "senha-membro-1"}, nil); code != http.StatusNotFound {
		t.Fatalf("convite usado duas vezes: esperado 404, veio %d", code)
	}

	// O membro entra no mesmo workspace e trabalha nos agentes dele.
	var mme meResp
	member.do("GET", "/api/auth/me", nil, &mme)
	if mme.Role != store.RoleMember || mme.CanCreateWorkspaces || mme.Organization.ID != me.Organization.ID {
		t.Fatalf("membro: %+v", mme)
	}
	if code := member.do("GET", "/api/agents/"+agent.ID, nil, nil); code != http.StatusOK {
		t.Fatalf("membro lendo agente do workspace: %d", code)
	}

	// O que é gestão do workspace fica com o administrador.
	for _, tc := range []struct {
		method, path string
		body         any
	}{
		{"GET", "/api/tokens", nil},
		{"POST", "/api/tokens", map[string]string{"name": "x"}},
		{"POST", "/api/secrets", map[string]string{"name": "x", "value": "y"}},
		{"GET", "/api/integrations/langfuse", nil},
		{"POST", "/api/workspace/invites", map[string]string{"email": "z-" + sfx + "@test.local"}},
		{"PUT", "/api/workspace", map[string]string{"name": "Outro nome"}},
		{"DELETE", "/api/workspace/members/" + me.UserID, nil},
		{"PUT", "/api/workspace/members/" + mme.UserID, map[string]string{"role": "admin"}},
	} {
		if code := member.do(tc.method, tc.path, tc.body, nil); code != http.StatusForbidden {
			t.Errorf("membro em %s %s: esperado 403, veio %d", tc.method, tc.path, code)
		}
	}
	if code := member.do("POST", "/api/workspaces", map[string]string{"name": "Novo"}, nil); code != http.StatusForbidden {
		t.Errorf("membro criando workspace: esperado 403, veio %d", code)
	}
	var seen membersResp
	if code := member.do("GET", "/api/workspace/members", nil, &seen); code != http.StatusOK || len(seen.Members) != 2 || len(seen.Invites) != 0 {
		t.Fatalf("membro listando membros: %d %+v", code, seen)
	}

	// Único administrador não pode ser rebaixado nem removido.
	if code := admin.do("PUT", "/api/workspace/members/"+me.UserID, map[string]string{"role": "member"}, nil); code != http.StatusConflict {
		t.Errorf("rebaixar o único admin: esperado 409, veio %d", code)
	}
	if code := admin.do("DELETE", "/api/workspace/members/"+me.UserID, nil, nil); code != http.StatusBadRequest {
		t.Errorf("remover a si mesmo: esperado 400, veio %d", code)
	}
	if code := admin.do("POST", "/api/workspace/invites", map[string]string{"email": memberEmail}, nil); code != http.StatusConflict {
		t.Errorf("convidar quem já é membro: esperado 409, veio %d", code)
	}

	// Promovido, o membro passa a administrar e criar tokens; removido, perde o acesso na hora
	// (a sessão dele continua no Redis) e o token que criou é revogado.
	if code := admin.do("PUT", "/api/workspace/members/"+mme.UserID, map[string]string{"role": "admin"}, nil); code != http.StatusNoContent {
		t.Fatalf("promover membro: %d", code)
	}
	var tok struct {
		Token string `json:"token"`
	}
	if code := member.do("POST", "/api/tokens", map[string]any{"name": "tok " + sfx}, &tok); code != http.StatusCreated {
		t.Fatalf("membro promovido criando token: %d", code)
	}
	if _, err := st.APITokenByValue(context.Background(), tok.Token); err != nil {
		t.Fatalf("token recém-criado deveria valer: %v", err)
	}
	var removed struct {
		TokensRevoked int `json:"tokens_revoked"`
	}
	if code := admin.do("DELETE", "/api/workspace/members/"+mme.UserID, nil, &removed); code != http.StatusOK || removed.TokensRevoked != 1 {
		t.Fatalf("remover membro: %d, tokens revogados %d", code, removed.TokensRevoked)
	}
	if code := member.do("GET", "/api/agents", nil, nil); code != http.StatusUnauthorized {
		t.Fatalf("membro removido: esperado 401, veio %d", code)
	}
	if _, err := st.APITokenByValue(context.Background(), tok.Token); err == nil {
		t.Fatal("o token do membro removido continuou valendo")
	}
	// A conta continua existindo, mas sem workspace não entra.
	again := newClient(t, ts.URL)
	if code := again.do("POST", "/api/auth/login", map[string]string{"email": memberEmail, "password": "senha-membro-1"}, nil); code != http.StatusForbidden {
		t.Fatalf("login sem workspace: esperado 403, veio %d", code)
	}
}

func TestWorkspacesSwitchAndIsolation(t *testing.T) {
	ts, st := newTestServer(t)
	sfx := randSuffix()
	email := "own-" + sfx + "@test.local"
	createOrg(t, st, "Primeiro "+sfx, email, "senha-dono-1")
	owner := login(t, ts.URL, email, "senha-dono-1")

	var first meResp
	owner.do("GET", "/api/auth/me", nil, &first)
	var agent store.Agent
	if code := owner.do("POST", "/api/agents", map[string]string{"name": "Do primeiro " + sfx}, &agent); code != http.StatusCreated {
		t.Fatalf("criar agente: %d", code)
	}

	// Criar um workspace já entra nele, e ele começa vazio.
	var created struct {
		Organization struct {
			ID string `json:"id"`
		} `json:"organization"`
	}
	if code := owner.do("POST", "/api/workspaces", map[string]string{"name": "Segundo " + sfx}, &created); code != http.StatusCreated {
		t.Fatalf("criar workspace: %d", code)
	}
	var second meResp
	owner.do("GET", "/api/auth/me", nil, &second)
	if second.Organization.ID != created.Organization.ID || second.Organization.ID == first.Organization.ID || second.Role != store.RoleAdmin {
		t.Fatalf("depois de criar, deveria estar no workspace novo como admin: %+v", second)
	}
	if code := owner.do("GET", "/api/agents/"+agent.ID, nil, nil); code != http.StatusNotFound {
		t.Fatalf("agente do primeiro workspace visto do segundo: esperado 404, veio %d", code)
	}

	var list struct {
		Workspaces []struct {
			ID   string `json:"id"`
			Role string `json:"role"`
		} `json:"workspaces"`
		Current struct {
			OrganizationID string `json:"organization_id"`
		} `json:"current"`
	}
	if code := owner.do("GET", "/api/workspaces", nil, &list); code != http.StatusOK || len(list.Workspaces) != 2 || list.Current.OrganizationID != second.Organization.ID {
		t.Fatalf("listar workspaces: %d %+v", code, list)
	}

	if code := owner.do("POST", "/api/workspaces/switch", map[string]string{"organization_id": first.Organization.ID}, nil); code != http.StatusOK {
		t.Fatalf("voltar ao primeiro workspace: %d", code)
	}
	if code := owner.do("GET", "/api/agents/"+agent.ID, nil, nil); code != http.StatusOK {
		t.Fatalf("agente depois de voltar: %d", code)
	}

	// Não dá para entrar em workspace alheio.
	otherEmail := "oth-" + sfx + "@test.local"
	createOrg(t, st, "Alheio "+sfx, otherEmail, "senha-outro-1")
	other := login(t, ts.URL, otherEmail, "senha-outro-1")
	var otherMe meResp
	other.do("GET", "/api/auth/me", nil, &otherMe)
	if code := owner.do("POST", "/api/workspaces/switch", map[string]string{"organization_id": otherMe.Organization.ID}, nil); code != http.StatusNotFound {
		t.Fatalf("entrar em workspace alheio: esperado 404, veio %d", code)
	}
	if code := owner.do("GET", "/api/agents/"+agent.ID, nil, nil); code != http.StatusOK {
		t.Fatalf("a sessão deveria continuar no primeiro workspace: %d", code)
	}

	// O próximo login abre no último workspace usado.
	owner.do("POST", "/api/workspaces/switch", map[string]string{"organization_id": second.Organization.ID}, nil)
	relog := login(t, ts.URL, email, "senha-dono-1")
	var after meResp
	relog.do("GET", "/api/auth/me", nil, &after)
	if after.Organization.ID != second.Organization.ID {
		t.Fatalf("login deveria abrir no último workspace usado")
	}
}

func TestInviteExistingAccountAndPasswordRules(t *testing.T) {
	ts, st := newTestServer(t)
	sfx := randSuffix()
	aEmail, bEmail, userEmail := "a-"+sfx+"@test.local", "b-"+sfx+"@test.local", "u-"+sfx+"@test.local"
	createOrg(t, st, "A "+sfx, aEmail, "senha-a-12345")
	createOrg(t, st, "B "+sfx, bEmail, "senha-b-12345")
	adminA := login(t, ts.URL, aEmail, "senha-a-12345")
	adminB := login(t, ts.URL, bEmail, "senha-b-12345")

	// A convida uma pessoa nova, que cria a conta.
	invA := invite(t, adminA, userEmail, store.RoleMember)
	user := newClient(t, ts.URL)
	if code := user.do("POST", "/api/invites/accept", map[string]string{"token": invA.LinkToken, "password": "senha-user-1"}, nil); code != http.StatusOK {
		t.Fatalf("aceitar convite de A: %d", code)
	}
	userID := memberID(t, adminA, userEmail)

	// Enquanto a conta só existe em A, o admin de A pode gerar um link de senha.
	var link struct {
		LinkToken string `json:"link_token"`
	}
	if code := adminA.do("POST", "/api/workspace/members/"+userID+"/password-link", nil, &link); code != http.StatusCreated {
		t.Fatalf("link de senha: %d", code)
	}
	fresh := newClient(t, ts.URL)
	if code := fresh.do("POST", "/api/password-links/use", map[string]string{"token": link.LinkToken, "password": "senha-user-2"}, nil); code != http.StatusOK {
		t.Fatalf("usar link de senha: %d", code)
	}
	if code := fresh.do("POST", "/api/password-links/use", map[string]string{"token": link.LinkToken, "password": "senha-user-3"}, nil); code != http.StatusNotFound {
		t.Fatalf("link de senha usado duas vezes: esperado 404, veio %d", code)
	}
	// A sessão aberta antes da troca de senha cai; a senha antiga não entra mais.
	if code := user.do("GET", "/api/auth/me", nil, nil); code != http.StatusUnauthorized {
		t.Fatalf("sessão antiga depois da troca de senha: esperado 401, veio %d", code)
	}
	if code := newClient(t, ts.URL).do("POST", "/api/auth/login", map[string]string{"email": userEmail, "password": "senha-user-1"}, nil); code != http.StatusUnauthorized {
		t.Fatalf("senha antiga: esperado 401, veio %d", code)
	}

	// B convida a mesma pessoa: o convite não cria senha nova, exige a da conta.
	invB := invite(t, adminB, userEmail, store.RoleAdmin)
	var info struct {
		AccountExists bool `json:"account_exists"`
	}
	newClient(t, ts.URL).do("POST", "/api/invites/lookup", map[string]string{"token": invB.LinkToken}, &info)
	if !info.AccountExists {
		t.Fatal("o convite deveria avisar que a conta já existe")
	}
	if code := newClient(t, ts.URL).do("POST", "/api/invites/accept", map[string]string{"token": invB.LinkToken, "password": "senha-do-admin-b"}, nil); code != http.StatusUnauthorized {
		t.Fatalf("aceitar com senha errada: esperado 401, veio %d", code)
	}
	joined := newClient(t, ts.URL)
	if code := joined.do("POST", "/api/invites/accept", map[string]string{"token": invB.LinkToken, "password": "senha-user-2"}, nil); code != http.StatusOK {
		t.Fatalf("aceitar convite de B com a senha da conta: %d", code)
	}
	var jme meResp
	joined.do("GET", "/api/auth/me", nil, &jme)
	if jme.Role != store.RoleAdmin {
		t.Fatalf("em B a pessoa deveria ser admin: %+v", jme)
	}

	// Agora a conta está em dois workspaces: nenhum dos dois admins, sozinho, troca a senha dela.
	for name, c := range map[string]*client{"A": adminA, "B": adminB} {
		if code := c.do("POST", "/api/workspace/members/"+userID+"/password-link", nil, nil); code != http.StatusForbidden {
			t.Errorf("admin de %s gerando link de senha de conta em dois workspaces: esperado 403, veio %d", name, code)
		}
	}
	// E um admin não gera link para quem não é do workspace dele.
	bID := memberID(t, adminB, bEmail)
	if code := adminA.do("POST", "/api/workspace/members/"+bID+"/password-link", nil, nil); code != http.StatusNotFound {
		t.Errorf("link de senha para conta de fora: esperado 404, veio %d", code)
	}

	// Trocar a própria senha exige a atual e mantém quem trocou logado.
	if code := joined.do("POST", "/api/auth/password", map[string]string{"current_password": "errada", "new_password": "senha-user-9"}, nil); code != http.StatusForbidden {
		t.Fatalf("troca com senha atual errada: esperado 403, veio %d", code)
	}
	if code := joined.do("POST", "/api/auth/password", map[string]string{"current_password": "senha-user-2", "new_password": "senha-user-9"}, nil); code != http.StatusNoContent {
		t.Fatalf("trocar a própria senha: %d", code)
	}
	if code := joined.do("GET", "/api/auth/me", nil, nil); code != http.StatusOK {
		t.Fatalf("quem trocou a senha deveria continuar logado: %d", code)
	}
	if code := fresh.do("GET", "/api/auth/me", nil, nil); code != http.StatusUnauthorized {
		t.Fatalf("a outra sessão da conta deveria cair: %d", code)
	}

	// Convite cancelado não vale.
	inv := invite(t, adminA, "x-"+sfx+"@test.local", store.RoleMember)
	if code := adminA.do("DELETE", "/api/workspace/invites/"+inv.Invite.ID, nil, nil); code != http.StatusNoContent {
		t.Fatalf("cancelar convite: %d", code)
	}
	if code := newClient(t, ts.URL).do("POST", "/api/invites/lookup", map[string]string{"token": inv.LinkToken}, nil); code != http.StatusNotFound {
		t.Fatalf("convite cancelado: esperado 404, veio %d", code)
	}
}

// Duas pessoas do mesmo workspace editando um agente versionado enxergam o mesmo rascunho: quem
// abre depois vê o que o outro salvou, e publicar leva a última versão salva, não uma cópia
// antiga de quem publica.
func TestVersionedDraftIsSharedBetweenMembers(t *testing.T) {
	ts, st := newTestServer(t)
	sfx := randSuffix()
	aEmail, bEmail := "da-"+sfx+"@test.local", "db-"+sfx+"@test.local"
	createOrg(t, st, "Draft "+sfx, aEmail, "senha-a-12345")
	a := login(t, ts.URL, aEmail, "senha-a-12345")
	inv := invite(t, a, bEmail, store.RoleMember)
	b := newClient(t, ts.URL)
	if code := b.do("POST", "/api/invites/accept", map[string]string{"token": inv.LinkToken, "password": "senha-b-12345"}, nil); code != http.StatusOK {
		t.Fatalf("aceitar convite: %d", code)
	}

	type detail struct {
		ID           string `json:"id"`
		SystemPrompt string `json:"system_prompt"`
	}
	var d detail
	if code := a.do("POST", "/api/agents", map[string]string{"name": "Versionado " + sfx}, &d); code != http.StatusCreated {
		t.Fatalf("criar agente: %d", code)
	}
	id := d.ID
	body := func(prompt string) map[string]any {
		return map[string]any{
			"name": "Versionado " + sfx, "description": "", "active": true, "provider": "fake", "model": "m1", "voice": "v1",
			"language": "pt-BR", "timezone": "America/Sao_Paulo", "system_prompt": prompt, "first_message": "Olá.",
			"first_message_interruptible": false, "max_duration_seconds": 300, "recording_enabled": true,
			"variables": []any{}, "initiation_webhook_url": "", "initiation_webhook_timeout_ms": 2000,
			"system_tools": []string{"encerrar_conversa"},
		}
	}
	if code := a.do("PUT", "/api/agents/"+id, body("prompt inicial"), nil); code != http.StatusOK {
		t.Fatalf("salvar: %d", code)
	}
	if code := a.do("POST", "/api/agents/"+id+"/versioning/enable", nil, nil); code >= 300 {
		t.Fatalf("ligar versões: %d", code)
	}
	prompt := func(c *client) string {
		var out detail
		if code := c.do("GET", "/api/agents/"+id+"?branch_id=Main", nil, &out); code != http.StatusOK {
			t.Fatalf("ler agente: %d", code)
		}
		return out.SystemPrompt
	}

	if code := a.do("PUT", "/api/agents/"+id+"?branch_id=Main", body("edição de A"), nil); code != http.StatusOK {
		t.Fatalf("A salvando: %d", code)
	}
	if got := prompt(b); got != "edição de A" {
		t.Fatalf("B deveria ver o que A salvou, viu %q", got)
	}
	if code := b.do("PUT", "/api/agents/"+id+"?branch_id=Main", body("edição de B"), nil); code != http.StatusOK {
		t.Fatalf("B salvando: %d", code)
	}
	if got := prompt(a); got != "edição de B" {
		t.Fatalf("A deveria ver o que B salvou depois, viu %q", got)
	}
	if code := a.do("POST", "/api/agents/"+id+"/publish", map[string]string{"branch_id": "Main"}, nil); code != http.StatusCreated {
		t.Fatalf("A publicando: %d", code)
	}
	for name, c := range map[string]*client{"A": a, "B": b} {
		if got := prompt(c); got != "edição de B" {
			t.Fatalf("depois de publicar, %s deveria ver a última edição salva, viu %q", name, got)
		}
	}
}

// Criar workspace gasta as chaves de voz da plataforma: a permissão só é concedida por quem a
// tem, e ninguém muda a própria.
func TestCreateWorkspacePermissionAndWorkspaceSettings(t *testing.T) {
	ts, st := newTestServer(t)
	sfx := randSuffix()
	ownerEmail, adminEmail, thirdEmail := "ow-"+sfx+"@test.local", "ad-"+sfx+"@test.local", "th-"+sfx+"@test.local"
	createOrg(t, st, "Perm "+sfx, ownerEmail, "senha-dono-123")
	owner := login(t, ts.URL, ownerEmail, "senha-dono-123")
	accept := func(email, role, pw string) *client {
		t.Helper()
		inv := invite(t, owner, email, role)
		c := newClient(t, ts.URL)
		if code := c.do("POST", "/api/invites/accept", map[string]string{"token": inv.LinkToken, "password": pw}, nil); code != http.StatusOK {
			t.Fatalf("aceitar convite de %s: %d", email, code)
		}
		return c
	}
	admin := accept(adminEmail, store.RoleAdmin, "senha-admin-123")
	accept(thirdEmail, store.RoleMember, "senha-third-123")
	ownerID, adminID, thirdID := memberID(t, owner, ownerEmail), memberID(t, owner, adminEmail), memberID(t, owner, thirdEmail)

	// Administrador convidado não cria workspaces nem concede a permissão a ninguém.
	if code := admin.do("POST", "/api/workspaces", map[string]string{"name": "Não pode"}, nil); code != http.StatusForbidden {
		t.Errorf("admin sem a permissão criando workspace: esperado 403, veio %d", code)
	}
	for name, id := range map[string]string{"outro membro": thirdID, "si mesmo": adminID} {
		if code := admin.do("PUT", "/api/workspace/members/"+id, map[string]any{"can_create_workspaces": true}, nil); code != http.StatusForbidden {
			t.Errorf("admin sem a permissão concedendo a %s: esperado 403, veio %d", name, code)
		}
	}
	// Quem tem a permissão não tira (nem muda) a própria.
	if code := owner.do("PUT", "/api/workspace/members/"+ownerID, map[string]any{"can_create_workspaces": false}, nil); code != http.StatusForbidden {
		t.Errorf("dono mudando a própria permissão: esperado 403, veio %d", code)
	}
	// O dono concede: a partir daí o administrador cria.
	if code := owner.do("PUT", "/api/workspace/members/"+adminID, map[string]any{"can_create_workspaces": true}, nil); code != http.StatusNoContent {
		t.Fatalf("dono concedendo a permissão: %d", code)
	}
	if code := admin.do("POST", "/api/workspaces", map[string]string{"name": "Do admin " + sfx}, nil); code != http.StatusCreated {
		t.Fatalf("admin com a permissão criando workspace: %d", code)
	}

	// Renomear o workspace.
	if code := owner.do("PUT", "/api/workspace", map[string]string{"name": "   "}, nil); code != http.StatusBadRequest {
		t.Errorf("nome vazio: esperado 400, veio %d", code)
	}
	if code := owner.do("PUT", "/api/workspace", map[string]string{"name": "Renomeado " + sfx}, nil); code != http.StatusOK {
		t.Fatalf("renomear: %d", code)
	}
	var me meResp
	owner.do("GET", "/api/auth/me", nil, &me)
	if me.Organization.Name != "Renomeado "+sfx {
		t.Fatalf("nome depois de renomear: %q", me.Organization.Name)
	}

	// Gerar um link novo para o mesmo e-mail invalida o anterior e mantém um só convite pendente.
	target := "re-" + sfx + "@test.local"
	first := invite(t, owner, target, store.RoleMember)
	second := invite(t, owner, target, store.RoleMember)
	anon := newClient(t, ts.URL)
	if code := anon.do("POST", "/api/invites/lookup", map[string]string{"token": first.LinkToken}, nil); code != http.StatusNotFound {
		t.Errorf("link antigo depois de gerar outro: esperado 404, veio %d", code)
	}
	if code := anon.do("POST", "/api/invites/lookup", map[string]string{"token": second.LinkToken}, nil); code != http.StatusOK {
		t.Errorf("link novo: %d", code)
	}
	var list membersResp
	owner.do("GET", "/api/workspace/members", nil, &list)
	pending := 0
	for _, i := range list.Invites {
		if i.Email == target {
			pending++
		}
	}
	if pending != 1 {
		t.Errorf("convites pendentes para o mesmo e-mail: %d", pending)
	}
}
