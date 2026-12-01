package adapter

import (
	"time"

	"github.com/croppedeyebrow/sentinel-grid/services/mission-api/internal/commandcontrol/application"
	"github.com/croppedeyebrow/sentinel-grid/services/mission-api/internal/commandcontrol/domain"
)

// The published shapes, mirroring contracts/schemas/command-control.schema.json
// and api-error.schema.json. Every field a client would otherwise have to
// derive is published: which orders a unit will accept, whether an order can
// still be withdrawn, and the moment every countdown is measured against.

type sessionDTO struct {
	Key       string `json:"key"`
	ExpiresAt string `json:"expiresAt"`
}

type pictureDTO struct {
	GeneratedAt              string           `json:"generatedAt"`
	Session                  *sessionDTO      `json:"session"`
	ObservationWindowSeconds int              `json:"observationWindowSeconds"`
	Units                    []controlledUnit `json:"units"`
	Commands                 []commandDTO     `json:"commands"`
}

type controlDTO struct {
	State            string  `json:"state"`
	Holder           *string `json:"holder"`
	ExpiresAt        *string `json:"expiresAt"`
	RemainingSeconds int     `json:"remainingSeconds"`
}

type controlledUnit struct {
	UnitID        string     `json:"unitId"`
	Callsign      string     `json:"callsign"`
	Control       controlDTO `json:"control"`
	AllowedOrders []string   `json:"allowedOrders"`
	EvidenceGaps  []string   `json:"evidenceGaps"`
}

type commandDTO struct {
	ID             string   `json:"id"`
	UnitID         string   `json:"unitId"`
	Callsign       string   `json:"callsign"`
	Kind           string   `json:"kind"`
	Status         string   `json:"status"`
	Effect         string   `json:"effect"`
	EvidenceGaps   []string `json:"evidenceGaps"`
	Version        int      `json:"version"`
	Cancellable    bool     `json:"cancellable"`
	Dispatches     int      `json:"dispatches"`
	RequestedAt    string   `json:"requestedAt"`
	ValidUntil     string   `json:"validUntil"`
	ApprovedAt     *string  `json:"approvedAt"`
	DispatchedAt   *string  `json:"dispatchedAt"`
	AcknowledgedAt *string  `json:"acknowledgedAt"`
	EndedAt        *string  `json:"endedAt"`
}

type detailsDTO struct {
	UnitID          string   `json:"unitId,omitempty"`
	HeldBy          string   `json:"heldBy,omitempty"`
	Until           string   `json:"until,omitempty"`
	CommandID       string   `json:"commandId,omitempty"`
	CommandStatus   string   `json:"commandStatus,omitempty"`
	Kind            string   `json:"kind,omitempty"`
	AllowedOrders   []string `json:"allowedOrders,omitempty"`
	ExpectedVersion *int     `json:"expectedVersion,omitempty"`
	CurrentVersion  *int     `json:"currentVersion,omitempty"`
}

type errorDTO struct {
	Code    string      `json:"code"`
	Error   string      `json:"error"`
	Details *detailsDTO `json:"details,omitempty"`
}

func newPictureDTO(picture application.Picture) pictureDTO {
	published := pictureDTO{
		GeneratedAt:              picture.GeneratedAt.UTC().Format(time.RFC3339),
		ObservationWindowSeconds: int(picture.ObservationWindow.Seconds()),
		Units:                    make([]controlledUnit, 0, len(picture.Units)),
		Commands:                 make([]commandDTO, 0, len(picture.Commands)),
	}

	if picture.Session != nil {
		published.Session = &sessionDTO{
			Key:       string(picture.Session.Key),
			ExpiresAt: picture.Session.ExpiresAt.UTC().Format(time.RFC3339),
		}
	}

	for _, unit := range picture.Units {
		published.Units = append(published.Units, controlledUnit{
			UnitID:        unit.Unit.ID,
			Callsign:      unit.Unit.Callsign,
			Control:       newControlDTO(unit.Lease, picture.Session, picture.GeneratedAt),
			AllowedOrders: kinds(unit.AllowedOrders),
			EvidenceGaps:  gaps(unit.EvidenceGaps),
		})
	}

	for _, view := range picture.Commands {
		published.Commands = append(published.Commands, newCommandDTO(view))
	}

	return published
}

// newControlDTO says what the caller may do with the unit, from its own point
// of view: HELD_BY_YOU and HELD_BY_OTHER are the same lease seen by different
// sessions, and the holder is a key rather than a name because the platform
// cannot say who is at the console.
func newControlDTO(lease domain.Lease, session *application.Session, now time.Time) controlDTO {
	if !lease.Held(now) {
		return controlDTO{State: "FREE", RemainingSeconds: 0}
	}

	holder := string(lease.Session)
	expires := lease.ExpiresAt.UTC().Format(time.RFC3339)
	state := "HELD_BY_OTHER"
	if session != nil && lease.Session == session.Key {
		state = "HELD_BY_YOU"
	}

	return controlDTO{
		State:            state,
		Holder:           &holder,
		ExpiresAt:        &expires,
		RemainingSeconds: int(lease.Remaining(now).Seconds()),
	}
}

func newCommandDTO(view application.CommandView) commandDTO {
	command := view.Command

	return commandDTO{
		ID:             command.ID,
		UnitID:         command.UnitID,
		Callsign:       command.Callsign,
		Kind:           string(command.Kind),
		Status:         string(command.Status),
		Effect:         string(view.Verdict.Effect),
		EvidenceGaps:   gaps(view.Verdict.Gaps),
		Version:        command.Version,
		Cancellable:    command.Cancellable(),
		Dispatches:     command.Dispatches,
		RequestedAt:    command.RequestedAt.UTC().Format(time.RFC3339),
		ValidUntil:     command.ValidUntil.UTC().Format(time.RFC3339),
		ApprovedAt:     moment(command.ApprovedAt),
		DispatchedAt:   moment(command.DispatchedAt),
		AcknowledgedAt: moment(command.AcknowledgedAt),
		EndedAt:        moment(command.ReportedAt),
	}
}

func kinds(values []domain.Kind) []string {
	published := make([]string, 0, len(values))
	for _, value := range values {
		published = append(published, string(value))
	}
	return published
}

func gaps(values []domain.Gap) []string {
	published := make([]string, 0, len(values))
	for _, value := range values {
		published = append(published, string(value))
	}
	return published
}

func moment(value *time.Time) *string {
	if value == nil {
		return nil
	}
	formatted := value.UTC().Format(time.RFC3339)
	return &formatted
}
