/**
 * The Command & Control screen, driven by mock data.
 *
 * Step 2 of the slice order: the screen is built before the API exists, so the
 * states an operator has to read are discovered here rather than guessed at in
 * the contract. Nothing in this file talks to a server — it is a state machine
 * over mock units, and what it needs in order to be honest is exactly what the
 * API will have to carry.
 *
 * Everything here is replaced in step 6, when the screen is wired to the real
 * service. What survives is the vocabulary: two axes (lifecycle and effect),
 * refusals that name the holder, and an order that can end without its effect
 * being known.
 */

export type OrderKind = 'HOLD' | 'RESUME' | 'RETURN'

export type OrderStatus =
  | 'REQUESTED'
  | 'APPROVED'
  | 'DISPATCHED'
  | 'ACKNOWLEDGED'
  | 'COMPLETED'
  | 'FAILED'
  | 'EXPIRED'
  | 'CANCELLED'

/** What the platform can actually observe about the order's effect. */
export type OrderEffect = 'PENDING' | 'CONFIRMED' | 'NOT_OBSERVED' | 'UNKNOWN'

/** Why an effect cannot be judged, which the operator needs in order to act. */
export type EvidenceGap = 'SILENT' | 'STALE_POSITION' | 'INCOMPLETE_STREAM' | 'TOO_EARLY'

export interface Order {
  id: string
  unitId: string
  kind: OrderKind
  status: OrderStatus
  effect: OrderEffect
  /** Empty when the effect is judged; otherwise why it is not. */
  evidenceGaps: readonly EvidenceGap[]
  /** How many times the order has been attached to a receipt. */
  dispatches: number
  requestedAt: string
  /** The moment the order stops being worth doing. */
  validUntil: string
  acknowledgedAt: string | null
  /** The version the next write must carry. */
  version: number
}

export interface Lease {
  unitId: string
  /** The session that holds it. The platform issues this; it is not a name. */
  sessionKey: string
  expiresAt: string
}

/** A unit as this screen needs it: enough to judge evidence, nothing more. */
export interface ControlUnit {
  id: string
  callsign: string
  /** The unit condition axis, unchanged from the Operational Picture. */
  status: 'NORMAL' | 'WARNING' | 'CRITICAL' | 'UNKNOWN'
  /** Whether frames are arriving at all. */
  streaming: boolean
  /** Whether the position can be trusted as current. */
  positionTrusted: boolean
  /** Whether the current session's stream has holes. */
  streamComplete: boolean
  /** Whether the unit is observed to be moving. */
  moving: boolean
}

export interface Workspace {
  /** This console's session. The platform issues it; the console only holds it. */
  sessionKey: string
  now: string
  units: readonly ControlUnit[]
  leases: readonly Lease[]
  orders: readonly Order[]
  /** The last refusal, kept so the screen can explain rather than just fail. */
  refusal: Refusal | null
  nextId: number
}

export type RefusalCode =
  | 'CONTROL_HELD'
  | 'CONTROL_NOT_HELD'
  | 'LEASE_EXPIRED'
  | 'ORDER_IN_FLIGHT'
  | 'ORDER_NOT_CANCELLABLE'
  | 'ORDER_ENDED'
  | 'NOT_ORDERABLE'
  | 'STALE_VERSION'

export interface Refusal {
  code: RefusalCode
  /** Facts the operator needs to act, not prose. */
  details: Record<string, string>
}

const leaseSeconds = 120
/**
 * An order's moment is shorter than a lease on purpose: how long an
 * instruction is worth carrying out has nothing to do with how long an
 * operator keeps control.
 */
const orderSeconds = 60
/** How long a unit must be observed before an effect can be judged. */
export const observationSeconds = 20

function plus(now: string, seconds: number): string {
  return new Date(new Date(now).getTime() + seconds * 1000).toISOString()
}

function expired(moment: string, now: string): boolean {
  return new Date(moment).getTime() <= new Date(now).getTime()
}

/** The mock the screen starts from: six units in the states worth seeing. */
export function mockWorkspace(now = '2026-12-01T09:00:00Z'): Workspace {
  return {
    sessionKey: 'session-self',
    now,
    units: [
      { id: 'u-1', callsign: 'SG-01', status: 'NORMAL', streaming: true, positionTrusted: true, streamComplete: true, moving: true },
      { id: 'u-2', callsign: 'SG-02', status: 'NORMAL', streaming: true, positionTrusted: true, streamComplete: false, moving: true },
      { id: 'u-3', callsign: 'SG-03', status: 'UNKNOWN', streaming: true, positionTrusted: false, streamComplete: true, moving: false },
      { id: 'u-4', callsign: 'SG-04', status: 'UNKNOWN', streaming: false, positionTrusted: false, streamComplete: true, moving: false },
      { id: 'u-5', callsign: 'SG-05', status: 'NORMAL', streaming: true, positionTrusted: true, streamComplete: true, moving: false },
      { id: 'u-6', callsign: 'SG-06', status: 'WARNING', streaming: true, positionTrusted: true, streamComplete: true, moving: true },
    ],
    // SG-06 is already held by somebody else, which is the conflict an
    // operator meets before they meet anything else.
    leases: [{ unitId: 'u-6', sessionKey: 'session-other', expiresAt: plus(now, 90) }],
    orders: [],
    refusal: null,
    nextId: 1,
  }
}

/** The lease on a unit, if one is still live. */
export function leaseFor(workspace: Workspace, unitId: string): Lease | undefined {
  return workspace.leases.find(
    (lease) => lease.unitId === unitId && !expired(lease.expiresAt, workspace.now),
  )
}

/** Whether this console holds the unit. */
export function heldByMe(workspace: Workspace, unitId: string): boolean {
  const lease = leaseFor(workspace, unitId)
  return lease !== undefined && lease.sessionKey === workspace.sessionKey
}

/** The order still in flight for a unit, if any. */
export function orderInFlight(workspace: Workspace, unitId: string): Order | undefined {
  return workspace.orders.find(
    (order) =>
      order.unitId === unitId &&
      !['COMPLETED', 'FAILED', 'EXPIRED', 'CANCELLED'].includes(order.status),
  )
}

/**
 * Which orders make sense for a unit right now.
 *
 * The screen asks rather than deciding: whether RESUME means anything depends
 * on what the platform believes the unit is doing, and a console that derived
 * that for itself would be a second opinion. In step 4 this becomes a field on
 * the response.
 */
export function allowedOrders(workspace: Workspace, unitId: string): readonly OrderKind[] {
  if (!heldByMe(workspace, unitId)) return []
  if (orderInFlight(workspace, unitId) !== undefined) return []

  const unit = workspace.units.find((candidate) => candidate.id === unitId)
  if (unit === undefined) return []

  // A unit nobody is hearing from can still be ordered — the order waits for
  // it — but resuming a unit that was never held is meaningless.
  const held = lastCompleted(workspace, unitId) === 'HOLD'
  return held ? ['RESUME', 'RETURN'] : ['HOLD', 'RETURN']
}

function lastCompleted(workspace: Workspace, unitId: string): OrderKind | null {
  const done = workspace.orders.filter(
    (order) => order.unitId === unitId && order.status === 'COMPLETED',
  )
  return done.length === 0 ? null : done[done.length - 1].kind
}

function refuse(workspace: Workspace, code: RefusalCode, details: Record<string, string>): Workspace {
  return { ...workspace, refusal: { code, details } }
}

/** Takes control of a unit. */
export function takeControl(workspace: Workspace, unitId: string): Workspace {
  const lease = leaseFor(workspace, unitId)
  if (lease !== undefined && lease.sessionKey !== workspace.sessionKey) {
    // The refusal carries the holder and the expiry, because "someone else has
    // it" without saying until when leaves the operator nothing to do.
    return refuse(workspace, 'CONTROL_HELD', {
      heldBy: lease.sessionKey,
      until: lease.expiresAt,
    })
  }

  const others = workspace.leases.filter((candidate) => candidate.unitId !== unitId)
  return {
    ...workspace,
    leases: [
      ...others,
      { unitId, sessionKey: workspace.sessionKey, expiresAt: plus(workspace.now, leaseSeconds) },
    ],
    refusal: null,
  }
}

/** Gives control back, which is the only way another operator gets it early. */
export function releaseControl(workspace: Workspace, unitId: string): Workspace {
  if (!heldByMe(workspace, unitId)) {
    return refuse(workspace, 'CONTROL_NOT_HELD', { unitId })
  }
  return {
    ...workspace,
    leases: workspace.leases.filter((lease) => lease.unitId !== unitId),
    refusal: null,
  }
}

/** Renews the lease this console holds. */
export function renewControl(workspace: Workspace, unitId: string): Workspace {
  if (!heldByMe(workspace, unitId)) {
    return refuse(workspace, 'LEASE_EXPIRED', { unitId })
  }
  return {
    ...workspace,
    leases: workspace.leases.map((lease) =>
      lease.unitId === unitId
        ? { ...lease, expiresAt: plus(workspace.now, leaseSeconds) }
        : lease,
    ),
    refusal: null,
  }
}

/** Requests an order. */
export function requestOrder(workspace: Workspace, unitId: string, kind: OrderKind): Workspace {
  if (!heldByMe(workspace, unitId)) {
    const lease = leaseFor(workspace, unitId)
    return lease === undefined
      ? refuse(workspace, 'LEASE_EXPIRED', { unitId })
      : refuse(workspace, 'CONTROL_HELD', { heldBy: lease.sessionKey, until: lease.expiresAt })
  }
  if (orderInFlight(workspace, unitId) !== undefined) {
    // One order at a time per unit: a second would race the first, and the
    // operator could not say which one the unit is following.
    return refuse(workspace, 'ORDER_IN_FLIGHT', { unitId })
  }
  if (!allowedOrders(workspace, unitId).includes(kind)) {
    return refuse(workspace, 'NOT_ORDERABLE', { unitId, kind })
  }

  const order: Order = {
    id: `order-${workspace.nextId}`,
    unitId,
    kind,
    status: 'REQUESTED',
    effect: 'PENDING',
    evidenceGaps: ['TOO_EARLY'],
    dispatches: 0,
    requestedAt: workspace.now,
    validUntil: plus(workspace.now, orderSeconds),
    acknowledgedAt: null,
    version: 1,
  }

  return { ...workspace, orders: [...workspace.orders, order], nextId: workspace.nextId + 1, refusal: null }
}

function changeOrder(
  workspace: Workspace,
  orderId: string,
  change: (order: Order) => Order,
): Workspace {
  return {
    ...workspace,
    orders: workspace.orders.map((order) =>
      order.id === orderId ? { ...change(order), version: order.version + 1 } : order,
    ),
    refusal: null,
  }
}

function orderOf(workspace: Workspace, orderId: string): Order | undefined {
  return workspace.orders.find((order) => order.id === orderId)
}

/** Approves an order, which pins what was asked for. */
export function approveOrder(workspace: Workspace, orderId: string): Workspace {
  const order = orderOf(workspace, orderId)
  if (order === undefined) return workspace
  if (order.status !== 'REQUESTED') {
    // The screen may still be showing it as pending while its moment passed.
    // Saying so is better than a button that quietly does nothing.
    return refuse(workspace, 'ORDER_ENDED', { orderId, status: order.status })
  }
  if (!heldByMe(workspace, order.unitId)) {
    // The lease is re-checked at every write, not only at request time.
    return refuse(workspace, 'LEASE_EXPIRED', { unitId: order.unitId })
  }
  return changeOrder(workspace, orderId, (current) => ({ ...current, status: 'APPROVED' }))
}

/** Cancels an order, which is only possible before the unit has it. */
export function cancelOrder(workspace: Workspace, orderId: string): Workspace {
  const order = orderOf(workspace, orderId)
  if (order === undefined) return workspace
  if (!['REQUESTED', 'APPROVED'].includes(order.status)) {
    // Once the unit has the order, withdrawing it is a new order, not an
    // erasure: the platform will not claim to have un-sent something.
    return refuse(workspace, 'ORDER_NOT_CANCELLABLE', { orderId, status: order.status })
  }
  return changeOrder(workspace, orderId, (current) => ({ ...current, status: 'CANCELLED' }))
}

/** Whether an order can still be withdrawn. */
export function cancellable(order: Order): boolean {
  return order.status === 'REQUESTED' || order.status === 'APPROVED'
}

// --- Simulated platform events, so the screen can be seen in every state ---

/** The order rides out on a receipt. Dispatch is at-least-once. */
export function simulateDispatch(workspace: Workspace, orderId: string): Workspace {
  const order = orderOf(workspace, orderId)
  if (order === undefined || !['APPROVED', 'DISPATCHED'].includes(order.status)) return workspace

  return changeOrder(workspace, orderId, (current) => ({
    ...current,
    status: 'DISPATCHED',
    dispatches: current.dispatches + 1,
  }))
}

/** The unit answers. A repeated answer changes nothing. */
export function simulateAcknowledge(workspace: Workspace, orderId: string): Workspace {
  const order = orderOf(workspace, orderId)
  if (order === undefined || order.status !== 'DISPATCHED') return workspace

  return changeOrder(workspace, orderId, (current) => ({
    ...current,
    status: 'ACKNOWLEDGED',
    acknowledgedAt: workspace.now,
  }))
}

/** The unit reports it has finished. The effect is judged separately. */
export function simulateReport(
  workspace: Workspace,
  orderId: string,
  outcome: 'COMPLETED' | 'FAILED',
): Workspace {
  const order = orderOf(workspace, orderId)
  if (order === undefined || order.status !== 'ACKNOWLEDGED') return workspace

  return changeOrder(workspace, orderId, (current) => ({ ...current, status: outcome }))
}

/** Time passes: leases lapse and orders outlive their moment. */
export function advance(workspace: Workspace, seconds: number): Workspace {
  const now = plus(workspace.now, seconds)
  const moved = { ...workspace, now }

  return {
    ...moved,
    orders: moved.orders.map((order) => {
      if (['COMPLETED', 'FAILED', 'EXPIRED', 'CANCELLED'].includes(order.status)) {
        return judge(order, moved)
      }
      // An order that outlived its moment is expired, not executed late.
      if (expired(order.validUntil, now)) {
        return { ...order, status: 'EXPIRED' as OrderStatus, effect: effectOf(order, moved).effect, evidenceGaps: effectOf(order, moved).gaps }
      }
      return judge(order, moved)
    }),
  }
}

/** Replaces a unit's observed behaviour, for seeing each effect verdict. */
export function observeUnit(
  workspace: Workspace,
  unitId: string,
  change: Partial<ControlUnit>,
): Workspace {
  const moved = {
    ...workspace,
    units: workspace.units.map((unit) => (unit.id === unitId ? { ...unit, ...change } : unit)),
  }
  return { ...moved, orders: moved.orders.map((order) => judge(order, moved)) }
}

function judge(order: Order, workspace: Workspace): Order {
  const { effect, gaps } = effectOf(order, workspace)
  return { ...order, effect, evidenceGaps: gaps }
}

/**
 * The effect rule, as the screen needs it.
 *
 * NOT_OBSERVED requires evidence, exactly as a missed checkpoint does: a unit
 * that goes quiet after being told to hold is UNKNOWN, never a failure. The
 * console carries this logic only until step 4 publishes the verdict, but
 * writing it here is what made its inputs obvious — the gaps have to travel
 * with the verdict, or the operator cannot tell what to fix.
 */
export function effectOf(
  order: Order,
  workspace: Workspace,
): { effect: OrderEffect; gaps: readonly EvidenceGap[] } {
  const unit = workspace.units.find((candidate) => candidate.id === order.unitId)
  if (unit === undefined) return { effect: 'UNKNOWN', gaps: ['SILENT'] }

  if (order.status === 'CANCELLED') return { effect: 'PENDING', gaps: [] }
  if (order.acknowledgedAt === null) return { effect: 'PENDING', gaps: ['TOO_EARLY'] }

  const observedFor =
    (new Date(workspace.now).getTime() - new Date(order.acknowledgedAt).getTime()) / 1000

  const gaps: EvidenceGap[] = []
  if (!unit.streaming) gaps.push('SILENT')
  if (!unit.positionTrusted) gaps.push('STALE_POSITION')
  if (!unit.streamComplete) gaps.push('INCOMPLETE_STREAM')
  if (gaps.length > 0) return { effect: 'UNKNOWN', gaps }

  if (observedFor < observationSeconds) return { effect: 'PENDING', gaps: ['TOO_EARLY'] }

  const expectedStill = order.kind === 'HOLD'
  const matched = expectedStill ? !unit.moving : unit.moving
  return { effect: matched ? 'CONFIRMED' : 'NOT_OBSERVED', gaps: [] }
}

/** Seconds until a lease lapses, negative once it has. */
export function leaseRemaining(lease: Lease, now: string): number {
  return Math.round((new Date(lease.expiresAt).getTime() - new Date(now).getTime()) / 1000)
}
