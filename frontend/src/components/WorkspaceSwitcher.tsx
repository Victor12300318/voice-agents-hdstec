import { useEffect, useRef, useState, type FormEvent } from 'react'
import { useNavigate } from 'react-router-dom'
import { Check, ChevronsUpDown, Plus, Settings, X } from 'lucide-react'
import Modal from './Modal'
import Button from './Button'
import { api, type Me, type WorkspaceList } from '../api'

const TILES = [
  'from-sky-500 via-emerald-400 to-amber-300',
  'from-indigo-500 via-purple-400 to-sky-300',
  'from-amber-500 via-orange-400 to-rose-300',
  'from-emerald-500 via-teal-400 to-cyan-300',
]

// A cor do workspace vem do id, para ser a mesma em toda sessão.
const tileOf = (id: string) => {
  let sum = 0
  for (let i = 0; i < id.length; i++) sum += id.charCodeAt(i)
  return TILES[sum % TILES.length]
}

const roleLabel = (role: string) => (role === 'admin' ? 'Administrador' : 'Membro')

/** Trocar de workspace muda tudo o que a tela mostra, então a página é recarregada do início. */
export const enterWorkspace = async (organizationId: string) => {
  await api('/api/workspaces/switch', { method: 'POST', body: JSON.stringify({ organization_id: organizationId }) })
  window.location.assign('/agents')
}

export default function WorkspaceSwitcher({ me, collapsed }: { me: Me; collapsed: boolean }) {
  const [open, setOpen] = useState(false)
  const [list, setList] = useState<WorkspaceList | null>(null)
  const [error, setError] = useState('')
  const [creating, setCreating] = useState(false)
  const [name, setName] = useState('')
  const [busy, setBusy] = useState(false)
  const ref = useRef<HTMLDivElement>(null)
  // A barra lateral corta o que sai dela, então o menu é posicionado na janela.
  const [anchor, setAnchor] = useState({ left: 8, bottom: 56 })
  const navigate = useNavigate()

  useEffect(() => {
    if (!open) return
    setError('')
    api<WorkspaceList>('/api/workspaces')
      .then(setList)
      .catch((e) => setError((e as Error).message))
    const onDown = (e: MouseEvent) => {
      if (ref.current && !ref.current.contains(e.target as Node)) setOpen(false)
    }
    const onKey = (e: KeyboardEvent) => {
      if (e.key === 'Escape') setOpen(false)
    }
    document.addEventListener('mousedown', onDown)
    document.addEventListener('keydown', onKey)
    return () => {
      document.removeEventListener('mousedown', onDown)
      document.removeEventListener('keydown', onKey)
    }
  }, [open])

  const choose = async (id: string) => {
    if (id === me.organization.id) {
      setOpen(false)
      return
    }
    setBusy(true)
    try {
      await enterWorkspace(id)
    } catch (e) {
      setError((e as Error).message)
      setBusy(false)
    }
  }

  const create = async (e: FormEvent) => {
    e.preventDefault()
    setBusy(true)
    setError('')
    try {
      // Criar já entra no workspace novo.
      await api('/api/workspaces', { method: 'POST', body: JSON.stringify({ name }) })
      window.location.assign('/organization/settings')
    } catch (err) {
      setError((err as Error).message)
      setBusy(false)
    }
  }

  return (
    <div ref={ref} className="relative p-2 border-t border-zinc-200/60">
      <button
        type="button"
        onClick={(e) => {
          const rect = e.currentTarget.getBoundingClientRect()
          setAnchor({ left: rect.left, bottom: window.innerHeight - rect.top + 6 })
          setOpen((v) => !v)
        }}
        title={collapsed ? me.organization.name : 'Trocar de workspace'}
        aria-haspopup="menu"
        aria-expanded={open}
        className={`w-full flex items-center ${
          collapsed ? 'justify-center' : 'gap-2 justify-between'
        } px-1.5 py-1.5 rounded-xl hover:bg-zinc-100 transition-colors`}
      >
        <span className="flex items-center gap-2 min-w-0">
          <span className={`w-5 h-5 rounded-md bg-gradient-to-tr ${tileOf(me.organization.id)} flex-shrink-0 shadow-2xs`} />
          {!collapsed && (
            <span className="min-w-0 text-left">
              <span className="block text-xs font-semibold text-zinc-800 truncate">{me.organization.name}</span>
              <span className="block text-[10px] text-zinc-500 leading-tight">{roleLabel(me.role)}</span>
            </span>
          )}
        </span>
        {!collapsed && <ChevronsUpDown className="w-3.5 h-3.5 text-zinc-400 flex-shrink-0" />}
      </button>

      {open && (
        <div
          role="menu"
          style={{ left: anchor.left, bottom: anchor.bottom }}
          className="fixed w-64 bg-white border border-zinc-200 rounded-xl shadow-[var(--shadow-modal)] z-40 overflow-hidden"
        >
          <div className="px-3 pt-2.5 pb-1 text-[11px] font-medium text-zinc-400">Seus workspaces</div>
          <div className="max-h-64 overflow-y-auto px-1.5">
            {(list?.workspaces ?? []).map((w) => (
              <button
                key={w.id}
                type="button"
                role="menuitem"
                disabled={busy}
                onClick={() => choose(w.id)}
                className="w-full flex items-center gap-2 px-1.5 py-1.5 rounded-lg text-left hover:bg-zinc-100 disabled:opacity-50"
              >
                <span className={`w-5 h-5 rounded-md bg-gradient-to-tr ${tileOf(w.id)} flex-shrink-0`} />
                <span className="min-w-0 flex-1">
                  <span className="block text-xs font-medium text-zinc-900 truncate">{w.name}</span>
                  <span className="block text-[10px] text-zinc-500 leading-tight">
                    {roleLabel(w.role)} · {w.members} {w.members === 1 ? 'membro' : 'membros'}
                  </span>
                </span>
                {w.id === me.organization.id && <Check className="w-3.5 h-3.5 text-zinc-700 flex-shrink-0" />}
              </button>
            ))}
            {!list && !error && <div className="px-1.5 py-2 text-xs text-zinc-400">Carregando…</div>}
          </div>
          {error && <div className="mx-3 my-1.5 text-xs text-red-600">{error}</div>}
          <div className="border-t border-zinc-100 mt-1 p-1.5">
            <button
              type="button"
              role="menuitem"
              onClick={() => {
                setOpen(false)
                navigate('/organization/settings')
              }}
              className="w-full flex items-center gap-2 px-1.5 py-1.5 rounded-lg text-xs text-zinc-700 hover:bg-zinc-100"
            >
              <Settings className="w-3.5 h-3.5 text-zinc-500" />
              Membros e configurações
            </button>
            {me.can_create_workspaces && (
              <button
                type="button"
                role="menuitem"
                onClick={() => {
                  setOpen(false)
                  setName('')
                  setError('')
                  setCreating(true)
                }}
                className="w-full flex items-center gap-2 px-1.5 py-1.5 rounded-lg text-xs text-zinc-700 hover:bg-zinc-100"
              >
                <Plus className="w-3.5 h-3.5 text-zinc-500" />
                Criar workspace
              </button>
            )}
          </div>
        </div>
      )}

      <Modal open={creating} onClose={() => setCreating(false)}>
        <div className="p-6">
          <div className="flex items-center justify-between mb-1">
            <h3 className="font-semibold text-zinc-900">Criar workspace</h3>
            <button onClick={() => setCreating(false)} className="text-zinc-400 hover:text-zinc-700" aria-label="Fechar">
              <X className="w-5 h-5" />
            </button>
          </div>
          <p className="text-sm text-zinc-600 mb-4">
            Um workspace novo começa vazio: agentes, ferramentas, bases, números e conversas ficam separados dos
            outros. Você entra nele como administrador.
          </p>
          <form onSubmit={create} className="space-y-4">
            <div>
              <label htmlFor="workspace-name" className="block text-xs font-medium text-zinc-700 mb-1">
                Nome
              </label>
              <input
                id="workspace-name"
                required
                autoFocus
                maxLength={80}
                value={name}
                onChange={(e) => setName(e.target.value)}
                placeholder="Ex.: Cliente Acme"
                className="w-full px-3 py-2 bg-white border border-zinc-200 rounded-lg text-sm text-zinc-900 focus:outline-none focus:ring-1 focus:ring-zinc-900"
              />
            </div>
            {error && <p className="text-xs text-red-600">{error}</p>}
            <div className="flex justify-end gap-2">
              <Button type="button" variant="secondary" onClick={() => setCreating(false)}>
                Cancelar
              </Button>
              <Button type="submit" disabled={busy}>
                {busy ? 'Criando…' : 'Criar e entrar'}
              </Button>
            </div>
          </form>
        </div>
      </Modal>
    </div>
  )
}
