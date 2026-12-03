import { useState } from 'react'
import { AlertTriangle, RefreshCw, Search } from 'lucide-react'
import { api, type SipInfo, type SipSourceResolution } from '../api'

export type SipTrunkValue = { sources: string; username: string; password: string }

export const emptySipTrunk: SipTrunkValue = { sources: '', username: '', password: '' }

// Divide o texto do campo em itens: um por linha, vírgula ou espaço.
export function splitSources(text: string): string[] {
  return text
    .split(/[\s,;]+/)
    .map((s) => s.trim())
    .filter(Boolean)
}

const inputCls =
  'w-full px-3 py-2 bg-white border border-zinc-200 rounded-lg text-sm text-zinc-900 focus:outline-none focus:ring-1 focus:ring-zinc-900'

// Endereço para onde o PBX do cliente envia as chamadas deste número.
export function SipAddress({ info, number }: { info: SipInfo | null; number: string }) {
  if (!info) return null
  if (!info.enabled) {
    return (
      <div className="p-3 bg-amber-50 border border-amber-200 rounded-lg flex items-start gap-2 text-xs text-amber-900">
        <AlertTriangle className="w-4 h-4 text-amber-600 flex-shrink-0 mt-0.5" />
        <span>
          O SIP direto ainda não está ativado neste servidor. O número pode ser cadastrado, mas só recebe
          chamadas depois que as portas SIP forem abertas e a variável <code className="font-mono">SIP_PUBLIC_IP</code> for
          definida.
        </span>
      </div>
    )
  }
  const user = number.trim() || 'NUMERO'
  return (
    <div className="p-3 bg-zinc-50 border border-zinc-200 rounded-lg text-xs text-zinc-700 space-y-1.5">
      <span className="font-semibold text-zinc-900 block">No PBX do cliente, crie um tronco apontando para:</span>
      <code className="block font-mono bg-white px-2 py-1.5 rounded border border-zinc-200 text-zinc-900 break-all">
        sip:{user}@{info.host}:{info.port}
      </code>
      <p className="text-zinc-500 leading-relaxed">
        Transporte UDP ou TCP, áudio G.711 (PCMU ou PCMA) sem criptografia. O número discado precisa chegar igual
        ao cadastrado aqui (com ou sem “+”).
      </p>
    </div>
  )
}

// Campos de quem pode ligar: domínio/IP do PBX e, opcionalmente, usuário e senha.
export default function SipTrunkFields({
  value,
  onChange,
  hasPassword = false,
}: {
  value: SipTrunkValue
  onChange: (v: SipTrunkValue) => void
  hasPassword?: boolean
}) {
  const [checking, setChecking] = useState(false)
  const [resolved, setResolved] = useState<SipSourceResolution[] | null>(null)
  const [checkErr, setCheckErr] = useState('')

  const check = async () => {
    setChecking(true)
    setCheckErr('')
    setResolved(null)
    try {
      const out = await api<SipSourceResolution[]>('/api/phone-numbers/sip/resolve', {
        method: 'POST',
        body: JSON.stringify({ sources: splitSources(value.sources) }),
      })
      setResolved(out || [])
    } catch (err) {
      setCheckErr((err as Error).message)
    } finally {
      setChecking(false)
    }
  }

  return (
    <div className="space-y-3">
      <div>
        <label className="block text-xs font-semibold text-zinc-700 uppercase tracking-wider mb-1">
          Domínio ou IP do PBX
        </label>
        <textarea
          rows={2}
          placeholder={'pbx.cliente.com.br\n200.150.10.20 ou 200.150.10.0/24'}
          value={value.sources}
          onChange={(e) => {
            setResolved(null)
            onChange({ ...value, sources: e.target.value })
          }}
          className={`${inputCls} font-mono`}
        />
        <div className="flex items-start justify-between gap-3 mt-1">
          <span className="block text-[11px] text-zinc-400 leading-relaxed">
            Um por linha: domínio, IP ou faixa. Só chamadas vindas desses endereços são atendidas. O domínio é
            convertido nos IPs que ele publica no DNS.
          </span>
          <button
            type="button"
            onClick={check}
            disabled={checking || splitSources(value.sources).length === 0}
            className="inline-flex items-center gap-1.5 px-2.5 py-1 rounded-lg border border-zinc-200 hover:bg-zinc-50 disabled:opacity-40 text-xs font-medium text-zinc-700 flex-shrink-0"
          >
            {checking ? <RefreshCw className="w-3.5 h-3.5 animate-spin" /> : <Search className="w-3.5 h-3.5" />}
            Verificar
          </button>
        </div>
        {checkErr && <p className="mt-1.5 text-xs text-red-600">{checkErr}</p>}
        {resolved && (
          <ul className="mt-1.5 space-y-1 text-xs">
            {resolved.map((r) => (
              <li key={r.source} className="flex flex-wrap items-baseline gap-x-2 font-mono">
                <span className="text-zinc-900">{r.source}</span>
                {r.error || r.ips.length === 0 ? (
                  <span className="text-red-600 font-sans">{r.error || 'sem endereço IP'}</span>
                ) : (
                  <span className="text-zinc-500">→ {r.ips.join(', ')}</span>
                )}
              </li>
            ))}
          </ul>
        )}
      </div>

      <div className="grid grid-cols-1 sm:grid-cols-2 gap-3">
        <div>
          <label className="block text-xs font-semibold text-zinc-700 uppercase tracking-wider mb-1">
            Usuário do tronco (opcional)
          </label>
          <input
            type="text"
            autoComplete="off"
            value={value.username}
            onChange={(e) => onChange({ ...value, username: e.target.value })}
            className={inputCls}
          />
        </div>
        <div>
          <label className="block text-xs font-semibold text-zinc-700 uppercase tracking-wider mb-1">Senha</label>
          <input
            type="password"
            autoComplete="new-password"
            placeholder={hasPassword ? '•••••••• (manter a atual)' : ''}
            value={value.password}
            onChange={(e) => onChange({ ...value, password: e.target.value })}
            className={inputCls}
          />
        </div>
      </div>
      <p className="text-[11px] text-zinc-400 leading-relaxed">
        Use usuário e senha quando o PBX não sai sempre dos mesmos IPs do domínio. Com os dois preenchidos, a
        chamada precisa vir de uma origem liberada e também autenticar.
      </p>
    </div>
  )
}
