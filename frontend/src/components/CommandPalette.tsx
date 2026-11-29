import { useEffect, useMemo, useRef, useState } from 'react'
import { createPortal } from 'react-dom'
import { Search, Plus, type LucideIcon } from 'lucide-react'

export type PaletteItem = {
  id: string
  group: string
  label: string
  hint?: string
  icon?: LucideIcon
  /** Texto extra usado só na busca (ex.: o ID do agente). */
  keywords?: string
  run: () => void
}

interface CommandPaletteProps {
  open: boolean
  onClose: () => void
  items: PaletteItem[]
}

const normalize = (s: string) =>
  s
    .toLowerCase()
    .normalize('NFD')
    .replace(/[̀-ͯ]/g, '')

// Paleta "Pesquisar e criar": ações rápidas, agentes e atalhos do espaço de trabalho, filtrados
// pelo texto digitado. Setas navegam, Enter executa, Esc fecha.
export default function CommandPalette({ open, onClose, items }: CommandPaletteProps) {
  const [query, setQuery] = useState('')
  const [active, setActive] = useState(0)
  const inputRef = useRef<HTMLInputElement>(null)
  const listRef = useRef<HTMLDivElement>(null)

  useEffect(() => {
    if (!open) return
    setQuery('')
    setActive(0)
    const t = window.setTimeout(() => inputRef.current?.focus(), 0)
    return () => window.clearTimeout(t)
  }, [open])

  const filtered = useMemo(() => {
    const terms = normalize(query).split(/\s+/).filter(Boolean)
    if (terms.length === 0) return items
    return items.filter((it) => {
      const hay = normalize(`${it.label} ${it.group} ${it.hint || ''} ${it.keywords || ''}`)
      return terms.every((t) => hay.includes(t))
    })
  }, [items, query])

  useEffect(() => {
    setActive(0)
  }, [query])

  useEffect(() => {
    listRef.current?.querySelector('[data-active="true"]')?.scrollIntoView({ block: 'nearest' })
  }, [active])

  if (!open) return null

  const choose = (it: PaletteItem | undefined) => {
    if (!it) return
    onClose()
    it.run()
  }

  const onKeyDown = (e: React.KeyboardEvent) => {
    if (e.key === 'ArrowDown') {
      e.preventDefault()
      setActive((i) => (filtered.length ? (i + 1) % filtered.length : 0))
    } else if (e.key === 'ArrowUp') {
      e.preventDefault()
      setActive((i) => (filtered.length ? (i - 1 + filtered.length) % filtered.length : 0))
    } else if (e.key === 'Enter') {
      e.preventDefault()
      choose(filtered[active])
    } else if (e.key === 'Escape') {
      e.preventDefault()
      onClose()
    }
  }

  let lastGroup = ''
  return createPortal(
    <div className="fixed inset-0 z-[100] flex items-start justify-center pt-[12vh] px-4" onKeyDown={onKeyDown}>
      <div className="absolute inset-0 bg-zinc-950/30" onClick={onClose} aria-hidden="true" />
      <div
        role="dialog"
        aria-modal="true"
        aria-label="Pesquisar e criar"
        className="relative w-full max-w-xl bg-white rounded-2xl border border-zinc-200 shadow-2xl overflow-hidden"
      >
        <div className="flex items-center gap-2.5 px-4 border-b border-zinc-200">
          <Search className="w-4 h-4 text-zinc-400 flex-shrink-0" />
          <input
            ref={inputRef}
            value={query}
            onChange={(e) => setQuery(e.target.value)}
            placeholder="Pesquisar agentes, páginas e ações..."
            aria-label="Pesquisar"
            role="combobox"
            aria-expanded="true"
            aria-controls="command-palette-list"
            className="w-full py-3.5 text-sm text-zinc-900 placeholder-zinc-400 bg-transparent focus:outline-none"
          />
          <kbd className="px-1.5 py-0.5 bg-zinc-100 border border-zinc-200 rounded text-[10px] font-mono text-zinc-500 flex-shrink-0">
            Esc
          </kbd>
        </div>
        <div id="command-palette-list" ref={listRef} role="listbox" className="max-h-[55vh] overflow-y-auto p-2">
          {filtered.length === 0 && (
            <p className="px-3 py-8 text-center text-sm text-zinc-500">Nada encontrado para "{query}".</p>
          )}
          {filtered.map((it, i) => {
            const header = it.group !== lastGroup ? it.group : null
            lastGroup = it.group
            const Icon = it.icon || Plus
            return (
              <div key={it.id}>
                {header && <p className="px-3 pt-2.5 pb-1 text-[11px] font-medium text-zinc-500">{header}</p>}
                <button
                  type="button"
                  role="option"
                  aria-selected={i === active}
                  data-active={i === active}
                  onMouseMove={() => setActive(i)}
                  onClick={() => choose(it)}
                  className={`w-full flex items-center gap-2.5 px-3 py-2 rounded-lg text-left text-sm ${
                    i === active ? 'bg-zinc-100 text-zinc-950' : 'text-zinc-800'
                  }`}
                >
                  <Icon className="w-4 h-4 text-zinc-500 flex-shrink-0" />
                  <span className="truncate flex-1">{it.label}</span>
                  {it.hint && <span className="text-xs text-zinc-400 truncate max-w-[45%]">{it.hint}</span>}
                </button>
              </div>
            )
          })}
        </div>
      </div>
    </div>,
    document.body,
  )
}
