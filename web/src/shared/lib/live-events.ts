import { useEffect } from 'react'
import { useQueryClient, type QueryClient } from '@tanstack/react-query'
import { api, ApiError, clearEtagCache } from '@/api/client'

type StateEventPayload = {
  version: number
  scopes?: string[]
  at?: string
}

type ChannelMessage =
  | { type: 'leader-heartbeat'; tabId: string; ts: number }
  | { type: 'leader-resign'; tabId: string }
  | { type: 'state-event'; tabId: string; payload: StateEventPayload }

const CHANNEL_NAME = 'sbctl-live-events-v1'
const LEADER_TTL_MS = 6_000
const HEARTBEAT_MS = 2_500
const HIDDEN_DISCONNECT_MS = 3_000

const scopeQueryKeys: Record<string, ReadonlyArray<readonly unknown[]>> = {
  overview: [['overview']],
  nodes: [['nodes'], ['node'], ['overview'], ['overview-node-regions'], ['traffic-node-options']],
  users: [['users'], ['user'], ['overview'], ['traffic-user-options']],
  operations: [['operations'], ['operation'], ['overview']],
  alerts: [['alerts'], ['overview']],
  system: [['system-health'], ['overview']],
  health: [['system-health'], ['overview']],
  traffic: [['overview'], ['nodes']],
}

function invalidateForScopes(queryClient: QueryClient, scopes: string[]) {
  const seen = new Set<string>()
  const targets: Array<readonly unknown[]> = []
  for (const raw of scopes) {
    if (!raw || raw === 'init') continue
    const mapped = scopeQueryKeys[raw]
    if (!mapped) continue
    for (const key of mapped) {
      const k = JSON.stringify(key)
      if (!seen.has(k)) {
        seen.add(k)
        targets.push(key)
      }
    }
  }
  if (!targets.length) return
  clearEtagCache()
  for (const queryKey of targets) {
    void queryClient.invalidateQueries({ queryKey, refetchType: 'active' })
  }
}

/**
 * Maintains at most ONE shared EventSource to /api/v1/events/stream across all
 * open browser tabs (preventing HTTP/1.1 6-connection pool exhaustion) using
 * BroadcastChannel leader election, and releases the socket when hidden.
 */
export function useLiveStateEvents(enabled: boolean) {
  const queryClient = useQueryClient()

  useEffect(() => {
    if (!enabled || typeof window === 'undefined' || typeof EventSource === 'undefined') return

    const tabId = `${Date.now().toString(36)}-${Math.random().toString(36).slice(2, 8)}`
    const bc = typeof BroadcastChannel !== 'undefined' ? new BroadcastChannel(CHANNEL_NAME) : null

    let disposed = false
    let isLeader = false
    let leaderId = ''
    let leaderSeenAt = 0
    let lastVersion = 0
    let errorCount = 0
    let source: EventSource | null = null
    let backoffMs = 2_000
    let reconnectTimer: ReturnType<typeof setTimeout> | null = null
    let hiddenTimer: ReturnType<typeof setTimeout> | null = null
    let resignTimer: ReturnType<typeof setTimeout> | null = null
    let heartbeatTimer: ReturnType<typeof setInterval> | null = null
    let electionTimer: ReturnType<typeof setInterval> | null = null

    const clearTimers = () => {
      if (reconnectTimer) { clearTimeout(reconnectTimer); reconnectTimer = null }
      if (hiddenTimer) { clearTimeout(hiddenTimer); hiddenTimer = null }
      if (resignTimer) { clearTimeout(resignTimer); resignTimer = null }
    }

    const closeSource = () => {
      if (source) {
        source.close()
        source = null
      }
      if (reconnectTimer) {
        clearTimeout(reconnectTimer)
        reconnectTimer = null
      }
    }

    const applyStateEvent = (payload: StateEventPayload) => {
      if (disposed || !payload || typeof payload !== 'object') return
      const scopes = Array.isArray(payload.scopes) ? payload.scopes : []
      if (scopes.includes('init')) {
        if (typeof payload.version === 'number') {
          if (lastVersion > 0 && payload.version !== lastVersion) {
            // Controller restarted (version reset) or missed intermediate events while reconnecting.
            lastVersion = payload.version
            invalidateForScopes(queryClient, ['overview', 'nodes', 'users', 'operations', 'alerts', 'system'])
          } else if (payload.version > lastVersion) {
            lastVersion = payload.version
          }
        }
        return
      }
      if (typeof payload.version === 'number' && payload.version > 0 && payload.version <= lastVersion) {
        return
      }
      if (typeof payload.version === 'number') lastVersion = payload.version
      invalidateForScopes(queryClient, scopes.length ? scopes : ['overview'])
    }

    const openSource = () => {
      if (disposed || !isLeader || document.hidden || source) return
      try {
        const es = new EventSource('/api/v1/events/stream', { withCredentials: true })
        source = es
        es.addEventListener('state', ev => {
          backoffMs = 2_000
          errorCount = 0
          try {
            const parsed = JSON.parse((ev as MessageEvent<string>).data) as StateEventPayload
            const prevVersion = lastVersion
            applyStateEvent(parsed)
            if (bc && parsed && (!parsed.scopes?.includes('init') || (prevVersion > 0 && typeof parsed.version === 'number' && parsed.version !== prevVersion))) {
              bc.postMessage({ type: 'state-event', tabId, payload: parsed } satisfies ChannelMessage)
            }
          } catch {
            // Ignore malformed SSE payload
          }
        })
        es.onerror = () => {
          if (source !== es) return
          es.close()
          source = null
          if (disposed || !isLeader || document.hidden) return
          errorCount++
          if (errorCount >= 2) {
            // EventSource hides HTTP status codes; probe /session to surface 401 expiry promptly.
            void api.session().catch(err => {
              if (err instanceof ApiError && err.status === 401) {
                stepDown()
              }
            })
          }
          const delay = backoffMs
          backoffMs = Math.min(30_000, backoffMs * 2)
          reconnectTimer = setTimeout(() => {
            reconnectTimer = null
            openSource()
          }, delay)
        }
      } catch {
        source = null
      }
    }

    const becomeLeader = () => {
      if (disposed || isLeader || document.hidden) return
      isLeader = true
      leaderId = tabId
      leaderSeenAt = Date.now()
      bc?.postMessage({ type: 'leader-heartbeat', tabId, ts: leaderSeenAt } satisfies ChannelMessage)
      openSource()
    }

    const stepDown = () => {
      if (!isLeader) return
      isLeader = false
      if (leaderId === tabId) leaderId = ''
      closeSource()
      bc?.postMessage({ type: 'leader-resign', tabId } satisfies ChannelMessage)
    }

    const checkElection = () => {
      if (disposed || document.hidden) return
      const now = Date.now()
      if (!isLeader && (!leaderId || now - leaderSeenAt > LEADER_TTL_MS)) {
        becomeLeader()
      }
    }

    if (bc) {
      bc.onmessage = (event: MessageEvent<ChannelMessage>) => {
        const msg = event.data
        if (!msg || msg.tabId === tabId) return
        if (msg.type === 'leader-heartbeat') {
          if (isLeader && msg.tabId < tabId) {
            // Deterministic tie-breaker when two tabs elect simultaneously.
            stepDown()
          }
          if (!isLeader || msg.tabId < tabId) {
            leaderId = msg.tabId
            leaderSeenAt = Date.now()
          }
        } else if (msg.type === 'leader-resign') {
          if (leaderId === msg.tabId) {
            leaderId = ''
            leaderSeenAt = 0
            if (resignTimer) clearTimeout(resignTimer)
            resignTimer = setTimeout(() => {
              resignTimer = null
              checkElection()
            }, 120 + Math.floor(Math.random() * 180))
          }
        } else if (msg.type === 'state-event') {
          applyStateEvent(msg.payload)
        }
      }
    }

    const onVisibilityChange = () => {
      if (document.hidden) {
        if (hiddenTimer) clearTimeout(hiddenTimer)
        hiddenTimer = setTimeout(() => {
          hiddenTimer = null
          if (document.hidden) stepDown()
        }, HIDDEN_DISCONNECT_MS)
      } else {
        if (hiddenTimer) { clearTimeout(hiddenTimer); hiddenTimer = null }
        backoffMs = 2_000
        checkElection()
        if (isLeader && !source) openSource()
      }
    }

    const onPageHide = () => stepDown()

    document.addEventListener('visibilitychange', onVisibilityChange)
    window.addEventListener('pagehide', onPageHide)
    window.addEventListener('beforeunload', onPageHide)

    // Brief random jitter gives an existing leader tab time to send a heartbeat before claiming.
    const initDelay = bc ? 180 + Math.floor(Math.random() * 220) : 0
    const initTimer = setTimeout(checkElection, initDelay)

    heartbeatTimer = setInterval(() => {
      if (isLeader && !document.hidden) {
        leaderSeenAt = Date.now()
        bc?.postMessage({ type: 'leader-heartbeat', tabId, ts: leaderSeenAt } satisfies ChannelMessage)
      }
    }, HEARTBEAT_MS)

    electionTimer = setInterval(checkElection, LEADER_TTL_MS / 2)

    return () => {
      disposed = true
      clearTimeout(initTimer)
      clearTimers()
      if (heartbeatTimer) clearInterval(heartbeatTimer)
      if (electionTimer) clearInterval(electionTimer)
      document.removeEventListener('visibilitychange', onVisibilityChange)
      window.removeEventListener('pagehide', onPageHide)
      window.removeEventListener('beforeunload', onPageHide)
      stepDown()
      bc?.close()
    }
  }, [enabled, queryClient])
}
