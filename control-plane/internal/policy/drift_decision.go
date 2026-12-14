package policy

import "math"

// Drift and regression routing (ADR-0015). Pure: the caller supplies facts loaded from the database and the frozen
// drift_check result; nothing here performs I/O or creates anything.
//
// What the platform can honestly recommend from a drifted batch:
//   - rollback: only when the labelled batch shows the rollback target is measurably better than the current model
//     (paired bootstrap interval of target minus current accuracy entirely above zero), or, for an unlabelled batch,
//     when the KS detector triggered and a safe target exists (the base-spec behaviour, flagged covariate_only so the
//     approver knows nothing shows the older model helps).
//   - review: something changed but rolling back is unsupported, unsafe, stale or demonstrably unhelpful.
//   - none: no signal.
// A drift score or a metric drop never produces anything except a `drift` rollback proposal: there is no input here
// that could select a forget, and the caller only has a rollback repair constructor for this path.

const (
	RecNone     = "none"
	RecRollback = "rollback"
	RecReview   = "review"

	BasisCovariateOnly = "covariate_only" // KS on features; no labels, so no evidence about model quality
	BasisLabelled      = "labelled"       // labelled batch scored against the current model and the rollback target
)

// BaselineDropMargin is how far below the frozen baseline test accuracy a labelled batch's accuracy must be, even at
// the optimistic end of its 95% interval, before the model counts as degraded. A platform constant (like the exactness
// tolerance): a threshold that decides whether anything is flagged is not something to retune after seeing a result.
const BaselineDropMargin = 0.05

// wilsonZ95 is the normal quantile for a two-sided 95% interval.
const wilsonZ95 = 1.959964

// WilsonUpper is the upper end of the Wilson score interval of a proportion (accuracy) from n trials. It is computed
// here, from (accuracy, n) alone, so the worker never reports an interval the server has to trust.
func WilsonUpper(acc float64, n int) float64 {
	if n <= 0 || !finite(acc) || acc < 0 || acc > 1 {
		return math.NaN()
	}
	nf, z2 := float64(n), wilsonZ95*wilsonZ95
	centre := acc + z2/(2*nf)
	margin := wilsonZ95 * math.Sqrt(acc*(1-acc)/nf+z2/(4*nf*nf))
	return math.Min(1, (centre+margin)/(1+z2/nf))
}

// MinLabelledDrift is the smallest labelled batch whose comparison is trusted (matches the detector's minimum).
const MinLabelledDrift = 30

// DriftEval is the labelled comparison reported by the worker. Delta is rollback minus current accuracy.
type DriftEval struct {
	N                          int
	CurrentAcc                 float64
	HasRollback                bool
	RollbackAcc                float64
	DeltaLow, Delta, DeltaHigh float64
}

// DriftInput carries database facts and the frozen result. Eval is nil for an unlabelled batch.
type DriftInput struct {
	KSTriggered  bool
	Eval         *DriftEval
	TargetExists bool // a safe rollback target exists (SEC-DATA-06) for the current head forget sequence
	TargetFresh  bool // the target the worker scored is still the safe target and the base has not moved
	OpenRepair   bool // a live drift repair already exists for the model
	// BaselineAcc is the frozen baseline test accuracy of the current model version, nil when no baseline exists.
	BaselineAcc *float64
}

type DriftDecision struct {
	Recommendation string
	Basis          string
	Regression     bool // labelled evidence says the rollback target is measurably better
	Degraded       bool // labelled accuracy is measurably below the frozen baseline (never a rollback reason by itself)
	CreateRepair   bool
}

func finite(v float64) bool { return !math.IsNaN(v) && !math.IsInf(v, 0) }

func (e *DriftEval) usable() bool {
	if e == nil || e.N < MinLabelledDrift || !e.HasRollback {
		return false
	}
	for _, v := range []float64{e.CurrentAcc, e.RollbackAcc, e.Delta, e.DeltaLow, e.DeltaHigh} {
		if !finite(v) {
			return false
		}
	}
	return e.CurrentAcc >= 0 && e.CurrentAcc <= 1 && e.RollbackAcc >= 0 && e.RollbackAcc <= 1 &&
		e.DeltaLow <= e.DeltaHigh && e.DeltaLow >= -1 && e.DeltaHigh <= 1
}

// DecideDrift derives the recommendation. Any doubt resolves to review, never to rollback.
func DecideDrift(in DriftInput) DriftDecision {
	labelled := in.Eval != nil && in.Eval.N >= MinLabelledDrift
	d := DriftDecision{Recommendation: RecNone, Basis: BasisCovariateOnly}
	if labelled {
		d.Basis = BasisLabelled
	}
	usable := labelled && in.Eval.usable()
	d.Regression = usable && in.Eval.DeltaLow > 0
	d.Degraded = labelled && in.BaselineAcc != nil && finite(*in.BaselineAcc) && *in.BaselineAcc >= 0 && *in.BaselineAcc <= 1 &&
		finite(in.Eval.CurrentAcc) && in.Eval.CurrentAcc >= 0 && in.Eval.CurrentAcc <= 1 &&
		WilsonUpper(in.Eval.CurrentAcc, in.Eval.N) < *in.BaselineAcc-BaselineDropMargin
	if !in.KSTriggered && !d.Regression && !d.Degraded {
		return d
	}
	d.Recommendation = RecReview
	if !in.TargetExists || !in.TargetFresh {
		return d
	}
	switch {
	case labelled && usable && d.Regression:
		d.Recommendation = RecRollback
	case labelled:
		// labelled but the target is not demonstrably better (or the comparison is unusable): rolling back is unsupported
	case in.KSTriggered:
		d.Recommendation = RecRollback // covariate_only: the base-spec auto-proposal; the basis tells the approver
	}
	d.CreateRepair = d.Recommendation == RecRollback && !in.OpenRepair
	return d
}
