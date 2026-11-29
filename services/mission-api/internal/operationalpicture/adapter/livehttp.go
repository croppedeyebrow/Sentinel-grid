package adapter

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/coder/websocket"

	"github.com/croppedeyebrow/sentinel-grid/services/mission-api/internal/operationalpicture/domain"
	"github.com/croppedeyebrow/sentinel-grid/services/mission-api/internal/platform/httpx"
)

// LivePath is where a console opens the feed. It is a sibling of the read
// endpoint, which keeps working: that is what lets a console fall back to
// polling and say so on screen.
const LivePath = "/api/v1/operational-picture/live"

// writeTimeout bounds one write to one client. A socket that cannot take a
// message within this is not a socket anybody is reading.
const liveWriteTimeout = 5 * time.Second

// LiveHandler serves the live feed over a WebSocket.
type LiveHandler struct {
	service PictureService
	live    liveState
	hub     *Hub
	origins []string
	logger  *slog.Logger
}

// liveState is what the handler needs from the live service: the intake state
// a snapshot carries has to be remembered, or the first change after a connect
// would be announced twice.
type liveState interface {
	NoteIngest(ingest domain.Ingest)
}

// NewLiveHandler wires the feed to the picture it serves.
func NewLiveHandler(
	service PictureService,
	live liveState,
	hub *Hub,
	origins []string,
	logger *slog.Logger,
) *LiveHandler {
	if logger == nil {
		logger = slog.Default()
	}
	return &LiveHandler{service: service, live: live, hub: hub, origins: origins, logger: logger}
}

// Register mounts the feed.
func (h *LiveHandler) Register(mux *http.ServeMux) {
	mux.HandleFunc("GET "+LivePath, h.serve)
}

// clientRequest is the only thing a console sends, as published in
// contracts/schemas/operational-picture-live-request.schema.json.
type clientRequest struct {
	Kind         string `json:"kind"`
	SeenRevision *int64 `json:"seenRevision"`
}

func (h *LiveHandler) serve(w http.ResponseWriter, r *http.Request) {
	connection, err := websocket.Accept(w, r, &websocket.AcceptOptions{
		// The socket is reachable from the same places the read endpoint is.
		// Authority is a later slice; until then neither of them is a second,
		// different answer to the same question.
		OriginPatterns: h.origins,
	})
	if err != nil {
		h.logger.WarnContext(r.Context(), "live feed upgrade refused",
			slog.String("request_id", httpx.RequestID(r.Context())), slog.Any("error", err))
		return
	}

	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()

	subscriber := h.hub.Subscribe()
	defer func() {
		h.hub.Unsubscribe(subscriber, domain.CloseGoingAway)
		_ = connection.CloseNow()
	}()

	// The feed opens with the whole picture: a delta without a base is not a
	// picture, and a client that started from one could not be trusted to say
	// what it is showing.
	if err := h.sendSnapshot(ctx, connection, subscriber); err != nil {
		h.logger.WarnContext(ctx, "live feed could not start",
			slog.String("request_id", httpx.RequestID(ctx)), slog.Any("error", err))
		return
	}

	h.logger.InfoContext(ctx, "live feed opened",
		slog.String("request_id", httpx.RequestID(ctx)),
		slog.Int("clients", h.hub.Subscribers()))

	go h.readRequests(ctx, connection, subscriber, cancel)
	h.writeMessages(ctx, connection, subscriber)
}

// readRequests handles the one message a client may send, and notices the
// client going away.
func (h *LiveHandler) readRequests(
	ctx context.Context,
	connection *websocket.Conn,
	subscriber *Subscriber,
	stop context.CancelFunc,
) {
	defer stop()

	for {
		_, data, err := connection.Read(ctx)
		if err != nil {
			return
		}

		var request clientRequest
		if err := json.Unmarshal(data, &request); err != nil || request.Kind != "RESYNC" {
			h.logger.WarnContext(ctx, "live feed request ignored",
				slog.String("request_id", httpx.RequestID(ctx)))
			continue
		}

		// The client knows it missed something, so it is sent the whole
		// picture rather than the message it missed: that message is gone, and
		// a snapshot is the only answer that leaves no doubt.
		if err := h.sendSnapshot(ctx, connection, subscriber); err != nil {
			h.logger.WarnContext(ctx, "live feed resync failed",
				slog.String("request_id", httpx.RequestID(ctx)), slog.Any("error", err))
			return
		}
	}
}

func (h *LiveHandler) sendSnapshot(
	ctx context.Context,
	connection *websocket.Conn,
	subscriber *Subscriber,
) error {
	picture, err := h.service.OperationalPicture(ctx)
	if err != nil {
		return err
	}

	message, err := subscriber.Feed().Snapshot(picture, time.Now().UTC())
	if err != nil {
		return err
	}

	// The client now holds this intake state, so the next change is measured
	// against it instead of being announced again.
	h.live.NoteIngest(picture.Ingest)

	return h.write(ctx, connection, message)
}

// writeMessages pumps the hub's messages to this client until either side ends.
func (h *LiveHandler) writeMessages(
	ctx context.Context,
	connection *websocket.Conn,
	subscriber *Subscriber,
) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-subscriber.Closed():
			reason := subscriber.Reason()
			status := websocket.StatusGoingAway
			if reason == domain.CloseTooSlow {
				// The client is told why, so a dropped console can say "I was
				// too slow" rather than reporting a mystery disconnection.
				status = websocket.StatusPolicyViolation
			}
			_ = connection.Close(status, string(reason))
			return
		case message := <-subscriber.Messages():
			if err := h.write(ctx, connection, message); err != nil {
				return
			}
		}
	}
}

func (h *LiveHandler) write(
	ctx context.Context,
	connection *websocket.Conn,
	message domain.Message,
) error {
	payload, err := json.Marshal(newLiveMessageDTO(message))
	if err != nil {
		return err
	}

	ctx, cancel := context.WithTimeout(ctx, liveWriteTimeout)
	defer cancel()

	if err := connection.Write(ctx, websocket.MessageText, payload); err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return err
		}
		return err
	}
	return nil
}
