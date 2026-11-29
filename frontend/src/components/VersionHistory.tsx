import { useEffect, useMemo, useState } from 'react'
import { createPortal } from 'react-dom'
import { ArrowRight, Check, ChevronDown, ChevronRight, Copy, Eye, GitBranch, GitMerge, History, X } from 'lucide-react'
import { api, type AgentBranch } from '../api'
import Modal from './Modal'
import Sheet from './Sheet'
import Button from './Button'

export type HistoryEntry = {
  id: string
  version_id: string
  branch_id?: string
  branch_name?: string
  parent_version_id?: string
  version: number
  commit_message: string
  created_at: string
  kind: 'publish' | 'branch_created' | 'merge' | 'rebase'
  author: string
  merge_source?: string
  changed: string[]
}

type Snapshot = Record<string, any>

type CompareResult = {
  selected: { id: string; version_id: string; version: number; commit_message: string; created_at: string }
  base: { id: string; version_id: string; version: number; commit_message: string; created_at: string } | null
  selected_snapshot: Snapshot
  base_snapshot: Snapshot | null
}

// Nome de cada parte da configuração, como aparece no editor do agente.
const SECTION_LABELS: Record<string, string> = {
  name: 'Nome',
  provider: 'LLM',
  model: 'LLM',
  voice: 'Voz',
  language: 'Idioma',
  timezone: 'Fuso horário',
  system_prompt: 'Prompt do sistema',
  first_message: 'Primeira mensagem',
  first_message_interruptible: 'Primeira mensagem',
  max_duration_seconds: 'Duração máxima',
  recording_enabled: 'Gravação',
  variables: 'Variáveis',
  initiation_webhook_url: 'Webhook de início',
  initiation_webhook_timeout_ms: 'Webhook de início',
  system_tools: 'Ferramentas do sistema',
  tools: 'Ferramentas',
  procedures: 'Procedimentos',
  'system_tools_config.procedures_on_demand': 'Procedimentos sob demanda',
  'system_tools_config.knowledge_rag': 'Base de conhecimento',
  'system_tools_config.call_limits': 'Limites da chamada',
  'system_tools_config.conversation_flow': 'Fluxo da conversa',
  'system_tools_config.transfer_to_number': 'Transferência para número',
  'system_tools_config.transfer_to_agent': 'Transferência para agente',
  'system_tools_config.post_call': 'Análise pós-chamada',
  'system_tools_config.guardian_jev': 'Guardião',
  'system_tools_config.delegation_model': 'LLM',
  'system_tools_config.speaker_prompt': 'Prompt de fala',
  'system_tools_config.personality_packs': 'Estilo de fala',
  'system_tools_config.reasoning_effort': 'Raciocínio',
}

export const sectionLabel = (key: string) => SECTION_LABELS[key] || key.replace('system_tools_config.', '')

export const changedSections = (keys: string[]) => Array.from(new Set(keys.map(sectionLabel)))

const GENERIC_MESSAGES = new Set(['', 'Nova versão publicada', 'Alterações publicadas'])

// Título da versão: a mensagem escrita por quem publicou ou, sem ela, o que mudou.
export function entryTitle(e: HistoryEntry): string {
  if (e.kind === 'merge') return e.merge_source ? `Mesclado de ${e.merge_source}` : 'Merge de branch'
  if (e.kind === 'rebase') return 'Atualizada com a Main'
  if (e.kind === 'branch_created') {
    const m = e.commit_message.match(/\(v(\d+)\)/)
    return m ? `Branch ${e.branch_name || ''} criada a partir da v${m[1]}` : `Branch ${e.branch_name || ''} criada`
  }
  if (!GENERIC_MESSAGES.has(e.commit_message.trim())) return e.commit_message
  const labels = changedSections(e.changed)
  if (labels.length === 0) return 'Alterações publicadas'
  return `Atualizado: ${labels.slice(0, 3).join(', ')}${labels.length > 3 ? ` e mais ${labels.length - 3}` : ''}`
}

const authorName = (email: string) => (email ? email.split('@')[0] : '—')

export const shortDate = (iso: string) =>
  new Date(iso).toLocaleString('pt-BR', { day: 'numeric', month: 'numeric', hour: '2-digit', minute: '2-digit' })

function entryAction(e: HistoryEntry) {
  const who = authorName(e.author)
  if (e.kind === 'merge') return `${who} mesclou ${e.merge_source || 'uma branch'} em ${e.branch_name || 'Main'}`
  if (e.kind === 'rebase') return `${who} trouxe as alterações da Main`
  if (e.kind === 'branch_created') return `${who} criou a branch`
  return `${who} publicou`
}

export function useVersionHistory(agentId: string, refreshKey: unknown) {
  const [entries, setEntries] = useState<HistoryEntry[]>([])
  const [loading, setLoading] = useState(true)
  const [error, setError] = useState('')
  useEffect(() => {
    let alive = true
    setLoading(true)
    api<{ versions: HistoryEntry[] }>(`/api/agents/${agentId}/history`)
      .then((r) => {
        if (!alive) return
        setEntries(r.versions || [])
        setError('')
      })
      .catch((e) => alive && setError(e.message || 'Não foi possível carregar o histórico.'))
      .finally(() => alive && setLoading(false))
    return () => {
      alive = false
    }
  }, [agentId, refreshKey])
  return { entries, loading, error }
}

/* ------------------------------------------------------------------ */
/* Diferença entre dois textos                                         */
/* ------------------------------------------------------------------ */

type Seg = { text: string; changed: boolean }

// Compara duas listas de pedaços (palavras ou linhas) e devolve, para cada lado, o que é
// igual e o que mudou. Acima do limite, marca o miolo inteiro como alterado.
function diffTokens(a: string[], b: string[]): { left: Seg[]; right: Seg[] } {
  let start = 0
  while (start < a.length && start < b.length && a[start] === b[start]) start++
  let endA = a.length
  let endB = b.length
  while (endA > start && endB > start && a[endA - 1] === b[endB - 1]) {
    endA--
    endB--
  }
  const midA = a.slice(start, endA)
  const midB = b.slice(start, endB)
  const left: Seg[] = []
  const right: Seg[] = []
  const push = (list: Seg[], text: string, changed: boolean) => {
    if (!text) return
    const last = list[list.length - 1]
    if (last && last.changed === changed) last.text += text
    else list.push({ text, changed })
  }
  const prefix = a.slice(0, start).join('')
  push(left, prefix, false)
  push(right, prefix, false)

  const n = midA.length
  const m = midB.length
  if (n * m > 6_000_000) {
    push(left, midA.join(''), true)
    push(right, midB.join(''), true)
  } else if (n > 0 || m > 0) {
    const w = m + 1
    const dp = new Uint32Array((n + 1) * w)
    for (let i = n - 1; i >= 0; i--) {
      for (let j = m - 1; j >= 0; j--) {
        dp[i * w + j] = midA[i] === midB[j] ? dp[(i + 1) * w + j + 1] + 1 : Math.max(dp[(i + 1) * w + j], dp[i * w + j + 1])
      }
    }
    let i = 0
    let j = 0
    while (i < n && j < m) {
      if (midA[i] === midB[j]) {
        push(left, midA[i], false)
        push(right, midB[j], false)
        i++
        j++
      } else if (dp[(i + 1) * w + j] >= dp[i * w + j + 1]) {
        push(left, midA[i++], true)
      } else {
        push(right, midB[j++], true)
      }
    }
    while (i < n) push(left, midA[i++], true)
    while (j < m) push(right, midB[j++], true)
  }
  const suffix = a.slice(endA).join('')
  push(left, suffix, false)
  push(right, suffix, false)
  return { left, right }
}

const words = (s: string) => s.split(/(\s+)/).filter((t) => t !== '')
const lines = (s: string) => s.split(/(?<=\n)/)

function asText(v: any): string {
  if (v === undefined || v === null) return ''
  if (typeof v === 'string') return v
  return JSON.stringify(v, null, 2)
}

function countChanges(left: Seg[], right: Seg[]) {
  return { removed: left.filter((s) => s.changed).length, added: right.filter((s) => s.changed).length }
}

function SideBySide({ before, after, byLine = false }: { before: string; after: string; byLine?: boolean }) {
  const { left, right } = useMemo(
    () => (byLine ? diffTokens(lines(before), lines(after)) : diffTokens(words(before), words(after))),
    [before, after, byLine],
  )
  const cell = 'p-4 text-[13px] leading-relaxed whitespace-pre-wrap break-words text-zinc-800 min-w-0'
  return (
    <div className="grid grid-cols-2 divide-x divide-zinc-200 border-t border-zinc-200">
      <div className="px-4 py-2.5 text-[13px] font-medium text-zinc-900 bg-zinc-50 border-b border-zinc-200">Anterior</div>
      <div className="px-4 py-2.5 text-[13px] font-medium text-zinc-900 bg-zinc-50 border-b border-zinc-200">Selecionada</div>
      <div className={`${cell} ${byLine ? 'font-mono text-xs' : ''}`}>
        {left.length === 0 && <span className="text-zinc-400">(vazio)</span>}
        {left.map((s, i) =>
          s.changed ? (
            <span key={i} className="bg-red-200/70 text-red-950 rounded-xs">
              {s.text}
            </span>
          ) : (
            <span key={i}>{s.text}</span>
          ),
        )}
      </div>
      <div className={`${cell} ${byLine ? 'font-mono text-xs' : ''}`}>
        {right.length === 0 && <span className="text-zinc-400">(vazio)</span>}
        {right.map((s, i) =>
          s.changed ? (
            <span key={i} className="bg-emerald-200/80 text-emerald-950 rounded-xs">
              {s.text}
            </span>
          ) : (
            <span key={i}>{s.text}</span>
          ),
        )}
      </div>
    </div>
  )
}

type Change = { key: string; label: string; status: 'Modificado' | 'Adicionado' | 'Removido'; before: string; after: string }

const STATUS_STYLE: Record<Change['status'], string> = {
  Modificado: 'bg-amber-100 text-amber-800',
  Adicionado: 'bg-emerald-100 text-emerald-800',
  Removido: 'bg-red-100 text-red-800',
}

function ChangeBlock({ change, defaultOpen }: { change: Change; defaultOpen: boolean }) {
  const [open, setOpen] = useState(defaultOpen)
  const counts = useMemo(() => {
    const d = diffTokens(words(change.before), words(change.after))
    return countChanges(d.left, d.right)
  }, [change])
  return (
    <div className="border border-zinc-200 rounded-xl overflow-hidden bg-white">
      <button
        type="button"
        onClick={() => setOpen(!open)}
        className="w-full flex items-center gap-2 px-4 py-3 text-left hover:bg-zinc-50"
        aria-expanded={open}
      >
        {open ? <ChevronDown className="w-4 h-4 text-zinc-500" /> : <ChevronRight className="w-4 h-4 text-zinc-500" />}
        <span className="text-sm font-medium text-zinc-900 truncate">{change.label}</span>
        <span className={`px-1.5 py-0.5 rounded-md text-[11px] font-medium ${STATUS_STYLE[change.status]}`}>{change.status}</span>
        <span className="ml-auto text-xs tabular-nums">
          <span className="text-emerald-700">+{counts.added}</span> <span className="text-red-700">−{counts.removed}</span>
        </span>
      </button>
      {open && <SideBySide before={change.before} after={change.after} />}
    </div>
  )
}

function fieldChanges(base: Snapshot, sel: Snapshot): Change[] {
  const out: Change[] = []
  const add = (key: string, b: any, s: any) => {
    const before = asText(b)
    const after = asText(s)
    if (before === after) return
    out.push({ key, label: sectionLabel(key), status: !before ? 'Adicionado' : !after ? 'Removido' : 'Modificado', before, after })
  }
  const keys = new Set([...Object.keys(base), ...Object.keys(sel)])
  keys.delete('procedures')
  keys.delete('system_tools_config')
  for (const k of keys) add(k, base[k], sel[k])
  const bc = base.system_tools_config || {}
  const sc = sel.system_tools_config || {}
  for (const k of new Set([...Object.keys(bc), ...Object.keys(sc)])) add(`system_tools_config.${k}`, bc[k], sc[k])
  return out
}

function procedureText(p: any): string {
  if (!p) return ''
  const head = [`Gatilho: ${p.trigger || '—'}`, p.active === false ? 'Situação: inativo' : '', (p.guardrails || []).length ? `Limites: ${(p.guardrails || []).join('; ')}` : '']
    .filter(Boolean)
    .join('\n')
  return `${head}\n\n${p.content || ''}`
}

function procedureChanges(base: Snapshot, sel: Snapshot): Change[] {
  const key = (p: any) => p.id || p.name
  const before = new Map<string, any>((base.procedures || []).map((p: any) => [key(p), p]))
  const after = new Map<string, any>((sel.procedures || []).map((p: any) => [key(p), p]))
  const out: Change[] = []
  for (const [k, p] of after) {
    const old = before.get(k)
    const a = procedureText(p)
    const b = procedureText(old)
    if (!old) out.push({ key: k, label: p.name, status: 'Adicionado', before: '', after: a })
    else if (a !== b || old.name !== p.name) out.push({ key: k, label: p.name, status: 'Modificado', before: b, after: a })
  }
  for (const [k, p] of before) {
    if (!after.has(k)) out.push({ key: k, label: p.name, status: 'Removido', before: procedureText(p), after: '' })
  }
  return out
}

/* ------------------------------------------------------------------ */
/* Comparador de versões                                               */
/* ------------------------------------------------------------------ */

export function VersionCompareModal({
  agentId,
  entry,
  onClose,
  onOpenInEditor,
}: {
  agentId: string
  entry: HistoryEntry | null
  onClose: () => void
  onOpenInEditor?: (versionId: string) => void
}) {
  const [against, setAgainst] = useState<'previous' | 'live'>('previous')
  const [tab, setTab] = useState<'overview' | 'procedures' | 'json'>('overview')
  const [data, setData] = useState<CompareResult | null>(null)
  const [error, setError] = useState('')
  const [copied, setCopied] = useState(false)

  useEffect(() => {
    if (!entry) return
    let alive = true
    setData(null)
    setError('')
    api<CompareResult>(`/api/agents/${agentId}/versions/${entry.version_id}/compare?with=${against}`)
      .then((r) => alive && setData(r))
      .catch((e) => alive && setError(e.message || 'Não foi possível comparar as versões.'))
    return () => {
      alive = false
    }
  }, [agentId, entry, against])

  const base = data?.base_snapshot || {}
  const sel = data?.selected_snapshot || {}
  const fields = useMemo(() => (data ? fieldChanges(base, sel) : []), [data])
  const procs = useMemo(() => (data ? procedureChanges(base, sel) : []), [data])

  useEffect(() => {
    if (!data) return
    setTab(fields.length === 0 && procs.length > 0 ? 'procedures' : 'overview')
  }, [data])

  const tabs = [
    { id: 'overview' as const, label: 'Visão geral', count: fields.length },
    { id: 'procedures' as const, label: 'Procedimentos', count: procs.length },
    { id: 'json' as const, label: 'JSON bruto', count: 0 },
  ]
  const noBase = data && !data.base
  const sameVersion = data?.base && data.base.id === data.selected.id

  const emptyState = (text: string) => (
    <div className="py-14 text-center">
      <p className="text-sm font-medium text-zinc-900">Sem alterações</p>
      <p className="text-sm text-zinc-500 mt-1">{text}</p>
    </div>
  )

  return (
    <Modal open={entry !== null} onClose={onClose} sizeClass="max-w-5xl">
      {entry && (
        <div className="p-5 flex flex-col max-h-[88vh]">
          <div className="flex flex-wrap items-center gap-x-4 gap-y-2">
            <h3 className="text-lg font-semibold text-zinc-900">Histórico de versões</h3>
            <div className="flex items-center gap-2 text-sm text-zinc-500">
              Comparar com
              <div className="inline-flex p-0.5 bg-zinc-100 rounded-lg">
                {(['previous', 'live'] as const).map((v) => (
                  <button
                    key={v}
                    type="button"
                    onClick={() => setAgainst(v)}
                    className={`px-3 py-1 rounded-md text-sm font-medium ${against === v ? 'bg-white text-zinc-900 shadow-xs' : 'text-zinc-500 hover:text-zinc-800'}`}
                  >
                    {v === 'previous' ? 'Anterior' : 'Ao vivo'}
                  </button>
                ))}
              </div>
            </div>
            <div className="ml-auto flex items-center gap-1">
              <span className="font-mono text-xs text-zinc-600">{entry.version_id}</span>
              <button
                type="button"
                title="Copiar ID da versão"
                onClick={() => {
                  navigator.clipboard.writeText(entry.version_id)
                  setCopied(true)
                  setTimeout(() => setCopied(false), 1500)
                }}
                className="p-1.5 text-zinc-500 hover:text-zinc-900 hover:bg-zinc-100 rounded-md"
              >
                {copied ? <Check className="w-3.5 h-3.5" /> : <Copy className="w-3.5 h-3.5" />}
              </button>
              <button type="button" onClick={onClose} aria-label="Fechar" className="p-1.5 text-zinc-500 hover:text-zinc-900 hover:bg-zinc-100 rounded-md">
                <X className="w-4 h-4" />
              </button>
            </div>
          </div>
          <p className="text-sm text-zinc-500 mt-1">
            v{entry.version} · {entryTitle(entry)}
            {data?.base && !sameVersion ? `, comparada com a v${data.base.version}` : ''}
          </p>

          <div className="flex gap-5 border-b border-zinc-200 mt-4">
            {tabs.map((t) => (
              <button
                key={t.id}
                type="button"
                onClick={() => setTab(t.id)}
                className={`pb-2.5 text-sm font-medium border-b-2 -mb-px ${tab === t.id ? 'border-zinc-900 text-zinc-900' : 'border-transparent text-zinc-500 hover:text-zinc-800'}`}
              >
                {t.label}
                {t.count > 0 && <span className="ml-1.5 px-1.5 py-0.5 rounded-full bg-amber-100 text-amber-800 text-[11px]">{t.count}</span>}
              </button>
            ))}
          </div>

          <div className="flex-1 overflow-y-auto mt-4 space-y-3 min-h-[240px]">
            {error && <p className="text-sm text-red-700">{error}</p>}
            {!data && !error && <p className="text-sm text-zinc-500">Comparando…</p>}
            {data && noBase && emptyState('Esta é a primeira versão do agente; não há versão anterior para comparar.')}
            {data && sameVersion && emptyState('Esta é a versão que está ao vivo.')}
            {data && !noBase && !sameVersion && (
              <>
                {tab === 'overview' &&
                  (fields.length === 0
                    ? emptyState(procs.length > 0 ? 'Só os procedimentos mudaram. Veja a aba Procedimentos.' : 'Os valores são idênticos.')
                    : fields.map((c) => <ChangeBlock key={c.key} change={c} defaultOpen={fields.length <= 2} />))}
                {tab === 'procedures' &&
                  (procs.length === 0
                    ? emptyState('Nenhum procedimento foi alterado.')
                    : procs.map((c) => <ChangeBlock key={c.key} change={c} defaultOpen={procs.length <= 2} />))}
                {tab === 'json' &&
                  (JSON.stringify(base) === JSON.stringify(sel) ? (
                    emptyState('Os valores são idênticos.')
                  ) : (
                    <div className="border border-zinc-200 rounded-xl overflow-hidden">
                      <SideBySide before={JSON.stringify(base, null, 2)} after={JSON.stringify(sel, null, 2)} byLine />
                    </div>
                  ))}
              </>
            )}
          </div>

          <div className="flex items-center gap-2 pt-4">
            <Button onClick={onClose}>Fechar</Button>
            {onOpenInEditor && (
              <Button variant="secondary" onClick={() => onOpenInEditor(entry.version_id)}>
                <Eye className="w-4 h-4" />
                Abrir esta versão no editor
              </Button>
            )}
          </div>
        </div>
      )}
    </Modal>
  )
}

/* ------------------------------------------------------------------ */
/* Histórico de uma branch (painel lateral)                            */
/* ------------------------------------------------------------------ */

export function VersionHistoryDrawer({
  branch,
  agentName,
  entries,
  loading,
  liveVersionId,
  onClose,
  onCompare,
  onOpenInEditor,
}: {
  branch: AgentBranch | null
  agentName: string
  entries: HistoryEntry[]
  loading: boolean
  liveVersionId?: string
  onClose: () => void
  onCompare: (e: HistoryEntry) => void
  onOpenInEditor: (versionId: string) => void
}) {
  const [kind, setKind] = useState('all')
  const [author, setAuthor] = useState('all')
  const [copied, setCopied] = useState('')
  const mine = useMemo(() => entries.filter((e) => branch && e.branch_id === branch.id), [entries, branch])
  const authors = useMemo(() => Array.from(new Set(mine.map((e) => e.author).filter(Boolean))), [mine])
  const shown = mine.filter((e) => (kind === 'all' || e.kind === kind) && (author === 'all' || e.author === author))
  const select = 'px-2.5 py-1.5 bg-white border border-zinc-200 rounded-lg text-xs text-zinc-800 focus:outline-none focus:ring-1 focus:ring-zinc-900'

  return (
    <Sheet open={branch !== null} onClose={onClose} sizeClass="max-w-xl">
      {branch && (
        <div className="h-full flex flex-col bg-white">
          <div className="flex items-center gap-3 px-5 py-4 border-b border-zinc-200">
            <span className="p-2 border border-zinc-200 rounded-xl">
              <History className="w-4 h-4 text-zinc-700" />
            </span>
            <div className="min-w-0">
              <h3 className="text-sm font-semibold text-zinc-900">Histórico de versões</h3>
              <p className="text-sm text-zinc-500 truncate flex items-center gap-1.5">
                {agentName}
                <span className="inline-flex items-center gap-1 px-1.5 py-0.5 rounded-md bg-zinc-100 text-zinc-800 text-xs font-medium">
                  <GitBranch className="w-3 h-3" />
                  {branch.name}
                </span>
              </p>
            </div>
            <button type="button" onClick={onClose} aria-label="Fechar" className="ml-auto p-1.5 text-zinc-500 hover:text-zinc-900 hover:bg-zinc-100 rounded-md">
              <X className="w-4 h-4" />
            </button>
          </div>

          <div className="flex items-center gap-2 px-5 py-3">
            <select aria-label="Tipo" value={kind} onChange={(e) => setKind(e.target.value)} className={select}>
              <option value="all">Todos os tipos</option>
              <option value="publish">Publicações</option>
              <option value="merge">Merges</option>
              <option value="rebase">Atualizações da Main</option>
            </select>
            <select aria-label="Autor" value={author} onChange={(e) => setAuthor(e.target.value)} className={select}>
              <option value="all">Todos os autores</option>
              {authors.map((a) => (
                <option key={a} value={a}>
                  {authorName(a)}
                </option>
              ))}
            </select>
            <span className="ml-auto text-xs text-zinc-500">
              {shown.length} {shown.length === 1 ? 'versão' : 'versões'}
            </span>
          </div>

          <div className="flex-1 overflow-y-auto px-3 pb-6">
            {loading && <p className="px-3 py-6 text-sm text-zinc-500">Carregando histórico…</p>}
            {!loading && shown.length === 0 && <p className="px-3 py-6 text-sm text-zinc-500">Nenhuma versão com esses filtros.</p>}
            {shown.map((e, i) => (
              <div
                key={e.id}
                role="button"
                tabIndex={0}
                onClick={() => onCompare(e)}
                onKeyDown={(ev) => ev.key === 'Enter' && onCompare(e)}
                className="group relative flex gap-3 px-3 py-3 rounded-xl hover:bg-zinc-50 cursor-pointer focus:outline-none focus-visible:ring-2 focus-visible:ring-zinc-900/20"
              >
                <div className="relative w-4 flex-shrink-0">
                  {i < shown.length - 1 && <span className="absolute left-1/2 top-5 -bottom-6 w-px bg-zinc-200" />}
                  {e.kind === 'merge' ? (
                    <GitMerge className="w-4 h-4 text-purple-600 mt-0.5" />
                  ) : (
                    <span className="block w-2 h-2 rounded-full bg-zinc-500 mt-1.5 mx-auto" />
                  )}
                </div>
                <div className="min-w-0 flex-1">
                  <div className="flex items-center gap-2">
                    <span className="text-sm text-zinc-400 tabular-nums">v{e.version}</span>
                    <span className="text-sm font-medium text-zinc-900 truncate">{entryTitle(e)}</span>
                    {e.version_id === liveVersionId && (
                      <span className="px-1.5 py-0.5 rounded-full bg-emerald-100 text-emerald-800 text-[11px] font-medium whitespace-nowrap">Ao vivo</span>
                    )}
                    <span className="ml-auto text-xs text-zinc-500 whitespace-nowrap group-hover:invisible">{shortDate(e.created_at)}</span>
                  </div>
                  <p className="text-xs text-zinc-500 mt-0.5">{entryAction(e)}</p>
                  {e.changed.length > 0 && (
                    <div className="flex flex-wrap gap-1 mt-1.5">
                      {changedSections(e.changed).map((l) => (
                        <span key={l} className="px-1.5 py-0.5 rounded-md bg-zinc-100 text-zinc-700 text-[11px] font-medium">
                          {l}
                        </span>
                      ))}
                    </div>
                  )}
                </div>
                <div className="absolute right-3 top-2.5 hidden group-hover:flex items-center gap-0.5">
                  <button
                    type="button"
                    title="Abrir esta versão no editor"
                    onClick={(ev) => {
                      ev.stopPropagation()
                      onOpenInEditor(e.version_id)
                    }}
                    className="p-1.5 text-zinc-500 hover:text-zinc-900 hover:bg-zinc-200/70 rounded-md"
                  >
                    <Eye className="w-4 h-4" />
                  </button>
                  <button
                    type="button"
                    title="Copiar ID da versão"
                    onClick={(ev) => {
                      ev.stopPropagation()
                      navigator.clipboard.writeText(e.version_id)
                      setCopied(e.id)
                      setTimeout(() => setCopied(''), 1500)
                    }}
                    className="p-1.5 text-zinc-500 hover:text-zinc-900 hover:bg-zinc-200/70 rounded-md"
                  >
                    {copied === e.id ? <Check className="w-4 h-4" /> : <Copy className="w-4 h-4" />}
                  </button>
                </div>
              </div>
            ))}
          </div>
        </div>
      )}
    </Sheet>
  )
}

/* ------------------------------------------------------------------ */
/* Gráfico de versões (todas as branches)                              */
/* ------------------------------------------------------------------ */

const LANE_COLORS = ['#52525b', '#2563eb', '#9333ea', '#059669', '#d97706', '#e11d48', '#0891b2']
const ROW = 36
const LANE = 18

export function VersionGraph({
  open,
  branches,
  entries,
  loading,
  onClose,
  onCompare,
}: {
  open: boolean
  branches: AgentBranch[]
  entries: HistoryEntry[]
  loading: boolean
  onClose: () => void
  onCompare: (e: HistoryEntry) => void
}) {
  const [showArchived, setShowArchived] = useState(false)
  const [only, setOnly] = useState('all')

  useEffect(() => {
    if (!open) return
    const onKey = (e: KeyboardEvent) => e.key === 'Escape' && onClose()
    document.addEventListener('keydown', onKey)
    return () => document.removeEventListener('keydown', onKey)
  }, [open, onClose])

  const model = useMemo(() => {
    const visibleBranches = branches.filter((b) => (showArchived || !b.archived) && (only === 'all' || b.id === only || b.is_main))
    const ordered = [...visibleBranches].sort((a, b) => Number(b.is_main) - Number(a.is_main) || a.created_at.localeCompare(b.created_at))
    const lane = new Map<string, number>(ordered.map((b, i) => [b.id, i]))
    const rows = entries.filter((e) => e.branch_id && lane.has(e.branch_id))
    const rowOf = new Map<string, number>(rows.map((e, i) => [e.id, i]))
    return { lane, rows, rowOf, lanes: Math.max(1, ordered.length) }
  }, [branches, entries, showArchived, only])

  if (!open) return null
  const { lane, rows, rowOf, lanes } = model
  const graphWidth = 28 + lanes * LANE
  const x = (l: number) => 14 + l * LANE
  const y = (r: number) => r * ROW + ROW / 2
  const color = (l: number) => LANE_COLORS[l % LANE_COLORS.length]

  const paths: { d: string; stroke: string }[] = []
  for (const [branchId, l] of lane) {
    const idx = rows.map((e, i) => (e.branch_id === branchId ? i : -1)).filter((i) => i >= 0)
    if (idx.length === 0) continue
    const top = idx[0]
    const bottom = idx[idx.length - 1]
    if (bottom > top) paths.push({ d: `M ${x(l)} ${y(top)} L ${x(l)} ${y(bottom)}`, stroke: color(l) })
    const first = rows[bottom]
    const parentRow = first.parent_version_id ? rowOf.get(first.parent_version_id) : undefined
    if (l > 0 && parentRow !== undefined) {
      const pl = lane.get(rows[parentRow].branch_id || '') ?? 0
      const midY = y(parentRow) - ROW * 0.6
      paths.push({
        d: `M ${x(l)} ${y(bottom)} L ${x(l)} ${Math.max(y(bottom), midY - 6)} C ${x(l)} ${y(parentRow) - 4}, ${x(pl) + 6} ${y(parentRow) - 2}, ${x(pl)} ${y(parentRow)}`,
        stroke: color(l),
      })
    }
  }

  return createPortal(
    <div className="fixed inset-0 z-40 bg-white flex flex-col" role="dialog" aria-label="Gráfico de versões">
      <div className="flex items-center gap-3 px-5 h-14 border-b border-zinc-200 flex-shrink-0">
        <h2 className="text-base font-semibold text-zinc-900">Gráfico de versões</h2>
        <span className="text-sm text-zinc-500">
          {lanes} {lanes === 1 ? 'branch' : 'branches'}, {rows.length} versões
        </span>
        <label className="ml-auto flex items-center gap-2 text-sm text-zinc-600 cursor-pointer">
          <input type="checkbox" checked={showArchived} onChange={(e) => setShowArchived(e.target.checked)} className="accent-zinc-900" />
          Mostrar arquivadas
        </label>
        <select
          aria-label="Branches"
          value={only}
          onChange={(e) => setOnly(e.target.value)}
          className="px-2.5 py-1.5 bg-white border border-zinc-200 rounded-lg text-sm text-zinc-800"
        >
          <option value="all">Todas as branches</option>
          {branches
            .filter((b) => !b.is_main && (showArchived || !b.archived))
            .map((b) => (
              <option key={b.id} value={b.id}>
                Main + {b.name}
              </option>
            ))}
        </select>
        <button type="button" onClick={onClose} aria-label="Fechar" className="p-2 text-zinc-600 hover:text-zinc-900 hover:bg-zinc-100 rounded-lg">
          <X className="w-4 h-4" />
        </button>
      </div>

      <div className="flex-1 overflow-y-auto">
        {loading && <p className="p-8 text-sm text-zinc-500">Carregando versões…</p>}
        {!loading && rows.length === 0 && <p className="p-8 text-sm text-zinc-500">Nenhuma versão publicada ainda.</p>}
        <div className="relative max-w-6xl mx-auto px-6 py-6">
          <svg className="absolute top-6 left-6" width={graphWidth} height={rows.length * ROW} aria-hidden>
            {paths.map((p, i) => (
              <path key={i} d={p.d} stroke={p.stroke} strokeWidth={1.75} fill="none" />
            ))}
            {rows.map((e, i) => {
              const l = lane.get(e.branch_id || '') ?? 0
              return <circle key={e.id} cx={x(l)} cy={y(i)} r={4.5} fill={e.kind === 'merge' ? color(l) : '#fff'} stroke={color(l)} strokeWidth={1.75} />
            })}
          </svg>
          <div style={{ paddingLeft: graphWidth + 8 }}>
            {rows.map((e) => {
              const l = lane.get(e.branch_id || '') ?? 0
              return (
                <button
                  key={e.id}
                  type="button"
                  onClick={() => onCompare(e)}
                  style={{ height: ROW }}
                  className="group w-full grid grid-cols-[minmax(0,1fr)_220px_110px_110px_24px] items-center gap-4 px-3 rounded-lg text-left hover:bg-zinc-50 focus:outline-none focus-visible:ring-2 focus-visible:ring-zinc-900/20"
                >
                  <span className="text-sm text-zinc-900 truncate">{entryTitle(e)}</span>
                  <span className="flex items-center gap-1.5 text-xs text-zinc-500 min-w-0">
                    <span className="w-1.5 h-1.5 rounded-full flex-shrink-0" style={{ background: color(l) }} />
                    <span className="truncate" style={l > 0 ? { color: color(l) } : undefined}>
                      {e.branch_name}
                    </span>
                    <span className="tabular-nums">v{e.version}</span>
                  </span>
                  <span className="text-xs text-zinc-500 truncate">{authorName(e.author)}</span>
                  <span className="text-xs text-zinc-500 text-right tabular-nums">{shortDate(e.created_at)}</span>
                  <ArrowRight className="w-4 h-4 text-zinc-400 invisible group-hover:visible" />
                </button>
              )
            })}
          </div>
        </div>
      </div>
    </div>,
    document.body,
  )
}
