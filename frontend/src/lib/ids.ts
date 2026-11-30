// IDs com prefixo (tool_…, agent_…, conv_…): a API devolve nesse formato e aceita também o UUID
// antigo. Links antigos trazem UUID na URL; para comparar com o que a API devolveu, convertemos
// para o formato novo (base32 dos 16 bytes do UUID, igual ao backend).

export type IdKind = 'agent' | 'tool' | 'conv' | 'proc' | 'kb' | 'kbdoc' | 'phnum' | 'secret' | 'authconn'

const UUID_RE = /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/
const ALPHABET = 'abcdefghijklmnopqrstuvwxyz234567'

/** Converte um UUID para o ID com prefixo. Qualquer outro valor volta como veio. */
export function toPrefixedId<T extends string | null | undefined>(kind: IdKind, id: T): T {
  if (!id || !UUID_RE.test(id)) return id
  const hex = id.replace(/-/g, '')
  let bits = ''
  for (let i = 0; i < hex.length; i++) bits += parseInt(hex[i], 16).toString(2).padStart(4, '0')
  bits += '00' // 128 bits viram 26 grupos de 5
  let out = ''
  for (let i = 0; i < bits.length; i += 5) out += ALPHABET[parseInt(bits.slice(i, i + 5), 2)]
  return `${kind}_${out}` as T
}

const PREFIXED_RE = /^[a-z]+_([a-z2-7]{26})$/

/** Converte um ID com prefixo para o UUID, que é o que webhooks e variáveis recebem. */
export function toUuid<T extends string | null | undefined>(id: T): T {
  const m = id ? PREFIXED_RE.exec(id) : null
  if (!m) return id
  let bits = ''
  for (const ch of m[1]) bits += ALPHABET.indexOf(ch).toString(2).padStart(5, '0')
  let hex = ''
  for (let i = 0; i < 128; i += 4) hex += parseInt(bits.slice(i, i + 4), 2).toString(16)
  return `${hex.slice(0, 8)}-${hex.slice(8, 12)}-${hex.slice(12, 16)}-${hex.slice(16, 20)}-${hex.slice(20)}` as T
}
