package adapter

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"github.com/croppedeyebrow/sentinel-grid/services/mission-api/internal/operationalpicture/domain"
)

// bufferedMessages is how far one client may fall behind before it is dropped.
//
// A connected console should be a few messages behind at worst. A client that
// is further behind than this is not reading, and trimming its messages to
// keep it attached would leave it showing a picture built on changes it never
// received — so the connection ends and it comes back to a fresh snapshot.
const bufferedMessages = 32

// Subscriber is one connected client as the hub sees it.
type Subscriber struct {
	feed     *domain.Feed
	messages chan domain.Message
	done     chan struct{}

	mu     sync.Mutex
	closed bool
}

// Messages is what the connection writes out.
func (s *Subscriber) Messages() <-chan domain.Message { return s.messages }

// Feed is this client's place in the stream, for sending it a snapshot.
func (s *Subscriber) Feed() *domain.Feed { return s.feed }

// Closed is closed when the hub has dropped this subscriber, so the connection
// can stop writing and close with the feed's reason.
func (s *Subscriber) Closed() <-chan struct{} { return s.done }

// Reason says why the feed ended, once it has.
func (s *Subscriber) Reason() domain.CloseReason {
	_, reason := s.feed.Closed()
	return reason
}

func (s *Subscriber) close(reason domain.CloseReason) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return
	}
	s.closed = true
	s.feed.Close(reason)
	close(s.done)
}

// offer hands one message to this subscriber without waiting.
//
// A full buffer is not a reason to wait: the hub is called from the path that
// applies telemetry, and blocking there would let one unread socket slow down
// ingest for everybody.
func (s *Subscriber) offer(message domain.Message) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return false
	}

	select {
	case s.messages <- message:
		return true
	default:
		return false
	}
}

// Hub fans changes out to the connected consoles.
//
// It owns no rules of its own: the order of messages, the revisions and what
// counts as a change are the domain's, and the hub is what carries the result
// to each connection.
type Hub struct {
	logger *slog.Logger

	mu          sync.Mutex
	subscribers map[*Subscriber]struct{}
}

// NewHub builds an empty hub.
func NewHub(logger *slog.Logger) *Hub {
	if logger == nil {
		logger = slog.Default()
	}
	return &Hub{logger: logger, subscribers: make(map[*Subscriber]struct{})}
}

// Subscribe adds a client. The caller sends it a snapshot before anything else.
func (h *Hub) Subscribe() *Subscriber {
	subscriber := &Subscriber{
		feed:     domain.NewFeed(),
		messages: make(chan domain.Message, bufferedMessages),
		done:     make(chan struct{}),
	}

	h.mu.Lock()
	defer h.mu.Unlock()
	h.subscribers[subscriber] = struct{}{}
	return subscriber
}

// Unsubscribe removes a client that has gone away.
func (h *Hub) Unsubscribe(subscriber *Subscriber, reason domain.CloseReason) {
	h.mu.Lock()
	delete(h.subscribers, subscriber)
	h.mu.Unlock()

	subscriber.close(reason)
}

// Subscribers is how many consoles are connected, for logging and tests.
func (h *Hub) Subscribers() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.subscribers)
}

// Broadcast sends one change to every client that has had its snapshot.
//
// A client that has not been sent its snapshot yet is skipped rather than
// failed: its snapshot is being built, and it will carry this change already.
func (h *Hub) Broadcast(change domain.Change, now time.Time) {
	if change.Empty() {
		return
	}

	h.mu.Lock()
	subscribers := make([]*Subscriber, 0, len(h.subscribers))
	for subscriber := range h.subscribers {
		subscribers = append(subscribers, subscriber)
	}
	h.mu.Unlock()

	for _, subscriber := range subscribers {
		if !subscriber.feed.Started() {
			continue
		}

		messages, err := subscriber.feed.Push(change, now)
		if err != nil {
			// The feed is closed or not started; the connection is already on
			// its way out.
			continue
		}

		for _, message := range messages {
			if subscriber.offer(message) {
				continue
			}
			// The client is not reading. Dropping it is the honest outcome,
			// and it returns to a whole picture on its next connection.
			h.logger.Warn("live feed client dropped",
				slog.String("reason", string(domain.CloseTooSlow)),
				slog.Int64("revision", message.Revision))
			h.Unsubscribe(subscriber, domain.CloseTooSlow)
			break
		}
	}
}

// Send hands one message to one client, used for the snapshot that opens a
// feed and for the one that answers a resync.
func (s *Subscriber) Send(ctx context.Context, message domain.Message) bool {
	s.mu.Lock()
	closed := s.closed
	s.mu.Unlock()
	if closed {
		return false
	}

	select {
	case s.messages <- message:
		return true
	case <-s.done:
		return false
	case <-ctx.Done():
		return false
	}
}

// CloseAll ends every feed, for shutdown.
func (h *Hub) CloseAll() {
	h.mu.Lock()
	subscribers := make([]*Subscriber, 0, len(h.subscribers))
	for subscriber := range h.subscribers {
		subscribers = append(subscribers, subscriber)
	}
	h.subscribers = make(map[*Subscriber]struct{})
	h.mu.Unlock()

	for _, subscriber := range subscribers {
		subscriber.close(domain.CloseGoingAway)
	}
}
