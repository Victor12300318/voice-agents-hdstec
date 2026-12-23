# Monitoramento de ligações em tempo real

*   **Author:** victor.felix (plano montado com Claude)
*   **Status:** Fases 1 (acompanhar) e 2 (agir) implementadas; fases 3 e 4 pendentes
*   **Date:** 2026-12-22

--------------------------------------------------------------------------------

## Overview

Permitir que um `User` do workspace acompanhe uma `Conversation` **enquanto ela acontece**: ver quais chamadas estão em andamento, ler a transcrição e os eventos ao vivo e, numa segunda etapa, agir sobre a chamada (encerrar, transferir, passar contexto ao `Agent`). A referência é o recurso "Real-time monitoring" da ElevenLabs; este documento resume o que a documentação deles descreve, o que a plataforma já tem e o plano de implementação em fases.

## O que a ElevenLabs documenta

Fonte: <https://elevenlabs.io/docs/eleven-agents/guides/realtime-monitoring> e páginas ligadas (lidas em 2026-12-22).

| Tema | O que a documentação diz |
|---|---|
| Disponibilidade | Somente plano enterprise. |
| Ativação | Por agente: opção "Monitoring" nas configurações avançadas, com escolha de quais eventos são monitorados. |
| Conexão | WebSocket `wss://api.elevenlabs.io/v1/convai/conversations/{conversation_id}/monitor`, autenticado pelo cabeçalho `xi-api-key`. |
| Permissão | Chave com escopo de escrita em agentes e acesso de editor ao workspace. |
| Eventos (padrão) | `user_transcript`, `agent_response`, `agent_response_correction`. Opcionais: `agent_tool_request`, `agent_tool_response`. |
| Áudio | **Não é entregue.** Só texto e metadados. |
| Histórico ao conectar | Aproximadamente os últimos 100 eventos. |
| Ordem | Entrega assíncrona; a ordem não é garantida. |
| Quando conectar | Só depois de a conversa começar. |
| Comandos | `end_call`, `transfer_to_number` (exige a ferramenta de transferência configurada no agente), `contextual_update` (contexto sem interromper), e `enable_human_takeover` / `send_human_message` / `disable_human_takeover` (**descritos para conversas de chat**). |
| Como achar as conversas ativas | Não há tela de "chamadas ao vivo" documentada. A listagem de conversas tem o status `in-progress` e o filtro `exclude_statuses`. |
| Não documentado | Confirmação ou erro de comandos, códigos de fechamento, reconexão, o que acontece quando a conversa termina. |

## O que a plataforma tem hoje

*   Todo o estado de uma chamada vive em variáveis locais de `RunSessionWithOptions` (`backend/internal/runtime/session.go`). Nenhum outro handler consegue alcançar uma chamada em andamento: **não existe registro de sessões ativas nem distribuição de eventos**.
*   Os eventos já existem e são ricos (`caller_transcript`, `agent_transcript`, `tool_call`, `tool_result`, `interruption`, `guardian_alert`, `call_setup`, `first_audio`, `ended`…), mas só são gravados no banco (`recordEventAsync` e chamadas diretas a `Store.RecordEvent`) e enviados ao único transporte da chamada.
*   "Conversas ativas" no painel é uma contagem no banco (`status IN ('active','starting')` nas últimas 2 horas). Cada deploy deixa linhas `active` órfãs, que aparecem como chamadas fantasmas por até 2 horas.
*   Transferência real existe em Twilio (`<Dial>`) e SIP direto (REFER), com regras de destino por agente (`numberTransferRules`). O transporte do navegador só envia um aviso, e o Jambonz devolve sucesso em silêncio quando falta configuração.
*   Não existe forma de passar contexto a uma sessão sem provocar resposta: `Session.SendText` é um turno de usuário que pede resposta. O GPT-Live tem `session.instructions.append`; no Gemini a atualização de contexto no meio da sessão ficou de fora (pendente de atualização do SDK).
*   O painel já tem as peças de interface: a linha do tempo de `ConversationDetail.tsx`, o WebSocket da chamada de teste (`AgentTest.tsx`) e o player de áudio PCM (`audio.ts`).
*   O ADR 0003 mantém o runtime em instância única, então um registro em memória é suficiente.

## Goals

*   Lista de chamadas em andamento, exata (vinda da memória do runtime, não do banco).
*   Transcrição e eventos de uma chamada ao vivo, com o histórico desde o início da chamada ao conectar.
*   Comandos sobre a chamada, cada um disponível somente onde tem efeito comprovado: encerrar, transferir para um destino já configurado no agente, passar contexto ao `Agent`.
*   Mesmo recurso pela API (token) e pelo MCP da plataforma.
*   Nenhum monitor pode atrasar ou derrubar uma chamada.
*   Todo comando fica registrado na linha do tempo, com quem o enviou.

## Non-Goals

*   Assumir a conversa por voz (operador falando na chamada). Na ElevenLabs o "human takeover" é descrito para chat; o equivalente em voz é a transferência.
*   Transferir para um número digitado livremente pelo operador.
*   Retenção, exclusão automática ou mascaramento de dados (fora de escopo por decisão anterior).
*   Vários servidores de runtime (o ADR 0003 continua valendo).
*   Qualquer menção à marca ElevenLabs na interface.

## Desenho

### 1. Registro de chamadas ao vivo (`runtime`)

Um `liveHub` dentro de `Runtime`, com uma entrada por `Conversation` em andamento:

*   **Metadados:** organização, agente, direção, números, canal (twilio / sip / jambonz / web), modelo, início, se é teste.
*   **Buffer de eventos** da chamada em memória (proposta: até 2.000 eventos, com indicador `truncated`). Nossos eventos são fragmentos de fala, então 100 eventos cobririam só uns 20 s; 2.000 cobre uma chamada longa e custa menos de 1 MB.
*   **Assinantes:** cada monitor recebe por um canal com fila própria. Fila cheia desconecta o monitor; a publicação nunca bloqueia. Limite de monitores por chamada (proposta: 10).
*   **Canal de comandos:** lido no mesmo `select` da goroutine que consome os eventos do provider. O estado de desligamento e transferência não tem trava e pertence a essa goroutine; de fora, só `terminate` é seguro.
*   **Numeração:** o hub dá um `seq` crescente a cada evento da chamada, o que garante ordem para o monitor (melhor que a referência, que não garante).

Em `RunSessionWithOptions`, um único ponto de emissão passa a gravar **e** publicar. Os dois caminhos atuais precisam passar por ele: `recordEventAsync` e as chamadas diretas a `Store.RecordEvent` (`tool_result`, `ended`), senão o monitor não vê resultado de ferramenta nem o fim. A entrada é criada junto com a `Conversation` e removida no encerramento.

### 2. API

| Rota | Uso | Autorização |
|---|---|---|
| `GET /api/conversations/live` | Lista as chamadas em andamento do workspace, com `capabilities` de cada uma (quais comandos estão disponíveis e os destinos de transferência). | Qualquer membro; token de leitura. |
| `GET /ws/conversations/{id}/monitor` | Transmissão ao vivo. Mensagens: `snapshot` (metadados + eventos desde o início), `event` (`seq`, `type`, `payload`, `created_at`), `ended` (status e motivo). | Qualquer membro; cookie ou `Authorization: Bearer`. |
| `POST /api/conversations/{id}/commands` | `{"command_type": "...", "parameters": {...}}` com os nomes da referência: `end_call`, `transfer_to_number`, `contextual_update`. Responde 202 (aceito; na transferência traz `destination`), 400 (corpo inválido, comando desconhecido, `rule_index` ausente ou inválido), 403, 409 (chamada não está ao vivo), 422 (comando indisponível: chamada iniciando, sem destino, índice fora da faixa, transferência já pendente, `contextual_update` ainda não existe), 502 (operadora/PBX recusou ou não respondeu; a chamada continua) ou 504 (a chamada não pegou o comando em 5 s; ele é cancelado e não roda depois). | Ver decisão 1: cookie só de administrador; token com escopo de escrita passa (só administradores criam tokens), token de leitura é recusado pelo middleware que já existe. |

*   Os eventos saem no formato nativo já gravado no banco, o mesmo que a linha do tempo do painel entende. O formato compatível com o da ElevenLabs existe em rotas separadas (ver a seção de compatibilidade).
*   Comandos por REST, e não pelo WebSocket, porque assim o middleware atual aplica as regras de token, o MCP ganha o recurso sem trabalho extra e dá para testar em produção sem navegador.
*   O WebSocket novo **confere a origem** (`Origin`) quando a autenticação é por cookie. O WebSocket atual da chamada de teste aceita qualquer origem (`InsecureSkipVerify`); um canal de monitoramento não pode herdar isso, e vale corrigir o atual na mesma fase.
*   As rotas `/api/` e `/ws/` já passam pelo nginx (`frontend/nginx.conf`); nenhuma mudança de infraestrutura.

### 3. Comandos

| Comando | Efeito | Onde fica disponível |
|---|---|---|
| `end_call` | Encerra na hora com motivo novo `operator_ended`. | Todos os canais. |
| `transfer_to_number` | Transfere para um destino das regras de transferência do agente (`parameters.rule_index`), usando `executeTransfer`. | Twilio e SIP direto, e só se o agente tiver regras. Navegador e Jambonz ficam sem o botão. |
| `contextual_update` | Entrega um texto ao `Agent` como informação de fundo, sem interromper nem forçar resposta. | Somente nos modelos em que o teste de viabilidade (fase 3) comprovar esse comportamento. |

`end_call` roda direto no gancho da sessão (não espera a goroutine que lê o provider, que pode estar presa numa tool). `transfer_to_number` vai por um canal lido por essa goroutine, valida o índice com rigor, chama `executeTransfer` e, se o transporte falhar, a chamada continua e a API responde 502; não há aviso ao cliente antes. Só Twilio (com credenciais) e SIP direto oferecem destinos.

Cada comando gera um evento `monitor_command` (comando, `status` aceito ou falho, ator pelo nome, nunca e-mail ou token, e `parameters`/`error` quando couber) gravado no banco antes do `ended` e publicado no monitor. `capabilities` é calculado por chamada, e o painel só mostra o que está disponível.

### 4. Painel

*   Novo item **Ao vivo** no grupo Monitorar (`App.tsx`), rota `/live`.
*   Lista: agente, quem ligou, canal, duração correndo, última fala. Atualização por consulta curta (3 s) à lista.
*   Detalhe: a mesma linha do tempo de `ConversationDetail.tsx` alimentada pelo WebSocket. A montagem da linha do tempo hoje está presa num `useMemo` do componente; ela é extraída para uma função compartilhada, sem mudar o que a tela de conversas mostra.
*   Selo "ao vivo" na lista de Conversas e o contador do Dashboard passam a usar a lista ao vivo.
*   Botões de comando com confirmação. Ao terminar a chamada, o detalhe vira o link para a conversa gravada.

### 5. Ajustes que entram junto

*   `active_conversations` do dashboard passa a vir do hub.
*   Ao iniciar o servidor, conversas que ficaram `starting`/`active` são fechadas com motivo `server_restart` (hoje ficam órfãs; conferir antes o efeito em `CheckCallLimits`).

## Compatibilidade com a API da ElevenLabs

Para o console de monitoramento do próprio time, escrito contra a API da ElevenLabs, o backend expõe um subconjunto compatível em `/v1/…` (código em `backend/internal/api/elcompat_*.go`; tradutor de eventos em `backend/internal/runtime/elcompat_translate.go`). Nenhuma rota existente muda. O nginx encaminha `/v1/` ao backend (`frontend/nginx.conf`).

*   **Autenticação:** só token de API, no cabeçalho `xi-api-key` (ou `Authorization: Bearer`). Cookie do painel nunca vale nestas rotas, então não há risco de requisição forjada por outro site. Chave ausente ou inválida: 401 com `{"detail":{"status":"invalid_api_key","message":"…"}}`. Tudo é restrito à organização do token; id de outra organização é "não encontrado" (404 no mesmo formato). Os ids saem e entram com prefixo (`conv_…`, `agent_…`) ou UUID, decodificados pelos próprios handlers (estas rotas ficam fora do `idBoundary` e do catálogo do MCP, que só enxergam `/api/`).
*   **Rotas:** `GET /v1/user` (nome do workspace, sem e-mail), `GET /v1/convai/agents`, `GET /v1/convai/conversations` (`page_size` 1 a 100, `cursor`, `agent_id`, `exclude_statuses` repetido), `GET /v1/convai/conversations/{id}` (detalhe com `transcript`, `metadata`, `analysis`) e o WebSocket `GET /v1/convai/conversations/{id}/monitor`.
*   **Status:** o hub decide o que está em andamento (`active` vira `in-progress`, `starting` vira `initiated`); encerrada vira `done` ou `failed`; linha ainda ativa no banco que o hub não conhece vira `failed`. A origem (`conversation_initiation_source`) vem do canal na chamada ao vivo e, nas encerradas, do provedor do número cadastrado (o banco não guarda o canal). `message_count` é uma aproximação (trechos seguidos do mesmo falante nas transcrições gravadas). O detalhe de uma chamada ao vivo sai da memória do hub, sem ler os eventos do banco.
*   **Eventos do WebSocket:** histórico traduzido, `{"type":"history_complete"}` e depois o ao vivo. `caller_transcript` vira `user_transcript` e `agent_transcript` vira `agent_response`, **um evento por bloco de fala** (o console soma eventos e descarta repetidos por `response_id`): os fragmentos do mesmo falante se juntam com a regra do painel e o bloco fecha quando chega o outro falante, um evento que não é fala (`tool_call`, `tool_result`, `usage`, `interruption`, `monitor_command`, `transfer_to_agent`, `ended`) ou depois de 1,2 s sem fragmento. `event_id` é o `seq` do primeiro fragmento e `response_id` é `resp_<seq>`, então quem reconecta recebe os mesmos ids. `tool_result` vira `agent_tool_response`; `interruption` continua `interruption`; `monitor_command`, `transfer_to_agent` e o fim da chamada viram `monitoring_system_event` ("Chamada encerrada pelo operador X", "Transferida por token de API X para D", "Chamada encerrada: <motivo>"). As frases "Takeover humano ativado/encerrado" nunca são emitidas (o console as usa como chave). Comando recusado ou que falhou volta só ao socket que o enviou, como `{"type":"error","error":"…","message":"…"}`.
*   **Comandos** (`{"command_type","parameters"}`): `end_call` encerra; `transfer_to_number` com `parameters.phone_number` só executa se o número for um dos destinos já configurados no agente (compara sem espaços, parênteses e hífens; URIs `sip:` sem diferença de caixa), senão o erro lista os destinos permitidos. `contextual_update`, `enable_human_takeover`, `send_human_message` e `disable_human_takeover` são recusados ("ainda não está disponível"). O escopo de escrita do token é conferido a cada comando (o upgrade é um GET, que o middleware de token somente leitura não barra); token de leitura assiste, mas seus comandos recebem o erro "este token é somente leitura". O ator registrado na linha do tempo é o nome do token.

## Fases

Cada fase termina com testes automatizados, uma verificação em produção no agente de teste ZZ e **um** push, feito só com aprovação.

| Fase | Entrega | Verificação |
|---|---|---|
| 1. Acompanhar | Hub, lista ao vivo, WebSocket de monitoramento, tela Ao vivo, conferência de origem, ajustes do item 5. | Teste de runtime com provider simulado (ordem, monitor lento, fim da chamada); ligação `siptest` no ZZ acompanhada pelo WebSocket. |
| 2. Agir | `end_call` e `transfer_to_number`, evento `monitor_command`, botões no painel, rota no MCP. | Teste de runtime por comando; no ZZ, encerrar pelo comando e conferir `operator_ended`. Transferência real depende de um destino de teste combinado com você. |
| 3. Contexto | Teste de viabilidade por modelo na API real (GPT-Live, Realtime, Gemini Live 1 / 4 Live / 3.8) e, onde passar, `contextual_update`. | Roteiro falado: contexto injetado no meio da chamada, sem interrupção, usado na resposta seguinte. |
| 4. Ouvir (opcional) | Áudio da chamada no monitor. Vai além da referência, que não entrega áudio. Só se você quiser. | A definir se a fase for aprovada. |

## Execução com sub-agentes

| Papel | Modelo | Trabalho |
|---|---|---|
| Orquestração | Claude (sessão principal) | Contrato da API, divisão do trabalho, revisão de cada entrega, integração, testes com banco local, verificação em produção, pedido de push. |
| Programação | Sonnet | Um agente para o backend (único dono de `runtime/session.go`, onde edições paralelas entram em conflito) e um para o painel, que começa depois de o contrato estar fixado. Cada um em seu próprio worktree. |
| Trabalho pesado | Haiku | Leitura de documentação e mapeamento de código (já usado neste estudo), levantamento de pontos de emissão de eventos, triagem de saídas de teste. |

Regras passadas a todo agente: preservar CRLF, restaurar `frontend/tsconfig.tsbuildinfo` depois do build, não fazer push, não ligar para agentes de produção, nenhum texto com a marca ElevenLabs na interface.

## Riscos

*   **`session.go` é uma função única de ~2.000 linhas.** A mudança da fase 1 toca o ponto de emissão de todos os eventos; por isso um só agente mexe nela e a fase é verificada com ligação real antes de seguir.
*   **Monitor lento ou travado.** Tratado no desenho (fila por assinante, desconexão, publicação sem bloqueio) e coberto por teste.
*   **Privacidade.** Quem já lê a conversa depois de encerrada passa a ler durante. Não muda quem tem acesso, mas vale a sua confirmação (decisão 1).
*   **`contextual_update` pode não existir em algum modelo.** Por isso é uma fase separada, precedida de teste, e o controle fica escondido onde não funcionar.
*   **Transferência pelo operador sem aviso ao cliente.** A referência transfere direto; se quiser uma frase antes ("vou te transferir"), é um acréscimo à fase 2.

## Decisões

Aprovadas em 2026-12-22 com os padrões propostos abaixo.

| # | Decisão | Padrão proposto |
|---|---|---|
| 1 | Quem pode enviar comandos | Qualquer membro acompanha; **só administradores** encerram, transferem e passam contexto. |
| 2 | Ativação por agente (como na referência) | Sem opção: toda chamada do workspace pode ser acompanhada. Uma opção por agente só entra se você quiser restringir. |
| 3 | Ouvir o áudio ao vivo (fase 4) | Fora por enquanto. |
| 4 | Formato de eventos compatível com a ElevenLabs para integrações externas | **Implementado** para o console do próprio time (seção "Compatibilidade com a API da ElevenLabs"); o formato nativo continua sendo o do painel e do MCP. |
