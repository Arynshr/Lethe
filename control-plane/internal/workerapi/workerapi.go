// Package workerapi holds the worker-protocol use cases: claim, heartbeat, complete, fail.
// Every job-scoped call is fenced by (job, running, lease owner, attempt) in one predicate (SEC-WRK-04).
package workerapi

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"math"
	"regexp"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/google/uuid"

	"lethe/contracts"
	"lethe/control-plane/internal/audit"
	"lethe/control-plane/internal/queue"
	"lethe/control-plane/internal/scheduler"
	"lethe/control-plane/internal/store"
)

var (
	// ErrStaleAttempt is the uniform 409 for any fence mismatch (true reason is audited only).
	ErrStaleAttempt = errors.New("stale attempt")
	// ErrOutstandingClaim: a worker may hold one running job at a time (SEC-WRK-11).
	ErrOutstandingClaim = errors.New("worker already holds a running job")
	// ErrInvalidPayload is a 400: the body is malformed; no state changes.
	ErrInvalidPayload = errors.New("invalid payload")
	// ErrInvalidResult is a 409: a well-formed result violated the job contract; the job is failed.
	ErrInvalidResult = errors.New("invalid result")
	// ErrUnsupported is returned for an unknown worker API version.
	ErrUnsupported = errors.New("unsupported")
)

const (
	maxArtifacts  = 16
	maxMetrics    = 64
	maxSizeBytes  = 1 << 30
	maxMessageLen = 1024
	apiVersion    = "v1"
)

var (
	metricName = regexp.MustCompile(`^[a-z0-9_.]{1,64}$`)
	pathName   = regexp.MustCompile(`^[a-z_]{1,64}$`)
	hex64      = regexp.MustCompile(`^[0-9a-f]{64}$`)
)

// failSpec looks a worker-reported failure code up in the contract catalogue. An unknown code, or a catalogue that
// cannot be loaded, is rejected: retryability is the server's decision and fails closed (SEC-WRK-05, SEC-FS).
func failSpec(code string) (contracts.FailCodeSpec, bool) {
	enums, err := contracts.Default()
	if err != nil {
		return contracts.FailCodeSpec{}, false
	}
	spec, ok := enums.WorkerFail[code]
	return spec, ok
}

// Service implements the worker use cases.
type Service struct {
	DB    *store.DB
	Sched interface {
		Cancel(context.Context, store.Q, uuid.UUID) (queue.Status, error)
	}
	Agg     *audit.Aggregator
	Log     *slog.Logger
	Poll    time.Duration
	MaxWait time.Duration
	Sleep   func(context.Context, time.Duration) // injected; tests never sleep
	NewID   func() uuid.UUID
	Repairs RepairHooks // nil only in tests that never run repair jobs
	Drift   DriftHooks  // nil only in tests that never run drift jobs
}

// Caps are reported capability hints; they steer routing, never grant access (SEC-WRK-03).
type Caps struct {
	Cuda bool
	GPUs int
	VRAM *int
}

// Claim long-polls (bounded, repeated short transactions) for one eligible job.
func (s *Service) Claim(ctx context.Context, w store.Worker, version string, caps Caps, wait time.Duration) (*store.ClaimedJob, error) {
	if version != apiVersion {
		return nil, ErrUnsupported
	}
	if wait > s.MaxWait {
		wait = s.MaxWait
	}
	if err := store.TouchWorker(ctx, s.DB.Pool(), w.ID, caps.Cuda, caps.GPUs, caps.VRAM); err != nil {
		return nil, err
	}
	busy, err := store.RunningJobOf(ctx, s.DB.Pool(), w.ID)
	if err != nil {
		return nil, err
	}
	if busy {
		return nil, ErrOutstandingClaim
	}
	deadline := time.Now().Add(wait)
	for {
		var job *store.ClaimedJob
		err := s.DB.Tx(ctx, func(q store.Q) error {
			var e error
			job, e = store.ClaimNext(ctx, q, w.ID, w.Backend, caps.Cuda && caps.GPUs > 0)
			return e
		})
		if err != nil {
			return nil, err
		}
		if job != nil {
			s.Log.Info("job.claimed", "worker_id", w.ID, "job_id", job.ID, "attempt", job.Attempt)
			return job, nil
		}
		if !time.Now().Before(deadline) || ctx.Err() != nil {
			return nil, nil
		}
		s.Sleep(ctx, s.Poll)
	}
}

func (s *Service) stale(ctx context.Context, w store.Worker, job uuid.UUID, f store.Fence) error {
	reason := store.StaleReason(ctx, s.DB.Pool(), job, f)
	if ok, _ := s.Agg.Admit(audit.StaleAttempt, w.ID.String()); ok {
		_ = s.DB.Tx(ctx, func(q store.Q) error {
			return audit.Write(ctx, q, audit.Entry{Action: audit.StaleAttempt, ResourceType: "job", ResourceID: &job,
				Meta: map[string]any{"reason": reason, "attempt": f.Attempt}})
		})
	}
	s.Log.Warn("job.stale", "worker_id", w.ID, "job_id", job, "attempt", f.Attempt)
	return ErrStaleAttempt
}

// Heartbeat refreshes control-plane receipt time; staleness never uses the worker clock (SEC-WRK-12).
func (s *Service) Heartbeat(ctx context.Context, w store.Worker, job uuid.UUID, attempt int) error {
	f := store.Fence{Worker: w.ID, Attempt: attempt}
	err := store.Heartbeat(ctx, s.DB.Pool(), job, f)
	if errors.Is(err, store.ErrStale) {
		return s.stale(ctx, w, job, f)
	}
	return err
}

// ArtifactIn is a worker-reported artifact bound to a server-allocated slot.
type ArtifactIn struct {
	SlotID    uuid.UUID
	Checksum  string
	SizeBytes int64
}

// CompleteInput is the validated result body.
type CompleteInput struct {
	Attempt    int
	Artifacts  []ArtifactIn
	Metrics    map[string]float64
	PathTaken  string
	Checkpoint *struct{ Key, Checksum string }
	// ExclusionVerified is the worker's typed assertion that the new exclusion list is a superset of the parent's.
	ExclusionVerified bool
}

// Validate checks shape, caps and finiteness (SEC-WRK-05). It touches no state.
func (in CompleteInput) Validate(jobID uuid.UUID) error {
	if in.Attempt < 1 || len(in.Artifacts) > maxArtifacts || len(in.Metrics) > maxMetrics || !pathName.MatchString(in.PathTaken) {
		return ErrInvalidPayload
	}
	for _, a := range in.Artifacts {
		if a.SlotID == uuid.Nil || !hex64.MatchString(a.Checksum) || a.SizeBytes < 0 || a.SizeBytes > maxSizeBytes {
			return ErrInvalidPayload
		}
	}
	for n, v := range in.Metrics {
		if !metricName.MatchString(n) || math.IsNaN(v) || math.IsInf(v, 0) || v < -1e30 || v > 1e30 {
			return ErrInvalidPayload
		}
	}
	if in.Checkpoint != nil {
		if !hex64.MatchString(in.Checkpoint.Checksum) {
			return ErrInvalidPayload
		}
		if _, err := store.ValidateKey(in.Checkpoint.Key, "checkpoints/"+jobID.String()); err != nil {
			return ErrInvalidPayload
		}
	}
	return nil
}

// Complete records a result. Identifiers and keys come from the job's own spec, never the worker.
func (s *Service) Complete(ctx context.Context, w store.Worker, job uuid.UUID, in CompleteInput) error {
	if err := in.Validate(job); err != nil {
		return err
	}
	f := store.Fence{Worker: w.ID, Attempt: in.Attempt}
	invalid := ""
	err := s.DB.Tx(ctx, func(q store.Q) error {
		invalid = ""
		jtype, raw, err := store.LockFencedJob(ctx, q, job, f)
		if err != nil {
			return err
		}
		var spec queue.Spec
		if err := json.Unmarshal(raw, &spec); err != nil {
			invalid = "bad_spec"
		} else {
			invalid = checkSlots(jtype, spec, in)
		}
		if invalid == "" && jtype == "drift_check" {
			if s.Drift == nil {
				invalid = "no_drift_hooks"
			} else if !validDriftMetrics(in.Metrics) {
				invalid = "bad_metrics"
			}
		}
		repairJob := jtype == "unlearn" || jtype == "evaluate"
		if invalid == "" && repairJob {
			if s.Repairs == nil {
				invalid = "no_repair_hooks"
			} else if reason, err := s.Repairs.OnValidate(ctx, q, completedOf(job, jtype, raw, spec, in)); err != nil {
				return err
			} else {
				invalid = reason
			}
		}
		actor := audit.Entry{ResourceType: "job", ResourceID: &job}
		if invalid != "" {
			code, msg := "invalid_result", "result violated the job contract"
			if err := store.Transition(ctx, q, job, queue.Running, queue.Failed, &f, store.Patch{ErrorCode: &code, ErrorMsg: &msg}); err != nil {
				return err
			}
			actor.Action, actor.Meta = audit.InvalidResult, map[string]any{"attempt": f.Attempt, "reason": invalid}
			if err := audit.Write(ctx, q, actor); err != nil {
				return err
			}
			if s.Repairs != nil && repairJob { // a repair never outlives its failed job
				return s.Repairs.OnJobEnded(ctx, q, job, "invalid_result")
			}
			return nil
		}
		res, _ := json.Marshal(map[string]any{"path_taken": in.PathTaken, "artifact_count": len(in.Artifacts)})
		if err := store.Transition(ctx, q, job, queue.Running, queue.Succeeded, &f, store.Patch{Result: res}); err != nil {
			return err
		}
		keys := map[uuid.UUID]queue.Slot{}
		for _, sl := range spec.Slots {
			keys[sl.SlotID] = sl
		}
		for _, a := range in.Artifacts {
			sl := keys[a.SlotID]
			if err := store.InsertArtifact(ctx, q, job, sl.Kind, sl.Key, a.Checksum, a.SizeBytes); err != nil {
				return err
			}
			if jtype == "train" && sl.Kind == "model" {
				if err := store.InsertReadyModelVersion(ctx, q, s.NewID(), spec.ModelID, spec.DatasetVersionID, sl.Key, a.Checksum, in.PathTaken); err != nil {
					return err
				}
			}
		}
		for n, v := range in.Metrics {
			if err := store.InsertMetric(ctx, q, job, n, v); err != nil {
				return err
			}
		}
		if jtype == "drift_check" {
			if err := s.Drift.OnDriftChecked(ctx, q, completedOf(job, jtype, raw, spec, in)); err != nil {
				return err
			}
		}
		if repairJob {
			if err := s.Repairs.OnCompleted(ctx, q, completedOf(job, jtype, raw, spec, in)); err != nil {
				return err
			}
		}
		actor.Action, actor.Meta = audit.JobComplete, map[string]any{"attempt": f.Attempt, "artifacts": len(in.Artifacts)}
		return audit.Write(ctx, q, actor)
	})
	if errors.Is(err, store.ErrStale) {
		return s.stale(ctx, w, job, f)
	}
	if err != nil {
		return err
	}
	if invalid != "" {
		s.Log.Warn("job.failed", "job_id", job, "code", "invalid_result")
		return ErrInvalidResult
	}
	s.Log.Info("job.completed", "worker_id", w.ID, "job_id", job, "attempt", in.Attempt)
	return nil
}

// completedOf binds each reported artifact to its server-allocated slot (kind + key); the worker only supplies checksums.
func completedOf(job uuid.UUID, jtype string, raw []byte, spec queue.Spec, in CompleteInput) Completed {
	bySlot := map[uuid.UUID]queue.Slot{}
	for _, sl := range spec.Slots {
		bySlot[sl.SlotID] = sl
	}
	arts := map[string]ArtifactOut{}
	for _, a := range in.Artifacts {
		sl := bySlot[a.SlotID]
		arts[sl.Kind] = ArtifactOut{Key: sl.Key, Checksum: a.Checksum, SizeBytes: a.SizeBytes}
	}
	return Completed{Job: job, Type: jtype, Spec: raw, Path: in.PathTaken, ExclusionVerified: in.ExclusionVerified, Artifacts: arts, Metrics: in.Metrics}
}

// checkSlots requires exactly the allocated slots, once each, with kinds allowed for the job type.
func checkSlots(jtype string, spec queue.Spec, in CompleteInput) string {
	allowed := map[string]bool{}
	for _, k := range queue.AllowedKinds[jtype] {
		allowed[k] = true
	}
	want := map[uuid.UUID]queue.Slot{}
	for _, sl := range spec.Slots {
		if !allowed[sl.Kind] {
			return "kind_not_allowed"
		}
		want[sl.SlotID] = sl
	}
	seen := map[uuid.UUID]bool{}
	for _, a := range in.Artifacts {
		if _, ok := want[a.SlotID]; !ok || seen[a.SlotID] {
			return "unknown_or_duplicate_slot"
		}
		seen[a.SlotID] = true
	}
	if len(seen) != len(want) {
		return "missing_slot"
	}
	return ""
}

// Sanitize strips control characters and caps length so worker text is safe to store (SEC-WRK-14).
func Sanitize(s string) string {
	out := make([]rune, 0, len(s))
	for _, r := range s {
		if r == utf8.RuneError || unicode.IsControl(r) {
			continue
		}
		out = append(out, r)
	}
	b := []byte(string(out))
	if len(b) > maxMessageLen {
		b = b[:maxMessageLen]
		for len(b) > 0 && !utf8.Valid(b) {
			b = b[:len(b)-1]
		}
	}
	return string(b)
}

// Fail ends the worker's attempt. The server decides retryability from the contract catalogue, never the worker:
// a retryable code (a transient runtime error) re-queues the job through the same reclaim path as a dead worker, so
// the checkpoint is kept and the retry budget is shared; a non-retryable code, or an exhausted budget, is terminal and
// ends the repair in the same transaction.
func (s *Service) Fail(ctx context.Context, w store.Worker, job uuid.UUID, attempt int, code, msg string) error {
	spec, ok := failSpec(code)
	if attempt < 1 || !ok {
		return ErrInvalidPayload
	}
	f := store.Fence{Worker: w.ID, Attempt: attempt}
	m := Sanitize(msg)
	requeued := false
	err := s.DB.Tx(ctx, func(q store.Q) error {
		requeued = false
		var onFailed scheduler.OnFailed
		if s.Repairs != nil {
			onFailed = s.Repairs.OnJobEnded
		}
		patch := store.Patch{ErrorCode: &code, ErrorMsg: &m}
		if spec.Retryable {
			var err error
			requeued, err = scheduler.Reclaim(ctx, q, job, &f, code, patch, onFailed)
			return err
		}
		if err := store.Transition(ctx, q, job, queue.Running, queue.Failed, &f, patch); err != nil {
			return err
		}
		if err := audit.Write(ctx, q, audit.Entry{Action: audit.JobFail, ResourceType: "job", ResourceID: &job,
			Meta: map[string]any{"attempt": attempt, "code": code}}); err != nil {
			return err
		}
		if onFailed != nil {
			return onFailed(ctx, q, job, code)
		}
		return nil
	})
	if errors.Is(err, store.ErrStale) {
		return s.stale(ctx, w, job, f)
	}
	if err != nil {
		return err
	}
	if requeued {
		s.Log.Warn("job.retry_queued", "worker_id", w.ID, "job_id", job, "attempt", attempt, "code", code)
		return nil
	}
	s.Log.Info("job.failed", "worker_id", w.ID, "job_id", job, "attempt", attempt, "code", code)
	return nil
}
