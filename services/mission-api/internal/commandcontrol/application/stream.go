package application

import (
	"context"
	"time"

	telemetry "github.com/croppedeyebrow/sentinel-grid/services/mission-api/internal/telemetry/application"
)

// StreamReports adapts the telemetry consumer's port to this service.
//
// The consumer carries the gateway's observations about orders because they
// ride the stream it already reads; it does not interpret them. The
// translation lives here so the telemetry module never has to know what an
// order is.
type StreamReports struct {
	service *Service
}

// NewStreamReports wires the adapter to the service.
func NewStreamReports(service *Service) *StreamReports {
	return &StreamReports{service: service}
}

// Apply records what the gateway observed.
func (r *StreamReports) Apply(ctx context.Context, report telemetry.CommandReport, at time.Time) error {
	return r.service.Apply(ctx, Report{
		CommandID: report.CommandID,
		Event:     ReportEvent(report.Event),
		Detail:    report.Detail,
		At:        at,
	})
}
