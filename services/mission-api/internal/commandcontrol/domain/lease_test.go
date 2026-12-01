package domain

import (
	"errors"
	"testing"
	"time"
)

// Control is the first thing this slice has to get right: everything else is a
// write somebody has to be allowed to make.

var (
	base          = time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	leaseWindow   = 2 * time.Minute
	mine          = SessionKey("session-mine")
	theirs        = SessionKey("session-theirs")
	unitUnderTest = Unit{ID: "unit-1", Callsign: "SG-01"}
)

func at(offset time.Duration) time.Time { return base.Add(offset) }

func acquired(t *testing.T, session SessionKey, now time.Time) Lease {
	t.Helper()
	lease, err := Acquire(Lease{}, unitUnderTest.ID, session, now, leaseWindow)
	if err != nil {
		t.Fatalf("acquire: %v", err)
	}
	return lease
}

func TestAUnitNobodyHoldsCanBeTaken(t *testing.T) {
	lease := acquired(t, mine, base)

	if !lease.HeldBy(mine, base) {
		t.Error("the session that took the unit holds it")
	}
	if lease.Remaining(base) != leaseWindow {
		t.Errorf("remaining = %s, want %s", lease.Remaining(base), leaseWindow)
	}
}

func TestAnotherSessionIsRefusedWithTheHolderAndTheExpiry(t *testing.T) {
	// "Someone else has it" is unactionable on its own: an operator can wait
	// for the expiry or ask for a release, and either needs the facts.
	held := acquired(t, theirs, base)

	_, err := Acquire(held, unitUnderTest.ID, mine, at(time.Second), leaseWindow)
	if !errors.Is(err, ErrControlHeld) {
		t.Fatalf("error = %v, want ErrControlHeld", err)
	}

	var refusal ControlHeldError
	if !errors.As(err, &refusal) {
		t.Fatal("the refusal must carry its facts")
	}
	if refusal.HeldBy != theirs || !refusal.Until.Equal(held.ExpiresAt) {
		t.Errorf("refusal = %+v, want the holder and its expiry", refusal)
	}
}

func TestTakingAUnitTwiceFromTheSameSessionIsSafe(t *testing.T) {
	// A console that lost the answer asks again, and must not be refused by
	// its own lease.
	first := acquired(t, mine, base)

	second, err := Acquire(first, unitUnderTest.ID, mine, at(30*time.Second), leaseWindow)
	if err != nil {
		t.Fatalf("re-acquire: %v", err)
	}
	if !second.AcquiredAt.Equal(first.AcquiredAt) {
		t.Error("re-acquiring keeps when control was first taken")
	}
	if !second.ExpiresAt.After(first.ExpiresAt) {
		t.Error("re-acquiring extends the lease")
	}
}

func TestALapsedLeaseIsNobodys(t *testing.T) {
	// Expiry is the only path to another operator's unit in this phase: a
	// forced takeover would record an action with nobody to attribute it to
	// until the permission matrix exists.
	held := acquired(t, theirs, base)
	later := at(leaseWindow + time.Second)

	if held.Held(later) {
		t.Error("a lease past its expiry is not control")
	}
	taken, err := Acquire(held, unitUnderTest.ID, mine, later, leaseWindow)
	if err != nil {
		t.Fatalf("acquire a lapsed unit: %v", err)
	}
	if !taken.HeldBy(mine, later) {
		t.Error("anyone may take a unit whose lease lapsed")
	}
}

func TestALapsedLeaseCannotBeRenewed(t *testing.T) {
	// Renewing would quietly extend control the operator had already lost,
	// and another session may legitimately hold the unit by now.
	held := acquired(t, mine, base)

	if _, err := held.Renew(mine, at(leaseWindow+time.Second), leaseWindow); !errors.Is(err, ErrLeaseExpired) {
		t.Errorf("error = %v, want ErrLeaseExpired", err)
	}
}

func TestOnlyTheHolderRenewsOrReleases(t *testing.T) {
	held := acquired(t, mine, base)

	if _, err := held.Renew(theirs, at(time.Second), leaseWindow); !errors.Is(err, ErrControlHeld) {
		t.Errorf("renew by another session = %v, want ErrControlHeld", err)
	}
	if _, err := held.Release(theirs, at(time.Second)); !errors.Is(err, ErrControlHeld) {
		t.Errorf("release by another session = %v, want ErrControlHeld", err)
	}

	released, err := held.Release(mine, at(time.Second))
	if err != nil {
		t.Fatalf("release: %v", err)
	}
	if released.Held(at(time.Second)) {
		t.Error("a released unit is nobody's")
	}
}

func TestAuthoriseIsTheCheckEveryWriteRepeats(t *testing.T) {
	held := acquired(t, mine, base)

	cases := map[string]struct {
		session SessionKey
		now     time.Time
		want    error
	}{
		"the holder, in time":  {mine, at(time.Second), nil},
		"another session":      {theirs, at(time.Second), ErrControlHeld},
		"the holder, too late": {mine, at(leaseWindow + time.Second), ErrLeaseExpired},
		"no session at all":    {"", at(time.Second), ErrControlNotHeld},
	}

	for name, current := range cases {
		err := held.Authorise(current.session, current.now)
		if current.want == nil {
			if err != nil {
				t.Errorf("%s: %v, want authorised", name, err)
			}
			continue
		}
		if !errors.Is(err, current.want) {
			t.Errorf("%s: %v, want %v", name, err, current.want)
		}
	}
}
