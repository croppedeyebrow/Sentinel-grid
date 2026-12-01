import { z } from 'zod'

/**
 * The Command & Control contract as the console parses it.
 *
 * Mirrors `contracts/schemas/command-control.schema.json`, which the Go
 * service is verified against, so a field added on one side alone fails the
 * other side's tests. The two axes are separate types here as well: a status
 * is never assignable to an effect.
 */

const isoDateTime = z.string().datetime({ offset: true })

export const orderKindSchema = z.enum(['HOLD', 'RESUME', 'RETURN'])

export const commandStatusSchema = z.enum([
  'REQUESTED',
  'APPROVED',
  'DISPATCHED',
  'ACKNOWLEDGED',
  'COMPLETED',
  'FAILED',
  'EXPIRED',
  'CANCELLED',
])

export const effectSchema = z.enum(['PENDING', 'CONFIRMED', 'NOT_OBSERVED', 'UNKNOWN'])

export const evidenceGapSchema = z.enum([
  'SILENT',
  'STALE_POSITION',
  'INCOMPLETE_STREAM',
  'TOO_EARLY',
])

export const controlStateSchema = z.enum(['FREE', 'HELD_BY_YOU', 'HELD_BY_OTHER'])

export const controlSchema = z.object({
  state: controlStateSchema,
  /** A session key, never a name: the platform cannot say who is at the console. */
  holder: z.string().min(1).nullable(),
  expiresAt: isoDateTime.nullable(),
  /** Measured against the response's generatedAt, not the browser's clock. */
  remainingSeconds: z.number().int().min(0),
})

export const controlledUnitSchema = z.object({
  unitId: z.string().min(1),
  callsign: z.string().min(1),
  control: controlSchema,
  /** What the platform will accept now; the console offers exactly these. */
  allowedOrders: z.array(orderKindSchema),
  /** What would stop an effect from being judged, visible before ordering. */
  evidenceGaps: z.array(evidenceGapSchema),
})

export const commandSchema = z.object({
  id: z.string().min(1),
  unitId: z.string().min(1),
  callsign: z.string().min(1),
  kind: orderKindSchema,
  status: commandStatusSchema,
  effect: effectSchema,
  evidenceGaps: z.array(evidenceGapSchema),
  version: z.number().int().min(1),
  /** The platform's judgement, not something the console infers. */
  cancellable: z.boolean(),
  /** One order sent twice reads as two dispatches, not as two orders. */
  dispatches: z.number().int().min(0),
  requestedAt: isoDateTime,
  validUntil: isoDateTime,
  approvedAt: isoDateTime.nullable(),
  dispatchedAt: isoDateTime.nullable(),
  acknowledgedAt: isoDateTime.nullable(),
  endedAt: isoDateTime.nullable(),
})

export const controlSessionSchema = z.object({
  key: z.string().min(1),
  expiresAt: isoDateTime,
})

export const commandControlSchema = z.object({
  generatedAt: isoDateTime,
  session: controlSessionSchema.nullable(),
  observationWindowSeconds: z.number().int().min(1),
  units: z.array(controlledUnitSchema),
  commands: z.array(commandSchema),
})

export const createCommandRequestSchema = z.object({
  unitId: z.string().min(1),
  kind: orderKindSchema,
  validForSeconds: z.number().int().min(5).max(600).optional(),
})

export const commandTransitionRequestSchema = z.object({
  version: z.number().int().min(1),
})

export type OrderKind = z.infer<typeof orderKindSchema>
export type CommandStatus = z.infer<typeof commandStatusSchema>
export type Effect = z.infer<typeof effectSchema>
export type EvidenceGap = z.infer<typeof evidenceGapSchema>
export type ControlState = z.infer<typeof controlStateSchema>
export type Control = z.infer<typeof controlSchema>
export type ControlledUnit = z.infer<typeof controlledUnitSchema>
export type CommandDto = z.infer<typeof commandSchema>
export type ControlSession = z.infer<typeof controlSessionSchema>
export type CommandControlDto = z.infer<typeof commandControlSchema>
