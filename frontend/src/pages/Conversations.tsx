import { useEffect, useMemo, useRef, useState } from 'react'
import { createPortal } from 'react-dom'
import { Link, useNavigate, useParams } from 'react-router-dom'
import { AnimatePresence, motion, useReducedMotion } from 'motion/react'
import { Download, Globe, Phone, Search } from 'lucide-react'
import { api, fetchLiveCalls, type Conversation } from '../api'
import ConversationDetailView from './ConversationDetail'
import { toPrefixedId, toUuid } from '../lib/ids'

type Scope = 'all' | 'production' | 'test'

const SCOPES: { key: Scope; label: string }[] = [
  { key: 'all', label: 'Todas' },
  { key: 'production', label: 'Produção' },
  { key: 'test', label: 'Testes' },
]

const RESULT_BADGES: Record<string, { label: string; cls: string }> = {
  success: { label: 'Bem-sucedida', cls: 'bg-emerald-50 text-emerald-700' },
  failure: { label: 'Malsucedida', cls: 'bg-red-50 text-red-700' },
  unknown: { label: 'Desconhecido', cls: 'bg-zinc-100 text-zinc-600' },
}

const filterCls =
  'h-8 pl-2.5 pr-7 rounded-[10px] border border-black/10 bg-white text-[13px] font-medium transition-colors duration-75 hover:bg-zinc-50 focus:outline-none focus:border-zinc-400 cursor-pointer max-w-48'

const relativeFormat =new Intl.RelativeTimeFormat('pt-BR', { numeric: 'always' })

// Conversas recentes aparecem como "há 3 minutos"; as mais antigas, com data e hora.
function formatWhen(iso: string, now: number): string {
  const then = new Date(iso).getTime()
  const diffSecs = Math.round((now - then) / 1000)
  if (diffSecs >= 0 && diffSecs < 60) return relativeFormat.format(-Math.max(1, diffSecs), 'second')
  if (diffSecs >= 60 && diffSecs < 3600) return relativeFormat.format(-Math.floor(diffSecs / 60), 'minute')
  if (diffSecs >= 3600 && diffSecs < 6 * 3600) return relativeFormat.format(-Math.floor(diffSecs / 3600), 'hour')
  return new Date(iso).toLocaleString('pt-BR', {
    day: '2-digit',
    month: '2-digit',
    hour: '2-digit',
    minute: '2-digit',
  })
}

function formatDuration(ms: number | null): string {
  const total = Math.round((ms || 0) / 1000)
  const mins = Math.floor(total / 60)
  const secs = total % 60
  return mins > 0 ? `${mins} min ${secs} s` : `${secs} s`
}

interface ConversationHistoryProps {
  /** Mostra só as conversas deste agente (usado dentro do editor do agente). */
  agentId?: string
  title?: string
  /** Conversa aberta no painel deslizante. */
  openId?: string
  onOpenChange: (id: string | null, opts?: { replace?: boolean }) => void
}

// Página do histórico: a conversa aberta fica na URL (/conversations/<id>).
export default function Conversations() {
  // Link antigo traz UUID; a lista vem com o ID novo (conv_…).
  const id = toPrefixedId('conv', useParams<{ id: string }>().id)
  const navigate = useNavigate()
  return (
    <ConversationHistory
      openId={id}
      onOpenChange={(convId, opts) =>
        navigate(convId ? `/conversations/${convId}` : '/conversations', { replace: opts?.replace })
      }
    />
  )
}

// Conversas pedidas por página; "Carregar mais" busca a seguinte.
const PAGE_SIZE = 200

export function ConversationHistory({
  agentId,
  title = 'Histórico de conversas',
  openId,
  onOpenChange,
}: ConversationHistoryProps) {
  const reduceMotion = useReducedMotion()
  const columns = agentId
    ? ['Título', 'Data', 'Duração', 'Resultado']
    : ['Agente', 'Título', 'Data', 'Duração', 'Resultado']

  const [conversations, setConversations] = useState<Conversation[] | null>(null)
  const [scope, setScope] = useState<Scope>('all')
  const [search, setSearch] = useState('')
  const [agentFilter, setAgentFilter] = useState('')
  const [resultFilter, setResultFilter] = useState('')
  const [channelFilter, setChannelFilter] = useState('')
  const [errorMsg, setErrorMsg] = useState('')
  // Conversas em andamento agora (vem junto da recarga da lista; se falhar, a lista segue sem o marcador).
  const [liveIds, setLiveIds] = useState<Set<string>>(() => new Set())
  const [now, setNow] = useState(() => Date.now())
  // Período: filtrado no servidor, para valer sobre o histórico inteiro e não só o que já carregou.
  const [period, setPeriod] = useState<'' | 'today' | '7' | '30' | '90' | 'custom'>('')
  const [customFrom, setCustomFrom] = useState('')
  const [customTo, setCustomTo] = useState('')
  const [older, setOlder] = useState<Conversation[]>([])
  const [hasMore, setHasMore] = useState(false)
  const [loadingMore, setLoadingMore] = useState(false)
  // Já buscou até a última página: a recarga em segundo plano não deve reexibir "Carregar mais".
  const exhausted = useRef(false)

  const rangeQuery = useMemo(() => {
    const startOfDay = (d: Date) => new Date(d.getFullYear(), d.getMonth(), d.getDate())
    const localDay = (v: string) => {
      const [y, m, d] = v.split('-').map(Number)
      return new Date(y, m - 1, d)
    }
    let from: Date | null = null
    let to: Date | null = null
    if (period === 'today') from = startOfDay(new Date())
    else if (period === '7' || period === '30' || period === '90') {
      from = startOfDay(new Date())
      from.setDate(from.getDate() - (Number(period) - 1))
    } else if (period === 'custom') {
      if (customFrom) from = localDay(customFrom)
      if (customTo) {
        to = localDay(customTo)
        to.setDate(to.getDate() + 1)
      }
    }
    return `${from ? `&from=${encodeURIComponent(from.toISOString())}` : ''}${to ? `&to=${encodeURIComponent(to.toISOString())}` : ''}`
  }, [period, customFrom, customTo])
  const baseQuery = `/api/conversations?include_test=true&limit=${PAGE_SIZE}${agentId ? `&agent_id=${encodeURIComponent(agentId)}` : ''}${rangeQuery}`
  const sheetRef = useRef<HTMLDivElement | null>(null)

  useEffect(() => {
    let cancelled = false
    setOlder([])
    exhausted.current = false
    const load = () => {
      fetchLiveCalls()
        .then((calls) => {
          if (!cancelled) setLiveIds(new Set(calls.map((l) => l.conversation_id)))
        })
        .catch(() => {})
      return api<Conversation[]>(baseQuery)
        .then((list) => {
          if (cancelled) return
          setConversations(list)
          setHasMore(list.length === PAGE_SIZE && !exhausted.current)
          setErrorMsg('')
          setNow(Date.now())
        })
        .catch((e) => {
          if (!cancelled) setErrorMsg(e.message)
        })
    }
    load()
    // A análise pós-chamada chega alguns segundos depois do fim da conversa: recarrega em segundo plano.
    const timer = setInterval(() => {
      if (document.visibilityState === 'visible') load()
    }, 20000)
    return () => {
      cancelled = true
      clearInterval(timer)
      setHasMore(false)
    }
  }, [baseQuery])

  const loadMore = async () => {
    setLoadingMore(true)
    try {
      const offset = (conversations?.length || 0) + older.length
      const list = await api<Conversation[]>(`${baseQuery}&offset=${offset}`)
      setOlder((prev) => [...prev, ...list])
      exhausted.current = list.length < PAGE_SIZE
      setHasMore(!exhausted.current)
    } catch (e) {
      setErrorMsg((e as Error).message)
    } finally {
      setLoadingMore(false)
    }
  }

  // Primeira página (recarregada em segundo plano) mais as páginas antigas já pedidas, sem repetir.
  const allConversations = useMemo(() => {
    if (!conversations) return null
    const seen = new Set(conversations.map((c) => c.id))
    return [...conversations, ...older.filter((c) => !seen.has(c.id))]
  }, [conversations, older])

  const exportCsv = () => {
    const cell = (v: unknown) => `"${String(v ?? '').replace(/"/g, '""')}"`
    const rows = filtered.map((c) =>
      [
        c.id,
        c.agent_name || '',
        c.metadata?.analysis?.call_summary_title || '',
        new Date(c.started_at).toLocaleString('pt-BR'),
        c.duration_ms != null ? Math.round(c.duration_ms / 1000) : '',
        c.status,
        c.ended_reason || '',
        c.metadata?.analysis?.call_successful || '',
        c.is_test ? 'teste' : 'produção',
        c.direction || '',
        c.from_number || '',
        c.to_number || '',
        c.model || '',
        c.cost_usd ?? '',
        c.cost_brl ?? '',
        (c.metadata?.review?.tags || []).join(' | '),
      ]
        .map(cell)
        .join(';'),
    )
    const header = 'id;agente;titulo;inicio;duracao_s;status;encerramento;resultado;ambiente;canal;de;para;modelo;custo_usd;custo_brl;tags'
    // BOM para o Excel abrir os acentos certos.
    const blob = new Blob(['\ufeff' + [header, ...rows].join('\r\n')], { type: 'text/csv;charset=utf-8' })
    const a = document.createElement('a')
    a.href = URL.createObjectURL(blob)
    a.download = `conversas-${new Date().toISOString().slice(0, 10)}.csv`
    a.click()
    URL.revokeObjectURL(a.href)
  }

  const filtered = useMemo(() => {
    const term = search.trim().toLowerCase()
    return (allConversations || []).filter((c) => {
      if (scope === 'production' && c.is_test) return false
      if (scope === 'test' && !c.is_test) return false
      if (agentFilter && (c.agent_name || '') !== agentFilter) return false
      if (resultFilter) {
        const result = c.metadata?.analysis?.call_successful || 'none'
        if (result !== resultFilter) return false
      }
      if (channelFilter) {
        const isPhone = c.direction === 'inbound' || c.direction === 'outbound'
        if ((channelFilter === 'phone') !== isPhone) return false
      }
      if (!term) return true
      const title: string = c.metadata?.analysis?.call_summary_title || ''
      const tags: string[] = c.metadata?.review?.tags || []
      // A busca aceita o ID novo (conv_…) e o UUID das conversas antigas.
      return [title, c.agent_name || '', c.from_number || '', c.id, toUuid(c.id), c.model, ...tags].some((v) =>
        v.toLowerCase().includes(term),
      )
    })
  }, [allConversations, scope, search, agentFilter, resultFilter, channelFilter])

  const agentNames = useMemo(
    () =>
      [...new Set((allConversations || []).map((c) => c.agent_name || '').filter(Boolean))].sort((a, b) =>
        a.localeCompare(b, 'pt-BR'),
      ),
    [allConversations],
  )

  const openIndex = openId ? filtered.findIndex((c) => c.id === openId) : -1
  const close = () => onOpenChange(null)
  const goTo = (index: number) => onOpenChange(filtered[index].id, { replace: true })

  // Painel aberto: Esc fecha, a página por baixo não rola e o foco entra no painel.
  useEffect(() => {
    if (!openId) return
    const onKey = (e: KeyboardEvent) => {
      if (e.key === 'Escape') close()
    }
    document.addEventListener('keydown', onKey)
    const prevOverflow = document.body.style.overflow
    document.body.style.overflow = 'hidden'
    sheetRef.current?.focus()
    return () => {
      document.removeEventListener('keydown', onKey)
      document.body.style.overflow = prevOverflow
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [Boolean(openId)])

  const openRow = (e: React.MouseEvent | React.KeyboardEvent, c: Conversation) => {
    if ('ctrlKey' in e && (e.ctrlKey || e.metaKey)) {
      window.open(`/conversations/${c.id}`, '_blank', 'noopener')
      return
    }
    onOpenChange(c.id)
  }

  const counts = useMemo(() => {
    const list = allConversations || []
    return {
      all: list.length,
      production: list.filter((c) => !c.is_test).length,
      test: list.filter((c) => c.is_test).length,
    }
  }, [allConversations])

  return (
    <div className="max-w-[1040px] mx-auto pt-6">
      <h1 className="text-2xl leading-[30px] font-normal tracking-[-0.15px] text-zinc-950">{title}</h1>

      <div className="mt-5 flex flex-wrap items-center justify-between gap-3">
        <div role="tablist" aria-label="Tipo de conversa" className="inline-flex p-1 rounded-[10px] bg-zinc-100">
          {SCOPES.map((s) => {
            const selected = scope === s.key
            return (
              <button
                key={s.key}
                type="button"
                role="tab"
                aria-selected={selected}
                onClick={() => setScope(s.key)}
                className={`relative h-7 px-3 rounded-[7px] text-sm font-medium transition-colors duration-75 cursor-pointer focus:outline-none focus-visible:ring-2 focus-visible:ring-zinc-900/25 ${
                  selected ? 'text-zinc-950' : 'text-zinc-500 hover:text-zinc-900'
                }`}
              >
                {selected && (
                  <motion.span
                    layoutId="conversations-scope-pill"
                    transition={reduceMotion ? { duration: 0 } : { type: 'tween', duration: 0.15, ease: [0.4, 0, 0.2, 1] }}
                    className="absolute inset-0 rounded-[7px] bg-white border border-black/[0.075] shadow-[0_1px_2px_rgba(0,0,0,0.04)]"
                    aria-hidden="true"
                  />
                )}
                <span className="relative">
                  {s.label}
                  <span className="ml-1.5 text-zinc-400 font-normal tabular-nums">{counts[s.key]}</span>
                </span>
              </button>
            )
          })}
        </div>

        <div className="flex flex-wrap items-center gap-2">
          {!agentId && (
            <select
              value={agentFilter}
              onChange={(e) => setAgentFilter(e.target.value)}
              aria-label="Filtrar por agente"
              className={`${filterCls} ${agentFilter ? 'text-zinc-950' : 'text-zinc-600'}`}
            >
              <option value="">Todos os agentes</option>
              {agentNames.map((name) => (
                <option key={name} value={name}>
                  {name}
                </option>
              ))}
            </select>
          )}
          <select
            value={resultFilter}
            onChange={(e) => setResultFilter(e.target.value)}
            aria-label="Filtrar por resultado"
            className={`${filterCls} ${resultFilter ? 'text-zinc-950' : 'text-zinc-600'}`}
          >
            <option value="">Todos os resultados</option>
            <option value="success">Bem-sucedida</option>
            <option value="failure">Malsucedida</option>
            <option value="unknown">Desconhecido</option>
            <option value="none">Sem análise</option>
          </select>
          <select
            value={channelFilter}
            onChange={(e) => setChannelFilter(e.target.value)}
            aria-label="Filtrar por canal"
            className={`${filterCls} ${channelFilter ? 'text-zinc-950' : 'text-zinc-600'}`}
          >
            <option value="">Todos os canais</option>
            <option value="phone">Telefone</option>
            <option value="web">Navegador</option>
          </select>
          <select
            value={period}
            onChange={(e) => setPeriod(e.target.value as typeof period)}
            aria-label="Filtrar por período"
            className={`${filterCls} ${period ? 'text-zinc-950' : 'text-zinc-600'}`}
          >
            <option value="">Todo o período</option>
            <option value="today">Hoje</option>
            <option value="7">Últimos 7 dias</option>
            <option value="30">Últimos 30 dias</option>
            <option value="90">Últimos 90 dias</option>
            <option value="custom">Personalizado</option>
          </select>
          {period === 'custom' && (
            <>
              <input
                type="date"
                value={customFrom}
                max={customTo || undefined}
                onChange={(e) => setCustomFrom(e.target.value)}
                aria-label="Data inicial"
                className={filterCls}
              />
              <input
                type="date"
                value={customTo}
                min={customFrom || undefined}
                onChange={(e) => setCustomTo(e.target.value)}
                aria-label="Data final"
                className={filterCls}
              />
            </>
          )}
          {(agentFilter || resultFilter || channelFilter || period) && (
            <button
              type="button"
              onClick={() => {
                setAgentFilter('')
                setResultFilter('')
                setChannelFilter('')
                setPeriod('')
                setCustomFrom('')
                setCustomTo('')
              }}
              className="h-8 px-2 rounded-lg text-xs font-medium text-zinc-600 hover:text-zinc-950 hover:bg-zinc-100 transition-colors duration-75 cursor-pointer"
            >
              Limpar filtros
            </button>
          )}
          <button
            type="button"
            onClick={exportCsv}
            disabled={filtered.length === 0}
            title="Baixa em CSV as conversas listadas, com os filtros aplicados"
            className="h-8 px-2.5 inline-flex items-center gap-1.5 rounded-lg border border-black/10 bg-white text-xs font-medium text-zinc-800 hover:bg-zinc-50 disabled:opacity-45 cursor-pointer"
          >
            <Download className="w-3.5 h-3.5" />
            Exportar
          </button>
        </div>
      </div>

      <label className="mt-4 flex items-center gap-2.5 h-10 px-3.5 rounded-xl border border-black/10 bg-white transition-colors duration-75 focus-within:border-zinc-400">
        <Search className="w-4 h-4 text-zinc-400 flex-shrink-0" />
        <span className="sr-only">Buscar conversas</span>
        <input
          type="search"
          value={search}
          onChange={(e) => setSearch(e.target.value)}
          placeholder="Buscar por título, agente, telefone ou ID…"
          className="flex-1 min-w-0 bg-transparent text-sm text-zinc-950 placeholder:text-zinc-400 focus:outline-none"
        />
      </label>

      {errorMsg && (
        <p className="mt-4 px-3 py-2.5 rounded-xl bg-red-50 text-sm text-red-700">
          Não foi possível carregar as conversas: {errorMsg}
        </p>
      )}

      <div className="mt-4 overflow-x-auto">
        <table className="w-full text-sm text-left border-separate border-spacing-0">
          <thead>
            <tr className="text-zinc-500">
              {columns.map((h, i) => (
                <th
                  key={h}
                  scope="col"
                  className={`relative h-10 px-2.5 font-normal border-b border-black/[0.075] whitespace-nowrap ${
                    h === 'Duração' ? 'text-right' : ''
                  } ${
                    i > 0
                      ? 'before:absolute before:left-0 before:top-3 before:h-4 before:w-px before:bg-black/[0.075]'
                      : ''
                  }`}
                >
                  {h}
                </th>
              ))}
            </tr>
          </thead>
          <tbody>
            <tr aria-hidden="true">
              <td colSpan={columns.length} className="h-3" />
            </tr>
            {conversations === null &&
              !errorMsg &&
              Array.from({ length: 8 }).map((_, i) => (
                <tr key={i} aria-hidden="true">
                  {[28, 52, 24, 14, 20].slice(agentId ? 1 : 0).map((w, j) => (
                    <td key={j} className="h-12 px-2.5">
                      <div className="h-4 rounded-md bg-zinc-100 animate-pulse" style={{ width: `${w + ((i * 7 + j * 5) % 24)}%` }} />
                    </td>
                  ))}
                </tr>
              ))}

            {conversations !== null && filtered.length === 0 && (
              <tr>
                <td colSpan={columns.length} className="py-16 text-center text-zinc-500">
                  {conversations.length === 0
                    ? agentId
                      ? 'Este agente ainda não tem conversas. Use a Pré-visualização ou ligue para o número dele para ver a primeira aqui.'
                      : 'Ainda não há conversas. Teste um agente ou ligue para um número conectado para ver a primeira aqui.'
                    : 'Nenhuma conversa corresponde à busca.'}
                </td>
              </tr>
            )}

            {filtered.map((c) => {
              const analysis = c.metadata?.analysis
              const title: string = analysis?.call_summary_title || ''
              const isPhone = c.direction === 'inbound' || c.direction === 'outbound'
              const result = analysis?.call_successful as string | undefined
              const badge = result ? RESULT_BADGES[result] || RESULT_BADGES.unknown : null
              const isOpen = c.id === openId
              const cell = `h-12 px-2.5 transition-colors duration-75 ${
                isOpen ? 'bg-zinc-100' : 'group-hover:bg-zinc-100/70 group-focus-visible:bg-zinc-100/70'
              }`
              return (
                <tr
                  key={c.id}
                  tabIndex={0}
                  role="link"
                  aria-label={`Abrir conversa ${title || 'sem título'} com ${c.agent_name || 'agente'}`}
                  onClick={(e) => openRow(e, c)}
                  onKeyDown={(e) => {
                    if (e.key === 'Enter') openRow(e, c)
                  }}
                  className="group cursor-pointer focus:outline-none"
                >
                  {!agentId && (
                    <td className={`${cell} rounded-l-lg text-zinc-950 whitespace-nowrap`}>
                      {c.agent_name || 'Agente'}
                    </td>
                  )}
                  <td className={`${cell} max-w-0 ${agentId ? 'rounded-l-lg w-[52%]' : 'w-[42%]'}`}>
                    <div className="flex items-center gap-2 min-w-0">
                      <span className={`truncate ${title ? 'text-zinc-950' : 'text-zinc-500'}`}>
                        {title || 'Conversa sem título'}
                      </span>
                      {liveIds.has(c.id) && (
                        <Link
                          to={`/live/${c.id}`}
                          onClick={(e) => e.stopPropagation()}
                          onKeyDown={(e) => e.stopPropagation()}
                          title="Acompanhar esta chamada ao vivo"
                          className="inline-flex items-center gap-1.5 px-1.5 py-0.5 rounded-md bg-emerald-50 text-[11px] font-medium text-emerald-700 flex-shrink-0 hover:bg-emerald-100 transition-colors duration-75 focus:outline-none focus-visible:ring-2 focus-visible:ring-emerald-600/30"
                        >
                          <span className="w-1.5 h-1.5 rounded-full bg-emerald-500 animate-pulse motion-reduce:animate-none" aria-hidden="true" />
                          Ao vivo
                        </Link>
                      )}
                      {c.is_test && (
                        <span className="px-1.5 py-0.5 rounded-md bg-zinc-100 group-hover:bg-zinc-200/70 text-[11px] font-medium text-zinc-600 flex-shrink-0 transition-colors duration-75">
                          Teste
                        </span>
                      )}
                      {((c.metadata?.review?.tags as string[] | undefined) || []).slice(0, 2).map((tag) => (
                        <span
                          key={tag}
                          className="px-1.5 py-0.5 rounded-md border border-black/10 text-[11px] font-medium text-zinc-700 flex-shrink-0 max-w-28 truncate"
                        >
                          {tag}
                        </span>
                      ))}
                      {c.metadata?.review?.rating === 'bad' && (
                        <span className="px-1.5 py-0.5 rounded-md bg-red-50 text-[11px] font-medium text-red-700 flex-shrink-0">
                          Avaliada como ruim
                        </span>
                      )}
                    </div>
                  </td>
                  <td className={`${cell} text-zinc-950 whitespace-nowrap`}>
                    <span className="inline-flex items-center gap-2" title={new Date(c.started_at).toLocaleString('pt-BR')}>
                      {isPhone ? (
                        <Phone className="w-3.5 h-3.5 text-zinc-400" aria-label="Telefone" />
                      ) : (
                        <Globe className="w-3.5 h-3.5 text-zinc-400" aria-label="Navegador" />
                      )}
                      {formatWhen(c.started_at, now)}
                    </span>
                  </td>
                  <td className={`${cell} text-zinc-950 text-right tabular-nums whitespace-nowrap`}>
                    {formatDuration(c.duration_ms)}
                  </td>
                  <td className={`${cell} rounded-r-lg whitespace-nowrap`}>
                    {badge ? (
                      <span className={`inline-flex px-2 py-0.5 rounded-full text-xs font-medium ${badge.cls}`}>
                        {badge.label}
                      </span>
                    ) : c.status === 'failed' ? (
                      <span className="inline-flex px-2 py-0.5 rounded-full text-xs font-medium bg-red-50 text-red-700">
                        Falhou
                      </span>
                    ) : (
                      <span className="text-zinc-400">Sem análise</span>
                    )}
                  </td>
                </tr>
              )
            })}
          </tbody>
        </table>
      </div>

      {hasMore && (
        <div className="flex justify-center pt-4">
          <button
            type="button"
            onClick={loadMore}
            disabled={loadingMore}
            className="h-9 px-4 rounded-xl border border-black/10 bg-white text-sm font-medium text-zinc-800 hover:bg-zinc-50 disabled:opacity-45 cursor-pointer"
          >
            {loadingMore ? 'Carregando...' : 'Carregar conversas mais antigas'}
          </button>
        </div>
      )}

      {/* Detalhe da conversa: painel que desliza da direita por cima da lista */}
      {createPortal(
        <AnimatePresence>
          {openId && (
            <>
              <motion.div
                key="conversation-veil"
                className="fixed inset-0 z-40 bg-zinc-300/30"
                initial={{ opacity: 0 }}
                animate={{ opacity: 1 }}
                exit={{ opacity: 0 }}
                transition={{ duration: reduceMotion ? 0 : 0.2 }}
                onClick={close}
                aria-hidden="true"
              />
              <motion.div
                key="conversation-sheet"
                ref={sheetRef}
                role="dialog"
                aria-modal="true"
                aria-label="Detalhes da conversa"
                tabIndex={-1}
                className="fixed inset-0 z-50 bg-white shadow-[-12px_0_32px_-12px_rgba(0,0,0,0.18)] focus:outline-none"
                initial={reduceMotion ? { opacity: 0 } : { x: '100%' }}
                animate={reduceMotion ? { opacity: 1 } : { x: 0 }}
                exit={reduceMotion ? { opacity: 0 } : { x: '100%' }}
                transition={
                  reduceMotion
                    ? { duration: 0.12 }
                    : { type: 'tween', duration: 0.32, ease: [0.32, 0.72, 0, 1] }
                }
              >
                <ConversationDetailView
                  id={openId}
                  onClose={close}
                  position={openIndex >= 0 ? { index: openIndex, total: filtered.length } : undefined}
                  onPrev={openIndex > 0 ? () => goTo(openIndex - 1) : undefined}
                  onNext={
                    openIndex >= 0 && openIndex < filtered.length - 1 ? () => goTo(openIndex + 1) : undefined
                  }
                />
              </motion.div>
            </>
          )}
        </AnimatePresence>,
        document.body,
      )}
    </div>
  )
}
