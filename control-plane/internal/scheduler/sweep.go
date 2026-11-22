package scheduler

import (
	"context"
	"log/slog"
	"time"

	"github.com/google/uuid"

	"lethe/control-plane/internal/audit"
	"lethe/control-plane/internal/queue"
	"lethe/control-plane/internal/store"
)

const (
	sweepBatch = 100
	// ErrCodeRetriesExhausted and ErrCodeMaxRuntime are stored in jobs.error_code.
	ErrCodeRetriesExhausted = "retries_exhausted"
	ErrCodeMaxRuntime       = "max_runtime_exceeded"
)

// Sweeper reclaims dead work (lethe_implementation.md §7). Time comes only from Now, so tests drive it with a fake clock.
type Sweeper struct {
	DB         *store.DB
	Now        func() time.Time
	StaleAfter time.Duration
	Log        *slog.Logger
	// OnFailed runs in the sweep transaction after a job is failed, so a repair never outlives its dead job.
	OnFailed func(ctx context.Context, q store.Q, job uuid.UUID, code string) error
}

func (s *Sweeper) failed(ctx context.Context, q store.Q, job uuid.UUID, code string) error {
	if s.OnFailed == nil {
		return nil
	}
	return s.OnFailed(ctx, q, job, code)
}

// Once runs one sweep in a single transaction: max-runtime kills first, then stale → retry (resume from
// the stored checkpoint) or failed. Every change is audited in the same transaction (SEC-LOG-05).
func (s *Sweeper) Once(ctx context.Context) error {
	now := s.Now()
	var killed, requeued, exhausted int
	err := s.DB.Tx(ctx, func(q store.Q) error {
		killed, requeued, exhausted = 0, 0, 0
		over, err := store.LockOverrunning(ctx, q, now, sweepBatch)
		if err != nil {
			return err
		}
		for _, j := range over {
			code := ErrCodeMaxRuntime
			if err := store.Transition(ctx, q, j.ID, queue.Running, queue.Failed, nil, store.Patch{ErrorCode: &code}); err != nil {
				return err
			}
			id := j.ID
			if err := audit.Write(ctx, q, audit.Entry{Action: audit.MaxRuntimeKill, ResourceType: "job", ResourceID: &id, Meta: map[string]any{"attempt": j.Attempt}}); err != nil {
				return err
			}
			if err := s.failed(ctx, q, j.ID, code); err != nil {
				return err
			}
			killed++
		}
		stale, err := store.LockStale(ctx, q, now.Add(-s.StaleAfter), sweepBatch)
		if err != nil {
			return err
		}
		for _, j := range stale {
			id := j.ID
			if err := store.Transition(ctx, q, id, queue.Running, queue.Stale, nil, store.Patch{}); err != nil {
				return err
			}
			if err := audit.Write(ctx, q, audit.Entry{Action: audit.JobStale, ResourceType: "job", ResourceID: &id, Meta: map[string]any{"attempt": j.Attempt}}); err != nil {
				return err
			}
			if j.RetryCount < j.MaxRetries {
				if err := store.Transition(ctx, q, id, queue.Stale, queue.Queued, nil, store.Patch{}); err != nil {
					return err
				}
				if err := audit.Write(ctx, q, audit.Entry{Action: audit.JobRetryQueued, ResourceType: "job", ResourceID: &id, Meta: map[string]any{"attempt": j.Attempt}}); err != nil {
					return err
				}
				requeued++
				continue
			}
			code := ErrCodeRetriesExhausted
			if err := store.Transition(ctx, q, id, queue.Stale, queue.Failed, nil, store.Patch{ErrorCode: &code}); err != nil {
				return err
			}
			if err := audit.Write(ctx, q, audit.Entry{Action: audit.JobFail, ResourceType: "job", ResourceID: &id, Meta: map[string]any{"attempt": j.Attempt, "code": code}}); err != nil {
				return err
			}
			if err := s.failed(ctx, q, id, code); err != nil {
				return err
			}
			exhausted++
		}
		return nil
	})
	if err == nil && killed+requeued+exhausted > 0 && s.Log != nil {
		s.Log.Warn("scheduler.swept", "max_runtime_killed", killed, "requeued", requeued, "retries_exhausted", exhausted)
	}
	return err
}

// Run sweeps at boot and then every interval until ctx is cancelled (owned goroutine, SEC-FS-01).
func (s *Sweeper) Run(ctx context.Context, every time.Duration) {
	for {
		if err := s.Once(ctx); err != nil && ctx.Err() == nil && s.Log != nil {
			s.Log.Error("scheduler.sweep_failed", "code", "internal")
		}
		t := time.NewTimer(every)
		select {
		case <-ctx.Done():
			t.Stop()
			return
		case <-t.C:
		}
	}
}
