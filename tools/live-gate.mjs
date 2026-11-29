// Measures the live feed's completion gate: after any sequence of deltas, does
// a plain read return the same picture the screen is showing?
//
// It opens the feed, applies what arrives with the same rules the console
// applies, then reads GET /operational-picture and compares. If the two
// disagree, neither can be trusted — the socket and the endpoint would be
// describing different pictures while both looked correct.
//
//   node tools/live-gate.mjs [seconds]
//
// Run a scenario against the gateway while it is connected. Needs nothing but
// Node: the WebSocket client is built in.

const API = process.env.API_BASE_URL ?? 'http://localhost:8080/api/v1'
const ORIGIN = process.env.CONSOLE_ORIGIN ?? 'http://localhost:5173'
const seconds = Number(process.argv[2] ?? 20)

// Verdicts depend on when they were judged, and the push and the read are
// judged at different instants. The gate therefore compares the facts — what
// was measured, when, and what the stream did — and reports verdict
// differences separately rather than failing on a millisecond.
const timeDependent = new Set(['freshness', 'state', 'reconnected', 'silentForSeconds'])

function facts(value) {
  if (Array.isArray(value)) return value.map(facts)
  if (value === null || typeof value !== 'object') return value

  const kept = {}
  for (const [key, inner] of Object.entries(value)) {
    if (timeDependent.has(key)) continue
    kept[key] = facts(inner)
  }
  return kept
}

function verdicts(unit) {
  return {
    status: unit.status,
    position: unit.position.freshness,
    battery: unit.battery.freshness,
    link: unit.link.freshness,
    stream: unit.stream.state,
  }
}

const state = { revision: null, picture: null, resyncs: 0, applied: 0, ignored: 0, gaps: 0 }

function apply(message) {
  if (message.kind === 'SNAPSHOT') {
    state.revision = message.revision
    state.picture = message.picture
    state.applied += 1
    return 'APPLIED'
  }
  if (state.revision === null) return 'RESYNC'
  if (message.revision <= state.revision) {
    state.ignored += 1
    return 'IGNORED'
  }
  if (message.revision > state.revision + 1) {
    state.gaps += 1
    return 'RESYNC'
  }

  if (message.kind === 'UNITS') {
    const changed = new Map(message.units.map((unit) => [unit.id, unit]))
    state.picture = {
      ...state.picture,
      units: state.picture.units.map((unit) => changed.get(unit.id) ?? unit),
    }
  } else {
    state.picture = { ...state.picture, ingest: message.ingest }
  }
  state.revision = message.revision
  state.applied += 1
  return 'APPLIED'
}

const socket = new WebSocket(`${API.replace(/^http/, 'ws')}/operational-picture/live`, {
  headers: { Origin: ORIGIN },
})

socket.addEventListener('message', (event) => {
  const message = JSON.parse(event.data)
  if (apply(message) === 'RESYNC') {
    state.resyncs += 1
    socket.send(JSON.stringify({ kind: 'RESYNC', seenRevision: state.revision }))
  }
})

socket.addEventListener('error', () => {
  console.error('the feed could not be opened')
  process.exit(1)
})

await new Promise((resolve) => socket.addEventListener('open', resolve))
console.log(`feed open, listening for ${seconds}s`)
await new Promise((resolve) => setTimeout(resolve, seconds * 1000))
socket.close()

if (state.picture === null) {
  console.error('nothing was received')
  process.exit(1)
}

const read = await fetch(`${API}/operational-picture`).then((response) => response.json())

console.log(
  `messages applied=${state.applied} ignored=${state.ignored} gaps=${state.gaps} resyncs=${state.resyncs} revision=${state.revision}`,
)

let failures = 0

const pushedUnits = new Map(state.picture.units.map((unit) => [unit.id, unit]))
const readUnits = new Map(read.units.map((unit) => [unit.id, unit]))

if (pushedUnits.size !== readUnits.size) {
  console.error(`unit count: pushed ${pushedUnits.size}, read ${readUnits.size}`)
  failures += 1
}

for (const [id, readUnit] of readUnits) {
  const pushed = pushedUnits.get(id)
  if (pushed === undefined) {
    console.error(`${readUnit.callsign}: missing from the pushed picture`)
    failures += 1
    continue
  }

  const pushedFacts = JSON.stringify(facts(pushed))
  const readFacts = JSON.stringify(facts(readUnit))
  if (pushedFacts !== readFacts) {
    console.error(`${readUnit.callsign}: the facts differ`)
    console.error(`  pushed ${pushedFacts}`)
    console.error(`  read   ${readFacts}`)
    failures += 1
    continue
  }

  const pushedVerdicts = JSON.stringify(verdicts(pushed))
  const readVerdicts = JSON.stringify(verdicts(readUnit))
  const mark = pushedVerdicts === readVerdicts ? 'same' : 'judged later'
  console.log(`${readUnit.callsign.padEnd(6)} facts match, verdicts ${mark} ${readVerdicts}`)
}

if (JSON.stringify(facts(state.picture.site)) !== JSON.stringify(facts(read.site))) {
  console.error('the site profile differs between the pushed and read picture')
  failures += 1
}

console.log(failures === 0 ? 'GATE PASSED' : `GATE FAILED (${failures})`)
process.exit(failures === 0 ? 0 : 1)
