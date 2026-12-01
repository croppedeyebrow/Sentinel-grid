package domain

import (
	"errors"
	"fmt"
	"time"
)

// Kind is what a unit is being told to do.
//
// Three orders, each with an observable effect, which is what makes effect
// verification a measurement rather than a claim. They match the vehicle-side
// policies `도메인_지식/02_무인기_비행_통신_안전.md` says to agree before a
// mission starts.
type Kind string

const (
	// KindHold tells a unit to stop where it is and wait.
	KindHold Kind = "HOLD"
	// KindResume tells a unit to continue its patrol.
	KindResume Kind = "RESUME"
	// KindReturn tells a unit to come back to base.
	KindReturn Kind = "RETURN"
)

// Kinds is the published vocabulary, in the order a console offers it.
var Kinds = []Kind{KindHold, KindResume, KindReturn}

// Valid reports whether this is an order the platform knows.
func (k Kind) Valid() bool {
	for _, known := range Kinds {
		if k == known {
			return true
		}
	}
	return false
}

// Status is the lifecycle: what we instructed and what we were told.
//
// It is deliberately not a verdict about the world. What actually happened is
// the effect axis, derived from observations, and the two are kept apart for
// the same reason unit condition is kept apart from data quality: an order can
// be acknowledged and have no visible effect, and the platform must be able to
// say so without calling it a success or a failure.
type Status string

const (
	// StatusRequested means ordered, not yet approved.
	StatusRequested Status = "REQUESTED"
	// StatusApproved means the content is pinned and it may go out.
	StatusApproved Status = "APPROVED"
	// StatusDispatched means it has been attached to a receipt and sent.
	StatusDispatched Status = "DISPATCHED"
	// StatusAcknowledged means the unit says it has it.
	StatusAcknowledged Status = "ACKNOWLEDGED"
	// StatusCompleted means the unit reports it is done.
	StatusCompleted Status = "COMPLETED"
	// StatusFailed means the unit reports it could not.
	StatusFailed Status = "FAILED"
	// StatusExpired means its moment passed before it could land.
	StatusExpired Status = "EXPIRED"
	// StatusCancelled means it was withdrawn before the unit had it.
	StatusCancelled Status = "CANCELLED"
)

// Transition is a write a caller may attempt, as published in the contract.
type Transition string

const (
	// TransitionApprove pins the order's content.
	TransitionApprove Transition = "approve"
	// TransitionCancel withdraws an order the unit does not have yet.
	TransitionCancel Transition = "cancel"
)

// Command is one order to one unit.
type Command struct {
	ID     string
	UnitID string
	// Callsign is carried so a screen and a log can name the unit without a
	// second lookup; it is the unit's, not the order's.
	Callsign string
	Kind     Kind
	Status   Status

	// Session is the session that ordered it, kept so a later write can be
	// checked against the lease that authorised the first one.
	Session SessionKey

	RequestedAt time.Time
	// ValidUntil is the moment the order stops being worth doing. It is
	// shorter than a lease on purpose: how long an instruction is worth
	// carrying out has nothing to do with how long an operator keeps control.
	ValidUntil     time.Time
	ApprovedAt     *time.Time
	DispatchedAt   *time.Time
	AcknowledgedAt *time.Time
	ReportedAt     *time.Time

	// Dispatches counts how many times the order was attached to a receipt.
	// Dispatch is at-least-once, so a repeat after a lost acknowledgement must
	// read as one order sent twice rather than as two orders.
	Dispatches int

	// Version is the revision a write must carry, as mission transitions do.
	Version int
}

// Refusals the lifecycle produces.
var (
	// ErrTransitionNotAllowed reports a write the current status refuses.
	ErrTransitionNotAllowed = errors.New("transition not allowed from this state")
	// ErrStaleVersion reports a write built on a revision that moved.
	ErrStaleVersion = errors.New("command was modified by someone else")
	// ErrOrderInFlight reports a unit that already has an unfinished order.
	ErrOrderInFlight = errors.New("unit already has an order in flight")
	// ErrNotCancellable reports an order the unit already has.
	ErrNotCancellable = errors.New("an order the unit already has cannot be cancelled")
	// ErrOrderEnded reports a write against an order that has finished.
	ErrOrderEnded = errors.New("order has already ended")
	// ErrNotOrderable reports an order that makes no sense for the unit now.
	ErrNotOrderable = errors.New("order cannot be given to this unit now")
	// ErrUnknownKind reports an order the platform does not know.
	ErrUnknownKind = errors.New("order is not one the platform knows")
	// ErrInvalidWindow reports a deadline that is not in the future.
	ErrInvalidWindow = errors.New("order deadline must be after the request")
)

// StaleVersionError says which revision the caller held.
type StaleVersionError struct {
	Expected int
	Current  int
}

func (e StaleVersionError) Error() string {
	return fmt.Sprintf("command was modified by someone else: expected version %d, have %d",
		e.Expected, e.Current)
}

func (e StaleVersionError) Is(target error) bool { return target == ErrStaleVersion }

// TransitionNotAllowedError names the write and the state that refused it.
type TransitionNotAllowedError struct {
	Transition Transition
	Status     Status
}

func (e TransitionNotAllowedError) Error() string {
	return fmt.Sprintf("transition not allowed from this state: %s on %s", e.Transition, e.Status)
}

func (e TransitionNotAllowedError) Is(target error) bool { return target == ErrTransitionNotAllowed }

// OrderInFlightError names the order that is already out.
type OrderInFlightError struct {
	UnitID    string
	CommandID string
	Status    Status
}

func (e OrderInFlightError) Error() string {
	return fmt.Sprintf("unit already has an order in flight: %s is %s on %s",
		e.CommandID, e.Status, e.UnitID)
}

func (e OrderInFlightError) Is(target error) bool { return target == ErrOrderInFlight }

// OrderEndedError names the state the order finished in.
type OrderEndedError struct {
	CommandID string
	Status    Status
}

func (e OrderEndedError) Error() string {
	return fmt.Sprintf("order has already ended: %s is %s", e.CommandID, e.Status)
}

func (e OrderEndedError) Is(target error) bool { return target == ErrOrderEnded }

// Ended reports whether the order has finished, whatever its effect turned out
// to be.
func (c Command) Ended() bool {
	switch c.Status {
	case StatusCompleted, StatusFailed, StatusExpired, StatusCancelled:
		return true
	default:
		return false
	}
}

// InFlight reports an order that is still the unit's current instruction.
func (c Command) InFlight() bool { return !c.Ended() }

// Cancellable reports whether the order can still be withdrawn.
//
// Once the unit has it, withdrawing it is a new order — hold, or resume — not
// an erasure of the old one. The platform will not claim to have un-sent
// something, and the console is told this rather than inferring it from a
// status it may be reading late.
func (c Command) Cancellable() bool {
	return c.Status == StatusRequested || c.Status == StatusApproved
}

// Dispatchable reports whether the order may be attached to a receipt now.
//
// An order past its moment is never handed out: the unit would receive a stale
// instruction, and `도메인_지식/02_무인기_비행_통신_안전.md` requires a
// reconnecting unit to discard exactly that.
func (c Command) Dispatchable(now time.Time) bool {
	if c.Status != StatusApproved && c.Status != StatusDispatched {
		return false
	}
	return now.Before(c.ValidUntil)
}

// Request creates an order.
//
// The caller's lease is checked here and again at every later write, because a
// lease that was held when the order was requested may be nobody's by the time
// it is approved.
func Request(
	id string,
	unit Unit,
	kind Kind,
	session SessionKey,
	lease Lease,
	existing []Command,
	now time.Time,
	window time.Duration,
) (Command, error) {
	if !kind.Valid() {
		return Command{}, ErrUnknownKind
	}
	if window <= 0 {
		return Command{}, ErrInvalidWindow
	}
	if err := lease.Authorise(session, now); err != nil {
		return Command{}, err
	}
	if flight := InFlight(existing); flight != nil {
		// One order at a time per unit: a second would race the first, and
		// nobody could say which one the unit is following.
		return Command{}, OrderInFlightError{
			UnitID:    unit.ID,
			CommandID: flight.ID,
			Status:    flight.Status,
		}
	}
	if !contains(AllowedKinds(unit, existing), kind) {
		return Command{}, ErrNotOrderable
	}

	return Command{
		ID:          id,
		UnitID:      unit.ID,
		Callsign:    unit.Callsign,
		Kind:        kind,
		Status:      StatusRequested,
		Session:     session,
		RequestedAt: now,
		ValidUntil:  now.Add(window),
		Version:     1,
	}, nil
}

// Approve pins the order's content so it can go out.
func (c Command) Approve(session SessionKey, lease Lease, expectedVersion int, now time.Time) (Command, error) {
	if err := c.guard(TransitionApprove, session, lease, expectedVersion, now); err != nil {
		return Command{}, err
	}
	if c.Status != StatusRequested {
		return Command{}, TransitionNotAllowedError{Transition: TransitionApprove, Status: c.Status}
	}

	approved := c.next()
	approved.Status = StatusApproved
	approved.ApprovedAt = &now
	return approved, nil
}

// Cancel withdraws an order the unit does not have yet.
func (c Command) Cancel(session SessionKey, lease Lease, expectedVersion int, now time.Time) (Command, error) {
	if err := c.guard(TransitionCancel, session, lease, expectedVersion, now); err != nil {
		return Command{}, err
	}
	if !c.Cancellable() {
		return Command{}, ErrNotCancellable
	}

	cancelled := c.next()
	cancelled.Status = StatusCancelled
	cancelled.ReportedAt = &now
	return cancelled, nil
}

// guard is the check every operator write shares: the order must still be
// open, the caller must still hold control, and the revision must match.
func (c Command) guard(
	transition Transition,
	session SessionKey,
	lease Lease,
	expectedVersion int,
	now time.Time,
) error {
	if c.Ended() {
		// The screen may still be showing the order as open while its moment
		// passed. Saying so beats a write that quietly does nothing.
		return OrderEndedError{CommandID: c.ID, Status: c.Status}
	}
	if expectedVersion != c.Version {
		return StaleVersionError{Expected: expectedVersion, Current: c.Version}
	}
	if err := lease.Authorise(session, now); err != nil {
		return err
	}
	_ = transition
	return nil
}

func (c Command) next() Command {
	advanced := c
	advanced.Version = c.Version + 1
	return advanced
}

// Dispatch records the order going out on a receipt.
//
// It is not an operator write and carries no version: the platform is
// reporting what it did, and dispatch is at-least-once, so a second attempt
// after a lost acknowledgement is normal and counted rather than refused.
func (c Command) Dispatch(now time.Time) (Command, error) {
	if !c.Dispatchable(now) {
		if c.Ended() {
			return Command{}, OrderEndedError{CommandID: c.ID, Status: c.Status}
		}
		return Command{}, TransitionNotAllowedError{Status: c.Status}
	}

	dispatched := c.next()
	dispatched.Status = StatusDispatched
	dispatched.Dispatches = c.Dispatches + 1
	if c.DispatchedAt == nil {
		dispatched.DispatchedAt = &now
	}
	return dispatched, nil
}

// Acknowledge records the unit answering.
//
// Applying the same acknowledgement twice changes nothing: the unit answers by
// order id, and a repeat is how a lost answer recovers. The second one is not
// an error — treating it as one would make the recovery path look like a fault.
func (c Command) Acknowledge(at time.Time) (Command, bool) {
	if c.Status != StatusDispatched {
		return c, false
	}

	acknowledged := c.next()
	acknowledged.Status = StatusAcknowledged
	acknowledged.AcknowledgedAt = &at
	return acknowledged, true
}

// Report records what the unit says became of the order.
func (c Command) Report(outcome Status, at time.Time) (Command, error) {
	if outcome != StatusCompleted && outcome != StatusFailed {
		return Command{}, ErrTransitionNotAllowed
	}
	if c.Status != StatusAcknowledged {
		return Command{}, TransitionNotAllowedError{Status: c.Status}
	}

	reported := c.next()
	reported.Status = outcome
	reported.ReportedAt = &at
	return reported, nil
}

// Lapse ends an order whose moment passed before it could land.
//
// It is reported as expired rather than executed late, and it is never a
// failure of the unit: nothing was asked of it in time.
func (c Command) Lapse(now time.Time) (Command, bool) {
	if c.Ended() || now.Before(c.ValidUntil) {
		return c, false
	}
	if c.Status == StatusAcknowledged {
		// The unit has it and has not reported. Its moment passing does not
		// un-send it, so the order stays as it is and the effect axis carries
		// what can be seen.
		return c, false
	}

	lapsed := c.next()
	lapsed.Status = StatusExpired
	lapsed.ReportedAt = &now
	return lapsed, true
}

// Discard records a unit refusing a stale instruction.
//
// The unit did as `도메인_지식/02_무인기_비행_통신_안전.md` asks and dropped an
// order whose moment had passed. That is an expiry, not a failure: nothing was
// asked of the unit in time, and recording it as a failure would blame the
// unit for the platform's lateness.
func (c Command) Discard(at time.Time) (Command, bool) {
	if c.Ended() {
		return c, false
	}

	discarded := c.next()
	discarded.Status = StatusExpired
	discarded.ReportedAt = &at
	return discarded, true
}

// Unit is what the command rules need to know about a unit: enough to decide
// which orders make sense, nothing more.
type Unit struct {
	ID       string
	Callsign string
	// Holding is what the platform believes the unit is doing, from the last
	// order it completed.
	Holding bool
}

// InFlight returns the unit's current instruction, if it has one.
func InFlight(commands []Command) *Command {
	for index := range commands {
		if commands[index].InFlight() {
			return &commands[index]
		}
	}
	return nil
}

// AllowedKinds is what may be ordered now, which the platform publishes rather
// than letting a console derive it.
//
// Whether RESUME means anything depends on what the platform believes the unit
// is doing, and a console deciding that for itself would be a second opinion —
// the same reason a mission publishes its allowed transitions.
func AllowedKinds(unit Unit, existing []Command) []Kind {
	if InFlight(existing) != nil {
		return nil
	}
	if unit.Holding {
		return []Kind{KindResume, KindReturn}
	}
	return []Kind{KindHold, KindReturn}
}

func contains(kinds []Kind, kind Kind) bool {
	for _, candidate := range kinds {
		if candidate == kind {
			return true
		}
	}
	return false
}
