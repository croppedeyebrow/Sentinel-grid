# API contracts

Every schema here is validated from both sides: the Go service checks its
responses against these files in its tests, and the console parses the same
examples with its Zod schemas. Changing one side alone breaks the other side's
tests on purpose.

## Endpoints

### Operational Picture (Day 01–02)

| Method | Path | Request | Response |
| --- | --- | --- | --- |
| GET | `/api/v1/operational-picture` | — | [operational-picture.schema.json](schemas/operational-picture.schema.json) |

### Operational Picture live feed (Day 05–06, phase 2)

| Method | Path | Direction | Payload |
| --- | --- | --- | --- |
| GET (WebSocket upgrade) | `/api/v1/operational-picture/live` | server → client | [operational-picture-live-message.schema.json](schemas/operational-picture-live-message.schema.json) |
| | | client → server | [operational-picture-live-request.schema.json](schemas/operational-picture-live-request.schema.json) |

The feed is **additive**: `GET /api/v1/operational-picture` keeps working
unchanged, which is what lets a console fall back to polling when the socket is
unavailable and say so on screen.

| Message | When | Carries |
| --- | --- | --- |
| `SNAPSHOT` | On connect, and in answer to a resync | The whole picture, exactly the read response |
| `UNITS` | A unit's projection changed | Only the changed units, whole, never an empty list |
| `INGEST` | The platform's intake changed **state** | The `ingest` object |
| `RESYNC` | Client saw a hole in the revisions | Nothing but the revision it last applied |

Rules the messages obey, and which both sides' tests assert:

- **A feed opens with a snapshot.** A delta without a base is not a picture.
- **`revision` increases by one per message, per connection.** It answers "did
  I miss anything", not "which version of the world is this", so it starts
  again for each client and a resync does not rewind it — the client takes the
  snapshot's revision as its new expectation.
- **A gap is not applied.** A client that can tell it missed a message asks for
  the whole picture instead of rendering one built on changes it never
  received.
- **Nothing is sent for a change that changed nothing.** Duplicates and
  measurements older than what is stored apply nothing and spend no revision.
- **The intake state goes before the units it explains**, so a client never has
  to interpret a unit's silence without the fact behind it. A newer
  `lastEventAt` alone is not a state change and is not pushed; it travels with
  the next snapshot.
- **A delta carries whole units, not field patches.** The client replaces by
  id, so applying the same message twice leaves the same screen and no merge
  rule lives in the browser. A unit nobody mentioned keeps its reading and goes
  on ageing against the policy.

Why the feed is shaped this way is recorded in
[ADR 0005](../docs/adr/0005-live-operator-view.md).

The unit and `ingest` shapes are **referenced** from the read contract rather
than restated: a pushed unit is the same unit. Both resources are registered
when the message schema is compiled, so changing the read shape fails the live
feed's tests too.

### Patrol Mission (Day 03–04)

| Method | Path | Request | Success | Notes |
| --- | --- | --- | --- | --- |
| GET | `/api/v1/missions` | — | 200 [patrol-mission-list.schema.json](schemas/patrol-mission-list.schema.json) | Newest plan first |
| GET | `/api/v1/missions/{id}` | — | 200 [patrol-mission.schema.json](schemas/patrol-mission.schema.json) | |
| POST | `/api/v1/missions` | [create request](schemas/patrol-mission-create-request.schema.json) | 201 mission | `Idempotency-Key` header required |
| POST | `/api/v1/missions/{id}/checkpoints` | checkpoint entry of the create request | 200 mission | Draft only |
| DELETE | `/api/v1/missions/{id}/checkpoints/{checkpointId}` | — | 200 mission | Draft only |
| POST | `/api/v1/missions/{id}/assignments` | `{ "unitId": "…" }` | 200 mission | Draft only |
| DELETE | `/api/v1/missions/{id}/assignments/{unitId}` | — | 200 mission | Draft only |
| POST | `/api/v1/missions/{id}/approve` | [transition request](schemas/patrol-mission-transition-request.schema.json) | 200 mission | Freezes the plan |
| POST | `/api/v1/missions/{id}/start` | transition request | 200 mission | |
| POST | `/api/v1/missions/{id}/complete` | transition request | 200 mission | |
| POST | `/api/v1/missions/{id}/abort` | transition request | 200 mission | `reason` required |

Checkpoints and assignments are sub-resources of a mission, not standalone
ones: approval freezes them to the mission version, so they cannot be shared or
edited from elsewhere. The reasoning is recorded in
[the mission scenario](../docs/scenarios/patrol-mission.md).

### Telemetry Gateway (Day 05–06)

A separate service — the Rust communication boundary. It is the only writer of
telemetry: nothing else accepts frames, and the simulator holds no database
credentials.

| Method | Path | Request | Success | Notes |
| --- | --- | --- | --- | --- |
| POST | `/api/v1/telemetry/frames` | [frame](schemas/telemetry-frame.schema.json) | 202 [receipt](schemas/telemetry-receipt.schema.json) | `Authorization: Bearer <token>` required |
| GET | `/api/v1/telemetry/units/{unitId}/resume` | — | 200 [resume point](schemas/telemetry-resume.schema.json) | Reconnect handshake |
| GET | `/health/live` | — | 200 | Does not touch the stream |
| GET | `/health/ready` | — | 200 / 503 | 503 while the stream cannot be published to |

A frame may report any subset of the sensors, and it carries the moment the
values were **measured**, which is not the moment they arrive. Both times
travel with the event, because freshness means different things in the live
picture and in a mission's coverage — see
[ADR 0003](../docs/adr/0003-patrol-mission-lifecycle-and-coverage.md) §3. What
the gateway admits, what it records and what it refuses to do is recorded in
[ADR 0004](../docs/adr/0004-telemetry-ingest-and-per-sensor-freshness.md).

The receipt tells the sender where its frame sat in the session's sequence
(`ACCEPTED`, `DUPLICATE`, `OUT_OF_ORDER`, `GAP`) and the resume point for a
reconnect. Refusals use [telemetry-error.schema.json](schemas/telemetry-error.schema.json),
whose vocabulary is the gateway's own: these are communication faults, not
mission faults.

### Telemetry stream

The gateway publishes [telemetry-event.schema.json](schemas/telemetry-event.schema.json)
to Redis Streams, and the Go consumer both applies it and stores it as the
receipt log. **Everything that arrived appears there, including what was
refused**, because `종합_기획_문서/07_데이터베이스_이벤트_아키텍처.md` requires
the fact of receipt to survive even when the value is not applied. A refused
frame may not have parsed, so its unit, session and sequence can be null; an
applied one never can.

The Operational Picture response carries what the projection makes of all this.
Each observation holds its own `observedAt` and `receivedAt`, so one sensor can
be stale beside a current one, and each unit carries a `stream` object:
`state` (`STREAMING`, `SILENT`, `NEVER_SEEN`), `sessionId`, `sessionStartedAt`,
`lastReceivedAt`, `reconnected`, `missingFrames` and `rejectedFrames`.

The response also carries `ingest`, the platform's account of its own intake:
`state` (`RECEIVING`, `NOT_RECEIVING`, `UNKNOWN`) and `lastEventAt`. It is
published separately from the units because a broken intake makes **every**
unit go silent at once, and a client that only had per-unit silence would
report a lost fleet instead of a lost pipe. `UNKNOWN` is what an instance that
does not run the intake path reports — it never vouches for a path it has not
touched. Per-unit facts are left as they are; the platform adds its own fact
rather than rewriting theirs.

`sessionStartedAt` is a **measurement** time — when the current session's first
frame was measured, not when it arrived. A session change is judged by
measurement order, because a delayed frame is measured early and received late:
comparing the two clocks would let the network decide which session a unit is
on, and a frame of a session that already ended would wind the stream back.

### Command & Control (Day 07–08)

Writes that move a machine. Every one of them re-checks three things — the
control lease, its expiry, and the revision the caller read — because a lease
held when an order was requested may be nobody's by the time it is approved
(`10_도메인모델_요구사항.md` CMD-01).

| Method | Path | Request | Success | Notes |
| --- | --- | --- | --- | --- |
| POST | `/api/v1/control-sessions` | — | 201 [control-session](schemas/control-session.schema.json) | The platform issues the key; a caller cannot name itself |
| GET | `/api/v1/command-control` | — | 200 [command-control](schemas/command-control.schema.json) | One read backs the whole screen |
| POST | `/api/v1/units/{unitId}/control` | — | 200 picture | Takes or extends control |
| DELETE | `/api/v1/units/{unitId}/control` | — | 200 picture | Gives it back |
| POST | `/api/v1/commands` | [create request](schemas/patrol-command-create-request.schema.json) | 201 picture | `Idempotency-Key` required |
| POST | `/api/v1/commands/{id}/approve` | [transition request](schemas/patrol-command-transition-request.schema.json) | 200 picture | Pins what was ordered |
| POST | `/api/v1/commands/{id}/cancel` | transition request | 200 picture | Only before the unit has it |

Every write carries **`X-Control-Session`**, the key the platform issued. It is
a header rather than a field for the same reason `Idempotency-Key` is: it says
who is asking, not what is being asked. It identifies a console session and not
a person — there is no authority model until Day 12, so what it prevents is two
consoles ordering one unit at once, not a malicious takeover.

**Two axes, as everywhere else in this platform.** `status` is what we
instructed and what the unit told us; `effect` is what the platform can
observe. They are never merged:

| Axis | Values |
| --- | --- |
| `status` | `REQUESTED` `APPROVED` `DISPATCHED` `ACKNOWLEDGED` `COMPLETED` `FAILED` `EXPIRED` `CANCELLED` |
| `effect` | `PENDING` `CONFIRMED` `NOT_OBSERVED` `UNKNOWN` |

`NOT_OBSERVED` requires evidence. A unit that goes silent after acknowledging
an order is `UNKNOWN`, never a failure, and an order can read `COMPLETED` with
`UNKNOWN` beside it: the unit said it did it and the platform cannot confirm it.
`evidenceGaps` travels with every verdict, because `UNKNOWN` on its own leaves
an operator nothing to fix.

What the response publishes rather than letting a client derive it:

- **`allowedOrders`** per unit. Whether `RESUME` means anything depends on what
  the platform believes the unit is doing; a console deciding that would be a
  second opinion, exactly as with a mission's `allowedTransitions`.
- **`cancellable`** per order. Once the unit has the order, withdrawing it is a
  new order and not an erasure, and a console reading a status late must not
  offer a cancel that cannot happen.
- **`generatedAt`**, which every countdown is measured against. A console on a
  skewed clock would otherwise show a lease expiring at the wrong moment.
- **`observationWindowSeconds`**, so the screen can say what it is waiting for
  before a verdict is possible.
- **`dispatches`**, because dispatch is at-least-once: a repeat after a lost
  acknowledgement must read as one order sent twice, not as two orders.

An order's `validUntil` is shorter than a lease and expires separately: how
long an instruction is worth carrying out has nothing to do with how long an
operator keeps control. An order that reaches a unit after it is discarded by
the unit, which `도메인_지식/02_무인기_비행_통신_안전.md` requires of a
reconnecting unit.

Why the slice is shaped this way is recorded in
[the scenario](../docs/scenarios/command-control.md).

## Rules every mutation follows

**Optimistic locking.** Each transition body carries `version`, the revision
the caller last read. A transition built on an older version is refused with
`STALE_VERSION` rather than overwriting the other operator's outcome. The
response always carries the new version.

**Idempotency.** `POST /api/v1/missions` requires an `Idempotency-Key` header.
Repeating a request with the same key returns the mission created the first
time instead of creating a second one.

**Refusals are contract.** Failures return
[api-error.schema.json](schemas/api-error.schema.json) with a `code` the client
keys off, and `details` carrying the facts needed to act — which unit conflicts,
which checkpoint lies outside the area, which version was expected.

## Error codes

| Code | HTTP | Meaning |
| --- | --- | --- |
| `INVALID_REQUEST` | 400 | Body does not match the request schema |
| `MISSION_NOT_FOUND` | 404 | No mission with that id |
| `CHECKPOINT_NOT_FOUND` | 404 | No checkpoint with that id on this mission |
| `PATROL_AREA_NOT_FOUND` | 404 | The plan references an unknown area |
| `UNIT_NOT_FOUND` | 404 | The assignment references an unknown unit |
| `NO_CHECKPOINTS` | 422 | Approval needs at least one checkpoint |
| `NO_ASSIGNMENT` | 422 | Approval needs at least one assigned unit |
| `INVALID_WINDOW` | 422 | The operating window ends before it starts |
| `CHECKPOINT_OUTSIDE_AREA` | 422 | A checkpoint lies outside the patrol area |
| `ASSIGNMENT_CONFLICT` | 409 | A unit is already committed to an overlapping window |
| `TRANSITION_NOT_ALLOWED` | 409 | Not a legal transition from the current state |
| `STALE_VERSION` | 409 | The mission changed since the caller read it |
| `ABORT_REASON_REQUIRED` | 422 | An abort without a reason is not an abort |
| `UNKNOWN_ABORT_REASON` | 422 | The reason is not one the platform knows |
| `NOT_DRAFT` | 409 | The plan is frozen and can no longer be edited |
| `NOT_PROVISIONED` | 503 | No Site Profile is configured yet |
| `PROJECTION_UNAVAILABLE` | 503 | The projection store cannot be reached |

## Command & Control codes

Control and orders refuse with facts an operator can act on, not prose.

| Code | HTTP | Meaning | Details |
| --- | --- | --- | --- |
| `CONTROL_HELD` | 409 | Another session holds the unit | `heldBy`, `until` |
| `CONTROL_NOT_HELD` | 409 | The caller holds nothing to act with | `unitId` |
| `LEASE_EXPIRED` | 409 | The lease lapsed before the write | `unitId` |
| `ORDER_IN_FLIGHT` | 409 | The unit already has an unfinished order | `commandId`, `commandStatus` |
| `ORDER_NOT_CANCELLABLE` | 409 | The unit already has the order | `commandId`, `commandStatus` |
| `ORDER_ENDED` | 409 | The order has finished; the screen is stale | `commandId`, `commandStatus` |
| `NOT_ORDERABLE` | 422 | Not an order this unit can take now | `kind`, `allowedOrders` |
| `UNKNOWN_ORDER` | 422 | Not an order the platform knows | `kind` |
| `COMMAND_NOT_FOUND` | 404 | No order with that id |

A lapsed lease is **nobody's**: it is not released, transferred or renewable,
which is how a unit whose holder walked away becomes available again without a
takeover nobody could be held accountable for. Renewal therefore refuses an
expired lease rather than extending control the operator had already lost.

## Telemetry gateway codes

The gateway refuses frames, not requests, so it has its own vocabulary. Every
refusal is still recorded as received, with the code and the facts.

| Code | HTTP | Meaning |
| --- | --- | --- |
| `UNAUTHENTICATED` | 401 | Missing or wrong token |
| `MALFORMED_FRAME` | 400 | Not a frame: bad JSON, missing or undeclared field, empty identifier |
| `FRAME_TOO_LARGE` | 413 | Larger than the gateway accepts; refused before parsing |
| `NO_SENSOR_VALUE` | 422 | The frame reports no sensor, so there is nothing to apply |
| `VALUE_OUT_OF_RANGE` | 422 | A reported value cannot be true (`battery=150`, latitude 95) |
| `INVALID_SEQUENCE` | 422 | Sequence numbers start at 1 |
| `MEASURED_IN_FUTURE` | 422 | Measured further ahead of the gateway clock than the allowed skew |
| `UNKNOWN_UNIT` | 404 | The frame names a unit the platform does not know |
| `STREAM_UNAVAILABLE` | 503 | The gateway cannot publish, so it refuses rather than accepting what it cannot forward |

Publication is synchronous: a frame is answered once it is on the stream, so a
burst is absorbed as latency, not as shedding. There is no `OVERLOADED` code
because nothing can emit one yet — load shedding needs a bounded queue and a
priority rule between telemetry and commands, which arrives with command
dispatch (Day 07–08). What is bounded today is the stream itself, which is
trimmed to a maximum length as it is written.

## Reading the mission resource

`status` and checkpoint `state` answer different questions and must not be
collapsed:

- `status` is the mission lifecycle: `DRAFT`, `READY`, `ACTIVE`, `COMPLETED`,
  `ABORTED`.
- checkpoint `state` is the coverage judgement: `PLANNED` (not judged yet),
  `VISITED` (a trusted observation passed it inside the window), `MISSED` (the
  window was observed reliably and nothing passed), `UNKNOWN` (the deciding
  evidence is not trustworthy).

A running mission therefore has no `MISSED` checkpoints — the unit may still
get there. `coverage.visited + coverage.missed` is below `coverage.total`
whenever checkpoints remain `PLANNED` or `UNKNOWN`, and clients must show that
gap rather than normalise it away.
