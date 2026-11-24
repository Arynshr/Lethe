package repair

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/google/uuid"

	"lethe/contracts"
	"lethe/control-plane/internal/audit"
	"lethe/control-plane/internal/policy"
	"lethe/control-plane/internal/queue"
	"lethe/control-plane/internal/scheduler"
	"lethe/control-plane/internal/store"
	"lethe/control-plane/internal/workerapi"
)

var _ workerapi.RepairHooks = (*Service)(nil)

func int32p(n int) *int { return &n }

// OnPlan applies the plan policy to the worker's counts. Allowed: server-allocated slots are written into the job
// spec. Infeasible or denied: the job is cancelled and the repair ends as infeasible, in this same transaction.
func (s *Service) OnPlan(ctx context.Context, q store.Q, in workerapi.PlanIn) (workerapi.PlanOut, error) {
	var spec queue.UnlearnSpec
	if err := json.Unmarshal(in.Spec, &spec); err != nil {
		return workerapi.PlanOut{}, workerapi.ErrUnsupported
	}
	r, err := store.RepairOfJob(ctx, q, in.Job)
	if errors.Is(err, store.ErrNotFound) {
		return workerapi.PlanOut{}, workerapi.ErrUnsupported
	}
	if err != nil {
		return workerapi.PlanOut{}, err
	}
	switch r.Status {
	case policy.StRunning: // retry after a reclaim: slots already allocated; replay them for the same path only
		if len(spec.Slots) == 2 && r.PathTaken != nil && *r.PathTaken == in.Path {
			return workerapi.PlanOut{Slots: spec.Slots}, nil
		}
		return workerapi.PlanOut{}, workerapi.ErrStaleAttempt
	case policy.StStrategySelected:
	default:
		return workerapi.PlanOut{}, workerapi.ErrStaleAttempt // repair cancelled or terminal
	}
	si, err := store.JobStrategy(ctx, q, in.Job)
	if err != nil {
		return workerapi.PlanOut{}, err
	}
	// The worker's classification must account for every submitted ID before any guarantee is considered. A worker
	// that reports fewer IDs than were requested cannot earn `exact` for the whole request (SEC-WRK-05, SEC-DATA-09).
	cerr := policy.CheckCounts(r.Submitted, in.Unknown, in.AlreadyForgotten, in.Forgotten)
	var d policy.PlanDecision
	perr := cerr
	switch {
	case errors.Is(cerr, policy.ErrCountMismatch):
		d, perr = policy.PlanDecision{Outcome: policy.Deny, Code: policy.CodeCountMismatch}, nil
	case cerr == nil:
		d, perr = policy.DecidePlan(policy.PlanInput{Strategy: si.Name, ManifestExact: si.Exact, Required: r.RequiredGuarantee, Path: in.Path,
			Forgotten: in.Forgotten, AlreadyForgotten: in.AlreadyForgotten, Unknown: in.Unknown})
	}
	if perr != nil { // fail closed: indeterminate input denies
		d = policy.PlanDecision{Outcome: policy.Deny, Code: policy.CodeIndeterminate}
	}
	attempt := in.Fence.Attempt
	if d.Outcome != policy.Allow {
		if err := store.Transition(ctx, q, in.Job, queue.Running, queue.Cancelled, &in.Fence, store.Patch{}); err != nil {
			return workerapi.PlanOut{}, err
		}
		code := d.Code
		patch := store.RepairPatch{InfeasibleCode: &code}
		if cerr == nil { // counts that do not reconcile are untrusted and never recorded
			patch.Unknown, patch.AlreadyForgotten, patch.Forgotten = int32p(in.Unknown), int32p(in.AlreadyForgotten), int32p(in.Forgotten)
		}
		if err := store.TransitionRepair(ctx, q, r.ID, r.Status, policy.StInfeasible, patch); err != nil {
			return workerapi.PlanOut{}, err
		}
		if err := store.DiscardCandidates(ctx, q, r); err != nil {
			return workerapi.PlanOut{}, err
		}
		rid := r.ID
		entry := audit.Entry{Action: audit.RepairInfeasible, ResourceType: "repair", ResourceID: &rid, Meta: map[string]any{"code": code}}
		if d.Outcome == policy.Deny {
			entry.Action, entry.Meta = audit.PlanDenied, map[string]any{"code": code, "attempt": attempt}
		}
		if err := audit.Write(ctx, q, entry); err != nil {
			return workerapi.PlanOut{}, err
		}
		if errors.Is(perr, policy.ErrIndeterminate) {
			if err := audit.Write(ctx, q, audit.Entry{Action: audit.PolicyIndeterminate, ResourceType: "repair", ResourceID: &rid,
				Meta: map[string]any{"reason": "plan"}}); err != nil {
				return workerapi.PlanOut{}, err
			}
		}
		return workerapi.PlanOut{Denied: true, Code: code}, nil
	}
	ms, es := s.NewID(), s.NewID()
	spec.Slots = []queue.Slot{
		{SlotID: ms, Kind: "model", Key: "models/" + spec.ModelID.String() + "/" + ms.String() + "/model.safetensors"},
		{SlotID: es, Kind: "exclusion_list", Key: "models/" + spec.ModelID.String() + "/" + es.String() + "/exclusion.json"},
	}
	raw, err := json.Marshal(spec)
	if err != nil {
		return workerapi.PlanOut{}, err
	}
	if err := store.SetJobSpec(ctx, q, in.Job, raw); err != nil {
		return workerapi.PlanOut{}, err
	}
	path := in.Path
	if err := store.TransitionRepair(ctx, q, r.ID, r.Status, policy.StRunning, store.RepairPatch{PathTaken: &path,
		Unknown: int32p(in.Unknown), AlreadyForgotten: int32p(in.AlreadyForgotten), Forgotten: int32p(in.Forgotten)}); err != nil {
		return workerapi.PlanOut{}, err
	}
	return workerapi.PlanOut{Slots: spec.Slots}, nil
}

// OnValidate checks a result against the repair's stored facts before the job may be marked succeeded. Any doubt
// returns a reason, which fails the job non-retryably as invalid_result and ends the repair (never partially applied).
func (s *Service) OnValidate(ctx context.Context, q store.Q, c workerapi.Completed) (string, error) {
	r, err := store.RepairOfJob(ctx, q, c.Job)
	if errors.Is(err, store.ErrNotFound) {
		return "no_repair", nil
	}
	if err != nil {
		return "", err
	}
	switch c.Type {
	case "unlearn":
		if r.Status != policy.StRunning {
			return "repair_not_running", nil
		}
		if r.PathTaken == nil || *r.PathTaken != c.Path {
			return "path_mismatch", nil
		}
		if !c.ExclusionVerified {
			return "exclusion_not_verified", nil
		}
		if _, ok := c.Artifacts["model"]; !ok {
			return "missing_artifact", nil
		}
		if _, ok := c.Artifacts["exclusion_list"]; !ok {
			return "missing_artifact", nil
		}
		si, err := store.JobStrategy(ctx, q, c.Job)
		if err != nil {
			return "", err
		}
		if policy.DeriveGuarantee(si.Name, si.Exact, *r.PathTaken, c.Path, true, c.ExclusionVerified) != policy.Exact && r.RequiredGuarantee == policy.RequireExact {
			return "guarantee_unmet", nil
		}
		cur, err := store.LockModelCurrent(ctx, q, r.TargetModelID) // lock order: repair → model → dataset
		if err != nil {
			return "", err
		}
		if cur == nil || *cur != r.BaseModelVersionID {
			return "base_model_moved", nil
		}
		if r.BaseDatasetVersionID == nil {
			return "no_base_dataset", nil
		}
		ds, err := store.GetDatasetVersionFull(ctx, q, *r.BaseDatasetVersionID)
		if err != nil {
			return "", err
		}
		head, err := store.LockDatasetHead(ctx, q, ds.DatasetID)
		if err != nil {
			return "", err
		}
		if head == nil || *head != ds.ID {
			return "base_dataset_moved", nil
		}
	case "evaluate":
		if r.Status != policy.StEvaluating {
			return "repair_not_evaluating", nil
		}
		// Exactly the catalogued metrics, finite, in range and integral where declared: an out-of-contract value
		// (accuracy 20, negative row count) must never reach pending_approval or the approver's advisory flags.
		enums, err := contracts.Default()
		if err != nil {
			return "", err
		}
		if enums.CheckEvalMetrics(c.Metrics) != nil {
			return "metrics_out_of_contract", nil
		}
	default:
		return "unsupported_type", nil
	}
	return "", nil
}

// OnCompleted advances the repair after the job row and its artifacts/metrics were written. An unlearn result creates
// the candidate versions (never current) and chains the platform evaluation job; an evaluation result moves the repair
// to pending_approval. Nothing here promotes anything (SEC-DATA-07).
func (s *Service) OnCompleted(ctx context.Context, q store.Q, c workerapi.Completed) error {
	r, err := store.RepairOfJob(ctx, q, c.Job)
	if err != nil {
		return err
	}
	rid := r.ID
	if c.Type == "evaluate" {
		if r.CandidateModelID == nil {
			return store.ErrConflict
		}
		if err := store.TransitionRepair(ctx, q, r.ID, policy.StEvaluating, policy.StPendingApproval, store.RepairPatch{}); err != nil {
			return err
		}
		if err := store.SetModelVersionStatus(ctx, q, *r.CandidateModelID, "candidate", "pending_approval"); err != nil {
			return err
		}
		return audit.Write(ctx, q, audit.Entry{Action: audit.RepairEvaluated, ResourceType: "repair", ResourceID: &rid})
	}
	var spec queue.UnlearnSpec
	if err := json.Unmarshal(c.Spec, &spec); err != nil {
		return err
	}
	if r.BaseDatasetVersionID == nil || r.IDListArtifactID == nil {
		return store.ErrConflict
	}
	base, err := store.GetModelVersionFull(ctx, q, r.BaseModelVersionID)
	if err != nil {
		return err
	}
	ds, err := store.GetDatasetVersionFull(ctx, q, *r.BaseDatasetVersionID)
	if err != nil {
		return err
	}
	si, err := store.JobStrategy(ctx, q, c.Job)
	if err != nil {
		return err
	}
	g := policy.DeriveGuarantee(si.Name, si.Exact, *r.PathTaken, c.Path, true, c.ExclusionVerified)
	mod, excl := c.Artifacts["model"], c.Artifacts["exclusion_list"]
	candModel := s.NewID()
	if err := store.InsertCandidateDatasetVersion(ctx, q, spec.CandidateDataset.VersionID, ds.DatasetID, ds, spec.CandidateDataset.Key, excl.Key, excl.Checksum); err != nil {
		return err
	}
	if err := store.InsertCandidateModelVersion(ctx, q, candModel, base.ModelID, base.ID, spec.CandidateDataset.VersionID, ds.ForgetSeq+1,
		string(g), c.Path, mod.Key, mod.Checksum); err != nil {
		return err
	}
	gs, vid := string(g), spec.CandidateDataset.VersionID
	if err := store.TransitionRepair(ctx, q, r.ID, policy.StRunning, policy.StEvaluating, store.RepairPatch{Guarantee: &gs, CandidateDataset: &vid, CandidateModel: &candModel}); err != nil {
		return err
	}
	idKey, idSum, err := store.ArtifactRefByID(ctx, q, *r.IDListArtifactID)
	if err != nil {
		return err
	}
	backend, err := store.JobBackend(ctx, q, c.Job)
	if err != nil {
		return err
	}
	evalID := s.NewID()
	ev := queue.EvaluateSpec{Kind: "evaluate", RepairID: r.ID, ModelID: base.ModelID, DatasetVersionID: ds.ID,
		Dataset:        queue.DatasetRef{Key: ds.Key, Checksum: ds.Checksum, SizeBytes: ds.SizeBytes},
		BaseModel:      queue.ArtifactRef{Key: *base.Key, Checksum: *base.Checksum},
		CandidateModel: queue.ArtifactRef{Key: mod.Key, Checksum: mod.Checksum}, CandidateExclusion: queue.ArtifactRef{Key: excl.Key, Checksum: excl.Checksum},
		IDList: queue.ArtifactRef{Key: idKey, Checksum: idSum}, Slots: []queue.Slot{}, CheckpointPrefix: "checkpoints/" + evalID.String(), Seed: 0}
	raw, err := json.Marshal(ev)
	if err != nil {
		return err
	}
	jid, _, err := s.Sched.Submit(ctx, q, scheduler.JobRequest{ID: evalID, CreatedBy: r.RequestedBy, DedupKey: "eval:" + evalID.String(), Type: "evaluate",
		Backend: backend, Hardware: "cpu", Spec: raw, SpecVersion: queue.SpecVersionEvaluate, SkipAdmission: true})
	if err != nil {
		return err
	}
	return store.SetJobRepair(ctx, q, jid, r.ID)
}

// OnJobEnded ends the repair of a job that failed or was cancelled without a usable result and discards candidates.
func (s *Service) OnJobEnded(ctx context.Context, q store.Q, job uuid.UUID, code string) error {
	to := policy.StFailed
	if code == "cancelled" {
		to = policy.StCancelled
	}
	r, err := store.EndRepairForJob(ctx, q, job, to, nil)
	if err != nil || r == nil {
		return err
	}
	if err := store.DiscardCandidates(ctx, q, *r); err != nil {
		return err
	}
	rid := r.ID
	if to == policy.StCancelled {
		return audit.Write(ctx, q, audit.Entry{Action: audit.RepairCancel, ResourceType: "repair", ResourceID: &rid, Meta: map[string]any{"from": "job"}})
	}
	return audit.Write(ctx, q, audit.Entry{Action: audit.RepairFailed, ResourceType: "repair", ResourceID: &rid, Meta: map[string]any{"code": code}})
}
