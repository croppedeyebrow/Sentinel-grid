package adapter

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/croppedeyebrow/sentinel-grid/services/mission-api/internal/commandcontrol/application"
	"github.com/croppedeyebrow/sentinel-grid/services/mission-api/internal/commandcontrol/domain"
	"github.com/croppedeyebrow/sentinel-grid/services/mission-api/internal/platform/httpx"
)

// Headers the contract requires on writes.
const (
	// SessionHeader carries the control session the platform issued. It is a
	// header rather than a field for the same reason an idempotency key is: it
	// says who is asking, not what is being asked.
	SessionHeader = "X-Control-Session"
	// IdempotencyHeader makes a retried order the same order.
	IdempotencyHeader = "Idempotency-Key"
)

// Service is what the handler needs from the application.
type Service interface {
	StartSession(ctx context.Context) (domain.SessionKey, time.Time, error)
	TakeControl(ctx context.Context, unitID string, session domain.SessionKey) error
	ReleaseControl(ctx context.Context, unitID string, session domain.SessionKey) error
	Order(ctx context.Context, unitID string, kind domain.Kind, session domain.SessionKey,
		idempotencyKey string, window time.Duration) (domain.Command, error)
	Approve(ctx context.Context, commandID string, session domain.SessionKey, expectedVersion int) error
	Cancel(ctx context.Context, commandID string, session domain.SessionKey, expectedVersion int) error
	Picture(ctx context.Context, session domain.SessionKey, limit int) (application.Picture, error)
}

// Handler serves Command & Control over HTTP.
type Handler struct {
	service Service
	logger  *slog.Logger
}

// NewHandler builds the handler.
func NewHandler(service Service, logger *slog.Logger) *Handler {
	if logger == nil {
		logger = slog.Default()
	}
	return &Handler{service: service, logger: logger}
}

// Register mounts the endpoints.
func (h *Handler) Register(mux *http.ServeMux) {
	mux.HandleFunc("POST /api/v1/control-sessions", h.startSession)
	mux.HandleFunc("GET /api/v1/command-control", h.picture)
	mux.HandleFunc("POST /api/v1/units/{unitId}/control", h.takeControl)
	mux.HandleFunc("DELETE /api/v1/units/{unitId}/control", h.releaseControl)
	mux.HandleFunc("POST /api/v1/commands", h.order)
	mux.HandleFunc("POST /api/v1/commands/{commandId}/approve", h.approve)
	mux.HandleFunc("POST /api/v1/commands/{commandId}/cancel", h.cancel)
}

func (h *Handler) startSession(w http.ResponseWriter, r *http.Request) {
	key, expiresAt, err := h.service.StartSession(r.Context())
	if err != nil {
		h.fail(w, r, err)
		return
	}

	h.write(w, r, http.StatusCreated, sessionDTO{
		Key:       string(key),
		ExpiresAt: expiresAt.UTC().Format(time.RFC3339),
	})
}

func (h *Handler) picture(w http.ResponseWriter, r *http.Request) {
	picture, err := h.service.Picture(r.Context(), session(r), 0)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	h.write(w, r, http.StatusOK, newPictureDTO(picture))
}

func (h *Handler) takeControl(w http.ResponseWriter, r *http.Request) {
	if err := h.service.TakeControl(r.Context(), r.PathValue("unitId"), session(r)); err != nil {
		h.fail(w, r, err)
		return
	}
	h.picture(w, r)
}

func (h *Handler) releaseControl(w http.ResponseWriter, r *http.Request) {
	if err := h.service.ReleaseControl(r.Context(), r.PathValue("unitId"), session(r)); err != nil {
		h.fail(w, r, err)
		return
	}
	h.picture(w, r)
}

// createRequest mirrors contracts/schemas/patrol-command-create-request.schema.json.
type createRequest struct {
	UnitID          string `json:"unitId"`
	Kind            string `json:"kind"`
	ValidForSeconds *int   `json:"validForSeconds"`
}

func (h *Handler) order(w http.ResponseWriter, r *http.Request) {
	var body createRequest
	if err := decode(r, &body); err != nil {
		h.invalid(w, r, err.Error())
		return
	}

	key := r.Header.Get(IdempotencyHeader)
	if key == "" {
		// Without it a retry after a lost answer becomes a second instruction,
		// which is the thing this slice must not do.
		h.invalid(w, r, "Idempotency-Key header is required")
		return
	}

	window := time.Duration(0)
	if body.ValidForSeconds != nil {
		window = time.Duration(*body.ValidForSeconds) * time.Second
	}

	ctx := r.Context()
	command, err := h.service.Order(ctx, body.UnitID, domain.Kind(body.Kind), session(r), key, window)
	if err != nil {
		h.fail(w, r, err)
		return
	}

	picture, err := h.service.Picture(ctx, session(r), 0)
	if err != nil {
		h.fail(w, r, err)
		return
	}

	h.logger.InfoContext(ctx, "command ordered",
		slog.String("request_id", httpx.RequestID(ctx)),
		slog.String("command", command.ID),
		slog.String("unit", command.UnitID),
		slog.String("kind", string(command.Kind)))

	h.write(w, r, http.StatusCreated, newPictureDTO(picture))
}

// transitionRequest mirrors the published transition request.
type transitionRequest struct {
	Version int `json:"version"`
}

func (h *Handler) approve(w http.ResponseWriter, r *http.Request) {
	h.transition(w, r, h.service.Approve)
}

func (h *Handler) cancel(w http.ResponseWriter, r *http.Request) {
	h.transition(w, r, h.service.Cancel)
}

func (h *Handler) transition(
	w http.ResponseWriter,
	r *http.Request,
	apply func(context.Context, string, domain.SessionKey, int) error,
) {
	var body transitionRequest
	if err := decode(r, &body); err != nil {
		h.invalid(w, r, err.Error())
		return
	}
	if body.Version < 1 {
		h.invalid(w, r, "version is required: a write must carry the revision the caller read")
		return
	}

	if err := apply(r.Context(), r.PathValue("commandId"), session(r), body.Version); err != nil {
		h.fail(w, r, err)
		return
	}
	h.picture(w, r)
}

func session(r *http.Request) domain.SessionKey {
	return domain.SessionKey(r.Header.Get(SessionHeader))
}

func decode(r *http.Request, into any) error {
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	return decoder.Decode(into)
}

func (h *Handler) write(w http.ResponseWriter, r *http.Request, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(body); err != nil {
		h.logger.ErrorContext(r.Context(), "write response",
			slog.String("request_id", httpx.RequestID(r.Context())), slog.Any("error", err))
	}
}

func (h *Handler) invalid(w http.ResponseWriter, r *http.Request, message string) {
	h.write(w, r, http.StatusBadRequest, errorDTO{Code: "INVALID_REQUEST", Error: message})
}

// fail turns a refusal into the code and the facts the contract publishes.
//
// Every refusal an operator can hit says what they could do instead: the
// holder and the expiry, the order that is already out, the orders that could
// be given. A bare 409 would leave the operator guessing.
func (h *Handler) fail(w http.ResponseWriter, r *http.Request, err error) {
	status, body := describe(err)

	if status >= http.StatusInternalServerError {
		h.logger.ErrorContext(r.Context(), "command control write failed",
			slog.String("request_id", httpx.RequestID(r.Context())), slog.Any("error", err))
	} else {
		h.logger.WarnContext(r.Context(), "command control write refused",
			slog.String("request_id", httpx.RequestID(r.Context())),
			slog.String("code", body.Code), slog.Any("error", err))
	}

	h.write(w, r, status, body)
}

func describe(err error) (int, errorDTO) {
	var held domain.ControlHeldError
	if errors.As(err, &held) {
		return http.StatusConflict, errorDTO{
			Code:  "CONTROL_HELD",
			Error: err.Error(),
			Details: &detailsDTO{
				UnitID: held.UnitID,
				HeldBy: string(held.HeldBy),
				Until:  held.Until.UTC().Format(time.RFC3339),
			},
		}
	}

	var inFlight domain.OrderInFlightError
	if errors.As(err, &inFlight) {
		return http.StatusConflict, errorDTO{
			Code:  "ORDER_IN_FLIGHT",
			Error: err.Error(),
			Details: &detailsDTO{
				UnitID:        inFlight.UnitID,
				CommandID:     inFlight.CommandID,
				CommandStatus: string(inFlight.Status),
			},
		}
	}

	var ended domain.OrderEndedError
	if errors.As(err, &ended) {
		return http.StatusConflict, errorDTO{
			Code:  "ORDER_ENDED",
			Error: err.Error(),
			Details: &detailsDTO{
				CommandID:     ended.CommandID,
				CommandStatus: string(ended.Status),
			},
		}
	}

	var stale domain.StaleVersionError
	if errors.As(err, &stale) {
		return http.StatusConflict, errorDTO{
			Code:  "STALE_VERSION",
			Error: err.Error(),
			Details: &detailsDTO{
				ExpectedVersion: &stale.Expected,
				CurrentVersion:  &stale.Current,
			},
		}
	}

	switch {
	case errors.Is(err, domain.ErrOrderInFlight):
		return http.StatusConflict, errorDTO{Code: "ORDER_IN_FLIGHT", Error: err.Error()}
	case errors.Is(err, domain.ErrControlHeld):
		return http.StatusConflict, errorDTO{Code: "CONTROL_HELD", Error: err.Error()}
	case errors.Is(err, domain.ErrControlNotHeld):
		return http.StatusConflict, errorDTO{Code: "CONTROL_NOT_HELD", Error: err.Error()}
	case errors.Is(err, domain.ErrLeaseExpired):
		return http.StatusConflict, errorDTO{Code: "LEASE_EXPIRED", Error: err.Error()}
	case errors.Is(err, domain.ErrNotCancellable):
		return http.StatusConflict, errorDTO{Code: "ORDER_NOT_CANCELLABLE", Error: err.Error()}
	case errors.Is(err, domain.ErrTransitionNotAllowed):
		return http.StatusConflict, errorDTO{Code: "TRANSITION_NOT_ALLOWED", Error: err.Error()}
	case errors.Is(err, domain.ErrNotOrderable):
		return http.StatusUnprocessableEntity, errorDTO{Code: "NOT_ORDERABLE", Error: err.Error()}
	case errors.Is(err, domain.ErrUnknownKind):
		return http.StatusUnprocessableEntity, errorDTO{Code: "UNKNOWN_ORDER", Error: err.Error()}
	case errors.Is(err, domain.ErrInvalidWindow):
		return http.StatusUnprocessableEntity, errorDTO{Code: "INVALID_WINDOW", Error: err.Error()}
	case errors.Is(err, application.ErrCommandNotFound):
		return http.StatusNotFound, errorDTO{Code: "COMMAND_NOT_FOUND", Error: err.Error()}
	case errors.Is(err, application.ErrUnitNotFound):
		return http.StatusNotFound, errorDTO{Code: "UNIT_NOT_FOUND", Error: err.Error()}
	case errors.Is(err, application.ErrIdempotencyKeyRequired):
		return http.StatusBadRequest, errorDTO{Code: "INVALID_REQUEST", Error: err.Error()}
	case errors.Is(err, application.ErrNoSession):
		// The caller presented no session the platform knows. It is not a
		// weaker caller — it is no caller at all.
		return http.StatusConflict, errorDTO{Code: "CONTROL_NOT_HELD", Error: err.Error()}
	default:
		return http.StatusServiceUnavailable, errorDTO{
			Code:  "PROJECTION_UNAVAILABLE",
			Error: "command control is unavailable",
		}
	}
}
