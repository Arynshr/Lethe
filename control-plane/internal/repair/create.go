package repair

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"math"

	"github.com/google/uuid"

	"lethe/control-plane/internal/audit"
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
	Profile    queue.EvaluationProfile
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
	Justification      string
	BackdoorProbe      *BackdoorProbe
	StrategyPreference *uuid.UUID
	StrategyParams     map[string]any
	RetryOf            *uuid.UUID
}

// BackdoorProbe is bounded declarative data, never code or a loader (A-8).
type BackdoorProbe struct {
	FeatureIndices []int     `json:"feature_indices"`
	Values         []float64 `json:"values"`
	TargetClass    int       `json:"target_class"`
}

func (p *BackdoorProbe) valid() bool {
	if p == nil || len(p.FeatureIndices) < 1 || len(p.FeatureIndices) > 16 || len(p.Values) != len(p.FeatureIndices) || p.TargetClass < 0 || p.TargetClass >= 20 {
		return false
	}
	seen := map[int]bool{}
	for i, index := range p.FeatureIndices {
		if index < 0 || index >= 128 || seen[index] || math.IsNaN(p.Values[i]) || math.IsInf(p.Values[i], 0) {
			return false
		}
		seen[index] = true
	}
	return true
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
		out = append(out, policy.Candidate{ID: si.ID, Name: si.Name, Version: si.Version, Exact: policy.StaticExact(si.Name, si.Exact)})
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
	if in.RetryOf != nil {
		if (backend != "local" && backend != "remote") || len(in.Reason) > 1024 {
			return CreateResult{}, registry.ErrValidation
		}
		return s.createAttempt(ctx, a, in, backend, idemKey, bodyHash)
	}
	validCategory := in.Justification == policy.JustificationDataSubject || in.Justification == policy.JustificationPoisoned ||
		in.Justification == policy.JustificationBackdoor || in.Justification == policy.JustificationLicence
	if (req != policy.RequireAny && req != policy.RequireExact) || (backend != "local" && backend != "remote") || len(in.Reason) > 1024 || !validCategory ||
		(in.Justification == policy.JustificationBackdoor) != (in.BackdoorProbe != nil) || in.BackdoorProbe != nil && !in.BackdoorProbe.valid() {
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
	repairID := s.NewID()
	idKey := "repairs/" + repairID.String() + "/ids.json"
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
		jobID := s.NewID()
		dataset := queue.DatasetRef{Key: r.DS.Key, Checksum: r.DS.Checksum, SizeBytes: r.DS.SizeBytes}
		if r.DS.ExclusionKey != nil && r.DS.ExclusionHash != nil {
			dataset.Exclusion = &queue.ArtifactRef{Key: *r.DS.ExclusionKey, Checksum: *r.DS.ExclusionHash}
		}
		profile := s.Profile
		if profile.ID == "" {
			profile = queue.DefaultEvaluationProfile()
		}
		baseModel := queue.ArtifactRef{Key: *r.Base.Key, Checksum: *r.Base.Checksum}
		idList := queue.ArtifactRef{Key: idKey, Checksum: idsHash}
		var probe *queue.BackdoorProbe
		if in.BackdoorProbe != nil {
			probe = &queue.BackdoorProbe{FeatureIndices: in.BackdoorProbe.FeatureIndices, Values: in.BackdoorProbe.Values, TargetClass: in.BackdoorProbe.TargetClass}
		}
		var template *queue.TemplateRef
		var parameters *queue.TemplateParams
		trainingMode := ""
		model, modelErr := store.GetModel(ctx, q, in.ModelID)
		origin, originErr := store.OriginatingTrainSpec(ctx, q, r.Base.ID)
		if modelErr == nil && originErr == nil && model.TemplateName != nil && model.TemplateVersion != nil && model.TrainingMode != nil {
			var train queue.TrainSpecV2
			if json.Unmarshal(origin, &train) == nil && train.Template.Name == *model.TemplateName {
				template = &queue.TemplateRef{Name: *model.TemplateName, Version: *model.TemplateVersion}
				parameters, trainingMode = &train.Parameters, *model.TrainingMode
			}
		}
		spec := queue.EvaluateSpecV2{Kind: "evaluate", EvaluationKind: "influence_precheck", RepairID: &repairID,
			ModelID: &in.ModelID, ModelVersionID: &r.Base.ID, DatasetVersionID: r.DS.ID, Dataset: dataset,
			BaseModel: &baseModel, IDList: &idList, Profile: &profile, BackdoorProbe: probe, Seed: 0,
			Template: template, TrainingMode: trainingMode, Parameters: parameters,
			Slots: []queue.Slot{}, CheckpointPrefix: "checkpoints/" + jobID.String()}
		raw, err := json.Marshal(spec)
		if err != nil {
			return err
		}
		dedup := sum("precheck", in.ModelID.String(), r.Base.ID.String(), idsSum, req, backend, in.Justification, a.ID.String())
		var jid uuid.UUID
		jid, existing, err := s.Sched.Submit(ctx, q, scheduler.JobRequest{ID: jobID, CreatedBy: a.ID, DedupKey: dedup, Type: "evaluate",
			Backend: backend, Hardware: "cpu", Spec: raw, SpecVersion: queue.SpecVersionEvaluateV2})
		if err != nil {
			return err
		}
		if existing {
			rid, err := store.RepairIDByJob(ctx, q, jid)
			if err != nil {
				return err
			}
			prev, err := store.GetRepair(ctx, q, rid)
			if err != nil {
				return err
			}
			res = CreateResult{ID: rid, Status: prev.Status, JobID: &jid, Replayed: true}
			return nil
		}
		submitted := len(ids)
		artID := s.NewID()
		if err := store.InsertArtifactWithID(ctx, q, artID, jid, "id_list", idKey, idsHash, n); err != nil {
			return err
		}
		rep := store.Repair{ID: repairID, Type: "forget", Status: policy.StPending, RequiredGuarantee: req, ProjectID: in.ProjectID,
			TargetModelID: in.ModelID, BaseModelVersionID: r.Base.ID, RequestedBy: a.ID, BaseDatasetVersionID: &r.DS.ID,
			StrategyID: in.StrategyPreference, IDListArtifactID: &artID, Submitted: &submitted, Justification: &in.Justification, AttemptNo: 1}
		if in.BackdoorProbe != nil {
			rep.BackdoorProbe, _ = json.Marshal(in.BackdoorProbe)
		}
		if len(in.StrategyParams) > 0 {
			rep.StrategyParams, _ = json.Marshal(in.StrategyParams)
		}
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

func (s *Service) createAttempt(ctx context.Context, a registry.Actor, in ForgetInput, backend, idemKey string, bodyHash []byte) (CreateResult, error) {
	if in.RetryOf == nil || len(in.IDs) != 0 || in.StrategyPreference == nil {
		return CreateResult{}, registry.ErrValidation
	}
	if rp, err := s.replay(ctx, s.DB.Pool(), a, idemKey, bodyHash); err != nil || rp != nil {
		if rp != nil {
			return *rp, nil
		}
		return CreateResult{}, err
	}
	params, err := json.Marshal(in.StrategyParams)
	if err != nil || len(params) > 4096 {
		return CreateResult{}, registry.ErrValidation
	}
	var result CreateResult
	err = s.DB.Tx(ctx, func(q store.Q) error {
		if rp, err := s.replay(ctx, q, a, idemKey, bodyHash); err != nil || rp != nil {
			if rp != nil {
				result = *rp
			}
			return err
		}
		source, rootID, attemptNo, err := store.AttemptChainState(ctx, q, *in.RetryOf)
		if err != nil {
			return err
		}
		allowed := source.Status == policy.StPendingApproval || source.Status == policy.StRejected ||
			source.Status == policy.StInfeasible && source.InfeasibleCode != nil && *source.InfeasibleCode == "hard_rule_failed"
		if !allowed || source.Type != "forget" || source.ProjectID != in.ProjectID || source.TargetModelID != in.ModelID {
			return store.ErrConflict
		}
		if attemptNo > 3 {
			return policy.ErrAttemptBudget
		}
		root, err := store.GetRepair(ctx, q, rootID)
		if err != nil || root.BaseDatasetVersionID == nil || root.IDListArtifactID == nil || root.Justification == nil || root.PrecheckOutcome == nil {
			return policy.ErrIndeterminate
		}
		current, err := resolve(ctx, q, root.ProjectID, root.TargetModelID)
		if err != nil {
			return err
		}
		if current.Base.ID != root.BaseModelVersionID || current.DS.ID != *root.BaseDatasetVersionID {
			return policy.ErrBaseMoved
		}
		attemptKey := sum(rootID.String(), in.StrategyPreference.String(), string(params), "0")
		exists, err := store.AttemptKeyExists(ctx, q, attemptKey)
		if err != nil {
			return err
		}
		if exists {
			return policy.ErrDuplicateAttempt
		}
		id := s.NewID()
		repair := store.Repair{ID: id, Type: "forget", Status: policy.StPending, RequiredGuarantee: root.RequiredGuarantee,
			ProjectID: root.ProjectID, TargetModelID: root.TargetModelID, BaseModelVersionID: root.BaseModelVersionID,
			RequestedBy: a.ID, BaseDatasetVersionID: root.BaseDatasetVersionID, StrategyID: in.StrategyPreference,
			IDListArtifactID: root.IDListArtifactID, Submitted: root.Submitted, Justification: root.Justification,
			BackdoorProbe: root.BackdoorProbe, StrategyParams: params, RetryOf: &rootID, AttemptNo: attemptNo,
			AttemptKey: &attemptKey, PrecheckOutcome: root.PrecheckOutcome, Unknown: root.Unknown,
			AlreadyForgotten: root.AlreadyForgotten, Forgotten: root.Forgotten}
		if err := store.InsertRepair(ctx, q, repair); err != nil {
			if errors.Is(err, store.ErrConflict) {
				return policy.ErrDuplicateAttempt
			}
			return err
		}
		patch := store.RepairPatch{PrecheckOutcome: root.PrecheckOutcome, Unknown: root.Unknown,
			AlreadyForgotten: root.AlreadyForgotten, Forgotten: root.Forgotten}
		if err := s.enqueueUnlearn(ctx, q, repair, backend, patch); err != nil {
			return err
		}
		if idemKey != "" {
			if err := store.IdemPut(ctx, q, a.ID, idemKey, bodyHash, "repair", id); err != nil {
				return err
			}
		}
		result = CreateResult{ID: id, Status: policy.StStrategySelected}
		return audit.Write(ctx, q, audit.Entry{Action: audit.RepairAttemptCreated, Actor: &a.ID,
			ResourceType: "repair", ResourceID: &id, Meta: map[string]any{"attempt_no": attemptNo}})
	})
	return result, err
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
