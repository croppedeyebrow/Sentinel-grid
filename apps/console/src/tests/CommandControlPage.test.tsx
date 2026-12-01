import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import type { ReactNode } from 'react'
import { MemoryRouter } from 'react-router-dom'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { CommandControlPage } from '../pages/command-control/CommandControlPage'
import { readExample } from './publishedContract'

/**
 * The Command & Control screen against the real service's shapes.
 *
 * The mock platform panel is gone, so the awkward states are produced the way
 * the service produces them: by answering a request with the published
 * picture, or with the published refusal.
 */

const picture = readExample('command-control') as Record<string, unknown>

type Reply = { status: number; body: unknown }

function replies(...queue: Reply[]) {
  const answers = [...queue]
  return vi.fn().mockImplementation(() => {
    const next = answers.length > 1 ? answers.shift() : answers[0]
    const reply = next ?? { status: 200, body: picture }
    return Promise.resolve({
      ok: reply.status < 400,
      status: reply.status,
      json: async () => reply.body,
    })
  })
}

function renderPage() {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  const wrapper = ({ children }: { children: ReactNode }) => (
    <QueryClientProvider client={client}>
      <MemoryRouter>{children}</MemoryRouter>
    </QueryClientProvider>
  )
  return render(<CommandControlPage />, { wrapper })
}

beforeEach(() => {
  window.localStorage.setItem('sentinel.control-session', 'cs-7f3a1c92')
  vi.stubGlobal('fetch', replies({ status: 200, body: picture }))
  vi.stubGlobal('crypto', { ...globalThis.crypto, randomUUID: () => 'idem-test' })
})

describe('Command & Control screen', () => {
  it('shows what the platform says about control, not what it infers', async () => {
    renderPage()

    // The example has one unit held by this session and one held by another.
    expect(await screen.findByRole('button', { name: 'SG-01' })).toBeInTheDocument()
    expect(screen.getByTestId('control-state')).toHaveTextContent('내 통제권')
    expect(screen.getByTestId('control-state')).toHaveTextContent('남음')

    fireEvent.click(screen.getByRole('button', { name: 'SG-06' }))
    expect(screen.getByTestId('control-state')).toHaveTextContent('다른 세션')
    // The holder is a key, because the platform cannot say who is at a console.
    expect(screen.getByTestId('control-state')).toHaveTextContent('cs-21b40de5')
  })

  it('offers exactly the orders the platform published', async () => {
    renderPage()
    await screen.findByRole('button', { name: 'SG-01' })

    // SG-01 allows HOLD and RETURN in the example; RESUME is not on offer.
    expect(screen.getByRole('button', { name: '정지' })).toBeEnabled()
    expect(screen.getByRole('button', { name: '복귀' })).toBeEnabled()
    expect(screen.getByRole('button', { name: '재개' })).toBeDisabled()

    fireEvent.click(screen.getByRole('button', { name: 'SG-02' }))
    // SG-02 is holding, so resume is what makes sense there.
    expect(screen.getByRole('button', { name: '재개' })).toBeEnabled()
    expect(screen.getByRole('button', { name: '정지' })).toBeDisabled()
  })

  it('offers nothing for a unit another session holds', async () => {
    renderPage()
    await screen.findByText('SG-06')
    fireEvent.click(screen.getByRole('button', { name: 'SG-06' }))

    for (const kind of ['정지', '재개', '복귀']) {
      expect(screen.getByRole('button', { name: kind })).toBeDisabled()
    }
  })

  it('keeps the lifecycle and the effect apart', async () => {
    renderPage()
    await screen.findByRole('button', { name: 'SG-01' })

    // The example's SG-01 order was acknowledged and then ignored.
    const card = screen.getAllByLabelText('정지 명령')[0]
    expect(within(card).getByTestId('order-status')).toHaveTextContent('수락됨')
    expect(within(card).getByTestId('order-effect')).toHaveTextContent('효과 없음')
    expect(card).toHaveTextContent('수락했지만 위치가 계속 움직입니다')
  })

  it('says an order that ended without evidence is neither success nor failure', async () => {
    renderPage()
    await screen.findByText('SG-04')
    fireEvent.click(screen.getByRole('button', { name: 'SG-04' }))

    const card = screen.getByLabelText('복귀 명령')
    expect(within(card).getByTestId('order-status')).toHaveTextContent('완료 보고')
    expect(within(card).getByTestId('order-effect')).toHaveTextContent('확인 불가')
    expect(card).toHaveTextContent('프레임이 도착하지 않습니다')
    expect(card).toHaveTextContent('성공도 실패도 아닙니다')
  })

  it('shows one order sent twice as two dispatches', async () => {
    renderPage()
    await screen.findByText('SG-02')
    fireEvent.click(screen.getByRole('button', { name: 'SG-02' }))

    expect(screen.getAllByLabelText('복귀 명령')).toHaveLength(1)
    expect(screen.getByLabelText('복귀 명령')).toHaveTextContent('2회')
  })

  it('warns before ordering a unit whose effect could not be judged', async () => {
    renderPage()
    await screen.findByText('SG-04')
    fireEvent.click(screen.getByRole('button', { name: 'SG-04' }))

    expect(screen.getByText(/효과를 확인하지 못할 수 있습니다/)).toBeInTheDocument()
  })

  it('sends the order the operator chose, with a session and an idempotency key', async () => {
    const fetchMock = replies({ status: 200, body: picture })
    vi.stubGlobal('fetch', fetchMock)

    renderPage()
    await screen.findByRole('button', { name: 'SG-01' })
    fireEvent.click(screen.getByRole('button', { name: '정지' }))

    await waitFor(() => {
      const call = fetchMock.mock.calls.find(([url]) => String(url).endsWith('/commands'))
      expect(call).toBeDefined()
      const [, init] = call as [string, RequestInit]
      expect(JSON.parse(String(init.body))).toEqual({
        unitId: '30000000-0000-0000-0000-000000000001',
        kind: 'HOLD',
      })
      const headers = init.headers as Record<string, string>
      expect(headers['X-Control-Session']).toBe('cs-7f3a1c92')
      expect(headers['Idempotency-Key']).toBe('idem-test')
    })
  })

  it('reads a refusal back to the operator with the facts behind it', async () => {
    vi.stubGlobal(
      'fetch',
      replies(
        { status: 200, body: picture },
        { status: 409, body: readExample('command-control-refusal') },
      ),
    )

    renderPage()
    await screen.findByText('SG-06')
    fireEvent.click(screen.getByRole('button', { name: 'SG-06' }))
    fireEvent.click(screen.getByRole('button', { name: '통제권 잡기' }))

    const alert = await screen.findByRole('alert')
    expect(alert).toHaveTextContent('다른 세션이 통제권을 쥐고 있습니다')
    // The holder and the expiry are what let an operator decide what to do.
    expect(alert).toHaveTextContent('cs-21b40de5')
  })

  it('starts a session when the platform does not recognise the remembered one', async () => {
    // A console reloading after its session lapsed must not show controls that
    // cannot work.
    const withoutSession = { ...picture, session: null }
    const fetchMock = replies(
      { status: 200, body: withoutSession },
      { status: 201, body: { key: 'cs-fresh', expiresAt: '2026-12-01T09:30:00Z' } },
      { status: 200, body: picture },
    )
    vi.stubGlobal('fetch', fetchMock)

    renderPage()

    await waitFor(() => {
      expect(
        fetchMock.mock.calls.some(([url]) => String(url).endsWith('/control-sessions')),
      ).toBe(true)
    })
  })

  it('shows an error state when the service cannot be reached', async () => {
    vi.stubGlobal('fetch', replies({ status: 503, body: { code: 'PROJECTION_UNAVAILABLE', error: 'down' } }))

    renderPage()

    expect(await screen.findByRole('alert')).toHaveTextContent('Mission API에 연결할 수 없습니다.')
  })
})
