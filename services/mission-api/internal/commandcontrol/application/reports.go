package application

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/croppedeyebrow/sentinel-grid/services/mission-api/internal/commandcontrol/domain"
)

// Report is what the gateway says became of an order.
//
// The gateway carries orders and observes answers; it writes none of this.
// Command state has one writer, which is this service — the same rule
// telemetry follows (ADR 0004 §2).
type Report struct {
	CommandID string
	Event     ReportEvent
	// Detail is what the unit said about a failure, kept for the log.
	Detail string
	At     time.Time
}

// ReportEvent is the vocabulary the stream carries.
type ReportEvent string

const (
	// ReportDispatched means the order went out on a receipt.
	ReportDispatched ReportEvent = "dispatched"
	// ReportAcknowledged means the unit has it.
	ReportAcknowledged ReportEvent = "acknowledged"
	// ReportCompleted means the unit says it is done.
	ReportCompleted ReportEvent = "completed"
	// ReportFailed means the unit says it could not.
	ReportFailed ReportEvent = "failed"
	// ReportDiscarded means the order reached the unit too late to be worth
	// doing. It is not a failure of the unit: nothing was asked of it in time.
	ReportDiscarded ReportEvent = "discarded"
)

// ErrUnknownReport reports an event the platform does not know what to do with.
var ErrUnknownReport = errors.New("command report is not one the platform knows")

// Apply records what became of an order.
//
// Every one of these is idempotent, because the stream re-delivers and a
// receipt may carry the same order twice. A repeat changes nothing rather than
// failing: treating recovery as a fault would make the recovery path look
// broken.
func (s *Service) Apply(ctx context.Context, report Report) error {
	if report.CommandID == "" {
		return fmt.Errorf("%w: no command id", ErrUnknownReport)
	}

	at := report.At
	if at.IsZero() {
		at = s.now()
	}

	err := s.repository.WithCommand(ctx, report.CommandID, at, func(state CommandState) (CommandWrite, error) {
		command, changed, err := applyReport(state.Command, report, at)
		if err != nil {
			return CommandWrite{}, err
		}
		if !changed {
			// Nothing to write. The repository is told so rather than being
			// handed the row it already has, and this is the common case: the
			// stream re-delivers and a receipt may carry an order twice.
			return CommandWrite{Unchanged: true}, nil
		}
		return CommandWrite{Command: command}, nil
	})

	switch {
	case errors.Is(err, ErrCommandNotFound):
		// An order the platform does not have cannot be advanced, and the
		// stream entry is not worth retrying for ever.
		return nil
	default:
		return err
	}
}

func applyReport(command domain.Command, report Report, at time.Time) (domain.Command, bool, error) {
	switch report.Event {
	case ReportDispatched:
		dispatched, err := command.Dispatch(at)
		if err != nil {
			// The order ended or was never approved: the gateway's report is
			// late, which the platform survives by ignoring it.
			return command, false, nil
		}
		return dispatched, true, nil

	case ReportAcknowledged:
		acknowledged, moved := command.Acknowledge(at)
		return acknowledged, moved, nil

	case ReportCompleted, ReportFailed:
		outcome := domain.StatusCompleted
		if report.Event == ReportFailed {
			outcome = domain.StatusFailed
		}
		// A unit may report an outcome without the platform having seen its
		// acknowledgement — the answer carrying it may be the one that was
		// lost. The acknowledgement is therefore inferred rather than
		// demanded, because the unit telling us it finished is stronger
		// evidence than the message we missed.
		if command.Status == domain.StatusDispatched {
			acknowledged, moved := command.Acknowledge(at)
			if moved {
				command = acknowledged
			}
		}
		reported, err := command.Report(outcome, at)
		if err != nil {
			return command, false, nil
		}
		return reported, true, nil

	case ReportDiscarded:
		// The unit refused a stale instruction, which is what the flight
		// safety document asks of it. The order is expired, not failed.
		lapsed, moved := command.Discard(at)
		return lapsed, moved, nil

	default:
		return command, false, fmt.Errorf("%w: %s", ErrUnknownReport, report.Event)
	}
}
