package repair

import (
	"context"
	"encoding/hex"
	"errors"

	"github.com/google/uuid"

	"lethe/control-plane/internal/audit"
	"lethe/control-plane/internal/policy"
	"lethe/control-plane/internal/registry"
	"lethe/control-plane/internal/store"
)

func (s *Service) audit(ctx context.Context, q store.Q, a registry.Actor, action string, id uuid.UUID, meta map[string]any) error {
	return audit.Write(ctx, q, audit.Entry{Action: action, Actor: &a.ID, ResourceType: "repair", ResourceID: &id, Meta: meta})
}

// Approve is the approval gate: one transaction, locks in the order repair → model → dataset, every policy rule
// re-validated from DB facts, then a conditional status UPDATE (the loser of a race gets 409). Separation of duties is
// checked here AND by the no_self_approval CHECK constraint (SEC-AUTHZ-04/08/09).
func (s *Service) Approve(ctx context.Context, a registry.Actor, id uuid.UUID) error {
	if !a.AtLeast("admin") {
		return registry.ErrForbidden
	}
	if err := s.materializeCandidate(ctx, a, id); err != nil {
		return err
	}
	return s.DB.Tx(ctx, func(q store.Q) error {
		r, err := store.LockRepair(ctx, q, id)
		if err != nil {
			return err
		}
		cur, err := store.LockModelCurrent(ctx, q, r.TargetModelID)
		if err != nil {
			return err
		}
		in := policy.ApprovalInput{Status: r.Status, Type: r.Type, Required: r.RequiredGuarantee, Guarantee: r.Guarantee,
			Requester: r.RequestedBy, Approver: a.ID, CurrentVersion: cur, BaseVersion: &r.BaseModelVersionID,
			HasCandidate: r.CandidateModelID != nil && r.CandidateDatasetID != nil}
		var dsv store.DatasetVersionFull
		if r.BaseDatasetVersionID != nil {
			if dsv, err = store.GetDatasetVersionFull(ctx, q, *r.BaseDatasetVersionID); err != nil {
				return err
			}
			head, err := store.LockDatasetHead(ctx, q, dsv.DatasetID)
			if err != nil {
				return err
			}
			if r.Type == "forget" && (head == nil || *head != dsv.ID) {
				return policy.ErrBaseMoved
			}
		}
		if (r.Type == "rollback" || r.Type == "drift") && r.RollbackTo != nil {
			t, err := store.GetModelVersionFull(ctx, q, *r.RollbackTo)
			if err != nil {
				return err
			}
			hs, err := store.HeadForgetSeq(ctx, q, dsv.DatasetID)
			if err != nil {
				return err
			}
			in.TargetSeq, in.HeadSeq = &t.AppliedForgetSeq, hs
		}
		if err := policy.CheckApproval(in); err != nil {
			return err
		}
		if err := store.TransitionRepair(ctx, q, id, policy.StPendingApproval, policy.StCompleted, store.RepairPatch{ApprovedBy: &a.ID}); err != nil {
			return err
		}
		var snapshotSum []byte
		switch r.Type {
		case "forget":
			if err := store.PromoteDatasetCandidate(ctx, q, dsv.DatasetID, *r.CandidateDatasetID); err != nil {
				return err
			}
			if err := store.PromoteModelVersion(ctx, q, r.TargetModelID, *r.CandidateModelID, "pending_approval"); err != nil {
				return err
			}
			if snapshotSum, err = s.recordSnapshot(ctx, q, id); err != nil {
				return err
			}
		case "rollback", "drift":
			if err := store.PromoteModelVersion(ctx, q, r.TargetModelID, *r.RollbackTo, "superseded"); err != nil {
				return err
			}
		}
		if err := s.audit(ctx, q, a, audit.RepairApprove, id, map[string]any{"type": r.Type}); err != nil {
			return err
		}
		if r.Type == "rollback" || r.Type == "drift" {
			return s.audit(ctx, q, a, audit.RollbackApplied, id, nil)
		}
		return s.audit(ctx, q, a, audit.ForgetApplied, id, map[string]any{"guarantee": *r.Guarantee, "path_taken": deref(r.PathTaken),
			"forgotten": derefInt(r.Forgotten), "unknown": derefInt(r.Unknown), "already_forgotten": derefInt(r.AlreadyForgotten),
			"evidence_sha256": hex.EncodeToString(snapshotSum)})
	})
}

// materializeCandidate creates the candidate dataset version's object (a derived version needs its own unique key for
// the same data) immediately before approval, outside the approval transaction: in hosted mode the copy is an
// object-store call, which must never run inside a DB transaction (SEC-DB-04). It only runs when the approval could
// succeed (forget, pending approval, a different approver, base unmoved) so refused approvals leave nothing behind; the
// locked transaction below remains the only authority and re-validates everything. The key is deterministic per repair
// and the copy idempotent, so repeated attempts reuse one object.
func (s *Service) materializeCandidate(ctx context.Context, a registry.Actor, id uuid.UUID) error {
	pool := s.DB.Pool()
	r, err := store.GetRepair(ctx, pool, id)
	if err != nil {
		return err
	}
	if r.Type != "forget" || r.Status != policy.StPendingApproval || r.RequestedBy == a.ID ||
		r.CandidateDatasetID == nil || r.BaseDatasetVersionID == nil {
		return nil
	}
	cur, err := store.ModelCurrentVersion(ctx, pool, r.TargetModelID)
	if err != nil {
		return err
	}
	base, err := store.GetDatasetVersionFull(ctx, pool, *r.BaseDatasetVersionID)
	if err != nil {
		return err
	}
	head, err := store.DatasetHeadID(ctx, pool, base.DatasetID)
	if err != nil {
		return err
	}
	if cur == nil || *cur != r.BaseModelVersionID || head == nil || *head != base.ID {
		return nil // base moved: the transaction answers 409 base_moved; no object is created for a doomed approval
	}
	cand, err := store.GetDatasetVersionFull(ctx, pool, *r.CandidateDatasetID)
	if err != nil {
		return err
	}
	if s.FS == nil {
		return errors.New("candidate object backend unavailable") // fail closed
	}
	return s.FS.Alias(base.Key, cand.Key, []string{"datasets"})
}

// Reject discards the candidates; the decision is final (admin).
func (s *Service) Reject(ctx context.Context, a registry.Actor, id uuid.UUID) error {
	if !a.AtLeast("admin") {
		return registry.ErrForbidden
	}
	return s.DB.Tx(ctx, func(q store.Q) error {
		r, err := store.LockRepair(ctx, q, id)
		if err != nil {
			return err
		}
		// Only pending_approval may be rejected; the lifecycle table refuses every other source state (409).
		if err := store.TransitionRepair(ctx, q, id, r.Status, policy.StRejected, store.RepairPatch{}); err != nil {
			return err
		}
		if err := store.DiscardCandidates(ctx, q, r); err != nil {
			return err
		}
		return s.audit(ctx, q, a, audit.RepairReject, id, nil)
	})
}

// Cancel stops a live repair and its active jobs, then discards candidates (operator).
func (s *Service) Cancel(ctx context.Context, a registry.Actor, id uuid.UUID) error {
	if !a.AtLeast("operator") {
		return registry.ErrForbidden
	}
	return s.DB.Tx(ctx, func(q store.Q) error {
		r, err := store.LockRepair(ctx, q, id)
		if err != nil {
			return err
		}
		if !policy.ActiveRepair(r.Status) {
			return store.ErrConflict
		}
		jobs, err := store.ActiveJobsOfRepair(ctx, q, id)
		if err != nil {
			return err
		}
		for _, j := range jobs {
			if _, err := s.Sched.Cancel(ctx, q, j); err != nil {
				return err
			}
		}
		if err := store.TransitionRepair(ctx, q, id, r.Status, policy.StCancelled, store.RepairPatch{}); err != nil {
			return err
		}
		if err := store.DiscardCandidates(ctx, q, r); err != nil {
			return err
		}
		return s.audit(ctx, q, a, audit.RepairCancel, id, map[string]any{"from": r.Status})
	})
}

func deref(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

func derefInt(p *int) int {
	if p == nil {
		return 0
	}
	return *p
}
