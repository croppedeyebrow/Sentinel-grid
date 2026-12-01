package domain

import (
	"errors"
	"testing"
	"time"
)

// The lifecycle rules, including every refusal an operator can hit. The
// refusals are the point: almost all of them exist to stop the platform from
// doing something it could not account for afterwards.

var orderWindow = time.Minute

func requested(t *testing.T, kind Kind, lease Lease, existing ...Command) Command {
	t.Helper()
	command, err := Request("cmd-1", unitUnderTest, kind, mine, lease, existing, base, orderWindow)
	if err != nil {
		t.Fatalf("request: %v", err)
	}
	return command
}

func approved(t *testing.T, lease Lease) Command {
	t.Helper()
	command, err := requested(t, KindHold, lease).Approve(mine, lease, 1, at(time.Second))
	if err != nil {
		t.Fatalf("approve: %v", err)
	}
	return command
}

func acknowledged(t *testing.T, lease Lease, kind Kind) Command {
	t.Helper()

	command := requested(t, kind, lease)
	command, err := command.Approve(mine, lease, 1, at(time.Second))
	if err != nil {
		t.Fatalf("approve: %v", err)
	}
	command, err = command.Dispatch(at(2 * time.Second))
	if err != nil {
		t.Fatalf("dispatch: %v", err)
	}
	command, moved := command.Acknowledge(at(3 * time.Second))
	if !moved {
		t.Fatal("the unit's answer was not applied")
	}
	return command
}

func TestAnOrderNeedsControl(t *testing.T) {
	_, err := Request("cmd-1", unitUnderTest, KindHold, mine, Lease{}, nil, base, orderWindow)

	if !errors.Is(err, ErrLeaseExpired) {
		t.Errorf("error = %v, want ErrLeaseExpired: nobody holds the unit", err)
	}
}

func TestTheLeaseIsRecheckedAtEveryWrite(t *testing.T) {
	// CMD-01: a lease held when the order was requested may be nobody's by the
	// time it is approved.
	lease := acquired(t, mine, base)
	command := requested(t, KindHold, lease)

	lapsed := at(leaseWindow + time.Second)
	if _, err := command.Approve(mine, lease, 1, lapsed); !errors.Is(err, ErrLeaseExpired) {
		t.Errorf("approve after the lease lapsed = %v, want ErrLeaseExpired", err)
	}

	released, err := lease.Release(mine, at(time.Second))
	if err != nil {
		t.Fatalf("release: %v", err)
	}
	if _, err := command.Approve(mine, released, 1, at(2*time.Second)); !errors.Is(err, ErrLeaseExpired) {
		t.Errorf("approve after releasing = %v, want ErrLeaseExpired", err)
	}
}

func TestAWriteCarriesTheVersionTheCallerRead(t *testing.T) {
	lease := acquired(t, mine, base)
	command := requested(t, KindHold, lease)

	_, err := command.Approve(mine, lease, 7, at(time.Second))
	var stale StaleVersionError
	if !errors.As(err, &stale) {
		t.Fatalf("error = %v, want a stale version refusal", err)
	}
	if stale.Expected != 7 || stale.Current != 1 {
		t.Errorf("refusal = %+v, want expected 7 and current 1", stale)
	}
}

func TestOneOrderPerUnitAtATime(t *testing.T) {
	// A second order would race the first, and nobody could say which one the
	// unit is following.
	lease := acquired(t, mine, base)
	first := approved(t, lease)

	_, err := Request("cmd-2", unitUnderTest, KindReturn, mine, lease, []Command{first}, at(time.Second), orderWindow)
	var inFlight OrderInFlightError
	if !errors.As(err, &inFlight) {
		t.Fatalf("error = %v, want an in-flight refusal", err)
	}
	if inFlight.CommandID != first.ID || inFlight.Status != StatusApproved {
		t.Errorf("refusal = %+v, want the order that is already out", inFlight)
	}
}

func TestAnEndedOrderDoesNotBlockTheNextOne(t *testing.T) {
	lease := acquired(t, mine, base)
	done, err := acknowledged(t, lease, KindHold).Report(StatusCompleted, at(10*time.Second))
	if err != nil {
		t.Fatalf("report: %v", err)
	}

	if _, err := Request("cmd-2", Unit{ID: unitUnderTest.ID, Holding: true}, KindResume, mine, lease,
		[]Command{done}, at(11*time.Second), orderWindow); err != nil {
		t.Errorf("request after the first order ended: %v", err)
	}
}

func TestOnlyTheOrdersThatMakeSenseAreAllowed(t *testing.T) {
	// Offering RESUME to a unit that was never held would be an order that can
	// only fail, so the platform publishes what it will accept.
	if got := AllowedKinds(unitUnderTest, nil); len(got) != 2 || got[0] != KindHold {
		t.Errorf("allowed = %v, want hold and return", got)
	}

	holding := Unit{ID: unitUnderTest.ID, Holding: true}
	if got := AllowedKinds(holding, nil); got[0] != KindResume {
		t.Errorf("allowed = %v, want resume first for a held unit", got)
	}

	lease := acquired(t, mine, base)
	if got := AllowedKinds(unitUnderTest, []Command{approved(t, lease)}); got != nil {
		t.Errorf("allowed = %v, want nothing while an order is in flight", got)
	}
}

func TestAnOrderTheUnitCannotTakeIsRefused(t *testing.T) {
	lease := acquired(t, mine, base)

	_, err := Request("cmd-1", unitUnderTest, KindResume, mine, lease, nil, base, orderWindow)
	if !errors.Is(err, ErrNotOrderable) {
		t.Errorf("error = %v, want ErrNotOrderable: the unit was never held", err)
	}
}

func TestAnUnknownOrderIsRefused(t *testing.T) {
	lease := acquired(t, mine, base)

	if _, err := Request("cmd-1", unitUnderTest, Kind("LAND"), mine, lease, nil, base, orderWindow); !errors.Is(err, ErrUnknownKind) {
		t.Errorf("error = %v, want ErrUnknownKind", err)
	}
}

func TestEveryDispatchIsCountedBecauseDispatchIsAtLeastOnce(t *testing.T) {
	// A repeat after a lost acknowledgement must read as one order sent twice,
	// not as two orders.
	lease := acquired(t, mine, base)
	command := approved(t, lease)

	first, err := command.Dispatch(at(2 * time.Second))
	if err != nil {
		t.Fatalf("dispatch: %v", err)
	}
	second, err := first.Dispatch(at(8 * time.Second))
	if err != nil {
		t.Fatalf("re-dispatch: %v", err)
	}

	if second.Dispatches != 2 {
		t.Errorf("dispatches = %d, want 2", second.Dispatches)
	}
	if !second.DispatchedAt.Equal(at(2 * time.Second)) {
		t.Error("the first time it went out is the one worth keeping")
	}
}

func TestAnOrderPastItsMomentIsNeverHandedOut(t *testing.T) {
	// The unit would receive a stale instruction, which the flight safety
	// document requires a reconnecting unit to discard.
	lease := acquired(t, mine, base)
	command := approved(t, lease)

	if command.Dispatchable(at(orderWindow + time.Second)) {
		t.Error("an order past its deadline is not dispatchable")
	}
	if _, err := command.Dispatch(at(orderWindow + time.Second)); err == nil {
		t.Error("dispatching a lapsed order must be refused")
	}
}

func TestASecondAcknowledgementChangesNothing(t *testing.T) {
	lease := acquired(t, mine, base)
	command := acknowledged(t, lease, KindHold)

	again, moved := command.Acknowledge(at(9 * time.Second))
	if moved {
		t.Error("the second answer must not be applied")
	}
	if !again.AcknowledgedAt.Equal(*command.AcknowledgedAt) {
		t.Error("the first answer is the one that counts")
	}
	if again.Version != command.Version {
		t.Error("a repeated answer is not a revision")
	}
}

func TestCancellingIsOnlyPossibleBeforeTheUnitHasIt(t *testing.T) {
	// Once the unit has the order, withdrawing it is a new order, not an
	// erasure: the platform will not claim to have un-sent something.
	lease := acquired(t, mine, base)

	cancelled, err := requested(t, KindHold, lease).Cancel(mine, lease, 1, at(time.Second))
	if err != nil {
		t.Fatalf("cancel: %v", err)
	}
	if cancelled.Status != StatusCancelled {
		t.Errorf("status = %s, want CANCELLED", cancelled.Status)
	}

	command := acknowledged(t, lease, KindHold)
	if _, err := command.Cancel(mine, lease, command.Version, at(4*time.Second)); !errors.Is(err, ErrNotCancellable) {
		t.Errorf("error = %v, want ErrNotCancellable", err)
	}
}

func TestAWriteAgainstAnEndedOrderSaysSo(t *testing.T) {
	// The screen may still show it as open while its moment passed. A write
	// that quietly does nothing is worse than one that says the screen is
	// stale.
	lease := acquired(t, mine, base)
	lapsed, moved := approved(t, lease).Lapse(at(orderWindow + time.Second))
	if !moved {
		t.Fatal("the order should have lapsed")
	}

	_, err := lapsed.Approve(mine, lease, lapsed.Version, at(orderWindow+2*time.Second))
	var ended OrderEndedError
	if !errors.As(err, &ended) {
		t.Fatalf("error = %v, want an ended-order refusal", err)
	}
	if ended.Status != StatusExpired {
		t.Errorf("refusal = %+v, want EXPIRED", ended)
	}
}

func TestAnAcknowledgedOrderIsNotExpiredOutFromUnderTheUnit(t *testing.T) {
	// Its moment passing does not un-send it. The unit has it, and the effect
	// axis carries whatever can be seen.
	lease := acquired(t, mine, base)
	command := acknowledged(t, lease, KindHold)

	after, moved := command.Lapse(at(orderWindow + time.Second))
	if moved || after.Status != StatusAcknowledged {
		t.Errorf("status = %s, want it left as acknowledged", after.Status)
	}
}

func TestReportOnlyAcceptsAnOutcomeTheUnitCanGive(t *testing.T) {
	lease := acquired(t, mine, base)
	command := acknowledged(t, lease, KindHold)

	if _, err := command.Report(StatusExpired, at(10*time.Second)); !errors.Is(err, ErrTransitionNotAllowed) {
		t.Errorf("error = %v, want a refusal: expiry is not something a unit reports", err)
	}

	done, err := command.Report(StatusCompleted, at(10*time.Second))
	if err != nil {
		t.Fatalf("report: %v", err)
	}
	if !done.Ended() || done.Cancellable() {
		t.Error("a reported order has ended and cannot be withdrawn")
	}
}
