import { useEffect, useState } from 'react'
import { Lock, Plus } from 'lucide-react'
import Modal from '../components/Modal'
import Button from '../components/Button'
import { AUTH_KIND_LABEL, AuthConnectionDialog, SecretDialog } from '../components/CredentialDialogs'
import { api, type AuthConnection, type WorkspaceSecret } from '../api'

const fmt = (iso: string) => new Date(iso).toLocaleString('pt-BR', { dateStyle: 'short', timeStyle: 'short' })

const usedBy = (names: string[]) =>
  names.length === 0 ? 'Nenhuma ferramenta' : names.length <= 3 ? names.join(', ') : `${names.slice(0, 3).join(', ')} e mais ${names.length - 3}`

type Pending = { kind: 'secret'; item: WorkspaceSecret } | { kind: 'conn'; item: AuthConnection }

// Segredos do workspace e conexões de autenticação usados pelas ferramentas. A ferramenta guarda
// só a referência; trocar o valor aqui vale para todas as ferramentas que o usam.
export default function CredentialsPage() {
  const [secrets, setSecrets] = useState<WorkspaceSecret[]>([])
  const [conns, setConns] = useState<AuthConnection[]>([])
  const [loading, setLoading] = useState(true)
  const [error, setError] = useState('')
  const [secretDialog, setSecretDialog] = useState<{ editing: WorkspaceSecret | null } | null>(null)
  const [connDialog, setConnDialog] = useState<{ editing: AuthConnection | null } | null>(null)
  const [toDelete, setToDelete] = useState<Pending | null>(null)

  const load = async () => {
    try {
      const [s, c] = await Promise.all([
        api<WorkspaceSecret[]>('/api/secrets'),
        api<AuthConnection[]>('/api/auth-connections'),
      ])
      setSecrets(s)
      setConns(c)
      setError('')
    } catch (err) {
      setError((err as Error).message || 'Não foi possível carregar.')
    } finally {
      setLoading(false)
    }
  }
  useEffect(() => {
    load()
  }, [])

  const remove = async () => {
    if (!toDelete) return
    try {
      await api(`/api/${toDelete.kind === 'secret' ? 'secrets' : 'auth-connections'}/${toDelete.item.id}`, {
        method: 'DELETE',
      })
      load()
    } catch (err) {
      setError((err as Error).message || 'Não foi possível excluir.')
    } finally {
      setToDelete(null)
    }
  }

  const th = 'px-5 py-3'
  const td = 'px-5 py-3.5 text-xs'

  return (
    <div className="max-w-4xl mx-auto space-y-8">
      <div className="border-b border-zinc-200/80 pb-5">
        <h1 className="text-2xl font-semibold tracking-tight text-zinc-900 flex items-center gap-2">
          <Lock className="w-6 h-6 text-zinc-700" />
          Segredos e conexões
        </h1>
        <p className="text-sm text-zinc-500 mt-1">
          Credenciais que as ferramentas usam para chamar outros sistemas. O valor fica guardado aqui e não é exibido
          de novo; trocar o valor vale para todas as ferramentas que o usam.
        </p>
      </div>

      {error && <div className="bg-red-50 border border-red-200 text-red-800 text-sm rounded-lg px-4 py-3">{error}</div>}

      <section className="space-y-3">
        <div className="flex items-end justify-between gap-4">
          <div>
            <h2 className="text-base font-semibold text-zinc-900">Conexões de autenticação</h2>
            <p className="text-sm text-zinc-500 mt-0.5">
              Escolhidas no campo Autenticação da ferramenta. Enviam o cabeçalho de autenticação em cada chamada.
            </p>
          </div>
          <Button onClick={() => setConnDialog({ editing: null })} className="flex-shrink-0">
            <Plus className="w-4 h-4" />
            Nova conexão
          </Button>
        </div>
        <div className="bg-white border border-zinc-200/80 rounded-xl overflow-x-auto shadow-xs">
          <table className="w-full text-left text-sm">
            <thead className="bg-zinc-50/50 border-b border-zinc-200 text-xs font-semibold text-zinc-600">
              <tr>
                <th className={th}>Nome</th>
                <th className={th}>Tipo</th>
                <th className={th}>Usada por</th>
                <th className={th}>Atualizada</th>
                <th className={th} />
              </tr>
            </thead>
            <tbody className="divide-y divide-zinc-200">
              {conns.map((c) => (
                <tr key={c.id}>
                  <td className="px-5 py-3.5 font-medium text-zinc-900">{c.name}</td>
                  <td className={td}>
                    {AUTH_KIND_LABEL[c.kind] || c.kind}
                    {c.kind === 'api_key' && <span className="font-mono text-zinc-500"> · {c.header_name}</span>}
                    {c.kind === 'basic' && <span className="text-zinc-500"> · {c.username}</span>}
                  </td>
                  <td className={td}>{usedBy(c.used_by)}</td>
                  <td className={td}>{fmt(c.updated_at)}</td>
                  <td className="px-5 py-3.5 text-right whitespace-nowrap">
                    <Button variant="ghost" size="sm" onClick={() => setConnDialog({ editing: c })}>
                      Editar
                    </Button>
                    <Button variant="ghost" size="sm" onClick={() => setToDelete({ kind: 'conn', item: c })}>
                      Excluir
                    </Button>
                  </td>
                </tr>
              ))}
              {!loading && conns.length === 0 && (
                <tr>
                  <td colSpan={5} className="px-5 py-8 text-center text-sm text-zinc-500">
                    Nenhuma conexão ainda.
                  </td>
                </tr>
              )}
            </tbody>
          </table>
        </div>
      </section>

      <section className="space-y-3">
        <div className="flex items-end justify-between gap-4">
          <div>
            <h2 className="text-base font-semibold text-zinc-900">Segredos</h2>
            <p className="text-sm text-zinc-500 mt-0.5">
              Valores usados em cabeçalhos do tipo Segredo e, nas ferramentas de código, em{' '}
              <code className="font-mono text-xs">ctx.secrets.NOME</code>.
            </p>
          </div>
          <Button onClick={() => setSecretDialog({ editing: null })} className="flex-shrink-0">
            <Plus className="w-4 h-4" />
            Novo segredo
          </Button>
        </div>
        <div className="bg-white border border-zinc-200/80 rounded-xl overflow-x-auto shadow-xs">
          <table className="w-full text-left text-sm">
            <thead className="bg-zinc-50/50 border-b border-zinc-200 text-xs font-semibold text-zinc-600">
              <tr>
                <th className={th}>Nome</th>
                <th className={th}>Usado por</th>
                <th className={th}>Atualizado</th>
                <th className={th} />
              </tr>
            </thead>
            <tbody className="divide-y divide-zinc-200">
              {secrets.map((s) => (
                <tr key={s.id}>
                  <td className="px-5 py-3.5 font-mono text-xs font-medium text-zinc-900">{s.name}</td>
                  <td className={td}>{usedBy(s.used_by)}</td>
                  <td className={td}>{fmt(s.updated_at)}</td>
                  <td className="px-5 py-3.5 text-right whitespace-nowrap">
                    <Button variant="ghost" size="sm" onClick={() => setSecretDialog({ editing: s })}>
                      Trocar valor
                    </Button>
                    <Button variant="ghost" size="sm" onClick={() => setToDelete({ kind: 'secret', item: s })}>
                      Excluir
                    </Button>
                  </td>
                </tr>
              ))}
              {!loading && secrets.length === 0 && (
                <tr>
                  <td colSpan={4} className="px-5 py-8 text-center text-sm text-zinc-500">
                    Nenhum segredo ainda.
                  </td>
                </tr>
              )}
            </tbody>
          </table>
        </div>
      </section>

      <SecretDialog
        open={secretDialog !== null}
        editing={secretDialog?.editing}
        onClose={() => setSecretDialog(null)}
        onSaved={load}
      />
      <AuthConnectionDialog
        open={connDialog !== null}
        editing={connDialog?.editing}
        onClose={() => setConnDialog(null)}
        onSaved={load}
      />

      <Modal open={toDelete !== null} onClose={() => setToDelete(null)}>
        <div className="p-6 space-y-4">
          <h3 className="font-semibold text-zinc-900">Excluir “{toDelete?.item.name}”?</h3>
          <p className="text-sm text-zinc-600">
            {toDelete && toDelete.item.used_by.length > 0
              ? `Em uso por: ${toDelete.item.used_by.join(', ')}. Tire a referência dessas ferramentas antes de excluir.`
              : 'O valor guardado é apagado. Não dá para desfazer.'}
          </p>
          <div className="flex justify-end gap-2">
            <Button variant="secondary" onClick={() => setToDelete(null)}>
              Cancelar
            </Button>
            {toDelete && toDelete.item.used_by.length === 0 && (
              <Button variant="danger" onClick={remove}>
                Excluir
              </Button>
            )}
          </div>
        </div>
      </Modal>
    </div>
  )
}
