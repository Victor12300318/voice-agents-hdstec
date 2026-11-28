import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { Link } from 'react-router-dom'
import {
  ArrowRightLeft,
  Braces,
  Check,
  ChevronDown,
  ChevronUp,
  Copy,
  Download,
  Globe,
  Info,
  Pause,
  Phone,
  Play,
  RefreshCw,
  RotateCcw,
  RotateCw,
  ShieldAlert,
  Sparkles,
  Table2,
  User,
  Wrench,
  X,
  Zap,
} from 'lucide-react'
import { api, type ConversationDetail, type PostCallAnalysis } from '../api'
import ConversationReview from '../components/ConversationReview'

type TimelineItem =
  | {
      kind: 'message'
      id: string
      role: 'agent' | 'caller'
      speaker: string
      timeStr: string
      relTimeStr: string
      text: string
      trailingSpace?: boolean
      atSecs: number
      latencyMs?: number
      hadTool?: boolean
    }
  | {
      kind: 'badge'
      id: string
      badgeType: 'procedure' | 'tool' | 'transfer' | 'interruption' | 'guardian'
      timeStr: string
      relTimeStr: string
      label: string
    }

const STANDALONE_PT_WORDS = new Set([
  'a', 'as', 'o', 'os', 'um', 'uma', 'de', 'da', 'do', 'das', 'dos', 'em', 'na', 'no', 'nas', 'nos',
  'por', 'para', 'pra', 'pro', 'com', 'sem', 'sob', 'sobre', 'que', 'se', 'mas', 'ou', 'e', 'é',
  'não', 'sim', 'já', 'só', 'mais', 'bem', 'bom', 'boa', 'muito', 'como', 'quando', 'onde',
  'eu', 'tu', 'ele', 'ela', 'nós', 'você', 'vocês', 'eles', 'elas', 'me', 'te', 'se', 'lhe', 'nos',
  'meu', 'minha', 'seu', 'sua', 'seus', 'suas', 'esse', 'essa', 'isso', 'este', 'esta', 'isto',
  'hoje', 'agora', 'então', 'lá', 'aqui', 'aí', 'ali', 'vou', 'vai', 'foi', 'são', 'está', 'tá',
  'tem', 'ter', 'falar', 'internet', 'dados', 'confirmados', 'encontra', 'saber', 'plano', 'gigas',
])

function appendTranscriptFragment(
  existing: string,
  fragment: string,
  hasSpaceBoundary = true,
): string {
  const prev = existing.trimEnd()
  const next = fragment.trim()
  if (!prev) return next
  if (!next) return prev
  // Se o novo fragmento começa com pontuação, cola sem espaço extra
  if (/^[.,!?;:)\]]/.test(next)) {
    return `${prev}${next}`
  }
  if (hasSpaceBoundary) {
    return `${prev} ${next}`
  }
  const lastWordMatch = prev.match(/([a-záàâãéêíóôõúçA-ZÁÀÂÃÉÊÍÓÔÕÚÇ]+)$/)
  const firstWordMatch = next.match(/^([a-záàâãéêíóôõúçA-ZÁÀÂÃÉÊÍÓÔÕÚÇ]+)/)
  if (lastWordMatch && firstWordMatch) {
    const lw = lastWordMatch[1].toLowerCase()
    const fw = firstWordMatch[1].toLowerCase()
    if (STANDALONE_PT_WORDS.has(lw) || STANDALONE_PT_WORDS.has(fw)) {
      return `${prev} ${next}`
    }
  }
  // Se o delta do modelo veio sem espaço nos dois lados e continua uma sub-palavra (ex: "gentile" + "za")
  if (
    /[a-záàâãéêíóôõúçA-ZÁÀÂÃÉÊÍÓÔÕÚÇ]$/.test(prev) &&
    /^[a-záàâãéêíóôõúç]/.test(next)
  ) {
    return `${prev}${next}`
  }
  return `${prev} ${next}`
}

function formatRelativeTime(startIso: string, currentIso: string): string {
  const s = new Date(startIso).getTime()
  const c = new Date(currentIso).getTime()
  if (isNaN(s) || isNaN(c) || c < s) return '0:00'
  const totalSecs = Math.floor((c - s) / 1000)
  const mins = Math.floor(totalSecs / 60)
  const secs = String(totalSecs % 60).padStart(2, '0')
  return `${mins}:${secs}`
}

const RESULT_STYLES: Record<string, { label: string; cls: string }> = {
  success: { label: 'Bem-sucedida', cls: 'bg-emerald-50 text-emerald-700' },
  failure: { label: 'Malsucedida', cls: 'bg-red-50 text-red-700' },
  unknown: { label: 'Desconhecido', cls: 'bg-zinc-100 text-zinc-600' },
}

function ResultBadge({ result }: { result?: string }) {
  const style = RESULT_STYLES[result || 'unknown'] || RESULT_STYLES.unknown
  return (
    <span
      className={`inline-flex items-center px-2 py-0.5 rounded-full text-[11px] font-medium whitespace-nowrap ${style.cls}`}
    >
      {style.label}
    </span>
  )
}

const ENDED_REASONS: Record<string, string> = {
  caller_hangup: 'Cliente desligou',
  agent_ended: 'Agente encerrou',
  transferred: 'Transferida',
  max_duration: 'Duração máxima atingida',
  voicemail_detected: 'Caixa postal detectada',
  caller_silent: 'Cliente em silêncio',
  provider_error: 'Erro do provedor de voz',
  initiation_failed: 'Falha ao iniciar',
  internal_error: 'Erro interno',
  guardian_hallucination_stop: 'Encerrada pelo Guardião',
}

function formatClock(totalSecs: number): string {
  if (!isFinite(totalSecs) || totalSecs < 0) totalSecs = 0
  const mins = Math.floor(totalSecs / 60)
  const secs = String(Math.floor(totalSecs % 60)).padStart(2, '0')
  return `${mins}:${secs}`
}

function Chip({ children }: { children: React.ReactNode }) {
  return (
    <span className="inline-flex items-center gap-1 px-2 py-0.5 rounded-full bg-zinc-100 text-zinc-700 text-[11px] font-medium whitespace-nowrap">
      {children}
    </span>
  )
}

function CopyButton({ value, label }: { value: string; label: string }) {
  const [copied, setCopied] = useState(false)
  return (
    <button
      type="button"
      title={label}
      aria-label={label}
      onClick={() => {
        navigator.clipboard.writeText(value)
        setCopied(true)
        setTimeout(() => setCopied(false), 1500)
      }}
      className="p-1 rounded text-zinc-400 hover:text-zinc-900 hover:bg-zinc-100 transition-colors cursor-pointer focus:outline-none focus-visible:ring-2 focus-visible:ring-zinc-900/20"
    >
      {copied ? <Check className="w-3.5 h-3.5 text-emerald-600" /> : <Copy className="w-3.5 h-3.5" />}
    </button>
  )
}

function PanelSection({
  title,
  action,
  children,
}: {
  title: string
  action?: React.ReactNode
  children: React.ReactNode
}) {
  return (
    <section className="py-5 border-b border-zinc-200/80 last:border-b-0">
      <div className="flex items-center justify-between gap-3 mb-3">
        <h2 className="text-[15px] font-semibold text-zinc-900">{title}</h2>
        {action}
      </div>
      {children}
    </section>
  )
}

function MetaRow({ label, children }: { label: string; children: React.ReactNode }) {
  return (
    <div className="grid grid-cols-[9.5rem_1fr] gap-3 py-1.5 text-[13px] items-center">
      <dt className="text-zinc-500">{label}</dt>
      <dd className="text-zinc-900 flex flex-wrap items-center gap-1.5 min-w-0">{children}</dd>
    </div>
  )
}

const WAVE_BARS = 220
const PLAYBACK_RATES = [1, 1.25, 1.5, 2, 0.75]

// Player da gravação com forma de onda. Baixa o WAV uma única vez: o mesmo arquivo alimenta
// o <audio> (via blob, o que garante seek) e o cálculo dos picos.
function RecordingPlayer({
  src,
  downloadName,
  fallbackSecs,
  audioRef,
  onTime,
}: {
  src: string | null
  downloadName: string
  fallbackSecs: number
  audioRef: React.RefObject<HTMLAudioElement | null>
  onTime: (secs: number, playing: boolean) => void
}) {
  const [blobUrl, setBlobUrl] = useState<string | null>(null)
  const [peaks, setPeaks] = useState<number[] | null>(null)
  const [loadState, setLoadState] = useState<'idle' | 'loading' | 'ready' | 'error'>('idle')
  const [playing, setPlaying] = useState(false)
  const [current, setCurrent] = useState(0)
  const [duration, setDuration] = useState(0)
  const [rateIdx, setRateIdx] = useState(0)

  useEffect(() => {
    if (!src) return
    let cancelled = false
    let createdUrl: string | null = null
    setLoadState('loading')
    ;(async () => {
      try {
        const res = await fetch(src, { credentials: 'include' })
        if (!res.ok) throw new Error(`HTTP ${res.status}`)
        const buf = await res.arrayBuffer()
        if (cancelled) return
        createdUrl = URL.createObjectURL(new Blob([buf], { type: 'audio/wav' }))
        setBlobUrl(createdUrl)
        setLoadState('ready')
        try {
          const Ctx = window.AudioContext || (window as any).webkitAudioContext
          const ctx = new Ctx()
          const decoded = await ctx.decodeAudioData(buf.slice(0))
          ctx.close()
          if (cancelled) return
          const bucket = Math.max(1, Math.floor(decoded.length / WAVE_BARS))
          const out = new Array(WAVE_BARS).fill(0)
          for (let ch = 0; ch < decoded.numberOfChannels; ch++) {
            const data = decoded.getChannelData(ch)
            for (let i = 0; i < WAVE_BARS; i++) {
              let peak = 0
              const start = i * bucket
              const end = Math.min(data.length, start + bucket)
              // Amostra 1 a cada 8 pontos: suficiente para o desenho e bem mais rápido.
              for (let j = start; j < end; j += 8) {
                const v = Math.abs(data[j])
                if (v > peak) peak = v
              }
              if (peak > out[i]) out[i] = peak
            }
          }
          const max = Math.max(...out, 0.01)
          setPeaks(out.map((v) => v / max))
        } catch {
          setPeaks(null) // sem forma de onda, o player continua funcionando
        }
      } catch {
        if (!cancelled) setLoadState('error')
      }
    })()
    return () => {
      cancelled = true
      if (createdUrl) URL.revokeObjectURL(createdUrl)
    }
  }, [src])

  const total = duration || fallbackSecs
  const progress = total > 0 ? Math.min(1, current / total) : 0
  const ready = loadState === 'ready' && !!blobUrl

  const seek = (secs: number) => {
    const el = audioRef.current
    if (!el || !ready) return
    el.currentTime = Math.max(0, Math.min(total, secs))
    setCurrent(el.currentTime)
  }
  const toggle = () => {
    const el = audioRef.current
    if (!el || !ready) return
    if (el.paused) el.play()
    else el.pause()
  }

  const bars = peaks || new Array(WAVE_BARS).fill(0.12)
  const btn =
    'p-2 rounded-lg text-zinc-600 hover:text-zinc-950 hover:bg-zinc-100 transition-colors cursor-pointer disabled:opacity-40 disabled:pointer-events-none focus:outline-none focus-visible:ring-2 focus-visible:ring-zinc-900/20'

  return (
    <div className="border-t border-zinc-200/80 bg-white flex-shrink-0">
      <audio
        ref={audioRef}
        src={blobUrl || undefined}
        preload="metadata"
        onLoadedMetadata={(e) => setDuration(e.currentTarget.duration || 0)}
        onTimeUpdate={(e) => {
          setCurrent(e.currentTarget.currentTime)
          onTime(e.currentTarget.currentTime, !e.currentTarget.paused)
        }}
        onPlay={() => setPlaying(true)}
        onPause={(e) => {
          setPlaying(false)
          onTime(e.currentTarget.currentTime, false)
        }}
        onEnded={() => setPlaying(false)}
      />
      <div className="grid grid-cols-[1fr_auto_1fr] items-center px-3 py-2">
        <div>
          {src && (
            <a
              href={src}
              download={downloadName}
              title="Baixar gravação (WAV)"
              aria-label="Baixar gravação (WAV)"
              className={`${btn} inline-flex`}
            >
              <Download className="w-4 h-4" />
            </a>
          )}
        </div>
        <div className="flex items-center gap-1">
          <button
            type="button"
            disabled={!ready}
            onClick={() => {
              const next = (rateIdx + 1) % PLAYBACK_RATES.length
              setRateIdx(next)
              if (audioRef.current) audioRef.current.playbackRate = PLAYBACK_RATES[next]
            }}
            title="Velocidade de reprodução"
            className={`${btn} text-xs font-medium tabular-nums w-14`}
          >
            {PLAYBACK_RATES[rateIdx].toFixed(PLAYBACK_RATES[rateIdx] % 1 ? 2 : 1)}x
          </button>
          <button type="button" disabled={!ready} onClick={() => seek(current - 10)} title="Voltar 10 segundos" aria-label="Voltar 10 segundos" className={btn}>
            <RotateCcw className="w-4 h-4" />
          </button>
          <button
            type="button"
            disabled={!ready}
            onClick={toggle}
            title={playing ? 'Pausar' : 'Reproduzir'}
            aria-label={playing ? 'Pausar' : 'Reproduzir'}
            className="w-9 h-9 mx-1 rounded-lg bg-zinc-950 text-white flex items-center justify-center hover:bg-zinc-800 transition-colors cursor-pointer disabled:opacity-40 disabled:pointer-events-none focus:outline-none focus-visible:ring-2 focus-visible:ring-zinc-900/30 focus-visible:ring-offset-2"
          >
            {playing ? <Pause className="w-4 h-4 fill-current" /> : <Play className="w-4 h-4 fill-current ml-0.5" />}
          </button>
          <button type="button" disabled={!ready} onClick={() => seek(current + 10)} title="Avançar 10 segundos" aria-label="Avançar 10 segundos" className={btn}>
            <RotateCw className="w-4 h-4" />
          </button>
          <span className="ml-2 text-[13px] text-zinc-700 tabular-nums whitespace-nowrap">
            {formatClock(current)} / {formatClock(total)}
          </span>
        </div>
        <div className="text-right text-[11px] text-zinc-400 pr-1 hidden sm:block">
          {!src
            ? 'Sem gravação nesta conversa'
            : loadState === 'loading'
              ? 'Carregando gravação…'
              : loadState === 'error'
                ? 'Não foi possível carregar a gravação'
                : ''}
        </div>
      </div>

      {/* Forma de onda: clique para ir a um ponto da gravação */}
      <div
        role="slider"
        tabIndex={ready ? 0 : -1}
        aria-label="Posição na gravação"
        aria-valuemin={0}
        aria-valuemax={Math.round(total)}
        aria-valuenow={Math.round(current)}
        aria-valuetext={`${formatClock(current)} de ${formatClock(total)}`}
        onClick={(e) => {
          const rect = e.currentTarget.getBoundingClientRect()
          seek(((e.clientX - rect.left) / rect.width) * total)
        }}
        onKeyDown={(e) => {
          if (e.key === 'ArrowRight') seek(current + 5)
          if (e.key === 'ArrowLeft') seek(current - 5)
        }}
        className={`h-16 px-3 pb-2 flex items-center gap-px bg-zinc-50/70 border-t border-zinc-100 focus:outline-none focus-visible:ring-2 focus-visible:ring-inset focus-visible:ring-zinc-900/20 ${
          ready ? 'cursor-pointer' : 'opacity-60'
        }`}
      >
        {bars.map((v, i) => (
          <span
            key={i}
            className={`flex-1 min-w-px rounded-full ${
              i / WAVE_BARS < progress ? 'bg-zinc-800' : 'bg-zinc-300'
            }`}
            style={{ height: `${Math.max(6, v * 100)}%` }}
          />
        ))}
      </div>
    </div>
  )
}

type PanelTab = 'geral' | 'cliente' | 'analise' | 'ferramentas' | 'eventos'

// Marcações de entonação como "[super fast]" ou "[calm]" viram etiquetas, em vez de texto corrido.
const TAG_SPLIT = /(\[[a-zA-ZÀ-ÿ][^\]\r\n]{0,38}\])/g
const TAG_ONLY = /^\[[a-zA-ZÀ-ÿ][^\]\r\n]{0,38}\]$/

function renderSpeech(text: string) {
  const parts = text.split(TAG_SPLIT)
  if (parts.length === 1) return text
  return parts.map((part, i) =>
    TAG_ONLY.test(part) ? (
      <span
        key={i}
        className="inline-block mx-0.5 px-1.5 rounded-md border border-fuchsia-200 text-fuchsia-600 text-[13px] leading-5 align-baseline"
      >
        {part}
      </span>
    ) : (
      part
    ),
  )
}

export interface ConversationDetailProps {
  id: string
  onClose: () => void
  /** Posição na lista de onde a conversa foi aberta (para "3 / 20" e anterior/próxima). */
  position?: { index: number; total: number }
  onPrev?: () => void
  onNext?: () => void
}

export default function ConversationDetailView({ id, onClose, position, onPrev, onNext }: ConversationDetailProps) {
  const [detail, setDetail] = useState<ConversationDetail | null>(null)
  const [errorMsg, setErrorMsg] = useState('')
  const [panelTab, setPanelTab] = useState<PanelTab>('geral')
  const [activeMessageId, setActiveMessageId] = useState<string | null>(null)
  const audioRef = useRef<HTMLAudioElement | null>(null)
  const [copiedAll, setCopiedAll] = useState(false)
  const [copiedBubbleId, setCopiedBubbleId] = useState<string | null>(null)
  const [rerunning, setRerunning] = useState(false)
  const [rerunError, setRerunError] = useState('')

  // Reanalisa a conversa com a configuração atual do agente e troca o resultado na tela.
  const rerunAnalysis = async () => {
    setRerunning(true)
    setRerunError('')
    try {
      const res = await api<{ analysis: PostCallAnalysis }>(`/api/conversations/${id}/analysis/run`, {
        method: 'POST',
      })
      setDetail((prev) =>
        prev && prev.conversation.id === id
          ? {
              ...prev,
              conversation: {
                ...prev.conversation,
                metadata: { ...(prev.conversation.metadata || {}), analysis: res.analysis },
              },
            }
          : prev,
      )
    } catch (e: any) {
      setRerunError(e?.message || 'erro inesperado')
    } finally {
      setRerunning(false)
    }
  }
  const rerunButton = (label: string) => (
    <button
      type="button"
      onClick={rerunAnalysis}
      disabled={rerunning}
      className="inline-flex items-center gap-1.5 h-6 px-2 rounded-lg border border-black/10 bg-white text-xs font-medium text-zinc-950 hover:bg-zinc-50 transition-colors duration-75 cursor-pointer disabled:opacity-60 disabled:pointer-events-none focus:outline-none focus-visible:ring-2 focus-visible:ring-zinc-900/20"
    >
      <RefreshCw className={`w-3 h-3 ${rerunning ? 'animate-spin' : ''}`} />
      {rerunning ? 'Analisando…' : label}
    </button>
  )

  useEffect(() => {
    let cancelled = false
    setErrorMsg('')
    setRerunError('')
    setActiveMessageId(null)
    api<ConversationDetail>(`/api/conversations/${id}`)
      .then((d) => {
        if (!cancelled) setDetail(d)
      })
      .catch((e) => {
        if (!cancelled) setErrorMsg(e.message)
      })
    return () => {
      cancelled = true
    }
  }, [id])

  // Agrupa fragmentos consecutivos de fala do mesmo interlocutor em mensagens completas e legíveis
  const timeline = useMemo<TimelineItem[]>(() => {
    if (!detail) return []
    const { conversation: c, agent, events } = detail
    const items: TimelineItem[] = []
    let currentAgentName = agent?.name || 'Agente'
    let forceNewBubble = false
    let pendingLatency: { ms: number; tool: boolean } | null = null

    for (const ev of events || []) {
      const timeStr = new Date(ev.created_at).toLocaleTimeString('pt-BR')
      const relTimeStr = formatRelativeTime(c.started_at, ev.created_at)
      const p = ev.payload || {}

      if (ev.type === 'response_latency') {
        // A latência é registrada no primeiro áudio da resposta: pertence à fala do agente
        // em andamento ou, se ela ainda não começou a ser transcrita, à próxima.
        const ms = Number(p.latency_ms)
        const last = items[items.length - 1]
        if (!isFinite(ms)) continue
        if (last && last.kind === 'message' && last.role === 'agent' && last.latencyMs === undefined && !forceNewBubble) {
          last.latencyMs = ms
          last.hadTool = Boolean(p.had_tool_call)
        } else {
          pendingLatency = { ms, tool: Boolean(p.had_tool_call) }
        }
        continue
      }

      if (ev.type === 'turn_complete') {
        forceNewBubble = true
        continue
      }

      if (ev.type === 'caller_transcript' || ev.type === 'agent_transcript') {
        const role: 'caller' | 'agent' = ev.type === 'caller_transcript' ? 'caller' : 'agent'
        const rawOrig = String(p.text || '')
        const hasLeadingSpace = /^\s/.test(rawOrig)
        const hasTrailingSpace = /\s$/.test(rawOrig)
        const rawText = rawOrig.trim()
        if (!rawText) {
          const prevItem = items[items.length - 1]
          if (prevItem && prevItem.kind === 'message' && prevItem.role === role) {
            prevItem.trailingSpace = true
          }
          continue
        }
        if (
          role === 'agent' &&
          (/call has been terminated|call is terminated|ending the call/i.test(rawText) ||
            rawText.includes('**') ||
            rawText.includes('*   '))
        ) {
          continue
        }

        const speaker = role === 'caller' ? 'Cliente (Caller)' : currentAgentName
        const last = items[items.length - 1]

        if (
          !forceNewBubble &&
          last &&
          last.kind === 'message' &&
          last.role === role &&
          last.speaker === speaker
        ) {
          const boundary = Boolean(last.trailingSpace || hasLeadingSpace)
          last.text = appendTranscriptFragment(last.text, rawText, boundary)
          last.trailingSpace = hasTrailingSpace
        } else {
          items.push({
            kind: 'message',
            id: String(ev.id),
            role,
            speaker,
            timeStr,
            relTimeStr,
            text: rawText,
            trailingSpace: hasTrailingSpace,
            atSecs: Math.max(0, (new Date(ev.created_at).getTime() - new Date(c.started_at).getTime()) / 1000),
            ...(role === 'agent' && pendingLatency
              ? { latencyMs: pendingLatency.ms, hadTool: pendingLatency.tool }
              : {}),
          })
          if (role === 'agent') pendingLatency = null
          forceNewBubble = false
        }
        continue
      }

      if (ev.type === 'procedure_activated' || ev.type === 'skill_activated') {
        forceNewBubble = true
        items.push({
          kind: 'badge',
          id: String(ev.id),
          badgeType: 'procedure',
          timeStr,
          relTimeStr,
          label: `Procedimento ativado: ${p.name || ''}`,
        })
        continue
      }

      if (ev.type === 'transfer_to_agent') {
        forceNewBubble = true
        if (p.to_agent_name) {
          currentAgentName = String(p.to_agent_name)
        }
        items.push({
          kind: 'badge',
          id: String(ev.id),
          badgeType: 'transfer',
          timeStr,
          relTimeStr,
          label: `Conversa transferida para ${p.to_agent_name || 'outro agente'}`,
        })
        continue
      }

      if (ev.type === 'tool_call') {
        forceNewBubble = true
        items.push({
          kind: 'badge',
          id: String(ev.id),
          badgeType: 'tool',
          timeStr,
          relTimeStr,
          label: `Ferramenta acionada: ${p.name || ''}`,
        })
        continue
      }

      if (ev.type === 'mcp_connected') {
        items.push({
          kind: 'badge',
          id: String(ev.id),
          badgeType: 'tool',
          timeStr,
          relTimeStr,
          label: `MCP conectado (${p.tool_name || 'MCP'} • ${p.transport || ''}): ${p.tool_count ?? 0} ferramenta(s)`,
        })
        continue
      }

      if (ev.type === 'mcp_connection_error') {
        items.push({
          kind: 'badge',
          id: String(ev.id),
          badgeType: 'guardian',
          timeStr,
          relTimeStr,
          label: `Falha ao conectar MCP (${p.tool_name || 'MCP'}): ${p.error || 'erro desconhecido'}`,
        })
        continue
      }

      if (ev.type === 'interruption') {
        forceNewBubble = true
        items.push({
          kind: 'badge',
          id: String(ev.id),
          badgeType: 'interruption',
          timeStr,
          relTimeStr,
          label: 'Interrupção do cliente (barge-in)',
        })
        continue
      }

      if (ev.type === 'guardian_alert') {
        forceNewBubble = true
        let label = `Guardião Jev: ${p.reason || 'Alerta detectado'}`
        if (p.kind === 'voicemail') {
          const pct = Math.round(Number(p.is_voicemail ?? 0.99) * 100)
          label = `Guardião Jev: Caixa Postal detectada (${pct}%) — Chamada encerrada na hora`
        } else if (p.kind === 'hallucination') {
          const pct = Math.round(Number(p.agent_hallucinating ?? 0.85) * 100)
          const act =
            p.action === 'hangup'
              ? 'Chamada encerrada por segurança'
              : 'Correção injetada em tempo real'
          label = `Guardião Jev: Alucinação detectada (${pct}%) — ${act}`
        } else if (p.kind === 'talking_to_self') {
          const pct = Math.round(Number(p.talking_to_self ?? 0.85) * 100)
          const act =
            p.action === 'hangup'
              ? 'Chamada encerrada por silêncio do cliente'
              : 'Solicitada confirmação na linha'
          label = `Guardião Jev: Cliente mudo / Agente falando sozinho (${pct}%) — ${act}`
        }
        items.push({
          kind: 'badge',
          id: String(ev.id),
          badgeType: 'guardian',
          timeStr,
          relTimeStr,
          label,
        })
      }

      // Silêncio vigiado pelo fluxo da conversa (tempo de espera configurado), sem o Guardião.
      if (ev.type === 'silence_timeout') {
        forceNewBubble = true
        items.push({
          kind: 'badge',
          id: String(ev.id),
          badgeType: 'guardian',
          timeStr,
          relTimeStr,
          label:
            p.action === 'hangup'
              ? 'Silêncio do cliente: chamada encerrada'
              : 'Silêncio do cliente: o agente perguntou se ele continua na linha',
        })
      }
    }

    return items
  }, [detail])

  // Gera texto formatado completo da transcrição para copiar em 1 clique
  const formattedTranscriptText = useMemo(() => {
    if (!detail) return ''
    const { conversation: c, agent } = detail
    const header = `Transcrição da Conversa — ${agent?.name || 'Agente'} (${new Date(
      c.started_at,
    ).toLocaleString('pt-BR')})`
    const lines = timeline.map((item) => {
      if (item.kind === 'message') {
        return `[${item.timeStr}] ${item.speaker}: ${item.text}`
      }
      return `[${item.timeStr}] --- ${item.label} ---`
    })
    return [header, '----------------------------------------', ...lines].join('\n')
  }, [detail, timeline])

  const handleCopyFullTranscript = () => {
    if (!formattedTranscriptText) return
    navigator.clipboard.writeText(formattedTranscriptText)
    setCopiedAll(true)
    setTimeout(() => setCopiedAll(false), 2000)
  }

  const handleCopyBubble = (id: string, speaker: string, text: string) => {
    navigator.clipboard.writeText(`${speaker}: ${text}`)
    setCopiedBubbleId(id)
    setTimeout(() => setCopiedBubbleId(null), 1500)
  }

  // Destaca na transcrição a fala que está tocando na gravação.
  const handlePlayerTime = useCallback(
    (secs: number, playing: boolean) => {
      if (!playing) {
        setActiveMessageId(null)
        return
      }
      let current: string | null = null
      for (const item of timeline) {
        if (item.kind === 'message' && item.atSecs - 0.8 <= secs) current = item.id
      }
      setActiveMessageId(current)
    },
    [timeline],
  )

  const navButton =
    'p-1.5 text-zinc-600 hover:text-zinc-950 hover:bg-zinc-100 transition-colors duration-75 cursor-pointer disabled:opacity-35 disabled:pointer-events-none focus:outline-none focus-visible:ring-2 focus-visible:ring-inset focus-visible:ring-zinc-900/20'
  const navControls = position && (
    <div className="flex items-center h-8 rounded-[10px] border border-black/10 overflow-hidden flex-shrink-0">
      <span className="px-2.5 text-[13px] text-zinc-500 tabular-nums border-r border-black/10 h-full flex items-center">
        {position.index + 1} / {position.total}
      </span>
      <button type="button" onClick={onPrev} disabled={!onPrev} title="Conversa anterior" aria-label="Conversa anterior" className={navButton}>
        <ChevronUp className="w-4 h-4" />
      </button>
      <button type="button" onClick={onNext} disabled={!onNext} title="Próxima conversa" aria-label="Próxima conversa" className={navButton}>
        <ChevronDown className="w-4 h-4" />
      </button>
    </div>
  )
  const closeButton = (
    <button
      type="button"
      onClick={onClose}
      title="Fechar (Esc)"
      aria-label="Fechar conversa"
      className="p-2 rounded-lg text-zinc-500 hover:text-zinc-950 hover:bg-zinc-100 transition-colors duration-75 cursor-pointer focus:outline-none focus-visible:ring-2 focus-visible:ring-zinc-900/20"
    >
      <X className="w-4 h-4" />
    </button>
  )

  // Enquanto carrega (ou ao trocar de conversa), mantém a barra do painel e mostra um esqueleto.
  if (!detail || detail.conversation.id !== id) {
    return (
      <div className="flex flex-col h-full bg-white">
        <div className="flex items-center justify-between gap-3 px-3 h-12 border-b border-zinc-200/80 flex-shrink-0">
          <div className="flex items-center gap-3">{navControls}</div>
          {closeButton}
        </div>
        {errorMsg ? (
          <p className="p-12 text-center text-sm text-red-700">Não foi possível abrir a conversa: {errorMsg}</p>
        ) : (
          <div className="flex-1 grid lg:grid-cols-2 gap-8 p-6" aria-busy="true" aria-label="Carregando conversa">
            {[0, 1].map((col) => (
              <div key={col} className="space-y-4">
                {[72, 48, 64, 40].map((w, i) => (
                  <div key={i} className="h-14 rounded-xl bg-zinc-100 animate-pulse" style={{ width: `${w + col * 12}%` }} />
                ))}
              </div>
            ))}
          </div>
        )}
      </div>
    )
  }

  const { conversation: c, agent, events, tool_executions: execs } = detail
  const analysis: PostCallAnalysis | undefined = c.metadata?.analysis
  const criteria = Object.values(analysis?.evaluation_criteria_results || {})
  const collected = Object.values(analysis?.data_collection_results || {})
  const durationSecs = (c.duration_ms || 0) / 1000

  const allVars: Record<string, string> = c.variables || {}
  const systemVarNames = new Set(['horario', 'data', 'hora', 'dia_semana', 'id_conversa'])
  const isSystemVar = (k: string) => k.startsWith('system__') || systemVarNames.has(k)
  const dynamicVars = Object.entries(allVars).filter(([k]) => !isSystemVar(k))
  const systemVars = Object.entries(allVars).filter(([k]) => isSystemVar(k))

  const channelLabel =
    c.direction === 'inbound' || c.direction === 'outbound' ? 'Telefonia' : 'Navegador'
  const directionLabel =
    c.direction === 'inbound' ? 'Entrada' : c.direction === 'outbound' ? 'Saída' : null
  const usage = c.tokens_usage?.tokens_usage || {}

  const seekTo = (secs: number) => {
    const el = audioRef.current
    if (!el || !el.src) return
    el.currentTime = Math.max(0, secs - 0.8)
    el.play()
  }

  const formatCollected = (v: string | number | boolean | null | undefined) => {
    if (v === null || v === undefined || v === '') return null
    if (typeof v === 'boolean') return v ? 'Sim' : 'Não'
    return String(v)
  }

  const tabs: { key: PanelTab; label: string; count?: number }[] = [
    { key: 'geral', label: 'Visão geral' },
    { key: 'cliente', label: 'Dados do cliente' },
    { key: 'analise', label: 'Análise' },
    { key: 'ferramentas', label: 'Ferramentas', count: execs?.length || 0 },
    { key: 'eventos', label: 'Eventos' },
  ]

  const badgeIcon = (t: string) => {
    if (t === 'procedure') return <Sparkles className="w-3.5 h-3.5" />
    if (t === 'transfer') return <ArrowRightLeft className="w-3.5 h-3.5" />
    if (t === 'tool') return <Wrench className="w-3.5 h-3.5" />
    if (t === 'guardian') return <ShieldAlert className="w-3.5 h-3.5" />
    return <Zap className="w-3.5 h-3.5" />
  }

  return (
    <div className="flex flex-col h-full bg-white overflow-y-auto lg:overflow-hidden">
      {/* Barra de título */}
      <div className="flex items-center justify-between gap-3 px-3 h-12 border-b border-zinc-200/80 flex-shrink-0">
        <div className="flex items-center gap-3 min-w-0">
          {navControls}
          <h1 className="text-sm font-medium text-zinc-900 truncate">
            {analysis?.call_summary_title || `Conversa com ${agent?.name || 'Agente'}`}
          </h1>
          <Chip>{c.is_test ? 'Teste' : 'Produção'}</Chip>
        </div>
        <div className="flex items-center gap-1 flex-shrink-0">
          <button
            type="button"
            onClick={handleCopyFullTranscript}
            disabled={timeline.length === 0}
            className="inline-flex items-center gap-1.5 px-2.5 py-1.5 rounded-lg border border-zinc-200 text-xs font-medium text-zinc-800 hover:bg-zinc-50 transition-colors cursor-pointer disabled:opacity-40 disabled:pointer-events-none focus:outline-none focus-visible:ring-2 focus-visible:ring-zinc-900/20"
          >
            {copiedAll ? (
              <Check className="w-3.5 h-3.5 text-emerald-600" />
            ) : (
              <Copy className="w-3.5 h-3.5" />
            )}
            {copiedAll ? 'Transcrição copiada' : 'Copiar transcrição'}
          </button>
          {closeButton}
        </div>
      </div>

      {errorMsg && (
        <div className="m-3 p-3 bg-red-50 border border-red-200 rounded-lg text-red-700 text-xs">
          {errorMsg}
        </div>
      )}

      <div className="flex flex-col lg:flex-row lg:flex-1 lg:min-h-0">
        {/* Transcrição */}
        <div className="lg:flex-1 lg:min-w-0 lg:overflow-y-auto overscroll-contain px-3 sm:px-4 py-5">
          <p className="text-center text-xs text-zinc-700 mb-4">
            Conversa iniciada via{' '}
            <span className="inline-flex items-center gap-1 font-medium">
              {channelLabel === 'Telefonia' ? (
                <Phone className="w-3 h-3" />
              ) : (
                <Globe className="w-3 h-3" />
              )}
              {channelLabel}
              {directionLabel ? ` (${directionLabel.toLowerCase()})` : ''}
            </span>
          </p>

          {timeline.length === 0 ? (
            <p className="py-16 text-center text-sm text-zinc-400">
              Nenhuma fala foi registrada nesta conversa.
            </p>
          ) : (
            <ol className="space-y-1">
              {timeline.map((item) => {
                if (item.kind === 'badge') {
                  return (
                    <li
                      key={item.id}
                      className={`flex items-center gap-3 px-3 py-1.5 text-xs ${
                        item.badgeType === 'guardian' ? 'text-rose-700' : 'text-zinc-500'
                      }`}
                    >
                      <span className="w-9 flex justify-center flex-shrink-0">
                        {badgeIcon(item.badgeType)}
                      </span>
                      <span className="min-w-0 break-words">{item.label}</span>
                      <span className="tabular-nums text-zinc-400 flex-shrink-0">
                        {item.relTimeStr}
                      </span>
                    </li>
                  )
                }

                const isCaller = item.role === 'caller'
                const isActive = activeMessageId === item.id
                const isCopied = copiedBubbleId === item.id
                return (
                  <li
                    key={item.id}
                    className={`group flex items-start gap-3 px-3 py-3 rounded-2xl border transition-colors ${
                      isActive ? 'border-zinc-200 bg-zinc-50/80' : 'border-transparent'
                    }`}
                  >
                    {isCaller ? (
                      <span className="w-9 h-9 rounded-full bg-zinc-800 text-white flex items-center justify-center flex-shrink-0">
                        <User className="w-4 h-4" />
                      </span>
                    ) : (
                      <span
                        aria-hidden="true"
                        className="w-9 h-9 rounded-full flex-shrink-0 bg-[radial-gradient(circle_at_30%_30%,#9ec5d6,#2f4a5c_45%,#0d1418_80%)]"
                      />
                    )}
                    <div className="min-w-0 flex-1">
                      <div className="text-[13px] text-zinc-500">
                        {isCaller ? 'Usuário' : item.speaker === (agent?.name || 'Agente') ? 'Agente' : item.speaker}
                      </div>
                      <p className="text-sm text-zinc-900 leading-relaxed whitespace-pre-wrap break-words mt-0.5">
                        {isCaller ? item.text : renderSpeech(item.text)}
                      </p>
                      <div className="flex items-center gap-3 mt-1.5 text-[13px] text-zinc-500">
                        <button
                          type="button"
                          onClick={() => seekTo(item.atSecs)}
                          disabled={!c.recording_key}
                          title="Ouvir a partir deste ponto"
                          className="tabular-nums rounded hover:text-zinc-950 cursor-pointer disabled:cursor-default disabled:hover:text-zinc-500 focus:outline-none focus-visible:ring-2 focus-visible:ring-zinc-900/20"
                        >
                          {item.relTimeStr}
                        </button>
                        {item.latencyMs !== undefined && (
                          <span
                            className="tabular-nums border-l border-zinc-200 pl-3"
                            title="Tempo entre o fim da fala do cliente e o início da resposta do agente"
                          >
                            Resposta em {Math.round(item.latencyMs)} ms
                            {item.hadTool ? ' (com ferramenta)' : ''}
                          </span>
                        )}
                        <button
                          type="button"
                          onClick={() => handleCopyBubble(item.id, item.speaker, item.text)}
                          title="Copiar esta fala"
                          aria-label="Copiar esta fala"
                          className="opacity-0 group-hover:opacity-100 focus:opacity-100 p-1 rounded text-zinc-400 hover:text-zinc-900 hover:bg-zinc-100 transition-opacity cursor-pointer focus:outline-none focus-visible:ring-2 focus-visible:ring-zinc-900/20"
                        >
                          {isCopied ? (
                            <Check className="w-3.5 h-3.5 text-emerald-600" />
                          ) : (
                            <Copy className="w-3.5 h-3.5" />
                          )}
                        </button>
                      </div>
                    </div>
                  </li>
                )
              })}
            </ol>
          )}
        </div>

        {/* Painel lateral */}
        <aside className="lg:w-[42%] lg:max-w-[36rem] lg:min-w-[22rem] flex flex-col min-h-0 border-t lg:border-t-0 lg:border-l border-zinc-200/80">
          <div
            role="tablist"
            aria-label="Detalhes da conversa"
            className="flex items-center gap-0.5 px-3 pt-2 border-b border-zinc-200/80 overflow-x-auto [scrollbar-width:none] flex-shrink-0"
          >
            {tabs.map((t) => {
              const selected = panelTab === t.key
              return (
                <button
                  key={t.key}
                  type="button"
                  role="tab"
                  aria-selected={selected}
                  onClick={() => setPanelTab(t.key)}
                  className={`relative px-2.5 py-2 text-[13px] whitespace-nowrap rounded-t-lg transition-colors cursor-pointer focus:outline-none focus-visible:ring-2 focus-visible:ring-inset focus-visible:ring-zinc-900/20 ${
                    selected
                      ? 'text-zinc-950 font-semibold border border-zinc-200 border-b-white bg-white -mb-px'
                      : 'text-zinc-500 hover:text-zinc-900 border border-transparent'
                  }`}
                >
                  {t.label}
                  {t.count ? <span className="ml-1.5 text-zinc-400 font-normal">{t.count}</span> : null}
                </button>
              )
            })}
          </div>

          <div role="tabpanel" className="lg:flex-1 lg:overflow-y-auto overscroll-contain px-4">
            {panelTab === 'geral' && (
              <>
                <PanelSection title="Resumo">
                  <div className="mb-3">
                    <ConversationReview
                      conversationId={c.id}
                      value={c.metadata?.review}
                      onSaved={(review) =>
                        setDetail((prev) =>
                          prev && prev.conversation.id === c.id
                            ? {
                                ...prev,
                                conversation: {
                                  ...prev.conversation,
                                  metadata: { ...(prev.conversation.metadata || {}), review },
                                },
                              }
                            : prev,
                        )
                      }
                    />
                  </div>
                  {analysis?.transcript_summary ? (
                    <p className="text-[13px] text-zinc-800 leading-relaxed">
                      {analysis.transcript_summary}
                    </p>
                  ) : (
                    <p className="text-[13px] text-zinc-500 leading-relaxed">
                      Esta conversa não tem resumo. Para gerar resumos, configure a análise
                      pós-chamada na aba Análise do agente.
                    </p>
                  )}
                </PanelSection>

                <PanelSection title="Metadados">
                  <dl>
                    <MetaRow label="ID da conversa">
                      <span className="font-mono text-xs break-all">{c.id}</span>
                      <CopyButton value={c.id} label="Copiar ID da conversa" />
                    </MetaRow>
                    <MetaRow label="Data">
                      {new Date(c.started_at).toLocaleString('pt-BR', {
                        dateStyle: 'short',
                        timeStyle: 'short',
                      })}
                    </MetaRow>
                    <MetaRow label="Agente">
                      <Link to={`/agents/${c.agent_id}`} className="hover:underline">
                        {agent?.name || 'Agente'}
                      </Link>
                    </MetaRow>
                    <MetaRow label="Status">
                      {analysis ? (
                        <ResultBadge result={analysis.call_successful} />
                      ) : (
                        <Chip>{c.status === 'completed' ? 'Finalizada' : c.status}</Chip>
                      )}
                    </MetaRow>
                    <MetaRow label="Canal">
                      {channelLabel}
                      {directionLabel && <Chip>{directionLabel}</Chip>}
                    </MetaRow>
                    <MetaRow label="Ambiente">
                      <Chip>{c.is_test ? 'teste' : 'produção'}</Chip>
                    </MetaRow>
                    {c.from_number && (
                      <MetaRow label="Número do cliente">
                        <span className="tabular-nums">{c.from_number}</span>
                        <CopyButton value={c.from_number} label="Copiar número do cliente" />
                      </MetaRow>
                    )}
                    {c.to_number && (
                      <MetaRow label="Número do agente">
                        <span className="tabular-nums">{c.to_number}</span>
                      </MetaRow>
                    )}
                    <MetaRow label="Duração">{formatClock(durationSecs)}</MetaRow>
                    <MetaRow label="Encerramento">
                      {ENDED_REASONS[c.ended_reason] || c.ended_reason || 'Em andamento'}
                    </MetaRow>
                    <MetaRow label="Modelo de voz">{c.model}</MetaRow>
                  </dl>
                </PanelSection>

                <PanelSection title="Custo">
                  <dl>
                    <MetaRow label="Custo da chamada">
                      <span className="tabular-nums">
                        R$ {(c.cost_brl || 0).toFixed(2)}{' '}
                        <span className="text-zinc-500">(US$ {(c.cost_usd || 0).toFixed(4)})</span>
                      </span>
                    </MetaRow>
                    <MetaRow label="Como foi calculado">
                      {c.tokens_usage?.method === 'tokens'
                        ? 'Tokens informados pelo provedor'
                        : 'Estimativa pela duração'}
                    </MetaRow>
                    <MetaRow label="Áudio do cliente">
                      <span className="tabular-nums">
                        {(usage.input_audio_tokens || 0).toLocaleString('pt-BR')} tokens
                      </span>
                    </MetaRow>
                    <MetaRow label="Áudio do agente">
                      <span className="tabular-nums">
                        {(usage.output_audio_tokens || 0).toLocaleString('pt-BR')} tokens
                      </span>
                    </MetaRow>
                    <MetaRow label="Texto de entrada">
                      <span className="tabular-nums">
                        {(usage.input_text_tokens || 0).toLocaleString('pt-BR')} tokens
                      </span>
                    </MetaRow>
                    <MetaRow label="Total">
                      <span className="tabular-nums">
                        {(usage.total_tokens || 0).toLocaleString('pt-BR')} tokens
                      </span>
                    </MetaRow>
                  </dl>
                </PanelSection>
              </>
            )}

            {panelTab === 'cliente' && (
              <>
                <PanelSection title="Variáveis dinâmicas">
                  {dynamicVars.length === 0 ? (
                    <p className="flex items-center gap-2 px-3 py-2.5 rounded-xl bg-zinc-100 text-[13px] text-zinc-700">
                      <Info className="w-4 h-4 flex-shrink-0" />
                      Esta conversa não recebeu variáveis dinâmicas.
                    </p>
                  ) : (
                    <VarList entries={dynamicVars} />
                  )}
                </PanelSection>
                <PanelSection title="Variáveis do sistema">
                  <VarList entries={systemVars} />
                </PanelSection>
              </>
            )}

            {panelTab === 'analise' && (
              <>
                {rerunError && (
                  <p role="alert" className="mt-4 px-3 py-2.5 rounded-xl bg-red-50 text-[13px] text-red-700">
                    Não foi possível analisar: {rerunError}
                  </p>
                )}
                {!analysis ? (
                  <PanelSection title="Resultados" action={rerunButton('Analisar agora')}>
                    <p className="flex items-start gap-2 px-3 py-2.5 rounded-xl bg-zinc-100 text-[13px] text-zinc-700 leading-relaxed">
                      <Info className="w-4 h-4 flex-shrink-0 mt-0.5" />
                      Esta conversa ainda não foi analisada. Use "Analisar agora" para aplicar os
                      critérios e a coleta de dados atuais do agente; novas conversas são analisadas
                      sozinhas ao terminar.
                    </p>
                  </PanelSection>
                ) : (
                  <>
                    <PanelSection title="Metadados" action={rerunButton('Reexecutar análise')}>
                      <dl>
                        <MetaRow label="Resultado da chamada">
                          <ResultBadge result={analysis.call_successful} />
                        </MetaRow>
                        {analysis.model && <MetaRow label="Modelo de análise">{analysis.model}</MetaRow>}
                        {analysis.analyzed_at && (
                          <MetaRow label="Analisada em">
                            {new Date(analysis.analyzed_at).toLocaleString('pt-BR', {
                              dateStyle: 'short',
                              timeStyle: 'short',
                            })}
                          </MetaRow>
                        )}
                      </dl>
                      {analysis.error && (
                        <p className="mt-3 px-3 py-2.5 rounded-xl bg-amber-50 text-[13px] text-amber-900 leading-relaxed">
                          A análise não foi concluída: {analysis.error}
                        </p>
                      )}
                    </PanelSection>

                    <PanelSection title="Critérios de avaliação">
                      {criteria.length === 0 ? (
                        <p className="text-[13px] text-zinc-500">Nenhum critério configurado.</p>
                      ) : (
                        <ul className="space-y-4">
                          {criteria.map((r) => (
                            <li key={r.criteria_id}>
                              <div className="flex items-center justify-between gap-3">
                                <span className="text-[13px] font-semibold text-zinc-900 break-words">
                                  {r.criteria_id}
                                </span>
                                <ResultBadge result={r.result} />
                              </div>
                              {r.rationale && (
                                <p className="text-[13px] text-zinc-500 leading-relaxed mt-1">
                                  {r.rationale}
                                </p>
                              )}
                            </li>
                          ))}
                        </ul>
                      )}
                    </PanelSection>

                    <PanelSection title="Coleta de dados">
                      {collected.length === 0 ? (
                        <p className="text-[13px] text-zinc-500">Nenhum dado configurado.</p>
                      ) : (
                        <ul className="space-y-4">
                          {collected.map((r) => {
                            const shown = formatCollected(r.value)
                            return (
                              <li key={r.data_collection_id}>
                                <div className="flex items-center gap-2">
                                  <Table2 className="w-3.5 h-3.5 text-zinc-500 flex-shrink-0" />
                                  <span className="text-[13px] font-semibold text-zinc-900 break-words">
                                    {r.data_collection_id}
                                  </span>
                                  <Chip>{typeof r.value === 'boolean' ? 'boolean' : typeof r.value === 'number' ? 'number' : 'string'}</Chip>
                                </div>
                                {r.rationale && (
                                  <p className="text-[13px] text-zinc-500 leading-relaxed mt-1 ml-5.5">
                                    {r.rationale}
                                  </p>
                                )}
                                <div className="mt-2 ml-5.5 flex items-center gap-1">
                                  <span
                                    className={`inline-block px-2.5 py-1.5 rounded-lg border text-[13px] break-all ${
                                      shown === null
                                        ? 'border-dashed border-zinc-200 text-zinc-400'
                                        : 'border-zinc-200 text-zinc-900'
                                    }`}
                                  >
                                    {shown === null ? 'Não informado' : shown}
                                  </span>
                                  {shown !== null && (
                                    <CopyButton value={shown} label={`Copiar ${r.data_collection_id}`} />
                                  )}
                                </div>
                              </li>
                            )
                          })}
                        </ul>
                      )}
                    </PanelSection>
                  </>
                )}
              </>
            )}

            {panelTab === 'ferramentas' && (
              <PanelSection title="Chamadas de ferramentas">
                {!execs || execs.length === 0 ? (
                  <p className="text-[13px] text-zinc-500">
                    Nenhuma ferramenta foi acionada nesta conversa.
                  </p>
                ) : (
                  <ul className="space-y-2">
                    {execs.map((ex) => (
                      <li key={ex.id}>
                        <details className="group/tool border border-zinc-200 rounded-xl">
                          <summary className="flex items-center justify-between gap-3 px-3 py-2.5 cursor-pointer list-none rounded-xl focus:outline-none focus-visible:ring-2 focus-visible:ring-zinc-900/20">
                            <span className="flex items-center gap-2 min-w-0">
                              <Wrench className="w-3.5 h-3.5 text-zinc-500 flex-shrink-0" />
                              <span className="font-mono text-xs font-semibold text-zinc-900 truncate">
                                {ex.tool_name}
                              </span>
                            </span>
                            <span className="flex items-center gap-2 flex-shrink-0 text-xs text-zinc-500 tabular-nums">
                              {ex.execution_time_ms} ms
                              <span
                                className={`px-2 py-0.5 rounded-full text-[11px] font-medium ${
                                  ex.status === 'success'
                                    ? 'bg-emerald-50 text-emerald-700'
                                    : 'bg-red-50 text-red-700'
                                }`}
                              >
                                {ex.status === 'success'
                                  ? 'Sucesso'
                                  : ex.status === 'rejected'
                                    ? 'Rejeitada'
                                    : 'Erro'}
                              </span>
                              <ChevronDown className="w-3.5 h-3.5 transition-transform group-open/tool:rotate-180" />
                            </span>
                          </summary>
                          <div className="px-3 pb-3 space-y-2">
                            <div>
                              <span className="text-[11px] text-zinc-500 block mb-1">Enviado</span>
                              <pre className="bg-zinc-950 text-zinc-100 p-2.5 rounded-lg text-[11px] font-mono overflow-x-auto">
                                {JSON.stringify(ex.request, null, 2)}
                              </pre>
                            </div>
                            <div>
                              <span className="text-[11px] text-zinc-500 block mb-1">Resposta</span>
                              <pre className="bg-zinc-950 text-zinc-100 p-2.5 rounded-lg text-[11px] font-mono overflow-x-auto max-h-72">
                                {JSON.stringify(ex.response, null, 2)}
                              </pre>
                            </div>
                          </div>
                        </details>
                      </li>
                    ))}
                  </ul>
                )}
              </PanelSection>
            )}

            {panelTab === 'eventos' && (
              <PanelSection title={`Eventos da sessão (${events.length})`}>
                <div className="bg-zinc-950 text-zinc-200 p-3 rounded-xl text-[11px] font-mono space-y-1 overflow-x-auto">
                  {events.map((ev) => (
                    <div key={ev.id} className="whitespace-nowrap">
                      <span className="text-zinc-500">
                        {formatRelativeTime(c.started_at, ev.created_at)}
                      </span>{' '}
                      <span className="text-emerald-400 font-semibold">{ev.type}</span>{' '}
                      <span className="text-zinc-400">{JSON.stringify(ev.payload)}</span>
                    </div>
                  ))}
                </div>
              </PanelSection>
            )}
          </div>
        </aside>
      </div>

      <RecordingPlayer
        src={c.recording_key ? `/api/conversations/${c.id}/audio` : null}
        downloadName={`conversa-${c.id}.wav`}
        fallbackSecs={durationSecs}
        audioRef={audioRef}
        onTime={handlePlayerTime}
      />
    </div>
  )
}

function VarList({ entries }: { entries: [string, string][] }) {
  if (entries.length === 0) {
    return <p className="text-[13px] text-zinc-500">Nenhuma variável.</p>
  }
  return (
    <ul>
      {entries.map(([name, value]) => (
        <li key={name} className="flex items-center justify-between gap-4 py-2 text-[13px]">
          <span className="flex items-center gap-2 min-w-0">
            <Braces className="w-3.5 h-3.5 text-zinc-500 flex-shrink-0" />
            <span className="font-medium text-zinc-900 break-all">{name}</span>
          </span>
          <span className="flex items-center gap-1 min-w-0">
            <span className={`truncate max-w-56 ${value ? 'text-zinc-600' : 'text-zinc-400'}`} title={value}>
              {value || 'vazio'}
            </span>
            {value && <CopyButton value={value} label={`Copiar ${name}`} />}
          </span>
        </li>
      ))}
    </ul>
  )
}
