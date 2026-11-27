import type { ConversationFlowConfig } from '../api'

interface ConversationFlowPanelProps {
  value?: ConversationFlowConfig
  onChange: (next: ConversationFlowConfig) => void
}

const inputCls =
  'w-full h-9 px-3 bg-white border border-black/10 rounded-[10px] text-sm text-zinc-950 placeholder-zinc-400 transition-colors duration-75 focus:outline-none focus:border-zinc-400'

function SecondsField({
  id,
  label,
  help,
  value,
  placeholder,
  min,
  max,
  onChange,
}: {
  id: string
  label: string
  help: string
  value?: number
  placeholder: string
  min: number
  max: number
  onChange: (v: number | undefined) => void
}) {
  return (
    <div>
      <label htmlFor={id} className="block text-sm font-medium text-zinc-950 mb-1.5">
        {label}
      </label>
      <div className="relative">
        <input
          id={id}
          type="number"
          inputMode="numeric"
          min={min}
          max={max}
          value={value || ''}
          placeholder={placeholder}
          onChange={(e) => {
            const n = parseInt(e.target.value, 10)
            onChange(Number.isFinite(n) && n > 0 ? n : undefined)
          }}
          className={`${inputCls} pr-20 tabular-nums`}
        />
        <span className="absolute right-3 top-1/2 -translate-y-1/2 text-xs text-black/[0.45] pointer-events-none">
          segundos
        </span>
      </div>
      <p className="mt-1.5 text-xs text-black/[0.53] leading-relaxed">{help}</p>
    </div>
  )
}

// Tempos de silêncio e mensagens de encerramento do agente. Campo vazio = padrão da plataforma.
export default function ConversationFlowPanel({ value, onChange }: ConversationFlowPanelProps) {
  const cfg = value || {}
  const patch = (p: Partial<ConversationFlowConfig>) => onChange({ ...cfg, ...p })

  const ask = cfg.turn_timeout_secs
  const end = cfg.silence_end_call_timeout_secs
  const conflict = ask && end && end <= ask

  return (
    <div className="bg-white border border-zinc-200 rounded-2xl p-6 space-y-6">
      <div>
        <h3 className="text-[15px] font-semibold text-zinc-950">Fluxo da conversa</h3>
        <p className="text-xs text-black/[0.53] mt-0.5">
          O que o agente faz quando o cliente fica em silêncio e como ele encerra a ligação.
        </p>
      </div>

      <div className="grid grid-cols-1 sm:grid-cols-2 gap-5">
        <SecondsField
          id="flow-turn-timeout"
          label="Silêncio até perguntar"
          help="Depois desse tempo sem resposta, o agente pergunta se o cliente continua na linha. Se o agente pediu para aguardar, ele espera ao menos 28 s."
          value={ask}
          placeholder="13"
          min={3}
          max={120}
          onChange={(v) => patch({ turn_timeout_secs: v })}
        />
        <SecondsField
          id="flow-silence-end"
          label="Silêncio até encerrar"
          help="Tempo total de silêncio até o agente se despedir e desligar. Vazio: o mesmo tempo de novo depois da pergunta."
          value={end}
          placeholder={String((ask || 13) * 2)}
          min={10}
          max={600}
          onChange={(v) => patch({ silence_end_call_timeout_secs: v })}
        />
      </div>
      {conflict ? (
        <p className="text-xs text-red-600 -mt-3">
          O tempo até encerrar precisa ser maior que o tempo até perguntar.
        </p>
      ) : null}

      <div>
        <label htmlFor="flow-max-duration" className="block text-sm font-medium text-zinc-950 mb-1.5">
          Mensagem ao atingir a duração máxima
        </label>
        <textarea
          id="flow-max-duration"
          value={cfg.max_duration_message || ''}
          maxLength={500}
          rows={2}
          onChange={(e) => patch({ max_duration_message: e.target.value })}
          placeholder="ex.: Nosso tempo de atendimento chegou ao fim. Se precisar, é só ligar de novo. Até logo!"
          className={`${inputCls} h-auto py-2 leading-relaxed [field-sizing:content] min-h-16`}
          style={{ resize: 'none' }}
        />
        <p className="mt-1.5 text-xs text-black/[0.53]">
          Vazio: a ligação cai sem aviso quando o tempo máximo acaba. Aceita variáveis, como{' '}
          <span className="font-mono">{'{{primNome}}'}</span>.
        </p>
      </div>

      <div>
        <label htmlFor="flow-voicemail" className="block text-sm font-medium text-zinc-950 mb-1.5">
          Recado para caixa postal
        </label>
        <textarea
          id="flow-voicemail"
          value={cfg.voicemail_message || ''}
          maxLength={1000}
          rows={2}
          onChange={(e) => patch({ voicemail_message: e.target.value })}
          placeholder="ex.: Olá, aqui é a Livia, da GEAP. Tentamos falar com você e ligaremos novamente."
          className={`${inputCls} h-auto py-2 leading-relaxed [field-sizing:content] min-h-16`}
          style={{ resize: 'none' }}
        />
        <p className="mt-1.5 text-xs text-black/[0.53]">
          Vazio: o agente desliga assim que identifica a caixa postal. Só vale com a detecção de
          correio de voz ligada em Ferramentas.
        </p>
      </div>
    </div>
  )
}
