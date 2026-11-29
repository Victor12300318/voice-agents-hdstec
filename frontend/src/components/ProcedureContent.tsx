import { useEffect, useLayoutEffect, useRef, useState, type ReactNode } from 'react'
import { ClipboardList, FolderOpen, Settings, Wrench } from 'lucide-react'

/*
 * Conteúdo do procedimento: o texto guardado (Markdown com referências) é a fonte da verdade.
 * A tela mostra o texto formatado e edita uma linha por vez, no lugar. Só a linha em edição é
 * reescrita, e só quando o usuário digita: abrir, clicar ou sair de uma linha não altera nada.
 */

export type RefKind = 'tool' | 'procedure' | 'knowledge' | 'system_tool'
export type RefInfo = { label: string; valid: boolean; onClick?: () => void }

type Node =
  | { t: 'text'; text: string }
  | { t: 'bold' | 'italic'; children: Node[] }
  | { t: 'code'; text: string }
  | { t: 'ref'; raw: string; kind: RefKind; id: string }

const REF_SOURCE = String.raw`\[(?:tool|kb|knowledge|procedure|system_tool)\s+id="[^"]+"(?:\s+name="[^"]*")?\]|@\[(?:tool|kb|knowledge|procedure|system_tool):[^\]]+\]`
const INLINE_RE = new RegExp(`(${REF_SOURCE})|\`([^\`\\n]+)\`|\\*\\*(.+?)\\*\\*|\\*(?!\\s)([^*\\n]+?)\\*`, 'g')
const REF_RE = new RegExp(REF_SOURCE, 'g')

function parseRef(raw: string): { kind: RefKind; id: string } {
  const m = raw.match(/^\[(\w+)\s+id="([^"]+)"/) || raw.match(/^@\[(\w+):([^\]]+)\]$/)
  const kind = m ? (m[1] === 'kb' ? 'knowledge' : (m[1] as RefKind)) : 'tool'
  return { kind, id: m ? m[2] : raw }
}

export function parseInline(text: string): Node[] {
  const out: Node[] = []
  let last = 0
  INLINE_RE.lastIndex = 0
  let m: RegExpExecArray | null
  const re = new RegExp(INLINE_RE.source, 'g')
  while ((m = re.exec(text)) !== null) {
    if (m.index > last) out.push({ t: 'text', text: text.slice(last, m.index) })
    if (m[1]) out.push({ t: 'ref', raw: m[1], ...parseRef(m[1]) })
    else if (m[2] !== undefined) out.push({ t: 'code', text: m[2] })
    else if (m[3] !== undefined) out.push({ t: 'bold', children: parseInline(m[3]) })
    else if (m[4] !== undefined) out.push({ t: 'italic', children: parseInline(m[4]) })
    last = m.index + m[0].length
  }
  if (last < text.length) out.push({ t: 'text', text: text.slice(last) })
  return out
}

/* Linha = recuo + marcador (lista, número, título) + texto. */
type Line = { indent: string; marker: string; kind: 'h1' | 'h2' | 'h3' | 'bullet' | 'number' | 'text' | 'blank'; text: string }

export function splitLine(raw: string): Line {
  const indent = raw.match(/^[ \t]*/)![0]
  const body = raw.slice(indent.length)
  if (body.trim() === '') return { indent, marker: '', kind: 'blank', text: body }
  let m = body.match(/^(#{1,3}\s+)(.*)$/)
  if (m) return { indent, marker: m[1], kind: (`h${m[1].trim().length}` as Line['kind']), text: m[2] }
  m = body.match(/^([*\-•]\s+)(.*)$/)
  if (m) return { indent, marker: m[1], kind: 'bullet', text: m[2] }
  m = body.match(/^(\d+\.\s+)(.*)$/)
  if (m) return { indent, marker: m[1], kind: 'number', text: m[2] }
  return { indent, marker: '', kind: 'text', text: body }
}

/* Na linha em edição, cada referência vira um rótulo curto, [@Nome], e volta idêntica ao sair. */
type RefMap = { placeholder: string; raw: string }[]

export function buildRefMap(body: string, resolve: (kind: RefKind, id: string) => RefInfo): RefMap {
  const map: RefMap = []
  const used = new Set<string>()
  for (const raw of new Set(body.match(REF_RE) || [])) {
    const { kind, id } = parseRef(raw)
    const base = resolve(kind, id).label.replace(/[[\]]/g, '')
    let placeholder = `[@${base}]`
    for (let n = 2; used.has(placeholder); n++) placeholder = `[@${base}#${n}]`
    used.add(placeholder)
    map.push({ placeholder, raw })
  }
  // Se o texto já contém algo igual a um rótulo, não dá para voltar com segurança: mostra o original.
  if (map.some((e) => body.includes(e.placeholder))) return []
  return map
}

export const toEdit = (raw: string, map: RefMap) => map.reduce((s, e) => s.split(e.raw).join(e.placeholder), raw)
export const toRaw = (edit: string, map: RefMap) => map.reduce((s, e) => s.split(e.placeholder).join(e.raw), edit)

/* Posição do clique no texto exibido → posição no texto de edição da mesma linha. */
function displayToEdit(nodes: Node[], d: number, editLen: (n: Node) => number, label: (n: Node) => string): number {
  let acc = 0
  for (const n of nodes) {
    const dl = displayLen(n, label)
    if (d <= dl) {
      if (n.t === 'text') return acc + d
      if (n.t === 'code') return acc + 1 + d
      if (n.t === 'bold') return acc + 2 + displayToEdit(n.children, d, editLen, label)
      if (n.t === 'italic') return acc + 1 + displayToEdit(n.children, d, editLen, label)
      return acc + editLen(n)
    }
    acc += editLen(n)
    d -= dl
  }
  return acc
}

function displayLen(n: Node, label: (n: Node) => string): number {
  if (n.t === 'text' || n.t === 'code') return n.text.length
  if (n.t === 'ref') return label(n).length
  return n.children.reduce((s, c) => s + displayLen(c, label), 0)
}

const REF_ICON = { tool: Wrench, procedure: ClipboardList, knowledge: FolderOpen, system_tool: Settings }

type Editing = { line: number; indent: string; value: string; map: RefMap; caret: number }

export default function ProcedureContent({
  content,
  onChange,
  resolveRef,
  readOnly = false,
  onSlash,
  focusAt,
}: {
  content: string
  onChange: (next: string) => void
  resolveRef: (kind: RefKind, id: string) => RefInfo
  readOnly?: boolean
  /** O usuário digitou "/": índice no conteúdo logo depois da barra e onde ancorar o menu. */
  onSlash: (index: number, anchor: { top: number; left: number }) => void
  /** Pedido para pôr o cursor em um índice do conteúdo (depois de inserir uma referência). */
  focusAt?: { index: number; n: number }
}) {
  const lines = content.split('\n')
  const [editing, setEditing] = useState<Editing | null>(null)
  const rootRef = useRef<HTMLDivElement>(null)
  const areaRef = useRef<HTMLTextAreaElement>(null)
  const pushed = useRef(content)

  const startEdit = (line: number, caretInBody: number | 'end', source = lines) => {
    if (readOnly || line < 0 || line >= source.length) return
    const raw = source[line]
    const indent = raw.match(/^[ \t]*/)![0]
    const body = raw.slice(indent.length)
    const map = buildRefMap(body, resolveRef)
    const value = toEdit(body, map)
    const caret = caretInBody === 'end' ? value.length : Math.max(0, Math.min(value.length, caretInBody))
    setEditing({ line, indent, value, map, caret })
  }

  // Coloca o cursor quando a linha em edição muda.
  useLayoutEffect(() => {
    const el = areaRef.current
    if (!editing || !el) return
    el.focus({ preventScroll: true })
    el.setSelectionRange(editing.caret, editing.caret)
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [editing?.line, editing?.caret])

  // Conteúdo alterado por fora (desfazer, inserir referência, trocar de procedimento): reabre a
  // linha a partir do texto novo, ou sai da edição se ela não existe mais.
  useEffect(() => {
    if (content === pushed.current) return
    pushed.current = content
    if (!editing) return
    if (editing.line >= lines.length) setEditing(null)
    else startEdit(editing.line, 'end')
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [content])

  useEffect(() => {
    if (!focusAt || readOnly) return
    let start = 0
    for (let i = 0; i < lines.length; i++) {
      const end = start + lines[i].length
      if (focusAt.index <= end) {
        const indent = lines[i].match(/^[ \t]*/)![0]
        const body = lines[i].slice(indent.length)
        const map = buildRefMap(body, resolveRef)
        const rawOffset = Math.max(0, focusAt.index - start - indent.length)
        startEdit(i, toEdit(body.slice(0, rawOffset), map).length)
        return
      }
      start = end + 1
    }
    startEdit(lines.length - 1, 'end')
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [focusAt?.n])

  const push = (next: string[]) => {
    const joined = next.join('\n')
    if (joined === content) return
    pushed.current = joined
    onChange(joined)
  }

  const commitValue = (value: string, e: Editing = editing!) => {
    const next = [...lines]
    next[e.line] = e.indent + toRaw(value, e.map)
    push(next)
  }

  const onInput = (el: HTMLTextAreaElement) => {
    if (!editing) return
    const value = el.value
    const caret = el.selectionStart
    if (value.includes('\n')) {
      // Texto colado com várias linhas: grava e sai da edição, porque as linhas mudaram de lugar.
      commitValue(value)
      setEditing(null)
      return
    }
    setEditing({ ...editing, value, caret })
    commitValue(value)
    if (value[caret - 1] === '/' && value !== editing.value && value.length === editing.value.length + 1) {
      const lineStart = lines.slice(0, editing.line).reduce((s, l) => s + l.length + 1, 0)
      const index = lineStart + editing.indent.length + toRaw(value.slice(0, caret), editing.map).length
      const box = el.getBoundingClientRect()
      const root = rootRef.current!.getBoundingClientRect()
      onSlash(index, { top: box.bottom - root.top + 6, left: Math.max(0, box.left - root.left) })
    }
  }

  const onKeyDown = (ev: React.KeyboardEvent<HTMLTextAreaElement>) => {
    if (!editing) return
    const el = ev.currentTarget
    const { selectionStart: a, selectionEnd: b, value } = el
    const collapsed = a === b

    if (ev.key === 'Escape') {
      el.blur()
    } else if (ev.key === 'Enter' && !ev.shiftKey) {
      ev.preventDefault()
      const left = value.slice(0, a)
      const right = value.slice(b)
      const m = left.match(/^((?:[*\-•]|\d+\.)\s+)/)
      const next = [...lines]
      if (m && left === m[1] && right === '') {
        // Enter em item vazio encerra a lista.
        next[editing.line] = ''
        push(next)
        setEditing({ ...editing, indent: '', value: '', caret: 0 })
        return
      }
      const marker = m ? m[1].replace(/^\d+/, (n) => String(Number(n) + 1)) : ''
      next.splice(editing.line, 1, editing.indent + toRaw(left, editing.map), editing.indent + toRaw(marker + right, editing.map))
      push(next)
      startEdit(editing.line + 1, marker.length, next)
    } else if (ev.key === 'Backspace' && collapsed && a === 0 && editing.line > 0) {
      ev.preventDefault()
      const next = [...lines]
      const prev = next[editing.line - 1]
      const prevIndent = prev.match(/^[ \t]*/)![0]
      const prevBody = prev.slice(prevIndent.length)
      next.splice(editing.line - 1, 2, prev + toRaw(value, editing.map))
      const caret = toEdit(prevBody, buildRefMap(next[editing.line - 1].slice(prevIndent.length), resolveRef)).length
      push(next)
      startEdit(editing.line - 1, caret, next)
    } else if (ev.key === 'ArrowUp' && collapsed && a === 0 && editing.line > 0) {
      ev.preventDefault()
      startEdit(editing.line - 1, 'end')
    } else if (ev.key === 'ArrowDown' && collapsed && a === value.length && editing.line < lines.length - 1) {
      ev.preventDefault()
      startEdit(editing.line + 1, 0)
    } else if (ev.key === 'Tab') {
      ev.preventDefault()
      const indent = ev.shiftKey ? editing.indent.replace(/^( {1,2}|\t)/, '') : editing.indent + '  '
      if (indent === editing.indent) return
      const next = [...lines]
      next[editing.line] = indent + toRaw(value, editing.map)
      push(next)
      setEditing({ ...editing, indent, value, caret: a })
    }
  }

  const labelOf = (n: Node) => (n.t === 'ref' ? resolveRef(n.kind, n.id).label : '')

  const clickLine = (ev: React.MouseEvent, i: number) => {
    if (readOnly) return
    if ((ev.target as HTMLElement).closest('[data-ref-link]')) return
    const line = splitLine(lines[i])
    let caret: number | 'end' = 'end'
    const bodyEl = (ev.currentTarget as HTMLElement).querySelector('[data-body]')
    const doc = document as any
    const range: Range | null = doc.caretRangeFromPoint
      ? doc.caretRangeFromPoint(ev.clientX, ev.clientY)
      : (() => {
          const p = doc.caretPositionFromPoint?.(ev.clientX, ev.clientY)
          if (!p) return null
          const r = document.createRange()
          r.setStart(p.offsetNode, p.offset)
          return r
        })()
    if (bodyEl && range && bodyEl.contains(range.startContainer)) {
      const pre = document.createRange()
      pre.selectNodeContents(bodyEl)
      pre.setEnd(range.startContainer, range.startOffset)
      const map = buildRefMap(lines[i].slice(line.indent.length), resolveRef)
      const editLen = (n: Node): number =>
        n.t === 'text'
          ? n.text.length
          : n.t === 'code'
            ? n.text.length + 2
            : n.t === 'ref'
              ? (map.find((e) => e.raw === n.raw)?.placeholder ?? n.raw).length
              : (n.t === 'bold' ? 4 : 2) + n.children.reduce((s, c) => s + editLen(c), 0)
      caret = line.marker.length + displayToEdit(parseInline(line.text), pre.toString().length, editLen, labelOf)
    }
    startEdit(i, caret)
  }

  const renderNodes = (nodes: Node[]): ReactNode =>
    nodes.map((n, i) => {
      if (n.t === 'text') return <span key={i}>{n.text}</span>
      if (n.t === 'bold') return <strong key={i} className="font-semibold">{renderNodes(n.children)}</strong>
      if (n.t === 'italic') return <em key={i}>{renderNodes(n.children)}</em>
      if (n.t === 'code')
        return (
          <code key={i} className="px-1 py-0.5 rounded bg-zinc-100 font-mono text-[13px] font-normal text-zinc-800">
            {n.text}
          </code>
        )
      if (n.t !== 'ref') return null
      const info = resolveRef(n.kind, n.id)
      const Icon = REF_ICON[n.kind]
      return (
        <span
          key={i}
          data-ref-link={info.onClick ? '' : undefined}
          onClick={info.onClick}
          title={info.valid ? undefined : 'Referência não encontrada'}
          className={`inline-flex items-center gap-1.5 px-2 mx-0.5 rounded-lg text-[13px] leading-5 font-medium border align-baseline ${
            info.valid ? 'bg-white text-zinc-950 border-black/10 shadow-[0_1px_2px_rgba(0,0,0,0.05)]' : 'bg-red-50 text-red-700 border-red-200'
          } ${info.onClick ? 'cursor-pointer hover:bg-zinc-50' : ''}`}
        >
          <Icon className="w-3 h-3 text-zinc-600 flex-shrink-0" />
          {info.label}
        </span>
      )
    })

  const levelOf = (indent: string) => Math.min(6, Math.floor(indent.replace(/\t/g, '  ').length / 2))

  return (
    <div
      ref={rootRef}
      className={`min-h-[340px] text-[15px] leading-6 text-zinc-950 ${readOnly ? '' : 'cursor-text'}`}
      onClick={(ev) => {
        // Clique abaixo do texto: cursor no fim da última linha.
        if (ev.target === ev.currentTarget) startEdit(lines.length - 1, 'end')
      }}
    >
      {lines.map((raw, i) => {
        const line = splitLine(raw)
        const pad = { paddingLeft: levelOf(line.indent) * 20 + (line.kind === 'bullet' || line.kind === 'number' ? 4 : 0) }

        if (editing?.line === i) {
          return (
            <div key={i} style={{ paddingLeft: levelOf(editing.indent) * 20 }} className="py-[3px]">
              <textarea
                ref={areaRef}
                rows={1}
                value={editing.value}
                spellCheck={false}
                aria-label={`Linha ${i + 1} do conteúdo`}
                placeholder={lines.length === 1 ? 'Escreva as instruções. Digite / para inserir uma ferramenta ou outro procedimento.' : ''}
                onChange={(e) => onInput(e.currentTarget)}
                onKeyDown={onKeyDown}
                onBlur={() => setEditing(null)}
                className="block w-full resize-none bg-zinc-50 rounded-md -mx-1.5 px-1.5 text-[15px] leading-6 text-zinc-950 placeholder:text-zinc-400 focus:outline-none [field-sizing:content]"
              />
            </div>
          )
        }

        if (line.kind === 'blank') {
          return <div key={i} className={lines.length === 1 ? 'h-8' : 'h-3'} onClick={(ev) => clickLine(ev, i)} />
        }
        const body = <span data-body>{renderNodes(parseInline(line.text))}</span>
        if (line.kind === 'h1' || line.kind === 'h2' || line.kind === 'h3') {
          const cls = { h1: 'text-xl pt-3', h2: 'text-lg pt-2', h3: 'text-base pt-1.5' }[line.kind]
          return (
            <div key={i} role="heading" aria-level={Number(line.kind[1]) + 1} style={pad} className={`font-semibold ${cls} pb-[3px]`} onClick={(ev) => clickLine(ev, i)}>
              {body}
            </div>
          )
        }
        if (line.kind === 'bullet' || line.kind === 'number') {
          return (
            <div key={i} style={pad} className="flex items-start gap-2 py-[3px]" onClick={(ev) => clickLine(ev, i)}>
              <span className="flex-shrink-0 tabular-nums select-none">{line.kind === 'bullet' ? '•' : line.marker.trim()}</span>
              <div className="flex-1 min-w-0">{body}</div>
            </div>
          )
        }
        return (
          <div key={i} style={pad} className="py-[3px]" onClick={(ev) => clickLine(ev, i)}>
            {body}
          </div>
        )
      })}
    </div>
  )
}
