package repair

import (
	"context"
	"encoding/json"
	"fmt"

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

// Evidence assembles the allowlisted decision report from immutable rows and aggregate metrics only.
func (s *Service) Evidence(ctx context.Context, a registry.Actor, id uuid.UUID) (map[string]any, error) {
	if !a.AtLeast("operator") {
		return nil, registry.ErrForbidden
	}
	return s.buildEvidence(ctx, s.DB.Pool(), id)
}

// buildEvidence reads through q so approval snapshots the rows visible in its transaction.
func (s *Service) buildEvidence(ctx context.Context, q store.Q, id uuid.UUID) (map[string]any, error) {
	chain, err := store.RepairChain(ctx, q, id)
	if err != nil {
		return nil, err
	}
	var selected store.Repair
	for _, item := range chain {
		if item.ID == id {
			selected = item
			break
		}
	}
	model, err := store.GetModel(ctx, q, selected.TargetModelID)
	if err != nil {
		return nil, err
	}
	precheckID := chain[0].ID
	precheck, err := store.RepairMetricsByKind(ctx, q, precheckID, "influence_precheck")
	if err != nil {
		return nil, err
	}
	candidate, err := store.RepairMetricsByKind(ctx, q, id, "candidate")
	if err != nil {
		return nil, err
	}
	profileRaw, seed, err := store.RepairEvaluationProfile(ctx, q, id)
	if err != nil && selected.RetryOf != nil {
		profileRaw, seed, err = store.RepairEvaluationProfile(ctx, q, precheckID)
	}
	if err != nil {
		return nil, err
	}
	var profile map[string]any
	if err := json.Unmarshal(profileRaw, &profile); err != nil {
		return nil, err
	}
	profile["evaluation_seed"] = seed
	var validation any
	if selected.BaseDatasetVersionID != nil {
		dataset, err := store.GetDatasetVersion(ctx, q, *selected.BaseDatasetVersionID)
		if err != nil {
			return nil, err
		}
		_ = json.Unmarshal(dataset.ValidationSummary, &validation)
	}
	attempts := make([]map[string]any, 0, len(chain))
	for _, item := range chain {
		entry := map[string]any{"id": item.ID, "attempt_no": item.AttemptNo, "status": item.Status,
			"guarantee": item.Guarantee, "candidate_model_version_id": item.CandidateModelID}
		if item.StrategyID != nil {
			name, version, err := store.StrategyIdentity(ctx, q, *item.StrategyID)
			if err != nil {
				return nil, err
			}
			entry["strategy"] = map[string]any{"name": name, "version": version}
		}
		attempts = append(attempts, entry)
	}
	comparison := make([]map[string]any, 0, 6)
	for _, setName := range []string{"forget", "retain", "holdout"} {
		for _, metric := range []string{"accuracy", "log_loss"} {
			comparison = append(comparison, comparisonRow(candidate, setName, metric))
		}
	}
	ruleState := policy.RuleUnavailable
	if value, ok := evidenceInterval(candidate, "delta.retain.accuracy"); ok {
		ruleState = policy.HigherAtLeast(&value, -profileFloat(profile, "retain_drop_max"), profileInt(profile, "min_forget_n"))
	}
	risks := []string{"weak_mia_signal", "holdout_proxy", "reference_not_proof", "source_data_not_purged", "backups_not_purged"}
	if selected.Guarantee != nil && *selected.Guarantee == string(policy.Approximate) {
		risks = append(risks, "approximate_guarantee")
	}
	if selected.PrecheckOutcome != nil && *selected.PrecheckOutcome == policy.OutcomeInconclusive {
		risks = append(risks, "low_evidence")
	}
	if len(chain) > 1 {
		risks = append(risks, "operator_tuning_possible")
	}
	statement := "Candidate evaluation is pending; source data not purged."
	if selected.CandidateModelID != nil && selected.Guarantee != nil {
		statement = fmt.Sprintf("Influence removed from version %s with guarantee %s; source data not purged.", *selected.CandidateModelID, *selected.Guarantee)
	}
	rules := []map[string]any{
		{"id": "required_guarantee", "kind": "hard", "state": guaranteeRule(selected), "threshold": selected.RequiredGuarantee},
		{"id": "evidence_sufficient", "kind": "hard", "state": evidenceRule(candidate, profileInt(profile, "min_forget_n"))},
		{"id": "retain_regression", "kind": "hard", "state": ruleState, "threshold": -profileFloat(profile, "retain_drop_max")},
		intervalRule("forget_holdout_gap", "advisory", candidate, "cand.holdout.acc_gap", .05, profileInt(profile, "min_forget_n")),
		intervalRule("mia_advantage", "advisory", candidate, "cand.forget.mia_advantage", .05, profileInt(profile, "min_forget_n")),
		intervalRule("reference_divergence", "advisory", candidate, "ref.holdout.prediction_divergence", .05, profileInt(profile, "min_forget_n")),
	}
	if referenceASR, ok := evidenceInterval(candidate, "ref.probe.asr"); ok {
		rules = append(rules, intervalRule("attack_success_rate", "advisory", candidate, "cand.probe.asr",
			max(.05, referenceASR.Point+.05), profileInt(profile, "min_forget_n")))
	}
	return map[string]any{
		"repair": map[string]any{"id": selected.ID, "type": selected.Type, "status": selected.Status, "attempt_no": selected.AttemptNo,
			"attempts_total": len(chain), "justification_category": selected.Justification, "required_guarantee": selected.RequiredGuarantee,
			"created_at": selected.CreatedAt, "requested_by": selected.RequestedBy},
		"model": map[string]any{"base_model_version_id": selected.BaseModelVersionID, "candidate_model_version_id": selected.CandidateModelID,
			"template_name": model.TemplateName, "template_version": model.TemplateVersion, "training_mode": model.TrainingMode},
		"dataset": map[string]any{"base_dataset_version_id": selected.BaseDatasetVersionID, "candidate_dataset_version_id": selected.CandidateDatasetID,
			"validation_summary": validation},
		"forget_set": map[string]any{"submitted": selected.Submitted, "in_train": selected.Forgotten, "unknown": selected.Unknown,
			"already_forgotten": selected.AlreadyForgotten},
		"profile": profile, "influence_precheck": map[string]any{"outcome": selected.PrecheckOutcome, "metrics": precheck},
		"candidate":  map[string]any{"strategy_params": json.RawMessage(selected.StrategyParams), "guarantee": selected.Guarantee, "path_taken": selected.PathTaken},
		"reference":  map[string]any{"status": referenceStatus(candidate), "caveat": "Reference retrain is a comparison, not proof of forgetting."},
		"comparison": comparison, "rules": rules,
		"residual_risk": risks, "attempts": attempts, "statement": statement,
	}, nil
}

func guaranteeRule(r store.Repair) string {
	if r.RequiredGuarantee != policy.RequireExact {
		return policy.RulePass
	}
	if r.Guarantee != nil && *r.Guarantee == string(policy.Exact) {
		return policy.RulePass
	}
	return policy.RuleFail
}

func evidenceRule(metrics map[string]float64, minN int) string {
	if interval, ok := evidenceInterval(metrics, "delta.retain.accuracy"); ok && interval.N >= minN {
		return policy.RulePass
	}
	return policy.RuleUnavailable
}

func intervalRule(id, kind string, metrics map[string]float64, name string, threshold float64, minN int) map[string]any {
	interval, ok := evidenceInterval(metrics, name)
	state := policy.RuleUnavailable
	var observed any
	if ok {
		state = policy.LowerAtMost(&interval, threshold, minN)
		observed = map[string]any{"point": interval.Point, "ci_low": interval.Low, "ci_high": interval.High, "n": interval.N}
	}
	return map[string]any{"id": id, "kind": kind, "state": state, "observed": observed, "threshold": threshold}
}

func evidenceInterval(metrics map[string]float64, name string) (policy.Interval, bool) {
	point, a := metrics[name]
	low, b := metrics[name+".ci_low"]
	high, c := metrics[name+".ci_high"]
	n, d := metrics[name+".n"]
	return policy.Interval{Point: point, Low: low, High: high, N: int(n)}, a && b && c && d
}

func comparisonRow(metrics map[string]float64, setName, metric string) map[string]any {
	row := map[string]any{"set": setName, "metric": metric}
	for _, subject := range []string{"base", "cand", "ref", "delta", "gap"} {
		if value, ok := evidenceInterval(metrics, subject+"."+setName+"."+metric); ok {
			row[subject] = map[string]any{"point": value.Point, "ci_low": value.Low, "ci_high": value.High, "n": value.N}
		}
	}
	return row
}

func profileFloat(profile map[string]any, name string) float64 {
	value, _ := profile[name].(float64)
	return value
}

func profileInt(profile map[string]any, name string) int { return int(profileFloat(profile, name)) }

func referenceStatus(metrics map[string]float64) string {
	if _, ok := metrics["ref.holdout.accuracy"]; ok {
		return "available"
	}
	return "unavailable"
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
