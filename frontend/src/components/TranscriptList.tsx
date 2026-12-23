import { ArrowRightLeft, Check, Copy, PhoneOff, ShieldAlert, Sparkles, User, Wrench, Zap } from 'lucide-react'
import type { TimelineItem } from '../lib/conversationTimeline'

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

function badgeIcon(t: string) {
  if (t === 'procedure') return <Sparkles className="w-3.5 h-3.5" />
  if (t === 'transfer') return <ArrowRightLeft className="w-3.5 h-3.5" />
  if (t === 'tool') return <Wrench className="w-3.5 h-3.5" />
  if (t === 'operator') return <PhoneOff className="w-3.5 h-3.5" />
  if (t === 'guardian') return <ShieldAlert className="w-3.5 h-3.5" />
  return <Zap className="w-3.5 h-3.5" />
}

interface TranscriptListProps {
  items: TimelineItem[]
  /** Nome do agente da conversa: as falas dele aparecem só como "Agente". */
  agentName: string
  /** Fala destacada (a que está tocando na gravação). */
  activeMessageId?: string | null
  /** Se vier, o horário da fala vira um botão (ouvir a partir deste ponto). */
  onSeek?: (secs: number) => void
  seekDisabled?: boolean
  /** Se vier, cada fala ganha o botão de copiar. */
  onCopyBubble?: (id: string, speaker: string, text: string) => void
  copiedBubbleId?: string | null
}

// Transcrição em lista: as mesmas bolhas e marcadores na conversa gravada e na chamada ao vivo.
export default function TranscriptList({
  items,
  agentName,
  activeMessageId = null,
  onSeek,
  seekDisabled = false,
  onCopyBubble,
  copiedBubbleId = null,
}: TranscriptListProps) {
  return (
    <ol className="space-y-1">
      {items.map((item) => {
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
                {isCaller ? 'Usuário' : item.speaker === agentName ? 'Agente' : item.speaker}
              </div>
              <p className="text-sm text-zinc-900 leading-relaxed whitespace-pre-wrap break-words mt-0.5">
                {isCaller ? item.text : renderSpeech(item.text)}
              </p>
              <div className="flex items-center gap-3 mt-1.5 text-[13px] text-zinc-500">
                {onSeek ? (
                  <button
                    type="button"
                    onClick={() => onSeek(item.atSecs)}
                    disabled={seekDisabled}
                    title="Ouvir a partir deste ponto"
                    className="tabular-nums rounded hover:text-zinc-950 cursor-pointer disabled:cursor-default disabled:hover:text-zinc-500 focus:outline-none focus-visible:ring-2 focus-visible:ring-zinc-900/20"
                  >
                    {item.relTimeStr}
                  </button>
                ) : (
                  <span className="tabular-nums">{item.relTimeStr}</span>
                )}
                {item.latencyMs !== undefined && (
                  <span
                    className="tabular-nums border-l border-zinc-200 pl-3"
                    title="Tempo entre o fim da fala do cliente e o início da resposta do agente"
                  >
                    Resposta em {Math.round(item.latencyMs)} ms
                    {item.hadTool ? ' (com ferramenta)' : ''}
                  </span>
                )}
                {onCopyBubble && (
                  <button
                    type="button"
                    onClick={() => onCopyBubble(item.id, item.speaker, item.text)}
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
                )}
              </div>
            </div>
          </li>
        )
      })}
    </ol>
  )
}
