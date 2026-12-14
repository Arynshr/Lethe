package policy

import (
	"math"
	"testing"
)

func f(v float64) *float64 { return &v }

func goodInput() NumericExactInput {
	return NumericExactInput{Strategy: "nb_decrement", Version: "1.1.0", ExecutedPath: "nb_decrement", ManifestExact: true,
		Required: RequireAny, Stored: string(Approximate), ParamL2: f(3e-12),
		Divergence: &Interval{Point: 1e-13, Low: 0, High: 4e-13, N: 200}, MinN: 10}
}

func TestDecideNumericExactness_EstablishesExactOnlyWhenEveryConditionHolds(t *testing.T) {
	if got := DecideNumericExactness(goodInput()); got != Exact {
		t.Fatalf("all conditions hold, want exact, got %s", got)
	}
}

func TestDecideNumericExactness_FailsDownOnAnyDoubt(t *testing.T) {
	cases := map[string]func(*NumericExactInput){
		"manifest does not declare exactness": func(i *NumericExactInput) { i.ManifestExact = false },
		"version below the exact-capable one": func(i *NumericExactInput) { i.Version = "1.0.0" },
		"unknown version string":              func(i *NumericExactInput) { i.Version = "x" },
		"strategy not in the platform table":  func(i *NumericExactInput) { i.Strategy = "gradient_reversal" },
		"sisa is not numeric-exact":           func(i *NumericExactInput) { i.Strategy = "sisa" },
		"executed path differs":               func(i *NumericExactInput) { i.ExecutedPath = "fine_tune_shortcut" },
		"required exact is never satisfied":   func(i *NumericExactInput) { i.Required = RequireExact },
		"unknown required value":              func(i *NumericExactInput) { i.Required = "" },
		"already exact is left alone":         func(i *NumericExactInput) { i.Stored = string(Exact) },
		"unknown stored value":                func(i *NumericExactInput) { i.Stored = "" },
		"parameter distance absent":           func(i *NumericExactInput) { i.ParamL2 = nil },
		"parameter distance above tolerance":  func(i *NumericExactInput) { i.ParamL2 = f(2e-9) },
		"parameter distance negative":         func(i *NumericExactInput) { i.ParamL2 = f(-1e-12) },
		"parameter distance NaN":              func(i *NumericExactInput) { i.ParamL2 = f(math.NaN()) },
		"parameter distance Inf":              func(i *NumericExactInput) { i.ParamL2 = f(math.Inf(1)) },
		"divergence absent":                   func(i *NumericExactInput) { i.Divergence = nil },
		"divergence upper bound above":        func(i *NumericExactInput) { i.Divergence.High = 2e-9 },
		"divergence point above":              func(i *NumericExactInput) { i.Divergence.Point = 2e-9 },
		"divergence interval inverted":        func(i *NumericExactInput) { i.Divergence.Low, i.Divergence.High = 1e-10, 1e-12 },
		"divergence NaN":                      func(i *NumericExactInput) { i.Divergence.Point = math.NaN() },
		"too few holdout samples":             func(i *NumericExactInput) { i.Divergence.N = 3 },
		"min n unset":                         func(i *NumericExactInput) { i.MinN = 0 },
	}
	for name, mutate := range cases {
		in := goodInput()
		d := *in.Divergence
		in.Divergence = &d
		mutate(&in)
		want := Guarantee(in.Stored)
		if got := DecideNumericExactness(in); got != want {
			t.Errorf("%s: result %q, must stay the stored value %q", name, got, want)
		}
	}
}

func TestDecideNumericExactness_NeverReturnsExactFromApproximateWithoutEvidence(t *testing.T) {
	in := goodInput()
	in.ParamL2, in.Divergence = nil, nil
	if DecideNumericExactness(in) == Exact {
		t.Fatal("no evidence must never produce exact")
	}
}

func TestStaticExact_ManifestFlagAloneNeverMakesNBStaticallyExact(t *testing.T) {
	if StaticExact("nb_decrement", true) {
		t.Fatal("nb_decrement is exact only through evidence, never by declaration")
	}
	if !StaticExact("sisa", true) || StaticExact("sisa", false) {
		t.Fatal("sisa is statically exact only when its manifest declares it")
	}
	if StaticExact("gradient_reversal", true) || StaticExact("unknown", true) {
		t.Fatal("approximate and unknown strategies are never statically exact")
	}
}

func TestNumericExactCapable(t *testing.T) {
	if !NumericExactCapable("nb_decrement", "1.1.0", true) || !NumericExactCapable("nb_decrement", "1.2.0", true) {
		t.Fatal("1.1.0 and later with a declaring manifest are capable")
	}
	if NumericExactCapable("nb_decrement", "1.0.0", true) || NumericExactCapable("nb_decrement", "1.1.0", false) ||
		NumericExactCapable("sisa", "1.1.0", true) {
		t.Fatal("older, undeclared or unlisted strategies are not capable")
	}
}
