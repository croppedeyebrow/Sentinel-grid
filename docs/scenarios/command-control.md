# Command & Control scenario

Scope definition for the Day 07–08 slice, written before any command code
exists. Step 1 of the common slice order in
`docs/00_도메인_수직슬라이스_개발_가이드.md`.

Everything the platform has built so far only *reads*. The Operational Picture
observes, missions plan and judge, telemetry arrives and is projected. This
slice is the first time the platform tells a unit to do something — and the
first time it can be wrong in a way that moves a machine.

That changes what correctness means. A mission judged wrongly is a bad report;
a command applied twice is a unit that stopped twice, or returned when it was
told to hold. So the question this slice answers is not "did the command
arrive" but **"what did we instruct, what were we told, and what can we
actually observe"** — three different facts that the planning documents
deliberately keep apart (`03_Go_임무API_아키텍처.md` §Command·Approval·Effect
Verification).

## Users

| User | Does |
|---|---|
| Patrol operator | Takes control of a unit, orders it to hold, resume or return, and watches the order through request, dispatch, acknowledgement and effect |
| Patrol operator | Needs to know when the platform cannot tell whether an order took effect, and not confuse "no evidence" with "failed" |
| Second operator | Finds the unit already under someone's control, and is told so rather than quietly issuing a conflicting order |
| Reliability engineer | Loses acknowledgements and issues competing orders on purpose, and confirms no unit was told the same thing twice |

## Starting conditions

- Telemetry runs end to end: the gateway admits frames, answers each with a
  receipt, the consumer projects them, and the console is pushed the result
  (ADR 0004, ADR 0005).
- The gateway answers a reconnect with the last sequence it accepted, so a unit
  can resume. Nothing in that handshake carries instructions.
- Missions have a lifecycle with optimistic locking and idempotent creation
  (ADR 0003), which is the pattern command writes will follow.
- There is no authority model: no sign-in, no operator identity, no permission
  matrix. That arrives on Day 12 (SEC-01).
- The simulator sends frames and ignores whatever comes back beyond the
  sequence it needs.

## Flow

1. **An operator takes control.** The platform issues a control session and a
   lease on one unit. A lease is held by exactly one session at a time and
   expires on its own.
2. **An order is requested.** Hold, resume or return, against the unit the
   lease covers, carrying the version the operator read and an idempotency key.
3. **The order is approved and becomes dispatchable.** Approval pins what was
   ordered; after it, the order's content cannot change.
4. **The order rides out on a receipt.** The next frame from that unit is
   answered with the pending order attached. Nothing new is opened to carry it.
5. **The unit acknowledges.** The acknowledgement names the order it is
   answering, so losing one costs a repeat rather than a second effect.
6. **The platform looks for the effect.** Telemetry is compared with what was
   ordered: a unit told to hold should stop moving, a unit told to return
   should get closer to base. Evidence decides, and insufficient evidence is
   reported as such.
7. **The order ends.** Completed, failed, expired, or cancelled — and the
   effect verdict stays separate from the lifecycle throughout.

## Scope: two phases

**Phase 1 — control, orders and effect**

- `ControlLease`: one active lease per unit, server-issued session, expiry,
  renewal, takeover rules.
- `Command`: hold, resume, return. Lifecycle with optimistic locking and an
  idempotency key on creation.
- Dispatch on the telemetry receipt, with a pull endpoint for a unit that wants
  an order sooner than its next frame.
- Acknowledgement, and the rule that a repeated acknowledgement changes
  nothing.
- Effect verification from observations, with `UNKNOWN` when the evidence will
  not carry a verdict.
- Console: take control, order, and watch the two axes.

**Phase 2 — priority and back-pressure**

- The bounded queue phase 1 of telemetry deferred (ADR 0004), with the priority
  rule that only commands make answerable: orders and acknowledgements before
  ordinary telemetry.
- Shedding that counts what it shed, and a refusal a sender can act on.
- The drill the planning document asks for: command latency while telemetry
  floods (`04_Rust_텔레메트리_통신.md` §Telemetry 폭주 중 Command 지연).

## Decisions taken up front

- **Orders ride on the telemetry receipt.** The frame answer already flows back
  to the unit on an authenticated connection, so attaching a pending order
  costs no new connection, no second credential and no re-opening of the mTLS
  question deferred to Day 13. The cost is latency bounded by the unit's frame
  interval, so a unit that wants an order sooner may ask for it — a pull, not a
  push.
- **Three orders: hold, resume, return.** They match the vehicle-side policies
  `도메인_지식/02_무인기_비행_통신_안전.md` says to agree before a mission
  starts, and each has an observable effect, which is what makes effect
  verification demonstrable rather than theoretical. Navigation to a chosen
  point waits: it needs containment rules and arrival judgement of its own.
- **Control is held by a server-issued session, not by a name.** There is no
  authority model yet, so a self-asserted operator name would be a fiction the
  platform appeared to check. A session key the platform issues is a fact it
  can check: it prevents two consoles — or two tabs — from ordering the same
  unit at once. What it cannot do is say *who* is holding control, which is
  recorded as a limitation until Day 12.
- **Only the Mission API writes command state.** The gateway may read pending
  orders and carry them, and it reports what happened on the same stream it
  already publishes to; the consumer applies that. This keeps one writer per
  kind of state, as ADR 0004 §2 does for telemetry.
- **The lifecycle and the effect are separate axes.** This is the third time
  the platform needs the distinction (unit condition versus data quality,
  mission status versus coverage), and the reason is the same: an order can be
  acknowledged and have no visible effect, and the platform must be able to say
  so without calling it either a success or a failure.

## Orders and what they mean

| Order | Instruction | Observable effect |
|---|---|---|
| `HOLD` | Stop where you are and wait | The position stops moving beyond the site's position tolerance |
| `RESUME` | Continue the patrol | The position starts moving again |
| `RETURN` | Come back to base | The distance to the site centre decreases |

Each order carries a moment it stops being worth doing (`validUntil`). An order
that reaches a unit after that is discarded by the unit and recorded as
expired, because `도메인_지식/02_무인기_비행_통신_안전.md` requires a reconnecting
unit to reconcile state and **discard expired commands** rather than execute a
stale instruction.

## Lifecycle

| Status | Meaning | Next |
|---|---|---|
| `REQUESTED` | Ordered, not yet approved | `APPROVED`, `CANCELLED` |
| `APPROVED` | Content pinned, waiting to go out | `DISPATCHED`, `CANCELLED`, `EXPIRED` |
| `DISPATCHED` | Attached to a receipt and sent | `ACKNOWLEDGED`, `EXPIRED` |
| `ACKNOWLEDGED` | The unit says it has it | `COMPLETED`, `FAILED`, `EXPIRED` |
| `COMPLETED` | The unit reports it is done | — |
| `FAILED` | The unit reports it could not | — |
| `EXPIRED` | Its moment passed before it could land | — |
| `CANCELLED` | Withdrawn before it was acknowledged | — |

Rules every transition follows:

- **The lease is re-checked at every write**, not only at request time. A lease
  that expired between requesting and approving is a lease nobody holds, and
  `CMD-01` asks for authority, lease, expiry and idempotency to be re-verified.
- **Transitions carry the version the caller read.** A stale version is refused
  with `STALE_VERSION`, exactly as mission transitions are (ADR 0003 §6).
- **Creation requires an `Idempotency-Key`.** A retried request returns the
  order created the first time rather than a second order.
- **A repeated acknowledgement changes nothing.** Dispatch is at-least-once —
  a receipt may carry the same order twice if the acknowledgement was lost — so
  the unit answers by order id and the platform applies the first answer only.
- **Cancellation after acknowledgement is not cancellation.** Once a unit has
  the order, withdrawing it is a new order (hold, or resume), not an erasure of
  the old one. The platform will not claim to have un-sent something.

## Effect verification

The lifecycle says what we were told. The effect says what we can see.

| Effect | Meaning |
|---|---|
| `PENDING` | Not judged yet: the order has not been acknowledged, or not enough time has passed |
| `CONFIRMED` | Trustworthy observations show the instructed change |
| `NOT_OBSERVED` | Trustworthy observations show the change did **not** happen |
| `UNKNOWN` | The deciding evidence is not trustworthy — the unit is silent, its position is stale, or its stream has holes |

The rule that matters: **`NOT_OBSERVED` requires evidence**, the same way a
missed checkpoint does (ADR 0003 §4). A unit that stops reporting after being
told to hold is `UNKNOWN`, never a failure. A `COMPLETED` order whose effect is
`UNKNOWN` is shown as exactly that: the unit said it did it, and the platform
cannot confirm it.

## Success

- Two operators cannot hold the same unit at once, and the second is told who
  holds it and until when.
- The same order requested twice with one idempotency key is one order.
- A lost acknowledgement costs a repeat, never a second effect: the unit
  receives the order again and the platform still counts one.
- An order that outlives its moment is discarded rather than executed late.
- A unit told to hold and observed to stop reads `COMPLETED` / `CONFIRMED`; the
  same unit gone silent reads `COMPLETED` / `UNKNOWN`, and the screen says
  which.
- The console separates request, dispatch, acknowledgement and effect, so an
  operator can see where an order actually is.
- **The completion gate:** under competing orders and lost acknowledgements, no
  unit is ever instructed twice for one order, and no result is claimed without
  evidence.

## Failure outcomes to exercise

| Fault injected | Expected |
|---|---|
| Two operators order the same unit | The second write is refused with the holder and the expiry, and no order is created |
| Lease expires mid-order | The next write is refused; the order already dispatched is not cancelled by the expiry |
| Acknowledgement lost | The order rides out again; the unit answers by id; the platform records one acknowledgement |
| Acknowledgement arrives twice | The second changes nothing |
| Order arrives after `validUntil` | Discarded by the unit, recorded as `EXPIRED`, never executed |
| Unit never acknowledges | Stays `DISPATCHED` until it expires, and the effect stays `PENDING` then `UNKNOWN` |
| Unit acknowledges, then goes silent | `ACKNOWLEDGED` with effect `UNKNOWN` — not a failure |
| Unit acknowledges and ignores the order | Effect `NOT_OBSERVED`, because the observations are trustworthy and show no change |
| Competing orders from one session | The second is accepted only if the first has ended; otherwise refused as a conflict |
| Cancel racing a dispatch | Either cancelled before dispatch or not at all; never both |
| Stream unavailable when dispatching | The order stays dispatchable and is not marked sent; unconfirmed state is preserved (`04_Rust_텔레메트리_통신.md` §37) |
| Retried creation with the same key | One order, returned twice |
| Telemetry flood delays a command | *(Phase 2)* Orders and acknowledgements go first, and what was shed is counted |

## Out of scope for this slice

- mTLS and device identity (Day 13), which is why control is a session key and
  not a credential.
- The permission matrix — who may take control of what (Day 12, SEC-01).
- Navigation orders, geofence enforcement and arrival judgement.
- Autonomy: the platform never issues an order by itself in this slice.
- Replay of command history (Day 11), though the receipt log keeps what
  arrived.

## Screen draft (step 2)

Built on mock data at `/control`, before the API exists, so the states an
operator has to read are discovered rather than guessed at. The platform's side
— dispatch, acknowledgement, the unit's report, time passing, what the unit is
observed doing — is a panel marked **Mock**, because the states worth designing
for cannot be seen otherwise: nobody can review "what a lost acknowledgement
looks like" without being able to lose one.

| Region | Shows | Why |
|---|---|---|
| Unit list | Control state per unit — none, mine, another session — and whether its observations can be trusted | An operator picks a unit by whether they *can* order it, and by whether an order's effect would be judgeable at all |
| Control panel | The lease and its countdown, with take / renew / release | A lease that expires silently mid-order is the failure an operator must see coming |
| Order buttons | Only the orders that make sense now, disabled with the reason otherwise | Offering `RESUME` to a unit that was never held would be a button that can only fail |
| Order card | Lifecycle chip **and** effect chip, never merged | The two axes are the point of the slice; one word like "성공" would erase the distinction |
| Order card | Why an effect cannot be judged — silent, stale position, incomplete stream, too early | A verdict without its reason leaves the operator nothing to fix |
| Order card | Dispatch count, request time, deadline, acknowledgement time | A repeat after a lost acknowledgement must read as one order sent twice, not as two orders |
| Refusal banner | The refusal code and the facts behind it | `CONTROL_HELD` without a holder and an expiry leaves the operator nothing to do |

### What the screen discovered

Writing it found seven things the API will have to carry, and one it must not:

1. **The orders that are currently sensible must come from the server.**
   Whether `RESUME` means anything depends on what the platform believes the
   unit is doing, and a console deriving that for itself would be a second
   opinion. This is the `allowedTransitions` lesson from ADR 0003 again, so the
   response carries the orders a unit will accept.
2. **The evidence gaps must travel with the effect verdict.** `UNKNOWN` on its
   own is unactionable; `UNKNOWN` because the unit is silent, or because its
   position is stale, tells the operator where to look.
3. **A refusal must carry the holder and the expiry.** The screen can only say
   "wait 90 seconds or ask them to release it" if the refusal says until when.
4. **The lease countdown needs the server's clock.** The console must measure
   the countdown against the moment the server answered, not against the
   browser's clock, exactly as unit ages are measured against `generatedAt`.
5. **Whether an order can still be withdrawn is the server's judgement.** The
   console must not infer "cancellable" from a status it may be reading late;
   it is published, like the transitions a mission allows.
6. **An order's deadline is shorter than a lease, and they expire separately.**
   How long an instruction is worth carrying out has nothing to do with how
   long an operator keeps control, and the mock made that obvious the moment
   both were two minutes: nothing could distinguish "lease lapsed" from "order
   expired".
7. **Approving an order that has already ended needs a refusal of its own.** The
   screen may still show it as pending while its moment passed, and a button
   that quietly does nothing is worse than one that says the screen is stale.

And the one thing the screen must **not** have: a way to take control away from
a live lease. Forced takeover is a real operational need — an operator can walk
away mid-order — but there is nobody to attribute it to until Day 12, so a
takeover button would record an action without an actor. Expiry is the only
path to another session's unit in this phase, which is recorded as a
limitation.

## Verification plan

| What | Where |
|---|---|
| Lease exclusivity, expiry and renewal | Go domain tests, table driven |
| Lifecycle transitions, legal and illegal | Go domain tests |
| Idempotent creation and acknowledgement | Go application tests; integration test against PostgreSQL |
| Effect verification, including every `UNKNOWN` case | Go domain tests over observation fixtures |
| Dispatch on a receipt, and the pull endpoint | Rust unit tests; contract round trip |
| Expired order discarded by the unit | Python simulator test |
| Concurrency | Integration test: two writers, one unit, one lease |
| Lost and repeated acknowledgement | Simulator fault injection, measured end to end |
| No duplicate effect — the gate | End to end: competing orders and dropped acknowledgements against the real stack, then the command log compared with what the unit was actually told |
| Console states | Console tests for request, dispatch, acknowledgement, effect and conflict |
