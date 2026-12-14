package policy

// Numerical-equivalence exactness (ADR-0014; amends lethe.md §7.5 and SEC-DATA-09 for paths declared below).
//
// SISA is exact because unaffected shards are untouched. Gaussian naive Bayes decrement is exact in a different
// sense: the model IS its sufficient statistics, so subtracting the forgotten rows equals refitting on the remaining
// rows up to float64 rounding. That is a claim about a number, so the platform only stores it when the number is
// measured: the platform-owned evaluation job refits the reference and reports the parameter distance and the
// prediction divergence. This file is pure; it never upgrades anything on its own. The caller applies the verdict
// inside the evaluation-completion transaction (store layer: one-way approximate -> exact, candidate only).

import "math"

// ExactnessTolerance is the largest parameter distance and prediction divergence accepted as numerically equal to
// the reference retrain. It is a platform constant, not configuration: loosening it weakens a guarantee label and
// must go through code review (CODEOWNERS covers policy/). float64 rounding on sufficient statistics of toy tabular
// data is ~1e-12, so this leaves ~3 orders of margin while still rejecting any real model difference.
const ExactnessTolerance = 1e-9

// BasisNumericalEquivalence is the audited reason a stored guarantee was established by measurement.
const BasisNumericalEquivalence = "numerical_equivalence"

type numericSpec struct {
	path   string
	minVer [3]int
}

// numericExactPaths lists strategies whose guarantee can become exact only through reference-retrain evidence. A
// strategy absent here can never be upgraded, whatever a worker or manifest says.
var numericExactPaths = map[string]numericSpec{
	"nb_decrement": {path: "nb_decrement", minVer: [3]int{1, 1, 0}},
}

// StaticExact reports whether a strategy is exact by declared path alone, before any evidence (SISA). The manifest
// flag can only downgrade a platform class, never upgrade it. Eligibility, selection and the UI use this instead of
// the raw manifest flag so a numeric-exact strategy is not mistaken for a statically exact one.
func StaticExact(name string, manifestExact bool) bool {
	sp, ok := unlearnStrategies[name]
	if !ok || !manifestExact {
		return false
	}
	for _, g := range sp.paths {
		if g == Exact {
			return true
		}
	}
	return false
}

// NumericExactCapable reports whether (name, version, manifest) may have its guarantee established by evidence.
func NumericExactCapable(name, version string, manifestExact bool) bool {
	sp, ok := numericExactPaths[name]
	v, vok := ParseVersion(version)
	return ok && vok && manifestExact && !less(v, sp.minVer)
}

// NumericExactInput carries only facts loaded from the database and the frozen evaluation result.
type NumericExactInput struct {
	Strategy, Version, ExecutedPath string
	ManifestExact                   bool
	Required, Stored                string
	ParamL2                         *float64 // ref.param_l2 (absent when shapes differ)
	Divergence                      *Interval
	MinN                            int
}

// DecideNumericExactness returns Exact only when every condition holds; any doubt returns the stored value
// unchanged (approximate), so the rule can only fail down. required_guarantee=exact requests never reach a
// numeric-exact strategy (selection uses StaticExact), and are refused here as well.
func DecideNumericExactness(in NumericExactInput) Guarantee {
	stored := Guarantee(in.Stored)
	if stored != Approximate || in.Required != RequireAny {
		return stored
	}
	sp, ok := numericExactPaths[in.Strategy]
	if !ok || in.ExecutedPath != sp.path || !NumericExactCapable(in.Strategy, in.Version, in.ManifestExact) {
		return stored
	}
	if in.ParamL2 == nil || !isFinite(*in.ParamL2) || *in.ParamL2 < 0 || *in.ParamL2 > ExactnessTolerance {
		return stored
	}
	d := in.Divergence
	if d == nil || !d.valid() || in.MinN < 1 || d.N < in.MinN || d.Low < 0 || d.High > ExactnessTolerance ||
		math.IsNaN(d.Point) || d.Point > ExactnessTolerance {
		return stored
	}
	return Exact
}
