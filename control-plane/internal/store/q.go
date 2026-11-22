// Package store is the only package that talks to Postgres (instructions.md §5).
package store

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

var (
	// ErrNotFound means no row matched (scoped lookups never reveal other scopes).
	ErrNotFound = errors.New("not found")
	// ErrConflict covers optimistic-concurrency and uniqueness violations (409).
	ErrConflict = errors.New("conflict")
	// ErrTombstones: the dataset chain carries forgotten IDs; appends are refused until a tombstone-aware scan exists.
	ErrTombstones = errors.New("dataset has tombstones")
	// ErrStale means a fenced predicate matched no row (SEC-WRK-04).
	ErrStale = errors.New("stale attempt")
)

// Q is satisfied by both the pool and a transaction.
type Q interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// DB wraps a bounded pgx pool.
type DB struct{ pool *pgxpool.Pool }

// Open connects with statement/lock/idle-in-tx timeouts and no server-side statement cache
// (SEC-DB-04, SEC-DB-08).
func Open(ctx context.Context, dsn string, maxConns int32) (*DB, error) {
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		return nil, errors.New("invalid database url")
	}
	cfg.MaxConns = maxConns
	cfg.ConnConfig.DefaultQueryExecMode = pgx.QueryExecModeExec
	cfg.ConnConfig.RuntimeParams["statement_timeout"] = "15000"
	cfg.ConnConfig.RuntimeParams["lock_timeout"] = "5000"
	cfg.ConnConfig.RuntimeParams["idle_in_transaction_session_timeout"] = "15000"
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, errors.New("database unavailable")
	}
	return &DB{pool: pool}, nil
}

// Close releases the pool.
func (d *DB) Close() { d.pool.Close() }

// Ping is the /readyz check.
func (d *DB) Ping(ctx context.Context) error {
	c, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	return d.pool.Ping(c)
}

// Pool exposes the pool for read-only helpers (never used for status writes).
func (d *DB) Pool() Q { return d.pool }

// IsUnavailable reports connectivity-class errors (mapped to 503, never to cached trust).
func IsUnavailable(err error) bool {
	var pe *pgconn.PgError
	if errors.As(err, &pe) {
		return len(pe.Code) >= 2 && (pe.Code[:2] == "08" || pe.Code[:2] == "57" || pe.Code[:2] == "53")
	}
	var ce *pgconn.ConnectError
	return errors.As(err, &ce) || errors.Is(err, context.DeadlineExceeded)
}

func isCode(err error, codes ...string) bool {
	var pe *pgconn.PgError
	if !errors.As(err, &pe) {
		return false
	}
	for _, c := range codes {
		if pe.Code == c {
			return true
		}
	}
	return false
}

// Tx runs fn in one transaction, retrying deadlock/serialization failures a bounded number of times.
// No network calls may happen inside fn (SEC-DB-04).
func (d *DB) Tx(ctx context.Context, fn func(Q) error) error {
	const attempts = 3
	var err error
	for i := 0; i < attempts; i++ {
		err = d.once(ctx, fn)
		if err == nil || !isCode(err, "40P01", "40001") {
			return err
		}
	}
	return fmt.Errorf("transaction retries exhausted: %w", err)
}

func (d *DB) once(ctx context.Context, fn func(Q) error) error {
	tx, err := d.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.ReadCommitted})
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if err := fn(tx); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// IsUnique reports a unique-violation (23505).
func IsUnique(err error) bool { return isCode(err, "23505") }

// IsCheck reports a CHECK/FK violation (23514, 23503).
func IsCheck(err error) bool { return isCode(err, "23514", "23503") }
