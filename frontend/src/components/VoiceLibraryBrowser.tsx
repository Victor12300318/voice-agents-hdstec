import { useEffect, useMemo, useRef, useState } from 'react'
import { Play, Search, Square } from 'lucide-react'
import { api, type LibraryVoice, type VoiceLibraryResponse } from '../api'

const PAGE_SIZE = 60

const GENDER_LABEL: Record<string, string> = { female: 'Feminina', male: 'Masculina' }
const PITCH_LABEL: Record<string, string> = { low: 'Grave', medium: 'Médio', high: 'Agudo' }
const CONTEXT_LABEL: Record<string, string> = {
  'Enterprise Agent': 'Atendimento e empresas',
  'Content & Media': 'Conteúdo e mídia',
  'Conversational / Edu': 'Conversa e educação',
  'Growth & Marketing': 'Marketing e vendas',
  'Wellness & Culture': 'Bem-estar e cultura',
  'Entertainment & Gaming': 'Entretenimento e jogos',
}

const languageNames = (() => {
  try {
    return new Intl.DisplayNames(['pt-BR'], { type: 'language' })
  } catch {
    return null
  }
})()

/** "pt-BR" -> "Português (Brasil)". Cai no próprio código se o navegador não souber o nome. */
export function languageLabel(code: string): string {
  let name = code
  try {
    name = languageNames?.of(code) || code
  } catch {
    name = code
  }
  return name.charAt(0).toUpperCase() + name.slice(1)
}

export function voiceTraits(v: LibraryVoice): string {
  return [GENDER_LABEL[v.gender || ''], PITCH_LABEL[v.pitch || '']].filter(Boolean).join(' · ')
}

type Props = {
  provider: string
  /** Idioma do agente: é o filtro inicial. */
  agentLanguage: string
  selectedVoice: string
  onSelect: (voice: LibraryVoice) => void
  onPreview: (voiceId: string) => void
  previewingVoiceId: string | null
  loadingVoiceId: string | null
}

/** Busca na biblioteca de vozes do provider, com filtros por idioma, gênero, tom e uso indicado. */
export default function VoiceLibraryBrowser({
  provider,
  agentLanguage,
  selectedVoice,
  onSelect,
  onPreview,
  previewingVoiceId,
  loadingVoiceId,
}: Props) {
  const [language, setLanguage] = useState(agentLanguage || 'pt-BR')
  const [gender, setGender] = useState('')
  const [pitch, setPitch] = useState('')
  const [context, setContext] = useState('')
  const [search, setSearch] = useState('')
  const [query, setQuery] = useState('')
  const [data, setData] = useState<VoiceLibraryResponse | null>(null)
  const [voices, setVoices] = useState<LibraryVoice[]>([])
  const [loading, setLoading] = useState(false)
  const [error, setError] = useState('')
  const [reload, setReload] = useState(0)
  const requestRef = useRef(0)

  // A busca espera o usuário parar de digitar.
  useEffect(() => {
    const id = window.setTimeout(() => setQuery(search.trim()), 250)
    return () => window.clearTimeout(id)
  }, [search])

  const load = async (offset: number) => {
    const request = ++requestRef.current
    setLoading(true)
    try {
      const params = new URLSearchParams({ provider, limit: String(PAGE_SIZE), offset: String(offset) })
      if (language) params.set('language', language)
      if (gender) params.set('gender', gender)
      if (pitch) params.set('pitch', pitch)
      if (context) params.set('context', context)
      if (query) params.set('q', query)
      const res = await api<VoiceLibraryResponse>(`/api/voices/library?${params}`)
      if (request !== requestRef.current) return // chegou uma busca mais nova
      setData(res)
      setVoices((prev) => (offset === 0 ? res.voices : [...prev, ...res.voices]))
      setError('')
    } catch (e) {
      if (request !== requestRef.current) return
      setError((e as Error).message || 'Não foi possível carregar as vozes.')
    } finally {
      if (request === requestRef.current) setLoading(false)
    }
  }

  useEffect(() => {
    load(0)
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [provider, language, gender, pitch, context, query, reload])

  // Trocar de idioma pode deixar um filtro sem nenhuma voz; nesse caso ele é desfeito.
  useEffect(() => {
    if (!data) return
    if (gender && !data.facets.genders.some((f) => f.id === gender)) setGender('')
    if (pitch && !data.facets.pitches.some((f) => f.id === pitch)) setPitch('')
    if (context && !data.facets.contexts.some((f) => f.id === context)) setContext('')
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [data])

  const languageOptions = useMemo(() => {
    const all = data?.facets.languages || []
    const mine = (agentLanguage || '').toLowerCase()
    // Primeiro o idioma do agente e suas variantes; depois os demais, por nome.
    const isMine = (id: string) => id.toLowerCase() === mine || id.toLowerCase().startsWith(mine.split('-')[0] + '-')
    return [...all].sort((a, b) => {
      const am = isMine(a.id) ? 0 : 1
      const bm = isMine(b.id) ? 0 : 1
      if (am !== bm) return am - bm
      if (am === 0 && a.id.toLowerCase() === mine) return -1
      if (bm === 0 && b.id.toLowerCase() === mine) return 1
      return languageLabel(a.id).localeCompare(languageLabel(b.id), 'pt-BR')
    })
  }, [data, agentLanguage])

  const hasFilters = Boolean(gender || pitch || context || search)
  const selectClass =
    'min-w-0 px-2.5 py-1.5 bg-white border border-zinc-200 rounded-lg text-[11px] text-zinc-800 focus:outline-none focus:border-zinc-400 cursor-pointer'

  return (
    <div className="h-full flex flex-col overflow-hidden text-xs">
      <div className="px-6 py-3 border-b border-zinc-100 space-y-2 flex-shrink-0 bg-white">
        <div className="relative">
          <Search className="w-3.5 h-3.5 text-zinc-400 absolute left-3 top-1/2 -translate-y-1/2" />
          <input
            type="search"
            value={search}
            onChange={(e) => setSearch(e.target.value)}
            placeholder="Buscar voz (ex.: feminina grave, atendimento)…"
            aria-label="Buscar voz"
            className="w-full pl-8 pr-3 py-2 bg-zinc-50 border border-zinc-200 rounded-xl text-xs text-zinc-900 focus:outline-none focus:bg-white focus:border-zinc-400"
          />
        </div>
        <div className="grid grid-cols-2 gap-2">
          <select
            value={language}
            onChange={(e) => setLanguage(e.target.value)}
            aria-label="Idioma da voz"
            className={`${selectClass} col-span-2`}
          >
            <option value="">Todos os idiomas</option>
            {/* O idioma do agente aparece mesmo antes de a lista de idiomas chegar. */}
            {language && !languageOptions.some((l) => l.id === language) && (
              <option value={language}>{languageLabel(language)}</option>
            )}
            {languageOptions.map((l) => (
              <option key={l.id} value={l.id}>
                {languageLabel(l.id)} ({l.count})
              </option>
            ))}
          </select>
          <select value={gender} onChange={(e) => setGender(e.target.value)} aria-label="Gênero" className={selectClass}>
            <option value="">Qualquer gênero</option>
            {(data?.facets.genders || []).map((f) => (
              <option key={f.id} value={f.id}>
                {GENDER_LABEL[f.id] || f.id} ({f.count})
              </option>
            ))}
          </select>
          <select value={pitch} onChange={(e) => setPitch(e.target.value)} aria-label="Tom de voz" className={selectClass}>
            <option value="">Qualquer tom</option>
            {(data?.facets.pitches || []).map((f) => (
              <option key={f.id} value={f.id}>
                {PITCH_LABEL[f.id] || f.id} ({f.count})
              </option>
            ))}
          </select>
          <select
            value={context}
            onChange={(e) => setContext(e.target.value)}
            aria-label="Uso indicado"
            className={`${selectClass} col-span-2`}
          >
            <option value="">Qualquer uso indicado</option>
            {(data?.facets.contexts || []).map((f) => (
              <option key={f.id} value={f.id}>
                {CONTEXT_LABEL[f.id] || f.id} ({f.count})
              </option>
            ))}
          </select>
        </div>
        <div className="flex items-center justify-between text-[11px] text-zinc-500">
          <span aria-live="polite">
            {loading && voices.length === 0
              ? 'Buscando vozes…'
              : data
                ? `${data.total} ${data.total === 1 ? 'voz' : 'vozes'}`
                : ''}
          </span>
          {hasFilters && (
            <button
              type="button"
              onClick={() => {
                setGender('')
                setPitch('')
                setContext('')
                setSearch('')
              }}
              className="font-medium text-zinc-700 hover:text-zinc-900 underline underline-offset-2 cursor-pointer"
            >
              Limpar filtros
            </button>
          )}
        </div>
      </div>

      <div className="flex-1 overflow-y-auto overscroll-contain px-6 py-4 space-y-2.5">
        {error && (
          <div className="p-3 rounded-xl border border-red-200 bg-red-50 text-red-700 flex items-center justify-between gap-3">
            <span>{error}</span>
            <button type="button" onClick={() => setReload((n) => n + 1)} className="font-semibold underline cursor-pointer">
              Tentar de novo
            </button>
          </div>
        )}
        {data && !data.loaded && !error && (
          <div className="p-3 rounded-xl border border-amber-200 bg-amber-50 text-amber-900 flex items-center justify-between gap-3">
            <span>A biblioteca de vozes ainda está sendo carregada do provedor.</span>
            <button type="button" onClick={() => setReload((n) => n + 1)} className="font-semibold underline cursor-pointer">
              Atualizar
            </button>
          </div>
        )}
        {data?.loaded && !loading && voices.length === 0 && !error && (
          <p className="py-8 text-center text-zinc-500 leading-relaxed">
            Nenhuma voz com esses filtros.
            <br />
            Tente outro idioma ou limpe os filtros.
          </p>
        )}

        {voices.map((v) => {
          const isSelected = selectedVoice.toLowerCase() === v.id.toLowerCase()
          const isPlaying = previewingVoiceId === v.id
          const isLoading = loadingVoiceId === v.id
          const traits = voiceTraits(v)
          return (
            <div
              key={v.id}
              role="button"
              tabIndex={0}
              aria-pressed={isSelected}
              onClick={() => onSelect(v)}
              onKeyDown={(e) => {
                if (e.key === 'Enter' || e.key === ' ') {
                  e.preventDefault()
                  onSelect(v)
                }
              }}
              className={`p-3.5 rounded-2xl border cursor-pointer flex items-start justify-between gap-3 transition-all focus:outline-none focus-visible:ring-2 focus-visible:ring-zinc-400 ${
                isSelected
                  ? 'border-zinc-900 bg-zinc-50 ring-1 ring-zinc-900'
                  : 'border-zinc-200 hover:border-zinc-300 bg-white hover:bg-zinc-50/50'
              }`}
            >
              <div className="min-w-0 space-y-1">
                <div className="flex items-center gap-2 flex-wrap">
                  <span className="font-semibold text-zinc-900">{v.name}</span>
                  {traits && (
                    <span className="px-1.5 py-0.5 rounded-md bg-zinc-100 text-zinc-700 text-[10px] font-medium">{traits}</span>
                  )}
                  {!language && (
                    <span className="px-1.5 py-0.5 rounded-md bg-zinc-100 text-zinc-700 text-[10px] font-medium">
                      {languageLabel(v.language)}
                    </span>
                  )}
                </div>
                {v.persona && <div className="text-[11px] text-zinc-600 leading-snug">{v.persona}</div>}
                {v.description && <div className="text-[11px] text-zinc-500 leading-snug line-clamp-2">{v.description}</div>}
                <div className="text-[10px] text-zinc-400 font-mono truncate">{v.id}</div>
              </div>

              <div className="flex items-center gap-2 flex-shrink-0">
                {isSelected && (
                  <span className="px-2 py-0.5 rounded-md bg-zinc-900 text-white text-[10px] font-semibold">Primário</span>
                )}
                <button
                  type="button"
                  onClick={(e) => {
                    e.stopPropagation()
                    onPreview(v.id)
                  }}
                  title={isPlaying ? 'Parar amostra' : `Ouvir amostra da voz ${v.name}`}
                  aria-label={isPlaying ? 'Parar amostra' : `Ouvir amostra da voz ${v.name}`}
                  className={`w-8 h-8 rounded-xl border flex items-center justify-center transition-all cursor-pointer ${
                    isPlaying || isLoading
                      ? 'bg-zinc-900 border-zinc-900 text-white'
                      : 'bg-white border-zinc-200 text-zinc-700 hover:bg-zinc-100 hover:border-zinc-300'
                  }`}
                >
                  {isLoading ? (
                    <span className="w-3.5 h-3.5 rounded-full border-2 border-white border-t-transparent animate-spin" />
                  ) : isPlaying ? (
                    <Square className="w-3 h-3 fill-current" />
                  ) : (
                    <Play className="w-3.5 h-3.5 fill-current ml-0.5" />
                  )}
                </button>
              </div>
            </div>
          )
        })}

        {data && voices.length < data.total && (
          <button
            type="button"
            disabled={loading}
            onClick={() => load(voices.length)}
            className="w-full py-2 rounded-xl border border-zinc-200 text-zinc-700 font-medium hover:bg-zinc-50 disabled:opacity-50 cursor-pointer"
          >
            {loading ? 'Carregando…' : `Mostrar mais (${data.total - voices.length} restantes)`}
          </button>
        )}
      </div>
    </div>
  )
}
