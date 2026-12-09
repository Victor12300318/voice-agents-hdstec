import { useEffect, useState, type FormEvent } from 'react'
import { api } from '../api'
import Button from '../components/Button'
import BrandLogo from '../components/BrandLogo'

const inputClass =
  'w-full px-3 py-2 bg-white border border-zinc-200 rounded-lg text-sm text-zinc-900 focus:outline-none focus:ring-1 focus:ring-zinc-900'
const labelClass = 'block text-xs font-semibold text-zinc-700 uppercase tracking-wider mb-1'

type InviteInfo = { workspace_name: string; email: string; role: string; account_exists: boolean }

/**
 * Página aberta por um link de convite (/convite#valor) ou de senha (/senha#valor). O valor fica
 * depois do #: o navegador não o envia ao servidor na URL, só no corpo das chamadas daqui.
 */
export default function AccessLink({ kind }: { kind: 'invite' | 'password' }) {
  const [token] = useState(() => window.location.hash.replace(/^#/, '').trim())
  const [invite, setInvite] = useState<InviteInfo | null>(null)
  const [email, setEmail] = useState('')
  const [loading, setLoading] = useState(true)
  const [invalid, setInvalid] = useState('')
  const [name, setName] = useState('')
  const [password, setPassword] = useState('')
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)

  useEffect(() => {
    if (!token) {
      setInvalid('Este link está incompleto. Copie o link inteiro que você recebeu.')
      setLoading(false)
      return
    }
    const path = kind === 'invite' ? '/api/invites/lookup' : '/api/password-links/lookup'
    api<InviteInfo & { email: string }>(path, { method: 'POST', body: JSON.stringify({ token }) })
      .then((res) => {
        setEmail(res.email)
        if (kind === 'invite') setInvite(res)
      })
      .catch((e) => setInvalid((e as Error).message))
      .finally(() => setLoading(false))
  }, [kind, token])

  const submit = async (e: FormEvent) => {
    e.preventDefault()
    setBusy(true)
    setError('')
    try {
      if (kind === 'invite') {
        await api('/api/invites/accept', { method: 'POST', body: JSON.stringify({ token, name, password }) })
      } else {
        await api('/api/password-links/use', { method: 'POST', body: JSON.stringify({ token, password }) })
      }
      // Já está logado: abre o painel sem deixar o valor do link no histórico.
      window.location.replace('/agents')
    } catch (err) {
      setError((err as Error).message)
      setBusy(false)
    }
  }

  const existing = kind === 'invite' && invite?.account_exists

  return (
    <div className="min-h-screen flex items-center justify-center bg-[#fafafa] p-4 font-sans antialiased text-zinc-900">
      <form
        onSubmit={submit}
        className="w-full max-w-sm bg-white border border-zinc-200/80 rounded-2xl shadow-[var(--shadow-modal)] p-8 space-y-6"
      >
        <div className="flex flex-col items-center gap-3 text-center">
          <BrandLogo size={28} />
          {loading && <p className="text-sm text-zinc-500">Conferindo o link…</p>}
          {!loading && invalid && <p className="text-sm text-zinc-700">{invalid}</p>}
          {!loading && !invalid && kind === 'invite' && invite && (
            <p className="text-sm text-zinc-600">
              Você foi convidado para o workspace <strong className="text-zinc-900">{invite.workspace_name}</strong> como{' '}
              {invite.role === 'admin' ? 'administrador' : 'membro'}.
            </p>
          )}
          {!loading && !invalid && kind === 'password' && (
            <p className="text-sm text-zinc-600">Defina uma senha nova para entrar no painel.</p>
          )}
        </div>

        {!loading && !invalid && (
          <>
            <div className="space-y-4">
              <div>
                <span className={labelClass}>E-mail</span>
                <div className="text-sm text-zinc-800 break-all">{email}</div>
              </div>
              {kind === 'invite' && !existing && (
                <div>
                  <label htmlFor="link-name" className={labelClass}>
                    Seu nome
                  </label>
                  <input
                    id="link-name"
                    maxLength={80}
                    autoFocus
                    value={name}
                    onChange={(e) => setName(e.target.value)}
                    className={inputClass}
                  />
                </div>
              )}
              <div>
                <label htmlFor="link-password" className={labelClass}>
                  {existing ? 'Senha da sua conta' : kind === 'invite' ? 'Crie uma senha' : 'Senha nova'}
                </label>
                <input
                  id="link-password"
                  type="password"
                  required
                  minLength={existing ? undefined : 8}
                  autoComplete={existing ? 'current-password' : 'new-password'}
                  value={password}
                  onChange={(e) => setPassword(e.target.value)}
                  className={inputClass}
                />
                <p className="text-xs text-zinc-500 mt-1">
                  {existing
                    ? 'Este e-mail já tem conta no painel. Confirme a senha para entrar no workspace novo.'
                    : 'Mínimo de 8 caracteres.'}
                </p>
              </div>
            </div>
            {error && (
              <p className="text-xs text-red-600 bg-red-50 border border-red-200 rounded-lg px-3 py-2">{error}</p>
            )}
            <Button type="submit" disabled={busy} className="w-full">
              {busy ? 'Entrando…' : kind === 'invite' ? 'Aceitar convite' : 'Salvar senha e entrar'}
            </Button>
          </>
        )}

        {!loading && invalid && (
          <Button type="button" variant="secondary" className="w-full" onClick={() => window.location.assign('/')}>
            Ir para o login
          </Button>
        )}
      </form>
    </div>
  )
}
