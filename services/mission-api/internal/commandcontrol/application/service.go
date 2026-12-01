// Package application drives Command & Control: it loads what the domain needs
// to judge a write, lets the domain decide, and persists the outcome.
//
// Every write re-reads the lease and the order inside one transaction. That is
// not caution for its own sake — the lease that authorised a request may be
// nobody's by the time the approval arrives, and CMD-01 asks for exactly this
// to be re-verified.
package application

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/croppedeyebrow/sentinel-grid/services/mission-api/internal/commandcontrol/domain"
)

// Windows the platform applies. They are constants rather than configuration
// because each is a judgement about operating safety, not a deployment knob;
// the moment one needs to vary per site it belongs in the Site Profile.
const (
	// SessionWindow is how long a console session lasts.
	SessionWindow = 30 * time.Minute
	// LeaseWindow is how long control is held before it must be renewed.
	LeaseWindow = 2 * time.Minute
	// DefaultOrderWindow is how long an order is worth carrying out.
	DefaultOrderWindow = time.Minute
	// MaxOrderWindow bounds what a caller may ask for: an order with no
	// deadline would be executed by a unit that reconnects hours later.
	MaxOrderWindow = 10 * time.Minute
	// ObservationWindow is how long a unit must be watched after acknowledging
	// before "it has not moved" means anything.
	ObservationWindow = 20 * time.Second
)

// Repository is the port to stored command state. It lives here, on the
// consumer side, so the adapter depends on the application.
type Repository interface {
	// StartSession issues a session the platform can later recognise.
	StartSession(ctx context.Context, key string, now, expiresAt time.Time) error
	// Session loads a session, reporting whether it is known and live.
	Session(ctx context.Context, key string, now time.Time) (bool, time.Time, error)

	// Units lists the site's units with what the command rules need: whether
	// the platform believes each one is holding.
	Units(ctx context.Context) ([]domain.Unit, error)
	// Leases loads every live lease.
	Leases(ctx context.Context, now time.Time) ([]domain.Lease, error)
	// Commands lists recent orders, newest first.
	Commands(ctx context.Context, limit int) ([]domain.Command, error)
	// Evidence loads what the Operational Picture can say about each unit, so
	// an effect verdict cannot disagree with the picture an operator sees.
	Evidence(ctx context.Context, now time.Time) (map[string]domain.Evidence, error)

	// WithUnitControl runs a write with the unit's lease and its orders loaded
	// inside one transaction, so a racing write cannot slip between the read
	// and the decision.
	WithUnitControl(ctx context.Context, unitID string, now time.Time, change ControlChange) error
	// WithCommand runs a write with one order and its unit's lease loaded in
	// one transaction.
	WithCommand(ctx context.Context, commandID string, now time.Time, change CommandChange) error
	// CommandByIdempotencyKey returns the order a retried request already
	// created, if any.
	CommandByIdempotencyKey(ctx context.Context, key string) (domain.Command, bool, error)
}

// ControlChange decides a write from the unit's current control state.
type ControlChange func(state UnitControl) (ControlWrite, error)

// CommandChange decides a write from one order and its unit's lease.
type CommandChange func(state CommandState) (CommandWrite, error)

// UnitControl is everything a unit-scoped write needs to decide.
type UnitControl struct {
	Unit     domain.Unit
	Lease    domain.Lease
	Commands []domain.Command
}

// ControlWrite is what the repository should persist.
type ControlWrite struct {
	// Lease is stored when set; a zero session releases the unit.
	Lease   *domain.Lease
	Release bool
	// Command is stored as a new order when set.
	Command *domain.Command
	// IdempotencyKey is how a retried request finds the order it already
	// created. It travels with the write rather than hidden in a context:
	// losing it would turn a retry into a second instruction, which is the one
	// thing this slice must not do.
	IdempotencyKey string
}

// CommandState is one order with the control that governs it.
type CommandState struct {
	Command domain.Command
	Lease   domain.Lease
}

// CommandWrite is the order as the write leaves it.
type CommandWrite struct {
	Command domain.Command
	// Unchanged says the decision was that nothing should be written. The
	// stream re-delivers, so this is the common case rather than an error.
	Unchanged bool
}

// ErrNoSession reports a write without a usable control session.
var ErrNoSession = errors.New("control session is unknown or has expired")

// ErrCommandNotFound reports an order nobody has.
var ErrCommandNotFound = errors.New("command not found")

// ErrUnitNotFound reports a unit the platform does not know.
var ErrUnitNotFound = errors.New("unit not found")

// ErrIdempotencyKeyRequired reports an order with no way to recognise a retry.
//
// It is refused rather than defaulted: without a key a console that lost the
// answer would issue a second instruction, and the platform cannot tell the
// difference afterwards.
var ErrIdempotencyKeyRequired = errors.New("ordering requires an idempotency key")

// Service carries out Command & Control.
type Service struct {
	repository Repository
	newID      func() (string, error)
	now        func() time.Time
}

// Option customises a Service.
type Option func(*Service)

// WithClock replaces the clock, which keeps tests independent of wall time.
func WithClock(now func() time.Time) Option {
	return func(s *Service) { s.now = now }
}

// NewService wires the service to its repository.
func NewService(repository Repository, newID func() (string, error), options ...Option) *Service {
	service := &Service{
		repository: repository,
		newID:      newID,
		now:        func() time.Time { return time.Now().UTC() },
	}
	for _, option := range options {
		option(service)
	}
	return service
}

// StartSession issues a control session.
func (s *Service) StartSession(ctx context.Context) (domain.SessionKey, time.Time, error) {
	key, err := s.newID()
	if err != nil {
		return "", time.Time{}, fmt.Errorf("new session key: %w", err)
	}

	now := s.now()
	expiresAt := now.Add(SessionWindow)
	if err := s.repository.StartSession(ctx, key, now, expiresAt); err != nil {
		return "", time.Time{}, err
	}
	return domain.SessionKey(key), expiresAt, nil
}

// authorise checks the session before any write. A session the platform does
// not know is not a weaker caller — it is no caller at all.
func (s *Service) authorise(ctx context.Context, session domain.SessionKey, now time.Time) error {
	if session == "" {
		return ErrNoSession
	}
	known, _, err := s.repository.Session(ctx, string(session), now)
	if err != nil {
		return err
	}
	if !known {
		return ErrNoSession
	}
	return nil
}

// TakeControl acquires or extends control of a unit.
func (s *Service) TakeControl(ctx context.Context, unitID string, session domain.SessionKey) error {
	now := s.now()
	if err := s.authorise(ctx, session, now); err != nil {
		return err
	}

	return s.repository.WithUnitControl(ctx, unitID, now, func(state UnitControl) (ControlWrite, error) {
		lease, err := domain.Acquire(state.Lease, unitID, session, now, LeaseWindow)
		if err != nil {
			return ControlWrite{}, err
		}
		return ControlWrite{Lease: &lease}, nil
	})
}

// ReleaseControl gives a unit back.
func (s *Service) ReleaseControl(ctx context.Context, unitID string, session domain.SessionKey) error {
	now := s.now()
	if err := s.authorise(ctx, session, now); err != nil {
		return err
	}

	return s.repository.WithUnitControl(ctx, unitID, now, func(state UnitControl) (ControlWrite, error) {
		if _, err := state.Lease.Release(session, now); err != nil {
			return ControlWrite{}, err
		}
		return ControlWrite{Release: true}, nil
	})
}

// Order requests an order for a unit.
//
// The idempotency key is honoured before anything else: a retried request
// returns the order created the first time rather than a second instruction,
// which is half of "no duplicate effect".
func (s *Service) Order(
	ctx context.Context,
	unitID string,
	kind domain.Kind,
	session domain.SessionKey,
	idempotencyKey string,
	window time.Duration,
) (domain.Command, error) {
	if idempotencyKey == "" {
		return domain.Command{}, ErrIdempotencyKeyRequired
	}
	now := s.now()
	if err := s.authorise(ctx, session, now); err != nil {
		return domain.Command{}, err
	}

	if existing, found, err := s.repository.CommandByIdempotencyKey(ctx, idempotencyKey); err != nil {
		return domain.Command{}, err
	} else if found {
		return existing, nil
	}

	if window <= 0 {
		window = DefaultOrderWindow
	}
	if window > MaxOrderWindow {
		window = MaxOrderWindow
	}

	id, err := s.newID()
	if err != nil {
		return domain.Command{}, fmt.Errorf("new command id: %w", err)
	}

	var created domain.Command
	err = s.repository.WithUnitControl(ctx, unitID, now, func(state UnitControl) (ControlWrite, error) {
		command, err := domain.Request(id, state.Unit, kind, session, state.Lease, state.Commands, now, window)
		if err != nil {
			return ControlWrite{}, err
		}
		created = command
		return ControlWrite{Command: &command, IdempotencyKey: idempotencyKey}, nil
	})
	if err != nil {
		// A racing request may have won the unique index. Returning the order
		// that exists is the same answer a retry would have got.
		if existing, found, lookupErr := s.repository.CommandByIdempotencyKey(ctx, idempotencyKey); lookupErr == nil && found {
			return existing, nil
		}
		return domain.Command{}, err
	}

	return created, nil
}

// Approve pins an order's content.
func (s *Service) Approve(
	ctx context.Context,
	commandID string,
	session domain.SessionKey,
	expectedVersion int,
) error {
	return s.transition(ctx, commandID, session, func(state CommandState, now time.Time) (domain.Command, error) {
		return state.Command.Approve(session, state.Lease, expectedVersion, now)
	})
}

// Cancel withdraws an order the unit does not have yet.
func (s *Service) Cancel(
	ctx context.Context,
	commandID string,
	session domain.SessionKey,
	expectedVersion int,
) error {
	return s.transition(ctx, commandID, session, func(state CommandState, now time.Time) (domain.Command, error) {
		return state.Command.Cancel(session, state.Lease, expectedVersion, now)
	})
}

func (s *Service) transition(
	ctx context.Context,
	commandID string,
	session domain.SessionKey,
	change func(CommandState, time.Time) (domain.Command, error),
) error {
	now := s.now()
	if err := s.authorise(ctx, session, now); err != nil {
		return err
	}

	return s.repository.WithCommand(ctx, commandID, now, func(state CommandState) (CommandWrite, error) {
		updated, err := change(state, now)
		if err != nil {
			return CommandWrite{}, err
		}
		return CommandWrite{Command: updated}, nil
	})
}

// Picture is the read that backs the whole command screen.
type Picture struct {
	GeneratedAt       time.Time
	Session           *Session
	ObservationWindow time.Duration
	Units             []UnitView
	Commands          []CommandView
}

// Session is the caller's control session.
type Session struct {
	Key       domain.SessionKey
	ExpiresAt time.Time
}

// UnitView is one unit's control state and what it would accept.
type UnitView struct {
	Unit          domain.Unit
	Lease         domain.Lease
	AllowedOrders []domain.Kind
	EvidenceGaps  []domain.Gap
}

// CommandView is one order with the effect the platform can see.
type CommandView struct {
	Command domain.Command
	Verdict domain.Verdict
}

// Picture assembles the read.
//
// Orders that outlived their moment are reported as expired here rather than
// waiting for a background sweep: a read is where the platform notices, and
// the alternative is a screen showing an order as live because nothing had got
// around to ending it.
func (s *Service) Picture(ctx context.Context, session domain.SessionKey, limit int) (Picture, error) {
	now := s.now()

	picture := Picture{
		GeneratedAt:       now,
		ObservationWindow: ObservationWindow,
	}

	if session != "" {
		known, expiresAt, err := s.repository.Session(ctx, string(session), now)
		if err != nil {
			return Picture{}, err
		}
		if known {
			picture.Session = &Session{Key: session, ExpiresAt: expiresAt}
		}
	}

	units, err := s.repository.Units(ctx)
	if err != nil {
		return Picture{}, err
	}
	leases, err := s.repository.Leases(ctx, now)
	if err != nil {
		return Picture{}, err
	}
	commands, err := s.repository.Commands(ctx, limit)
	if err != nil {
		return Picture{}, err
	}
	evidence, err := s.repository.Evidence(ctx, now)
	if err != nil {
		return Picture{}, err
	}

	byUnit := make(map[string][]domain.Command, len(units))
	for _, command := range commands {
		if lapsed, moved := command.Lapse(now); moved {
			command = lapsed
		}
		byUnit[command.UnitID] = append(byUnit[command.UnitID], command)
		picture.Commands = append(picture.Commands, CommandView{
			Command: command,
			Verdict: command.Verify(evidence[command.UnitID], ObservationWindow, now),
		})
	}

	held := make(map[string]domain.Lease, len(leases))
	for _, lease := range leases {
		held[lease.UnitID] = lease
	}

	for _, unit := range units {
		lease := held[unit.ID]
		allowed := domain.AllowedKinds(unit, byUnit[unit.ID])
		// A unit this caller does not hold offers nothing, because the console
		// must not show an order it cannot send.
		if !lease.HeldBy(session, now) {
			allowed = nil
		}

		picture.Units = append(picture.Units, UnitView{
			Unit:          unit,
			Lease:         lease,
			AllowedOrders: allowed,
			EvidenceGaps:  evidence[unit.ID].Gaps(),
		})
	}

	return picture, nil
}
