package repair

import (
	"testing"

	"lethe/control-plane/internal/policy"
	"lethe/control-plane/internal/store"
)

func TestQualitySummaryUsesMeasuredPairedIntervalsAndProbeRates(t *testing.T) {
	metrics := map[string]float64{
		"delta.retain.accuracy": -.01, "delta.retain.accuracy.ci_low": -.015,
		"delta.retain.accuracy.ci_high": -.005, "delta.retain.accuracy.n": 120,
		"gap.holdout.accuracy": -.02, "gap.holdout.accuracy.ci_low": -.04,
		"gap.holdout.accuracy.ci_high": 0, "gap.holdout.accuracy.n": 80,
		"ref.holdout.prediction_divergence": .04, "ref.holdout.prediction_divergence.ci_low": .03,
		"ref.holdout.prediction_divergence.ci_high": .05, "ref.holdout.prediction_divergence.n": 80,
		"base.probe.asr": .8, "base.probe.asr.ci_low": .7, "base.probe.asr.ci_high": .9, "base.probe.asr.n": 80,
		"cand.probe.asr": .2, "cand.probe.asr.ci_low": .1, "cand.probe.asr.ci_high": .3, "cand.probe.asr.n": 80,
		"ref.probe.asr": .1, "ref.probe.asr.ci_low": .05, "ref.probe.asr.ci_high": .15, "ref.probe.asr.n": 80,
		"delta.probe.asr": -.6, "delta.probe.asr.ci_low": -.7, "delta.probe.asr.ci_high": -.5, "delta.probe.asr.n": 80,
		"gap.probe.asr": .1, "gap.probe.asr.ci_low": .05, "gap.probe.asr.ci_high": .15, "gap.probe.asr.n": 80,
	}
	got := qualitySummary(metrics)
	for name, point := range map[string]float64{
		"retain_accuracy_change":            -.01,
		"holdout_accuracy_gap_to_reference": -.02,
		"prediction_divergence":             .04,
		"asr_change":                        -.6,
		"asr_gap_to_reference":              .1,
	} {
		if got[name] == nil || got[name].Point != point {
			t.Fatalf("%s: got %+v, want point %v", name, got[name], point)
		}
	}
	if got["asr_base"].Point != .8 || got["asr_candidate"].Point != .2 || got["asr_reference"].Point != .1 {
		t.Fatalf("probe rates changed: %+v", got)
	}
	if got["retain_accuracy_change"].Low != -.015 || got["retain_accuracy_change"].High != -.005 || got["retain_accuracy_change"].N != 120 {
		t.Fatalf("paired interval lost: %+v", got["retain_accuracy_change"])
	}
}

func TestQualitySummaryOmitsAbsentOrIncompleteMetrics(t *testing.T) {
	got := qualitySummary(map[string]float64{
		"base.probe.asr": .8, "base.probe.asr.ci_low": .7, "base.probe.asr.ci_high": .9,
		"base.probe.asr.n": 80, "cand.probe.asr": .2,
	})
	if len(got) != 0 {
		t.Fatalf("partial probe must not yield a comparison: %+v", got)
	}
}

func TestProbeEvidenceRequiresAttributionBeforeASRCanPass(t *testing.T) {
	precheck := map[string]float64{"influence.probe.asr_delta": 0,
		"influence.probe.asr_delta.ci_low": -.01, "influence.probe.asr_delta.ci_high": .01,
		"influence.probe.asr_delta.n": 100}
	candidate := map[string]float64{"gap.probe.asr": 0,
		"gap.probe.asr.ci_low": -.01, "gap.probe.asr.ci_high": .01,
		"gap.probe.asr.n": 100}
	if got := probeRule(precheck, candidate, 10, .05); got != policy.RuleUnavailable {
		t.Fatalf("unattributed probe read as %s", got)
	}
	precheck["influence.probe.asr_delta.ci_low"] = .2
	precheck["influence.probe.asr_delta.ci_high"] = .4
	precheck["influence.probe.asr_delta"] = .3
	if got := probeRule(precheck, candidate, 10, .05); got != policy.RulePass {
		t.Fatalf("attributed probe read as %s", got)
	}
}

func TestQualitySummaryShowsSignedMembershipBesideHoldoutRate(t *testing.T) {
	metrics := map[string]float64{}
	for name, point := range map[string]float64{"cand.forget.mia_advantage": -.2, "cand.holdout.member_rate": .7} {
		metrics[name], metrics[name+".ci_low"], metrics[name+".ci_high"], metrics[name+".n"] = point, point-.05, point+.05, 100
	}
	got := qualitySummary(metrics)
	if got["mia_advantage"] == nil || got["holdout_member_rate"] == nil ||
		got["mia_advantage"].Point != -.2 || got["holdout_member_rate"].Point != .7 {
		t.Fatalf("membership context absent: %+v", got)
	}
}

func TestPrecheckReferenceStatusShowsUnavailableRetrain(t *testing.T) {
	if got := precheckReferenceStatus(map[string]float64{"counts.in_train": 20}); got != "unavailable" {
		t.Fatalf("got %s", got)
	}
	if got := precheckReferenceStatus(map[string]float64{"counts.in_train": 0}); got != "not_applicable" {
		t.Fatalf("got %s", got)
	}
	if got := precheckReferenceStatus(map[string]float64{"counts.in_train": 20,
		"influence.holdout.prediction_divergence": .1, "influence.holdout.prediction_divergence.ci_low": .05,
		"influence.holdout.prediction_divergence.ci_high": .15, "influence.holdout.prediction_divergence.n": 100}); got != "available" {
		t.Fatalf("got %s", got)
	}
}

func TestPrecheckRejectsMalformedPairedReferenceMetric(t *testing.T) {
	submitted := 20
	r := store.Repair{Submitted: &submitted}
	m := map[string]float64{"counts.submitted": 20, "counts.matched": 20, "counts.in_train": 20,
		"counts.unknown": 0, "counts.already_forgotten": 0}
	for _, name := range []string{"influence.loss_gap", "influence.mia_advantage"} {
		m[name], m[name+".ci_low"], m[name+".ci_high"], m[name+".n"] = 0, -.01, .01, 20
	}
	m["influence.holdout.prediction_divergence"] = 4
	m["influence.holdout.prediction_divergence.ci_low"] = 3
	m["influence.holdout.prediction_divergence.ci_high"] = 5
	m["influence.holdout.prediction_divergence.n"] = 20
	if precheckMetricsValid(r, m) == nil {
		t.Fatal("out-of-range reference evidence accepted")
	}
}

func TestPrecheckAcceptsBackdoorProbeWithNoEligibleHoldoutRows(t *testing.T) {
	submitted := 20
	category := policy.JustificationBackdoor
	r := store.Repair{Submitted: &submitted, Justification: &category}
	m := map[string]float64{"counts.submitted": 20, "counts.matched": 20, "counts.in_train": 20,
		"counts.unknown": 0, "counts.already_forgotten": 0, "counts.probe_eligible": 0}
	for _, name := range []string{"influence.loss_gap", "influence.mia_advantage"} {
		m[name], m[name+".ci_low"], m[name+".ci_high"], m[name+".n"] = 0, -.01, .01, 20
	}
	if err := precheckMetricsValid(r, m); err != nil {
		t.Fatalf("zero eligible probes should be inconclusive: %v", err)
	}
}
