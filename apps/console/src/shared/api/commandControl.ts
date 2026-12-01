import {
  commandControlSchema,
  controlSessionSchema,
  type CommandControlDto,
  type ControlSession,
  type OrderKind,
} from '../../entities/command/model'
import { refusalFrom } from './apiError'
import { API_BASE_URL } from './config'

/**
 * Command & Control endpoints, as published in contracts/README.md.
 *
 * Every write carries the control session the platform issued and, for an
 * order, an idempotency key. Both are headers: they say who is asking and
 * whether this is the same asking, not what is being asked.
 */

const SESSION_HEADER = 'X-Control-Session'
const IDEMPOTENCY_HEADER = 'Idempotency-Key'

/**
 * Where the session key is kept between reloads.
 *
 * It is a per-viewer convenience, like a remembered filter: losing it costs a
 * new session, not any state the platform needs. The platform remains the one
 * that decides whether a key still means anything.
 */
const SESSION_STORAGE_KEY = 'sentinel.control-session'

export function rememberedSession(): string | null {
  try {
    return window.localStorage.getItem(SESSION_STORAGE_KEY)
  } catch {
    return null
  }
}

export function rememberSession(key: string | null): void {
  try {
    if (key === null) window.localStorage.removeItem(SESSION_STORAGE_KEY)
    else window.localStorage.setItem(SESSION_STORAGE_KEY, key)
  } catch {
    // A console in a private window keeps working; it just starts a new
    // session on every reload.
  }
}

async function send(path: string, session: string | null, init: RequestInit = {}): Promise<unknown> {
  const response = await fetch(`${API_BASE_URL}${path}`, {
    ...init,
    headers: {
      ...(init.body === undefined ? {} : { 'Content-Type': 'application/json' }),
      ...(session === null ? {} : { [SESSION_HEADER]: session }),
      ...init.headers,
    },
  })
  if (!response.ok) throw await refusalFrom(response)
  return response.json()
}

/** Asks the platform for a control session. */
export async function startSession(): Promise<ControlSession> {
  const issued = controlSessionSchema.parse(await send('/control-sessions', null, { method: 'POST' }))
  rememberSession(issued.key)
  return issued
}

/** The one read that backs the whole screen. */
export async function getCommandControl(session: string | null): Promise<CommandControlDto> {
  return commandControlSchema.parse(await send('/command-control', session))
}

export async function takeControl(unitId: string, session: string): Promise<CommandControlDto> {
  return commandControlSchema.parse(
    await send(`/units/${encodeURIComponent(unitId)}/control`, session, { method: 'POST' }),
  )
}

export async function releaseControl(unitId: string, session: string): Promise<CommandControlDto> {
  return commandControlSchema.parse(
    await send(`/units/${encodeURIComponent(unitId)}/control`, session, { method: 'DELETE' }),
  )
}

export interface OrderInput {
  unitId: string
  kind: OrderKind
  /** Omitted lets the platform apply its own deadline. */
  validForSeconds?: number
}

/**
 * Orders a unit.
 *
 * The idempotency key is generated per attempt rather than per retry: a
 * browser retry of the same fetch carries the same key, so a lost answer costs
 * a repeat and not a second instruction.
 */
export async function order(input: OrderInput, session: string): Promise<CommandControlDto> {
  return commandControlSchema.parse(
    await send('/commands', session, {
      method: 'POST',
      headers: { [IDEMPOTENCY_HEADER]: crypto.randomUUID() },
      body: JSON.stringify({
        unitId: input.unitId,
        kind: input.kind,
        ...(input.validForSeconds === undefined ? {} : { validForSeconds: input.validForSeconds }),
      }),
    }),
  )
}

export async function approveOrder(
  commandId: string,
  version: number,
  session: string,
): Promise<CommandControlDto> {
  return transition(commandId, 'approve', version, session)
}

export async function cancelOrder(
  commandId: string,
  version: number,
  session: string,
): Promise<CommandControlDto> {
  return transition(commandId, 'cancel', version, session)
}

async function transition(
  commandId: string,
  action: 'approve' | 'cancel',
  version: number,
  session: string,
): Promise<CommandControlDto> {
  return commandControlSchema.parse(
    await send(`/commands/${encodeURIComponent(commandId)}/${action}`, session, {
      method: 'POST',
      body: JSON.stringify({ version }),
    }),
  )
}
