import { motion, useReducedMotion } from 'motion/react'

export const BRAND_NAME = 'Inexx Agents'

// As iniciais formam a marca curta "IA" e nunca somem; as demais letras recolhem para dentro
// delas, uma a uma, quando a barra lateral fecha — e voltam em sequência quando ela abre.
const LETTERS = BRAND_NAME.split('')
const MARK = new Set([0, BRAND_NAME.indexOf('A')])
const HIDEABLE = LETTERS.map((_, i) => i).filter((i) => !MARK.has(i))

interface BrandLogoProps {
  /** true mostra só "IA". */
  collapsed?: boolean
  /** Tamanho da letra em px. */
  size?: number
  className?: string
}

export default function BrandLogo({ collapsed = false, size = 16, className = '' }: BrandLogoProps) {
  const reduceMotion = useReducedMotion()

  return (
    <span
      role="img"
      aria-label={BRAND_NAME}
      className={`inline-flex items-baseline whitespace-nowrap select-none text-zinc-950 leading-[1.3] ${className}`}
      style={{ fontSize: size, letterSpacing: '-0.025em' }}
    >
      {LETTERS.map((ch, i) => {
        if (MARK.has(i)) {
          return (
            <span key={i} aria-hidden="true" className="font-extrabold">
              {ch}
            </span>
          )
        }
        const order = HIDEABLE.indexOf(i)
        // Ao abrir, as letras surgem da esquerda para a direita; ao fechar, somem na ordem inversa.
        const delay = reduceMotion ? 0 : (collapsed ? HIDEABLE.length - 1 - order : order) * 0.014
        return (
          <motion.span
            key={i}
            aria-hidden="true"
            // Corta só na horizontal (para a letra sumir ao recolher); na vertical fica livre,
            // senão as descendentes de "g" e de "x" são aparadas.
            className="inline-block [overflow-x:clip] [overflow-y:visible] font-semibold"
            initial={false}
            animate={
              collapsed
                ? { width: 0, opacity: 0, x: -size * 0.3 }
                : { width: 'auto', opacity: 1, x: 0 }
            }
            transition={
              reduceMotion
                ? { duration: 0 }
                : { duration: 0.16, delay, ease: [0.4, 0, 0.2, 1] }
            }
          >
            {ch === ' ' ? ' ' : ch}
          </motion.span>
        )
      })}
    </span>
  )
}
