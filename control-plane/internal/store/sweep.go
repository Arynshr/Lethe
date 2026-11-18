package store

import (
	"context"
	"time"

	"github.com/google/uuid"
)

// Running is a locked running job selected by a sweep.
type Running struct {
	ID                              uuid.UUID
	Attempt, RetryCount, MaxRetries int
}

func scanRunning(rows interface {
	Next() bool
	Scan(...any) error
	Err() error
	Close()
}, err error) ([]Running, error) {
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Running
	for rows.Next() {
		var r Running
		if err := rows.Scan(&r.ID, &r.Attempt, &r.RetryCount, &r.MaxRetries); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// LockOverrunning row-locks running jobs past their per-attempt max runtime, regardless of heartbeats (SEC-WRK-12).
func LockOverrunning(ctx context.Context, q Q, now time.Time, limit int) ([]Running, error) {
	rows, err := q.Query(ctx, `SELECT id, attempt, retry_count, max_retries FROM jobs
		WHERE status='running' AND started_at IS NOT NULL AND started_at + (max_runtime_ms * interval '1 millisecond') < $1
		ORDER BY id FOR UPDATE SKIP LOCKED LIMIT $2`, now, limit)
	return scanRunning(rows, err)
}

// LockStale row-locks running jobs whose last control-plane receipt is older than cutoff.
func LockStale(ctx context.Context, q Q, cutoff time.Time, limit int) ([]Running, error) {
	rows, err := q.Query(ctx, `SELECT id, attempt, retry_count, max_retries FROM jobs
		WHERE status='running' AND last_receipt_at < $1
		ORDER BY id FOR UPDATE SKIP LOCKED LIMIT $2`, cutoff, limit)
	return scanRunning(rows, err)
}
