package policy

import (
	"math"
	"testing"
)

func evalFixture(low, delta, high float64) *DriftEval {
	return &DriftEval{N: 200, CurrentAcc: .70, HasRollback: true, RollbackAcc: .70 + delta, DeltaLow: low, Delta: delta, DeltaHigh: high}
}

func TestDecideDrift_Table(t *testing.T) {
	cases := []struct {
		name   string
		in     DriftInput
		rec    string
		basis  string
		regr   bool
		create bool
	}{
		{"no signal", DriftInput{Eval: evalFixture(-.02, 0, .02), TargetExists: true, TargetFresh: true}, RecNone, BasisLabelled, false, false},
		{"unlabelled, no signal", DriftInput{TargetExists: true, TargetFresh: true}, RecNone, BasisCovariateOnly, false, false},
		{"unlabelled KS drift with a safe target keeps the base-spec proposal", DriftInput{KSTriggered: true, TargetExists: true, TargetFresh: true}, RecRollback, BasisCovariateOnly, false, true},
		{"unlabelled KS drift without a safe target is review", DriftInput{KSTriggered: true, TargetFresh: true}, RecReview, BasisCovariateOnly, false, false},
		{"KS drift but target not better: rolling back is unsupported", DriftInput{KSTriggered: true, Eval: evalFixture(-.03, .01, .05), TargetExists: true, TargetFresh: true}, RecReview, BasisLabelled, false, false},
		{"KS drift and target worse: review", DriftInput{KSTriggered: true, Eval: evalFixture(-.2, -.1, -.01), TargetExists: true, TargetFresh: true}, RecReview, BasisLabelled, false, false},
		{"KS drift and target measurably better: rollback", DriftInput{KSTriggered: true, Eval: evalFixture(.02, .08, .14), TargetExists: true, TargetFresh: true}, RecRollback, BasisLabelled, true, true},
		{"regression without KS drift: rollback", DriftInput{Eval: evalFixture(.02, .08, .14), TargetExists: true, TargetFresh: true}, RecRollback, BasisLabelled, true, true},
		{"regression but stale target: review", DriftInput{Eval: evalFixture(.02, .08, .14), TargetExists: true}, RecReview, BasisLabelled, true, false},
		{"regression but no safe target: review", DriftInput{Eval: evalFixture(.02, .08, .14), TargetFresh: true}, RecReview, BasisLabelled, true, false},
		{"rollback already open: recommended, not duplicated", DriftInput{KSTriggered: true, OpenRepair: true, TargetExists: true, TargetFresh: true}, RecRollback, BasisCovariateOnly, false, false},
		{"labelled batch too small is covariate-only", DriftInput{KSTriggered: true, Eval: &DriftEval{N: 10, HasRollback: true, CurrentAcc: .5, RollbackAcc: .9, Delta: .4, DeltaLow: .3, DeltaHigh: .5}, TargetExists: true, TargetFresh: true}, RecRollback, BasisCovariateOnly, false, true},
	}
	for _, c := range cases {
		got := DecideDrift(c.in)
		if got.Recommendation != c.rec || got.Basis != c.basis || got.Regression != c.regr || got.CreateRepair != c.create {
			t.Errorf("%s: got %+v, want rec=%s basis=%s regression=%v create=%v", c.name, got, c.rec, c.basis, c.regr, c.create)
		}
	}
}

func TestDecideDrift_LabelledEvidenceThatIsUnusableNeverRollsBack(t *testing.T) {
	bad := []*DriftEval{
		{N: 200, CurrentAcc: .7, HasRollback: false},
		{N: 200, CurrentAcc: math.NaN(), HasRollback: true, RollbackAcc: .8, Delta: .1, DeltaLow: .05, DeltaHigh: .15},
		{N: 200, CurrentAcc: .7, HasRollback: true, RollbackAcc: 1.4, Delta: .1, DeltaLow: .05, DeltaHigh: .15},
		{N: 200, CurrentAcc: .7, HasRollback: true, RollbackAcc: .8, Delta: .1, DeltaLow: .2, DeltaHigh: .1}, // inverted interval
		{N: 200, CurrentAcc: .7, HasRollback: true, RollbackAcc: .8, Delta: .1, DeltaLow: .05, DeltaHigh: math.Inf(1)},
		{N: 200, CurrentAcc: .7, HasRollback: true, RollbackAcc: .8, Delta: .1, DeltaLow: -2, DeltaHigh: .1},
	}
	for i, e := range bad {
		got := DecideDrift(DriftInput{KSTriggered: true, Eval: e, TargetExists: true, TargetFresh: true})
		if got.CreateRepair || got.Recommendation == RecRollback || got.Regression {
			t.Errorf("case %d: unusable evidence must never produce a rollback, got %+v", i, got)
		}
	}
}

// The central invariant (ADR-0015): whatever the inputs, the only possible outcome is a rollback proposal.
// A repair is created only for a recommended, safe, fresh target and never when one is already open.
func TestDecideDrift_ExhaustivelyOnlyProposesAFreshSafeRollback(t *testing.T) {
	evals := []*DriftEval{nil, evalFixture(-.1, -.05, 0), evalFixture(-.02, .03, .08), evalFixture(.02, .08, .14), {N: 5, HasRollback: true, CurrentAcc: .5, RollbackAcc: .9, Delta: .4, DeltaLow: .3, DeltaHigh: .5}}
	bools := []bool{false, true}
	n := 0
	for _, ks := range bools {
		for _, e := range evals {
			for _, exists := range bools {
				for _, fresh := range bools {
					for _, open := range bools {
						n++
						got := DecideDrift(DriftInput{KSTriggered: ks, Eval: e, TargetExists: exists, TargetFresh: fresh, OpenRepair: open})
						switch got.Recommendation {
						case RecNone, RecReview, RecRollback:
						default:
							t.Fatalf("closed enum violated: %q", got.Recommendation)
						}
						if got.CreateRepair && (got.Recommendation != RecRollback || !exists || !fresh || open) {
							t.Fatalf("repair created outside its preconditions: ks=%v eval=%v exists=%v fresh=%v open=%v -> %+v", ks, e, exists, fresh, open, got)
						}
						if got.Recommendation == RecNone && (ks || got.Regression) {
							t.Fatalf("a signal must never be silently dropped: %+v", got)
						}
						if got.Recommendation == RecRollback && (!exists || !fresh) {
							t.Fatalf("rollback recommended without a safe fresh target: %+v", got)
						}
					}
				}
			}
		}
	}
	if n != 2*5*2*2*2 {
		t.Fatalf("enumeration incomplete: %d", n)
	}
}

func fp(v float64) *float64 { return &v }

func TestWilsonUpper(t *testing.T) {
	// reference values of the Wilson score interval (z = 1.959964): 80/100 -> upper ~0.8667; 100/100 -> 1; 0/50 -> ~0.0713
	for _, c := range []struct {
		acc float64
		n   int
		up  float64
	}{{.8, 100, .8667}, {1, 100, 1}, {0, 50, .0713}, {.5, 400, .5489}} {
		if got := WilsonUpper(c.acc, c.n); math.Abs(got-c.up) > 5e-4 {
			t.Errorf("WilsonUpper(%v,%d)=%v want %v", c.acc, c.n, got, c.up)
		}
	}
	for _, bad := range [][2]float64{{.5, 0}, {-.1, 10}, {1.1, 10}, {math.NaN(), 10}} {
		if !math.IsNaN(WilsonUpper(bad[0], int(bad[1]))) {
			t.Errorf("invalid input %v must give NaN", bad)
		}
	}
	if WilsonUpper(.7, 1000) >= WilsonUpper(.7, 50) {
		t.Error("more samples must tighten the interval")
	}
}

func TestDecideDrift_BaselineDegradationIsASignalButNeverARollbackReason(t *testing.T) {
	base := func(acc float64, baseline *float64, target, fresh bool, e *DriftEval) DriftDecision {
		if e == nil {
			e = &DriftEval{N: 400, CurrentAcc: acc}
		}
		return DecideDrift(DriftInput{Eval: e, TargetExists: target, TargetFresh: fresh, BaselineAcc: baseline})
	}
	// accuracy 0.62 over 400 rows against a 0.95 baseline: degraded; with no KS drift and no better target -> review only
	if got := base(.62, fp(.95), true, true, nil); !got.Degraded || got.Recommendation != RecReview || got.CreateRepair {
		t.Fatalf("degraded without a better target must be review with no repair: %+v", got)
	}
	// degradation without any safe target is still review
	if got := base(.62, fp(.95), false, false, nil); !got.Degraded || got.Recommendation != RecReview || got.CreateRepair {
		t.Fatalf("%+v", got)
	}
	// no baseline: no signal from this source
	if got := base(.62, nil, true, true, nil); got.Degraded || got.Recommendation != RecNone {
		t.Fatalf("no baseline must not flag: %+v", got)
	}
	// within the margin: not degraded
	if got := base(.93, fp(.95), true, true, nil); got.Degraded || got.Recommendation != RecNone {
		t.Fatalf("a small difference must not flag: %+v", got)
	}
	// a tiny batch is not labelled evidence, so it cannot flag
	if got := DecideDrift(DriftInput{Eval: &DriftEval{N: 10, CurrentAcc: .1}, BaselineAcc: fp(.95), TargetExists: true, TargetFresh: true}); got.Degraded {
		t.Fatalf("a small batch must not flag: %+v", got)
	}
	// degraded AND the target measurably better: the paired comparison, not the baseline, is what justifies rollback
	better := &DriftEval{N: 400, CurrentAcc: .62, HasRollback: true, RollbackAcc: .9, Delta: .28, DeltaLow: .2, DeltaHigh: .36}
	if got := base(.62, fp(.95), true, true, better); got.Recommendation != RecRollback || !got.Degraded || !got.Regression || !got.CreateRepair {
		t.Fatalf("%+v", got)
	}
	// invalid baselines never flag
	for _, bad := range []float64{math.NaN(), math.Inf(1), -.2, 1.5} {
		if got := base(.1, fp(bad), true, true, nil); got.Degraded {
			t.Fatalf("invalid baseline %v must not flag", bad)
		}
	}
}

func TestDecideDrift_BaselineKeepsTheExhaustiveInvariants(t *testing.T) {
	for _, bl := range []*float64{nil, fp(.5), fp(.95)} {
		for _, acc := range []float64{.1, .6, .95} {
			for _, ks := range []bool{false, true} {
				for _, exists := range []bool{false, true} {
					for _, fresh := range []bool{false, true} {
						for _, open := range []bool{false, true} {
							got := DecideDrift(DriftInput{KSTriggered: ks, Eval: &DriftEval{N: 300, CurrentAcc: acc}, TargetExists: exists,
								TargetFresh: fresh, OpenRepair: open, BaselineAcc: bl})
							if got.CreateRepair && (got.Recommendation != RecRollback || !exists || !fresh || open) {
								t.Fatalf("repair outside preconditions: %+v", got)
							}
							if got.Recommendation == RecRollback && got.Basis == BasisLabelled && !got.Regression {
								t.Fatalf("a labelled rollback needs the measured comparison: %+v", got)
							}
							if got.Recommendation == RecNone && (ks || got.Degraded || got.Regression) {
								t.Fatalf("a signal must never be dropped: %+v", got)
							}
						}
					}
				}
			}
		}
	}
}
