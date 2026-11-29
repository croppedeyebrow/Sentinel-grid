package adapter

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/croppedeyebrow/sentinel-grid/services/mission-api/internal/operationalpicture/domain"
	"github.com/croppedeyebrow/sentinel-grid/services/mission-api/internal/platform/httpx"
)

// The endpoint itself, over a real socket. No database: what is being checked
// is the part between a client and the hub — who may connect, what the first
// message is, what a resync answers, and that the middleware the service wraps
// everything in still lets a socket be opened.

type noteIngest struct{ seen []domain.Ingest }

func (n *noteIngest) NoteIngest(ingest domain.Ingest) { n.seen = append(n.seen, ingest) }

var liveOrigins = []string{"http://localhost:5173", "http://localhost:4173"}

func liveServer(t *testing.T, service PictureService) (*httptest.Server, *Hub) {
	t.Helper()

	hub := NewHub(slog.New(slog.NewTextHandler(io.Discard, nil)))
	mux := http.NewServeMux()
	NewLiveHandler(service, &noteIngest{}, hub, liveOrigins, slog.New(slog.NewTextHandler(io.Discard, nil))).
		Register(mux)

	// The same wrapping the service runs in production. A middleware that
	// cannot hand over the connection turns every upgrade into a 501, so it
	// belongs in this test.
	server := httptest.NewServer(httpx.WithRequestLog(mux, slog.New(slog.NewTextHandler(io.Discard, nil))))
	t.Cleanup(server.Close)
	t.Cleanup(hub.CloseAll)
	return server, hub
}

func dial(t *testing.T, server *httptest.Server, origin string) *websocket.Conn {
	t.Helper()

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	header := http.Header{}
	if origin != "" {
		header.Set("Origin", origin)
	}

	connection, response, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(server.URL, "http")+LivePath,
		&websocket.DialOptions{HTTPHeader: header})
	if err != nil {
		status := 0
		if response != nil {
			status = response.StatusCode
		}
		t.Fatalf("dial: %v (status %d)", err, status)
	}
	t.Cleanup(func() { _ = connection.CloseNow() })
	return connection
}

func readMessage(t *testing.T, connection *websocket.Conn) map[string]any {
	t.Helper()

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	_, data, err := connection.Read(ctx)
	if err != nil {
		t.Fatalf("read: %v", err)
	}

	var message map[string]any
	if err := json.Unmarshal(data, &message); err != nil {
		t.Fatalf("decode: %v", err)
	}
	return message
}

func TestTheFeedOpensWithTheWholePicture(t *testing.T) {
	server, _ := liveServer(t, stubService{picture: picture()})

	message := readMessage(t, dial(t, server, "http://localhost:5173"))

	if message["kind"] != "SNAPSHOT" || message["revision"] != float64(1) {
		t.Fatalf("first message = %v, want a snapshot at revision 1", message)
	}
	if _, ok := message["picture"].(map[string]any); !ok {
		t.Error("the snapshot must carry the picture")
	}
}

func TestOnlyTheConsolesOriginsMayOpenTheFeed(t *testing.T) {
	// The socket is reachable from the same places the read endpoint is. A
	// socket open to any site would be a second, more permissive answer to the
	// same question.
	server, _ := liveServer(t, stubService{picture: picture()})

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	header := http.Header{}
	header.Set("Origin", "https://another.example")
	connection, response, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(server.URL, "http")+LivePath,
		&websocket.DialOptions{HTTPHeader: header})
	if err == nil {
		_ = connection.CloseNow()
		t.Fatal("a foreign origin must not open the feed")
	}
	if response == nil || response.StatusCode != http.StatusForbidden {
		t.Errorf("status = %v, want 403", response)
	}
}

func TestAResyncIsAnsweredWithAFreshPicture(t *testing.T) {
	server, _ := liveServer(t, stubService{picture: picture()})
	connection := dial(t, server, "http://localhost:5173")

	first := readMessage(t, connection)

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := connection.Write(ctx, websocket.MessageText,
		[]byte(`{"kind":"RESYNC","seenRevision":1}`)); err != nil {
		t.Fatalf("send resync: %v", err)
	}

	answer := readMessage(t, connection)
	if answer["kind"] != "SNAPSHOT" {
		t.Errorf("answer = %v, want a snapshot", answer["kind"])
	}
	// The revision moves on: a resync does not rewind the feed, the client
	// takes the snapshot's number as its new expectation.
	if answer["revision"] != first["revision"].(float64)+1 {
		t.Errorf("revision = %v, want %v", answer["revision"], first["revision"].(float64)+1)
	}
}

func TestAnUnreadableRequestDoesNotEndTheFeed(t *testing.T) {
	server, _ := liveServer(t, stubService{picture: picture()})
	connection := dial(t, server, "http://localhost:5173")
	readMessage(t, connection)

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := connection.Write(ctx, websocket.MessageText, []byte(`not json`)); err != nil {
		t.Fatalf("send nonsense: %v", err)
	}

	// The feed survives, and a resync still works afterwards.
	if err := connection.Write(ctx, websocket.MessageText,
		[]byte(`{"kind":"RESYNC","seenRevision":1}`)); err != nil {
		t.Fatalf("send resync: %v", err)
	}
	if answer := readMessage(t, connection); answer["kind"] != "SNAPSHOT" {
		t.Errorf("answer = %v, want a snapshot", answer["kind"])
	}
}

func TestEveryClientGetsItsOwnFeedAndTheSameChange(t *testing.T) {
	server, hub := liveServer(t, stubService{picture: picture()})

	first := dial(t, server, "http://localhost:5173")
	second := dial(t, server, "http://localhost:4173")

	// Each starts from its own snapshot: revisions are per connection, so both
	// see revision 1.
	for name, connection := range map[string]*websocket.Conn{"first": first, "second": second} {
		if message := readMessage(t, connection); message["revision"] != float64(1) {
			t.Errorf("%s started at revision %v, want 1", name, message["revision"])
		}
	}

	waitForSubscribers(t, hub, 2)
	hub.Broadcast(changedUnit("SG-01"), time.Now().UTC())

	for name, connection := range map[string]*websocket.Conn{"first": first, "second": second} {
		message := readMessage(t, connection)
		if message["kind"] != "UNITS" || message["revision"] != float64(2) {
			t.Errorf("%s received %v, want a units message at revision 2", name, message)
		}
	}
}

func TestADroppedClientIsToldWhy(t *testing.T) {
	// A console that was dropped should be able to say "I was too slow" rather
	// than reporting a mystery disconnection.
	server, hub := liveServer(t, stubService{picture: picture()})
	connection := dial(t, server, "http://localhost:5173")
	readMessage(t, connection)

	waitForSubscribers(t, hub, 1)
	hub.CloseAll()

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	for {
		if _, _, err := connection.Read(ctx); err != nil {
			if status := websocket.CloseStatus(err); status != websocket.StatusGoingAway {
				t.Errorf("close status = %v, want going away", status)
			}
			return
		}
	}
}

func waitForSubscribers(t *testing.T, hub *Hub, want int) {
	t.Helper()

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if hub.Subscribers() == want {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("subscribers = %d, want %d", hub.Subscribers(), want)
}
