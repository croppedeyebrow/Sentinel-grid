import { API_BASE_URL } from './config'

/**
 * Where the live feed lives, derived from the REST base so one setting
 * configures both. The scheme follows the page's: a page served over TLS
 * cannot open a plaintext socket.
 */
export function liveFeedUrl(base: string = API_BASE_URL): string {
  const url = new URL(`${base.replace(/\/$/, '')}/operational-picture/live`, window.location.href)
  url.protocol = url.protocol === 'https:' ? 'wss:' : 'ws:'
  return url.toString()
}

/** The only message a console sends. */
export function resyncRequest(seenRevision: number | null): string {
  return JSON.stringify({ kind: 'RESYNC', seenRevision })
}
