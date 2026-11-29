package application

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/croppedeyebrow/sentinel-grid/services/mission-api/internal/operationalpicture/domain"
)

type fakeUnitReader struct {
	projection Projection
	err        error
	asked      [][]string
}

func (f *fakeUnitReader) LoadUnits(_ context.Context, unitIDs []string) (Projection, error) {
	f.asked = append(f.asked, unitIDs)
	if f.err != nil {
		return Projection{}, f.err
	}
	return f.projection, nil
}

func liveReader(units ...domain.PatrolUnitSnapshot) *fakeUnitReader {
	return &fakeUnitReader{projection: Projection{
		Site:  projectionWith().Site,
		Units: units,
	}}
}

func TestAChangedUnitIsJudgedTheSameWayAReadWouldJudgeIt(t *testing.T) {
	// The pushed unit has to be the unit a plain read would return, so the
	// same evaluation runs here. Anything else would be a second answer.
	stale := freshUnit("SG-02")
	stale.Position.ObservedAt = observedAt(-20 * time.Minute)
	reader := liveReader(stale)

	service := NewLiveService(reader, WithLiveClock(func() time.Time { return fixedNow }))
	change, err := service.UnitsChanged(context.Background(), []string{"SG-02"})
	if err != nil {
		t.Fatalf("units changed: %v", err)
	}

	if len(change.Units) != 1 {
		t.Fatalf("units = %d, want 1", len(change.Units))
	}
	if change.Units[0].Position.Freshness != domain.FreshnessStale {
		t.Errorf("position freshness = %s, want STALE", change.Units[0].Position.Freshness)
	}
	if change.Units[0].Status != domain.UnitStatusUnknown {
		t.Errorf("status = %s, want UNKNOWN: a stale position is not evidence", change.Units[0].Status)
	}
}

func TestNoUnitsMeansNoChangeAndNoRead(t *testing.T) {
	reader := liveReader()
	service := NewLiveService(reader)

	change, err := service.UnitsChanged(context.Background(), nil)
	if err != nil {
		t.Fatalf("units changed: %v", err)
	}

	if !change.Empty() {
		t.Error("nothing changed, so there is nothing to send")
	}
	if len(reader.asked) != 0 {
		t.Error("the projection must not be read when nothing changed")
	}
}

func TestAFailedReadIsReportedRatherThanGuessedAt(t *testing.T) {
	reader := liveReader()
	reader.err = errors.New("projection unavailable")
	service := NewLiveService(reader)

	if _, err := service.UnitsChanged(context.Background(), []string{"SG-01"}); err == nil {
		t.Error("a read that failed cannot become a push")
	}
}

func TestTheIntakeStateIsAnnouncedOncePerChange(t *testing.T) {
	// It is checked after every apply, which is every frame. Announcing a
	// state that has not changed would be a message per frame telling the
	// operator nothing.
	state := domain.IngestReceiving
	service := NewLiveService(liveReader(), WithLiveIngestStatus(func() domain.Ingest {
		return domain.Ingest{State: state, LastEventAt: fixedNow}
	}))

	// The first check reports it: clients were told nothing yet, and the zero
	// value is UNKNOWN.
	if first := service.IngestChange(); first == nil || first.State != domain.IngestReceiving {
		t.Fatalf("first change = %+v, want RECEIVING", first)
	}
	if again := service.IngestChange(); again != nil {
		t.Errorf("second change = %+v, want nothing: the state did not move", again)
	}

	state = domain.IngestNotReceiving
	if broken := service.IngestChange(); broken == nil || broken.State != domain.IngestNotReceiving {
		t.Errorf("after breaking = %+v, want NOT_RECEIVING", broken)
	}
}

func TestASnapshotCountsAsHavingToldTheClient(t *testing.T) {
	// A connecting client receives the intake state inside its snapshot. If
	// that did not count, its first delta would announce the same state again.
	service := NewLiveService(liveReader(), WithLiveIngestStatus(func() domain.Ingest {
		return domain.Ingest{State: domain.IngestReceiving, LastEventAt: fixedNow}
	}))

	service.NoteIngest(domain.Ingest{State: domain.IngestReceiving, LastEventAt: fixedNow})

	if change := service.IngestChange(); change != nil {
		t.Errorf("change = %+v, want nothing: the snapshot already carried it", change)
	}
}

func TestIngestOnlyCarriesNothingElse(t *testing.T) {
	change := IngestOnly(domain.Ingest{State: domain.IngestNotReceiving})

	if change.Empty() {
		t.Fatal("an intake change is a change")
	}
	if len(change.Units) != 0 {
		t.Error("the timer knows about the intake, not about units")
	}
}
