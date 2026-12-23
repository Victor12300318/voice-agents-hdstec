import { useEffect, useLayoutEffect, useMemo, useRef, useState } from 'react'
import { createPortal } from 'react-dom'
import { useNavigate, useParams } from 'react-router-dom'
import { AnimatePresence, motion, useReducedMotion } from 'motion/react'
import { ArrowDown, Eye, Globe, Phone, X } from 'lucide-react'
import { fetchLiveCalls, sendLiveCommand, type LiveCall, type LiveCapabilities, type LiveTransferTarget } from '../api'
import Button from '../components/Button'
import Modal from '../components/Modal'
import TranscriptList from '../components/TranscriptList'
import { ENDED_REASONS, buildTimeline } from '../lib/conversationTimeline'
import { toPrefixedId } from '../lib/ids'
import { useLiveMonitor } from '../lib/useLiveMonitor'

const CHANNEL_LABELS: Record<LiveCall['channel'], string> = {
  web: 'Navegador',
  twilio: 'Twilio',
  sip: 'SIP',
  jambonz: 'Jambonz',
}

const POLL_MS = 3000

function channelLabel(call: LiveCall): string {
  return CHANNEL_LABELS[call.channel] || call.channel || '—'
}

// Telefonia: o número do cliente (quem ligou, ou quem foi chamado). Navegador: sem número (o canal já diz).
function contactLabel(call: LiveCall): string {
  if (call.channel === 'web') return '—'
  const number = call.direction === 'outbound' ? call.to_number : call.from_number
  return number || '—'
}

// mm:ss, ou h:mm:ss a partir de uma hora.
function formatElapsed(startedAt: string, now: number): string {
  const started = new Date(startedAt).getTime()
  const total = isNaN(started) ? 0 : Math.max(0, Math.floor((now - started) / 1000))
  const h = Math.floor(total / 3600)
  const m = Math.floor((total % 3600) / 60)
  const s = String(total % 60).padStart(2, '0')
  return h > 0 ? `${h}:${String(m).padStart(2, '0')}:${s}` : `${m}:${s}`
}

// Relógio de 1 s para as durações; parado quando `active` é falso.
function useNow(active: boolean): number {
  const [now, setNow] = useState(() => Date.now())
  useEffect(() => {
    if (!active) {
      setNow(Date.now())
      return
    }
    setNow(Date.now())
    const timer = setInterval(() => setNow(Date.now()), 1000)
    return () => clearInterval(timer)
  }, [active])
  return now
}

function LiveMarker() {
  return (
    <span className="inline-flex items-center gap-1.5 text-xs font-medium text-emerald-700 whitespace-nowrap">
      <span className="w-2 h-2 rounded-full bg-emerald-500 animate-pulse motion-reduce:animate-none" aria-hidden="true" />
      Ao vivo
    </span>
  )
}

// Página "Ao vivo": a lista das chamadas em andamento e, em /live/:id, o acompanhamento de uma delas.
export default function LiveCalls({ isAdmin }: { isAdmin: boolean }) {
  const id = toPrefixedId('conv', useParams<{ id: string }>().id)
  const navigate = useNavigate()
  const reduceMotion = useReducedMotion()
  const sheetRef = useRef<HTMLDivElement | null>(null)
  // Um diálogo de comando aberto por cima do painel: o Esc fecha só o diálogo, não o painel.
  const dialogOpen = useRef(false)

  const [calls, setCalls] = useState<LiveCall[] | null>(null)
  const [failed, setFailed] = useState(false)
  const now = useNow(calls !== null && calls.length > 0)

  // Atualiza a cada 3 s com a aba visível; ao voltar para a aba, atualiza na hora.
  useEffect(() => {
    let cancelled = false
    let inFlight = false
    const load = async () => {
      if (inFlight || document.visibilityState !== 'visible') return
      inFlight = true
      try {
        const list = await fetchLiveCalls()
        if (cancelled) return
        setCalls(list)
        setFailed(false)
      } catch {
        // Mantém a última lista boa na tela.
        if (!cancelled) setFailed(true)
      } finally {
        inFlight = false
      }
    }
    load()
    const timer = setInterval(load, POLL_MS)
    const onVisible = () => {
      if (document.visibilityState === 'visible') load()
    }
    document.addEventListener('visibilitychange', onVisible)
    return () => {
      cancelled = true
      clearInterval(timer)
      document.removeEventListener('visibilitychange', onVisible)
    }
  }, [])

  const sorted = useMemo(
    () => [...(calls || [])].sort((a, b) => new Date(b.started_at).getTime() - new Date(a.started_at).getTime()),
    [calls],
  )

  const close = () => navigate('/live')

  // Painel aberto: Esc fecha, a página por baixo não rola e o foco entra no painel.
  useEffect(() => {
    if (!id) return
    const onKey = (e: KeyboardEvent) => {
      if (e.key === 'Escape' && !dialogOpen.current) navigate('/live')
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
  }, [Boolean(id)])

  const openRow = (e: React.MouseEvent | React.KeyboardEvent, c: LiveCall) => {
    if ('ctrlKey' in e && (e.ctrlKey || e.metaKey)) {
      window.open(`/live/${c.conversation_id}`, '_blank', 'noopener')
      return
    }
    navigate(`/live/${c.conversation_id}`)
  }

  const columns = ['Agente', 'Contato', 'Canal', 'Duração', 'Última fala']

  return (
    <div className="max-w-[1040px] mx-auto pt-6">
      <h1 className="text-2xl leading-[30px] font-normal tracking-[-0.15px] text-zinc-950">Chamadas ao vivo</h1>

      {failed && (
        <p role="status" className="mt-4 inline-flex items-center gap-2 text-xs text-zinc-500">
          <span className="w-1.5 h-1.5 rounded-full bg-amber-500" aria-hidden="true" />
          Sem conexão com o servidor — tentando de novo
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

            {calls === null &&
              !failed &&
              Array.from({ length: 3 }).map((_, i) => (
                <tr key={i} aria-hidden="true">
                  {[24, 20, 14, 10, 46].map((w, j) => (
                    <td key={j} className="h-12 px-2.5">
                      <div className="h-4 rounded-md bg-zinc-100 animate-pulse" style={{ width: `${w + ((i * 7 + j * 5) % 24)}%` }} />
                    </td>
                  ))}
                </tr>
              ))}

            {calls !== null && sorted.length === 0 && (
              <tr>
                <td colSpan={columns.length} className="py-16 text-center">
                  <p className="text-zinc-500">Nenhuma chamada em andamento.</p>
                  <p className="mt-1 text-xs text-zinc-400">Esta lista se atualiza sozinha.</p>
                </td>
              </tr>
            )}

            {sorted.map((c) => {
              const isOpen = c.conversation_id === id
              const cell = `h-12 px-2.5 transition-colors duration-75 ${
                isOpen ? 'bg-zinc-100' : 'group-hover:bg-zinc-100/70 group-focus-visible:bg-zinc-100/70'
              }`
              const phone = c.channel !== 'web'
              return (
                <tr
                  key={c.conversation_id}
                  tabIndex={0}
                  role="link"
                  aria-label={`Acompanhar chamada de ${c.agent_name || 'agente'}`}
                  onClick={(e) => openRow(e, c)}
                  onKeyDown={(e) => {
                    if (e.key === 'Enter') openRow(e, c)
                  }}
                  className="group cursor-pointer focus:outline-none"
                >
                  <td className={`${cell} rounded-l-lg text-zinc-950 whitespace-nowrap`}>
                    <div className="flex items-center gap-2">
                      <span>{c.agent_name || 'Agente'}</span>
                      {c.is_test && (
                        <span className="px-1.5 py-0.5 rounded-md bg-zinc-100 group-hover:bg-zinc-200/70 text-[11px] font-medium text-zinc-600 flex-shrink-0 transition-colors duration-75">
                          Teste
                        </span>
                      )}
                      {c.monitors > 0 && (
                        <span className="inline-flex items-center gap-1 text-[11px] text-zinc-500 flex-shrink-0">
                          <Eye className="w-3 h-3" aria-hidden="true" />
                          {c.monitors} acompanhando
                        </span>
                      )}
                    </div>
                  </td>
                  <td className={`${cell} text-zinc-950 whitespace-nowrap`}>
                    <span className="inline-flex items-center gap-2">
                      {phone && <Phone className="w-3.5 h-3.5 text-zinc-400" aria-hidden="true" />}
                      {contactLabel(c)}
                    </span>
                  </td>
                  <td className={`${cell} text-zinc-950 whitespace-nowrap`}>{channelLabel(c)}</td>
                  <td className={`${cell} text-zinc-950 text-right tabular-nums whitespace-nowrap`}>
                    {formatElapsed(c.started_at, now)}
                  </td>
                  <td className={`${cell} rounded-r-lg max-w-0 w-[34%] min-w-48`}>
                    {c.status === 'starting' ? (
                      <span className="text-zinc-400">Conectando…</span>
                    ) : c.last_text ? (
                      <div className="truncate">
                        <span className="text-zinc-500">{c.last_speaker === 'caller' ? 'Cliente' : 'Agente'}: </span>
                        <span className="text-zinc-950">{c.last_text}</span>
                      </div>
                    ) : (
                      <span className="text-zinc-400">—</span>
                    )}
                  </td>
                </tr>
              )
            })}
          </tbody>
        </table>
      </div>

      {/* Acompanhamento da chamada: painel que desliza da direita por cima da lista */}
      {createPortal(
        <AnimatePresence>
          {id && (
            <>
              <motion.div
                key="live-veil"
                className="fixed inset-0 z-40 bg-zinc-300/30"
                initial={{ opacity: 0 }}
                animate={{ opacity: 1 }}
                exit={{ opacity: 0 }}
                transition={{ duration: reduceMotion ? 0 : 0.2 }}
                onClick={close}
                aria-hidden="true"
              />
              <motion.div
                key="live-sheet"
                ref={sheetRef}
                role="dialog"
                aria-modal="true"
                aria-label="Chamada ao vivo"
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
                <LiveCallView
                  id={id}
                  listed={sorted.find((c) => c.conversation_id === id)}
                  onClose={close}
                  isAdmin={isAdmin}
                  dialogOpen={dialogOpen}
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

// Quão perto do fim (em px) ainda conta como "está acompanhando o fim".
const BOTTOM_SLACK = 80

const NO_CAPABILITIES: LiveCapabilities = { end_call: false, transfer_targets: [] }

// Confirmação em andamento: escolher o destino da transferência ou confirmar o comando.
type CommandDialog =
  | { step: 'pick' }
  | { step: 'end' }
  | { step: 'transfer'; target: LiveTransferTarget }

function LiveCallView({
  id,
  listed,
  onClose,
  isAdmin,
  dialogOpen,
}: {
  id: string
  listed?: LiveCall
  onClose: () => void
  isAdmin: boolean
  dialogOpen: React.MutableRefObject<boolean>
}) {
  const navigate = useNavigate()
  const reduceMotion = useReducedMotion()
  const monitor = useLiveMonitor(id)
  const { state, events, truncated, ended } = monitor
  // Antes do snapshot, usa o que a lista já sabe da chamada.
  const call = monitor.call || listed || null
  const over = state === 'ended' || state === 'unavailable'
  const now = useNow(!over)

  const agentName = call?.agent_name || 'Agente'
  const timeline = useMemo(
    () => (call ? buildTimeline(events.map((e) => ({ ...e, id: e.seq })), call.started_at, agentName) : []),
    [events, call?.started_at, agentName],
  )

  // Comandos do operador (só administradores, só com a chamada no ar). As capacidades podem mudar durante a chamada
  // (ex.: passa para outro agente); a lista de chamadas, que a página já atualiza a cada poucos segundos com a aba
  // visível, é a fonte mais recente — o snapshot do monitor vale até ela chegar.
  const caps = (listed?.capabilities ?? monitor.call?.capabilities) || NO_CAPABILITIES
  const targets = caps.transfer_targets || []
  const canAct = isAdmin && !over && (caps.end_call || targets.length > 0)
  const [dialog, setDialog] = useState<CommandDialog | null>(null)
  const [busy, setBusy] = useState(false)
  const [notice, setNotice] = useState<{ ok: boolean; text: string } | null>(null)

  useEffect(() => {
    dialogOpen.current = dialog !== null
    return () => {
      dialogOpen.current = false
    }
  }, [dialog, dialogOpen])

  // A chamada acabou (ou deixou de aceitar o comando) com o diálogo aberto: fecha.
  useEffect(() => {
    if (!canAct) setDialog(null)
  }, [canAct])

  useEffect(() => {
    if (!notice) return
    const timer = setTimeout(() => setNotice(null), 8000)
    return () => clearTimeout(timer)
  }, [notice])

  const openTransfer = () => {
    setNotice(null)
    setDialog(targets.length === 1 ? { step: 'transfer', target: targets[0] } : { step: 'pick' })
  }

  const runCommand = async () => {
    if (!dialog || dialog.step === 'pick' || busy) return
    setBusy(true)
    try {
      if (dialog.step === 'end') {
        await sendLiveCommand(id, { command_type: 'end_call' })
        setNotice({ ok: true, text: 'Chamada encerrada pelo operador.' })
      } else {
        await sendLiveCommand(id, { command_type: 'transfer_to_number', parameters: { rule_index: dialog.target.rule_index } })
        setNotice({ ok: true, text: `Transferência para ${dialog.target.destination} iniciada.` })
      }
    } catch (e) {
      // 502: a chamada continua; 409: o estado de encerrada chega sozinho pelo monitor.
      setNotice({ ok: false, text: (e as Error).message || 'Não foi possível enviar o comando.' })
    } finally {
      setBusy(false)
      setDialog(null)
    }
  }

  // Rolagem: acompanha o fim só enquanto a pessoa está no fim.
  const scrollRef = useRef<HTMLDivElement | null>(null)
  const atBottom = useRef(true)
  const [hasNew, setHasNew] = useState(false)
  const last = timeline[timeline.length - 1]
  const tailKey = `${timeline.length}:${last?.kind === 'message' ? last.text.length : 0}`

  useLayoutEffect(() => {
    const el = scrollRef.current
    if (!el) return
    if (atBottom.current) el.scrollTop = el.scrollHeight
    else if (timeline.length > 0) setHasNew(true)
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [tailKey])

  const onScroll = () => {
    const el = scrollRef.current
    if (!el) return
    const near = el.scrollHeight - el.scrollTop - el.clientHeight <= BOTTOM_SLACK
    atBottom.current = near
    if (near) setHasNew(false)
  }

  const jumpToEnd = () => {
    const el = scrollRef.current
    if (!el) return
    el.scrollTo({ top: el.scrollHeight, behavior: reduceMotion ? 'auto' : 'smooth' })
    atBottom.current = true
    setHasNew(false)
  }

  const reasonLabel = ended?.reason ? ENDED_REASONS[ended.reason] : undefined
  const openFull = (
    <Button size="sm" onClick={() => navigate(`/conversations/${id}`)}>
      Abrir conversa completa
    </Button>
  )

  const closeButton = (
    <button
      type="button"
      onClick={onClose}
      title="Fechar (Esc)"
      aria-label="Fechar acompanhamento"
      className="p-2 rounded-lg text-zinc-500 hover:text-zinc-950 hover:bg-zinc-100 transition-colors duration-75 cursor-pointer focus:outline-none focus-visible:ring-2 focus-visible:ring-zinc-900/20"
    >
      <X className="w-4 h-4" />
    </button>
  )

  return (
    <div className="flex flex-col h-full bg-white">
      {/* Barra de título */}
      <div className="flex items-center justify-between gap-3 px-3 sm:px-4 h-12 border-b border-zinc-200/80 flex-shrink-0">
        <div className="flex items-center gap-3 min-w-0">
          <h1 className="text-sm font-medium text-zinc-900 truncate">
            {call ? `Chamada com ${agentName}` : 'Chamada ao vivo'}
          </h1>
          {call?.is_test && (
            <span className="inline-flex items-center px-2 py-0.5 rounded-full bg-zinc-100 text-zinc-700 text-[11px] font-medium whitespace-nowrap">
              Teste
            </span>
          )}
        </div>
        <div className="flex items-center gap-3 flex-shrink-0">
          {!over && <LiveMarker />}
          {closeButton}
        </div>
      </div>

      {/* Contato, canal, duração e estado da conexão */}
      <div className="flex flex-wrap items-center justify-between gap-x-4 gap-y-2 px-3 sm:px-4 py-2 border-b border-zinc-200/80 flex-shrink-0 text-xs text-zinc-600">
        <div className="flex flex-wrap items-center gap-x-4 gap-y-1">
          {call && (
            <>
              {call.channel !== 'web' && (
                <span className="inline-flex items-center gap-1.5">
                  <Phone className="w-3 h-3" aria-hidden="true" />
                  {contactLabel(call)}
                </span>
              )}
              <span className="inline-flex items-center gap-1.5">
                {call.channel === 'web' && <Globe className="w-3 h-3" aria-hidden="true" />}
                {channelLabel(call)}
              </span>
              <span className="tabular-nums" aria-label="Duração">
                {formatElapsed(call.started_at, now)}
              </span>
            </>
          )}
          <span role="status" className={state === 'reconnecting' ? 'text-amber-700' : over ? 'font-medium text-zinc-900' : 'text-zinc-500'}>
            {state === 'connecting' && 'Conectando…'}
            {state === 'reconnecting' && 'Reconectando…'}
            {state === 'ended' && `Chamada encerrada${reasonLabel ? ` — ${reasonLabel}` : ''}`}
          </span>
        </div>
        {state === 'ended' && openFull}
        {canAct && (
          <div className="flex items-center gap-2">
            {targets.length > 0 && (
              <Button size="sm" variant="secondary" disabled={busy} onClick={openTransfer}>
                Transferir
              </Button>
            )}
            {caps.end_call && (
              <Button
                size="sm"
                variant="danger"
                disabled={busy}
                onClick={() => {
                  setNotice(null)
                  setDialog({ step: 'end' })
                }}
              >
                Encerrar chamada
              </Button>
            )}
          </div>
        )}
      </div>

      {notice && (
        <p
          role={notice.ok ? 'status' : 'alert'}
          className={`px-3 sm:px-4 py-1.5 border-b border-zinc-200/80 text-xs flex-shrink-0 break-words ${
            notice.ok ? 'bg-emerald-50 text-emerald-800' : 'bg-red-50 text-red-700'
          }`}
        >
          {notice.text}
        </p>
      )}

      {truncated && (
        <p className="px-3 sm:px-4 py-1.5 bg-zinc-50 border-b border-zinc-200/80 text-xs text-zinc-500 flex-shrink-0">
          O início desta chamada não está mais disponível ao vivo.
        </p>
      )}

      {state === 'unavailable' ? (
        <div className="flex-1 flex flex-col items-center justify-center gap-4 px-6 text-center">
          <p className="text-sm text-zinc-600">Esta chamada já foi encerrada.</p>
          {openFull}
        </div>
      ) : (
        <div className="relative flex-1 min-h-0">
          <div
            ref={scrollRef}
            onScroll={onScroll}
            className="h-full overflow-y-auto overscroll-contain px-3 sm:px-4 py-5"
            aria-label="Transcrição ao vivo"
          >
            {timeline.length === 0 ? (
              <p className="py-16 text-center text-sm text-zinc-400">
                {state === 'connecting' ? 'Conectando…' : over ? 'Nenhuma fala foi registrada.' : 'Aguardando a primeira fala…'}
              </p>
            ) : (
              <TranscriptList items={timeline} agentName={agentName} />
            )}
          </div>
          {hasNew && (
            <button
              type="button"
              onClick={jumpToEnd}
              className="absolute bottom-4 left-1/2 -translate-x-1/2 inline-flex items-center gap-1.5 h-8 px-3 rounded-full bg-zinc-900 text-white text-xs font-medium shadow-lg hover:bg-zinc-800 transition-colors duration-75 cursor-pointer focus:outline-none focus-visible:ring-2 focus-visible:ring-zinc-900/30 focus-visible:ring-offset-2"
            >
              Novas mensagens
              <ArrowDown className="w-3.5 h-3.5" aria-hidden="true" />
            </button>
          )}
        </div>
      )}

      <Modal open={dialog !== null} onClose={() => !busy && setDialog(null)}>
        {dialog?.step === 'pick' ? (
          <div className="p-6 space-y-4">
            <h3 className="font-semibold text-zinc-900">Transferir para onde?</h3>
            <ul className="space-y-2">
              {targets.map((t) => (
                <li key={t.rule_index}>
                  <button
                    type="button"
                    onClick={() => setDialog({ step: 'transfer', target: t })}
                    className="w-full text-left px-3 py-2 rounded-lg border border-zinc-200 hover:bg-zinc-50 cursor-pointer focus:outline-none focus-visible:ring-2 focus-visible:ring-zinc-900/20"
                  >
                    {t.label && <span className="block text-sm text-zinc-900 break-words">{t.label}</span>}
                    <span className={`block break-all ${t.label ? 'text-xs text-zinc-500' : 'text-sm text-zinc-900'}`}>
                      {t.destination}
                    </span>
                  </button>
                </li>
              ))}
            </ul>
            <div className="flex justify-end">
              <Button variant="secondary" onClick={() => setDialog(null)}>
                Cancelar
              </Button>
            </div>
          </div>
        ) : dialog ? (
          <div className="p-6 space-y-4">
            <h3 className="font-semibold text-zinc-900 break-words">
              {dialog.step === 'end' ? 'Encerrar esta chamada agora?' : `Transferir esta chamada para ${dialog.target.destination}?`}
            </h3>
            <p className="text-sm text-zinc-600">
              {dialog.step === 'end' ? 'O cliente será desconectado.' : 'O agente sai da chamada.'}
            </p>
            <div className="flex justify-end gap-2">
              <Button variant="secondary" disabled={busy} onClick={() => setDialog(null)}>
                Cancelar
              </Button>
              <Button variant={dialog.step === 'end' ? 'danger' : 'primary'} disabled={busy} onClick={runCommand}>
                {dialog.step === 'end' ? 'Encerrar chamada' : 'Transferir'}
              </Button>
            </div>
          </div>
        ) : null}
      </Modal>
    </div>
  )
}
