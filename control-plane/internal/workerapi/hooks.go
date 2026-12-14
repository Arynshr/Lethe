package workerapi

import (
	"context"
	"errors"
	"math"

	"github.com/google/uuid"

	"lethe/control-plane/internal/queue"
	"lethe/control-plane/internal/store"
)

// ErrPlanDenied is the 409 plan_denied answer: the job ends and the worker abandons it (audited server-side).
var ErrPlanDenied = errors.New("plan denied")

// PlanIn is a validated /plan request plus the fenced job's stored spec. Counts only, never sample IDs (SEC-DATA-10).
type PlanIn struct {
	Fence                                store.Fence
	Job                                  uuid.UUID
	Spec                                 []byte
	Path                                 string
	Unknown, AlreadyForgotten, Forgotten int
}

// PlanOut is the policy verdict; Denied covers infeasible and denied plans (the job was already ended in the same tx).
type PlanOut struct {
	Slots  []queue.Slot
	Denied bool
	Code   string
}

// ArtifactOut is a worker-reported artifact bound to its server-allocated slot.
type ArtifactOut struct {
	Key, Checksum string
	SizeBytes     int64
}

// Completed is a validated result for a repair-driven job (unlearn, evaluate).
type Completed struct {
	Job               uuid.UUID
	Type              string
	Spec              []byte
	Path              string
	ExclusionVerified bool
	Artifacts         map[string]ArtifactOut // by slot kind
	Metrics           map[string]float64
}

// RepairHooks is the consumer-side interface the repair use cases implement. All methods run inside the caller's
// transaction so job state, repair state and audit commit together (SEC-LOG-05).
type RepairHooks interface {
	OnPlan(ctx context.Context, q store.Q, in PlanIn) (PlanOut, error)
	// OnValidate runs before the job is marked succeeded; a non-empty reason fails the job as invalid_result.
	OnValidate(ctx context.Context, q store.Q, c Completed) (reason string, err error)
	OnCompleted(ctx context.Context, q store.Q, c Completed) error
	OnJobEnded(ctx context.Context, q store.Q, job uuid.UUID, code string) error
}

// DriftHooks records a completed drift_check (event + optional system repair) inside the completion transaction.
type DriftHooks interface {
	OnDriftChecked(ctx context.Context, q store.Q, c Completed) error
}

// within is a positive range check, so NaN fails it (a negated `x < lo || x > hi` would let NaN through).
func within(x, lo, hi float64) bool { return x >= lo && x <= hi }

// validDriftMetrics accepts exactly three closed shapes (SEC-WRK-05; NaN/Inf are rejected here too, defence in
// depth): the two KS metrics, or those plus a labelled batch size and current-model accuracy, or additionally the
// rollback comparison with its interval. Anything else, including a partial group, is refused whole.
func validDriftMetrics(m map[string]float64) bool {
	s, ok1 := m["drift_score"]
	p, ok2 := m["drift_p_value"]
	if !ok1 || !ok2 || !within(s, 0, 1) || !within(p, 0, 1) {
		return false
	}
	switch len(m) {
	case 2:
		return true
	case 4, 8:
		n, okN := m["batch.n"]
		cur, okC := m["batch.current.accuracy"]
		if !okN || !okC || !within(n, 0, 1_000_000) || n != math.Trunc(n) || !within(cur, 0, 1) {
			return false
		}
		if len(m) == 4 {
			return true
		}
		rb, ok1 := m["batch.rollback.accuracy"]
		d, ok2 := m["batch.delta.accuracy"]
		lo, ok3 := m["batch.delta.accuracy.ci_low"]
		hi, ok4 := m["batch.delta.accuracy.ci_high"]
		return ok1 && ok2 && ok3 && ok4 && within(rb, 0, 1) && within(d, -1, 1) && within(lo, -1, 1) && within(hi, -1, 1) && lo <= hi
	}
	return false
}
