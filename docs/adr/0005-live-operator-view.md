# ADR 0005: Pushing the Operational Picture, and what a screen is allowed to claim

## Status

Accepted — Day 05–06, Telemetry Reliability slice, phase 2 (live operator
view). Phase 1, the ingest and projection path, is
[ADR 0004](0004-telemetry-ingest-and-per-sensor-freshness.md).

## Context

Phase 1 made the platform's knowledge correct: frames are admitted or refused,
the projection never moves a sensor backwards, and the receipt log says what
arrived. None of that reached the operator any faster than the console's ten
second poll.

That gap is not a performance detail. A unit can drop and come back inside one
interval, which is the event an operator most wants to catch and the one most
likely to be missed. Worse, a screen that has stopped updating looks exactly
like a fleet that has gone quiet — the same confusion ADR 0004 §11 solved for
the platform's intake, one layer further out.

`종합_기획_문서/06_React_관제UI.md` asks for a live picture and names WebSocket
as the carrier. What it leaves open is everything below: what is sent, in what
order, what a client does when it misses something, and what the screen says
when it is no longer live.

## Decisions

### 1. Applying drives the push, not a timer

The consumer that applies a receipt is the only place that knows what changed.
A timer would read the projection on a schedule to rediscover what the
consumer had already decided, and would reintroduce exactly the delay this
phase exists to remove. The consumer announces the unit it changed; the feed
turns that into messages.

Announcing never fails an apply. The projection and the receipt are already
stored, and a console that missed a push recovers on its next snapshot — losing
a screen update is not worth losing an apply.

### 2. The pushed unit is re-read and judged like any other unit

A change is re-read through the same reader the endpoint uses and evaluated by
the same domain call. Building the pushed unit from what the consumer held in
memory would be faster and would create a second answer to maintain, so the
socket and the endpoint could describe different pictures while both looked
correct.

The cost is one small query per applied frame; the benefit is that the phase's
completion gate — the pushed picture agreeing with a plain read — holds by
construction rather than by vigilance.

### 3. A delta carries whole units, not field patches

The client replaces a unit by id. Applying the same delta twice leaves the same
screen, no merge rule lives in the browser, and a unit nobody mentioned keeps
its reading and goes on ageing against the policy. Patches would save bandwidth
this scale does not need and would buy a reconciliation the client can get
wrong.

### 4. Revisions are per connection, and a gap is answered with a whole picture

Each message takes the next revision on its own connection. The number answers
"did I miss anything", not "which version of the world is this", so it starts
again for every client.

A client that sees a hole does **not** receive the messages it missed — those
are gone, and a snapshot is the only answer that leaves no doubt. It also does
not apply the message that revealed the gap: a screen built on changes it never
received is worse than one that reloads.

### 5. A resync does not rewind the feed

The answer is a snapshot at the next revision, and the client takes that number
as its new expectation. Rewinding the server's counter would leave a client
that missed one message permanently out of step with it.

### 6. The intake state is sent before the units it explains

When ingest breaks, every unit goes quiet at once. A client that learns "these
units went silent" before "we are not receiving" would have to interpret the
silence without the fact that explains it, so one change carrying both sends
the intake first.

### 7. Nothing is sent for a change that changed nothing

Duplicates and measurements older than what is stored apply nothing, and they
are the common case. A message for them would move the client's revision and
shake the screen for an event the projection ignored. An empty change spends no
revision either.

### 8. A client that cannot keep up is dropped, not quietly trimmed

Each connection has a bounded buffer. Past it the client is not reading, and
trimming its messages to keep it attached would leave it showing a picture
built on changes it never received — a picture nobody can describe. It is
closed with a reason it can report, and it returns to a whole picture on its
next connection.

The hub never waits for a slow client, because it is called from the path that
applies telemetry: blocking there would let one unread socket slow down ingest
for everybody.

### 9. The intake is also watched on a timer

The case that matters most produces no applies at all. When ingest breaks,
nothing arrives, so a change announced only by applying would never be
announced. A two second check reports the intake state when it moves, and
nothing when it has not.

### 10. Falling back to polling is visible, and the two never run together

The screen says `실시간`, `폴링` or `연결 중`. A screen that silently stopped
updating would look like a quiet fleet, which is the mistake this phase exists
to prevent. While the socket carries the picture, polling stops: two sources of
the same picture are two chances to disagree.

### 11. The feed is additive

`GET /api/v1/operational-picture` is unchanged. That is what makes the fallback
possible, keeps the read contract's tests meaningful, and leaves a non-browser
client a way in. The socket adds a way to be told; it does not become the only
way to ask.

### 12. The socket is reachable from the console's origins, and no further

The same origin rules as the read endpoint, enforced at the upgrade: a foreign
origin is refused with 403. Who may watch is authority, which is Day 12
(SEC-01). Answering that question differently here would have to be undone
then.

### 13. The endpoint is tested behind the middleware it runs behind

Twice in this slice a handler was correct, compiled, tested and unreachable: a
resume route whose parameter syntax matched no URL, and an upgrade that the
request-logging middleware refused by swallowing the connection hand-over. Unit
tests cannot see either. The feed is therefore tested through a real socket,
with the production wrapping in place.

## Consequences

- The operator sees a change about as fast as the platform can know it:
  24–40 ms from the gateway answering a frame to the client applying it, where
  the floor used to be a ten second poll.
- The screen's state and the platform's state are separable at last. Liveness,
  the resync notice and which unit just changed are screen facts; the picture
  is the platform's.
- The delta count is an audit trail. It matched the receipt outcomes exactly in
  verification, which is a stronger statement than any single assertion about
  one message.
- Two clients cannot compare notes. Per-connection revisions were the right
  trade for a question the client asks about itself, but they rule out "send me
  everything since revision 7".
- The read path is still the one everything is measured against. Both the
  completion gate and the fallback depend on it, which is an argument for
  keeping it exactly as simple as it is.

## Limitations

- **One instance.** With a second Mission API, each would fan out only the
  changes it applied, so a console would have to connect to both. The consumer
  group is ready for more than one reader; the feed is not.
- **The slow-client drop is not measured live.** The policy is unit tested and
  the close reason is checked over a real socket, but a client that holds a
  connection open while refusing to read it was never built.
- **A resync costs a whole picture.** For six units that is nothing; for a site
  with hundreds it would be worth sending a range of changes instead, which
  needs revisions that mean something beyond one connection.
- **The reconnect backoff reaches fifteen seconds.** A dropped console keeps
  polling in the meantime, so the first moments after a drop are as late as the
  poll interval.
- **No authority.** Anyone who can reach the origin can watch everything the
  picture contains.
- **The push is per unit, per applied frame.** At one frame per unit per five
  seconds this is a query and a message each; a fleet an order of magnitude
  larger would want changes batched over a short window.
- **A snapshot is built by reading the whole picture.** Every connect and every
  resync costs that read, which is fine at this scale and is the thing to watch
  if many consoles reconnect at once.

## What to watch

Metrics are Day 12 work; the logs already carry the facts. The series worth
deriving:

- **Connected clients, and drops by reason.** A rise in `TOO_SLOW` is a client
  or network problem, not a platform one, and it is invisible from the
  projection.
- **Messages per minute against applies per minute.** They should track each
  other; a gap between them means something is being pushed that changed
  nothing, or something changed that was not pushed.
- **Resyncs per client.** A client resyncing repeatedly is dropping messages,
  which the revision numbers can prove and nothing else can.
- **Frame-to-screen latency**, the number this phase exists to keep small.
- **Time spent demoted to polling**, which says whether the socket is actually
  available in practice.
- **Snapshot reads per minute**, since every connect and resync costs one.

## Next improvements

1. Day 07–08 brings command dispatch, which needs the same push path for
   acknowledgements — and the bounded queue and priority rule that phase 1
   deferred.
2. Day 11 replay reads the receipt log; a revision that means something beyond
   one connection would let the live feed and the replay share a vocabulary.
3. Day 12 adds the permission matrix, which decides who may open the socket and
   what they may see on it.
4. More than one Mission API instance, which the feed would have to answer for:
   either a shared bus between instances, or a client that connects to all of
   them.
