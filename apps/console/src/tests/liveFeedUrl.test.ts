import { describe, expect, it } from 'vitest'
import { liveFeedUrl, resyncRequest } from '../shared/api/liveFeed'

/**
 * One setting configures both the read endpoint and the socket, so the socket
 * address is derived rather than configured twice — two settings would be two
 * chances to point the console at different services.
 */

describe('liveFeedUrl', () => {
  it('derives the socket from an absolute API base', () => {
    expect(liveFeedUrl('http://localhost:8080/api/v1')).toBe(
      'ws://localhost:8080/api/v1/operational-picture/live',
    )
  })

  it('tolerates a trailing slash', () => {
    expect(liveFeedUrl('http://localhost:8080/api/v1/')).toBe(
      'ws://localhost:8080/api/v1/operational-picture/live',
    )
  })

  it('resolves a relative base against the page', () => {
    // A console served behind a reverse proxy is configured with a path, not
    // a host.
    expect(liveFeedUrl('/api/v1')).toBe(
      `ws://${window.location.host}/api/v1/operational-picture/live`,
    )
  })

  it('uses the secure scheme when the API is served over TLS', () => {
    // A page served over TLS cannot open a plaintext socket, so the scheme has
    // to follow rather than be assumed.
    expect(liveFeedUrl('https://sentinel.example/api/v1')).toBe(
      'wss://sentinel.example/api/v1/operational-picture/live',
    )
  })
})

describe('resyncRequest', () => {
  it('sends the revision the client last applied', () => {
    expect(resyncRequest(7)).toBe('{"kind":"RESYNC","seenRevision":7}')
  })

  it('sends null when the client has no picture yet', () => {
    expect(resyncRequest(null)).toBe('{"kind":"RESYNC","seenRevision":null}')
  })
})
