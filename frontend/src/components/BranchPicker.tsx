import { useEffect, useMemo, useRef, useState } from 'react'
import { createPortal } from 'react-dom'
import { Check, ChevronDown, Search } from 'lucide-react'
import type { AgentBranch } from '../api'

type Sort = 'conversations' | 'updated' | 'name'

function ago(iso: string): string {
  const days = Math.floor((Date.now() - new Date(iso).getTime()) / 86_400_000)
  if (days < 1) return 'Atualizada hoje'
  if (days < 7) return `Atualizada há ${days} ${days === 1 ? 'dia' : 'dias'}`
  if (days < 30) {
    const w = Math.floor(days / 7)
    return `Atualizada há ${w} ${w === 1 ? 'semana' : 'semanas'}`
  }
  const m = Math.floor(days / 30)
  return `Atualizada há ${m} ${m === 1 ? 'mês' : 'meses'}`
}

// Seletor de branch da barra lateral: busca, ordenação, quem está ao vivo e atalho para criar.
export default function BranchPicker({
  branches,
  activeBranchId,
  onSelect,
  onCreate,
}: {
  branches: AgentBranch[]
  activeBranchId: string
  onSelect: (branchId: string) => void
  onCreate: () => void
}) {
  const [open, setOpen] = useState(false)
  const [search, setSearch] = useState('')
  const [sort, setSort] = useState<Sort>('conversations')
  const rootRef = useRef<HTMLDivElement>(null)
  const popRef = useRef<HTMLDivElement>(null)
  const [pos, setPos] = useState({ top: 0, left: 0 })

  useEffect(() => {
    if (!open) return
    const onDown = (e: MouseEvent) => {
      const t = e.target as Node
      if (!rootRef.current?.contains(t) && !popRef.current?.contains(t)) setOpen(false)
    }
    const onKey = (e: KeyboardEvent) => e.key === 'Escape' && setOpen(false)
    document.addEventListener('mousedown', onDown)
    document.addEventListener('keydown', onKey)
    return () => {
      document.removeEventListener('mousedown', onDown)
      document.removeEventListener('keydown', onKey)
    }
  }, [open])

  const active = branches.find((b) => b.id === activeBranchId || b.name === activeBranchId) || branches.find((b) => b.is_main)
  const list = useMemo(() => {
    const q = search.trim().toLowerCase()
    const shown = branches.filter((b) => (!b.archived || b.id === active?.id) && (!q || b.name.toLowerCase().includes(q)))
    return shown.sort((a, b) => {
      if (a.is_main !== b.is_main) return a.is_main ? -1 : 1
      if (sort === 'name') return a.name.localeCompare(b.name)
      if (sort === 'updated') return b.updated_at.localeCompare(a.updated_at)
      return (b.conversations_7d ?? 0) - (a.conversations_7d ?? 0) || b.updated_at.localeCompare(a.updated_at)
    })
  }, [branches, search, sort, active?.id])

  return (
    <div ref={rootRef} className="relative">
      <button
        type="button"
        onClick={(e) => {
          const r = e.currentTarget.getBoundingClientRect()
          setPos({ top: r.bottom + 8, left: Math.max(8, r.left - 4) })
          setOpen(!open)
        }}
        aria-haspopup="dialog"
        aria-expanded={open}
        className={`w-full px-3 py-2 flex items-center justify-between rounded-b-2xl text-zinc-700 hover:bg-zinc-50 ${open ? 'bg-zinc-100' : ''}`}
      >
        <span className="flex items-center gap-2 font-medium min-w-0">
          <span
            className={`w-3 h-3 rounded-full border-2 flex-shrink-0 ${(active?.traffic_percentage ?? 0) > 0 ? 'border-emerald-600' : 'border-zinc-400'}`}
          />
          <span className="truncate">{active?.name || 'Main'}</span>
        </span>
        <ChevronDown className="w-3.5 h-3.5 text-zinc-400 flex-shrink-0" />
      </button>

      {open &&
        createPortal(
        <div
          ref={popRef}
          role="dialog"
          aria-label="Branches"
          style={{ top: pos.top, left: pos.left }}
          className="fixed z-50 w-[430px] max-w-[calc(100vw-1rem)] bg-white border border-zinc-200 rounded-2xl shadow-xl text-sm"
        >
          <div className="flex items-center gap-2 px-3 py-2.5 border-b border-zinc-100">
            <Search className="w-4 h-4 text-zinc-400 flex-shrink-0" />
            <input
              autoFocus
              value={search}
              onChange={(e) => setSearch(e.target.value)}
              placeholder="Buscar branches…"
              aria-label="Buscar branches"
              className="flex-1 min-w-0 bg-transparent text-sm text-zinc-900 placeholder:text-zinc-400 focus:outline-none"
            />
            <label className="flex items-center gap-1.5 pl-2 pr-1 py-0.5 border border-zinc-200 rounded-lg text-xs text-zinc-600 whitespace-nowrap">
              Ordenar
              <select value={sort} onChange={(e) => setSort(e.target.value as Sort)} className="py-1 bg-transparent text-zinc-900 font-medium focus:outline-none cursor-pointer">
                <option value="conversations">Conversas (7d)</option>
                <option value="updated">Atualização</option>
                <option value="name">Nome</option>
              </select>
            </label>
          </div>

          <div className="max-h-72 overflow-y-auto p-1">
            {list.map((b) => {
              const isActive = b.id === active?.id
              return (
                <button
                  key={b.id}
                  type="button"
                  onClick={() => {
                    setOpen(false)
                    if (!isActive) onSelect(b.id)
                  }}
                  className={`w-full flex items-center gap-2 px-3 py-2.5 rounded-lg text-left ${isActive ? 'bg-zinc-100' : 'hover:bg-zinc-50'}`}
                >
                  <span className="font-medium text-zinc-900 truncate">{b.name}</span>
                  {b.traffic_percentage > 0 && (
                    <span className="px-2 py-0.5 rounded-full bg-emerald-100 text-emerald-800 text-xs font-medium whitespace-nowrap">
                      Ao vivo {b.traffic_percentage}%
                    </span>
                  )}
                  {b.archived && <span className="px-2 py-0.5 rounded-md bg-zinc-100 text-zinc-600 text-xs font-medium">Arquivada</span>}
                  <span className="ml-auto text-xs text-zinc-500 whitespace-nowrap">
                    {b.traffic_percentage > 0 || (b.conversations_7d ?? 0) > 0
                      ? `${(b.conversations_7d ?? 0).toLocaleString('pt-BR')} ${b.conversations_7d === 1 ? 'conversa' : 'conversas'}`
                      : ago(b.updated_at)}
                  </span>
                  <Check className={`w-4 h-4 flex-shrink-0 ${isActive ? 'text-zinc-800' : 'invisible'}`} />
                </button>
              )
            })}
            {list.length === 0 && <p className="px-3 py-6 text-center text-zinc-500">Nenhuma branch com esse nome.</p>}
          </div>

          <div className="p-2 border-t border-zinc-100">
            <button
              type="button"
              onClick={() => {
                setOpen(false)
                onCreate()
              }}
              className="w-full py-2 rounded-xl border border-zinc-200 text-sm font-medium text-zinc-900 hover:bg-zinc-50"
            >
              Criar nova branch
            </button>
          </div>
        </div>,
          document.body,
        )}
    </div>
  )
}
