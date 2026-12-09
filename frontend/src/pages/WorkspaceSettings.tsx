import { useEffect, useState, type FormEvent } from 'react'
import { Check, Copy, Users, UserPlus, X } from 'lucide-react'
import Modal from '../components/Modal'
import Button from '../components/Button'
import { api, type Me, type WorkspaceInvite, type WorkspaceMember, type WorkspaceRole } from '../api'

const inputClass =
  'w-full px-3 py-2 bg-white border border-zinc-200 rounded-lg text-sm text-zinc-900 focus:outline-none focus:ring-1 focus:ring-zinc-900'

const fmtDate = (iso: string) => new Date(iso).toLocaleDateString('pt-BR', { dateStyle: 'medium' })

const roleLabel = (role: string) => (role === 'admin' ? 'Administrador' : 'Membro')

/** Link que o administrador copia e envia: o valor fica depois do #, que o navegador não manda ao servidor. */
type SharedLink = { kind: 'invite' | 'password'; email: string; url: string; expiresAt?: string }

function LinkPanel({ link, onClose }: { link: SharedLink; onClose: () => void }) {
  const [copied, setCopied] = useState(false)
  const copy = async () => {
    await navigator.clipboard.writeText(link.url)
    setCopied(true)
    setTimeout(() => setCopied(false), 2000)
  }
  return (
    <div className="bg-white border border-zinc-300 rounded-xl p-5 space-y-3">
      <div className="flex items-start justify-between gap-4">
        <div>
          <h2 className="text-base font-semibold text-zinc-900">
            {link.kind === 'invite' ? 'Envie este link de convite' : 'Envie este link de senha'}
          </h2>
          <p className="text-sm text-zinc-600 mt-0.5">
            {link.kind === 'invite'
              ? `O painel não envia e-mail. Copie o link e mande para ${link.email}: com ele a pessoa cria a senha e entra neste workspace.`
              : `Copie o link e mande para ${link.email}: com ele a pessoa define uma senha nova. As sessões abertas dela são encerradas quando a senha mudar.`}{' '}
            Ele só aparece agora, vale uma vez
            {link.expiresAt ? ` e expira em ${fmtDate(link.expiresAt)}` : ''}.
          </p>
        </div>
        <button onClick={onClose} className="text-zinc-400 hover:text-zinc-700" aria-label="Fechar">
          <X className="w-5 h-5" />
        </button>
      </div>
      <div className="flex items-stretch gap-2">
        <pre className="flex-1 bg-zinc-50 border border-zinc-200 rounded-lg p-3 text-xs font-mono text-zinc-800 whitespace-pre-wrap break-all">
          {link.url}
        </pre>
        <Button variant="secondary" onClick={copy} className="flex-shrink-0">
          {copied ? <Check className="w-4 h-4" /> : <Copy className="w-4 h-4" />}
          {copied ? 'Copiado' : 'Copiar'}
        </Button>
      </div>
    </div>
  )
}

export default function WorkspaceSettings({ me, onChanged }: { me: Me; onChanged: () => void }) {
  const isAdmin = me.role === 'admin'
  const [members, setMembers] = useState<WorkspaceMember[]>([])
  const [invites, setInvites] = useState<WorkspaceInvite[]>([])
  const [loading, setLoading] = useState(true)
  const [error, setError] = useState<string | null>(null)
  const [notice, setNotice] = useState<string | null>(null)
  const [link, setLink] = useState<SharedLink | null>(null)

  const [wsName, setWsName] = useState(me.organization.name)
  const [savingName, setSavingName] = useState(false)

  const [inviteOpen, setInviteOpen] = useState(false)
  const [email, setEmail] = useState('')
  const [role, setRole] = useState<WorkspaceRole>('member')
  const [inviting, setInviting] = useState(false)
  const [inviteError, setInviteError] = useState('')

  const [toRemove, setToRemove] = useState<WorkspaceMember | null>(null)
  const [busyId, setBusyId] = useState<string | null>(null)

  const load = () =>
    api<{ members: WorkspaceMember[]; invites: WorkspaceInvite[] }>('/api/workspace/members')
      .then((res) => {
        setMembers(res.members || [])
        setInvites(res.invites || [])
      })
      .catch((e) => setError((e as Error).message || 'Não foi possível carregar os membros.'))
      .finally(() => setLoading(false))

  useEffect(() => {
    load()
  }, [])

  // Roda a ação de uma linha da tabela, mostrando o erro do servidor se houver.
  const act = async (id: string, fn: () => Promise<void>) => {
    setBusyId(id)
    setError(null)
    setNotice(null)
    try {
      await fn()
    } catch (e) {
      setError((e as Error).message)
    } finally {
      setBusyId(null)
    }
  }

  const rename = async (e: FormEvent) => {
    e.preventDefault()
    setSavingName(true)
    setError(null)
    setNotice(null)
    try {
      await api('/api/workspace', { method: 'PUT', body: JSON.stringify({ name: wsName }) })
      setNotice('Nome do workspace salvo.')
      onChanged()
    } catch (err) {
      setError((err as Error).message)
    } finally {
      setSavingName(false)
    }
  }

  const sendInvite = async (targetEmail: string, targetRole: WorkspaceRole) => {
    const res = await api<{ invite: WorkspaceInvite; link_token: string }>('/api/workspace/invites', {
      method: 'POST',
      body: JSON.stringify({ email: targetEmail, role: targetRole }),
    })
    setLink({
      kind: 'invite',
      email: res.invite.email,
      url: `${window.location.origin}/convite#${res.link_token}`,
      expiresAt: res.invite.expires_at,
    })
    await load()
  }

  const submitInvite = async (e: FormEvent) => {
    e.preventDefault()
    setInviting(true)
    setInviteError('')
    try {
      await sendInvite(email, role)
      setInviteOpen(false)
      setEmail('')
      setRole('member')
    } catch (err) {
      setInviteError((err as Error).message)
    } finally {
      setInviting(false)
    }
  }

  const changeRole = (m: WorkspaceMember, next: WorkspaceRole) =>
    act(m.user_id, async () => {
      await api(`/api/workspace/members/${m.user_id}`, { method: 'PUT', body: JSON.stringify({ role: next }) })
      await load()
      if (m.user_id === me.user_id) onChanged()
    })

  const toggleCreate = (m: WorkspaceMember) =>
    act(m.user_id, async () => {
      await api(`/api/workspace/members/${m.user_id}`, {
        method: 'PUT',
        body: JSON.stringify({ can_create_workspaces: !m.can_create_workspaces }),
      })
      await load()
    })

  const passwordLink = (m: WorkspaceMember) =>
    act(m.user_id, async () => {
      const res = await api<{ link_token: string; expires_at: string }>(
        `/api/workspace/members/${m.user_id}/password-link`,
        { method: 'POST' },
      )
      setLink({
        kind: 'password',
        email: m.email,
        url: `${window.location.origin}/senha#${res.link_token}`,
        expiresAt: res.expires_at,
      })
    })

  const remove = async () => {
    if (!toRemove) return
    const m = toRemove
    setToRemove(null)
    await act(m.user_id, async () => {
      const res = await api<{ tokens_revoked: number }>(`/api/workspace/members/${m.user_id}`, { method: 'DELETE' })
      setNotice(
        res.tokens_revoked > 0
          ? `${m.email} foi removido. ${res.tokens_revoked} token(s) de API criado(s) por essa pessoa foram revogados.`
          : `${m.email} foi removido.`,
      )
      await load()
    })
  }

  const revokeInvite = (inv: WorkspaceInvite) =>
    act(inv.id, async () => {
      await api(`/api/workspace/invites/${inv.id}`, { method: 'DELETE' })
      await load()
    })

  const admins = members.filter((m) => m.role === 'admin').length

  return (
    <div className="max-w-4xl mx-auto space-y-6">
      <div className="flex flex-col sm:flex-row sm:items-center sm:justify-between gap-4 border-b border-zinc-200/80 pb-5">
        <div>
          <h1 className="text-2xl font-semibold tracking-tight text-zinc-900 flex items-center gap-2">
            <Users className="w-6 h-6 text-zinc-700" />
            {me.organization.name}
          </h1>
          <p className="text-sm text-zinc-500 mt-1">
            Quem participa deste workspace vê e edita os agentes, ferramentas, bases, números e conversas dele.
            {!isAdmin && ' Só administradores convidam pessoas e mudam as configurações.'}
          </p>
        </div>
        {isAdmin && (
          <Button
            onClick={() => {
              setInviteError('')
              setInviteOpen(true)
            }}
            className="shadow-sm"
          >
            <UserPlus className="w-4 h-4" />
            Convidar pessoa
          </Button>
        )}
      </div>

      {error && <div className="bg-red-50 border border-red-200 text-red-800 text-sm rounded-lg px-4 py-3">{error}</div>}
      {notice && (
        <div className="bg-emerald-50 border border-emerald-200 text-emerald-900 text-sm rounded-lg px-4 py-3">{notice}</div>
      )}
      {link && <LinkPanel link={link} onClose={() => setLink(null)} />}

      {isAdmin && (
        <form onSubmit={rename} className="bg-white border border-zinc-200/80 rounded-xl p-5 flex flex-col sm:flex-row sm:items-end gap-3">
          <div className="flex-1">
            <label htmlFor="ws-name" className="block text-xs font-medium text-zinc-700 mb-1">
              Nome do workspace
            </label>
            <input
              id="ws-name"
              required
              maxLength={80}
              value={wsName}
              onChange={(e) => setWsName(e.target.value)}
              className={inputClass}
            />
          </div>
          <Button type="submit" variant="secondary" disabled={savingName || wsName.trim() === me.organization.name}>
            {savingName ? 'Salvando…' : 'Salvar nome'}
          </Button>
        </form>
      )}

      <div>
        <h2 className="text-sm font-semibold text-zinc-900 mb-2">Membros ({members.length})</h2>
        <div className="bg-white border border-zinc-200/80 rounded-xl overflow-x-auto shadow-xs">
          <table className="w-full text-left text-sm">
            <thead className="bg-zinc-50/50 border-b border-zinc-200 text-xs font-semibold text-zinc-600">
              <tr>
                <th className="px-5 py-3">Pessoa</th>
                <th className="px-5 py-3">Papel</th>
                {isAdmin && me.can_create_workspaces && <th className="px-5 py-3">Cria workspaces</th>}
                <th className="px-5 py-3">Desde</th>
                {isAdmin && <th className="px-5 py-3" />}
              </tr>
            </thead>
            <tbody className="divide-y divide-zinc-200">
              {members.map((m) => {
                const self = m.user_id === me.user_id
                const lastAdmin = m.role === 'admin' && admins === 1
                return (
                  <tr key={m.user_id}>
                    <td className="px-5 py-3.5">
                      <div className="font-medium text-zinc-900">
                        {m.name || m.email}
                        {self && <span className="ml-1.5 text-xs font-normal text-zinc-500">(você)</span>}
                      </div>
                      {m.name && <div className="text-xs text-zinc-500">{m.email}</div>}
                    </td>
                    <td className="px-5 py-3.5 text-xs">
                      {isAdmin ? (
                        <select
                          aria-label={`Papel de ${m.email}`}
                          value={m.role}
                          disabled={busyId === m.user_id || lastAdmin}
                          title={lastAdmin ? 'O workspace precisa de pelo menos um administrador' : undefined}
                          onChange={(e) => changeRole(m, e.target.value as WorkspaceRole)}
                          className="px-2 py-1 bg-white border border-zinc-200 rounded-lg text-xs text-zinc-900 disabled:opacity-60"
                        >
                          <option value="admin">Administrador</option>
                          <option value="member">Membro</option>
                        </select>
                      ) : (
                        roleLabel(m.role)
                      )}
                    </td>
                    {isAdmin && me.can_create_workspaces && (
                      <td className="px-5 py-3.5 text-xs">
                        <label className="inline-flex items-center gap-1.5">
                          <input
                            type="checkbox"
                            checked={m.can_create_workspaces}
                            disabled={self || busyId === m.user_id}
                            onChange={() => toggleCreate(m)}
                            aria-label={`${m.email} pode criar workspaces`}
                          />
                          {m.can_create_workspaces ? 'Sim' : 'Não'}
                        </label>
                      </td>
                    )}
                    <td className="px-5 py-3.5 text-xs text-zinc-600">{fmtDate(m.joined_at)}</td>
                    {isAdmin && (
                      <td className="px-5 py-3.5 text-right whitespace-nowrap">
                        {!self && m.can_reset_password && (
                          <Button variant="ghost" size="sm" disabled={busyId === m.user_id} onClick={() => passwordLink(m)}>
                            Link de senha
                          </Button>
                        )}
                        {!self && (
                          <Button variant="ghost" size="sm" disabled={busyId === m.user_id} onClick={() => setToRemove(m)}>
                            Remover
                          </Button>
                        )}
                      </td>
                    )}
                  </tr>
                )
              })}
              {!loading && members.length === 0 && (
                <tr>
                  <td colSpan={5} className="px-5 py-10 text-center text-sm text-zinc-500">
                    Nenhum membro para mostrar.
                  </td>
                </tr>
              )}
            </tbody>
          </table>
        </div>
        {isAdmin && (
          <p className="text-xs text-zinc-500 mt-2">
            Administradores convidam e removem pessoas e cuidam de tokens de API, segredos e observabilidade. Membros
            trabalham nos agentes, ferramentas, bases, números e conversas.
          </p>
        )}
      </div>

      {isAdmin && invites.length > 0 && (
        <div>
          <h2 className="text-sm font-semibold text-zinc-900 mb-2">Convites pendentes ({invites.length})</h2>
          <div className="bg-white border border-zinc-200/80 rounded-xl overflow-x-auto shadow-xs">
            <table className="w-full text-left text-sm">
              <thead className="bg-zinc-50/50 border-b border-zinc-200 text-xs font-semibold text-zinc-600">
                <tr>
                  <th className="px-5 py-3">E-mail</th>
                  <th className="px-5 py-3">Papel</th>
                  <th className="px-5 py-3">Validade</th>
                  <th className="px-5 py-3" />
                </tr>
              </thead>
              <tbody className="divide-y divide-zinc-200">
                {invites.map((inv) => {
                  const expired = new Date(inv.expires_at) < new Date()
                  return (
                    <tr key={inv.id}>
                      <td className="px-5 py-3.5 font-medium text-zinc-900">{inv.email}</td>
                      <td className="px-5 py-3.5 text-xs">{roleLabel(inv.role)}</td>
                      <td className="px-5 py-3.5 text-xs text-zinc-600">
                        {expired ? 'Expirado' : `Até ${fmtDate(inv.expires_at)}`}
                      </td>
                      <td className="px-5 py-3.5 text-right whitespace-nowrap">
                        <Button
                          variant="ghost"
                          size="sm"
                          disabled={busyId === inv.id}
                          title="Gera um link novo; o anterior deixa de valer"
                          onClick={() => act(inv.id, () => sendInvite(inv.email, inv.role))}
                        >
                          Gerar novo link
                        </Button>
                        <Button variant="ghost" size="sm" disabled={busyId === inv.id} onClick={() => revokeInvite(inv)}>
                          Cancelar
                        </Button>
                      </td>
                    </tr>
                  )
                })}
              </tbody>
            </table>
          </div>
        </div>
      )}

      <Modal open={inviteOpen} onClose={() => setInviteOpen(false)}>
        <div className="p-6">
          <div className="flex items-center justify-between mb-4">
            <h3 className="font-semibold text-zinc-900">Convidar pessoa</h3>
            <button onClick={() => setInviteOpen(false)} className="text-zinc-400 hover:text-zinc-700" aria-label="Fechar">
              <X className="w-5 h-5" />
            </button>
          </div>
          <form onSubmit={submitInvite} className="space-y-4">
            <div>
              <label htmlFor="invite-email" className="block text-xs font-medium text-zinc-700 mb-1">
                E-mail
              </label>
              <input
                id="invite-email"
                type="email"
                required
                autoFocus
                value={email}
                onChange={(e) => setEmail(e.target.value)}
                placeholder="pessoa@empresa.com"
                className={inputClass}
              />
            </div>
            <div>
              <label htmlFor="invite-role" className="block text-xs font-medium text-zinc-700 mb-1">
                Papel
              </label>
              <select
                id="invite-role"
                value={role}
                onChange={(e) => setRole(e.target.value as WorkspaceRole)}
                className={inputClass}
              >
                <option value="member">Membro (trabalha nos agentes e conversas)</option>
                <option value="admin">Administrador (também gerencia pessoas, tokens e segredos)</option>
              </select>
            </div>
            <p className="text-xs text-zinc-500">
              Você recebe um link para enviar à pessoa. Ele vale por 7 dias e só pode ser usado uma vez.
            </p>
            {inviteError && <p className="text-xs text-red-600">{inviteError}</p>}
            <div className="flex justify-end gap-2">
              <Button type="button" variant="secondary" onClick={() => setInviteOpen(false)}>
                Cancelar
              </Button>
              <Button type="submit" disabled={inviting}>
                {inviting ? 'Gerando…' : 'Gerar link de convite'}
              </Button>
            </div>
          </form>
        </div>
      </Modal>

      <Modal open={toRemove !== null} onClose={() => setToRemove(null)}>
        <div className="p-6 space-y-4">
          <h3 className="font-semibold text-zinc-900">Remover {toRemove?.email}?</h3>
          <p className="text-sm text-zinc-600">
            A pessoa perde o acesso a este workspace na hora, e os tokens de API que ela criou aqui são revogados. O que
            ela fez (agentes, versões publicadas) continua no workspace.
          </p>
          <div className="flex justify-end gap-2">
            <Button variant="secondary" onClick={() => setToRemove(null)}>
              Cancelar
            </Button>
            <Button variant="danger" onClick={remove}>
              Remover do workspace
            </Button>
          </div>
        </div>
      </Modal>
    </div>
  )
}
