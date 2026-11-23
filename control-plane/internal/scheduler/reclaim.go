package scheduler

import (
	"context"

	"github.com/google/uuid"

	"lethe/control-plane/internal/audit"
	"lethe/control-plane/internal/queue"
	"lethe/control-plane/internal/store"
)

// OnFailed runs in the caller's transaction once a job is terminally failed, so a repair never outlives its job.
type OnFailed func(ctx context.Context, q store.Q, job uuid.UUID, code string) error

// Reclaim takes a running job out of `running` the one way the state machine allows: running→stale, then stale→queued
// (retry; the stored checkpoint is kept so the next attempt resumes) while retries remain, else stale→failed with
// `exhausted`. It is shared by the sweep (dead worker, fence nil) and by /fail for retryable codes (fence = the
// caller's lease), so both paths spend the same retry budget and write the same audit trail (SEC-LOG-05).
// `cause` is the worker-reported failure code, empty for a sweep. Returns whether the job was re-queued.
func Reclaim(ctx context.Context, q store.Q, job uuid.UUID, fence *store.Fence, cause string, exhausted store.Patch, onFailed OnFailed) (bool, error) {
	if exhausted.ErrorCode == nil {
		return false, store.ErrConflict // a terminal failure must carry a code
	}
	if err := store.Transition(ctx, q, job, queue.Running, queue.Stale, fence, store.Patch{}); err != nil {
		return false, err
	}
	st, err := store.RetryState(ctx, q, job)
	if err != nil {
		return false, err
	}
	meta := map[string]any{"attempt": st.Attempt}
	if cause != "" {
		meta["code"] = cause
	}
	if err := audit.Write(ctx, q, audit.Entry{Action: audit.JobStale, ResourceType: "job", ResourceID: &job, Meta: meta}); err != nil {
		return false, err
	}
	if st.RetryCount < st.MaxRetries {
		if err := store.Transition(ctx, q, job, queue.Stale, queue.Queued, nil, store.Patch{}); err != nil {
			return false, err
		}
		return true, audit.Write(ctx, q, audit.Entry{Action: audit.JobRetryQueued, ResourceType: "job", ResourceID: &job, Meta: map[string]any{"attempt": st.Attempt}})
	}
	if err := store.Transition(ctx, q, job, queue.Stale, queue.Failed, nil, exhausted); err != nil {
		return false, err
	}
	if err := audit.Write(ctx, q, audit.Entry{Action: audit.JobFail, ResourceType: "job", ResourceID: &job, Meta: map[string]any{"attempt": st.Attempt, "code": *exhausted.ErrorCode}}); err != nil {
		return false, err
	}
	if onFailed != nil {
		return false, onFailed(ctx, q, job, *exhausted.ErrorCode)
	}
	return false, nil
}
