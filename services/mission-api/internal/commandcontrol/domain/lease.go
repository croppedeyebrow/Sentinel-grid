// Package domain holds the Command & Control rules: who may order a unit, what
// an order may become, and what the platform is allowed to claim about its
// effect.
//
// This is the first slice that writes outward. A mission judged wrongly is a
// bad report; an order applied twice is a unit that stopped twice. So the rules
// here are deliberately refusal-heavy: nearly every one of them exists to stop
// the platform from doing something it cannot account for.
package domain

import (
	"errors"
	"fmt"
	"time"
)

// SessionKey identifies the console session that holds control.
//
// It is issued by the platform, not supplied by the caller: there is no
// authority model yet (Day 12, SEC-01), so a self-asserted operator name would
// be a fiction the platform appeared to check. A key the platform minted is a
// fact it can check — and what it buys is the prevention of two consoles, or
// two tabs, ordering the same unit at once. It cannot say *who* is holding
// control, which is a limitation and not an oversight.
type SessionKey string

// Lease is one unit's control, held by one session until it lapses.
type Lease struct {
	UnitID     string
	Session    SessionKey
	AcquiredAt time.Time
	ExpiresAt  time.Time
}

// Refusals a caller can act on.
var (
	// ErrControlHeld reports that another session holds the unit.
	ErrControlHeld = errors.New("another session holds control of this unit")
	// ErrControlNotHeld reports that the caller holds nothing to act with.
	ErrControlNotHeld = errors.New("this session does not hold control of this unit")
	// ErrLeaseExpired reports a lease that lapsed before the write.
	ErrLeaseExpired = errors.New("control lease has expired")
)

// ControlHeldError names the holder and the moment its lease lapses.
//
// "Someone else has it" is unactionable on its own: an operator can wait for
// an expiry, or ask the holder to release it, and either choice needs the
// facts.
type ControlHeldError struct {
	UnitID  string
	HeldBy  SessionKey
	Until   time.Time
	Session SessionKey
}

func (e ControlHeldError) Error() string {
	return fmt.Sprintf("another session holds control of this unit: %s holds %s until %s",
		e.HeldBy, e.UnitID, e.Until.UTC().Format(time.RFC3339))
}

func (e ControlHeldError) Is(target error) bool { return target == ErrControlHeld }

// Held reports whether this lease is still live at the given moment.
//
// An expired lease is nobody's. It is not released, not transferred and not
// renewable — it simply stops being control, which is what lets another
// operator take a unit whose holder walked away without a takeover anybody
// would have to be accountable for.
func (l Lease) Held(now time.Time) bool {
	return !l.Session.empty() && now.Before(l.ExpiresAt)
}

// HeldBy reports whether this session holds the unit now.
func (l Lease) HeldBy(session SessionKey, now time.Time) bool {
	return l.Held(now) && l.Session == session
}

// Remaining is how long the lease has left, zero once it has lapsed.
func (l Lease) Remaining(now time.Time) time.Duration {
	if !l.Held(now) {
		return 0
	}
	return l.ExpiresAt.Sub(now)
}

func (s SessionKey) empty() bool { return s == "" }

// Acquire takes control of a unit.
//
// A unit with no live lease may be taken by anyone. A unit under a live lease
// may only be taken by the session that already holds it, which makes Acquire
// safe to retry: a console that lost its answer can ask again.
func Acquire(current Lease, unitID string, session SessionKey, now time.Time, window time.Duration) (Lease, error) {
	if session.empty() {
		return Lease{}, ErrControlNotHeld
	}
	if current.Held(now) && current.Session != session {
		return Lease{}, ControlHeldError{
			UnitID:  unitID,
			HeldBy:  current.Session,
			Until:   current.ExpiresAt,
			Session: session,
		}
	}

	acquired := current.AcquiredAt
	if !current.HeldBy(session, now) {
		acquired = now
	}

	return Lease{
		UnitID:     unitID,
		Session:    session,
		AcquiredAt: acquired,
		ExpiresAt:  now.Add(window),
	}, nil
}

// Renew extends a lease the session still holds.
//
// A lapsed lease cannot be renewed, only acquired again. The difference
// matters: renewing would quietly extend control the operator had already
// lost, and in the meantime another session may legitimately have taken the
// unit.
func (l Lease) Renew(session SessionKey, now time.Time, window time.Duration) (Lease, error) {
	if !l.Held(now) {
		return Lease{}, ErrLeaseExpired
	}
	if l.Session != session {
		return Lease{}, ControlHeldError{
			UnitID:  l.UnitID,
			HeldBy:  l.Session,
			Until:   l.ExpiresAt,
			Session: session,
		}
	}

	renewed := l
	renewed.ExpiresAt = now.Add(window)
	return renewed, nil
}

// Release gives the unit back, which is the only way another operator gets it
// before the lease lapses.
func (l Lease) Release(session SessionKey, now time.Time) (Lease, error) {
	if !l.Held(now) {
		return Lease{}, ErrLeaseExpired
	}
	if l.Session != session {
		return Lease{}, ControlHeldError{
			UnitID:  l.UnitID,
			HeldBy:  l.Session,
			Until:   l.ExpiresAt,
			Session: session,
		}
	}

	return Lease{UnitID: l.UnitID}, nil
}

// Authorise is the check every command write repeats.
//
// CMD-01 asks for authority, lease, expiry and idempotency to be re-verified,
// and this is the first three: a lease that was held when the order was
// requested may be nobody's by the time it is approved.
func (l Lease) Authorise(session SessionKey, now time.Time) error {
	if session.empty() {
		return ErrControlNotHeld
	}
	if !l.Held(now) {
		return ErrLeaseExpired
	}
	if l.Session != session {
		return ControlHeldError{
			UnitID:  l.UnitID,
			HeldBy:  l.Session,
			Until:   l.ExpiresAt,
			Session: session,
		}
	}
	return nil
}
