import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { act, render, screen, waitFor } from '@testing-library/react'
import { MemoryRouter } from 'react-router-dom'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import example from '../../../../contracts/examples/operational-picture.json'
import { OperationalPicturePage } from '../pages/operational-picture/OperationalPicturePage'

// MapLibre needs a WebGL context jsdom does not provide, and the map has its
// own tests. This file is about what the operator is told while the feed works
// and while it does not.
vi.mock('../widgets/patrol-map/PatrolMap', () => ({
  PatrolMap: ({ units }: { units: readonly { id: string }[] }) => (
    <div data-testid="patrol-map">{units.length}</div>
  ),
}))

/**
 * The live view end of phase 2: what the operator sees while the socket works,
 * and what they see when it does not. The socket is a stub because the rules
 * being checked are the screen's, not the network's.
 */

const unitsMessage = {
  kind: 'UNITS',
  revision: 2,
  sentAt: '2026-11-29T10:00:05Z',
  units: [
    {
      ...(example as { units: Array<Record<string, unknown>> }).units[0],
      battery: { value: 23, observedAt: '2026-11-12T08:59:58Z', receivedAt: '2026-11-12T09:00:00Z', freshness: 'FRESH' },
    },
  ],
}

/** A WebSocket the test drives by hand. */
class StubSocket {
  static last: StubSocket | undefined
  static instances = 0

  onopen: (() => void) | null = null
  onclose: (() => void) | null = null
  onerror: (() => void) | null = null
  onmessage: ((event: MessageEvent<string>) => void) | null = null
  readonly sent: string[] = []
  closed = false

  constructor(public readonly url: string) {
    StubSocket.last = this
    StubSocket.instances += 1
  }

  send(data: string) {
    this.sent.push(data)
  }

  close() {
    this.closed = true
    this.onclose?.()
  }

  open() {
    act(() => {
      this.onopen?.()
    })
  }

  deliver(message: unknown) {
    act(() => {
      this.onmessage?.({ data: JSON.stringify(message) } as MessageEvent<string>)
    })
  }
}

function renderPage() {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  return render(
    <QueryClientProvider client={client}>
      <MemoryRouter>
        <OperationalPicturePage />
      </MemoryRouter>
    </QueryClientProvider>,
  )
}

function respondWith(body: unknown, ok = true) {
  return vi.fn().mockResolvedValue({ ok, status: ok ? 200 : 503, json: async () => body })
}

describe('the live view', () => {
  beforeEach(() => {
    StubSocket.last = undefined
    StubSocket.instances = 0
    vi.stubGlobal('WebSocket', StubSocket)
    vi.stubGlobal('fetch', respondWith(example))
  })

  afterEach(() => {
    vi.unstubAllGlobals()
    vi.useRealTimers()
  })

  it('says it is connecting, then live, and opens the feed beside the read endpoint', async () => {
    renderPage()
    await screen.findByText('SG-01')

    expect(screen.getByTestId('liveness')).toHaveTextContent('연결 중')
    expect(StubSocket.last?.url).toContain('/operational-picture/live')

    StubSocket.last?.open()
    expect(screen.getByTestId('liveness')).toHaveTextContent('실시간')
  })

  it('shows a pushed change and marks the unit that changed', async () => {
    renderPage()
    await screen.findByText('SG-01')

    StubSocket.last?.open()
    StubSocket.last?.deliver({
      kind: 'SNAPSHOT',
      revision: 1,
      sentAt: '2026-11-29T10:00:00Z',
      picture: example,
    })
    StubSocket.last?.deliver(unitsMessage)

    await waitFor(() => {
      expect(screen.getByLabelText('SG-01')).toHaveAttribute('data-changed', 'true')
    })
    // The pushed value is on screen, and the units nobody mentioned are not
    // marked as changed.
    expect(screen.getByLabelText('SG-01')).toHaveTextContent('23%')
    expect(screen.getByLabelText('SG-02')).not.toHaveAttribute('data-changed')
  })

  it('asks for a whole picture when a revision is missing, and says it did', async () => {
    renderPage()
    await screen.findByText('SG-01')

    StubSocket.last?.open()
    StubSocket.last?.deliver({
      kind: 'SNAPSHOT',
      revision: 1,
      sentAt: '2026-11-29T10:00:00Z',
      picture: example,
    })
    // Revision 2 never arrives.
    StubSocket.last?.deliver({ ...unitsMessage, revision: 3 })

    await waitFor(() => {
      expect(screen.getByText(/전체 화면을 다시 받았습니다/)).toBeInTheDocument()
    })
    expect(StubSocket.last?.sent.at(-1)).toBe(JSON.stringify({ kind: 'RESYNC', seenRevision: 1 }))
    // The screen still shows the picture it had, not one built on the gap.
    expect(screen.getByLabelText('SG-01')).toHaveTextContent('82%')
  })

  it('falls back to polling when the socket closes, and says so', async () => {
    renderPage()
    await screen.findByText('SG-01')

    StubSocket.last?.open()
    expect(screen.getByTestId('liveness')).toHaveTextContent('실시간')

    act(() => {
      StubSocket.last?.close()
    })

    expect(screen.getByTestId('liveness')).toHaveTextContent('폴링')
    // The read endpoint is still the source, so the screen keeps working.
    expect(screen.getByLabelText('SG-01')).toBeInTheDocument()
  })

  it('keeps working when the socket never opens at all', async () => {
    vi.stubGlobal('WebSocket', function Broken() {
      throw new Error('refused')
    })

    renderPage()

    await screen.findByText('SG-01')
    expect(screen.getByTestId('liveness')).toHaveTextContent('폴링')
  })

  it('ignores a message it cannot read and asks for a picture instead', async () => {
    renderPage()
    await screen.findByText('SG-01')

    StubSocket.last?.open()
    act(() => {
      StubSocket.last?.onmessage?.({ data: 'not json' } as MessageEvent<string>)
    })

    expect(StubSocket.last?.sent.at(-1)).toBe(
      JSON.stringify({ kind: 'RESYNC', seenRevision: null }),
    )
    expect(screen.getByLabelText('SG-01')).toBeInTheDocument()
  })
})
