import { useCallback, useEffect, useState } from 'react'
import { Activity, ChevronDown, RefreshCw } from 'lucide-react'
import { api, type SipEvent } from '../api'

const kindLabel: Record<string, string> = {
  options: 'Consulta do PBX',
  register_refused: 'Registro recusado',
  register_ok: 'Aparelho registrado',
  invite_bad_request: 'Chamada inválida',
  invite_error: 'Erro interno',
  invite_unknown_number: 'Número não cadastrado',
  invite_rejected: 'Chamada recusada',
  invite_challenge: 'Senha solicitada',
  invite_received: 'Chamada recebida',
  call_answered: 'Chamada atendida',
  call_not_established: 'Não estabelecida',
  ack_received: 'Confirmada pelo PBX',
  rtp_started: 'Áudio chegando',
  rtp_missing: 'Sem áudio do PBX',
  reinvite: 'Áudio renegociado',
  reinvite_refused: 'Renegociação recusada',
  transfer: 'Transferência',
  transfer_failed: 'Transferência falhou',
  bye_failed: 'Encerramento sem resposta',
  call_ended: 'Chamada encerrada',
}

// Histórico recente de sinalização SIP: mostra em que passo a chamada do PBX para.
export default function SipDiagnostics() {
  const [open, setOpen] = useState(false)
  const [events, setEvents] = useState<SipEvent[] | null>(null)
  const [loading, setLoading] = useState(false)
  const [err, setErr] = useState('')

  const load = useCallback(async () => {
    setLoading(true)
    try {
      setEvents((await api<SipEvent[]>('/api/phone-numbers/sip/events')) || [])
      setErr('')
    } catch (e) {
      setErr((e as Error).message)
    } finally {
      setLoading(false)
    }
  }, [])

  // Aberto, atualiza sozinho a cada 5 s para acompanhar uma chamada de teste.
  useEffect(() => {
    if (!open) return
    load()
    const id = window.setInterval(load, 5000)
    return () => window.clearInterval(id)
  }, [open, load])

  return (
    <div className="bg-white border border-zinc-200 rounded-xl overflow-hidden">
      <div className="flex items-center justify-between gap-3 px-4 py-3">
        <button
          type="button"
          onClick={() => setOpen((v) => !v)}
          aria-expanded={open}
          className="flex items-center gap-2.5 text-left flex-1 min-w-0"
        >
          <Activity className="w-4 h-4 text-zinc-500 flex-shrink-0" />
          <span className="min-w-0">
            <span className="block text-sm font-semibold text-zinc-900">Diagnóstico SIP</span>
            <span className="block text-xs text-zinc-500">
              Cada passo das chamadas que chegam pelo tronco SIP direto, com o motivo quando não conectam.
            </span>
          </span>
          <ChevronDown className={`w-4 h-4 text-zinc-400 flex-shrink-0 transition-transform ${open ? 'rotate-180' : ''}`} />
        </button>
        {open && (
          <button
            type="button"
            onClick={load}
            disabled={loading}
            className="inline-flex items-center gap-1.5 px-2.5 py-1 rounded-lg border border-zinc-200 hover:bg-zinc-50 disabled:opacity-40 text-xs font-medium text-zinc-700 flex-shrink-0"
          >
            <RefreshCw className={`w-3.5 h-3.5 ${loading ? 'animate-spin' : ''}`} />
            Atualizar
          </button>
        )}
      </div>

      {open && (
        <div className="border-t border-zinc-200">
          {err && <p className="px-4 py-3 text-xs text-red-600">{err}</p>}
          {events && events.length === 0 && !err && (
            <p className="px-4 py-4 text-xs text-zinc-500 leading-relaxed">
              Nenhuma chamada SIP chegou de um PBX liberado desde que o servidor iniciou. Se o PBX já discou, a
              chamada não está chegando a este servidor: confira no PBX o endereço e a porta do tronco e se a saída
              para a porta 5060 está liberada. Chamadas de um IP que não está em nenhum número também não aparecem
              aqui; ficam só no log do servidor.
            </p>
          )}
          {events && events.length > 0 && (
            <div className="max-h-96 overflow-auto">
              <table className="w-full text-xs">
                <thead className="bg-zinc-50 text-zinc-500 sticky top-0">
                  <tr className="text-left">
                    <th className="px-4 py-2 font-medium whitespace-nowrap">Hora</th>
                    <th className="px-2 py-2 font-medium">Evento</th>
                    <th className="px-2 py-2 font-medium">Origem</th>
                    <th className="px-2 py-2 font-medium">Discado</th>
                    <th className="px-4 py-2 font-medium">Detalhe</th>
                  </tr>
                </thead>
                <tbody className="divide-y divide-zinc-100">
                  {events.map((e, i) => (
                    <tr key={`${e.at}-${i}`} className="align-top">
                      <td className="px-4 py-2 font-mono text-zinc-500 whitespace-nowrap">
                        {new Date(e.at).toLocaleTimeString('pt-BR')}
                      </td>
                      <td className="px-2 py-2 whitespace-nowrap">
                        <span
                          className={`inline-block px-1.5 py-0.5 rounded font-medium ${
                            e.level === 'warn' ? 'bg-amber-100 text-amber-900' : 'bg-zinc-100 text-zinc-700'
                          }`}
                        >
                          {kindLabel[e.kind] || e.kind}
                          {e.status ? ` · ${e.status}` : ''}
                        </span>
                      </td>
                      <td className="px-2 py-2 font-mono text-zinc-700 whitespace-nowrap">
                        {e.source_ip}
                        {e.transport ? <span className="text-zinc-400"> {e.transport}</span> : null}
                      </td>
                      <td className="px-2 py-2 font-mono text-zinc-700 break-all">{e.dialed || '—'}</td>
                      <td className="px-4 py-2 text-zinc-600 leading-relaxed">
                        {e.detail}
                        {(e.from || e.user_agent) && (
                          <span className="block text-zinc-400 break-all">
                            {e.from ? `de ${e.from}` : ''}
                            {e.from && e.user_agent ? ' · ' : ''}
                            {e.user_agent || ''}
                          </span>
                        )}
                      </td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          )}
        </div>
      )}
    </div>
  )
}
