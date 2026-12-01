import Ajv2020 from 'ajv/dist/2020'
import addFormats from 'ajv-formats'
import { describe, expect, it } from 'vitest'
import {
  commandControlSchema,
  commandTransitionRequestSchema,
  controlSessionSchema,
  createCommandRequestSchema,
} from '../entities/command/model'
import { apiErrorSchema } from '../entities/mission/model'
import { readExample, readSchema } from './publishedContract'

/**
 * The Command & Control contract, pinned from both directions: every published
 * example is validated against the JSON Schema the Go service is tested with,
 * and parsed by the Zod schema the console reads responses with.
 */

function validator() {
  const ajv = new Ajv2020({ strict: false, allErrors: true })
  addFormats(ajv)
  ajv.addSchema(readSchema('command-control'))
  ajv.addSchema(readSchema('control-session'))
  ajv.addSchema(readSchema('patrol-command-create-request'))
  ajv.addSchema(readSchema('patrol-command-transition-request'))
  ajv.addSchema(readSchema('api-error'))
  return ajv
}

function assertValid(schemaId: string, instance: unknown) {
  const ajv = validator()
  const validate = ajv.getSchema(`https://sentinel-grid.local/schemas/${schemaId}.schema.json`)
  if (validate === undefined) throw new Error(`schema ${schemaId} did not compile`)

  if (!validate(instance)) {
    throw new Error(`${schemaId}: ${ajv.errorsText(validate.errors)}`)
  }
}

const picture = readExample('command-control')

describe('published command schemas', () => {
  it.each([
    ['command-control', 'command-control'],
    ['control-session', 'control-session'],
    ['patrol-command-create-request', 'patrol-command-create-request'],
    ['patrol-command-transition-request', 'patrol-command-transition-request'],
    ['api-error', 'command-control-refusal'],
  ])('accepts the %s example', (schemaId, exampleName) => {
    expect(() => assertValid(schemaId, readExample(exampleName))).not.toThrow()
  })

  it('parses a control refusal through the one error vocabulary', () => {
    // Every refusal in the platform goes through the same shape and the same
    // code list, so a command refusal is not a special case the console has to
    // learn separately.
    const refusal = apiErrorSchema.parse(readExample('command-control-refusal'))

    expect(refusal.code).toBe('CONTROL_HELD')
    expect(refusal.details?.heldBy).toBeDefined()
    expect(refusal.details?.until).toBeDefined()
  })

  it('refuses a command without its evidence gaps', () => {
    const broken = structuredClone(picture) as { commands: Array<Record<string, unknown>> }
    delete broken.commands[0].evidenceGaps

    expect(() => assertValid('command-control', broken)).toThrow()
  })
})

describe('the console parses what the contract publishes', () => {
  it('parses the picture', () => {
    const parsed = commandControlSchema.parse(picture)

    expect(parsed.observationWindowSeconds).toBeGreaterThan(0)
    expect(parsed.session?.key).toBeDefined()
    expect(parsed.units.length).toBeGreaterThan(0)
  })

  it('parses the session and the two request bodies', () => {
    expect(() => controlSessionSchema.parse(readExample('control-session'))).not.toThrow()
    expect(() =>
      createCommandRequestSchema.parse(readExample('patrol-command-create-request')),
    ).not.toThrow()
    expect(() =>
      commandTransitionRequestSchema.parse(readExample('patrol-command-transition-request')),
    ).not.toThrow()
  })

  it('carries the case this slice exists for', () => {
    // An order the unit reported done, whose effect the platform cannot
    // confirm. The example holds it so neither side can quietly stop
    // supporting it.
    const parsed = commandControlSchema.parse(picture)
    const unconfirmed = parsed.commands.find(
      (command) => command.status === 'COMPLETED' && command.effect === 'UNKNOWN',
    )

    expect(unconfirmed).toBeDefined()
    expect(unconfirmed?.evidenceGaps.length).toBeGreaterThan(0)
  })

  it('carries an order sent more than once', () => {
    const parsed = commandControlSchema.parse(picture)
    const resent = parsed.commands.find((command) => command.dispatches > 1)

    expect(resent).toBeDefined()
    // One order, two dispatches — not two orders.
    expect(parsed.commands.filter((command) => command.id === resent?.id)).toHaveLength(1)
  })

  it('tells the console which orders a unit would accept, and which it holds', () => {
    const parsed = commandControlSchema.parse(picture)

    const mine = parsed.units.find((unit) => unit.control.state === 'HELD_BY_YOU')
    expect(mine?.allowedOrders.length).toBeGreaterThan(0)
    expect(mine?.control.remainingSeconds).toBeGreaterThan(0)

    const theirs = parsed.units.find((unit) => unit.control.state === 'HELD_BY_OTHER')
    expect(theirs?.control.holder).toBeDefined()
    expect(theirs?.control.expiresAt).not.toBeNull()
    // A unit somebody else holds offers nothing.
    expect(theirs?.allowedOrders).toEqual([])
  })

  it('refuses a payload that merges the lifecycle into the effect', () => {
    const merged = structuredClone(picture) as { commands: Array<Record<string, unknown>> }
    merged.commands[0].effect = 'COMPLETED'

    expect(() => commandControlSchema.parse(merged)).toThrow()
  })
})
