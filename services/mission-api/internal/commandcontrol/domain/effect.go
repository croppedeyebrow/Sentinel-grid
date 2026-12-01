package domain

import "time"

// Effect is what the platform can actually see about an order.
//
// It is derived at read time from observations, never stored: the same rows and
// the same policy always produce the same verdict, which is what makes the
// Day 11 replay slice possible without a verdict history. Mission coverage is
// judged the same way (ADR 0003 §2).
type Effect string

const (
	// EffectPending means not judged yet: the unit has not acknowledged, or
	// not enough time has passed to tell.
	EffectPending Effect = "PENDING"
	// EffectConfirmed means trustworthy observations show the instructed
	// change.
	EffectConfirmed Effect = "CONFIRMED"
	// EffectNotObserved means trustworthy observations show the change did not
	// happen.
	EffectNotObserved Effect = "NOT_OBSERVED"
	// EffectUnknown means the deciding evidence cannot be trusted.
	EffectUnknown Effect = "UNKNOWN"
)

// Gap is why the evidence will not carry a verdict.
//
// It travels with the verdict because UNKNOWN on its own is unactionable: an
// operator who is told the position is stale knows what to wait for, and one
// who is told the unit is silent knows it is not about this order at all.
type Gap string

const (
	// GapSilent means nothing is arriving from the unit.
	GapSilent Gap = "SILENT"
	// GapStalePosition means the position cannot be trusted as current.
	GapStalePosition Gap = "STALE_POSITION"
	// GapIncompleteStream means the current session is missing frames, so a
	// change may have happened in a hole.
	GapIncompleteStream Gap = "INCOMPLETE_STREAM"
	// GapTooEarly means the unit has not been observed for long enough.
	GapTooEarly Gap = "TOO_EARLY"
)

// Evidence is what the Operational Picture can say about a unit, reduced to
// what an effect verdict needs.
//
// It is assembled from the projection the telemetry slice produces: per-sensor
// freshness, the stream's state and its missing frames. Reusing those facts is
// deliberate — a command verdict must not be able to disagree with the picture
// an operator is looking at.
type Evidence struct {
	// Streaming is whether anything is arriving from the unit at all.
	Streaming bool
	// PositionTrusted is whether the position is fresh enough to be read as
	// current, by the site's own window.
	PositionTrusted bool
	// StreamComplete is whether the current session has all its frames.
	StreamComplete bool
	// Moving is whether the unit's observed position is changing beyond the
	// site's tolerance.
	Moving bool
	// MovingTowardsBase is whether the distance to base is decreasing, which
	// is what a return order is judged by.
	MovingTowardsBase bool
}

// Verdict is an effect with the reasons behind it.
type Verdict struct {
	Effect Effect
	Gaps   []Gap
}

// Trustworthy reports whether a verdict was reached on evidence rather than
// around it.
func (v Verdict) Trustworthy() bool {
	return v.Effect == EffectConfirmed || v.Effect == EffectNotObserved
}

// Verify judges an order's effect.
//
// The rule that matters: **NOT_OBSERVED requires evidence.** A unit that goes
// quiet after being told to hold is UNKNOWN, never a failure — the same rule
// that stops a mission from reporting a missed checkpoint it cannot prove
// (ADR 0003 §4). A unit may also report COMPLETED while its effect stays
// UNKNOWN, and that is published as exactly that: the unit said it did it, and
// the platform cannot confirm it.
func (c Command) Verify(evidence Evidence, window time.Duration, now time.Time) Verdict {
	// A withdrawn order was never carried out, so there is nothing to judge.
	if c.Status == StatusCancelled || c.Status == StatusExpired {
		return Verdict{Effect: EffectPending}
	}
	// Nothing was asked of the unit yet.
	if c.AcknowledgedAt == nil {
		return Verdict{Effect: EffectPending, Gaps: []Gap{GapTooEarly}}
	}

	if gaps := evidence.Gaps(); len(gaps) > 0 {
		return Verdict{Effect: EffectUnknown, Gaps: gaps}
	}

	// The unit has to be watched for long enough that "it has not moved" means
	// something. Before that the honest answer is that it is too early.
	if now.Sub(*c.AcknowledgedAt) < window {
		return Verdict{Effect: EffectPending, Gaps: []Gap{GapTooEarly}}
	}

	if c.instructionObserved(evidence) {
		return Verdict{Effect: EffectConfirmed}
	}
	return Verdict{Effect: EffectNotObserved}
}

// Gaps lists every reason this evidence cannot decide, rather than the first.
//
// An operator fixing one gap should not discover a second one afterwards, and
// a console can show before ordering that the answer may be UNKNOWN.
func (e Evidence) Gaps() []Gap {
	gaps := make([]Gap, 0, 3)
	if !e.Streaming {
		gaps = append(gaps, GapSilent)
	}
	if !e.PositionTrusted {
		gaps = append(gaps, GapStalePosition)
	}
	if !e.StreamComplete {
		gaps = append(gaps, GapIncompleteStream)
	}
	if len(gaps) == 0 {
		return nil
	}
	return gaps
}

// instructionObserved is what each order looks like when it worked.
func (c Command) instructionObserved(evidence Evidence) bool {
	switch c.Kind {
	case KindHold:
		return !evidence.Moving
	case KindResume:
		return evidence.Moving
	case KindReturn:
		// Movement alone is not a return: a unit can move busily in the wrong
		// direction, and calling that confirmed would be the platform agreeing
		// with itself.
		return evidence.Moving && evidence.MovingTowardsBase
	default:
		return false
	}
}
