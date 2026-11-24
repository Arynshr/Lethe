package workerapi

import (
	"context"
	"errors"
	"sort"

	"github.com/google/uuid"

	"lethe/control-plane/internal/store"
)

const maxPlanCount = 10000 // SEC-API-03: deduplicated forget IDs never exceed this

// PlanBody is the decoded, not yet validated /plan request.
type PlanBody struct {
	Attempt                              int
	Path                                 string
	Kinds                                []string
	Unknown, AlreadyForgotten, Forgotten int
}

func (b PlanBody) validate() error {
	if b.Attempt < 1 || !pathName.MatchString(b.Path) {
		return ErrInvalidPayload
	}
	for _, n := range []int{b.Unknown, b.AlreadyForgotten, b.Forgotten} {
		if n < 0 || n > maxPlanCount {
			return ErrInvalidPayload
		}
	}
	k := append([]string(nil), b.Kinds...)
	sort.Strings(k)
	if len(k) != 2 || k[0] != "exclusion_list" || k[1] != "model" {
		return ErrInvalidPayload
	}
	return nil
}

// Plan is the policy gate between a worker's classification of the forget set and any work (lethe.md §3.1). The
// verdict, job end and audit commit together; a denied or infeasible plan answers ErrPlanDenied after commit.
func (s *Service) Plan(ctx context.Context, w store.Worker, job uuid.UUID, in PlanBody) (PlanOut, error) {
	if err := in.validate(); err != nil {
		return PlanOut{}, err
	}
	if s.Repairs == nil {
		return PlanOut{}, ErrUnsupported
	}
	f := store.Fence{Worker: w.ID, Attempt: in.Attempt}
	var out PlanOut
	err := s.DB.Tx(ctx, func(q store.Q) error {
		out = PlanOut{}
		jtype, spec, err := store.LockFencedJob(ctx, q, job, f)
		if err != nil {
			return err
		}
		if jtype != "unlearn" {
			return ErrUnsupported
		}
		out, err = s.Repairs.OnPlan(ctx, q, PlanIn{Fence: f, Job: job, Spec: spec, Path: in.Path,
			Unknown: in.Unknown, AlreadyForgotten: in.AlreadyForgotten, Forgotten: in.Forgotten})
		return err
	})
	if errors.Is(err, store.ErrStale) {
		return PlanOut{}, s.stale(ctx, w, job, f)
	}
	if err != nil {
		return PlanOut{}, err
	}
	if out.Denied {
		s.Log.Warn("plan.denied", "worker_id", w.ID, "job_id", job, "code", out.Code)
		return out, ErrPlanDenied
	}
	return out, nil
}
