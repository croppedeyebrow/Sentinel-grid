-- Command & Control, Day 07-08.
--
-- The first tables this platform writes that can move a machine. Two of the
-- rules the slice promises are enforced here rather than only in the service,
-- because they are the ones concurrency breaks:
--
--   * one live lease per unit, which is a primary key;
--   * one unfinished order per unit, which is a partial unique index.
--
-- ADR 0003 recorded the mission assignment race as a limitation precisely
-- because it could not be expressed this way. This one can, so it is.

CREATE TABLE control_sessions (
    -- Issued by the platform. A caller cannot name itself: there is no
    -- authority model until Day 12, so a self-asserted operator name would be
    -- a fiction the platform appeared to check.
    key        text PRIMARY KEY,
    created_at timestamptz NOT NULL DEFAULT now(),
    -- Sessions lapse so a console left open does not hold control for ever.
    expires_at timestamptz NOT NULL,
    CONSTRAINT control_sessions_window CHECK (expires_at > created_at)
);

CREATE TABLE control_leases (
    -- One row per unit is the exclusivity rule: the database refuses a second
    -- holder, so two operators racing cannot both win.
    patrol_unit_id uuid PRIMARY KEY REFERENCES patrol_units (id) ON DELETE CASCADE,
    session_key    text NOT NULL REFERENCES control_sessions (key) ON DELETE CASCADE,
    acquired_at    timestamptz NOT NULL,
    -- A lapsed lease is nobody's: it is not released, transferred or
    -- renewable, which is how a unit whose holder walked away becomes
    -- available again without a takeover nobody could be held accountable for.
    expires_at     timestamptz NOT NULL,
    CONSTRAINT control_leases_window CHECK (expires_at > acquired_at)
);

CREATE INDEX control_leases_session ON control_leases (session_key);

CREATE TABLE patrol_commands (
    id             uuid PRIMARY KEY,
    patrol_unit_id uuid NOT NULL REFERENCES patrol_units (id) ON DELETE CASCADE,
    kind           text NOT NULL CHECK (kind IN ('HOLD', 'RESUME', 'RETURN')),
    status         text NOT NULL CHECK (status IN (
        'REQUESTED', 'APPROVED', 'DISPATCHED', 'ACKNOWLEDGED',
        'COMPLETED', 'FAILED', 'EXPIRED', 'CANCELLED')),
    -- The session that ordered it, kept so a later write can be checked
    -- against the lease that authorised the first one. The session may lapse
    -- while the order lives, so the reference does not cascade away the order.
    session_key    text NOT NULL,

    requested_at   timestamptz NOT NULL,
    -- Shorter than a lease and expiring separately: how long an instruction is
    -- worth carrying out has nothing to do with how long an operator keeps
    -- control.
    valid_until    timestamptz NOT NULL,
    approved_at     timestamptz,
    dispatched_at   timestamptz,
    acknowledged_at timestamptz,
    ended_at        timestamptz,

    -- Dispatch is at-least-once, so a repeat after a lost acknowledgement is
    -- counted rather than refused. One order sent twice is not two orders.
    dispatches     integer NOT NULL DEFAULT 0 CHECK (dispatches >= 0),
    -- The revision a write must carry, as mission transitions do.
    version        integer NOT NULL DEFAULT 1 CHECK (version >= 1),
    -- A retried creation returns the order made the first time instead of
    -- creating a second instruction.
    idempotency_key text NOT NULL,

    CONSTRAINT patrol_commands_window CHECK (valid_until > requested_at),
    -- Times only exist once the thing they record has happened.
    CONSTRAINT patrol_commands_dispatch_counted CHECK (
        (dispatched_at IS NULL) = (dispatches = 0)),
    CONSTRAINT patrol_commands_acknowledged_after_dispatch CHECK (
        acknowledged_at IS NULL OR dispatched_at IS NOT NULL),
    CONSTRAINT patrol_commands_ended_has_time CHECK (
        (status IN ('COMPLETED', 'FAILED', 'EXPIRED', 'CANCELLED')) = (ended_at IS NOT NULL))
);

CREATE UNIQUE INDEX patrol_commands_idempotency ON patrol_commands (idempotency_key);

-- One unfinished order per unit, enforced by the database.
--
-- This is the completion gate's first half: under competing orders, no unit
-- can end up with two instructions in flight, whichever request wins the race.
-- A second would race the first and nobody could say which one the unit is
-- following.
CREATE UNIQUE INDEX patrol_commands_one_in_flight
    ON patrol_commands (patrol_unit_id)
    WHERE status NOT IN ('COMPLETED', 'FAILED', 'EXPIRED', 'CANCELLED');

CREATE INDEX patrol_commands_unit_recent
    ON patrol_commands (patrol_unit_id, requested_at DESC);
