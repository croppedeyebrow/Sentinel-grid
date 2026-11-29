import Ajv2020 from 'ajv/dist/2020'
import addFormats from 'ajv-formats'
import { describe, expect, it } from 'vitest'
import { applyLiveMessage, emptyFeed, liveMessageSchema } from '../entities/live-feed/model'
import { readExample, readSchema } from './publishedContract'

/**
 * The live feed's contract is pinned from both directions, like the mission
 * contract before it: every published message example is validated against the
 * JSON Schema the Go service is tested with, and parsed by the Zod schema the
 * console will receive messages with.
 *
 * The message schema refers to the read contract for its unit and ingest
 * shapes, so both resources are registered here too — a pushed unit is the
 * same unit as a read one, and this is what keeps that true.
 */

function validator() {
  const ajv = new Ajv2020({ strict: false, allErrors: true })
  addFormats(ajv)
  ajv.addSchema(readSchema('operational-picture'))
  ajv.addSchema(readSchema('operational-picture-live-message'))
  ajv.addSchema(readSchema('operational-picture-live-request'))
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

const messages = [
  'operational-picture-live-snapshot',
  'operational-picture-live-units',
  'operational-picture-live-ingest',
] as const

describe('published live message schema', () => {
  it.each(messages)('accepts the %s example', (name) => {
    expect(() => assertValid('operational-picture-live-message', readExample(name))).not.toThrow()
  })

  it('accepts the resync request example', () => {
    expect(() =>
      assertValid('operational-picture-live-request', readExample('operational-picture-live-resync')),
    ).not.toThrow()
  })

  it('refuses a units message with no unit', () => {
    const units = readExample('operational-picture-live-units')

    expect(() =>
      assertValid('operational-picture-live-message', { ...units, units: [] }),
    ).toThrow()
  })
})

describe('the console parses what the contract publishes', () => {
  it.each(messages)('parses the %s example with the Zod schema', (name) => {
    expect(() => liveMessageSchema.parse(readExample(name))).not.toThrow()
  })

  it('applies the published snapshot and then the published delta', () => {
    // The examples are a sequence: revision 1, 2, 3. Running them through the
    // client's rules is what proves the two sides agree on more than shape.
    const snapshot = liveMessageSchema.parse(readExample('operational-picture-live-snapshot'))
    const units = liveMessageSchema.parse(readExample('operational-picture-live-units'))
    const ingest = liveMessageSchema.parse(readExample('operational-picture-live-ingest'))

    const afterSnapshot = applyLiveMessage(emptyFeed, snapshot)
    const afterUnits = applyLiveMessage(afterSnapshot.state, units)
    const afterIngest = applyLiveMessage(afterUnits.state, ingest)

    expect([afterSnapshot.effect, afterUnits.effect, afterIngest.effect]).toEqual([
      'APPLIED',
      'APPLIED',
      'APPLIED',
    ])
    expect(afterIngest.state.revision).toBe(3)
    expect(afterIngest.state.picture?.ingest.state).toBe('NOT_RECEIVING')

    // The delta changed one unit's battery and nothing else about the picture.
    const changed = units.kind === 'UNITS' ? units.units[0] : undefined
    const onScreen = afterIngest.state.picture?.units.find((unit) => unit.id === changed?.id)
    expect(onScreen?.battery.value).toBe(changed?.battery.value)
    expect(afterIngest.state.picture?.units).toHaveLength(
      (readExample('operational-picture-live-snapshot').picture as { units: unknown[] }).units
        .length,
    )
  })
})
