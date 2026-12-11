package policy

import (
	"errors"
	"testing"

	"github.com/google/uuid"
)

func ip(n int) *int { return &n }

func TestRepairTransitions_ExhaustiveTable(t *testing.T) {
	legal := map[[2]string]bool{}
	for from, tos := range repairAllowed {
		for _, to := range tos {
			legal[[2]string{from, to}] = true
		}
	}
	for _, from := range AllRepairStatuses {
		for _, to := range AllRepairStatuses {
			if got := CanRepair(from, to); got != legal[[2]string{from, to}] {
				t.Errorf("%s→%s: got %v", from, to, got)
			}
		}
	}
	for _, s := range []string{StCompleted, StRejected, StCancelled, StInfeasible, StFailed} {
		if ActiveRepair(s) {
			t.Errorf("terminal %s must not be active", s)
		}
		for _, to := range AllRepairStatuses {
			if CanRepair(s, to) {
				t.Errorf("terminal %s must not move to %s", s, to)
			}
		}
	}
}

func TestDecidePlan(t *testing.T) {
	base := PlanInput{Strategy: "sisa", ManifestExact: true, Required: RequireAny, Path: "sisa_unlearn", Forgotten: 3}
	cases := []struct {
		name string
		mut  func(*PlanInput)
		out  Outcome
		code string
		g    Guarantee
		err  error
	}{
		{"exact path allowed", func(*PlanInput) {}, Allow, "", Exact, nil},
		{"partial unknown still allowed", func(p *PlanInput) { p.Unknown = 5 }, Allow, "", Exact, nil},
		{"all unknown infeasible", func(p *PlanInput) { p.Forgotten, p.Unknown = 0, 4 }, Infeasible, CodeNoMatching, "", nil},
		{"all already forgotten infeasible", func(p *PlanInput) { p.Forgotten, p.AlreadyForgotten = 0, 2 }, Infeasible, CodeAlreadyForgotten, "", nil},
		{"unknown path denied", func(p *PlanInput) { p.Path = "fine_tune" }, Deny, CodePathNotAllowed, "", nil},
		{"manifest not exact + exact required denied", func(p *PlanInput) { p.ManifestExact, p.Required = false, RequireExact }, Deny, CodeGuaranteeUnmet, "", nil},
		{"manifest not exact + any → approximate", func(p *PlanInput) { p.ManifestExact = false }, Allow, "", Approximate, nil},
		{"unknown strategy indeterminate", func(p *PlanInput) { p.Strategy = "nope" }, "", "", "", ErrIndeterminate},
		{"unknown required indeterminate", func(p *PlanInput) { p.Required = "maybe" }, "", "", "", ErrIndeterminate},
		{"negative count indeterminate", func(p *PlanInput) { p.Unknown = -1 }, "", "", "", ErrIndeterminate},
	}
	for _, c := range cases {
		in := base
		c.mut(&in)
		d, err := DecidePlan(in)
		if !errors.Is(err, c.err) || (err == nil && (d.Outcome != c.out || d.Code != c.code || d.Guarantee != c.g)) {
			t.Errorf("%s: got %+v, %v", c.name, d, err)
		}
	}
}

func TestDeriveGuarantee_NeverUpgraded(t *testing.T) {
	ok := func() Guarantee { return DeriveGuarantee("sisa", true, "sisa_unlearn", "sisa_unlearn", true, true) }
	if ok() != Exact {
		t.Fatal("all four conditions hold → exact")
	}
	for name, g := range map[string]Guarantee{
		"manifest not exact":   DeriveGuarantee("sisa", false, "sisa_unlearn", "sisa_unlearn", true, true),
		"path differs":         DeriveGuarantee("sisa", true, "sisa_unlearn", "other", true, true),
		"planned differs":      DeriveGuarantee("sisa", true, "other", "sisa_unlearn", true, true),
		"plan not allowed":     DeriveGuarantee("sisa", true, "sisa_unlearn", "sisa_unlearn", false, true),
		"exclusion unverified": DeriveGuarantee("sisa", true, "sisa_unlearn", "sisa_unlearn", true, false),
		"unknown strategy":     DeriveGuarantee("zzz", true, "sisa_unlearn", "sisa_unlearn", true, true),
	} {
		if g != Approximate {
			t.Errorf("%s must be approximate, got %s", name, g)
		}
	}
}

func TestRollbackSafe_FailsClosed(t *testing.T) {
	if err := RollbackSafe(ip(1), ip(1)); err != nil {
		t.Fatal(err)
	}
	if !errors.Is(RollbackSafe(ip(0), ip(1)), ErrDenied) {
		t.Fatal("mismatch must deny")
	}
	if !errors.Is(RollbackSafe(nil, ip(1)), ErrIndeterminate) || !errors.Is(RollbackSafe(ip(1), nil), ErrIndeterminate) {
		t.Fatal("missing value must deny")
	}
}

func TestCheckApproval(t *testing.T) {
	req, adm, v1, v2 := uuid.New(), uuid.New(), uuid.New(), uuid.New()
	exact := "exact"
	approx := "approximate"
	ok := ApprovalInput{Status: StPendingApproval, Type: "forget", Required: RequireAny, Guarantee: &exact,
		Requester: req, Approver: adm, CurrentVersion: &v1, BaseVersion: &v1, HasCandidate: true}
	cases := []struct {
		name string
		mut  func(*ApprovalInput)
		err  error
	}{
		{"happy path", func(*ApprovalInput) {}, nil},
		{"self approval", func(i *ApprovalInput) { i.Approver = req }, ErrSelfApproval},
		{"base moved", func(i *ApprovalInput) { i.CurrentVersion = &v2 }, ErrBaseMoved},
		{"not pending", func(i *ApprovalInput) { i.Status = StCompleted }, ErrNotPending},
		{"cancelled", func(i *ApprovalInput) { i.Status = StCancelled }, ErrNotPending},
		{"nil approver", func(i *ApprovalInput) { i.Approver = uuid.Nil }, ErrIndeterminate},
		{"missing current", func(i *ApprovalInput) { i.CurrentVersion = nil }, ErrIndeterminate},
		{"no candidate", func(i *ApprovalInput) { i.HasCandidate = false }, ErrIndeterminate},
		{"missing guarantee", func(i *ApprovalInput) { i.Guarantee = nil }, ErrIndeterminate},
		{"unknown guarantee", func(i *ApprovalInput) { s := "perfect"; i.Guarantee = &s }, ErrIndeterminate},
		{"exact required, approximate stored", func(i *ApprovalInput) { i.Required, i.Guarantee = RequireExact, &approx }, ErrDenied},
		{"unknown required", func(i *ApprovalInput) { i.Required = "x" }, ErrIndeterminate},
		{"unknown type", func(i *ApprovalInput) { i.Type = "drift" }, ErrIndeterminate},
		{"rollback ok", func(i *ApprovalInput) { i.Type, i.TargetSeq, i.HeadSeq = "rollback", ip(2), ip(2) }, nil},
		{"rollback seq mismatch", func(i *ApprovalInput) { i.Type, i.TargetSeq, i.HeadSeq = "rollback", ip(1), ip(2) }, ErrDenied},
		{"rollback seq missing", func(i *ApprovalInput) { i.Type, i.TargetSeq = "rollback", ip(1) }, ErrIndeterminate},
	}
	for _, c := range cases {
		in := ok
		c.mut(&in)
		if err := CheckApproval(in); !errors.Is(err, c.err) {
			t.Errorf("%s: got %v want %v", c.name, err, c.err)
		}
	}
}

func TestSelectStrategy(t *testing.T) {
	a, b := Candidate{ID: uuid.New(), Name: "sisa", Version: "1.1.0", Exact: true}, Candidate{ID: uuid.New(), Name: "sisa", Version: "1.2.0", Exact: true}
	old := Candidate{ID: uuid.New(), Name: "sisa", Version: "1.0.0", Exact: true}
	fuzzy := Candidate{ID: uuid.New(), Name: "sisa", Version: "1.3.0", Exact: false}
	if c, err := SelectStrategy([]Candidate{old, a, b, fuzzy}, RequireAny); err != nil || c.ID != b.ID {
		t.Fatalf("want highest exact capable version, got %+v %v", c, err)
	}
	if _, err := SelectStrategy([]Candidate{old}, RequireAny); !errors.Is(err, ErrNoStrategy) {
		t.Fatal("1.0.0 cannot unlearn")
	}
	if _, err := SelectStrategy([]Candidate{fuzzy}, RequireExact); !errors.Is(err, ErrNoStrategy) {
		t.Fatal("exact required excludes approximate strategies")
	}
	if _, err := SelectStrategy(nil, "weird"); !errors.Is(err, ErrIndeterminate) {
		t.Fatal("unknown required must be indeterminate")
	}
}

func TestParseVersion(t *testing.T) {
	for in, want := range map[string]bool{"1.1.0": true, "0.0.0": true, "1.1": false, "1.1.0.0": false, "a.b.c": false, "": false, "1..0": false, "12345.0.0": false} {
		if _, ok := ParseVersion(in); ok != want {
			t.Errorf("%q: got %v", in, ok)
		}
	}
}

func TestAdvise_MissingMetricsNeverPass(t *testing.T) {
	for _, a := range Advise(map[string]float64{}, DefaultThresholds()) {
		if a.Available || a.Pass {
			t.Errorf("%s must be unavailable and not pass", a.Name)
		}
	}
	m := map[string]float64{"base_retain_acc": 0.95, "retain_acc": 0.94, "forget_acc": 0.80, "mia_advantage": 0.02}
	got := map[string]Advisory{}
	for _, a := range Advise(m, DefaultThresholds()) {
		got[a.Name] = a
	}
	if !got["retain_acc_drop_pts"].Pass || got["forget_vs_reference_gap_pts"].Pass || !got["mia_advantage_pts"].Pass {
		t.Errorf("unexpected advisories: %+v", got)
	}
}

// withPathTable temporarily extends the platform table to exercise approximate-class paths (ADR-0004 §1).
func withPathTable(t *testing.T, name string, paths map[string]Guarantee) {
	t.Helper()
	prev, had := unlearnStrategies[name]
	unlearnStrategies[name] = unlearnSpec{paths: paths, minVer: [3]int{1, 0, 0}}
	t.Cleanup(func() {
		if had {
			unlearnStrategies[name] = prev
			return
		}
		delete(unlearnStrategies, name)
	})
}

func TestApproximatePath_NeverMeetsExactRequirement(t *testing.T) {
	withPathTable(t, "fallbacky", map[string]Guarantee{"fast_path": Approximate, "full_path": Exact})
	in := PlanInput{Strategy: "fallbacky", ManifestExact: true, Required: RequireAny, Path: "fast_path", Forgotten: 1}
	d, err := DecidePlan(in)
	if err != nil || d.Outcome != Allow || d.Guarantee != Approximate {
		t.Fatalf("approximate path under any: %+v %v", d, err)
	}
	in.Required = RequireExact
	if d, err = DecidePlan(in); err != nil || d.Outcome != Deny || d.Code != CodeGuaranteeUnmet {
		t.Fatalf("approximate path must not satisfy exact: %+v %v", d, err)
	}
	in.Path = "full_path"
	if d, err = DecidePlan(in); err != nil || d.Outcome != Allow || d.Guarantee != Exact {
		t.Fatalf("exact-class path with exact manifest: %+v %v", d, err)
	}
	if DeriveGuarantee("fallbacky", true, "fast_path", "fast_path", true, true) != Approximate {
		t.Fatal("approximate-class path must derive approximate")
	}
	if DeriveGuarantee("fallbacky", true, "full_path", "fast_path", true, true) != Approximate {
		t.Fatal("fallback after an exact plan must derive approximate")
	}
}

func TestStubStrategies_NotUnlearnCapable(t *testing.T) {
	for _, n := range []string{"fine_tune", "full_retrain"} {
		if SupportsUnlearn(n, "0.1.0") {
			t.Errorf("%s has no path-table entry and must not be selectable", n)
		}
		if _, err := DecidePlan(PlanInput{Strategy: n, Required: RequireAny, Path: "x", Forgotten: 1}); !errors.Is(err, ErrIndeterminate) {
			t.Errorf("%s: unknown strategy must be indeterminate, got %v", n, err)
		}
	}
	for name, path := range map[string]string{"gradient_reversal": "gradient_reversal", "fisher_diag": "fisher_diag", "nb_decrement": "nb_decrement"} {
		if !SupportsUnlearn(name, "1.0.0") {
			t.Errorf("%s 1.0.0 must be selectable", name)
		}
		if d, err := DecidePlan(PlanInput{Strategy: name, Required: RequireAny, Path: path, Forgotten: 1}); err != nil || d.Guarantee != Approximate {
			t.Errorf("%s must remain approximate: %+v %v", name, d, err)
		}
	}
	if d, err := DecidePlan(PlanInput{Strategy: "sisa", ManifestExact: true, Required: RequireAny, Path: "nope", Forgotten: 1}); err != nil || d.Code != CodePathNotAllowed {
		t.Fatalf("unknown path on known strategy: %+v %v", d, err)
	}
}

func TestSupportsTrain_OnlyAllowlistedStrategies(t *testing.T) {
	if !SupportsTrain("sisa", "1.1.0") {
		t.Fatal("sisa must support train")
	}
	for _, n := range []string{"gradient_reversal", "fine_tune", "full_retrain", "unknown"} {
		if SupportsTrain(n, "0.1.0") || SupportsTrain(n, "9.9.9") {
			t.Errorf("%s must not be train-capable", n)
		}
	}
	if SupportsTrain("sisa", "not-a-version") {
		t.Fatal("unparseable version must fail closed")
	}
}
