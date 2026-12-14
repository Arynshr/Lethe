package policy

import (
	"math"
	"testing"
)

var evidenceProfile = EvidenceProfile{MinForgetN: 10, LossMargin: .02, MIAMargin: .02, ASRFloor: .1, RetainDropMax: .02, BootstrapB: 1000, Confidence: .95}

func TestPrecheckPolicyTable(t *testing.T) {
	low := Interval{Point: .01, Low: 0, High: .02, N: 20}
	high := Interval{Point: .2, Low: .15, High: .25, N: 20}
	tests := []struct {
		name, category string
		inTrain        int
		metrics        map[string]Interval
		outcome        string
		proceed        bool
	}{
		{"detected poison", JustificationPoisoned, 20, map[string]Interval{"influence.holdout.prediction_divergence": high}, OutcomeInfluenceDetected, true},
		{"no poison", JustificationPoisoned, 20, map[string]Interval{"influence.holdout.prediction_divergence": low}, OutcomeNoDetectable, false},
		{"structural policy", JustificationDataSubject, 0, nil, OutcomeNoDetectable, true},
		{"small policy", JustificationLicence, 2, map[string]Interval{"influence.loss_gap": {N: 2}, "influence.mia_advantage": {N: 2}}, OutcomeInconclusive, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d, err := DecidePrecheck(PrecheckInput{Category: tt.category, InTrain: tt.inTrain, Metrics: tt.metrics}, evidenceProfile)
			if err != nil || d.Outcome != tt.outcome || d.Proceed != tt.proceed {
				t.Fatalf("got %+v, %v", d, err)
			}
		})
	}
}

func TestPrecheckFailsClosed(t *testing.T) {
	for _, in := range []PrecheckInput{
		{Category: "unknown", InTrain: 1},
		{Category: JustificationBackdoor, InTrain: 1, Probe: false},
	} {
		if _, err := DecidePrecheck(in, evidenceProfile); err == nil {
			t.Fatal("expected fail-closed error")
		}
	}
}

func TestIntervalRuleStates(t *testing.T) {
	if HigherAtLeast(&Interval{Point: -.01, Low: -.015, High: 0, N: 50}, -.02, 10) != RulePass {
		t.Fatal("expected pass")
	}
	if HigherAtLeast(&Interval{Point: -.03, Low: -.04, High: -.025, N: 50}, -.02, 10) != RuleFail {
		t.Fatal("expected fail")
	}
	if LowerAtMost(&Interval{Point: .05, Low: .04, High: .06, N: 50}, .05, 10) != RuleWarning {
		t.Fatal("expected warning")
	}
	if LowerAtMost(&Interval{Point: math.NaN(), Low: 0, High: 1, N: 50}, .05, 10) != RuleUnavailable {
		t.Fatal("expected unavailable")
	}
}

func TestReferenceAttributedPrecheckAndPower(t *testing.T) {
	strong := Interval{Point: .12, Low: .08, High: .16, N: 200}
	weak := Interval{Point: .01, Low: -.02, High: .04, N: 200}
	precise := Interval{Point: .005, Low: 0, High: .01, N: 200}
	for _, tt := range []struct {
		name, category, want string
		metrics              map[string]Interval
	}{
		{"attributed backdoor", JustificationBackdoor, OutcomeInfluenceDetected,
			map[string]Interval{"influence.probe.asr_delta": strong, "influence.holdout.prediction_divergence": strong}},
		{"unattributed backdoor despite high base ASR", JustificationBackdoor, OutcomeInconclusive,
			map[string]Interval{"base.probe.asr": strong, "influence.probe.asr_delta": weak,
				"influence.holdout.prediction_divergence": strong}},
		{"underpowered clean comparison", JustificationPoisoned, OutcomeInconclusive,
			map[string]Interval{"influence.holdout.prediction_divergence": weak}},
		{"precise clean comparison", JustificationPoisoned, OutcomeNoDetectable,
			map[string]Interval{"influence.holdout.prediction_divergence": precise}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			d, err := DecidePrecheck(PrecheckInput{Category: tt.category, InTrain: 200,
				Probe: tt.category == JustificationBackdoor, Metrics: tt.metrics}, evidenceProfile)
			if err != nil || d.Outcome != tt.want || (tt.want == OutcomeInconclusive && !d.LowEvidence) {
				t.Fatalf("decision=%+v err=%v", d, err)
			}
		})
	}
}

func TestASRRuleUnavailableWithoutAttributedProbe(t *testing.T) {
	gap := Interval{Point: 0, Low: -.01, High: .01, N: 100}
	for _, attribution := range []*Interval{nil, {Point: 0, Low: -.02, High: .02, N: 100}} {
		if got := ASRRule(attribution, &gap, 10, .05); got != RuleUnavailable {
			t.Fatalf("unattributed probe got %s", got)
		}
	}
	attributed := &Interval{Point: .4, Low: .3, High: .5, N: 100}
	if got := ASRRule(attributed, &gap, 10, .05); got != RulePass {
		t.Fatalf("attributed probe got %s", got)
	}
}

func TestPrecheckUsesPredictionDivergenceMarginRatherThanLossMargin(t *testing.T) {
	p := evidenceProfile
	p.DivergenceMargin = .1
	d, err := DecidePrecheck(PrecheckInput{Category: JustificationPoisoned, InTrain: 200,
		Metrics: map[string]Interval{"influence.holdout.prediction_divergence": {Point: .05, Low: .04, High: .06, N: 200}}}, p)
	if err != nil || d.Outcome != OutcomeNoDetectable {
		t.Fatalf("decision=%+v err=%v", d, err)
	}
}
