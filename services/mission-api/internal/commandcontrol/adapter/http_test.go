package adapter

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/croppedeyebrow/sentinel-grid/services/mission-api/internal/commandcontrol/application"
	"github.com/croppedeyebrow/sentinel-grid/services/mission-api/internal/commandcontrol/domain"
)

// The handler's job is to answer in the shape the contract publishes and to
// turn every refusal into a code with the facts behind it. Both are checked
// against the published schema rather than against a hand-written expectation.

var requestedAt = time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)

type stubService struct {
	picture application.Picture
	err     error
	// calls records what the handler passed through, so the header handling is
	// visible rather than inferred.
	session        domain.SessionKey
	idempotencyKey string
	window         time.Duration
	version        int
}

func (s *stubService) StartSession(context.Context) (domain.SessionKey, time.Time, error) {
	if s.err != nil {
		return "", time.Time{}, s.err
	}
	return "cs-new", requestedAt.Add(30 * time.Minute), nil
}

func (s *stubService) TakeControl(_ context.Context, _ string, session domain.SessionKey) error {
	s.session = session
	return s.err
}

func (s *stubService) ReleaseControl(_ context.Context, _ string, session domain.SessionKey) error {
	s.session = session
	return s.err
}

func (s *stubService) Order(
	_ context.Context,
	unitID string,
	kind domain.Kind,
	session domain.SessionKey,
	idempotencyKey string,
	window time.Duration,
) (domain.Command, error) {
	s.session = session
	s.idempotencyKey = idempotencyKey
	s.window = window
	if s.err != nil {
		return domain.Command{}, s.err
	}
	return domain.Command{ID: "cmd-1", UnitID: unitID, Kind: kind, Status: domain.StatusRequested, Version: 1}, nil
}

func (s *stubService) Approve(_ context.Context, _ string, session domain.SessionKey, version int) error {
	s.session = session
	s.version = version
	return s.err
}

func (s *stubService) Cancel(_ context.Context, _ string, session domain.SessionKey, version int) error {
	s.session = session
	s.version = version
	return s.err
}

func (s *stubService) Picture(_ context.Context, session domain.SessionKey, _ int) (application.Picture, error) {
	if s.err != nil {
		return application.Picture{}, s.err
	}
	picture := s.picture
	if session != "" {
		picture.Session = &application.Session{Key: session, ExpiresAt: requestedAt.Add(30 * time.Minute)}
	}
	return picture, nil
}

func quietHandler(service Service) http.Handler {
	mux := http.NewServeMux()
	NewHandler(service, slog.New(slog.NewTextHandler(io.Discard, nil))).Register(mux)
	return mux
}

func picture() application.Picture {
	lease := domain.Lease{
		UnitID:     "unit-1",
		Session:    "cs-mine",
		AcquiredAt: requestedAt,
		ExpiresAt:  requestedAt.Add(90 * time.Second),
	}
	acknowledged := requestedAt.Add(3 * time.Second)

	return application.Picture{
		GeneratedAt:       requestedAt,
		ObservationWindow: 20 * time.Second,
		Units: []application.UnitView{
			{
				Unit:          domain.Unit{ID: "unit-1", Callsign: "SG-01"},
				Lease:         lease,
				AllowedOrders: []domain.Kind{domain.KindHold, domain.KindReturn},
			},
			{
				Unit:         domain.Unit{ID: "unit-2", Callsign: "SG-02"},
				EvidenceGaps: []domain.Gap{domain.GapSilent, domain.GapStalePosition},
			},
		},
		Commands: []application.CommandView{
			{
				Command: domain.Command{
					ID: "cmd-1", UnitID: "unit-1", Callsign: "SG-01",
					Kind: domain.KindHold, Status: domain.StatusAcknowledged,
					RequestedAt: requestedAt, ValidUntil: requestedAt.Add(time.Minute),
					AcknowledgedAt: &acknowledged, Dispatches: 2, Version: 4,
				},
				Verdict: domain.Verdict{Effect: domain.EffectUnknown, Gaps: []domain.Gap{domain.GapSilent}},
			},
		},
	}
}

func do(t *testing.T, handler http.Handler, method, path, body string, headers map[string]string) *httptest.ResponseRecorder {
	t.Helper()

	var reader io.Reader = http.NoBody
	if body != "" {
		reader = bytes.NewBufferString(body)
	}
	request := httptest.NewRequest(method, path, reader)
	for key, value := range headers {
		request.Header.Set(key, value)
	}

	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	return response
}

func TestThePictureMatchesThePublishedContract(t *testing.T) {
	handler := quietHandler(&stubService{picture: picture()})

	response := do(t, handler, http.MethodGet, "/api/v1/command-control", "", map[string]string{
		SessionHeader: "cs-mine",
	})
	if response.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", response.Code)
	}

	var instance any
	if err := json.Unmarshal(response.Body.Bytes(), &instance); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if err := schemaFor(t, "command-control").Validate(instance); err != nil {
		t.Errorf("response violates the published contract: %v", err)
	}
}

func TestThePictureTellsEachSessionWhatItHolds(t *testing.T) {
	// The same lease is HELD_BY_YOU to its holder and HELD_BY_OTHER to anybody
	// else, and the holder is a key rather than a name.
	handler := quietHandler(&stubService{picture: picture()})

	for session, want := range map[string]string{"cs-mine": "HELD_BY_YOU", "cs-other": "HELD_BY_OTHER"} {
		response := do(t, handler, http.MethodGet, "/api/v1/command-control", "", map[string]string{
			SessionHeader: session,
		})

		var body struct {
			Units []struct {
				Control struct {
					State            string `json:"state"`
					Holder           string `json:"holder"`
					RemainingSeconds int    `json:"remainingSeconds"`
				} `json:"control"`
			} `json:"units"`
		}
		if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
			t.Fatalf("decode: %v", err)
		}
		if body.Units[0].Control.State != want {
			t.Errorf("%s sees %s, want %s", session, body.Units[0].Control.State, want)
		}
		if body.Units[0].Control.Holder != "cs-mine" {
			t.Errorf("holder = %q, want the session key", body.Units[0].Control.Holder)
		}
		if body.Units[0].Control.RemainingSeconds != 90 {
			t.Errorf("remaining = %d, want 90 measured against generatedAt",
				body.Units[0].Control.RemainingSeconds)
		}
	}
}

func TestOrderingRequiresAnIdempotencyKey(t *testing.T) {
	// Without it a retry after a lost answer becomes a second instruction,
	// which is the thing this slice must not do.
	handler := quietHandler(&stubService{picture: picture()})

	response := do(t, handler, http.MethodPost, "/api/v1/commands",
		`{"unitId":"unit-1","kind":"HOLD"}`, map[string]string{SessionHeader: "cs-mine"})

	if response.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", response.Code)
	}
	if code := codeOf(t, response); code != "INVALID_REQUEST" {
		t.Errorf("code = %s, want INVALID_REQUEST", code)
	}
}

func TestOrderingPassesTheHeadersAndTheWindowThrough(t *testing.T) {
	service := &stubService{picture: picture()}
	handler := quietHandler(service)

	response := do(t, handler, http.MethodPost, "/api/v1/commands",
		`{"unitId":"unit-1","kind":"HOLD","validForSeconds":90}`,
		map[string]string{SessionHeader: "cs-mine", IdempotencyHeader: "key-1"})

	if response.Code != http.StatusCreated {
		t.Fatalf("status = %d, want 201", response.Code)
	}
	if service.session != "cs-mine" || service.idempotencyKey != "key-1" {
		t.Errorf("service saw session %q key %q", service.session, service.idempotencyKey)
	}
	if service.window != 90*time.Second {
		t.Errorf("window = %s, want 90s", service.window)
	}
}

func TestATransitionMustCarryTheVersionTheCallerRead(t *testing.T) {
	service := &stubService{picture: picture()}
	handler := quietHandler(service)

	if response := do(t, handler, http.MethodPost, "/api/v1/commands/cmd-1/approve", `{}`,
		map[string]string{SessionHeader: "cs-mine"}); response.Code != http.StatusBadRequest {
		t.Errorf("status = %d, want 400 without a version", response.Code)
	}

	if response := do(t, handler, http.MethodPost, "/api/v1/commands/cmd-1/approve", `{"version":4}`,
		map[string]string{SessionHeader: "cs-mine"}); response.Code != http.StatusOK {
		t.Errorf("status = %d, want 200", response.Code)
	}
	if service.version != 4 {
		t.Errorf("version = %d, want 4", service.version)
	}
}

func TestAnUnknownFieldIsRefusedRatherThanIgnored(t *testing.T) {
	handler := quietHandler(&stubService{picture: picture()})

	response := do(t, handler, http.MethodPost, "/api/v1/commands",
		`{"unitId":"unit-1","kind":"HOLD","altitude":50}`,
		map[string]string{SessionHeader: "cs-mine", IdempotencyHeader: "key-1"})

	if response.Code != http.StatusBadRequest {
		t.Errorf("status = %d, want 400: a field the platform does not know may be the caller's whole intent",
			response.Code)
	}
}

func TestEveryRefusalCarriesTheFactsBehindIt(t *testing.T) {
	cases := map[string]struct {
		err    error
		status int
		code   string
		check  func(t *testing.T, details map[string]any)
	}{
		"another session holds the unit": {
			err: domain.ControlHeldError{
				UnitID: "unit-1", HeldBy: "cs-other", Until: requestedAt.Add(time.Minute),
			},
			status: http.StatusConflict,
			code:   "CONTROL_HELD",
			check: func(t *testing.T, details map[string]any) {
				// Without the holder and the expiry an operator cannot decide
				// whether to wait or to ask for a release.
				if details["heldBy"] != "cs-other" || details["until"] == nil {
					t.Errorf("details = %v, want the holder and the expiry", details)
				}
			},
		},
		"an order is already out": {
			err: domain.OrderInFlightError{
				UnitID: "unit-1", CommandID: "cmd-9", Status: domain.StatusDispatched,
			},
			status: http.StatusConflict,
			code:   "ORDER_IN_FLIGHT",
			check: func(t *testing.T, details map[string]any) {
				if details["commandId"] != "cmd-9" || details["commandStatus"] != "DISPATCHED" {
					t.Errorf("details = %v, want the order that is already out", details)
				}
			},
		},
		"the order has ended": {
			err:    domain.OrderEndedError{CommandID: "cmd-9", Status: domain.StatusExpired},
			status: http.StatusConflict,
			code:   "ORDER_ENDED",
			check: func(t *testing.T, details map[string]any) {
				if details["commandStatus"] != "EXPIRED" {
					t.Errorf("details = %v, want the state that refused the write", details)
				}
			},
		},
		"the screen was stale": {
			err:    domain.StaleVersionError{Expected: 2, Current: 5},
			status: http.StatusConflict,
			code:   "STALE_VERSION",
			check: func(t *testing.T, details map[string]any) {
				if details["expectedVersion"] != 2.0 || details["currentVersion"] != 5.0 {
					t.Errorf("details = %v, want both versions", details)
				}
			},
		},
		"the lease lapsed":            {err: domain.ErrLeaseExpired, status: http.StatusConflict, code: "LEASE_EXPIRED"},
		"the unit was never held":     {err: domain.ErrControlNotHeld, status: http.StatusConflict, code: "CONTROL_NOT_HELD"},
		"the unit already has it":     {err: domain.ErrNotCancellable, status: http.StatusConflict, code: "ORDER_NOT_CANCELLABLE"},
		"not an order it can take":    {err: domain.ErrNotOrderable, status: http.StatusUnprocessableEntity, code: "NOT_ORDERABLE"},
		"not an order we know":        {err: domain.ErrUnknownKind, status: http.StatusUnprocessableEntity, code: "UNKNOWN_ORDER"},
		"no order with that id":       {err: application.ErrCommandNotFound, status: http.StatusNotFound, code: "COMMAND_NOT_FOUND"},
		"no session the platform has": {err: application.ErrNoSession, status: http.StatusConflict, code: "CONTROL_NOT_HELD"},
		"the store is unreachable":    {err: errors.New("connection refused"), status: http.StatusServiceUnavailable, code: "PROJECTION_UNAVAILABLE"},
	}

	schema := schemaFor(t, "api-error")

	for name, current := range cases {
		handler := quietHandler(&stubService{picture: picture(), err: current.err})
		response := do(t, handler, http.MethodPost, "/api/v1/commands/cmd-1/approve", `{"version":1}`,
			map[string]string{SessionHeader: "cs-mine"})

		if response.Code != current.status {
			t.Errorf("%s: status = %d, want %d", name, response.Code, current.status)
		}

		var body map[string]any
		if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
			t.Fatalf("%s: decode: %v", name, err)
		}
		if err := schema.Validate(body); err != nil {
			t.Errorf("%s: refusal violates the published contract: %v", name, err)
		}
		if body["code"] != current.code {
			t.Errorf("%s: code = %v, want %s", name, body["code"], current.code)
		}
		if current.check != nil {
			details, ok := body["details"].(map[string]any)
			if !ok {
				t.Errorf("%s: the refusal carries no details", name)
				continue
			}
			current.check(t, details)
		}
	}
}

func codeOf(t *testing.T, response *httptest.ResponseRecorder) string {
	t.Helper()

	var body struct {
		Code string `json:"code"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode: %v", err)
	}
	return body.Code
}
