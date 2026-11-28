import { useEffect, useState } from 'react'
import { KeyRound, Plus, Copy, Check, X } from 'lucide-react'
import Modal from '../components/Modal'
import Button from '../components/Button'
import { api } from '../api'

type ApiToken = {
  id: string
  name: string
  token_prefix: string
  scope: 'read' | 'read_write'
  last_used_at: string | null
  expires_at: string | null
  revoked_at: string | null
  created_at: string
}

const fmt = (iso: string | null) =>
  iso ? new Date(iso).toLocaleString('pt-BR', { dateStyle: 'short', timeStyle: 'short' }) : '—'

const statusOf = (t: ApiToken) => {
  if (t.revoked_at) return 'Revogado'
  if (t.expires_at && new Date(t.expires_at) < new Date()) return 'Expirado'
  return 'Ativo'
}

function CopyBlock({ label, text }: { label: string; text: string }) {
  const [copied, setCopied] = useState(false)
  const copy = async () => {
    await navigator.clipboard.writeText(text)
    setCopied(true)
    setTimeout(() => setCopied(false), 2000)
  }
  return (
    <div>
      <div className="flex items-center justify-between mb-1">
        <span className="text-xs font-medium text-zinc-600">{label}</span>
        <button
          type="button"
          onClick={copy}
          className="inline-flex items-center gap-1 text-xs text-zinc-600 hover:text-zinc-900"
        >
          {copied ? <Check className="w-3.5 h-3.5" /> : <Copy className="w-3.5 h-3.5" />}
          {copied ? 'Copiado' : 'Copiar'}
        </button>
      </div>
      <pre className="bg-zinc-50 border border-zinc-200 rounded-lg p-3 text-xs font-mono text-zinc-800 whitespace-pre-wrap break-all">
        {text}
      </pre>
    </div>
  )
}

export default function ApiTokensPage() {
  const [tokens, setTokens] = useState<ApiToken[]>([])
  const [loading, setLoading] = useState(true)
  const [error, setError] = useState<string | null>(null)
  const [isCreateOpen, setIsCreateOpen] = useState(false)
  const [name, setName] = useState('')
  const [scope, setScope] = useState<'read' | 'read_write'>('read_write')
  const [expiresInDays, setExpiresInDays] = useState(90)
  const [saving, setSaving] = useState(false)
  const [created, setCreated] = useState<string | null>(null)
  const [toRevoke, setToRevoke] = useState<ApiToken | null>(null)

  const origin = window.location.origin
  const mcpUrl = `${origin}/api/mcp`

  const load = () =>
    api<ApiToken[]>('/api/tokens')
      .then((list) => setTokens(list || []))
      .catch((e) => setError(e.message || 'Não foi possível carregar os tokens.'))
      .finally(() => setLoading(false))

  useEffect(() => {
    load()
  }, [])

  const create = async (e: React.FormEvent) => {
    e.preventDefault()
    setSaving(true)
    setError(null)
    try {
      const res = await api<{ token: string }>('/api/tokens', {
        method: 'POST',
        body: JSON.stringify({ name, scope, expires_in_days: expiresInDays }),
      })
      setCreated(res.token)
      setIsCreateOpen(false)
      setName('')
      load()
    } catch (err) {
      setError((err as Error).message || 'Não foi possível criar o token.')
    } finally {
      setSaving(false)
    }
  }

  const revoke = async () => {
    if (!toRevoke) return
    try {
      await api(`/api/tokens/${toRevoke.id}`, { method: 'DELETE' })
      setToRevoke(null)
      load()
    } catch (err) {
      setError((err as Error).message || 'Não foi possível revogar o token.')
    }
  }

  const tokenForExamples = created ?? 'SEU_TOKEN'

  return (
    <div className="max-w-4xl mx-auto space-y-6">
      <div className="flex flex-col sm:flex-row sm:items-center sm:justify-between gap-4 border-b border-zinc-200/80 pb-5">
        <div>
          <h1 className="text-2xl font-semibold tracking-tight text-zinc-900 flex items-center gap-2">
            <KeyRound className="w-6 h-6 text-zinc-700" />
            Tokens de API
          </h1>
          <p className="text-sm text-zinc-500 mt-1">
            Dão acesso à API e ao servidor MCP desta organização, sem login no painel.
          </p>
        </div>
        <Button onClick={() => setIsCreateOpen(true)} className="shadow-sm">
          <Plus className="w-4 h-4" />
          Criar token
        </Button>
      </div>

      {error && (
        <div className="bg-red-50 border border-red-200 text-red-800 text-sm rounded-lg px-4 py-3">{error}</div>
      )}

      {created && (
        <div className="bg-white border border-zinc-300 rounded-xl p-5 space-y-4">
          <div className="flex items-start justify-between gap-4">
            <div>
              <h2 className="text-base font-semibold text-zinc-900">Copie o token agora</h2>
              <p className="text-sm text-zinc-600 mt-0.5">
                Ele não será mostrado de novo. Se perder, revogue e crie outro.
              </p>
            </div>
            <button
              onClick={() => setCreated(null)}
              className="text-zinc-400 hover:text-zinc-700"
              aria-label="Fechar"
            >
              <X className="w-5 h-5" />
            </button>
          </div>
          <CopyBlock label="Token" text={created} />
        </div>
      )}

      <div className="bg-white border border-zinc-200/80 rounded-xl overflow-hidden shadow-xs">
        <table className="w-full text-left text-sm">
          <thead className="bg-zinc-50/50 border-b border-zinc-200 text-xs font-semibold text-zinc-600">
            <tr>
              <th className="px-5 py-3">Nome</th>
              <th className="px-5 py-3">Token</th>
              <th className="px-5 py-3">Permissão</th>
              <th className="px-5 py-3">Último uso</th>
              <th className="px-5 py-3">Expira em</th>
              <th className="px-5 py-3">Situação</th>
              <th className="px-5 py-3" />
            </tr>
          </thead>
          <tbody className="divide-y divide-zinc-200">
            {tokens.map((t) => {
              const status = statusOf(t)
              return (
                <tr key={t.id} className={status === 'Ativo' ? '' : 'text-zinc-400'}>
                  <td className="px-5 py-3.5 font-medium text-zinc-900">{t.name}</td>
                  <td className="px-5 py-3.5 font-mono text-xs">{t.token_prefix}…</td>
                  <td className="px-5 py-3.5 text-xs">
                    {t.scope === 'read' ? 'Somente leitura' : 'Leitura e escrita'}
                  </td>
                  <td className="px-5 py-3.5 text-xs">{fmt(t.last_used_at)}</td>
                  <td className="px-5 py-3.5 text-xs">{t.expires_at ? fmt(t.expires_at) : 'Nunca'}</td>
                  <td className="px-5 py-3.5 text-xs">{status}</td>
                  <td className="px-5 py-3.5 text-right">
                    {status === 'Ativo' && (
                      <Button variant="ghost" size="sm" onClick={() => setToRevoke(t)}>
                        Revogar
                      </Button>
                    )}
                  </td>
                </tr>
              )
            })}
            {!loading && tokens.length === 0 && (
              <tr>
                <td colSpan={7} className="px-5 py-10 text-center text-sm text-zinc-500">
                  Nenhum token ainda. Crie um para usar a API ou conectar o MCP.
                </td>
              </tr>
            )}
          </tbody>
        </table>
      </div>

      <div className="bg-white border border-zinc-200/80 rounded-xl p-5 space-y-4">
        <div>
          <h2 className="text-base font-semibold text-zinc-900">Como usar</h2>
          <p className="text-sm text-zinc-600 mt-0.5">
            O servidor MCP tem duas ferramentas: uma procura a rota da API e a outra chama a rota, devolvendo só os
            campos pedidos.
          </p>
        </div>
        <CopyBlock
          label="Conectar o Claude Code ao MCP"
          text={`claude mcp add --transport http --scope user inexx-agents ${mcpUrl} --header "Authorization: Bearer ${tokenForExamples}"`}
        />
        <CopyBlock
          label="Chamar a API diretamente"
          text={`curl ${origin}/api/agents -H "Authorization: Bearer ${tokenForExamples}"`}
        />
      </div>

      <Modal open={isCreateOpen} onClose={() => setIsCreateOpen(false)}>
        <div className="p-6">
          <div className="flex items-center justify-between mb-4">
            <h3 className="font-semibold text-zinc-900">Criar token</h3>
            <button onClick={() => setIsCreateOpen(false)} className="text-zinc-400 hover:text-zinc-700" aria-label="Fechar">
              <X className="w-5 h-5" />
            </button>
          </div>
          <form onSubmit={create} className="space-y-4">
            <div>
              <label htmlFor="token-name" className="block text-xs font-medium text-zinc-700 mb-1">
                Nome
              </label>
              <input
                id="token-name"
                required
                maxLength={80}
                value={name}
                onChange={(e) => setName(e.target.value)}
                placeholder="Ex.: Claude Code no meu computador"
                className="w-full px-3 py-2 bg-white border border-zinc-200 rounded-lg text-sm text-zinc-900 focus:outline-none focus:ring-1 focus:ring-zinc-900"
              />
            </div>
            <div>
              <label htmlFor="token-scope" className="block text-xs font-medium text-zinc-700 mb-1">
                Permissão
              </label>
              <select
                id="token-scope"
                value={scope}
                onChange={(e) => setScope(e.target.value as 'read' | 'read_write')}
                className="w-full px-3 py-2 bg-white border border-zinc-200 rounded-lg text-sm text-zinc-900 focus:outline-none focus:ring-1 focus:ring-zinc-900"
              >
                <option value="read_write">Leitura e escrita (cria, edita e publica)</option>
                <option value="read">Somente leitura</option>
              </select>
            </div>
            <div>
              <label htmlFor="token-expiry" className="block text-xs font-medium text-zinc-700 mb-1">
                Validade
              </label>
              <select
                id="token-expiry"
                value={expiresInDays}
                onChange={(e) => setExpiresInDays(Number(e.target.value))}
                className="w-full px-3 py-2 bg-white border border-zinc-200 rounded-lg text-sm text-zinc-900 focus:outline-none focus:ring-1 focus:ring-zinc-900"
              >
                <option value={30}>30 dias</option>
                <option value={90}>90 dias</option>
                <option value={365}>1 ano</option>
                <option value={0}>Sem validade</option>
              </select>
            </div>
            <div className="flex justify-end gap-2 pt-2">
              <Button type="button" variant="secondary" onClick={() => setIsCreateOpen(false)}>
                Cancelar
              </Button>
              <Button type="submit" disabled={saving}>
                {saving ? 'Criando…' : 'Criar token'}
              </Button>
            </div>
          </form>
        </div>
      </Modal>

      <Modal open={toRevoke !== null} onClose={() => setToRevoke(null)}>
        <div className="p-6 space-y-4">
          <h3 className="font-semibold text-zinc-900">Revogar “{toRevoke?.name}”?</h3>
          <p className="text-sm text-zinc-600">
            Tudo o que usa este token para de funcionar na hora. Não dá para desfazer.
          </p>
          <div className="flex justify-end gap-2">
            <Button variant="secondary" onClick={() => setToRevoke(null)}>
              Cancelar
            </Button>
            <Button variant="danger" onClick={revoke}>
              Revogar token
            </Button>
          </div>
        </div>
      </Modal>
    </div>
  )
}
