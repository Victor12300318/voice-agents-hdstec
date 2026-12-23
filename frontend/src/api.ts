export class ApiError extends Error {
  status: number
  errors?: string[]
  constructor(status: number, message: string, errors?: string[]) {
    super(message)
    this.status = status
    this.errors = errors
  }
}

export async function api<T>(path: string, init: RequestInit = {}): Promise<T> {
  const res = await fetch(path, {
    credentials: 'same-origin',
    ...init,
    headers: { 'Content-Type': 'application/json', ...(init.headers ?? {}) },
  })
  if (res.status === 204) return undefined as T
  const body = await res.json().catch(() => ({}))
  if (!res.ok) {
    throw new ApiError(res.status, body.error ?? `HTTP ${res.status}`, body.errors)
  }
  return body as T
}

export type WorkspaceRole = 'admin' | 'member'

export type Me = {
  user_id: string
  email: string
  name: string
  /** Papel no workspace atual. */
  role: WorkspaceRole
  can_create_workspaces: boolean
  organization: { id: string; name: string }
}

/** Workspace de que o usuário participa. */
export type Workspace = {
  id: string
  name: string
  role: WorkspaceRole
  members: number
  created_at: string
}

export type WorkspaceList = {
  workspaces: Workspace[]
  current: { organization_id: string }
  can_create: boolean
}

export type WorkspaceMember = {
  user_id: string
  email: string
  name: string
  role: WorkspaceRole
  can_create_workspaces: boolean
  joined_at: string
  can_reset_password: boolean
}

export type WorkspaceInvite = {
  id: string
  email: string
  role: WorkspaceRole
  expires_at: string
  created_at: string
}

export type Option = {
  id: string
  label: string
  description?: string
  default?: boolean
}

/** Voz da biblioteca estendida de um provider (vozes prontas do Gemini Live 1 e do 4 Live). */
export type LibraryVoice = {
  id: string
  name: string
  language: string
  region?: string
  accent?: string
  persona?: string
  context?: string
  gender?: string
  pitch?: string
  description?: string
}

export type VoiceFacet = { id: string; count: number }

export type VoiceLibraryResponse = {
  /** false enquanto o servidor ainda não carregou a biblioteca do provider. */
  loaded: boolean
  /** Modelos que falam com as vozes da biblioteca. */
  models: string[]
  total: number
  voices: LibraryVoice[]
  facets: { languages: VoiceFacet[]; genders: VoiceFacet[]; pitches: VoiceFacet[]; contexts: VoiceFacet[] }
}

export type ProviderCatalog = {
  provider: string
  label: string
  models: Option[]
  delegation_models?: Option[]
  voices: Option[]
  languages: Option[]
  max_session_seconds: number
  input_sample_rate: number
  output_sample_rate: number
}

export type DeclaredVariable = {
  name: string
  description: string
}

export type ToolParam = {
  name: string
  type: string
  description: string
  required: boolean
}

export type ToolParamSchema = {
  name: string
  type: string
  description?: string
  required: boolean
  value_type?: 'llm_prompt' | 'constant' | 'dynamic_variable'
  constant_value?: any
  dynamic_variable?: string
}

export type ToolHeaderSchema = {
  type: 'value' | 'secret' | 'dynamic_variable'
  name: string
  value: string
  /** type = 'secret': id do segredo do workspace enviado neste cabeçalho. */
  secret_id?: string
}

/** Segredo do workspace. O valor nunca volta da API. */
export type WorkspaceSecret = {
  id: string
  name: string
  created_at: string
  updated_at: string
  /** Nomes das ferramentas que usam o segredo. */
  used_by: string[]
}

/** Conexão de autenticação reutilizável. O segredo nunca volta da API. */
export type AuthConnection = {
  id: string
  name: string
  kind: 'bearer' | 'basic' | 'api_key'
  header_name: string
  username: string
  created_at: string
  updated_at: string
  used_by: string[]
}

export type ToolRequestBodySchema = {
  type: 'object'
  description?: string
  properties: ToolParamSchema[]
}

export type ToolAPISchema = {
  url: string
  method: 'GET' | 'POST' | 'PUT' | 'PATCH' | 'DELETE' | string
  path_params_schema: ToolParamSchema[]
  query_params_schema: ToolParamSchema[]
  request_body_schema: ToolRequestBodySchema | null
  request_headers: ToolHeaderSchema[]
  content_type: 'application/json' | 'application/x-www-form-urlencoded' | string
  auth_connection: any
  mtls_auth_connection: any
  response_filter: any
}

export type ToolAssignment = {
  source?: string
  dynamic_variable: string
  value_path: string
}

export type ToolResponseMock = {
  id?: string
  name?: string
  condition_type?: 'always' | 'parameter_equals'
  parameter_name?: string
  parameter_value?: string
  response: string
  enabled: boolean
}

export type ToolCodeContext = {
  config?: Record<string, string>
  secrets?: string[]
  auth_connections?: string[]
}

export type ToolConfig = {
  url: string
  method: string
  api_schema?: ToolAPISchema
  response_timeout_secs?: number
  follow_redirects?: boolean
  follow_redirects_allowed_domains?: string[]
  dynamic_variables?: {
    dynamic_variable_placeholders: Record<string, any>
  }
  assignments?: ToolAssignment[]
  interruption_mode?: string
  pre_tool_speech?: string
  tool_call_sound?: string | null
  tool_call_sound_behavior?: string
  execution_mode?: string
  tool_error_handling_mode?: string
  response_mocks?: ToolResponseMock[]
  expects_response?: boolean
  code?: string
  context_object?: ToolCodeContext
  transport?: string
  approval_policy?: string
}

export type Tool = {
  id: string
  organization_id: string
  name: string
  description: string
  kind: string
  mcp_server_id?: string
  mcp_server_name?: string
  category?: string
  input_schema: ToolParam[]
  config: ToolConfig
  secret_headers?: Record<string, string>
  has_secrets: boolean
  timeout_ms: number
  active: boolean
  created_at: string
  updated_at: string
}

export type ToolWithStats = Tool & {
  total_executions: number
  success_rate: number
}

export type ProcedureValidationError = {
  path: string
  message: string
}

export type SchemaOverride = {
  source: 'constant' | 'dynamic_variable' | 'llm' | 'omit'
  constant_value?: any
  dynamic_variable?: string
  prompt?: string
}

export type StructuredStep = {
  type: 'ask' | 'tell' | 'say' | 'branch' | 'tool_call' | 'retry' | 'sub_procedure' | 'system_tool'
  instruction?: string
  message?: string
  message_translations?: Record<string, { value: string }>
  tool_id?: string
  tool_name?: string
  schema_overrides?: Record<string, SchemaOverride>
  on_failure?: {
    branches?: any[]
    fallback: StructuredStep[]
  }
  branches?: {
    condition: {
      type: 'llm' | 'expression'
      condition?: string
      expression?: {
        type: string
        left: { type: string; name?: string }
        right: { type: string; value?: string }
      }
    }
    steps: StructuredStep[]
  }[]
  fallback?: StructuredStep[]
  procedure_id?: string
  system_tool_name?: string
  max_retries?: number
}

export type Skill = {
  id: string
  organization_id: string
  agent_id?: string
  name: string
  type?: 'free_form' | 'deterministic'
  description?: string
  trigger: string
  guardrails: string[]
  content: string
  active: boolean
  position?: number
  tools?: string[]
  is_sub_procedure?: boolean
  referenced_tool_ids?: string[]
  referenced_kb_ids?: string[]
  referenced_procedure_ids?: string[]
  referenced_dynamic_variables?: string[]
  validation_errors?: ProcedureValidationError[]
  created_at: string
  updated_at: string
}

// Backwards compatibility alias:
export type Procedure = Skill

export type MCPServer = {
  id: string
  organization_id: string
  name: string
  slug: string
  description: string
  icon?: string
  transport: 'sse' | 'http'
  url: string
  status: 'connected' | 'error' | 'disconnected'
  tools_count: number
  created_at: string
  updated_at: string
}

export type KnowledgeBase = {
  id: string
  organization_id: string
  name: string
  description: string
  documents_count: number
  total_bytes: number
  created_at: string
  updated_at: string
}

export type KnowledgeDocument = {
  id: string
  organization_id: string
  knowledge_base_id: string
  name: string
  content: string
  /** Arquivo ou URL de onde o texto foi importado; vazio para texto colado. */
  source?: string
  created_at: string
}

/** Resultado de "Testar busca" em uma base de conhecimento. */
export type KnowledgeSearchResult = {
  /** false: a base é pequena e entra inteira no prompt, sem busca. */
  searchable: boolean
  chunks: number
  sections: number
  /** Seções curtas que ficam sempre no prompt e não passam pela busca. */
  inline_sections?: string[]
  text?: string
  hits?: number
  omitted?: number
  mode?: string
  elapsed_ms?: number
}

export type AgentTransferRule = {
  agent_id: string
  agent_name?: string
  condition: string
  delay_ms: number
  transfer_message?: string | null
  enable_transferred_agent_first_message: boolean
}

export type TransferToAgentToolConfig = {
  type: 'system'
  name: 'transfer_to_agent'
  description: string
  transfers: AgentTransferRule[]
}

export type GuardianJevConfig = {
  enabled: boolean
  provider?: string
  model?: string
  api_key?: string
  check_voicemail: boolean
  check_talking_to_self: boolean
  check_hallucination: boolean
  voicemail_threshold?: number
  talking_to_self_threshold?: number
  hallucination_threshold?: number
}

export type DataCollectionItem = {
  identifier: string
  type: 'string' | 'boolean' | 'integer' | 'number'
  description: string
  enum?: string[]
}

export type EvaluationCriterion = {
  id: string
  name: string
  prompt: string
}

// Análise pós-chamada (padrão ElevenLabs: Data Collection, Success Evaluation e post-call webhook)
export type PostCallConfig = {
  data_collection?: DataCollectionItem[]
  evaluation_criteria?: EvaluationCriterion[]
  webhook_url?: string
  webhook_secret?: string
}

export type PostCallAnalysis = {
  evaluation_criteria_results?: Record<
    string,
    { criteria_id: string; result: 'success' | 'failure' | 'unknown'; rationale: string }
  >
  data_collection_results?: Record<
    string,
    { data_collection_id: string; value: string | number | boolean | null; rationale: string }
  >
  call_successful?: 'success' | 'failure' | 'unknown'
  transcript_summary?: string
  call_summary_title?: string
  model?: string
  error?: string
  analyzed_at?: string
}

export type SIPHeader = {
  type: 'static' | 'dynamic'
  key: string
  value: string
}

// Destino permitido para a transferência para número e quando usá-lo.
export type NumberTransferRule = {
  condition: string
  destination_type: 'phone' | 'sip_uri'
  destination: string
  custom_sip_headers?: SIPHeader[]
}

export type TransferToNumberToolConfig = {
  description: string
  transfers: NumberTransferRule[]
}

// Tempos de silêncio e mensagens de encerramento; campo ausente = padrão da plataforma.
export type ConversationFlowConfig = {
  turn_timeout_secs?: number
  silence_end_call_timeout_secs?: number
  max_duration_message?: string
  voicemail_message?: string
}

// Revisão humana de uma conversa (conversation.metadata.review).
export type ConversationReviewData = {
  tags: string[]
  rating: '' | 'good' | 'bad'
  comment: string
  updated_at?: string
  updated_by?: string
}

// Limites de chamadas reais do agente; campo ausente = sem limite.
export type CallLimitsConfig = {
  concurrency_limit?: number
  daily_limit?: number
  busy_message?: string
}

export type SystemToolsConfig = {
  call_limits?: CallLimitsConfig
  /** O prompt leva só o índice dos procedimentos; cada um é carregado quando acionado. */
  procedures_on_demand?: boolean
  knowledge_rag?: boolean
  conversation_flow?: ConversationFlowConfig
  transfer_to_number?: TransferToNumberToolConfig
  post_call?: PostCallConfig
  transfer_to_agent?: TransferToAgentToolConfig
  guardian_jev?: GuardianJevConfig
  delegation_model?: string
  speaker_prompt?: string
  personality_packs?: string[]
  reasoning_effort?: string
  /** Raciocínio em segundo plano do Gemini Live 1 e do 4 Live: '' (rápido), 'low' ou 'medium'. */
  thinking_level?: string
}

export type AgentVersionSummary = {
  id: string
  version_id: string // agtvrsn_xxxx
  branch_id?: string // agtbrch_xxxx
  branch_name?: string
  parent_version_id?: string
  version: number
  commit_message: string
  published_by?: string
  created_at: string
}

export type AgentBranch = {
  id: string // agtbrch_xxxx
  organization_id: string
  agent_id: string
  name: string
  description: string
  is_main: boolean
  archived: boolean
  traffic_percentage: number
  parent_version_id?: string
  head_version_id?: string
  head_version_number?: number
  base_main_version_id?: string
  merged_into_branch_id?: string
  merged_version_id?: string
  has_draft: boolean
  draft_updated_at?: string
  ahead_of_main: boolean
  behind_main: boolean
  versions_count: number
  created_by: string
  conversations_7d: number
  ahead_count: number
  behind_count: number
  versions?: AgentVersionSummary[]
  created_at: string
  updated_at: string
}

export type FieldDiff = {
  field: string
  label: string
  target_value: any
  source_value: any
  resolved_value: any
  winner?: 'source' | 'target' | 'main'
}

export type MergePreview = {
  source_branch_id: string
  source_branch_name: string
  target_branch_id: string
  target_branch_name: string
  overridden_fields: FieldDiff[]
  conflicts: FieldDiff[]
  can_merge: boolean
}

export type RebasePreview = {
  branch_id: string
  branch_name: string
  main_version_id: string
  overridden_fields: FieldDiff[]
  preserved_branch_fields: string[]
  can_rebase: boolean
}

export type Agent = {
  id: string
  organization_id: string
  name: string
  description: string
  active: boolean
  provider: string
  model: string
  voice: string
  language: string
  timezone: string
  system_prompt: string
  first_message: string
  first_message_interruptible: boolean
  max_duration_seconds: number
  recording_enabled: boolean
  variables: DeclaredVariable[]
  initiation_webhook_url: string
  initiation_webhook_timeout_ms: number
  system_tools: string[]
  system_tools_config?: SystemToolsConfig
  tools: string[]
  versioning_enabled?: boolean
  latest_version?: number | null
  created_at: string
  updated_at: string
}

export type AgentDetail = Agent & {
  latest_version: number | null
  latest_version_id?: string
  has_unpublished_changes: boolean
  publish_errors: string[]
  current_branch?: AgentBranch
  branches?: AgentBranch[]
  viewing_version_id?: string
  is_read_only_per_agent_settings?: boolean
}

export type AgentUpdatePayload = {
  name: string
  description: string
  active: boolean
  provider: string
  model: string
  voice: string
  language: string
  timezone: string
  system_prompt: string
  first_message: string
  first_message_interruptible: boolean
  max_duration_seconds: number
  recording_enabled: boolean
  variables: DeclaredVariable[]
  initiation_webhook_url: string
  initiation_webhook_timeout_ms: number
  system_tools: string[]
  system_tools_config?: SystemToolsConfig
  tools: string[]
  enable_versioning_if_not_enabled?: boolean
}

export type Conversation = {
  id: string
  organization_id: string
  agent_id: string
  agent_version_id: string | null
  is_test: boolean
  session_id: string
  provider: string
  model: string
  status: string // starting | active | completed | failed
  ended_reason: string
  started_at: string
  ended_at: string | null
  duration_ms: number | null
  config_snapshot: any
  variables: Record<string, string>
  metadata: any
  recording_key: string
  cost_usd?: number
  cost_brl?: number
  tokens_usage?: any
  direction?: 'web' | 'inbound' | 'outbound'
  from_number?: string
  to_number?: string
  agent_name?: string
}

export type PhoneNumber = {
  id: string
  organization_id: string
  e164: string
  label: string
  agent_id: string
  agent_name?: string
  direction: string
  provider?: 'jambonz' | 'twilio' | 'sip' | string
  twilio_account_sid?: string
  twilio_phone_sid?: string
  has_twilio_auth?: boolean
  sip_allowed_sources?: string[]
  sip_username?: string
  has_sip_password?: boolean
  sip_last_rejection?: { at: string; ip: string; reason: string }
  active: boolean
  created_at: string
  updated_at: string
}

export type PhoneNumberUpdatePayload = {
  label?: string
  agent_id?: string
  direction?: string
  provider?: string
  twilio_account_sid?: string
  twilio_auth_token?: string
  twilio_phone_sid?: string
  active?: boolean
  sip_allowed_sources?: string[]
  sip_username?: string
  sip_password?: string
}

export type SipInfo = {
  enabled: boolean
  host?: string
  ip?: string
  port?: number
}

export type SipEvent = {
  at: string
  kind: string
  level: 'info' | 'warn'
  source_ip?: string
  transport?: string
  dialed?: string
  from?: string
  user_agent?: string
  call_id?: string
  phone_id?: string
  number?: string
  status?: number
  detail?: string
}

export type SipSourceResolution ={ source: string; ips: string[]; error?: string }

export type TwilioAvailableNumber = {
  sid: string
  phone_number: string
  friendly_name: string
  voice_url: string
}

export type ConversationEvent = {
  id: number
  conversation_id: string
  type: string
  payload: any
  created_at: string
}

export type ToolExecution = {
  id: string
  organization_id: string
  agent_id: string
  conversation_id: string
  tool_id: string | null
  tool_name: string
  procedure_id: string | null
  request: any
  response: any
  status: string
  execution_time_ms: number
  created_at: string
}

export type ConversationDetail = {
  conversation: Conversation
  agent: Agent
  events: ConversationEvent[]
  tool_executions: ToolExecution[]
}

export type DashboardMetrics = {
  total_agents: number
  active_conversations?: number
  total_conversations: number
  failed_conversations: number
  avg_duration_ms: number
  avg_latency_ms: number
  total_cost_usd: number
  total_cost_brl: number
  recent_conversations: Conversation[]
}

// --- Chamadas ao vivo (monitoramento) ---

export interface LiveCall {
  conversation_id: string
  agent_id: string
  agent_name: string
  is_test: boolean
  direction: string
  from_number: string
  to_number: string
  channel: 'web' | 'twilio' | 'sip' | 'jambonz'
  provider: string
  model: string
  started_at: string
  status: 'starting' | 'active'
  last_event_at: string
  monitors: number
  last_speaker: 'caller' | 'agent' | ''
  last_text: string
  /** Ausente em servidor antigo: vale como "nada disponível". */
  capabilities?: LiveCapabilities
}

/** Destino de transferência já configurado no agente (regra `rule_index`). */
export interface LiveTransferTarget {
  rule_index: number
  label: string
  destination: string
}

export interface LiveCapabilities {
  end_call: boolean
  transfer_targets: LiveTransferTarget[]
}

export type LiveCommand = { command_type: 'end_call' } | { command_type: 'transfer_to_number'; parameters: { rule_index: number } }

/** Carga do evento `monitor_command` (comando de um operador sobre a chamada). */
export interface MonitorCommandPayload {
  command: 'end_call' | 'transfer_to_number'
  status: 'accepted' | 'failed'
  actor?: { type: 'user' | 'token'; name: string }
  parameters?: { rule_index?: number; destination?: string; label?: string }
  error?: string
}

export interface LiveEvent {
  seq: number
  type: string
  payload: any
  created_at: string
}

export type MonitorMessage =
  | { type: 'snapshot'; call: LiveCall; events: LiveEvent[]; truncated: boolean }
  | { type: 'event'; event: LiveEvent }
  | { type: 'ended'; status: string; reason: string }

/** Chamadas em andamento agora (resposta de GET /api/conversations/live). */
export const fetchLiveCalls = () => api<{ calls: LiveCall[] | null }>('/api/conversations/live').then((r) => r.calls || [])

/** Comando de operador sobre uma chamada em andamento (só administradores). Erros chegam como ApiError com a mensagem do servidor. */
export const sendLiveCommand = (conversationId: string, body: LiveCommand) =>
  api<{ status: 'accepted'; command_type: string; destination?: string }>(
    `/api/conversations/${conversationId}/commands`,
    { method: 'POST', body: JSON.stringify(body) },
  )
