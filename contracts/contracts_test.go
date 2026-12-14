package contracts

import (
	"math"
	"testing"
)

func good() map[string]float64 {
	return map[string]float64{"forget_acc": 0.1, "base_forget_acc": 0.9, "retain_acc": 0.95, "base_retain_acc": 0.96,
		"mia_advantage": 0.02, "base_mia_advantage": 0.2, "forgotten_rows": 3, "retained_rows": 197}
}

func TestCheckEvalMetrics(t *testing.T) {
	e, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if err := e.CheckEvalMetrics(good()); err != nil {
		t.Fatalf("honest metrics rejected: %v", err)
	}
	cases := map[string]func(map[string]float64){
		"accuracy above 1":        func(m map[string]float64) { m["forget_acc"] = 20 },
		"negative accuracy":       func(m map[string]float64) { m["retain_acc"] = -4 },
		"negative mia":            func(m map[string]float64) { m["mia_advantage"] = -100 },
		"mia above 0.5":           func(m map[string]float64) { m["mia_advantage"] = 0.7 },
		"negative rows":           func(m map[string]float64) { m["forgotten_rows"] = -1 },
		"fractional rows":         func(m map[string]float64) { m["retained_rows"] = 2.5 },
		"NaN":                     func(m map[string]float64) { m["forget_acc"] = math.NaN() },
		"Inf":                     func(m map[string]float64) { m["retain_acc"] = math.Inf(1) },
		"missing metric":          func(m map[string]float64) { delete(m, "retain_acc") },
		"unexpected extra metric": func(m map[string]float64) { m["surprise"] = 1 },
	}
	for name, mut := range cases {
		m := good()
		mut(m)
		if e.CheckEvalMetrics(m) == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestCheckEvalMetrics_NoTableFailsClosed(t *testing.T) {
	if (Enums{}).CheckEvalMetrics(good()) == nil {
		t.Fatal("an empty catalogue must reject everything")
	}
}

func TestEvidenceCatalogueAcceptsSignedMembershipAndHoldoutRate(t *testing.T) {
	c, err := Metrics()
	if err != nil {
		t.Fatal(err)
	}
	m := map[string]float64{}
	for _, name := range []string{"base.retain.accuracy", "cand.retain.accuracy", "ref.retain.accuracy",
		"delta.retain.accuracy", "ref.holdout.prediction_divergence", "cand.forget.mia_advantage",
		"cand.holdout.member_rate"} {
		m[name], m[name+".ci_low"], m[name+".ci_high"], m[name+".n"] = .1, .05, .15, 100
	}
	m["cand.forget.mia_advantage"] = -.2
	m["cand.forget.mia_advantage.ci_low"] = -.3
	m["cand.forget.mia_advantage.ci_high"] = -.1
	if err := c.CheckEvidenceMetrics(m); err != nil {
		t.Fatalf("signed evidence rejected: %v", err)
	}
}

func TestWorkerFailCodes_Retryability(t *testing.T) {
	e, err := Default()
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]bool{"internal": true, "artifact_corrupt": false, "unsupported": false, "invalid_result": false, "max_runtime_exceeded": false}
	if len(e.WorkerFail) != len(want) {
		t.Fatalf("catalogue has %d codes, want %d", len(e.WorkerFail), len(want))
	}
	for code, retry := range want {
		if got, ok := e.WorkerFail[code]; !ok || got.Retryable != retry {
			t.Errorf("%s: got %+v ok=%v, want retryable=%v", code, got, ok, retry)
		}
	}
}
