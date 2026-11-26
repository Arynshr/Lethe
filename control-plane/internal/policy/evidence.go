package policy

import (
	"errors"
	"math"
)

// Evidence profile values are frozen into every evaluation job spec. Callers load them from configuration.
type EvidenceProfile struct {
	MinForgetN    int
	LossMargin    float64
	MIAMargin     float64
	ASRFloor      float64
	RetainDropMax float64
	BootstrapB    int
	Confidence    float64
}

// Interval is one aggregate point estimate and confidence interval. Per-sample values never reach this package.
type Interval struct {
	Point, Low, High float64
	N                int
}

func (v Interval) valid() bool {
	return v.N >= 0 && isFinite(v.Point) && isFinite(v.Low) && isFinite(v.High) && v.Low <= v.High
}

func isFinite(v float64) bool { return !math.IsNaN(v) && !math.IsInf(v, 0) }

const (
	OutcomeInfluenceDetected = "influence_detected"
	OutcomeNoDetectable      = "no_detectable_influence"
	OutcomeInconclusive      = "inconclusive"
	JustificationDataSubject = "data_subject_request"
	JustificationPoisoned    = "poisoned_data"
	JustificationBackdoor    = "backdoor"
	JustificationLicence     = "licence_revoked"
	RulePass                 = "pass"
	RuleFail                 = "fail"
	RuleWarning              = "warning"
	RuleUnavailable          = "unavailable"
)

var ErrEvidenceIndeterminate = errors.New("evidence policy indeterminate")

// PrecheckInput is server-owned context plus aggregate worker evidence.
type PrecheckInput struct {
	Category string
	InTrain  int
	Probe    bool
	Metrics  map[string]Interval
}

// PrecheckDecision combines the statistical outcome with the category policy table from R-PRE.
type PrecheckDecision struct {
	Outcome     string
	Proceed     bool
	LowEvidence bool
	Code        string
}

// DecidePrecheck fails closed on an unknown category, invalid profile, missing metric or invalid interval.
func DecidePrecheck(in PrecheckInput, p EvidenceProfile) (PrecheckDecision, error) {
	if in.InTrain < 0 || p.MinForgetN < 1 || p.LossMargin < 0 || p.MIAMargin < 0 || p.ASRFloor < 0 || p.ASRFloor > 1 {
		return PrecheckDecision{}, ErrEvidenceIndeterminate
	}
	policyCategory := in.Category == JustificationDataSubject || in.Category == JustificationLicence
	statCategory := in.Category == JustificationPoisoned || in.Category == JustificationBackdoor
	if !policyCategory && !statCategory || in.Category == JustificationBackdoor && !in.Probe {
		return PrecheckDecision{}, ErrEvidenceIndeterminate
	}
	outcome := OutcomeInconclusive
	if in.InTrain == 0 {
		outcome = OutcomeNoDetectable
	} else {
		checks := []struct {
			Name      string
			Threshold float64
		}{
			{"influence.loss_gap", p.LossMargin},
			{"influence.mia_advantage", p.MIAMargin},
		}
		if in.Probe {
			checks = append(checks, struct {
				Name      string
				Threshold float64
			}{"base.probe.asr", p.ASRFloor})
		}
		allBelow, detected, available := true, false, true
		for _, check := range checks {
			v, ok := in.Metrics[check.Name]
			if !ok || !v.valid() || v.N < p.MinForgetN {
				available = false
				continue
			}
			if v.Low > check.Threshold {
				detected = true
			}
			if v.High > check.Threshold {
				allBelow = false
			}
		}
		switch {
		case detected:
			outcome = OutcomeInfluenceDetected
		case available && allBelow:
			outcome = OutcomeNoDetectable
		}
	}
	decision := PrecheckDecision{Outcome: outcome, Proceed: true, LowEvidence: outcome == OutcomeInconclusive}
	if outcome == OutcomeNoDetectable && statCategory {
		decision.Proceed, decision.Code = false, "no_detectable_influence"
	}
	if outcome == OutcomeNoDetectable && policyCategory {
		decision.LowEvidence = true
	}
	return decision, nil
}

// HigherAtLeast derives a four-state interval rule for a metric that must remain at or above a threshold.
func HigherAtLeast(v *Interval, threshold float64, minN int) string {
	if v == nil || !v.valid() || v.N < minN || !isFinite(threshold) {
		return RuleUnavailable
	}
	if v.Low >= threshold {
		return RulePass
	}
	if v.High < threshold {
		return RuleFail
	}
	return RuleWarning
}

// LowerAtMost derives a four-state interval rule for a metric that must remain at or below a threshold.
func LowerAtMost(v *Interval, threshold float64, minN int) string {
	if v == nil || !v.valid() || v.N < minN || !isFinite(threshold) {
		return RuleUnavailable
	}
	if v.High <= threshold {
		return RulePass
	}
	if v.Low > threshold {
		return RuleFail
	}
	return RuleWarning
}
