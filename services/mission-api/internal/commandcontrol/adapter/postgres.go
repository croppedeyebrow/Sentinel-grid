package adapter

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/croppedeyebrow/sentinel-grid/services/mission-api/internal/commandcontrol/application"
	"github.com/croppedeyebrow/sentinel-grid/services/mission-api/internal/commandcontrol/domain"
)

// PostgresRepository stores control sessions, leases and orders.
//
// Two of the slice's promises are kept by the schema rather than by this code:
// one lease per unit is a primary key, and one unfinished order per unit is a
// partial unique index. Every write that could race therefore runs inside a
// transaction that locks the unit's row first, and the constraints are the
// backstop if two transactions still interleave.
type PostgresRepository struct {
	pool *pgxpool.Pool
}

// NewPostgresRepository wires the repository to a pool.
func NewPostgresRepository(pool *pgxpool.Pool) *PostgresRepository {
	return &PostgresRepository{pool: pool}
}

// StartSession records a session the platform will recognise later.
func (r *PostgresRepository) StartSession(ctx context.Context, key string, now, expiresAt time.Time) error {
	_, err := r.pool.Exec(ctx, `
INSERT INTO control_sessions (key, created_at, expires_at)
VALUES ($1, $2, $3)`, key, now, expiresAt)
	if err != nil {
		return fmt.Errorf("insert control session: %w", err)
	}
	return nil
}

// Session reports whether a session is known and still live.
func (r *PostgresRepository) Session(ctx context.Context, key string, now time.Time) (bool, time.Time, error) {
	var expiresAt time.Time
	err := r.pool.QueryRow(ctx, `
SELECT expires_at FROM control_sessions WHERE key = $1 AND expires_at > $2`, key, now).Scan(&expiresAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, time.Time{}, nil
	}
	if err != nil {
		return false, time.Time{}, fmt.Errorf("load control session: %w", err)
	}
	return true, expiresAt, nil
}

// unitQuery reads the units with what the command rules need.
//
// Holding is what the platform believes the unit is doing, taken from the last
// order it completed: that is what decides whether RESUME means anything, and
// deciding it here keeps a console from forming a second opinion.
const unitQuery = `
SELECT unit.id::text, unit.callsign,
       coalesce((
           SELECT command.kind = 'HOLD'
           FROM patrol_commands command
           WHERE command.patrol_unit_id = unit.id
             AND command.status = 'COMPLETED'
           ORDER BY command.ended_at DESC
           LIMIT 1
       ), false) AS holding
FROM patrol_units unit
ORDER BY unit.callsign`

// Units lists the site's units.
func (r *PostgresRepository) Units(ctx context.Context) ([]domain.Unit, error) {
	rows, err := r.pool.Query(ctx, unitQuery)
	if err != nil {
		return nil, fmt.Errorf("query units: %w", err)
	}
	defer rows.Close()

	units := make([]domain.Unit, 0)
	for rows.Next() {
		var unit domain.Unit
		if err := rows.Scan(&unit.ID, &unit.Callsign, &unit.Holding); err != nil {
			return nil, fmt.Errorf("scan unit: %w", err)
		}
		units = append(units, unit)
	}
	return units, rows.Err()
}

// Leases loads every lease that is still control.
func (r *PostgresRepository) Leases(ctx context.Context, now time.Time) ([]domain.Lease, error) {
	rows, err := r.pool.Query(ctx, `
SELECT patrol_unit_id::text, session_key, acquired_at, expires_at
FROM control_leases
WHERE expires_at > $1`, now)
	if err != nil {
		return nil, fmt.Errorf("query control leases: %w", err)
	}
	defer rows.Close()

	leases := make([]domain.Lease, 0)
	for rows.Next() {
		var lease domain.Lease
		if err := rows.Scan(&lease.UnitID, &lease.Session, &lease.AcquiredAt, &lease.ExpiresAt); err != nil {
			return nil, fmt.Errorf("scan control lease: %w", err)
		}
		leases = append(leases, lease)
	}
	return leases, rows.Err()
}

const commandColumns = `
       command.id::text, command.patrol_unit_id::text, unit.callsign,
       command.kind, command.status, command.session_key,
       command.requested_at, command.valid_until,
       command.approved_at, command.dispatched_at, command.acknowledged_at, command.ended_at,
       command.dispatches, command.version`

// Commands lists recent orders, newest first.
func (r *PostgresRepository) Commands(ctx context.Context, limit int) ([]domain.Command, error) {
	if limit <= 0 {
		limit = 50
	}

	rows, err := r.pool.Query(ctx, `
SELECT`+commandColumns+`
FROM patrol_commands command
JOIN patrol_units unit ON unit.id = command.patrol_unit_id
ORDER BY command.requested_at DESC
LIMIT $1`, limit)
	if err != nil {
		return nil, fmt.Errorf("query commands: %w", err)
	}
	defer rows.Close()

	return scanCommands(rows)
}

// Evidence loads what the Operational Picture can say about each unit.
//
// It reads the same projection the picture is served from, deliberately: a
// command verdict that disagreed with the screen an operator is looking at
// would make both unusable. Position freshness uses the site's own window.
func (r *PostgresRepository) Evidence(ctx context.Context, now time.Time) (map[string]domain.Evidence, error) {
	rows, err := r.pool.Query(ctx, `
WITH site AS (
    SELECT position_stale_after_seconds, center AS centre
    FROM site_profiles
    ORDER BY created_at
    LIMIT 1
),
recent AS (
    SELECT observation.patrol_unit_id,
           observation.position,
           observation.observed_at,
           row_number() OVER (PARTITION BY observation.patrol_unit_id ORDER BY observation.observed_at DESC) AS rank
    FROM patrol_unit_observations observation
    WHERE observation.position IS NOT NULL
      AND observation.observed_at > $1::timestamptz - interval '10 minutes'
)
SELECT unit.id::text,
       snapshot.last_received_at IS NOT NULL
           AND snapshot.last_received_at > $1::timestamptz - make_interval(secs => site.position_stale_after_seconds) AS streaming,
       snapshot.position_observed_at IS NOT NULL
           AND snapshot.position_observed_at > $1::timestamptz - make_interval(secs => site.position_stale_after_seconds) AS position_trusted,
       coalesce(snapshot.missing_frames, 0) = 0 AS stream_complete,
       coalesce(ST_Distance(newest.position, previous.position) > 5, false) AS moving,
       coalesce(ST_Distance(newest.position, site.centre) < ST_Distance(previous.position, site.centre), false) AS towards_base
FROM patrol_units unit
CROSS JOIN site
LEFT JOIN patrol_unit_snapshots snapshot ON snapshot.patrol_unit_id = unit.id
LEFT JOIN recent newest ON newest.patrol_unit_id = unit.id AND newest.rank = 1
LEFT JOIN recent previous ON previous.patrol_unit_id = unit.id AND previous.rank = 2`, now)
	if err != nil {
		return nil, fmt.Errorf("query command evidence: %w", err)
	}
	defer rows.Close()

	evidence := make(map[string]domain.Evidence)
	for rows.Next() {
		var (
			unitID  string
			current domain.Evidence
		)
		if err := rows.Scan(
			&unitID,
			&current.Streaming,
			&current.PositionTrusted,
			&current.StreamComplete,
			&current.Moving,
			&current.MovingTowardsBase,
		); err != nil {
			return nil, fmt.Errorf("scan command evidence: %w", err)
		}
		evidence[unitID] = current
	}
	return evidence, rows.Err()
}

// CommandByIdempotencyKey returns the order a retried request already created.
func (r *PostgresRepository) CommandByIdempotencyKey(ctx context.Context, key string) (domain.Command, bool, error) {
	rows, err := r.pool.Query(ctx, `
SELECT`+commandColumns+`
FROM patrol_commands command
JOIN patrol_units unit ON unit.id = command.patrol_unit_id
WHERE command.idempotency_key = $1`, key)
	if err != nil {
		return domain.Command{}, false, fmt.Errorf("query command by idempotency key: %w", err)
	}
	defer rows.Close()

	commands, err := scanCommands(rows)
	if err != nil {
		return domain.Command{}, false, err
	}
	if len(commands) == 0 {
		return domain.Command{}, false, nil
	}
	return commands[0], true, nil
}

// WithUnitControl runs a unit-scoped write inside one transaction.
//
// The unit's row is locked first, so a racing write waits rather than deciding
// from the same stale read. The database's constraints still have the final
// say, which is what makes the promise hold under concurrency rather than
// under optimism.
func (r *PostgresRepository) WithUnitControl(
	ctx context.Context,
	unitID string,
	now time.Time,
	change application.ControlChange,
) error {
	return r.inTransaction(ctx, func(tx pgx.Tx) error {
		unit, err := lockUnit(ctx, tx, unitID)
		if err != nil {
			return err
		}
		lease, err := leaseOf(ctx, tx, unitID)
		if err != nil {
			return err
		}
		commands, err := unitCommands(ctx, tx, unitID)
		if err != nil {
			return err
		}

		write, err := change(application.UnitControl{Unit: unit, Lease: lease, Commands: commands})
		if err != nil {
			return err
		}

		if write.Release {
			if _, err := tx.Exec(ctx, `DELETE FROM control_leases WHERE patrol_unit_id = $1`, unitID); err != nil {
				return fmt.Errorf("release control: %w", err)
			}
		}
		if write.Lease != nil {
			if _, err := tx.Exec(ctx, `
INSERT INTO control_leases (patrol_unit_id, session_key, acquired_at, expires_at)
VALUES ($1, $2, $3, $4)
ON CONFLICT (patrol_unit_id) DO UPDATE
SET session_key = excluded.session_key,
    acquired_at = excluded.acquired_at,
    expires_at  = excluded.expires_at`,
				write.Lease.UnitID, string(write.Lease.Session), write.Lease.AcquiredAt, write.Lease.ExpiresAt); err != nil {
				return fmt.Errorf("store control lease: %w", err)
			}
		}
		if write.Command != nil {
			if err := insertCommand(ctx, tx, *write.Command, write.IdempotencyKey); err != nil {
				return err
			}
		}
		return nil
	})
}

// WithCommand runs an order-scoped write inside one transaction.
func (r *PostgresRepository) WithCommand(
	ctx context.Context,
	commandID string,
	now time.Time,
	change application.CommandChange,
) error {
	return r.inTransaction(ctx, func(tx pgx.Tx) error {
		command, err := lockCommand(ctx, tx, commandID)
		if err != nil {
			return err
		}
		lease, err := leaseOf(ctx, tx, command.UnitID)
		if err != nil {
			return err
		}

		write, err := change(application.CommandState{Command: command, Lease: lease})
		if err != nil {
			return err
		}
		if write.Unchanged {
			return nil
		}
		return updateCommand(ctx, tx, write.Command)
	})
}

func (r *PostgresRepository) inTransaction(ctx context.Context, work func(pgx.Tx) error) error {
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	if err := work(tx); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return translate(err)
	}
	return nil
}

func lockUnit(ctx context.Context, tx pgx.Tx, unitID string) (domain.Unit, error) {
	var unit domain.Unit
	err := tx.QueryRow(ctx, `
SELECT id::text, callsign,
       coalesce((
           SELECT command.kind = 'HOLD'
           FROM patrol_commands command
           WHERE command.patrol_unit_id = patrol_units.id AND command.status = 'COMPLETED'
           ORDER BY command.ended_at DESC
           LIMIT 1
       ), false)
FROM patrol_units
WHERE id = $1
FOR UPDATE`, unitID).Scan(&unit.ID, &unit.Callsign, &unit.Holding)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.Unit{}, application.ErrUnitNotFound
	}
	if err != nil {
		return domain.Unit{}, fmt.Errorf("lock unit: %w", err)
	}
	return unit, nil
}

func leaseOf(ctx context.Context, tx pgx.Tx, unitID string) (domain.Lease, error) {
	var lease domain.Lease
	err := tx.QueryRow(ctx, `
SELECT patrol_unit_id::text, session_key, acquired_at, expires_at
FROM control_leases
WHERE patrol_unit_id = $1`, unitID).Scan(&lease.UnitID, &lease.Session, &lease.AcquiredAt, &lease.ExpiresAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.Lease{UnitID: unitID}, nil
	}
	if err != nil {
		return domain.Lease{}, fmt.Errorf("load control lease: %w", err)
	}
	return lease, nil
}

func unitCommands(ctx context.Context, tx pgx.Tx, unitID string) ([]domain.Command, error) {
	rows, err := tx.Query(ctx, `
SELECT`+commandColumns+`
FROM patrol_commands command
JOIN patrol_units unit ON unit.id = command.patrol_unit_id
WHERE command.patrol_unit_id = $1
ORDER BY command.requested_at`, unitID)
	if err != nil {
		return nil, fmt.Errorf("query unit commands: %w", err)
	}
	defer rows.Close()

	return scanCommands(rows)
}

func lockCommand(ctx context.Context, tx pgx.Tx, commandID string) (domain.Command, error) {
	rows, err := tx.Query(ctx, `
SELECT`+commandColumns+`
FROM patrol_commands command
JOIN patrol_units unit ON unit.id = command.patrol_unit_id
WHERE command.id = $1
FOR UPDATE OF command`, commandID)
	if err != nil {
		return domain.Command{}, fmt.Errorf("lock command: %w", err)
	}
	defer rows.Close()

	commands, err := scanCommands(rows)
	if err != nil {
		return domain.Command{}, err
	}
	if len(commands) == 0 {
		return domain.Command{}, application.ErrCommandNotFound
	}
	return commands[0], nil
}

func insertCommand(ctx context.Context, tx pgx.Tx, command domain.Command, idempotencyKey string) error {
	_, err := tx.Exec(ctx, `
INSERT INTO patrol_commands (
    id, patrol_unit_id, kind, status, session_key,
    requested_at, valid_until, dispatches, version, idempotency_key)
VALUES ($1, $2, $3, $4, $5, $6, $7, 0, $8, $9)`,
		command.ID, command.UnitID, string(command.Kind), string(command.Status), string(command.Session),
		command.RequestedAt, command.ValidUntil, command.Version, idempotencyKey)
	if err != nil {
		return translate(err)
	}
	return nil
}

func updateCommand(ctx context.Context, tx pgx.Tx, command domain.Command) error {
	_, err := tx.Exec(ctx, `
UPDATE patrol_commands
SET status = $2,
    approved_at = $3,
    dispatched_at = $4,
    acknowledged_at = $5,
    ended_at = $6,
    dispatches = $7,
    version = $8
WHERE id = $1`,
		command.ID, string(command.Status),
		command.ApprovedAt, command.DispatchedAt, command.AcknowledgedAt, command.ReportedAt,
		command.Dispatches, command.Version)
	if err != nil {
		return translate(err)
	}
	return nil
}

func scanCommands(rows pgx.Rows) ([]domain.Command, error) {
	commands := make([]domain.Command, 0)
	for rows.Next() {
		var (
			command               domain.Command
			kind, status, session string
			approved, dispatched  *time.Time
			acknowledged, ended   *time.Time
		)
		if err := rows.Scan(
			&command.ID, &command.UnitID, &command.Callsign,
			&kind, &status, &session,
			&command.RequestedAt, &command.ValidUntil,
			&approved, &dispatched, &acknowledged, &ended,
			&command.Dispatches, &command.Version,
		); err != nil {
			return nil, fmt.Errorf("scan command: %w", err)
		}

		command.Kind = domain.Kind(kind)
		command.Status = domain.Status(status)
		command.Session = domain.SessionKey(session)
		command.ApprovedAt = approved
		command.DispatchedAt = dispatched
		command.AcknowledgedAt = acknowledged
		command.ReportedAt = ended
		commands = append(commands, command)
	}
	return commands, rows.Err()
}

// translate turns a constraint the database refused into the refusal the
// contract publishes.
//
// The constraints are not a safety net behind the rules — for the two that
// concurrency breaks, they *are* the rules, so what they refuse has to arrive
// at the operator as the same answer the domain would have given.
func translate(err error) error {
	if err == nil {
		return nil
	}

	message := err.Error()
	switch {
	case strings.Contains(message, "patrol_commands_one_in_flight"):
		return domain.ErrOrderInFlight
	case strings.Contains(message, "patrol_commands_idempotency"):
		return domain.ErrOrderInFlight
	case strings.Contains(message, "control_leases_pkey"):
		return domain.ErrControlHeld
	default:
		return err
	}
}
