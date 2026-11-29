package adapter

import (
	"context"
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/croppedeyebrow/sentinel-grid/services/mission-api/internal/operationalpicture/domain"
)

// The hub carries what the domain decided. What is tested here is the carrying:
// who gets a message, and what happens to a client that is not reading.

var broadcastAt = time.Date(2026, 11, 29, 10, 0, 0, 0, time.UTC)

func quietHub() *Hub {
	return NewHub(slog.New(slog.NewTextHandler(io.Discard, nil)))
}

func changedUnit(callsign string) domain.Change {
	return domain.Change{Units: []domain.PatrolUnitView{{
		UnitID:   callsign,
		Callsign: callsign,
		Status:   domain.UnitStatusNormal,
	}}}
}

func started(t *testing.T, hub *Hub) *Subscriber {
	t.Helper()
	subscriber := hub.Subscribe()

	message, err := subscriber.Feed().Snapshot(domain.OperationalPicture{GeneratedAt: broadcastAt}, broadcastAt)
	if err != nil {
		t.Fatalf("snapshot: %v", err)
	}
	if !subscriber.Send(context.Background(), message) {
		t.Fatal("the snapshot could not be queued")
	}
	// The snapshot is read off, as a connection would, so the buffer starts
	// empty for the test that fills it.
	<-subscriber.Messages()
	return subscriber
}

func TestABroadcastReachesEveryStartedClient(t *testing.T) {
	hub := quietHub()
	first := started(t, hub)
	second := started(t, hub)

	hub.Broadcast(changedUnit("SG-01"), broadcastAt)

	for name, subscriber := range map[string]*Subscriber{"first": first, "second": second} {
		select {
		case message := <-subscriber.Messages():
			if message.Kind != domain.MessageUnits || message.Units[0].Callsign != "SG-01" {
				t.Errorf("%s received %+v, want the changed unit", name, message)
			}
		default:
			t.Errorf("%s received nothing", name)
		}
	}
}

func TestAClientWithoutItsSnapshotIsSkippedNotFailed(t *testing.T) {
	// Its snapshot is still being built, and it will carry this change
	// already. Sending a delta first would describe a picture it does not have.
	hub := quietHub()
	waiting := hub.Subscribe()

	hub.Broadcast(changedUnit("SG-01"), broadcastAt)

	if len(waiting.Messages()) != 0 {
		t.Error("a client that has not been sent its snapshot must not receive a delta")
	}
	if closed, _ := waiting.Feed().Closed(); closed {
		t.Error("skipping a client is not dropping it")
	}
}

func TestNothingIsBroadcastForAChangeThatChangedNothing(t *testing.T) {
	hub := quietHub()
	subscriber := started(t, hub)

	hub.Broadcast(domain.Change{}, broadcastAt)

	if len(subscriber.Messages()) != 0 {
		t.Error("an empty change must produce no message")
	}
	if subscriber.Feed().Revision() != 1 {
		t.Errorf("revision = %d, want 1: nothing was sent", subscriber.Feed().Revision())
	}
}

func TestAClientThatStopsReadingIsDropped(t *testing.T) {
	// The buffer is what a connection may fall behind by. Past it the client
	// is not reading, and trimming its messages to keep it attached would
	// leave it showing a picture built on changes it never received.
	hub := quietHub()
	slow := started(t, hub)

	for sent := 0; sent < bufferedMessages+5; sent++ {
		hub.Broadcast(changedUnit("SG-01"), broadcastAt)
	}

	select {
	case <-slow.Closed():
	default:
		t.Fatal("a client that never reads must be dropped")
	}
	if slow.Reason() != domain.CloseTooSlow {
		t.Errorf("reason = %s, want TOO_SLOW", slow.Reason())
	}
	if hub.Subscribers() != 0 {
		t.Errorf("subscribers = %d, want the dropped client removed", hub.Subscribers())
	}
}

func TestOneSlowClientDoesNotStopTheOthers(t *testing.T) {
	hub := quietHub()
	slow := started(t, hub)
	keeping := started(t, hub)

	for sent := 0; sent < bufferedMessages+5; sent++ {
		hub.Broadcast(changedUnit("SG-01"), broadcastAt)
		// The attentive client reads as it goes, which is the whole difference.
		select {
		case <-keeping.Messages():
		default:
		}
	}

	if closed, _ := slow.Feed().Closed(); !closed {
		t.Error("the client that was not reading should be gone")
	}
	if closed, _ := keeping.Feed().Closed(); closed {
		t.Error("the client that kept up must survive")
	}
	if hub.Subscribers() != 1 {
		t.Errorf("subscribers = %d, want only the attentive one", hub.Subscribers())
	}
}

func TestShutdownEndsEveryFeed(t *testing.T) {
	hub := quietHub()
	subscriber := started(t, hub)

	hub.CloseAll()

	select {
	case <-subscriber.Closed():
	default:
		t.Fatal("shutdown must end the feed")
	}
	if subscriber.Reason() != domain.CloseGoingAway {
		t.Errorf("reason = %s, want GOING_AWAY", subscriber.Reason())
	}
	if hub.Subscribers() != 0 {
		t.Errorf("subscribers = %d, want none", hub.Subscribers())
	}
}
