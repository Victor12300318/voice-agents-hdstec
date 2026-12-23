// Monta a transcrição (bolhas e marcadores) a partir dos eventos de uma conversa.
// Usada pela conversa gravada e pela chamada ao vivo: os dois mostram exatamente a mesma coisa.

export type TimelineItem =
  | {
      kind: 'message'
      id: string
      role: 'agent' | 'caller'
      speaker: string
      timeStr: string
      relTimeStr: string
      text: string
      trailingSpace?: boolean
      atSecs: number
      latencyMs?: number
      hadTool?: boolean
    }
  | {
      kind: 'badge'
      id: string
      badgeType: 'procedure' | 'tool' | 'transfer' | 'interruption' | 'guardian' | 'operator'
      timeStr: string
      relTimeStr: string
      label: string
    }

/** Evento mínimo que a transcrição precisa (vale para o armazenado e para o ao vivo). */
export interface TimelineEvent {
  id: string | number
  type: string
  payload: any
  created_at: string
}

const STANDALONE_PT_WORDS = new Set([
  'a', 'as', 'o', 'os', 'um', 'uma', 'de', 'da', 'do', 'das', 'dos', 'em', 'na', 'no', 'nas', 'nos',
  'por', 'para', 'pra', 'pro', 'com', 'sem', 'sob', 'sobre', 'que', 'se', 'mas', 'ou', 'e', 'é',
  'não', 'sim', 'já', 'só', 'mais', 'bem', 'bom', 'boa', 'muito', 'como', 'quando', 'onde',
  'eu', 'tu', 'ele', 'ela', 'nós', 'você', 'vocês', 'eles', 'elas', 'me', 'te', 'se', 'lhe', 'nos',
  'meu', 'minha', 'seu', 'sua', 'seus', 'suas', 'esse', 'essa', 'isso', 'este', 'esta', 'isto',
  'hoje', 'agora', 'então', 'lá', 'aqui', 'aí', 'ali', 'vou', 'vai', 'foi', 'são', 'está', 'tá',
  'tem', 'ter', 'falar', 'internet', 'dados', 'confirmados', 'encontra', 'saber', 'plano', 'gigas',
])

function appendTranscriptFragment(
  existing: string,
  fragment: string,
  hasSpaceBoundary = true,
): string {
  const prev = existing.trimEnd()
  const next = fragment.trim()
  if (!prev) return next
  if (!next) return prev
  // Se o novo fragmento começa com pontuação, cola sem espaço extra
  if (/^[.,!?;:)\]]/.test(next)) {
    return `${prev}${next}`
  }
  if (hasSpaceBoundary) {
    return `${prev} ${next}`
  }
  const lastWordMatch = prev.match(/([a-záàâãéêíóôõúçA-ZÁÀÂÃÉÊÍÓÔÕÚÇ]+)$/)
  const firstWordMatch = next.match(/^([a-záàâãéêíóôõúçA-ZÁÀÂÃÉÊÍÓÔÕÚÇ]+)/)
  if (lastWordMatch && firstWordMatch) {
    const lw = lastWordMatch[1].toLowerCase()
    const fw = firstWordMatch[1].toLowerCase()
    if (STANDALONE_PT_WORDS.has(lw) || STANDALONE_PT_WORDS.has(fw)) {
      return `${prev} ${next}`
    }
  }
  // Se o delta do modelo veio sem espaço nos dois lados e continua uma sub-palavra (ex: "gentile" + "za")
  if (
    /[a-záàâãéêíóôõúçA-ZÁÀÂÃÉÊÍÓÔÕÚÇ]$/.test(prev) &&
    /^[a-záàâãéêíóôõúç]/.test(next)
  ) {
    return `${prev}${next}`
  }
  return `${prev} ${next}`
}

export function formatRelativeTime(startIso: string, currentIso: string): string {
  const s = new Date(startIso).getTime()
  const c = new Date(currentIso).getTime()
  if (isNaN(s) || isNaN(c) || c < s) return '0:00'
  const totalSecs = Math.floor((c - s) / 1000)
  const mins = Math.floor(totalSecs / 60)
  const secs = String(totalSecs % 60).padStart(2, '0')
  return `${mins}:${secs}`
}

export const ENDED_REASONS: Record<string, string> = {
  caller_hangup: 'Cliente desligou',
  agent_ended: 'Agente encerrou',
  transferred: 'Transferida',
  max_duration: 'Duração máxima atingida',
  voicemail_detected: 'Caixa postal detectada',
  caller_silent: 'Cliente em silêncio',
  provider_error: 'Erro do provedor de voz',
  initiation_failed: 'Falha ao iniciar',
  internal_error: 'Erro interno',
  guardian_hallucination_stop: 'Encerrada pelo Guardião',
  server_restart: 'Interrompida por reinício do servidor',
  operator_ended: 'Encerrada pelo operador',
}

export function buildTimeline(
  events: TimelineEvent[] | null | undefined,
  startedAt: string,
  agentName: string,
): TimelineItem[] {
  const items: TimelineItem[] = []
  let currentAgentName = agentName
  let forceNewBubble = false
  let pendingLatency: { ms: number; tool: boolean } | null = null

  for (const ev of events || []) {
    const timeStr = new Date(ev.created_at).toLocaleTimeString('pt-BR')
    const relTimeStr = formatRelativeTime(startedAt, ev.created_at)
    const p = ev.payload || {}

    if (ev.type === 'response_latency') {
      // A latência é registrada no primeiro áudio da resposta: pertence à fala do agente
      // em andamento ou, se ela ainda não começou a ser transcrita, à próxima.
      const ms = Number(p.latency_ms)
      const last = items[items.length - 1]
      if (!isFinite(ms)) continue
      if (last && last.kind === 'message' && last.role === 'agent' && last.latencyMs === undefined && !forceNewBubble) {
        last.latencyMs = ms
        last.hadTool = Boolean(p.had_tool_call)
      } else {
        pendingLatency = { ms, tool: Boolean(p.had_tool_call) }
      }
      continue
    }

    if (ev.type === 'turn_complete') {
      forceNewBubble = true
      continue
    }

    if (ev.type === 'caller_transcript' || ev.type === 'agent_transcript') {
      const role: 'caller' | 'agent' = ev.type === 'caller_transcript' ? 'caller' : 'agent'
      const rawOrig = String(p.text || '')
      const hasLeadingSpace = /^\s/.test(rawOrig)
      const hasTrailingSpace = /\s$/.test(rawOrig)
      const rawText = rawOrig.trim()
      if (!rawText) {
        const prevItem = items[items.length - 1]
        if (prevItem && prevItem.kind === 'message' && prevItem.role === role) {
          prevItem.trailingSpace = true
        }
        continue
      }
      if (
        role === 'agent' &&
        (/call has been terminated|call is terminated|ending the call/i.test(rawText) ||
          rawText.includes('**') ||
          rawText.includes('*   '))
      ) {
        continue
      }

      const speaker = role === 'caller' ? 'Cliente (Caller)' : currentAgentName
      const last = items[items.length - 1]

      if (
        !forceNewBubble &&
        last &&
        last.kind === 'message' &&
        last.role === role &&
        last.speaker === speaker
      ) {
        const boundary = Boolean(last.trailingSpace || hasLeadingSpace)
        last.text = appendTranscriptFragment(last.text, rawText, boundary)
        last.trailingSpace = hasTrailingSpace
      } else {
        items.push({
          kind: 'message',
          id: String(ev.id),
          role,
          speaker,
          timeStr,
          relTimeStr,
          text: rawText,
          trailingSpace: hasTrailingSpace,
          atSecs: Math.max(0, (new Date(ev.created_at).getTime() - new Date(startedAt).getTime()) / 1000),
          ...(role === 'agent' && pendingLatency
            ? { latencyMs: pendingLatency.ms, hadTool: pendingLatency.tool }
            : {}),
        })
        if (role === 'agent') pendingLatency = null
        forceNewBubble = false
      }
      continue
    }

    if (ev.type === 'procedure_activated' || ev.type === 'skill_activated') {
      forceNewBubble = true
      items.push({
        kind: 'badge',
        id: String(ev.id),
        badgeType: 'procedure',
        timeStr,
        relTimeStr,
        label: `Procedimento ativado: ${p.name || ''}`,
      })
      continue
    }

    if (ev.type === 'transfer_to_agent') {
      forceNewBubble = true
      if (p.to_agent_name) {
        currentAgentName = String(p.to_agent_name)
      }
      items.push({
        kind: 'badge',
        id: String(ev.id),
        badgeType: 'transfer',
        timeStr,
        relTimeStr,
        label: `Conversa transferida para ${p.to_agent_name || 'outro agente'}`,
      })
      continue
    }

    // Comando de um operador (encerrar ou transferir) sobre a chamada ao vivo.
    if (ev.type === 'monitor_command') {
      forceNewBubble = true
      const who = p.actor?.type === 'token' ? `por token de API ${p.actor?.name || ''}` : `pelo operador ${p.actor?.name || ''}`
      const dest = p.parameters?.destination ? String(p.parameters.destination) : ''
      const target = dest ? `${dest}${p.parameters?.label ? ` (${p.parameters.label})` : ''}` : 'outro número'
      const isEnd = p.command === 'end_call'
      let label: string
      if (p.status === 'failed') {
        label = `${isEnd ? 'Encerramento' : 'Transferência'} ${who} não concluíd${isEnd ? 'o' : 'a'}${p.error ? `: ${p.error}` : ''}`
      } else if (isEnd) {
        label = `Chamada encerrada ${who}`
      } else {
        label = `Transferida ${who} para ${target}`
      }
      items.push({
        kind: 'badge',
        id: String(ev.id),
        badgeType: p.status === 'failed' ? 'guardian' : isEnd ? 'operator' : 'transfer',
        timeStr,
        relTimeStr,
        label: label.replace(/\s+/g, ' ').trim(),
      })
      continue
    }

    if (ev.type === 'tool_call') {
      forceNewBubble = true
      items.push({
        kind: 'badge',
        id: String(ev.id),
        badgeType: 'tool',
        timeStr,
        relTimeStr,
        label: `Ferramenta acionada: ${p.name || ''}`,
      })
      continue
    }

    if (ev.type === 'mcp_connected') {
      items.push({
        kind: 'badge',
        id: String(ev.id),
        badgeType: 'tool',
        timeStr,
        relTimeStr,
        label: `MCP conectado (${p.tool_name || 'MCP'} • ${p.transport || ''}): ${p.tool_count ?? 0} ferramenta(s)`,
      })
      continue
    }

    if (ev.type === 'mcp_connection_error') {
      items.push({
        kind: 'badge',
        id: String(ev.id),
        badgeType: 'guardian',
        timeStr,
        relTimeStr,
        label: `Falha ao conectar MCP (${p.tool_name || 'MCP'}): ${p.error || 'erro desconhecido'}`,
      })
      continue
    }

    if (ev.type === 'interruption') {
      forceNewBubble = true
      items.push({
        kind: 'badge',
        id: String(ev.id),
        badgeType: 'interruption',
        timeStr,
        relTimeStr,
        label: 'Interrupção do cliente (barge-in)',
      })
      continue
    }

    if (ev.type === 'guardian_alert') {
      forceNewBubble = true
      let label = `Guardião Jev: ${p.reason || 'Alerta detectado'}`
      if (p.kind === 'voicemail') {
        const pct = Math.round(Number(p.is_voicemail ?? 0.99) * 100)
        label = `Guardião Jev: Caixa Postal detectada (${pct}%) — Chamada encerrada na hora`
      } else if (p.kind === 'hallucination') {
        const pct = Math.round(Number(p.agent_hallucinating ?? 0.85) * 100)
        const act =
          p.action === 'hangup'
            ? 'Chamada encerrada por segurança'
            : 'Correção injetada em tempo real'
        label = `Guardião Jev: Alucinação detectada (${pct}%) — ${act}`
      } else if (p.kind === 'talking_to_self') {
        const pct = Math.round(Number(p.talking_to_self ?? 0.85) * 100)
        const act =
          p.action === 'hangup'
            ? 'Chamada encerrada por silêncio do cliente'
            : 'Solicitada confirmação na linha'
        label = `Guardião Jev: Cliente mudo / Agente falando sozinho (${pct}%) — ${act}`
      }
      items.push({
        kind: 'badge',
        id: String(ev.id),
        badgeType: 'guardian',
        timeStr,
        relTimeStr,
        label,
      })
    }

    // Silêncio vigiado pelo fluxo da conversa (tempo de espera configurado), sem o Guardião.
    if (ev.type === 'silence_timeout') {
      forceNewBubble = true
      items.push({
        kind: 'badge',
        id: String(ev.id),
        badgeType: 'guardian',
        timeStr,
        relTimeStr,
        label:
          p.action === 'hangup'
            ? 'Silêncio do cliente: chamada encerrada'
            : 'Silêncio do cliente: o agente perguntou se ele continua na linha',
      })
    }
  }

  return items
}
