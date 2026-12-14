package repair

import (
	"context"
	"encoding/json"
	"errors"
	"math"

	"github.com/google/uuid"

	"lethe/contracts"
	"lethe/control-plane/internal/audit"
	"lethe/control-plane/internal/jobspec"
	"lethe/control-plane/internal/policy"
	"lethe/control-plane/internal/queue"
	"lethe/control-plane/internal/registry"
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
		var eval queue.EvaluateSpecV2
		_ = json.Unmarshal(c.Spec, &eval)
		if eval.EvaluationKind == "influence_precheck" {
			if r.Status != policy.StPending || precheckMetricsValid(r, c.Metrics) != nil {
				return "precheck_out_of_contract", nil
			}
			return "", nil
		}
		if eval.EvaluationKind != "candidate" || eval.Profile == nil {
			return "evaluation_kind_out_of_contract", nil
		}
		if r.Status != policy.StEvaluating {
			return "repair_not_evaluating", nil
		}
		// Exactly the catalogued metrics, finite, in range and integral where declared: an out-of-contract value
		// (accuracy 20, negative row count) must never reach pending_approval or the approver's advisory flags.
		catalogue, err := contracts.Metrics()
		if err != nil {
			return "", err
		}
		if catalogue.CheckEvidenceMetrics(c.Metrics) != nil {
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
		var eval queue.EvaluateSpecV2
		_ = json.Unmarshal(c.Spec, &eval)
		if eval.EvaluationKind == "influence_precheck" {
			return s.onPrecheckCompleted(ctx, q, r, eval, c)
		}
		if r.CandidateModelID == nil {
			return store.ErrConflict
		}
		retain, ok := metricInterval(c.Metrics, "delta.retain.accuracy")
		code := ""
		to := policy.StPendingApproval
		switch policy.HigherAtLeast(func() *policy.Interval {
			if !ok {
				return nil
			}
			return &retain
		}(), -eval.Profile.RetainDropMax, eval.Profile.MinForgetN) {
		case policy.RuleUnavailable:
			to, code = policy.StInfeasible, "evidence_insufficient"
		case policy.RuleFail:
			to, code = policy.StInfeasible, "hard_rule_failed"
		}
		patch := store.RepairPatch{}
		if code != "" {
			patch.InfeasibleCode = &code
		}
		// ADR-0014: a numerically exact strategy earns `exact` only from measured equivalence to the reference retrain.
		established, err := s.numericExactness(ctx, q, r, eval, c.Metrics)
		if err != nil {
			return err
		}
		if to != policy.StPendingApproval {
			established = false
		}
		if established {
			g := string(policy.Exact)
			patch.Guarantee = &g
		}
		if err := store.TransitionRepair(ctx, q, r.ID, policy.StEvaluating, to, patch); err != nil {
			return err
		}
		if established {
			if err := store.EstablishCandidateGuarantee(ctx, q, *r.CandidateModelID); err != nil {
				return err
			}
			if err := audit.Write(ctx, q, audit.Entry{Action: audit.GuaranteeEstablished, ResourceType: "repair", ResourceID: &rid,
				Meta: map[string]any{"basis": policy.BasisNumericalEquivalence, "guarantee": string(policy.Exact)}}); err != nil {
				return err
			}
		}
		if to == policy.StInfeasible {
			// A failed hard rule ends the attempt and keeps its evidence; the candidate model and dataset versions are
			// rejected (never "discarded": that is not a legal model_versions status), which also releases the dataset
			// parent slot so another attempt can proceed.
			if err := store.DiscardCandidates(ctx, q, r); err != nil {
				return err
			}
		} else if err := store.SetModelVersionStatus(ctx, q, *r.CandidateModelID, "candidate", "pending_approval"); err != nil {
			return err
		}
		return audit.Write(ctx, q, audit.Entry{Action: audit.CandidateEvaluationCompleted, ResourceType: "repair", ResourceID: &rid})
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
	// Keep the model → dataset lock order used by OnValidate and approval.
	if _, err := store.LockModelCurrent(ctx, q, base.ModelID); err != nil {
		return err
	}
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
	model, err := store.GetModel(ctx, q, r.TargetModelID)
	if err != nil || model.TemplateName == nil || model.TemplateVersion == nil || model.TrainingMode == nil {
		return policy.ErrIndeterminate
	}
	origin, err := store.OriginatingTrainSpec(ctx, q, r.BaseModelVersionID)
	if err != nil {
		return err
	}
	var train queue.TrainSpecV2
	if err := json.Unmarshal(origin, &train); err != nil || train.Template.Name == "" {
		return policy.ErrIndeterminate
	}
	profile := s.Profile
	if profile.ID == "" {
		profile = queue.DefaultEvaluationProfile()
	}
	var probe *queue.BackdoorProbe
	if len(r.BackdoorProbe) > 0 {
		var value queue.BackdoorProbe
		if err := json.Unmarshal(r.BackdoorProbe, &value); err != nil {
			return policy.ErrIndeterminate
		}
		probe = &value
	}
	evalID := s.NewID()
	template := queue.TemplateRef{Name: *model.TemplateName, Version: *model.TemplateVersion}
	ev := queue.EvaluateSpecV2{Kind: "evaluate", EvaluationKind: "candidate", RepairID: &r.ID, ModelID: &base.ModelID,
		ModelVersionID: &candModel, ReferenceBaseModelVersionID: &base.ID, DatasetVersionID: spec.CandidateDataset.VersionID,
		Dataset:            queue.DatasetRef{Key: ds.Key, Checksum: ds.Checksum, SizeBytes: ds.SizeBytes},
		BaseModel:          &queue.ArtifactRef{Key: *base.Key, Checksum: *base.Checksum},
		CandidateModel:     &queue.ArtifactRef{Key: mod.Key, Checksum: mod.Checksum},
		CandidateExclusion: &queue.ArtifactRef{Key: excl.Key, Checksum: excl.Checksum},
		IDList:             &queue.ArtifactRef{Key: idKey, Checksum: idSum}, Profile: &profile, BackdoorProbe: probe,
		Template: &template, TrainingMode: *model.TrainingMode, Parameters: &train.Parameters, Seed: train.Parameters.Seed,
		Slots: []queue.Slot{}, CheckpointPrefix: "checkpoints/" + evalID.String()}
	raw, err := json.Marshal(ev)
	if err != nil {
		return err
	}
	jid, _, err := s.Sched.Submit(ctx, q, scheduler.JobRequest{ID: evalID, CreatedBy: r.RequestedBy, DedupKey: "eval:" + evalID.String(), Type: "evaluate",
		Backend: backend, Hardware: "cpu", Spec: raw, SpecVersion: queue.SpecVersionEvaluateV2, SkipAdmission: true})
	if err != nil {
		return err
	}
	return store.SetJobRepair(ctx, q, jid, r.ID)
}

// numericExactness applies the pure ADR-0014 rule to the frozen evaluation result. Any missing input, lookup failure
// that is not "no strategy" or doubt leaves the stored guarantee untouched; it can only fail down.
func (s *Service) numericExactness(ctx context.Context, q store.Q, r store.Repair, eval queue.EvaluateSpecV2, m map[string]float64) (bool, error) {
	if r.StrategyID == nil || r.PathTaken == nil || r.Guarantee == nil || eval.Profile == nil {
		return false, nil
	}
	si, err := store.GetStrategy(ctx, q, *r.StrategyID)
	if err != nil {
		return false, err
	}
	if !policy.NumericExactCapable(si.Name, si.Version, si.Exact) {
		return false, nil
	}
	in := policy.NumericExactInput{Strategy: si.Name, Version: si.Version, ExecutedPath: *r.PathTaken, ManifestExact: si.Exact,
		Required: r.RequiredGuarantee, Stored: *r.Guarantee, MinN: eval.Profile.MinForgetN}
	if v, ok := m["ref.param_l2"]; ok {
		in.ParamL2 = &v
	}
	if v, ok := metricInterval(m, "ref.holdout.prediction_divergence"); ok {
		in.Divergence = &v
	}
	return policy.DecideNumericExactness(in) == policy.Exact, nil
}

func precheckMetricsValid(r store.Repair, metrics map[string]float64) error {
	required := []string{"counts.submitted", "counts.matched", "counts.in_train", "counts.unknown", "counts.already_forgotten"}
	for _, name := range required {
		value, ok := metrics[name]
		if !ok || value < 0 || value != float64(int(value)) {
			return workerapi.ErrInvalidResult
		}
	}
	if r.Submitted == nil || int(metrics["counts.submitted"]) != *r.Submitted ||
		int(metrics["counts.matched"])+int(metrics["counts.unknown"]) != *r.Submitted ||
		int(metrics["counts.in_train"]) > int(metrics["counts.matched"]) {
		return workerapi.ErrInvalidResult
	}
	if int(metrics["counts.in_train"]) == 0 {
		return nil
	}
	for _, name := range []string{"influence.loss_gap", "influence.mia_advantage"} {
		if _, ok := metricInterval(metrics, name); !ok {
			return workerapi.ErrInvalidResult
		}
	}
	if r.Justification != nil && *r.Justification == policy.JustificationBackdoor {
		eligible, hasCount := metrics["counts.probe_eligible"]
		if hasCount && (eligible < 0 || eligible != math.Trunc(eligible)) {
			return workerapi.ErrInvalidResult
		}
		if _, ok := metricInterval(metrics, "base.probe.asr"); !ok && (!hasCount || eligible != 0) {
			return workerapi.ErrInvalidResult
		}
	}
	for _, item := range []struct {
		name   string
		lo, hi float64
	}{
		{"influence.mia_advantage", -1, 1},
		{"base.forget.member_rate", 0, 1}, {"base.holdout.member_rate", 0, 1},
		{"influence.holdout.prediction_divergence", 0, 1},
		{"influence.probe.asr_delta", -1, 1}, {"ref.probe.asr", 0, 1},
	} {
		if !validOptionalPrecheckInterval(metrics, item.name, item.lo, item.hi) {
			return workerapi.ErrInvalidResult
		}
	}
	return nil
}

func validOptionalPrecheckInterval(metrics map[string]float64, name string, lo, hi float64) bool {
	_, a := metrics[name]
	_, b := metrics[name+".ci_low"]
	_, c := metrics[name+".ci_high"]
	_, d := metrics[name+".n"]
	if !a && !b && !c && !d {
		return true
	}
	v, ok := metricInterval(metrics, name)
	return ok && v.N > 0 && !math.IsNaN(v.Point) && !math.IsInf(v.Point, 0) &&
		v.Point >= lo && v.Point <= hi && v.Low >= lo && v.High <= hi
}

func metricInterval(metrics map[string]float64, name string) (policy.Interval, bool) {
	point, a := metrics[name]
	low, b := metrics[name+".ci_low"]
	high, c := metrics[name+".ci_high"]
	n, d := metrics[name+".n"]
	return policy.Interval{Point: point, Low: low, High: high, N: int(n)}, a && b && c && d && n == float64(int(n)) && n >= 0 && low <= high
}

func stringIn(values []string, wanted string) bool {
	for _, value := range values {
		if value == wanted {
			return true
		}
	}
	return false
}

func (s *Service) onPrecheckCompleted(ctx context.Context, q store.Q, r store.Repair, eval queue.EvaluateSpecV2, c workerapi.Completed) error {
	if r.Justification == nil || eval.Profile == nil || r.BaseDatasetVersionID == nil || r.IDListArtifactID == nil {
		return policy.ErrIndeterminate
	}
	input := policy.PrecheckInput{Category: *r.Justification, InTrain: int(c.Metrics["counts.in_train"]),
		Probe: len(r.BackdoorProbe) > 0, Metrics: map[string]policy.Interval{}}
	for _, name := range []string{"influence.loss_gap", "influence.mia_advantage", "base.probe.asr",
		"influence.holdout.prediction_divergence", "influence.probe.asr_delta"} {
		if value, ok := metricInterval(c.Metrics, name); ok {
			input.Metrics[name] = value
		}
	}
	decision, err := policy.DecidePrecheck(input, policy.EvidenceProfile{MinForgetN: eval.Profile.MinForgetN,
		LossMargin: eval.Profile.LossMargin, DivergenceMargin: eval.Profile.DivergenceMargin,
		MIAMargin: eval.Profile.MIAMargin, ASRFloor: eval.Profile.ASRFloor,
		RetainDropMax: eval.Profile.RetainDropMax, BootstrapB: eval.Profile.BootstrapB, Confidence: eval.Profile.Confidence})
	if err != nil {
		return err
	}
	unknown := int(c.Metrics["counts.unknown"])
	already := int(c.Metrics["counts.already_forgotten"])
	inTrain := int(c.Metrics["counts.in_train"])
	patch := store.RepairPatch{PrecheckOutcome: &decision.Outcome, Unknown: &unknown, AlreadyForgotten: &already, Forgotten: &inTrain}
	if !decision.Proceed {
		patch.InfeasibleCode = &decision.Code
		if err := store.TransitionRepair(ctx, q, r.ID, policy.StPending, policy.StInfeasible, patch); err != nil {
			return err
		}
		if err := audit.Write(ctx, q, audit.Entry{Action: audit.RepairInfeasible, ResourceType: "repair", ResourceID: &r.ID,
			Meta: map[string]any{"code": decision.Code}}); err != nil {
			return err
		}
		return audit.Write(ctx, q, audit.Entry{Action: audit.InfluencePrecheckCompleted, ResourceType: "repair", ResourceID: &r.ID,
			Meta: map[string]any{"outcome": decision.Outcome}})
	}
	backend, err := store.JobBackend(ctx, q, c.Job)
	if err != nil {
		return err
	}
	if err := s.enqueueUnlearn(ctx, q, r, backend, patch); err != nil {
		return err
	}
	return audit.Write(ctx, q, audit.Entry{Action: audit.InfluencePrecheckCompleted, ResourceType: "repair", ResourceID: &r.ID,
		Meta: map[string]any{"outcome": decision.Outcome}})
}

// enqueueUnlearn performs the server-authoritative strategy filter and creates one bounded unlearn job. It is shared
// by the root pre-check and linked attempts, which reuse the root's frozen pre-check evidence.
func (s *Service) enqueueUnlearn(ctx context.Context, q store.Q, r store.Repair, backend string, patch store.RepairPatch) error {
	if r.BaseDatasetVersionID == nil || r.IDListArtifactID == nil {
		return policy.ErrIndeterminate
	}
	strategies, err := store.EnabledStrategies(ctx, q)
	if err != nil {
		return err
	}
	model, err := store.GetModel(ctx, q, r.TargetModelID)
	if err != nil {
		return err
	}
	if model.TemplateName == nil || model.TemplateVersion == nil || model.TrainingMode == nil {
		return policy.ErrIndeterminate
	}
	template := *model.TemplateName + "@" + *model.TemplateVersion
	filtered := make([]store.StrategyInfo, 0, len(strategies))
	for _, strategy := range strategies {
		if r.StrategyID != nil && strategy.ID != *r.StrategyID {
			continue
		}
		if strategy.MinHardware == "gpu" || !stringIn(strategy.Templates, template) || !stringIn(strategy.Modes, *model.TrainingMode) {
			continue
		}
		filtered = append(filtered, strategy)
	}
	pick, err := policy.SelectStrategy(candidates(filtered), r.RequiredGuarantee)
	if err != nil {
		return policy.ErrStrategyIneligible
	}
	var strategy store.StrategyInfo
	for _, item := range filtered {
		if item.ID == pick.ID {
			strategy = item
			break
		}
	}
	dataset, err := store.GetDatasetVersionFull(ctx, q, *r.BaseDatasetVersionID)
	if err != nil {
		return err
	}
	base, err := store.GetModelVersionFull(ctx, q, r.BaseModelVersionID)
	if err != nil || base.Key == nil || base.Checksum == nil {
		return policy.ErrIndeterminate
	}
	idKey, idChecksum, err := store.ArtifactRefByID(ctx, q, *r.IDListArtifactID)
	if err != nil {
		return err
	}
	jobID, candidateID := s.NewID(), s.NewID()
	datasetRef := queue.DatasetRef{Key: dataset.Key, Checksum: dataset.Checksum, SizeBytes: dataset.SizeBytes}
	if dataset.ExclusionKey != nil && dataset.ExclusionHash != nil {
		datasetRef.Exclusion = &queue.ArtifactRef{Key: *dataset.ExclusionKey, Checksum: *dataset.ExclusionHash}
	}
	params := map[string]any{}
	if len(r.StrategyParams) > 0 && json.Unmarshal(r.StrategyParams, &params) != nil {
		return registry.ErrValidation
	}
	spec := queue.UnlearnSpec{Kind: "unlearn", Strategy: queue.StrategyRef{Name: strategy.Name, Version: strategy.Version},
		RepairID: r.ID, ModelID: r.TargetModelID, DatasetVersionID: dataset.ID, Dataset: datasetRef,
		BaseModel: queue.ArtifactRef{Key: *base.Key, Checksum: *base.Checksum}, IDList: queue.ArtifactRef{Key: idKey, Checksum: idChecksum},
		CandidateDataset: queue.CandidateDataset{VersionID: candidateID, Key: "datasets/" + dataset.DatasetID.String() + "/" + candidateID.String() + "/data.parquet"},
		Slots:            []queue.Slot{}, CheckpointPrefix: "checkpoints/" + jobID.String(), StrategyParams: params}
	raw, err := json.Marshal(spec)
	if err != nil || jobspec.Validate(strategy.Schema, raw) != nil {
		return registry.ErrValidation
	}
	jid, _, err := s.Sched.Submit(ctx, q, scheduler.JobRequest{ID: jobID, CreatedBy: r.RequestedBy,
		DedupKey: "unlearn:" + r.ID.String(), Type: "unlearn", Backend: backend, Hardware: strategy.MinHardware,
		Spec: raw, SpecVersion: queue.SpecVersionUnlearnV2, SkipAdmission: true})
	if err != nil {
		return err
	}
	if err := store.SetJobStrategy(ctx, q, jid, strategy.ID); err != nil {
		return err
	}
	if err := store.SetJobRepair(ctx, q, jid, r.ID); err != nil {
		return err
	}
	patch.StrategyID = &strategy.ID
	if err := store.TransitionRepair(ctx, q, r.ID, policy.StPending, policy.StStrategySelected, patch); err != nil {
		return err
	}
	return nil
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
