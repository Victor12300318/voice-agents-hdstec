import { useEffect, useRef, useState } from 'react'
import { Plus, ThumbsDown, ThumbsUp, X } from 'lucide-react'
import { api, type ConversationReviewData } from '../api'

interface ConversationReviewProps {
  conversationId: string
  value?: ConversationReviewData
  onSaved: (review: ConversationReviewData) => void
}

const EMPTY: ConversationReviewData = { tags: [], rating: '', comment: '' }

// Revisão humana da conversa: tags, avaliação (boa / ruim) e comentário. Cada mudança é salva
// na hora; o comentário é salvo ao sair do campo.
export default function ConversationReview({ conversationId, value, onSaved }: ConversationReviewProps) {
  const [review, setReview] = useState<ConversationReviewData>(value || EMPTY)
  const [adding, setAdding] = useState(false)
  const [newTag, setNewTag] = useState('')
  const [error, setError] = useState('')
  const [saving, setSaving] = useState(false)
  const inputRef = useRef<HTMLInputElement | null>(null)

  useEffect(() => {
    setReview(value || EMPTY)
    setAdding(false)
    setNewTag('')
    setError('')
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [conversationId])

  useEffect(() => {
    if (adding) inputRef.current?.focus()
  }, [adding])

  const save = async (next: ConversationReviewData) => {
    const previous = review
    setReview(next)
    setSaving(true)
    setError('')
    try {
      const res = await api<{ review: ConversationReviewData }>(`/api/conversations/${conversationId}/review`, {
        method: 'PUT',
        body: JSON.stringify({ tags: next.tags, rating: next.rating, comment: next.comment }),
      })
      setReview(res.review)
      onSaved(res.review)
    } catch (e: any) {
      setReview(previous)
      setError(e?.message || 'não foi possível salvar')
    } finally {
      setSaving(false)
    }
  }

  const commitTag = () => {
    const tag = newTag.trim().replace(/\s+/g, ' ')
    setNewTag('')
    setAdding(false)
    if (!tag) return
    if (review.tags.some((t) => t.toLowerCase() === tag.toLowerCase())) return
    save({ ...review, tags: [...review.tags, tag] })
  }

  const chip =
    'inline-flex items-center gap-1 h-6 px-2 rounded-lg border border-black/10 bg-white text-xs font-medium text-zinc-950'
  const ratingBtn = (active: boolean, tone: string) =>
    `inline-flex items-center gap-1.5 h-6 px-2 rounded-lg border text-xs font-medium transition-colors duration-75 cursor-pointer focus:outline-none focus-visible:ring-2 focus-visible:ring-zinc-900/20 ${
      active ? tone : 'border-black/10 bg-white text-zinc-950 hover:bg-zinc-50'
    }`

  return (
    <div className="space-y-3">
      <div className="flex flex-wrap items-center gap-1.5">
        {review.tags.map((tag) => (
          <span key={tag} className={chip}>
            {tag}
            <button
              type="button"
              onClick={() => save({ ...review, tags: review.tags.filter((t) => t !== tag) })}
              aria-label={`Remover tag ${tag}`}
              className="-mr-1 p-0.5 rounded text-zinc-400 hover:text-zinc-950 cursor-pointer"
            >
              <X className="w-3 h-3" />
            </button>
          </span>
        ))}

        {adding ? (
          <input
            ref={inputRef}
            type="text"
            value={newTag}
            maxLength={40}
            aria-label="Nova tag"
            placeholder="Nome da tag"
            onChange={(e) => setNewTag(e.target.value)}
            onBlur={commitTag}
            onKeyDown={(e) => {
              if (e.key === 'Enter') {
                e.preventDefault()
                commitTag()
              } else if (e.key === 'Escape') {
                e.stopPropagation()
                setNewTag('')
                setAdding(false)
              }
            }}
            className="h-6 w-36 px-2 rounded-lg border border-zinc-400 bg-white text-xs text-zinc-950 placeholder-zinc-400 focus:outline-none"
          />
        ) : (
          review.tags.length < 10 && (
            <button type="button" onClick={() => setAdding(true)} className={`${chip} hover:bg-zinc-50 transition-colors duration-75 cursor-pointer`}>
              <Plus className="w-3 h-3" /> Adicionar tag
            </button>
          )
        )}

        <span className="mx-1 h-4 w-px bg-black/10" aria-hidden="true" />

        <button
          type="button"
          aria-pressed={review.rating === 'good'}
          onClick={() => save({ ...review, rating: review.rating === 'good' ? '' : 'good' })}
          className={ratingBtn(review.rating === 'good', 'border-emerald-200 bg-emerald-50 text-emerald-700')}
        >
          <ThumbsUp className="w-3 h-3" /> Boa
        </button>
        <button
          type="button"
          aria-pressed={review.rating === 'bad'}
          onClick={() => save({ ...review, rating: review.rating === 'bad' ? '' : 'bad' })}
          className={ratingBtn(review.rating === 'bad', 'border-red-200 bg-red-50 text-red-700')}
        >
          <ThumbsDown className="w-3 h-3" /> Ruim
        </button>
        {saving && <span className="text-[11px] text-zinc-400">Salvando…</span>}
      </div>

      {(review.rating || review.comment) && (
        <textarea
          value={review.comment}
          maxLength={1000}
          rows={2}
          aria-label="Comentário sobre a conversa"
          placeholder="Comentário (opcional): o que foi bom ou o que precisa melhorar"
          onChange={(e) => setReview({ ...review, comment: e.target.value })}
          onBlur={() => {
            if ((value?.comment || '') !== review.comment.trim()) save({ ...review, comment: review.comment.trim() })
          }}
          className="w-full px-3 py-2 rounded-[10px] border border-black/10 bg-white text-[13px] leading-relaxed text-zinc-950 placeholder-zinc-400 transition-colors duration-75 focus:outline-none focus:border-zinc-400 [field-sizing:content] min-h-14"
          style={{ resize: 'none' }}
        />
      )}

      {error && (
        <p role="alert" className="text-xs text-red-600">
          Não foi possível salvar a revisão: {error}
        </p>
      )}
    </div>
  )
}
