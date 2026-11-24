package repair

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"

	"github.com/google/uuid"

	"lethe/control-plane/internal/audit"
	"lethe/control-plane/internal/jobspec"
	"lethe/control-plane/internal/policy"
	"lethe/control-plane/internal/queue"
	"lethe/control-plane/internal/registry"
	"lethe/control-plane/internal/scheduler"
	"lethe/control-plane/internal/store"
)

// Service implements the repair use cases and the workerapi.RepairHooks.
type Service struct {
	DB         *store.DB
	FS         *store.FS
	Sched      scheduler.Backend
	Thresholds policy.Thresholds
	NewID      func() uuid.UUID

	MaxDriftBytes int64 // drift batch upload cap
	MinUpRate     int64 // slow-upload floor (bytes/s), SEC-API-04
}

// ForgetInput is the validated create request. Actor identity comes from the principal, never the body (SEC-AUTHZ-03).
type ForgetInput struct {
	ProjectID, ModelID uuid.UUID
	IDs                []string
	Required, Reason   string
	Backend            string
}

// RollbackInput is the validated rollback request.
type RollbackInput struct {
	ProjectID, ModelID, TargetVersionID uuid.UUID
	Reason                              string
}

// CreateResult is the 202/201 body.
type CreateResult struct {
	ID       uuid.UUID
	Status   string
	JobID    *uuid.UUID
	Replayed bool
}

// maxResubmits bounds the chain of ended repairs a dedup key may be re-derived through.
const maxResubmits = 8

type resolved struct {
	Base store.ModelVersionFull
	DS   store.DatasetVersionFull
}

func sum(parts ...string) string {
	h := sha256.New()
	for _, p := range parts {
		h.Write([]byte(p))
		h.Write([]byte{0})
	}
	return hex.EncodeToString(h.Sum(nil))
}

// resolve is the target resolver: the model's current version, the dataset version it was trained on (must be head),
// and a consistency check between forget sequences. Anything missing fails closed. The model row is locked.
func resolve(ctx context.Context, q store.Q, project, model uuid.UUID) (resolved, error) {
	mb, err := store.LockModelBase(ctx, q, model, project)
	if err != nil {
		return resolved{}, err
	}
	if mb.CurrentVersionID == nil || mb.TrainedOnDatasetVersionID == nil {
		return resolved{}, store.ErrConflict // nothing promoted yet, or no lineage
	}
	if mb.AppliedForgetSeq == nil {
		return resolved{}, policy.ErrIndeterminate
	}
	ds, err := store.GetDatasetVersionFull(ctx, q, *mb.TrainedOnDatasetVersionID)
	if err != nil {
		return resolved{}, err
	}
	if ds.Status != "head" {
		return resolved{}, store.ErrConflict // SEC-DATA-05: repairs derive only from head versions
	}
	if ds.ForgetSeq != *mb.AppliedForgetSeq {
		return resolved{}, policy.ErrIndeterminate
	}
	head, err := store.LockDatasetHead(ctx, q, ds.DatasetID)
	if err != nil {
		return resolved{}, err
	}
	if head == nil || *head != ds.ID {
		return resolved{}, store.ErrConflict
	}
	base, err := store.GetModelVersionFull(ctx, q, *mb.CurrentVersionID)
	if err != nil {
		return resolved{}, err
	}
	if base.Key == nil || base.Checksum == nil {
		return resolved{}, policy.ErrIndeterminate
	}
	return resolved{Base: base, DS: ds}, nil
}

func (s *Service) indeterminate(ctx context.Context, a registry.Actor, err error) {
	if !errors.Is(err, policy.ErrIndeterminate) {
		return
	}
	id := a.ID
	_ = s.DB.Tx(ctx, func(q store.Q) error { // best effort, own transaction: the failed request rolled back
		return audit.Write(ctx, q, audit.Entry{Action: audit.PolicyIndeterminate, Actor: &a.ID, ResourceType: "repair", ResourceID: &id,
			Meta: map[string]any{"reason": "create"}})
	})
}

func (s *Service) replay(ctx context.Context, q store.Q, a registry.Actor, key string, hash []byte) (*CreateResult, error) {
	if key == "" {
		return nil, nil
	}
	it, err := store.IdemGet(ctx, q, a.ID, key)
	if err != nil || it == nil {
		return nil, err
	}
	if !bytes.Equal(it.BodyHash, hash) {
		return nil, registry.ErrIdemMismatch
	}
	r, err := store.GetRepair(ctx, q, it.Resource)
	if err != nil {
		return nil, err
	}
	return &CreateResult{ID: r.ID, Status: r.Status, Replayed: true}, nil
}

func candidates(in []store.StrategyInfo) []policy.Candidate {
	out := make([]policy.Candidate, 0, len(in))
	for _, si := range in {
		out = append(out, policy.Candidate{ID: si.ID, Name: si.Name, Version: si.Version, Exact: si.Exact})
	}
	return out
}

// CreateForget accepts a forget request: IDs stream into an id_list artifact (never a column, log or audit row), the
// strategy is selected by policy, and an unlearn job spec is built from DB rows and validated against the strategy's
// JSON Schema before any worker can claim it (SEC-WRK-08). The control plane never reads dataset rows.
func (s *Service) CreateForget(ctx context.Context, a registry.Actor, in ForgetInput, idemKey string, bodyHash []byte) (CreateResult, error) {
	if !a.AtLeast("operator") {
		return CreateResult{}, registry.ErrForbidden
	}
	req, backend := in.Required, in.Backend
	if req == "" {
		req = policy.RequireAny
	}
	if backend == "" {
		backend = "local"
	}
	if (req != policy.RequireAny && req != policy.RequireExact) || (backend != "local" && backend != "remote") || len(in.Reason) > 1024 {
		return CreateResult{}, registry.ErrValidation
	}
	ids, err := NormalizeIDs(in.IDs)
	if err != nil {
		return CreateResult{}, err
	}
	body, err := EncodeIDList(ids)
	if err != nil {
		return CreateResult{}, err
	}
	idsSum := sum(string(body))
	if rp, err := s.replay(ctx, s.DB.Pool(), a, idemKey, bodyHash); err != nil || rp != nil {
		if rp != nil {
			return *rp, nil
		}
		return CreateResult{}, err
	}
	var pre resolved
	if err := s.DB.Tx(ctx, func(q store.Q) (e error) { pre, e = resolve(ctx, q, in.ProjectID, in.ModelID); return }); err != nil {
		s.indeterminate(ctx, a, err)
		return CreateResult{}, err
	}
	repairID, candVID := s.NewID(), s.NewID()
	idKey := "repairs/" + repairID.String() + "/ids.json"
	// The candidate key is only reserved here. The object behind it is materialised at approval, never before: a request
	// that is denied, infeasible, failed, cancelled or rejected must cost no dataset-sized object (lethe.md §9.9).
	candKey := "datasets/" + pre.DS.DatasetID.String() + "/" + candVID.String() + "/data.safetensors"
	n, idsHash, err := s.FS.Put(ctx, idKey, []string{"repairs"}, bytes.NewReader(body), int64(len(body))+1, 0)
	if err != nil {
		return CreateResult{}, err
	}
	var res CreateResult
	err = s.DB.Tx(ctx, func(q store.Q) error {
		res = CreateResult{}
		if rp, err := s.replay(ctx, q, a, idemKey, bodyHash); err != nil || rp != nil {
			if rp != nil {
				res = *rp
			}
			return err
		}
		r, err := resolve(ctx, q, in.ProjectID, in.ModelID)
		if err != nil {
			return err
		}
		if r.Base.ID != pre.Base.ID || r.DS.ID != pre.DS.ID {
			return store.ErrConflict // the base moved between the pre-read and the locked re-read
		}
		cands, err := store.EnabledStrategies(ctx, q)
		if err != nil {
			return err
		}
		pick, err := policy.SelectStrategy(candidates(cands), req)
		if err != nil {
			return err
		}
		var si store.StrategyInfo
		for _, c := range cands {
			if c.ID == pick.ID {
				si = c
			}
		}
		jobID := s.NewID()
		spec := queue.UnlearnSpec{Kind: "unlearn", Strategy: queue.StrategyRef{Name: si.Name, Version: si.Version}, RepairID: repairID,
			ModelID: in.ModelID, DatasetVersionID: r.DS.ID,
			Dataset:          queue.DatasetRef{Key: r.DS.Key, Checksum: r.DS.Checksum, SizeBytes: r.DS.SizeBytes},
			BaseModel:        queue.ArtifactRef{Key: *r.Base.Key, Checksum: *r.Base.Checksum},
			IDList:           queue.ArtifactRef{Key: idKey, Checksum: idsHash},
			CandidateDataset: queue.CandidateDataset{VersionID: candVID, Key: candKey},
			Slots:            []queue.Slot{}, CheckpointPrefix: "checkpoints/" + jobID.String()}
		if r.DS.ExclusionKey != nil && r.DS.ExclusionHash != nil {
			spec.Dataset.Exclusion = &queue.ArtifactRef{Key: *r.DS.ExclusionKey, Checksum: *r.DS.ExclusionHash}
		}
		raw, err := json.Marshal(spec)
		if err != nil {
			return err
		}
		if jobspec.Validate(si.Schema, raw) != nil {
			return registry.ErrValidation // bad specs go back to the requester, never to a worker
		}
		// The key covers everything that changes what the repair means (requester, required guarantee, backend,
		// strategy), so a different intent can never collapse into an existing request.
		dedup := sum("repair", in.ModelID.String(), r.Base.ID.String(), idsSum, req, backend, si.ID.String(), a.ID.String())
		var jid uuid.UUID
		for attempt := 0; ; attempt++ {
			var existing bool
			jid, existing, err = s.Sched.Submit(ctx, q, scheduler.JobRequest{ID: jobID, CreatedBy: a.ID, DedupKey: dedup, Type: "unlearn",
				Backend: backend, Hardware: si.MinHardware, Spec: raw, SpecVersion: queue.SpecVersionSISAUnlearn})
			if err != nil {
				return err
			}
			if !existing {
				break
			}
			rid, err := store.RepairIDByJob(ctx, q, jid)
			if err != nil {
				return err
			}
			prev, err := store.GetRepair(ctx, q, rid)
			if err != nil {
				return err
			}
			if policy.ActiveRepair(prev.Status) { // same repair submitted twice → one job, reported as it really is
				res = CreateResult{ID: rid, Status: prev.Status, JobID: &jid, Replayed: true}
				return nil
			}
			// The earlier repair already ended (failed, cancelled, rejected, infeasible): this is a legitimate new
			// attempt, so derive the next key deterministically from the ended repair. Bounded.
			if attempt >= maxResubmits {
				return store.ErrConflict
			}
			dedup = sum(dedup, rid.String())
		}
		submitted := len(ids)
		artID := s.NewID()
		if err := store.InsertArtifactWithID(ctx, q, artID, jid, "id_list", idKey, idsHash, n); err != nil {
			return err
		}
		if err := store.SetJobStrategy(ctx, q, jid, si.ID); err != nil {
			return err
		}
		rep := store.Repair{ID: repairID, Type: "forget", Status: policy.StStrategySelected, RequiredGuarantee: req, ProjectID: in.ProjectID,
			TargetModelID: in.ModelID, BaseModelVersionID: r.Base.ID, RequestedBy: a.ID, BaseDatasetVersionID: &r.DS.ID,
			StrategyID: &si.ID, IDListArtifactID: &artID, Submitted: &submitted}
		if in.Reason != "" {
			rep.Reason = &in.Reason
		}
		if err := store.InsertRepair(ctx, q, rep); err != nil {
			return err
		}
		if err := store.SetJobRepair(ctx, q, jid, repairID); err != nil {
			return err
		}
		if idemKey != "" {
			if err := store.IdemPut(ctx, q, a.ID, idemKey, bodyHash, "repair", repairID); err != nil {
				return err
			}
		}
		res = CreateResult{ID: repairID, Status: rep.Status, JobID: &jid}
		return audit.Write(ctx, q, audit.Entry{Action: audit.RepairCreate, Actor: &a.ID, ResourceType: "repair", ResourceID: &repairID,
			Meta: map[string]any{"type": "forget", "required_guarantee": req, "id_count": len(ids), "backend_type": backend}})
	})
	if err != nil || res.Replayed {
		s.FS.Discard(idKey) // unused id_list object of a failed or replayed request
	}
	if err != nil {
		s.indeterminate(ctx, a, err)
		return CreateResult{}, err
	}
	return res, nil
}

// CreateRollback re-points a model to a prior version. No job runs: policy checks, then approval (lethe.md §4).
func (s *Service) CreateRollback(ctx context.Context, a registry.Actor, in RollbackInput, idemKey string, bodyHash []byte) (CreateResult, error) {
	if !a.AtLeast("operator") {
		return CreateResult{}, registry.ErrForbidden
	}
	if len(in.Reason) > 1024 {
		return CreateResult{}, registry.ErrValidation
	}
	var res CreateResult
	err := s.DB.Tx(ctx, func(q store.Q) error {
		res = CreateResult{}
		if rp, err := s.replay(ctx, q, a, idemKey, bodyHash); err != nil || rp != nil {
			if rp != nil {
				res = *rp
			}
			return err
		}
		r, err := resolve(ctx, q, in.ProjectID, in.ModelID)
		if err != nil {
			return err
		}
		t, err := store.GetModelVersionFull(ctx, q, in.TargetVersionID)
		if err != nil || t.ModelID != in.ModelID { // scoped to the same model (SEC-AUTHZ-06)
			return store.ErrNotFound
		}
		if t.Status != "superseded" {
			return store.ErrConflict
		}
		headSeq, err := store.HeadForgetSeq(ctx, q, r.DS.DatasetID)
		if err != nil {
			return err
		}
		if err := policy.RollbackSafe(&t.AppliedForgetSeq, headSeq); err != nil {
			return err
		}
		id := s.NewID()
		rep := store.Repair{ID: id, Type: "rollback", Status: policy.StPendingApproval, RequiredGuarantee: policy.RequireAny, ProjectID: in.ProjectID,
			TargetModelID: in.ModelID, BaseModelVersionID: r.Base.ID, RequestedBy: a.ID, BaseDatasetVersionID: &r.DS.ID, RollbackTo: &t.ID}
		if in.Reason != "" {
			rep.Reason = &in.Reason
		}
		if err := store.InsertRepair(ctx, q, rep); err != nil {
			return err
		}
		if idemKey != "" {
			if err := store.IdemPut(ctx, q, a.ID, idemKey, bodyHash, "repair", id); err != nil {
				return err
			}
		}
		res = CreateResult{ID: id, Status: rep.Status}
		return audit.Write(ctx, q, audit.Entry{Action: audit.RepairCreate, Actor: &a.ID, ResourceType: "repair", ResourceID: &id,
			Meta: map[string]any{"type": "rollback", "required_guarantee": policy.RequireAny}})
	})
	if err != nil {
		s.indeterminate(ctx, a, err)
		return CreateResult{}, err
	}
	return res, nil
}
