import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { liveFeedUrl, resyncRequest } from '../../shared/api/liveFeed'
import {
  applyLiveMessage,
  emptyFeed,
  liveMessageSchema,
  type FeedState,
  type Liveness,
} from './model'

/**
 * Keeps a live feed open and applies what it sends.
 *
 * The rules live in `model.ts`; this is the part that deals with the socket —
 * opening it, retrying, and demoting the screen to polling when it cannot be
 * had. The demotion is deliberate and visible: a screen that silently stopped
 * updating would look exactly like a quiet fleet, which is the mistake this
 * whole phase exists to prevent.
 */

/** How long to wait before trying again, growing to a ceiling. */
const firstRetryDelay = 1_000
const maxRetryDelay = 15_000

export interface LiveFeed {
  liveness: Liveness
  /** The picture the feed is holding, null while there is none. */
  state: FeedState
  /** Units whose reading changed on the last applied message. */
  recentlyChanged: readonly string[]
  /** True when the client reloaded because it had missed messages. */
  resynced: boolean
}

interface Options {
  /** Set false to leave the socket alone, which is what the tests do by default. */
  enabled?: boolean
  url?: string
}

export function useLiveFeed(options: Options = {}): LiveFeed {
  const enabled = options.enabled ?? true
  const url = options.url

  const [liveness, setLiveness] = useState<Liveness>(enabled ? 'CONNECTING' : 'POLLING')
  const [state, setState] = useState<FeedState>(emptyFeed)
  const [recentlyChanged, setRecentlyChanged] = useState<readonly string[]>([])
  const [resynced, setResynced] = useState(false)

  // The feed state is also kept in a ref so the socket handlers always apply
  // to the latest state without re-subscribing on every message.
  const current = useRef<FeedState>(emptyFeed)
  const retry = useRef(firstRetryDelay)

  const applied = useCallback((next: FeedState, changed: readonly string[]) => {
    current.current = next
    setState(next)
    setRecentlyChanged(changed)
  }, [])

  useEffect(() => {
    if (!enabled) {
      setLiveness('POLLING')
      return
    }

    let socket: WebSocket | null = null
    let timer: ReturnType<typeof setTimeout> | undefined
    let abandoned = false

    const connect = () => {
      if (abandoned) return

      try {
        socket = new WebSocket(url ?? liveFeedUrl())
      } catch {
        // A URL the browser will not open is not going to start working, but
        // the screen still has the polling path.
        setLiveness('POLLING')
        return
      }

      socket.onopen = () => {
        retry.current = firstRetryDelay
        setLiveness('LIVE')
      }

      socket.onmessage = (event: MessageEvent<string>) => {
        const parsed = liveMessageSchema.safeParse(safeJson(event.data))
        if (!parsed.success) {
          // A message the client cannot read is one it cannot apply. Asking
          // for a whole picture is the honest recovery.
          socket?.send(resyncRequest(current.current.revision))
          return
        }

        const outcome = applyLiveMessage(current.current, parsed.data)
        if (outcome.effect === 'RESYNC') {
          setResynced(true)
          applied(outcome.state, [])
          socket?.send(resyncRequest(current.current.revision))
          return
        }
        if (outcome.effect === 'IGNORED') return

        if (parsed.data.kind === 'SNAPSHOT') setResynced(current.current.revision !== null)
        applied(
          outcome.state,
          parsed.data.kind === 'UNITS' ? parsed.data.units.map((unit) => unit.id) : [],
        )
      }

      const reconnect = () => {
        if (abandoned) return
        // Falling back is what the screen says while the socket is gone, so
        // the operator never reads a frozen picture as a current one.
        setLiveness('POLLING')
        timer = setTimeout(connect, retry.current)
        retry.current = Math.min(retry.current * 2, maxRetryDelay)
      }

      socket.onclose = reconnect
      socket.onerror = () => socket?.close()
    }

    connect()

    return () => {
      abandoned = true
      if (timer !== undefined) clearTimeout(timer)
      if (socket !== null) {
        socket.onclose = null
        socket.close()
      }
    }
  }, [applied, enabled, url])

  return useMemo(
    () => ({ liveness, state, recentlyChanged, resynced }),
    [liveness, state, recentlyChanged, resynced],
  )
}

function safeJson(data: string): unknown {
  try {
    return JSON.parse(data)
  } catch {
    return null
  }
}
