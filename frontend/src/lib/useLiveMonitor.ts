import { useEffect, useState } from 'react'
import type { LiveCall, LiveEvent, MonitorMessage } from '../api'

// Acompanha uma chamada ao vivo pelo WebSocket de monitoramento (somente leitura).
//
//   connecting   : abrindo a primeira conexão
//   live         : snapshot recebido, eventos chegando
//   reconnecting : a conexão caiu depois do snapshot; a transcrição continua na tela
//   ended        : o servidor avisou o fim (ou a chamada sumiu depois de já termos visto o snapshot)
//   unavailable  : nunca chegou um snapshot: a chamada não está mais ao vivo
export type MonitorState = 'connecting' | 'live' | 'reconnecting' | 'ended' | 'unavailable'

export interface MonitorEnd {
  status: string
  reason: string
}

export interface LiveMonitor {
  state: MonitorState
  call: LiveCall | null
  events: LiveEvent[]
  /** As primeiras falas foram descartadas pelo servidor. */
  truncated: boolean
  /** Preenchido quando o servidor mandou "ended"; nulo se só inferimos o fim. */
  ended: MonitorEnd | null
}

// 1 s, 2 s, 5 s e, depois, a cada 10 s.
const BACKOFF_MS = [1000, 2000, 5000, 10000]
// Duas conexões seguidas sem snapshot: a chamada não existe mais (ou ninguém pode ver).
const MAX_SNAPSHOTLESS = 2

const EMPTY: LiveMonitor = { state: 'connecting', call: null, events: [], truncated: false, ended: null }

export function useLiveMonitor(conversationId: string | undefined): LiveMonitor {
  const [monitor, setMonitor] = useState<LiveMonitor>(EMPTY)

  useEffect(() => {
    setMonitor(EMPTY)
    if (!conversationId) return

    let disposed = false
    let ws: WebSocket | null = null
    let retryTimer: ReturnType<typeof setTimeout> | undefined
    let hadSnapshot = false // alguma conexão já entregou snapshot
    let snapshotless = 0 // conexões seguidas que fecharam sem snapshot
    let failures = 0 // quedas seguidas (índice do backoff)
    let finished = false // "ended" recebido: não reconectar
    let lastSeq = 0

    const update = (patch: (prev: LiveMonitor) => LiveMonitor) => {
      if (!disposed) setMonitor(patch)
    }

    const connect = () => {
      if (disposed) return
      const protocol = window.location.protocol === 'https:' ? 'wss:' : 'ws:'
      const url = `${protocol}//${window.location.host}/ws/conversations/${encodeURIComponent(conversationId)}/monitor`
      let gotSnapshot = false
      let socket: WebSocket
      try {
        socket = new WebSocket(url)
      } catch {
        scheduleRetry(false)
        return
      }
      ws = socket

      socket.onmessage = (ev) => {
        if (disposed || ws !== socket || typeof ev.data !== 'string') return
        let msg: MonitorMessage
        try {
          msg = JSON.parse(ev.data) as MonitorMessage
        } catch {
          return
        }
        if (msg.type === 'snapshot') {
          gotSnapshot = true
          hadSnapshot = true
          snapshotless = 0
          failures = 0
          const events = [...(msg.events || [])].sort((a, b) => a.seq - b.seq)
          lastSeq = events.length ? events[events.length - 1].seq : 0
          update(() => ({ state: 'live', call: msg.call, events, truncated: Boolean(msg.truncated), ended: null }))
        } else if (msg.type === 'event') {
          if (!gotSnapshot || !msg.event || msg.event.seq <= lastSeq) return
          const event = msg.event
          lastSeq = event.seq
          update((prev) => ({ ...prev, events: [...prev.events, event] }))
        } else if (msg.type === 'ended') {
          finished = true
          const end = { status: msg.status || '', reason: msg.reason || '' }
          update((prev) => ({ ...prev, state: 'ended', ended: end }))
        }
      }

      socket.onclose = () => {
        if (disposed || ws !== socket) return
        ws = null
        if (finished) return
        scheduleRetry(gotSnapshot)
      }
      // O navegador só avisa "erro" e fecha em seguida: quem decide é o onclose.
      socket.onerror = () => {}
    }

    const scheduleRetry = (hadSnapshotOnThisConn: boolean) => {
      if (disposed) return
      if (!hadSnapshotOnThisConn) snapshotless += 1
      if (snapshotless >= MAX_SNAPSHOTLESS) {
        update((prev) => ({ ...prev, state: hadSnapshot ? 'ended' : 'unavailable' }))
        return
      }
      const delay = BACKOFF_MS[Math.min(failures, BACKOFF_MS.length - 1)]
      failures += 1
      update((prev) => ({ ...prev, state: hadSnapshot ? 'reconnecting' : 'connecting' }))
      retryTimer = setTimeout(connect, delay)
    }

    connect()

    return () => {
      disposed = true
      if (retryTimer) clearTimeout(retryTimer)
      if (ws) {
        ws.onmessage = null
        ws.onclose = null
        ws.onerror = null
        ws.close()
        ws = null
      }
    }
  }, [conversationId])

  return monitor
}
