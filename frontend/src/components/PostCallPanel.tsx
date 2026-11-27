import { ClipboardList, ListChecks, Plus, Trash2, Webhook } from 'lucide-react'
import Button from './Button'
import type { DataCollectionItem, EvaluationCriterion, PostCallConfig } from '../api'

interface PostCallPanelProps {
  value?: PostCallConfig
  saving?: boolean
  onChange: (next: PostCallConfig) => void
  onSave: (next: PostCallConfig) => void
}

const DATA_TYPES: { id: DataCollectionItem['type']; label: string }[] = [
  { id: 'string', label: 'Texto' },
  { id: 'boolean', label: 'Sim/Não' },
  { id: 'integer', label: 'Número inteiro' },
  { id: 'number', label: 'Número decimal' },
]

// Gera o id do critério a partir do nome, como a ElevenLabs ("Confirmação de Dados" -> "confirmacao_de_dados").
function slugify(name: string): string {
  return name
    .normalize('NFD')
    .replace(/[̀-ͯ]/g, '')
    .toLowerCase()
    .replace(/[^a-z0-9]+/g, '_')
    .replace(/^_+|_+$/g, '')
    .slice(0, 80)
}

const inputCls =
  'w-full px-3 py-2 bg-zinc-50 border border-zinc-200 rounded-xl text-xs text-zinc-900 focus:outline-none focus:border-zinc-400'

export default function PostCallPanel({ value, saving, onChange, onSave }: PostCallPanelProps) {
  const cfg: PostCallConfig = value || {}
  const items = cfg.data_collection || []
  const criteria = cfg.evaluation_criteria || []

  const patch = (p: Partial<PostCallConfig>) => onChange({ ...cfg, ...p })

  const updateItem = (idx: number, p: Partial<DataCollectionItem>) =>
    patch({ data_collection: items.map((it, i) => (i === idx ? { ...it, ...p } : it)) })

  const updateCriterion = (idx: number, p: Partial<EvaluationCriterion>) =>
    patch({ evaluation_criteria: criteria.map((c, i) => (i === idx ? { ...c, ...p } : c)) })

  const duplicatedIds = new Set<string>()
  const seenIds = new Set<string>()
  for (const it of items) {
    const key = it.identifier.trim().toLowerCase()
    if (key && seenIds.has(key)) duplicatedIds.add(key)
    seenIds.add(key)
  }

  return (
    <div className="max-w-4xl mx-auto px-6 sm:px-10 py-8 space-y-6">
      <div className="flex flex-wrap items-start justify-between gap-3">
        <div>
          <h2 className="text-xl font-bold text-zinc-900">Análise pós-chamada</h2>
          <p className="text-xs text-zinc-500 mt-0.5 max-w-2xl">
            Ao fim de cada conversa, a transcrição é analisada para avaliar critérios de sucesso,
            extrair dados e gerar um resumo. Funciona com qualquer modelo de voz (Gemini Live, GPT
            Realtime e GPT Live), pois roda depois da chamada. Vale para novas conversas após
            salvar; em produção, após publicar.
          </p>
        </div>
        <Button size="sm" type="button" disabled={saving} onClick={() => onSave(cfg)}>
          {saving ? 'Salvando…' : 'Salvar análise'}
        </Button>
      </div>

      {/* Critérios de avaliação */}
      <section className="bg-white border border-zinc-200 rounded-2xl p-6 space-y-4 text-xs">
        <div className="flex items-center justify-between gap-3">
          <div className="flex items-center gap-2">
            <ListChecks className="w-4 h-4 text-zinc-700" />
            <div>
              <h3 className="font-semibold text-zinc-900 text-sm">Critérios de avaliação</h3>
              <p className="text-[11px] text-zinc-500">
                Cada critério resulta em sucesso, falha ou desconhecido, com justificativa. Qualquer
                falha marca a chamada como malsucedida.
              </p>
            </div>
          </div>
          <Button
            size="sm"
            type="button"
            variant="secondary"
            disabled={criteria.length >= 30}
            onClick={() =>
              patch({ evaluation_criteria: [...criteria, { id: '', name: '', prompt: '' }] })
            }
          >
            <Plus className="w-3.5 h-3.5" /> Adicionar critério
          </Button>
        </div>

        {criteria.length === 0 && (
          <p className="text-zinc-400 py-2">Nenhum critério configurado.</p>
        )}

        {criteria.map((c, idx) => (
          <div key={idx} className="p-4 bg-zinc-50/70 border border-zinc-200/80 rounded-2xl space-y-3">
            <div className="flex items-start gap-3">
              <div className="flex-1">
                <label className="block font-semibold text-zinc-800 mb-1">Nome</label>
                <input
                  type="text"
                  value={c.name}
                  maxLength={80}
                  placeholder="ex: Confirmação de dados"
                  onChange={(e) => {
                    const name = e.target.value
                    // O id acompanha o nome enquanto não foi editado manualmente.
                    const autoId = !c.id || c.id === slugify(c.name)
                    updateCriterion(idx, { name, ...(autoId ? { id: slugify(name) } : {}) })
                  }}
                  className={inputCls.replace('bg-zinc-50', 'bg-white')}
                />
              </div>
              <div className="w-56">
                <label className="block font-semibold text-zinc-800 mb-1">Identificador</label>
                <input
                  type="text"
                  value={c.id}
                  maxLength={80}
                  placeholder="confirmacao_de_dados"
                  onChange={(e) => updateCriterion(idx, { id: slugify(e.target.value) })}
                  className={`${inputCls.replace('bg-zinc-50', 'bg-white')} font-mono`}
                />
              </div>
              <button
                type="button"
                title="Remover critério"
                aria-label="Remover critério"
                onClick={() => patch({ evaluation_criteria: criteria.filter((_, i) => i !== idx) })}
                className="mt-6 p-2 rounded-lg text-zinc-400 hover:text-red-600 hover:bg-red-50 transition-colors cursor-pointer"
              >
                <Trash2 className="w-4 h-4" />
              </button>
            </div>
            <div>
              <label className="block font-semibold text-zinc-800 mb-1">
                Critério (instrução para o avaliador)
              </label>
              <textarea
                value={c.prompt}
                rows={3}
                maxLength={4000}
                placeholder="ex: O agente deve pedir o CPF antes do nome e confirmar a titularidade. Marque falha se o agente informou dados sem confirmar."
                onChange={(e) => updateCriterion(idx, { prompt: e.target.value })}
                className={`${inputCls.replace('bg-zinc-50', 'bg-white')} resize-y leading-relaxed`}
              />
            </div>
          </div>
        ))}
      </section>

      {/* Coleta de dados */}
      <section className="bg-white border border-zinc-200 rounded-2xl p-6 space-y-4 text-xs">
        <div className="flex items-center justify-between gap-3">
          <div className="flex items-center gap-2">
            <ClipboardList className="w-4 h-4 text-zinc-700" />
            <div>
              <h3 className="font-semibold text-zinc-900 text-sm">Coleta de dados</h3>
              <p className="text-[11px] text-zinc-500">
                Dados extraídos da transcrição (ex.: CPF, motivo do contato). Dado não mencionado
                fica vazio.
              </p>
            </div>
          </div>
          <Button
            size="sm"
            type="button"
            variant="secondary"
            disabled={items.length >= 50}
            onClick={() =>
              patch({
                data_collection: [...items, { identifier: '', type: 'string', description: '' }],
              })
            }
          >
            <Plus className="w-3.5 h-3.5" /> Adicionar dado
          </Button>
        </div>

        {items.length === 0 && <p className="text-zinc-400 py-2">Nenhum dado configurado.</p>}

        {items.map((it, idx) => {
          const isDup = duplicatedIds.has(it.identifier.trim().toLowerCase())
          return (
            <div key={idx} className="p-4 bg-zinc-50/70 border border-zinc-200/80 rounded-2xl space-y-3">
              <div className="flex items-start gap-3">
                <div className="flex-1">
                  <label className="block font-semibold text-zinc-800 mb-1">Identificador</label>
                  <input
                    type="text"
                    value={it.identifier}
                    maxLength={80}
                    placeholder="ex: cpf"
                    onChange={(e) => updateItem(idx, { identifier: e.target.value })}
                    className={`${inputCls.replace('bg-zinc-50', 'bg-white')} font-mono ${
                      isDup ? 'border-red-300' : ''
                    }`}
                  />
                  {isDup && (
                    <span className="text-[11px] text-red-600 mt-1 block">
                      Identificador repetido.
                    </span>
                  )}
                </div>
                <div className="w-44">
                  <label className="block font-semibold text-zinc-800 mb-1">Tipo</label>
                  <select
                    value={it.type || 'string'}
                    onChange={(e) => {
                      const type = e.target.value as DataCollectionItem['type']
                      updateItem(idx, { type, ...(type !== 'string' ? { enum: [] } : {}) })
                    }}
                    className={inputCls.replace('bg-zinc-50', 'bg-white')}
                  >
                    {DATA_TYPES.map((t) => (
                      <option key={t.id} value={t.id}>
                        {t.label}
                      </option>
                    ))}
                  </select>
                </div>
                <button
                  type="button"
                  title="Remover dado"
                  aria-label="Remover dado"
                  onClick={() => patch({ data_collection: items.filter((_, i) => i !== idx) })}
                  className="mt-6 p-2 rounded-lg text-zinc-400 hover:text-red-600 hover:bg-red-50 transition-colors cursor-pointer"
                >
                  <Trash2 className="w-4 h-4" />
                </button>
              </div>
              <div>
                <label className="block font-semibold text-zinc-800 mb-1">
                  Descrição (o que extrair e em que formato)
                </label>
                <textarea
                  value={it.description}
                  rows={2}
                  maxLength={4000}
                  placeholder="ex: CPF informado pelo cliente, apenas os números. Exemplo: 12345678901"
                  onChange={(e) => updateItem(idx, { description: e.target.value })}
                  className={`${inputCls.replace('bg-zinc-50', 'bg-white')} resize-y leading-relaxed`}
                />
              </div>
              {(it.type || 'string') === 'string' && (
                <div>
                  <label className="block font-semibold text-zinc-800 mb-1">
                    Valores permitidos{' '}
                    <span className="font-normal text-zinc-500">(opcional, um por linha)</span>
                  </label>
                  <textarea
                    value={(it.enum || []).join('\n')}
                    rows={Math.min(6, Math.max(2, (it.enum || []).length + 1))}
                    placeholder={'Retido\nSolicitação de cancelamento'}
                    onChange={(e) => updateItem(idx, { enum: e.target.value.split('\n') })}
                    className={`${inputCls.replace('bg-zinc-50', 'bg-white')} resize-y leading-relaxed`}
                  />
                </div>
              )}
            </div>
          )
        })}
      </section>

      {/* Webhook pós-chamada */}
      <section className="bg-white border border-zinc-200 rounded-2xl p-6 space-y-4 text-xs">
        <div className="flex items-center gap-2">
          <Webhook className="w-4 h-4 text-zinc-700" />
          <div>
            <h3 className="font-semibold text-zinc-900 text-sm">Webhook pós-chamada</h3>
            <p className="text-[11px] text-zinc-500">
              POST enviado ao fim de cada conversa (inclusive conversas de teste, marcadas com{' '}
              <code className="font-mono">is_test</code>) com transcrição, análise e variáveis, em
              formato baseado no <code className="font-mono">post_call_transcription</code> da
              ElevenLabs.
            </p>
          </div>
        </div>
        <div className="grid grid-cols-1 sm:grid-cols-3 gap-4">
          <div className="sm:col-span-2">
            <label className="block font-semibold text-zinc-800 mb-1">URL do webhook (POST)</label>
            <input
              type="url"
              value={cfg.webhook_url || ''}
              placeholder="https://seu-n8n.com/webhook/pos-chamada"
              onChange={(e) => patch({ webhook_url: e.target.value })}
              className={`${inputCls} font-mono`}
            />
          </div>
          <div>
            <label className="block font-semibold text-zinc-800 mb-1">
              Segredo HMAC <span className="font-normal text-zinc-500">(opcional)</span>
            </label>
            <input
              type="password"
              autoComplete="new-password"
              value={cfg.webhook_secret || ''}
              placeholder="segredo de assinatura"
              onChange={(e) => patch({ webhook_secret: e.target.value })}
              className={`${inputCls} font-mono`}
            />
          </div>
        </div>
        <p className="text-[11px] text-zinc-500 leading-relaxed">
          Com segredo definido, cada envio leva o cabeçalho{' '}
          <code className="font-mono">ElevenLabs-Signature: t=&lt;unix&gt;,v0=&lt;hmac&gt;</code>, em
          que o HMAC-SHA256 é calculado sobre{' '}
          <code className="font-mono">&lt;unix&gt;.&lt;corpo&gt;</code>. O envio é repetido até 3
          vezes se o destino não responder com sucesso.
        </p>
      </section>
    </div>
  )
}
