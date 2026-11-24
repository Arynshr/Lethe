// Package scheduler submits jobs (admission, dedup, hardware routing). Dispatch itself is the
// worker's pull-claim (lethe.md §3.1); nothing here launches processes (SEC-RUN-04).
package scheduler

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"

	"lethe/control-plane/internal/queue"
	"lethe/control-plane/internal/store"
)

var (
	// ErrAdmission maps to 429: queued+running reached the backend limit (SEC-FS-02).
	ErrAdmission = errors.New("admission limit reached")
	// ErrHardwareUnavailable maps to 422 naming the missing capability (lethe.md §9.6).
	ErrHardwareUnavailable = errors.New("no eligible worker for required hardware")
	// ErrUnsupportedType rejects unknown job types.
	ErrUnsupportedType = errors.New("unsupported job type")
)

// JobRequest is the validated submission; Spec was built from DB rows by the caller.
type JobRequest struct {
	ID, CreatedBy uuid.UUID
	DedupKey      string
	Type          string
	Backend       string
	Hardware      string
	Spec          []byte
	SpecVersion   string
	// SkipAdmission is for chained continuations (evaluation) of an already-admitted repair: the request was
	// counted when it was accepted, so the follow-up must not be refused (and strand the repair) at the limit.
	SkipAdmission bool
}

// Backend is the consumer-side interface of lethe_implementation.md §3. Methods take the caller's
// transaction so job insert, experiment link and audit commit together.
type Backend interface {
	Submit(ctx context.Context, q store.Q, r JobRequest) (id uuid.UUID, existing bool, err error)
	Cancel(ctx context.Context, q store.Q, id uuid.UUID) (from queue.Status, err error)
	GPUWorkers(ctx context.Context, q store.Q, backend string) (int, error)
}

// Pull is the only implementation: a backend is a label on worker records.
type Pull struct {
	Limit      int
	MaxRuntime map[string]int
	SeenWithin time.Duration
}

var _ Backend = (*Pull)(nil)

// Submit applies dedup, hardware routing and admission, then inserts a queued job.
func (p *Pull) Submit(ctx context.Context, q store.Q, r JobRequest) (uuid.UUID, bool, error) {
	mr, ok := p.MaxRuntime[r.Type]
	if !ok {
		return uuid.Nil, false, ErrUnsupportedType
	}
	if r.Hardware == "gpu" {
		n, err := p.GPUWorkers(ctx, q, r.Backend)
		if err != nil {
			return uuid.Nil, false, err
		}
		if n == 0 {
			return uuid.Nil, false, ErrHardwareUnavailable
		}
	}
	var existing uuid.UUID
	if err := q.QueryRow(ctx, `SELECT id FROM jobs WHERE dedup_key=$1`, r.DedupKey).Scan(&existing); err == nil {
		return existing, true, nil
	}
	if !r.SkipAdmission {
		if err := store.LockAdmission(ctx, q, r.Backend); err != nil {
			return uuid.Nil, false, err
		}
		n, err := store.CountActive(ctx, q, r.Backend)
		if err != nil {
			return uuid.Nil, false, err
		}
		if n >= p.Limit {
			return uuid.Nil, false, ErrAdmission
		}
	}
	return store.InsertJobDedup(ctx, q, store.NewJob{ID: r.ID, CreatedBy: r.CreatedBy, DedupKey: r.DedupKey, Type: r.Type,
		BackendType: r.Backend, Hardware: r.Hardware, MaxRuntimeMs: mr, Spec: r.Spec, SpecVersion: r.SpecVersion})
}

// Cancel moves a queued or running job to cancelled; the worker learns via 409 on its next call.
func (p *Pull) Cancel(ctx context.Context, q store.Q, id uuid.UUID) (queue.Status, error) {
	from, err := store.LockJobStatus(ctx, q, id)
	if err != nil {
		return "", err
	}
	if from != queue.Queued && from != queue.Running {
		return from, store.ErrConflict
	}
	return from, store.Transition(ctx, q, id, from, queue.Cancelled, nil, store.Patch{})
}

// GPUWorkers counts eligible GPU workers for 422 routing.
func (p *Pull) GPUWorkers(ctx context.Context, q store.Q, backend string) (int, error) {
	return store.EligibleGPUWorkers(ctx, q, backend, p.SeenWithin)
}
