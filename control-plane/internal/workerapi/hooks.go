package workerapi

import (
	"context"
	"errors"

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

// validDriftMetrics requires both KS metrics, each a probability-scale value (SEC-WRK-05; NaN/Inf already rejected).
func validDriftMetrics(m map[string]float64) bool {
	if len(m) != 2 {
		return false
	}
	s, ok1 := m["drift_score"]
	p, ok2 := m["drift_p_value"]
	return ok1 && ok2 && s >= 0 && s <= 1 && p >= 0 && p <= 1
}
