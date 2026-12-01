import { describe, expect, it } from 'vitest'
import {
  advance,
  allowedOrders,
  approveOrder,
  cancelOrder,
  effectOf,
  heldByMe,
  leaseFor,
  mockWorkspace,
  observationSeconds,
  observeUnit,
  orderInFlight,
  releaseControl,
  renewControl,
  requestOrder,
  simulateAcknowledge,
  simulateDispatch,
  simulateReport,
  takeControl,
  type Workspace,
} from '../pages/command-control/controlWorkspace'

/**
 * The rules the mock screen discovered. They are asserted here because they
 * are what the contract has to make true in step 4 — writing them down as
 * tests now is what keeps the screen and the service from inventing two
 * different sets.
 */

const unit = 'u-1'
const heldByOther = 'u-6'

function controlled(): Workspace {
  return takeControl(mockWorkspace(), unit)
}

function ordered(kind: 'HOLD' | 'RESUME' | 'RETURN' = 'HOLD'): Workspace {
  const workspace = requestOrder(controlled(), unit, kind)
  const order = orderInFlight(workspace, unit)
  if (order === undefined) throw new Error('the order was not created')
  return approveOrder(workspace, order.id)
}

function only(workspace: Workspace) {
  const order = workspace.orders[0]
  if (order === undefined) throw new Error('no order')
  return order
}

describe('control leases', () => {
  it('a unit nobody holds can be taken', () => {
    const workspace = controlled()

    expect(heldByMe(workspace, unit)).toBe(true)
    expect(workspace.refusal).toBeNull()
  })

  it('refuses a unit another session holds, and says who and until when', () => {
    // "Someone else has it" without an expiry leaves the operator nothing to
    // do, so the refusal carries both.
    const workspace = takeControl(mockWorkspace(), heldByOther)

    expect(workspace.refusal?.code).toBe('CONTROL_HELD')
    expect(workspace.refusal?.details.heldBy).toBe('session-other')
    expect(workspace.refusal?.details.until).toBeDefined()
    expect(heldByMe(workspace, heldByOther)).toBe(false)
  })

  it('lets a lapsed lease be taken by anyone', () => {
    // Expiry is the only path to another operator's unit in this phase: there
    // is no forced takeover, because there is nobody to attribute it to yet.
    const workspace = advance(mockWorkspace(), 200)

    expect(leaseFor(workspace, heldByOther)).toBeUndefined()
    expect(heldByMe(takeControl(workspace, heldByOther), heldByOther)).toBe(true)
  })

  it('renews only a lease this session holds', () => {
    const mine = renewControl(controlled(), unit)
    expect(mine.refusal).toBeNull()

    const other = renewControl(mockWorkspace(), heldByOther)
    expect(other.refusal?.code).toBe('LEASE_EXPIRED')
  })

  it('releasing gives the unit back', () => {
    const workspace = releaseControl(controlled(), unit)

    expect(leaseFor(workspace, unit)).toBeUndefined()
  })
})

describe('ordering', () => {
  it('refuses an order without the lease', () => {
    const workspace = requestOrder(mockWorkspace(), unit, 'HOLD')

    expect(workspace.refusal?.code).toBe('LEASE_EXPIRED')
    expect(workspace.orders).toHaveLength(0)
  })

  it('re-checks the lease at approval, not only at request', () => {
    // CMD-01 asks for authority, lease, expiry and idempotency to be
    // re-verified at every write. An operator who gave control back while the
    // order sat unapproved no longer holds it.
    const requested = requestOrder(controlled(), unit, 'HOLD')
    const released = releaseControl(requested, unit)

    const approved = approveOrder(released, only(released).id)
    expect(approved.refusal?.code).toBe('LEASE_EXPIRED')
    expect(only(approved).status).toBe('REQUESTED')
  })

  it('says so when an order being approved has already ended', () => {
    const requested = requestOrder(controlled(), unit, 'HOLD')
    const lapsed = advance(requested, 200)

    const approved = approveOrder(lapsed, only(lapsed).id)
    expect(approved.refusal?.code).toBe('ORDER_ENDED')
    expect(approved.refusal?.details.status).toBe('EXPIRED')
  })

  it('allows one order per unit at a time', () => {
    const second = requestOrder(ordered(), unit, 'RETURN')

    expect(second.refusal?.code).toBe('ORDER_IN_FLIGHT')
    expect(second.orders).toHaveLength(1)
  })

  it('offers resume only once the unit has been held', () => {
    // Whether an order means anything depends on what the platform believes
    // the unit is doing, so the screen asks instead of deciding.
    expect(allowedOrders(controlled(), unit)).toEqual(['HOLD', 'RETURN'])

    let workspace = ordered()
    const order = only(workspace)
    workspace = simulateDispatch(workspace, order.id)
    workspace = simulateAcknowledge(workspace, order.id)
    workspace = simulateReport(workspace, order.id, 'COMPLETED')

    expect(allowedOrders(workspace, unit)).toEqual(['RESUME', 'RETURN'])
  })

  it('offers nothing for a unit this session does not hold', () => {
    expect(allowedOrders(mockWorkspace(), heldByOther)).toEqual([])
  })
})

describe('dispatch and acknowledgement', () => {
  it('counts every dispatch, because dispatch is at-least-once', () => {
    // A repeat after a lost acknowledgement must look like one order sent
    // twice, not like two orders.
    let workspace = ordered()
    const id = only(workspace).id
    workspace = simulateDispatch(workspace, id)
    workspace = simulateDispatch(workspace, id)

    expect(only(workspace).dispatches).toBe(2)
    expect(workspace.orders).toHaveLength(1)
  })

  it('applies only the first acknowledgement', () => {
    let workspace = simulateDispatch(ordered(), only(ordered()).id)
    const id = only(workspace).id
    workspace = simulateAcknowledge(workspace, id)
    const first = only(workspace).acknowledgedAt

    workspace = advance(workspace, 5)
    workspace = simulateAcknowledge(workspace, id)

    expect(only(workspace).acknowledgedAt).toBe(first)
  })

  it('cancels only before the unit has the order', () => {
    const requested = requestOrder(controlled(), unit, 'HOLD')
    expect(cancelOrder(requested, only(requested).id).orders[0].status).toBe('CANCELLED')

    let sent = simulateDispatch(ordered(), only(ordered()).id)
    sent = simulateAcknowledge(sent, only(sent).id)
    const refused = cancelOrder(sent, only(sent).id)

    expect(refused.refusal?.code).toBe('ORDER_NOT_CANCELLABLE')
    expect(only(refused).status).toBe('ACKNOWLEDGED')
  })

  it('expires an order that outlived its moment instead of executing it late', () => {
    const workspace = advance(ordered(), 200)

    expect(only(workspace).status).toBe('EXPIRED')
  })
})

describe('effect verification', () => {
  function acknowledged(kind: 'HOLD' | 'RESUME' | 'RETURN' = 'HOLD'): Workspace {
    let workspace = ordered(kind)
    const id = only(workspace).id
    workspace = simulateDispatch(workspace, id)
    return simulateAcknowledge(workspace, id)
  }

  it('waits before judging', () => {
    const workspace = acknowledged()

    expect(only(workspace).effect).toBe('PENDING')
    expect(only(workspace).evidenceGaps).toContain('TOO_EARLY')
  })

  it('confirms a hold when the unit is observed to stop', () => {
    let workspace = acknowledged()
    workspace = observeUnit(workspace, unit, { moving: false })
    workspace = advance(workspace, observationSeconds + 1)

    expect(only(workspace).effect).toBe('CONFIRMED')
    expect(only(workspace).evidenceGaps).toEqual([])
  })

  it('reports no effect when trustworthy observations show the unit still moving', () => {
    let workspace = acknowledged()
    workspace = advance(workspace, observationSeconds + 1)

    expect(only(workspace).effect).toBe('NOT_OBSERVED')
  })

  it('keeps a silent unit unknown rather than calling it a failure', () => {
    // The rule that matters: NOT_OBSERVED requires evidence.
    let workspace = acknowledged()
    workspace = observeUnit(workspace, unit, { streaming: false })
    workspace = advance(workspace, observationSeconds + 1)

    expect(only(workspace).effect).toBe('UNKNOWN')
    expect(only(workspace).evidenceGaps).toContain('SILENT')
  })

  it('names every reason the evidence will not carry a verdict', () => {
    let workspace = acknowledged()
    workspace = observeUnit(workspace, unit, {
      streaming: false,
      positionTrusted: false,
      streamComplete: false,
    })
    workspace = advance(workspace, observationSeconds + 1)

    expect(only(workspace).evidenceGaps).toEqual([
      'SILENT',
      'STALE_POSITION',
      'INCOMPLETE_STREAM',
    ])
  })

  it('lets an order end while its effect stays unknown', () => {
    // A completed order with an unknown effect is neither a success nor a
    // failure, and the screen has to be able to say so.
    let workspace = acknowledged()
    workspace = simulateReport(workspace, only(workspace).id, 'COMPLETED')
    workspace = observeUnit(workspace, unit, { streaming: false })
    workspace = advance(workspace, observationSeconds + 1)

    expect(only(workspace).status).toBe('COMPLETED')
    expect(only(workspace).effect).toBe('UNKNOWN')
  })

  it('judges a return by the unit moving, not by standing still', () => {
    let workspace = acknowledged('RETURN')
    workspace = observeUnit(workspace, unit, { moving: false })
    workspace = advance(workspace, observationSeconds + 1)
    expect(only(workspace).effect).toBe('NOT_OBSERVED')

    workspace = observeUnit(workspace, unit, { moving: true })
    expect(only(workspace).effect).toBe('CONFIRMED')
  })

  it('treats a cancelled order as nothing to judge', () => {
    const requested = requestOrder(controlled(), unit, 'HOLD')
    const cancelled = cancelOrder(requested, only(requested).id)

    expect(effectOf(only(cancelled), cancelled).effect).toBe('PENDING')
  })
})
