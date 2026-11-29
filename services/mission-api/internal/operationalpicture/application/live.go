package application

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/croppedeyebrow/sentinel-grid/services/mission-api/internal/operationalpicture/domain"
)

// ChangedUnitsReader loads only the units that changed, with the site they are
// judged by. The interface lives here, consumer-side, like the full reader's.
type ChangedUnitsReader interface {
	LoadUnits(ctx context.Context, unitIDs []string) (Projection, error)
}

// LiveService turns "these units changed" into the facts a connected console
// should be sent.
//
// It re-reads the changed units through the same reader and evaluates them with
// the same domain call the read model uses. That is deliberate: a pushed unit
// is then the same unit a plain read would return, so the two cannot describe
// different pictures. Building the pushed unit from what the consumer held in
// memory would be faster and would be a second answer to maintain.
type LiveService struct {
	reader ChangedUnitsReader
	ingest IngestStatus
	now    func() time.Time

	// reported is the last intake state a client was told about, so a change
	// is announced once rather than with every frame.
	mu       sync.Mutex
	reported domain.Ingest
}

// NewLiveService wires the live service to its reader.
func NewLiveService(reader ChangedUnitsReader, options ...LiveOption) *LiveService {
	service := &LiveService{
		reader: reader,
		ingest: func() domain.Ingest { return domain.Ingest{State: domain.IngestUnknown} },
		now:    func() time.Time { return time.Now().UTC() },
	}
	for _, option := range options {
		option(service)
	}
	return service
}

// LiveOption customises a LiveService.
type LiveOption func(*LiveService)

// WithLiveIngestStatus lets the service notice the platform's intake changing.
func WithLiveIngestStatus(status IngestStatus) LiveOption {
	return func(s *LiveService) { s.ingest = status }
}

// WithLiveClock replaces the clock freshness is judged against.
func WithLiveClock(now func() time.Time) LiveOption {
	return func(s *LiveService) { s.now = now }
}

// UnitsChanged builds the change for units that were just applied to.
//
// A unit the reader no longer returns is left out rather than guessed at: a
// unit removed between the apply and this read is not a change anybody can
// describe.
func (s *LiveService) UnitsChanged(ctx context.Context, unitIDs []string) (domain.Change, error) {
	if len(unitIDs) == 0 {
		return domain.Change{}, nil
	}

	projection, err := s.reader.LoadUnits(ctx, unitIDs)
	if err != nil {
		return domain.Change{}, fmt.Errorf("load changed units: %w", err)
	}
	if err := projection.Site.Policy.Validate(); err != nil {
		return domain.Change{}, fmt.Errorf("site %q: %w", projection.Site.ID, err)
	}

	now := s.now()
	units := make([]domain.PatrolUnitView, 0, len(projection.Units))
	for _, unit := range projection.Units {
		units = append(units, unit.Evaluate(now, projection.Site.Policy))
	}

	return domain.Change{Units: units}, nil
}

// IngestChange reports the intake state when it differs from what clients were
// last told, and nothing otherwise.
//
// This is checked on a timer as well as after an apply, because the case that
// matters most produces no applies at all: when ingest breaks, nothing arrives,
// so a change announced only by applying would never be announced.
func (s *LiveService) IngestChange() *domain.Ingest {
	current := s.ingest()

	s.mu.Lock()
	defer s.mu.Unlock()
	if !domain.IngestChanged(s.reported, current) {
		return nil
	}
	s.reported = current
	return &current
}

// NoteIngest records the intake state a snapshot just carried, so the next
// change is measured against what the client actually has.
func (s *LiveService) NoteIngest(ingest domain.Ingest) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.reported = ingest
}

// IngestOnly is a change that carries nothing but the platform's intake state,
// for the timer that notices it while no telemetry is arriving.
func IngestOnly(ingest domain.Ingest) domain.Change {
	return domain.Change{Ingest: &ingest}
}
