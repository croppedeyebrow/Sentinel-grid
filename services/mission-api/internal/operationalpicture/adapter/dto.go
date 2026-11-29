package adapter

import (
	"time"

	"github.com/croppedeyebrow/sentinel-grid/services/mission-api/internal/operationalpicture/domain"
)

type operationalPictureDTO struct {
	GeneratedAt  string           `json:"generatedAt"`
	Site         siteDTO          `json:"site"`
	PatrolAreas  []patrolAreaDTO  `json:"patrolAreas"`
	PatrolRoutes []patrolRouteDTO `json:"patrolRoutes"`
	Units        []patrolUnitDTO  `json:"units"`
	Ingest       ingestDTO        `json:"ingest"`
}

// ingestDTO is the platform's account of its own telemetry intake. It is
// published next to the units because a broken intake makes every unit look
// silent, and the client must be able to tell the two apart.
type ingestDTO struct {
	State       string  `json:"state"`
	LastEventAt *string `json:"lastEventAt"`
}

type siteDTO struct {
	ID     string      `json:"id"`
	Name   string      `json:"name"`
	Center positionDTO `json:"center"`
	Policy policyDTO   `json:"policy"`
}

// policyDTO is published so the console can explain why a value counts as
// stale or as a warning instead of hard-coding the same thresholds again.
type policyDTO struct {
	PositionStaleAfterSeconds int `json:"positionStaleAfterSeconds"`
	BatteryStaleAfterSeconds  int `json:"batteryStaleAfterSeconds"`
	LinkStaleAfterSeconds     int `json:"linkStaleAfterSeconds"`
	BatteryWarningPercent     int `json:"batteryWarningPercent"`
	BatteryCriticalPercent    int `json:"batteryCriticalPercent"`
	LinkWarningPercent        int `json:"linkWarningPercent"`
	LinkCriticalPercent       int `json:"linkCriticalPercent"`
}

type positionDTO struct {
	Latitude  float64 `json:"latitude"`
	Longitude float64 `json:"longitude"`
}

type polygonDTO struct {
	Type        string        `json:"type"`
	Coordinates [][][]float64 `json:"coordinates"`
}

type lineStringDTO struct {
	Type        string      `json:"type"`
	Coordinates [][]float64 `json:"coordinates"`
}

type patrolAreaDTO struct {
	ID       string     `json:"id"`
	Name     string     `json:"name"`
	Boundary polygonDTO `json:"boundary"`
}

type patrolRouteDTO struct {
	ID           string        `json:"id"`
	PatrolAreaID string        `json:"patrolAreaId"`
	Name         string        `json:"name"`
	Path         lineStringDTO `json:"path"`
}

// observedDTO keeps the value, both timestamps and the freshness verdict
// together, so a client cannot read a value without seeing how old it is.
type observedDTO[T any] struct {
	Value      *T      `json:"value"`
	ObservedAt *string `json:"observedAt"`
	ReceivedAt *string `json:"receivedAt"`
	Freshness  string  `json:"freshness"`
}

type patrolUnitDTO struct {
	ID          string                   `json:"id"`
	Callsign    string                   `json:"callsign"`
	DisplayName string                   `json:"displayName"`
	Status      string                   `json:"status"`
	Position    observedDTO[positionDTO] `json:"position"`
	Battery     observedDTO[int]         `json:"battery"`
	Link        observedDTO[int]         `json:"link"`
	Stream      streamDTO                `json:"stream"`
}

// newPatrolUnitDTO is the one place a unit becomes JSON.
//
// The live feed pushes units through it too, so a pushed unit is not merely
// validated against the same schema as a read one — it is built by the same
// code. Two functions producing "the same" shape is how two shapes begin.
func newPatrolUnitDTO(unit domain.PatrolUnitView) patrolUnitDTO {
	return patrolUnitDTO{
		ID:          unit.UnitID,
		Callsign:    unit.Callsign,
		DisplayName: unit.DisplayName,
		Status:      string(unit.Status),
		Position:    observedPosition(unit.Position),
		Battery:     observedPercent(unit.Battery),
		Link:        observedPercent(unit.Link),
		Stream:      newStreamDTO(unit),
	}
}

func newPatrolUnitDTOs(units []domain.PatrolUnitView) []patrolUnitDTO {
	published := make([]patrolUnitDTO, 0, len(units))
	for _, unit := range units {
		published = append(published, newPatrolUnitDTO(unit))
	}
	return published
}

func newIngestDTO(ingest domain.Ingest) ingestDTO {
	return ingestDTO{
		State:       string(ingest.Reported()),
		LastEventAt: moment(ingest.LastEventAt),
	}
}

func newOperationalPictureDTO(picture domain.OperationalPicture) operationalPictureDTO {
	areas := make([]patrolAreaDTO, 0, len(picture.PatrolAreas))
	for _, area := range picture.PatrolAreas {
		areas = append(areas, patrolAreaDTO{
			ID:   area.ID,
			Name: area.Name,
			Boundary: polygonDTO{
				Type:        "Polygon",
				Coordinates: [][][]float64{coordinates(area.Boundary)},
			},
		})
	}

	routes := make([]patrolRouteDTO, 0, len(picture.Routes))
	for _, route := range picture.Routes {
		routes = append(routes, patrolRouteDTO{
			ID:           route.ID,
			PatrolAreaID: route.PatrolAreaID,
			Name:         route.Name,
			Path:         lineStringDTO{Type: "LineString", Coordinates: coordinates(route.Path)},
		})
	}

	units := newPatrolUnitDTOs(picture.Units)

	return operationalPictureDTO{
		GeneratedAt: picture.GeneratedAt.UTC().Format(time.RFC3339),
		Ingest:      newIngestDTO(picture.Ingest),
		Site: siteDTO{
			ID:     picture.Site.ID,
			Name:   picture.Site.Name,
			Center: positionDTO{Latitude: picture.Site.Center.Latitude, Longitude: picture.Site.Center.Longitude},
			Policy: policyDTO{
				PositionStaleAfterSeconds: int(picture.Site.Policy.PositionWindow.Seconds()),
				BatteryStaleAfterSeconds:  int(picture.Site.Policy.BatteryWindow.Seconds()),
				LinkStaleAfterSeconds:     int(picture.Site.Policy.LinkWindow.Seconds()),
				BatteryWarningPercent:     picture.Site.Policy.BatteryWarningPercent,
				BatteryCriticalPercent:    picture.Site.Policy.BatteryCriticalPercent,
				LinkWarningPercent:        picture.Site.Policy.LinkWarningPercent,
				LinkCriticalPercent:       picture.Site.Policy.LinkCriticalPercent,
			},
		},
		PatrolAreas:  areas,
		PatrolRoutes: routes,
		Units:        units,
	}
}

// coordinates emits GeoJSON order, longitude first, so the payload can be fed
// to the map without a second conversion.
func coordinates(positions []domain.Position) [][]float64 {
	result := make([][]float64, 0, len(positions))
	for _, position := range positions {
		result = append(result, []float64{position.Longitude, position.Latitude})
	}
	return result
}

func observedPosition(observed domain.Evaluated[domain.Position]) observedDTO[positionDTO] {
	dto := observedDTO[positionDTO]{
		ObservedAt: iso(observed.ObservedAt),
		ReceivedAt: iso(observed.ReceivedAt),
		Freshness:  string(observed.Freshness),
	}
	if observed.Value != nil {
		dto.Value = &positionDTO{Latitude: observed.Value.Latitude, Longitude: observed.Value.Longitude}
	}
	return dto
}

func observedPercent(observed domain.Evaluated[int]) observedDTO[int] {
	return observedDTO[int]{
		Value:      observed.Value,
		ObservedAt: iso(observed.ObservedAt),
		ReceivedAt: iso(observed.ReceivedAt),
		Freshness:  string(observed.Freshness),
	}
}

// moment formats a time that may be unset. Nothing having arrived yet is a
// fact of its own, so it is published as null rather than as the zero time.
func moment(value time.Time) *string {
	if value.IsZero() {
		return nil
	}
	formatted := value.UTC().Format(time.RFC3339)
	return &formatted
}

func iso(value *time.Time) *string {
	if value == nil {
		return nil
	}
	formatted := value.UTC().Format(time.RFC3339)
	return &formatted
}

// streamDTO is how a unit's telemetry is behaving, as opposed to what it
// measured. These readings belong to the data quality axis: a silent unit is
// reported as unknown, never as a failure.
type streamDTO struct {
	State            string  `json:"state"`
	SessionID        *string `json:"sessionId"`
	SessionStartedAt *string `json:"sessionStartedAt"`
	LastReceivedAt   *string `json:"lastReceivedAt"`
	// Reconnected is true when the current session began inside the site's
	// window, which is what lets the console say a unit just came back.
	Reconnected bool `json:"reconnected"`
	// MissingFrames and RejectedFrames make an incomplete or refused stream
	// visible instead of letting it look like silence.
	MissingFrames  int64 `json:"missingFrames"`
	RejectedFrames int64 `json:"rejectedFrames"`
}

func newStreamDTO(unit domain.PatrolUnitView) streamDTO {
	dto := streamDTO{
		State:          string(unit.Stream.State),
		LastReceivedAt: iso(unit.Stream.LastReceivedAt),
		Reconnected:    unit.Reconnected,
		MissingFrames:  unit.Stream.MissingFrames,
		RejectedFrames: unit.Stream.RejectedFrames,
	}
	if unit.Stream.SessionID != "" {
		session := unit.Stream.SessionID
		dto.SessionID = &session
	}
	dto.SessionStartedAt = iso(unit.Stream.SessionStartedAt)
	return dto
}

// liveMessageDTO mirrors contracts/schemas/operational-picture-live-message.schema.json.
//
// One shape per kind, so the fields a client must not guess at are simply
// absent: a snapshot carries a picture, a units message carries units, an
// ingest message carries the intake.
type liveMessageDTO struct {
	Kind     string `json:"kind"`
	Revision int64  `json:"revision"`
	SentAt   string `json:"sentAt"`

	Picture *operationalPictureDTO `json:"picture,omitempty"`
	Units   []patrolUnitDTO        `json:"units,omitempty"`
	Ingest  *ingestDTO             `json:"ingest,omitempty"`
}

func newLiveMessageDTO(message domain.Message) liveMessageDTO {
	published := liveMessageDTO{
		Kind:     string(message.Kind),
		Revision: message.Revision,
		SentAt:   message.SentAt.UTC().Format(time.RFC3339),
	}

	switch message.Kind {
	case domain.MessageSnapshot:
		if message.Picture != nil {
			picture := newOperationalPictureDTO(*message.Picture)
			published.Picture = &picture
		}
	case domain.MessageUnits:
		published.Units = newPatrolUnitDTOs(message.Units)
	case domain.MessageIngest:
		if message.Ingest != nil {
			ingest := newIngestDTO(*message.Ingest)
			published.Ingest = &ingest
		}
	}

	return published
}
