import type { CallLimitsConfig } from '../api'

interface CallLimitsPanelProps {
  value?: CallLimitsConfig
  onChange: (next: CallLimitsConfig) => void
}

const inputCls =
  'w-full h-9 px-3 bg-white border border-black/10 rounded-[10px] text-sm text-zinc-950 placeholder-zinc-400 transition-colors duration-75 focus:outline-none focus:border-zinc-400'

const toLimit = (raw: string) => {
  const n = parseInt(raw, 10)
  return Number.isFinite(n) && n > 0 ? n : undefined
}

// Limites de chamadas reais do agente. Campo vazio = sem limite. Conversas de teste não contam.
export default function CallLimitsPanel({ value, onChange }: CallLimitsPanelProps) {
  const cfg = value || {}
  const patch = (p: Partial<CallLimitsConfig>) => onChange({ ...cfg, ...p })

  return (
    <div className="bg-white border border-zinc-200 rounded-2xl p-6 space-y-6">
      <div>
        <h3 className="text-[15px] font-semibold text-zinc-950">Limites de chamadas</h3>
        <p className="text-xs text-black/[0.53] mt-0.5">
          Quantas ligações este agente atende. Conversas de teste não contam nem são bloqueadas.
        </p>
      </div>

      <div className="grid grid-cols-1 sm:grid-cols-2 gap-5">
        <div>
          <label htmlFor="limit-concurrency" className="block text-sm font-medium text-zinc-950 mb-1.5">
            Chamadas simultâneas
          </label>
          <input
            id="limit-concurrency"
            type="number"
            inputMode="numeric"
            min={1}
            max={1000}
            value={cfg.concurrency_limit || ''}
            placeholder="Sem limite"
            onChange={(e) => patch({ concurrency_limit: toLimit(e.target.value) })}
            className={`${inputCls} tabular-nums`}
          />
          <p className="mt-1.5 text-xs text-black/[0.53]">
            Com o limite atingido, a próxima ligação ouve a mensagem abaixo e é desligada.
          </p>
        </div>
        <div>
          <label htmlFor="limit-daily" className="block text-sm font-medium text-zinc-950 mb-1.5">
            Chamadas por dia
          </label>
          <input
            id="limit-daily"
            type="number"
            inputMode="numeric"
            min={1}
            max={1000000}
            value={cfg.daily_limit || ''}
            placeholder="Sem limite"
            onChange={(e) => patch({ daily_limit: toLimit(e.target.value) })}
            className={`${inputCls} tabular-nums`}
          />
          <p className="mt-1.5 text-xs text-black/[0.53]">
            O dia vira à meia-noite no fuso horário do agente.
          </p>
        </div>
      </div>

      <div>
        <label htmlFor="limit-busy" className="block text-sm font-medium text-zinc-950 mb-1.5">
          Mensagem quando o limite é atingido
        </label>
        <textarea
          id="limit-busy"
          value={cfg.busy_message || ''}
          maxLength={300}
          rows={2}
          onChange={(e) => patch({ busy_message: e.target.value })}
          placeholder="No momento todos os nossos atendentes estão ocupados. Por favor, ligue novamente em alguns instantes."
          className={`${inputCls} h-auto py-2 leading-relaxed [field-sizing:content] min-h-16`}
          style={{ resize: 'none' }}
        />
        <p className="mt-1.5 text-xs text-black/[0.53]">
          Falada por telefone antes de desligar. Vazio: usa o texto de exemplo acima.
        </p>
      </div>
    </div>
  )
}
