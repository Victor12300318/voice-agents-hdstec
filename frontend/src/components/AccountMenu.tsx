import { useEffect, useRef, useState, type FormEvent } from 'react'
import { LogOut, UserRound, X } from 'lucide-react'
import Modal from './Modal'
import Button from './Button'
import { api, type Me } from '../api'

const inputClass =
  'w-full px-3 py-2 bg-white border border-zinc-200 rounded-lg text-sm text-zinc-900 focus:outline-none focus:ring-1 focus:ring-zinc-900'

/** Avatar do topo: abre o menu da conta (nome, senha, sair). */
export default function AccountMenu({ me, onLogout, onChanged }: { me: Me; onLogout: () => void; onChanged: () => void }) {
  const [open, setOpen] = useState(false)
  const [dialog, setDialog] = useState(false)
  const [name, setName] = useState(me.name)
  const [current, setCurrent] = useState('')
  const [next, setNext] = useState('')
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const [notice, setNotice] = useState('')
  const ref = useRef<HTMLDivElement>(null)

  useEffect(() => {
    if (!open) return
    const onDown = (e: MouseEvent) => {
      if (ref.current && !ref.current.contains(e.target as Node)) setOpen(false)
    }
    document.addEventListener('mousedown', onDown)
    return () => document.removeEventListener('mousedown', onDown)
  }, [open])

  const openDialog = () => {
    setOpen(false)
    setName(me.name)
    setCurrent('')
    setNext('')
    setError('')
    setNotice('')
    setDialog(true)
  }

  const save = async (e: FormEvent) => {
    e.preventDefault()
    setBusy(true)
    setError('')
    setNotice('')
    try {
      const done: string[] = []
      if (name.trim() !== me.name) {
        await api('/api/auth/me', { method: 'PUT', body: JSON.stringify({ name }) })
        done.push('nome salvo')
      }
      if (next) {
        await api('/api/auth/password', {
          method: 'POST',
          body: JSON.stringify({ current_password: current, new_password: next }),
        })
        setCurrent('')
        setNext('')
        done.push('senha trocada (as outras sessões desta conta foram encerradas)')
      }
      if (done.length > 0) {
        const text = done.join('; ')
        setNotice(text.charAt(0).toUpperCase() + text.slice(1) + '.')
        onChanged()
      }
    } catch (err) {
      setError((err as Error).message)
    } finally {
      setBusy(false)
    }
  }

  const initial = (me.name || me.email || 'V')[0].toUpperCase()

  return (
    <div ref={ref} className="relative">
      <button
        type="button"
        onClick={() => setOpen((v) => !v)}
        title={me.email}
        aria-haspopup="menu"
        aria-expanded={open}
        className="w-7 h-7 rounded-full bg-emerald-700 text-white font-semibold text-xs flex items-center justify-center ring-2 ring-emerald-700/20 focus:outline-none focus-visible:ring-emerald-700/50"
      >
        {initial}
      </button>
      {open && (
        <div
          role="menu"
          className="absolute right-0 top-full mt-1.5 w-60 bg-white border border-zinc-200 rounded-xl shadow-[var(--shadow-modal)] z-40 overflow-hidden"
        >
          <div className="px-3 py-2.5 border-b border-zinc-100">
            {me.name && <div className="text-xs font-semibold text-zinc-900 truncate">{me.name}</div>}
            <div className="text-xs text-zinc-500 truncate">{me.email}</div>
          </div>
          <div className="p-1.5">
            <button
              type="button"
              role="menuitem"
              onClick={openDialog}
              className="w-full flex items-center gap-2 px-1.5 py-1.5 rounded-lg text-xs text-zinc-700 hover:bg-zinc-100"
            >
              <UserRound className="w-3.5 h-3.5 text-zinc-500" />
              Minha conta
            </button>
            <button
              type="button"
              role="menuitem"
              onClick={onLogout}
              className="w-full flex items-center gap-2 px-1.5 py-1.5 rounded-lg text-xs text-zinc-700 hover:bg-zinc-100"
            >
              <LogOut className="w-3.5 h-3.5 text-zinc-500" />
              Sair
            </button>
          </div>
        </div>
      )}

      <Modal open={dialog} onClose={() => setDialog(false)}>
        <div className="p-6">
          <div className="flex items-center justify-between mb-4">
            <h3 className="font-semibold text-zinc-900">Minha conta</h3>
            <button onClick={() => setDialog(false)} className="text-zinc-400 hover:text-zinc-700" aria-label="Fechar">
              <X className="w-5 h-5" />
            </button>
          </div>
          <form onSubmit={save} className="space-y-4">
            <div>
              <span className="block text-xs font-medium text-zinc-700 mb-1">E-mail</span>
              <div className="text-sm text-zinc-600">{me.email}</div>
            </div>
            <div>
              <label htmlFor="account-name" className="block text-xs font-medium text-zinc-700 mb-1">
                Nome
              </label>
              <input
                id="account-name"
                maxLength={80}
                value={name}
                onChange={(e) => setName(e.target.value)}
                placeholder="Como os outros membros veem você"
                className={inputClass}
              />
            </div>
            <div className="border-t border-zinc-100 pt-4 space-y-3">
              <div className="text-xs font-medium text-zinc-700">Trocar senha</div>
              <input
                type="password"
                autoComplete="current-password"
                aria-label="Senha atual"
                placeholder="Senha atual"
                value={current}
                onChange={(e) => setCurrent(e.target.value)}
                required={next !== ''}
                className={inputClass}
              />
              <input
                type="password"
                autoComplete="new-password"
                aria-label="Senha nova"
                placeholder="Senha nova (mínimo 8 caracteres)"
                minLength={8}
                value={next}
                onChange={(e) => setNext(e.target.value)}
                className={inputClass}
              />
            </div>
            {error && <p className="text-xs text-red-600">{error}</p>}
            {notice && <p className="text-xs text-emerald-700">{notice}</p>}
            <div className="flex justify-end gap-2">
              <Button type="button" variant="secondary" onClick={() => setDialog(false)}>
                Fechar
              </Button>
              <Button type="submit" disabled={busy || (name.trim() === me.name && !next)}>
                {busy ? 'Salvando…' : 'Salvar'}
              </Button>
            </div>
          </form>
        </div>
      </Modal>
    </div>
  )
}
