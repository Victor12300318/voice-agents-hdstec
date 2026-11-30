import { useEffect, useState } from 'react'
import Modal from './Modal'
import Button from './Button'
import { api, type AuthConnection, type WorkspaceSecret } from '../api'

const inputCls =
  'w-full px-3 py-2 bg-white border border-zinc-200 rounded-lg text-sm text-zinc-900 focus:outline-none focus:ring-1 focus:ring-zinc-900'
const labelCls = 'block text-xs font-medium text-zinc-700 mb-1'

export const AUTH_KIND_LABEL: Record<AuthConnection['kind'], string> = {
  bearer: 'Bearer token',
  basic: 'Basic (usuário e senha)',
  api_key: 'Chave em cabeçalho',
}

/** Cria um segredo ou troca o valor de um existente. O valor guardado nunca é exibido. */
export function SecretDialog({
  open,
  editing,
  onClose,
  onSaved,
}: {
  open: boolean
  editing?: WorkspaceSecret | null
  onClose: () => void
  onSaved: (s: WorkspaceSecret) => void
}) {
  const [name, setName] = useState('')
  const [value, setValue] = useState('')
  const [saving, setSaving] = useState(false)
  const [error, setError] = useState('')

  useEffect(() => {
    if (!open) return
    setName(editing?.name || '')
    setValue('')
    setError('')
  }, [open, editing])

  const save = async (e: React.FormEvent) => {
    e.preventDefault()
    e.stopPropagation()
    setSaving(true)
    setError('')
    try {
      const saved = editing
        ? await api<WorkspaceSecret>(`/api/secrets/${editing.id}`, { method: 'PUT', body: JSON.stringify({ value }) })
        : await api<WorkspaceSecret>('/api/secrets', { method: 'POST', body: JSON.stringify({ name: name.trim(), value }) })
      onSaved(saved)
      onClose()
    } catch (err) {
      setError((err as Error).message || 'Não foi possível salvar o segredo.')
    } finally {
      setSaving(false)
    }
  }

  return (
    <Modal open={open} onClose={onClose}>
      <form onSubmit={save} className="p-6 space-y-4">
        <h3 className="font-semibold text-zinc-900">{editing ? `Trocar o valor de ${editing.name}` : 'Novo segredo'}</h3>
        {!editing && (
          <div>
            <label htmlFor="secret-name" className={labelCls}>
              Nome
            </label>
            <input
              id="secret-name"
              required
              maxLength={64}
              pattern="[A-Za-z_][A-Za-z0-9_.\-]*"
              value={name}
              onChange={(e) => setName(e.target.value)}
              placeholder="Ex.: CHAVE_CRM"
              className={`${inputCls} font-mono`}
            />
            <p className="text-xs text-zinc-500 mt-1">Letras, números, _ . e -, começando por letra. Não muda depois.</p>
          </div>
        )}
        <div>
          <label htmlFor="secret-value" className={labelCls}>
            {editing ? 'Novo valor' : 'Valor'}
          </label>
          <input
            id="secret-value"
            type="password"
            required
            autoComplete="new-password"
            value={value}
            onChange={(e) => setValue(e.target.value)}
            className={`${inputCls} font-mono`}
          />
          <p className="text-xs text-zinc-500 mt-1">Depois de salvo, o valor não é mais exibido.</p>
        </div>
        {error && <p className="text-sm text-red-700">{error}</p>}
        <div className="flex justify-end gap-2 pt-1">
          <Button type="button" variant="secondary" onClick={onClose}>
            Cancelar
          </Button>
          <Button type="submit" disabled={saving}>
            {saving ? 'Salvando…' : 'Salvar'}
          </Button>
        </div>
      </form>
    </Modal>
  )
}

/** Cria ou edita uma conexão de autenticação. Na edição, o segredo em branco mantém o guardado. */
export function AuthConnectionDialog({
  open,
  editing,
  onClose,
  onSaved,
}: {
  open: boolean
  editing?: AuthConnection | null
  onClose: () => void
  onSaved: (c: AuthConnection) => void
}) {
  const [name, setName] = useState('')
  const [kind, setKind] = useState<AuthConnection['kind']>('bearer')
  const [headerName, setHeaderName] = useState('X-API-Key')
  const [username, setUsername] = useState('')
  const [secret, setSecret] = useState('')
  const [saving, setSaving] = useState(false)
  const [error, setError] = useState('')

  useEffect(() => {
    if (!open) return
    setName(editing?.name || '')
    setKind(editing?.kind || 'bearer')
    setHeaderName(editing?.header_name || 'X-API-Key')
    setUsername(editing?.username || '')
    setSecret('')
    setError('')
  }, [open, editing])

  const save = async (e: React.FormEvent) => {
    e.preventDefault()
    e.stopPropagation()
    setSaving(true)
    setError('')
    try {
      const body = JSON.stringify({ name: name.trim(), kind, header_name: headerName.trim(), username, secret })
      const saved = editing
        ? await api<AuthConnection>(`/api/auth-connections/${editing.id}`, { method: 'PUT', body })
        : await api<AuthConnection>('/api/auth-connections', { method: 'POST', body })
      onSaved(saved)
      onClose()
    } catch (err) {
      setError((err as Error).message || 'Não foi possível salvar a conexão.')
    } finally {
      setSaving(false)
    }
  }

  const secretLabel = kind === 'basic' ? 'Senha' : kind === 'bearer' ? 'Token' : 'Chave'
  // Trocar o tipo de uma conexão existente exige informar o segredo de novo.
  const secretRequired = !editing || kind !== editing.kind

  return (
    <Modal open={open} onClose={onClose}>
      <form onSubmit={save} className="p-6 space-y-4">
        <h3 className="font-semibold text-zinc-900">{editing ? 'Editar conexão' : 'Nova conexão de autenticação'}</h3>
        <div>
          <label htmlFor="conn-name" className={labelCls}>
            Nome
          </label>
          <input
            id="conn-name"
            required
            maxLength={64}
            value={name}
            onChange={(e) => setName(e.target.value)}
            placeholder="Ex.: CRM produção"
            className={inputCls}
          />
        </div>
        <div>
          <label htmlFor="conn-kind" className={labelCls}>
            Tipo
          </label>
          <select
            id="conn-kind"
            value={kind}
            onChange={(e) => setKind(e.target.value as AuthConnection['kind'])}
            className={inputCls}
          >
            <option value="bearer">Bearer token — Authorization: Bearer …</option>
            <option value="basic">Basic — Authorization: Basic (usuário e senha)</option>
            <option value="api_key">Chave em um cabeçalho — ex.: X-API-Key</option>
          </select>
        </div>
        {kind === 'api_key' && (
          <div>
            <label htmlFor="conn-header" className={labelCls}>
              Nome do cabeçalho
            </label>
            <input
              id="conn-header"
              required
              value={headerName}
              onChange={(e) => setHeaderName(e.target.value)}
              className={`${inputCls} font-mono`}
            />
          </div>
        )}
        {kind === 'basic' && (
          <div>
            <label htmlFor="conn-user" className={labelCls}>
              Usuário
            </label>
            <input
              id="conn-user"
              required
              autoComplete="off"
              value={username}
              onChange={(e) => setUsername(e.target.value)}
              className={inputCls}
            />
          </div>
        )}
        <div>
          <label htmlFor="conn-secret" className={labelCls}>
            {secretLabel}
          </label>
          <input
            id="conn-secret"
            type="password"
            required={secretRequired}
            autoComplete="new-password"
            value={secret}
            onChange={(e) => setSecret(e.target.value)}
            placeholder={secretRequired ? '' : 'Em branco mantém o valor guardado'}
            className={`${inputCls} font-mono`}
          />
          <p className="text-xs text-zinc-500 mt-1">Depois de salvo, o valor não é mais exibido.</p>
        </div>
        {error && <p className="text-sm text-red-700">{error}</p>}
        <div className="flex justify-end gap-2 pt-1">
          <Button type="button" variant="secondary" onClick={onClose}>
            Cancelar
          </Button>
          <Button type="submit" disabled={saving}>
            {saving ? 'Salvando…' : 'Salvar'}
          </Button>
        </div>
      </form>
    </Modal>
  )
}
