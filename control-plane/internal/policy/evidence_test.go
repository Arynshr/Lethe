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
		{"detected poison", JustificationPoisoned, 20, map[string]Interval{"influence.loss_gap": high, "influence.mia_advantage": low}, OutcomeInfluenceDetected, true},
		{"no poison", JustificationPoisoned, 20, map[string]Interval{"influence.loss_gap": low, "influence.mia_advantage": low}, OutcomeNoDetectable, false},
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
