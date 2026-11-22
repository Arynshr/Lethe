package repair

import (
	"context"

	"github.com/google/uuid"

	"lethe/control-plane/internal/policy"
	"lethe/control-plane/internal/registry"
	"lethe/control-plane/internal/store"
)

// View is a repair with its evaluation evidence for the approver.
type View struct {
	Repair     store.Repair
	Metrics    map[string]float64
	Advisories []policy.Advisory
}

// Get returns one repair. `reason` is operator/admin-visible only (SEC-API-06).
func (s *Service) Get(ctx context.Context, a registry.Actor, id uuid.UUID) (View, error) {
	r, err := store.GetRepair(ctx, s.DB.Pool(), id)
	if err != nil {
		return View{}, err
	}
	m, err := store.RepairMetrics(ctx, s.DB.Pool(), id)
	if err != nil {
		return View{}, err
	}
	if !a.AtLeast("operator") {
		r.Reason = nil
	}
	return View{Repair: r, Metrics: m, Advisories: policy.Advise(m, s.Thresholds)}, nil
}

// List pages repairs newest first (reason redacted for viewers).
func (s *Service) List(ctx context.Context, a registry.Actor, after *store.Cursor, limit int) ([]store.Repair, error) {
	rs, err := store.ListRepairs(ctx, s.DB.Pool(), after, limit)
	if err != nil {
		return nil, err
	}
	if !a.AtLeast("operator") {
		for i := range rs {
			rs[i].Reason = nil
		}
	}
	return rs, nil
}
