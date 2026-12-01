package adapter

import (
	"context"
	"errors"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/croppedeyebrow/sentinel-grid/services/mission-api/internal/commandcontrol/application"
	"github.com/croppedeyebrow/sentinel-grid/services/mission-api/internal/commandcontrol/domain"
	"github.com/croppedeyebrow/sentinel-grid/services/mission-api/internal/platform/ids"
)

// Integration tests against a real PostgreSQL, because the two promises that
// matter most here are kept by the schema: one live lease per unit is a
// primary key, and one unfinished order per unit is a partial unique index.
// No fake repository can prove either, and both are what the completion gate
// asks about — "under competing orders and lost acknowledgements, no unit is
// ever instructed twice".

const defaultTestDSN = "postgres://sentinel:change-me@localhost:5432/sentinel_grid?sslmode=disable"

const testSite = "10000000-0000-0000-0000-000000000001"

func testPool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	if testing.Short() {
		t.Skip("skipping database test in short mode")
	}

	dsn := os.Getenv("POSTGRES_DSN")
	if dsn == "" {
		dsn = defaultTestDSN
	}

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Skipf("no database available: %v", err)
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		t.Skipf("no database available: %v", err)
	}

	t.Cleanup(pool.Close)
	return pool
}

// testService returns a service with a unit of its own.
//
// Each test gets a fresh unit rather than sharing a seeded one: control is one
// row per unit, so tests that shared one would take each other's lease.
func testService(t *testing.T) (*application.Service, *PostgresRepository, string) {
	t.Helper()

	pool := testPool(t)
	ctx := context.Background()

	unitID, err := ids.NewUUID()
	if err != nil {
		t.Fatalf("new id: %v", err)
	}

	if _, err := pool.Exec(ctx, `
INSERT INTO patrol_units (id, site_profile_id, callsign, display_name)
VALUES ($1, $2, $3, $3)`, unitID, testSite, "CC-"+unitID[:8]); err != nil {
		t.Fatalf("create test unit: %v", err)
	}

	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		for _, statement := range []string{
			`DELETE FROM patrol_commands WHERE patrol_unit_id = $1`,
			`DELETE FROM control_leases WHERE patrol_unit_id = $1`,
			`DELETE FROM patrol_unit_snapshots WHERE patrol_unit_id = $1`,
			`DELETE FROM patrol_units WHERE id = $1`,
		} {
			if _, err := pool.Exec(ctx, statement, unitID); err != nil {
				t.Logf("cleanup %s: %v", statement, err)
			}
		}
		// Sessions are shared by nothing else, so the ones this test made go
		// with it.
		if _, err := pool.Exec(ctx, `DELETE FROM control_sessions WHERE key LIKE 'ct-%'`); err != nil {
			t.Logf("cleanup sessions: %v", err)
		}
	})

	repository := NewPostgresRepository(pool)
	counter := 0
	service := application.NewService(repository, func() (string, error) {
		counter++
		return ids.NewUUID()
	})
	return service, repository, unitID
}

func newSession(t *testing.T, service *application.Service) domain.SessionKey {
	t.Helper()

	key, _, err := service.StartSession(context.Background())
	if err != nil {
		t.Fatalf("start session: %v", err)
	}
	return key
}

func TestOnlyOneSessionHoldsAUnit(t *testing.T) {
	service, _, unitID := testService(t)
	ctx := context.Background()

	first := newSession(t, service)
	second := newSession(t, service)

	if err := service.TakeControl(ctx, unitID, first); err != nil {
		t.Fatalf("take control: %v", err)
	}

	err := service.TakeControl(ctx, unitID, second)
	var held domain.ControlHeldError
	if !errors.As(err, &held) {
		t.Fatalf("error = %v, want a control-held refusal", err)
	}
	if held.HeldBy != first {
		t.Errorf("holder = %s, want the first session", held.HeldBy)
	}
}

func TestTwoSessionsRacingForOneUnitProduceOneHolder(t *testing.T) {
	// The primary key decides it, not the order the reads happened in.
	service, _, unitID := testService(t)
	ctx := context.Background()

	sessions := make([]domain.SessionKey, 8)
	for index := range sessions {
		sessions[index] = newSession(t, service)
	}

	var (
		wait    sync.WaitGroup
		mutex   sync.Mutex
		winners []domain.SessionKey
	)
	for _, key := range sessions {
		wait.Add(1)
		go func(key domain.SessionKey) {
			defer wait.Done()
			if err := service.TakeControl(ctx, unitID, key); err == nil {
				mutex.Lock()
				winners = append(winners, key)
				mutex.Unlock()
			}
		}(key)
	}
	wait.Wait()

	if len(winners) != 1 {
		t.Fatalf("winners = %v, want exactly one holder", winners)
	}

	leases, err := NewPostgresRepository(testPool(t)).Leases(ctx, time.Now().UTC())
	if err != nil {
		t.Fatalf("load leases: %v", err)
	}
	holders := 0
	for _, lease := range leases {
		if lease.UnitID == unitID {
			holders++
		}
	}
	if holders != 1 {
		t.Errorf("stored leases for the unit = %d, want 1", holders)
	}
}

func TestAReleasedUnitCanBeTakenByAnotherSession(t *testing.T) {
	service, _, unitID := testService(t)
	ctx := context.Background()

	first := newSession(t, service)
	second := newSession(t, service)

	if err := service.TakeControl(ctx, unitID, first); err != nil {
		t.Fatalf("take control: %v", err)
	}
	if err := service.ReleaseControl(ctx, unitID, first); err != nil {
		t.Fatalf("release: %v", err)
	}
	if err := service.TakeControl(ctx, unitID, second); err != nil {
		t.Errorf("take control after release: %v", err)
	}
}

func TestARetriedOrderIsOneOrder(t *testing.T) {
	// The idempotency key is half of "no duplicate effect": a console that
	// lost the answer asks again, and the platform must not issue a second
	// instruction.
	service, repository, unitID := testService(t)
	ctx := context.Background()
	key := newSession(t, service)

	if err := service.TakeControl(ctx, unitID, key); err != nil {
		t.Fatalf("take control: %v", err)
	}

	first, err := service.Order(ctx, unitID, domain.KindHold, key, "idem-1", time.Minute)
	if err != nil {
		t.Fatalf("order: %v", err)
	}
	second, err := service.Order(ctx, unitID, domain.KindHold, key, "idem-1", time.Minute)
	if err != nil {
		t.Fatalf("retried order: %v", err)
	}

	if first.ID != second.ID {
		t.Errorf("ids = %s and %s, want one order", first.ID, second.ID)
	}

	commands, err := repository.Commands(ctx, 50)
	if err != nil {
		t.Fatalf("load commands: %v", err)
	}
	stored := 0
	for _, command := range commands {
		if command.UnitID == unitID {
			stored++
		}
	}
	if stored != 1 {
		t.Errorf("stored orders = %d, want 1", stored)
	}
}

func TestOneUnfinishedOrderPerUnitEvenUnderRacing(t *testing.T) {
	// This is the completion gate's first half, and it is the partial unique
	// index that keeps it: whichever request wins, the unit ends up with one
	// instruction in flight.
	service, repository, unitID := testService(t)
	ctx := context.Background()
	key := newSession(t, service)

	if err := service.TakeControl(ctx, unitID, key); err != nil {
		t.Fatalf("take control: %v", err)
	}

	var (
		wait     sync.WaitGroup
		mutex    sync.Mutex
		accepted []string
	)
	for attempt := 0; attempt < 8; attempt++ {
		wait.Add(1)
		go func(attempt int) {
			defer wait.Done()
			command, err := service.Order(ctx, unitID, domain.KindHold, key,
				"idem-race-"+string(rune('a'+attempt)), time.Minute)
			if err == nil {
				mutex.Lock()
				accepted = append(accepted, command.ID)
				mutex.Unlock()
			}
		}(attempt)
	}
	wait.Wait()

	unique := map[string]bool{}
	for _, id := range accepted {
		unique[id] = true
	}
	if len(unique) != 1 {
		t.Errorf("accepted orders = %v, want one", unique)
	}

	commands, err := repository.Commands(ctx, 50)
	if err != nil {
		t.Fatalf("load commands: %v", err)
	}
	inFlight := 0
	for _, command := range commands {
		if command.UnitID == unitID && command.InFlight() {
			inFlight++
		}
	}
	if inFlight != 1 {
		t.Errorf("unfinished orders = %d, want 1", inFlight)
	}
}

func TestEveryWriteRechecksTheLease(t *testing.T) {
	service, _, unitID := testService(t)
	ctx := context.Background()
	key := newSession(t, service)

	if err := service.TakeControl(ctx, unitID, key); err != nil {
		t.Fatalf("take control: %v", err)
	}
	command, err := service.Order(ctx, unitID, domain.KindHold, key, "idem-2", time.Minute)
	if err != nil {
		t.Fatalf("order: %v", err)
	}

	// The operator gives control back while the order sits unapproved.
	if err := service.ReleaseControl(ctx, unitID, key); err != nil {
		t.Fatalf("release: %v", err)
	}

	if err := service.Approve(ctx, command.ID, key, command.Version); !errors.Is(err, domain.ErrLeaseExpired) {
		t.Errorf("approve without the lease = %v, want ErrLeaseExpired", err)
	}
}

func TestATransitionRefusesAStaleVersion(t *testing.T) {
	service, _, unitID := testService(t)
	ctx := context.Background()
	key := newSession(t, service)

	if err := service.TakeControl(ctx, unitID, key); err != nil {
		t.Fatalf("take control: %v", err)
	}
	command, err := service.Order(ctx, unitID, domain.KindHold, key, "idem-3", time.Minute)
	if err != nil {
		t.Fatalf("order: %v", err)
	}

	if err := service.Approve(ctx, command.ID, key, command.Version); err != nil {
		t.Fatalf("approve: %v", err)
	}
	// The second write is built on the revision the caller read first.
	if err := service.Approve(ctx, command.ID, key, command.Version); !errors.Is(err, domain.ErrStaleVersion) {
		t.Errorf("second approve = %v, want ErrStaleVersion", err)
	}
}

func TestThePictureReadsBackWhatWasWritten(t *testing.T) {
	service, _, unitID := testService(t)
	ctx := context.Background()
	key := newSession(t, service)

	if err := service.TakeControl(ctx, unitID, key); err != nil {
		t.Fatalf("take control: %v", err)
	}
	command, err := service.Order(ctx, unitID, domain.KindHold, key, "idem-4", time.Minute)
	if err != nil {
		t.Fatalf("order: %v", err)
	}

	picture, err := service.Picture(ctx, key, 50)
	if err != nil {
		t.Fatalf("picture: %v", err)
	}

	var found *application.CommandView
	for index := range picture.Commands {
		if picture.Commands[index].Command.ID == command.ID {
			found = &picture.Commands[index]
		}
	}
	if found == nil {
		t.Fatal("the order is missing from the picture")
	}
	if found.Command.Status != domain.StatusRequested || !found.Command.Cancellable() {
		t.Errorf("order = %+v, want a withdrawable request", found.Command)
	}
	// Nothing has been asked of the unit yet, so there is nothing to judge.
	if found.Verdict.Effect != domain.EffectPending {
		t.Errorf("effect = %s, want PENDING", found.Verdict.Effect)
	}

	var unit *application.UnitView
	for index := range picture.Units {
		if picture.Units[index].Unit.ID == unitID {
			unit = &picture.Units[index]
		}
	}
	if unit == nil {
		t.Fatal("the unit is missing from the picture")
	}
	if !unit.Lease.HeldBy(key, picture.GeneratedAt) {
		t.Error("the picture must show the lease this session holds")
	}
	// An order is in flight, so nothing more may be ordered.
	if len(unit.AllowedOrders) != 0 {
		t.Errorf("allowed orders = %v, want none while an order is in flight", unit.AllowedOrders)
	}
}
