import { useEffect, useState } from 'react'
import { PhoneForwarded, Plus, Trash2, X } from 'lucide-react'
import Sheet from './Sheet'
import Button from './Button'
import type { NumberTransferRule, SIPHeader, TransferToNumberToolConfig } from '../api'

interface TransferToNumberDrawerProps {
  open: boolean
  value?: TransferToNumberToolConfig
  onClose: () => void
  onSave: (next: TransferToNumberToolConfig) => void
}

const isSipUri = (dest: string) => /^sips?:/i.test(dest.trim())

const inputCls =
  'w-full h-9 px-3 bg-white border border-black/10 rounded-[10px] text-sm text-zinc-950 placeholder-zinc-400 transition-colors duration-75 focus:outline-none focus:border-zinc-400'

// Regras de destino da transferência para número. Com regras cadastradas, o agente só pode
// transferir para estes destinos; ele escolhe a regra pela condição e nunca informa o número.
export default function TransferToNumberDrawer({ open, value, onClose, onSave }: TransferToNumberDrawerProps) {
  const [description, setDescription] = useState('')
  const [rules, setRules] = useState<NumberTransferRule[]>([])

  useEffect(() => {
    if (!open) return
    setDescription(value?.description || '')
    setRules(
      (value?.transfers || []).map((r) => ({
        ...r,
        custom_sip_headers: r.custom_sip_headers ? [...r.custom_sip_headers] : [],
      })),
    )
  }, [open, value])

  const updateRule = (idx: number, patch: Partial<NumberTransferRule>) =>
    setRules((prev) => prev.map((r, i) => (i === idx ? { ...r, ...patch } : r)))

  const updateHeader = (ruleIdx: number, headerIdx: number, patch: Partial<SIPHeader>) =>
    updateRule(ruleIdx, {
      custom_sip_headers: (rules[ruleIdx].custom_sip_headers || []).map((h, i) =>
        i === headerIdx ? { ...h, ...patch } : h,
      ),
    })

  const problems = rules.map((r) => {
    if (!r.destination.trim()) return 'Informe o destino.'
    if (rules.length > 1 && !r.condition.trim()) return 'Descreva quando usar este destino.'
    return ''
  })
  const canSave = problems.every((p) => !p)

  const save = () => {
    onSave({
      description: description.trim(),
      transfers: rules.map((r) => ({
        condition: r.condition.trim(),
        destination: r.destination.trim(),
        destination_type: isSipUri(r.destination) ? 'sip_uri' : 'phone',
        custom_sip_headers: isSipUri(r.destination)
          ? (r.custom_sip_headers || []).filter((h) => h.key.trim() || h.value.trim())
          : [],
      })),
    })
  }

  return (
    <Sheet open={open} onClose={onClose} side="right" sizeClass="max-w-2xl">
      <div className="h-full flex flex-col overflow-hidden bg-white text-zinc-950">
        <div className="px-6 h-14 flex items-center justify-between border-b border-black/[0.075] flex-shrink-0">
          <div className="flex items-center gap-3">
            <span className="w-8 h-8 rounded-lg border border-black/10 flex items-center justify-center">
              <PhoneForwarded className="w-4 h-4" />
            </span>
            <h2 className="text-[15px] font-semibold">Transferir para número</h2>
          </div>
          <button
            type="button"
            onClick={onClose}
            aria-label="Fechar"
            className="p-1.5 rounded-lg text-zinc-500 hover:text-zinc-950 hover:bg-zinc-100 transition-colors duration-75 cursor-pointer"
          >
            <X className="w-4 h-4" />
          </button>
        </div>

        <div className="flex-1 overflow-y-auto px-6 py-5 space-y-6 text-sm">
          <p className="text-black/[0.53] leading-relaxed">
            Cadastre os destinos para onde este agente pode transferir a ligação e quando usar cada
            um. O agente escolhe a regra pela condição; ele não consegue discar um número que não
            esteja aqui. Sem nenhuma regra, o agente informa o número por conta própria.
          </p>

          <div>
            <label className="block font-medium mb-1.5" htmlFor="transfer-description">
              Instrução adicional <span className="font-normal text-black/[0.53]">(opcional)</span>
            </label>
            <textarea
              id="transfer-description"
              value={description}
              rows={2}
              maxLength={1000}
              onChange={(e) => setDescription(e.target.value)}
              placeholder="ex.: Só transfira depois de tentar resolver e confirmar o CPF do cliente."
              className={`${inputCls} h-auto py-2 leading-relaxed [field-sizing:content] min-h-16`}
              style={{ resize: 'none' }}
            />
          </div>

          <div className="space-y-3">
            <div className="flex items-center justify-between">
              <h3 className="font-medium">Regras de transferência</h3>
              <Button
                size="sm"
                variant="secondary"
                type="button"
                disabled={rules.length >= 20}
                onClick={() =>
                  setRules([
                    ...rules,
                    { condition: '', destination: '', destination_type: 'phone', custom_sip_headers: [] },
                  ])
                }
              >
                <Plus className="w-3.5 h-3.5" /> Adicionar regra
              </Button>
            </div>

            {rules.length === 0 && (
              <p className="px-4 py-6 rounded-2xl border border-dashed border-black/15 text-center text-black/[0.53]">
                Nenhuma regra. Adicione ao menos um destino para restringir as transferências.
              </p>
            )}

            {rules.map((rule, idx) => {
              const sip = isSipUri(rule.destination)
              const headers = rule.custom_sip_headers || []
              return (
                <div key={idx} className="p-4 rounded-2xl border border-black/10 space-y-4">
                  <div className="flex items-center justify-between">
                    <span className="text-xs font-medium text-black/[0.53]">Regra {idx + 1}</span>
                    <button
                      type="button"
                      onClick={() => setRules(rules.filter((_, i) => i !== idx))}
                      aria-label={`Remover regra ${idx + 1}`}
                      title="Remover regra"
                      className="p-1.5 rounded-lg text-zinc-400 hover:text-red-600 hover:bg-red-50 transition-colors duration-75 cursor-pointer"
                    >
                      <Trash2 className="w-4 h-4" />
                    </button>
                  </div>

                  <div>
                    <label className="block font-medium mb-1.5">Quando transferir</label>
                    <textarea
                      value={rule.condition}
                      rows={2}
                      maxLength={1000}
                      onChange={(e) => updateRule(idx, { condition: e.target.value })}
                      placeholder="ex.: Quando o cliente pedir um atendente humano ou demonstrar insatisfação."
                      className={`${inputCls} h-auto py-2 leading-relaxed [field-sizing:content] min-h-16`}
                      style={{ resize: 'none' }}
                    />
                  </div>

                  <div>
                    <label className="block font-medium mb-1.5">Destino</label>
                    <input
                      type="text"
                      value={rule.destination}
                      onChange={(e) => updateRule(idx, { destination: e.target.value })}
                      placeholder="+5511999998888, ramal ou sip:8016@pbx.exemplo.com:5060"
                      className={`${inputCls} font-mono text-[13px]`}
                    />
                    <p className="mt-1.5 text-xs text-black/[0.53]">
                      {sip
                        ? 'SIP URI: a ligação é encaminhada ao seu PBX. Aceita variáveis, como {{ramal}}.'
                        : 'Número no formato internacional (+55…), ramal, ou uma SIP URI começando com sip:.'}
                    </p>
                  </div>

                  {sip && (
                    <div className="space-y-2">
                      <div className="flex items-center justify-between">
                        <span className="font-medium">Cabeçalhos SIP personalizados</span>
                        <button
                          type="button"
                          disabled={headers.length >= 20}
                          onClick={() =>
                            updateRule(idx, {
                              custom_sip_headers: [...headers, { type: 'dynamic', key: '', value: '' }],
                            })
                          }
                          className="inline-flex items-center gap-1 h-6 px-2 rounded-lg border border-black/10 text-xs font-medium hover:bg-zinc-50 transition-colors duration-75 cursor-pointer disabled:opacity-40"
                        >
                          <Plus className="w-3 h-3" /> Cabeçalho
                        </button>
                      </div>
                      {headers.length === 0 && (
                        <p className="text-xs text-black/[0.53]">
                          Use para entregar dados ao PBX junto com a ligação (ex.: o CPF do cliente).
                        </p>
                      )}
                      {headers.map((h, hIdx) => (
                        <div key={hIdx} className="grid grid-cols-[1fr_8.5rem_1fr_auto] gap-2 items-center">
                          <input
                            type="text"
                            value={h.key}
                            maxLength={64}
                            aria-label="Nome do cabeçalho"
                            placeholder="X-CPF"
                            onChange={(e) => updateHeader(idx, hIdx, { key: e.target.value })}
                            className={`${inputCls} font-mono text-[13px]`}
                          />
                          <select
                            value={h.type === 'dynamic' ? 'dynamic' : 'static'}
                            aria-label="Tipo do valor"
                            onChange={(e) => updateHeader(idx, hIdx, { type: e.target.value as SIPHeader['type'] })}
                            className={inputCls}
                          >
                            <option value="dynamic">Variável</option>
                            <option value="static">Texto fixo</option>
                          </select>
                          <input
                            type="text"
                            value={h.value}
                            aria-label="Valor do cabeçalho"
                            placeholder={h.type === 'dynamic' ? 'cpf' : 'valor'}
                            onChange={(e) => updateHeader(idx, hIdx, { value: e.target.value })}
                            className={`${inputCls} font-mono text-[13px]`}
                          />
                          <button
                            type="button"
                            aria-label="Remover cabeçalho"
                            onClick={() =>
                              updateRule(idx, { custom_sip_headers: headers.filter((_, i) => i !== hIdx) })
                            }
                            className="p-1.5 rounded-lg text-zinc-400 hover:text-red-600 hover:bg-red-50 transition-colors duration-75 cursor-pointer"
                          >
                            <Trash2 className="w-4 h-4" />
                          </button>
                        </div>
                      ))}
                      {headers.length > 0 && (
                        <p className="text-xs text-black/[0.53]">
                          Em números da Twilio, cabeçalhos sem o prefixo <span className="font-mono">X-</span>{' '}
                          são enviados com ele (ex.: CPF vira X-CPF).
                        </p>
                      )}
                    </div>
                  )}

                  {problems[idx] && <p className="text-xs text-red-600">{problems[idx]}</p>}
                </div>
              )
            })}
          </div>
        </div>

        <div className="px-6 h-16 flex items-center justify-end gap-2 border-t border-black/[0.075] flex-shrink-0">
          <Button size="sm" variant="secondary" type="button" onClick={onClose}>
            Cancelar
          </Button>
          <Button size="sm" type="button" disabled={!canSave} onClick={save}>
            Salvar regras
          </Button>
        </div>
      </div>
    </Sheet>
  )
}
