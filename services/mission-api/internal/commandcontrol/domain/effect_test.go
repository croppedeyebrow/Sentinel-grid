package domain

import (
	"testing"
	"time"
)

// Effect verification, which is where this slice keeps its promise: no result
// is claimed without evidence, and no absence of evidence is called a failure.

var observationWindow = 20 * time.Second

func trustworthy(moving bool) Evidence {
	return Evidence{
		Streaming:         true,
		PositionTrusted:   true,
		StreamComplete:    true,
		Moving:            moving,
		MovingTowardsBase: moving,
	}
}

func TestNothingIsJudgedBeforeTheUnitAnswers(t *testing.T) {
	lease := acquired(t, mine, base)
	command := approved(t, lease)

	verdict := command.Verify(trustworthy(false), observationWindow, at(time.Minute))

	if verdict.Effect != EffectPending {
		t.Errorf("effect = %s, want PENDING: nothing was asked of the unit yet", verdict.Effect)
	}
	if len(verdict.Gaps) != 1 || verdict.Gaps[0] != GapTooEarly {
		t.Errorf("gaps = %v, want too early", verdict.Gaps)
	}
}

func TestAUnitMustBeWatchedLongEnoughForStillnessToMeanSomething(t *testing.T) {
	lease := acquired(t, mine, base)
	command := acknowledged(t, lease, KindHold)

	early := command.Verify(trustworthy(false), observationWindow, at(5*time.Second))
	if early.Effect != EffectPending || early.Gaps[0] != GapTooEarly {
		t.Errorf("verdict = %+v, want pending and too early", early)
	}

	later := command.Verify(trustworthy(false), observationWindow, at(30*time.Second))
	if later.Effect != EffectConfirmed {
		t.Errorf("effect = %s, want CONFIRMED", later.Effect)
	}
}

func TestATrustworthyObservationCanRefuteAnOrder(t *testing.T) {
	// The unit acknowledged and kept moving, and the observations are good
	// enough to say so.
	lease := acquired(t, mine, base)
	command := acknowledged(t, lease, KindHold)

	verdict := command.Verify(trustworthy(true), observationWindow, at(30*time.Second))

	if verdict.Effect != EffectNotObserved {
		t.Errorf("effect = %s, want NOT_OBSERVED", verdict.Effect)
	}
	if !verdict.Trustworthy() {
		t.Error("a verdict reached on evidence is trustworthy")
	}
}

func TestASilentUnitIsUnknownNotAFailure(t *testing.T) {
	// The rule that matters, and the same one that stops a mission reporting a
	// miss it cannot prove.
	lease := acquired(t, mine, base)
	command := acknowledged(t, lease, KindHold)

	evidence := trustworthy(true)
	evidence.Streaming = false

	verdict := command.Verify(evidence, observationWindow, at(time.Minute))

	if verdict.Effect != EffectUnknown {
		t.Errorf("effect = %s, want UNKNOWN", verdict.Effect)
	}
	if verdict.Trustworthy() {
		t.Error("a verdict reached around the evidence is not trustworthy")
	}
}

func TestEveryReasonTheEvidenceCannotDecideIsNamed(t *testing.T) {
	// An operator who fixes one gap should not then discover a second.
	lease := acquired(t, mine, base)
	command := acknowledged(t, lease, KindHold)

	verdict := command.Verify(Evidence{}, observationWindow, at(time.Minute))

	want := []Gap{GapSilent, GapStalePosition, GapIncompleteStream}
	if len(verdict.Gaps) != len(want) {
		t.Fatalf("gaps = %v, want %v", verdict.Gaps, want)
	}
	for index, gap := range want {
		if verdict.Gaps[index] != gap {
			t.Errorf("gaps = %v, want %v", verdict.Gaps, want)
			break
		}
	}
}

func TestAStalePositionCannotConfirmAHold(t *testing.T) {
	// "It has not moved" from a position nobody can trust is not evidence of
	// stillness — it is evidence of a stale reading.
	lease := acquired(t, mine, base)
	command := acknowledged(t, lease, KindHold)

	evidence := trustworthy(false)
	evidence.PositionTrusted = false

	if verdict := command.Verify(evidence, observationWindow, at(time.Minute)); verdict.Effect != EffectUnknown {
		t.Errorf("effect = %s, want UNKNOWN", verdict.Effect)
	}
}

func TestAStreamWithHolesCannotDecide(t *testing.T) {
	// The change may have happened inside a hole, so neither verdict is
	// available.
	lease := acquired(t, mine, base)
	command := acknowledged(t, lease, KindHold)

	evidence := trustworthy(false)
	evidence.StreamComplete = false

	verdict := command.Verify(evidence, observationWindow, at(time.Minute))
	if verdict.Effect != EffectUnknown || verdict.Gaps[0] != GapIncompleteStream {
		t.Errorf("verdict = %+v, want unknown with an incomplete stream", verdict)
	}
}

func TestAnOrderCanEndWhileItsEffectStaysUnknown(t *testing.T) {
	// The unit said it did it, and the platform cannot confirm it. That is
	// published as exactly that — neither a success nor a failure.
	lease := acquired(t, mine, base)
	command := acknowledged(t, lease, KindHold)
	done, err := command.Report(StatusCompleted, at(10*time.Second))
	if err != nil {
		t.Fatalf("report: %v", err)
	}

	evidence := trustworthy(false)
	evidence.Streaming = false

	verdict := done.Verify(evidence, observationWindow, at(time.Minute))
	if done.Status != StatusCompleted || verdict.Effect != EffectUnknown {
		t.Errorf("status = %s effect = %s, want COMPLETED and UNKNOWN", done.Status, verdict.Effect)
	}
}

func TestEachOrderIsJudgedByWhatItAskedFor(t *testing.T) {
	lease := acquired(t, mine, base)

	cases := []struct {
		kind     Kind
		evidence Evidence
		want     Effect
	}{
		{KindHold, trustworthy(false), EffectConfirmed},
		{KindHold, trustworthy(true), EffectNotObserved},
		{KindResume, trustworthy(true), EffectConfirmed},
		{KindResume, trustworthy(false), EffectNotObserved},
		{KindReturn, trustworthy(true), EffectConfirmed},
		// Movement alone is not a return: a unit can move busily in the wrong
		// direction, and calling that confirmed would be the platform agreeing
		// with itself.
		{KindReturn, Evidence{Streaming: true, PositionTrusted: true, StreamComplete: true, Moving: true}, EffectNotObserved},
	}

	for _, current := range cases {
		unit := unitUnderTest
		if current.kind == KindResume {
			unit.Holding = true
		}

		command, err := Request("cmd-x", unit, current.kind, mine, lease, nil, base, orderWindow)
		if err != nil {
			t.Fatalf("request %s: %v", current.kind, err)
		}
		command, err = command.Approve(mine, lease, 1, at(time.Second))
		if err != nil {
			t.Fatalf("approve %s: %v", current.kind, err)
		}
		command, err = command.Dispatch(at(2 * time.Second))
		if err != nil {
			t.Fatalf("dispatch %s: %v", current.kind, err)
		}
		command, _ = command.Acknowledge(at(3 * time.Second))

		if verdict := command.Verify(current.evidence, observationWindow, at(time.Minute)); verdict.Effect != current.want {
			t.Errorf("%s with moving=%t towards=%t: effect = %s, want %s",
				current.kind, current.evidence.Moving, current.evidence.MovingTowardsBase,
				verdict.Effect, current.want)
		}
	}
}

func TestAWithdrawnOrderHasNothingToJudge(t *testing.T) {
	lease := acquired(t, mine, base)
	cancelled, err := requested(t, KindHold, lease).Cancel(mine, lease, 1, at(time.Second))
	if err != nil {
		t.Fatalf("cancel: %v", err)
	}

	if verdict := cancelled.Verify(trustworthy(true), observationWindow, at(time.Minute)); verdict.Effect != EffectPending {
		t.Errorf("effect = %s, want PENDING: it was never carried out", verdict.Effect)
	}
}
