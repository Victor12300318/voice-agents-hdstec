import { Fragment, useEffect, useState } from 'react'
import { Link } from 'react-router-dom'
import { ArrowUpRight, BarChart3, Bot, Check, ChevronDown, ChevronRight, Copy, GitBranch, Hash, ScrollText } from 'lucide-react'
import { api, type ToolWithStats } from '../api'
import Button from './Button'

type DayStats = { day: string; calls: number; errors: number; avg_latency_ms: number }
type Stats = {
  calls: number
  avg_latency_ms: number
  period_days: number
  period_calls: number
  period_errors: number
  period_avg_latency_ms: number
  days: DayStats[]
  agents: { id: string; name: string }[]
}

type Execution = {
  id: string
  agent_id: string
  agent_name: string
  branch_name: string
  conversation_id: string
  request: unknown
  response: unknown
  status: 'success' | 'error' | 'rejected' | string
  execution_time_ms: number
  created_at: string
}

const seconds = (ms: number) => `${(ms / 1000).toLocaleString('pt-BR', { minimumFractionDigits: 2, maximumFractionDigits: 2 })}s`
const dayLabel = (iso: string) => {
  const [, m, d] = iso.split('-')
  return `${d}/${m}`
}

function CopyButton({ text, label = 'Copiar' }: { text: string; label?: string }) {
  const [done, setDone] = useState(false)
  return (
    <button
      type="button"
      onClick={() => {
        navigator.clipboard.writeText(text)
        setDone(true)
        setTimeout(() => setDone(false), 1500)
      }}
      className="inline-flex items-center gap-1 text-xs text-zinc-600 hover:text-zinc-900"
    >
      {done ? 'Copiado' : label}
      {done ? <Check className="w-3.5 h-3.5" /> : <Copy className="w-3.5 h-3.5" />}
    </button>
  )
}

/* Barras por dia, com a escala escrita no eixo e o valor de cada dia no título da barra. */
function DayBars({ days, value, max, format, emptyText }: { days: DayStats[]; value: (d: DayStats) => number | null; max: number; format: (v: number) => string; emptyText: string }) {
  const hasData = days.some((d) => d.calls > 0)
  const top = max > 0 ? max : 1
  return (
    <div>
      <div className="relative h-40 border-b border-zinc-200">
        {[1, 0.5].map((f) => (
          <div key={f} className="absolute inset-x-0 border-t border-zinc-100" style={{ bottom: `${f * 100}%` }}>
            <span className="absolute -top-2 left-0 pr-2 text-[11px] text-zinc-500 bg-white tabular-nums">{format(top * f)}</span>
          </div>
        ))}
        {!hasData && <p className="absolute inset-0 flex items-center justify-center text-sm text-zinc-500">{emptyText}</p>}
        <div className="absolute inset-0 left-12 flex items-end gap-2">
          {days.map((d) => {
            const v = value(d)
            return (
              <div key={d.day} className="flex-1 h-full flex items-end" title={v === null ? `${dayLabel(d.day)}: sem chamadas` : `${dayLabel(d.day)}: ${format(v)} em ${d.calls} chamadas`}>
                {v !== null && <div className="w-full rounded-t bg-zinc-800" style={{ height: `${Math.max(v > 0 ? 2 : 0, (v / top) * 100)}%` }} />}
              </div>
            )
          })}
        </div>
      </div>
      <div className="ml-12 flex gap-2 pt-1.5">
        {days.map((d) => (
          <span key={d.day} className="flex-1 text-center text-[11px] text-zinc-500 tabular-nums">
            {dayLabel(d.day)}
          </span>
        ))}
      </div>
    </div>
  )
}

export function ToolOverview({ tool }: { tool: ToolWithStats }) {
  const [days, setDays] = useState(7)
  const [stats, setStats] = useState<Stats | null>(null)
  const [error, setError] = useState('')

  useEffect(() => {
    let alive = true
    setStats(null)
    setError('')
    api<Stats>(`/api/tools/${tool.id}/stats?days=${days}`)
      .then((s) => alive && setStats(s))
      .catch((e) => alive && setError(e.message || 'Não foi possível carregar as estatísticas.'))
    return () => {
      alive = false
    }
  }, [tool.id, days])

  const fact = 'flex items-start gap-3'
  const errorRate = stats && stats.period_calls > 0 ? (stats.period_errors / stats.period_calls) * 100 : 0
  const maxLatency = stats ? Math.max(...stats.days.map((d) => d.avg_latency_ms), 0) : 0

  return (
    <div className="grid grid-cols-1 lg:grid-cols-[minmax(0,5fr)_minmax(0,7fr)] gap-8">
      <div className="space-y-5">
        <div className={fact}>
          <Hash className="w-4 h-4 text-zinc-700 mt-0.5 flex-shrink-0" />
          <div className="min-w-0 flex-1">
            <div className="text-sm font-medium text-zinc-900">ID da ferramenta</div>
            <div className="text-sm text-zinc-500 font-mono truncate">{tool.id}</div>
          </div>
          <CopyButton text={tool.id} />
        </div>
        <div className={fact}>
          <BarChart3 className="w-4 h-4 text-zinc-700 mt-0.5 flex-shrink-0" />
          <div>
            <div className="text-sm font-medium text-zinc-900">Uso</div>
            <div className="text-sm text-zinc-500">
              {stats
                ? stats.calls === 0
                  ? 'Nenhuma chamada até agora'
                  : `${stats.calls.toLocaleString('pt-BR')} ${stats.calls === 1 ? 'chamada' : 'chamadas'}, latência média de ${seconds(stats.avg_latency_ms)}`
                : 'Carregando…'}
            </div>
          </div>
        </div>
        <div className={fact}>
          <Bot className="w-4 h-4 text-zinc-700 mt-0.5 flex-shrink-0" />
          <div className="min-w-0">
            <div className="text-sm font-medium text-zinc-900">
              {stats && stats.agents.length === 0 ? 'Nenhum agente depende desta ferramenta' : 'Agentes que usam'}
            </div>
            {stats && stats.agents.length > 0 && (
              <div className="flex flex-wrap gap-1.5 mt-1.5">
                {stats.agents.map((a) => (
                  <Link key={a.id} to={`/agents/${a.id}?tab=tools`} className="px-2 py-0.5 rounded-lg border border-zinc-200 text-sm text-zinc-800 hover:bg-zinc-50">
                    {a.name}
                  </Link>
                ))}
              </div>
            )}
          </div>
        </div>
        {tool.description && (
          <div className={fact}>
            <ScrollText className="w-4 h-4 text-zinc-700 mt-0.5 flex-shrink-0" />
            <div>
              <div className="text-sm font-medium text-zinc-900">Descrição</div>
              <div className="text-sm text-zinc-500">{tool.description}</div>
            </div>
          </div>
        )}
      </div>

      <div className="space-y-4 min-w-0">
        <label className="inline-flex items-center gap-2 pl-3 pr-1 py-0.5 border border-zinc-200 rounded-lg text-sm text-zinc-600 bg-white">
          Período
          <select value={days} onChange={(e) => setDays(Number(e.target.value))} className="py-1.5 bg-transparent text-zinc-900 font-medium focus:outline-none cursor-pointer">
            <option value={7}>Últimos 7 dias</option>
            <option value={14}>Últimos 14 dias</option>
            <option value={30}>Últimos 30 dias</option>
          </select>
        </label>
        {error && <p className="text-sm text-red-700">{error}</p>}
        <div className="border border-zinc-200 rounded-2xl p-5 space-y-4">
          <div>
            <h3 className="text-sm font-medium text-zinc-900">Taxa média de erro</h3>
            <p className="text-xl text-zinc-600 tabular-nums">{stats ? `${errorRate.toLocaleString('pt-BR', { maximumFractionDigits: 1 })}%` : '–'}</p>
          </div>
          <DayBars
            days={stats?.days || []}
            value={(d) => (d.calls > 0 ? (d.errors / d.calls) * 100 : null)}
            max={100}
            format={(v) => `${v.toLocaleString('pt-BR', { maximumFractionDigits: 1 })}%`}
            emptyText={stats ? 'Sem chamadas no período' : 'Carregando…'}
          />
        </div>
        <div className="border border-zinc-200 rounded-2xl p-5 space-y-4">
          <div>
            <h3 className="text-sm font-medium text-zinc-900">Latência média</h3>
            <p className="text-xl text-zinc-600 tabular-nums">{stats && stats.period_calls > 0 ? seconds(stats.period_avg_latency_ms) : '–'}</p>
          </div>
          <DayBars
            days={stats?.days || []}
            value={(d) => (d.calls > 0 ? d.avg_latency_ms : null)}
            max={maxLatency}
            format={seconds}
            emptyText={stats ? 'Sem chamadas no período' : 'Carregando…'}
          />
        </div>
      </div>
    </div>
  )
}

function JsonBlock({ title, value }: { title: string; value: unknown }) {
  const [open, setOpen] = useState(true)
  const text = typeof value === 'string' ? value : JSON.stringify(value ?? {}, null, 2)
  return (
    <div>
      <div className="flex items-center justify-between">
        <button type="button" onClick={() => setOpen(!open)} aria-expanded={open} className="inline-flex items-center gap-1.5 text-xs text-zinc-600 hover:text-zinc-900">
          {open ? <ChevronDown className="w-3.5 h-3.5" /> : <ChevronRight className="w-3.5 h-3.5" />}
          {title}
        </button>
        <CopyButton text={text} />
      </div>
      {open && (
        <pre className="mt-1.5 p-3 bg-white border border-zinc-200 rounded-xl text-xs font-mono text-zinc-800 whitespace-pre-wrap break-words max-h-80 overflow-y-auto">{text}</pre>
      )}
    </div>
  )
}

const STATUS: Record<string, { label: string; cls: string }> = {
  success: { label: 'Sucesso', cls: 'bg-emerald-100 text-emerald-800' },
  error: { label: 'Erro', cls: 'bg-red-100 text-red-800' },
  rejected: { label: 'Recusada', cls: 'bg-amber-100 text-amber-800' },
}

const PAGE = 50

export function ToolLogs({ tool }: { tool: ToolWithStats }) {
  const [status, setStatus] = useState('')
  const [range, setRange] = useState('all')
  const [rows, setRows] = useState<Execution[]>([])
  const [loading, setLoading] = useState(true)
  const [more, setMore] = useState(false)
  const [error, setError] = useState('')
  const [open, setOpen] = useState<string | null>(null)

  const load = (offset: number) => {
    const q = new URLSearchParams({ limit: String(PAGE), offset: String(offset) })
    if (status) q.set('status', status)
    if (range !== 'all') q.set('from', new Date(Date.now() - Number(range) * 86_400_000).toISOString())
    setLoading(true)
    return api<{ executions: Execution[] }>(`/api/tools/${tool.id}/executions?${q}`)
      .then((r) => {
        const list = r.executions || []
        setRows((prev) => (offset === 0 ? list : [...prev, ...list]))
        setMore(list.length === PAGE)
        setError('')
      })
      .catch((e) => setError(e.message || 'Não foi possível carregar os registros.'))
      .finally(() => setLoading(false))
  }

  useEffect(() => {
    setOpen(null)
    load(0)
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [tool.id, status, range])

  const url = (tool.config as any)?.url as string | undefined
  const method = ((tool.config as any)?.method as string | undefined) || 'POST'
  const select = 'px-3 py-1.5 bg-white border border-zinc-200 rounded-lg text-sm text-zinc-800 focus:outline-none focus:ring-1 focus:ring-zinc-900'

  return (
    <div className="space-y-4">
      <h3 className="flex items-center gap-2 text-sm font-medium text-zinc-900">
        <ScrollText className="w-4 h-4" />
        Registros da ferramenta
      </h3>
      <div className="flex items-center gap-2">
        <select aria-label="Situação" value={status} onChange={(e) => setStatus(e.target.value)} className={select}>
          <option value="">Todos</option>
          <option value="success">Sucesso</option>
          <option value="error">Erro</option>
          <option value="rejected">Recusada</option>
        </select>
        <select aria-label="Intervalo de datas" value={range} onChange={(e) => setRange(e.target.value)} className={select}>
          <option value="all">Todo o período</option>
          <option value="1">Últimas 24 horas</option>
          <option value="7">Últimos 7 dias</option>
          <option value="30">Últimos 30 dias</option>
        </select>
      </div>

      {error && <p className="text-sm text-red-700">{error}</p>}

      <div className="border border-zinc-200 rounded-xl overflow-hidden">
        <table className="w-full text-left text-sm">
          <thead className="text-zinc-500 border-b border-zinc-200">
            <tr>
              <th className="w-9" />
              <th className="font-medium py-2.5 pr-4">Tempo</th>
              <th className="font-medium py-2.5 pr-4">Agente</th>
              <th className="font-medium py-2.5 pr-4">Status</th>
              <th className="font-medium py-2.5 pr-4 text-right">Latência</th>
              <th className="font-medium py-2.5 pr-4 text-right">Conversa</th>
            </tr>
          </thead>
          <tbody>
            {rows.map((e) => {
              const isOpen = open === e.id
              const st = STATUS[e.status] || { label: e.status, cls: 'bg-zinc-100 text-zinc-700' }
              return (
                <Fragment key={e.id}>
                  <tr onClick={() => setOpen(isOpen ? null : e.id)} className={`cursor-pointer border-b border-zinc-100 ${isOpen ? 'bg-zinc-50' : 'hover:bg-zinc-50/70'}`}>
                    <td className="pl-3">
                      <button type="button" aria-expanded={isOpen} aria-label={isOpen ? 'Recolher registro' : 'Abrir registro'} className="p-1 text-zinc-500">
                        {isOpen ? <ChevronDown className="w-4 h-4" /> : <ChevronRight className="w-4 h-4" />}
                      </button>
                    </td>
                    <td className="py-2.5 pr-4 whitespace-nowrap tabular-nums text-zinc-900">
                      {new Date(e.created_at).toLocaleString('pt-BR', { dateStyle: 'short', timeStyle: 'short' })}
                    </td>
                    <td className="py-2.5 pr-4">
                      <span className="text-zinc-900">{e.agent_name || '–'}</span>
                      {e.branch_name && (
                        <span className="ml-2 inline-flex items-center gap-1 px-1.5 py-0.5 rounded-md bg-zinc-100 text-zinc-700 text-xs font-medium">
                          <GitBranch className="w-3 h-3" />
                          {e.branch_name}
                        </span>
                      )}
                    </td>
                    <td className="py-2.5 pr-4">
                      <span className={`px-2 py-0.5 rounded-full text-xs font-medium ${st.cls}`}>{st.label}</span>
                    </td>
                    <td className="py-2.5 pr-4 text-right tabular-nums text-zinc-900">{seconds(e.execution_time_ms)}</td>
                    <td className="py-2.5 pr-4 text-right">
                      <a
                        href={`/conversations/${e.conversation_id}`}
                        target="_blank"
                        rel="noreferrer"
                        onClick={(ev) => ev.stopPropagation()}
                        className="inline-flex items-center gap-1 px-2 py-1 rounded-lg border border-zinc-200 text-xs font-medium text-zinc-900 hover:bg-white"
                      >
                        Visualizar
                        <ArrowUpRight className="w-3.5 h-3.5" />
                      </a>
                    </td>
                  </tr>
                  {isOpen && (
                    <tr className="bg-zinc-50 border-b border-zinc-200">
                      <td colSpan={6} className="px-4 py-4 space-y-4">
                        {url && (
                          <div>
                            <div className="text-xs text-zinc-600 mb-1.5">URL solicitada</div>
                            <div className="flex items-center gap-2 text-sm text-zinc-900 break-all">
                              <span className="px-2 py-0.5 rounded-full border border-zinc-200 bg-white text-xs font-medium">{method}</span>
                              {url}
                            </div>
                          </div>
                        )}
                        <div className="space-y-4 mt-4">
                          <JsonBlock title="Parâmetros enviados pelo modelo" value={e.request} />
                          <JsonBlock title="Resposta" value={e.response} />
                        </div>
                      </td>
                    </tr>
                  )}
                </Fragment>
              )
            })}
            {!loading && rows.length === 0 && (
              <tr>
                <td colSpan={6} className="py-12 text-center text-sm text-zinc-500">
                  {status || range !== 'all' ? 'Nenhuma execução com esses filtros.' : 'Esta ferramenta ainda não foi executada.'}
                </td>
              </tr>
            )}
          </tbody>
        </table>
      </div>

      {loading && <p className="text-sm text-zinc-500">Carregando registros…</p>}
      {more && !loading && (
        <Button variant="secondary" onClick={() => load(rows.length)}>
          Carregar mais
        </Button>
      )}
    </div>
  )
}
