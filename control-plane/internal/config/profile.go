package config

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"regexp"
)

// RetainDropMaxCeiling is the loosest retain-regression threshold any profile may carry. retain_regression is a HARD
// rule (an approver can never override it), so a profile file may only tighten it; loosening needs a code change that
// CODEOWNERS reviews (policy/ and config/), exactly like the exactness tolerance (ADR-0014).
const RetainDropMaxCeiling = 0.02

// maxProfileFileBytes bounds the file read: a profile is a few hundred bytes.
const maxProfileFileBytes = 8 << 10

var (
	profileIDPattern      = regexp.MustCompile(`^[a-z][a-z0-9_]{0,31}$`)
	profileVersionPattern = regexp.MustCompile(`^[1-9][0-9]{0,3}$`)
)

// DefaultEvaluationProfile is the built-in profile and the single source of the default numbers. The file
// configs/evaluation-profile.json is a copy of it, and a test keeps the two identical.
func DefaultEvaluationProfile() EvaluationProfile {
	return EvaluationProfile{ID: "default", Version: "2", MinForgetN: 10, BootstrapB: 1000, RetainSample: 5000,
		Confidence: .95, LossMargin: .02, MIAMargin: .02, DivergenceMargin: .02, ASRFloor: .10, ASRGapMax: .05,
		RetainDropMax: RetainDropMaxCeiling, ReferenceSeeds: 1}
}

// sameNumbers compares everything except ReferenceSeeds, which is an operational knob that every frozen job spec
// records explicitly (and the evidence report shows), so it does not redefine what a profile version means.
func sameNumbers(a, b EvaluationProfile) bool {
	a.ReferenceSeeds, b.ReferenceSeeds = 0, 0
	return a == b
}

func finiteIn(v, lo, hi float64) bool {
	return !math.IsNaN(v) && !math.IsInf(v, 0) && v >= lo && v <= hi
}

// ValidateEvaluationProfile enforces the bounds the worker enforces (so a profile the control plane accepts can never be
// rejected at claim time) plus two platform rules: the hard retain rule may only be tightened, and a (id, version) pair
// has exactly one meaning, so `default@1` can never carry numbers other than the built-in ones.
func ValidateEvaluationProfile(p EvaluationProfile) error {
	var errs []error
	bad := func(field string) { errs = append(errs, fmt.Errorf("evaluation profile: %s is out of range", field)) }
	if !profileIDPattern.MatchString(p.ID) {
		bad("id")
	}
	if !profileVersionPattern.MatchString(p.Version) {
		bad("version")
	}
	if p.MinForgetN < 1 || p.MinForgetN > 10_000 {
		bad("min_forget_n")
	}
	if p.BootstrapB < 100 || p.BootstrapB > 2_000 {
		bad("bootstrap_b")
	}
	if p.RetainSample < 100 || p.RetainSample > 5_000 {
		bad("retain_sample")
	}
	if !finiteIn(p.Confidence, .5, .999) {
		bad("confidence")
	}
	if !finiteIn(p.LossMargin, 0, 1) {
		bad("loss_margin")
	}
	if !finiteIn(p.DivergenceMargin, 0, 1) || p.DivergenceMargin == 0 {
		bad("divergence_margin")
	}
	if !finiteIn(p.MIAMargin, 0, .5) {
		bad("mia_margin")
	}
	if !finiteIn(p.ASRFloor, 0, 1) {
		bad("asr_floor")
	}
	if !finiteIn(p.ASRGapMax, 0, 1) || p.ASRGapMax == 0 {
		bad("asr_gap_max")
	}
	if !finiteIn(p.RetainDropMax, 0, RetainDropMaxCeiling) {
		errs = append(errs, errors.New("evaluation profile: retain_drop_max may only be tightened (0..0.02)"))
	}
	if p.ReferenceSeeds < 1 || p.ReferenceSeeds > 5 {
		bad("reference_seeds")
	}
	if p.ID == "default" && (p.Version == "1" || p.Version == "2") {
		frozen := DefaultEvaluationProfile()
		frozen.Version = p.Version
		if p.Version == "1" && p.ASRGapMax == 0 {
			p.ASRGapMax = frozen.ASRGapMax // absent in the historical v1 wire shape
		}
		if !sameNumbers(p, frozen) {
			errs = append(errs, errors.New("evaluation profile: default profile is immutable; change a number by publishing a new version"))
		}
	}
	return errors.Join(errs...)
}

// profileFile is the wire shape. Every number is a pointer so an omitted key is an error, never a silent default.
type profileFile struct {
	ID               *string  `json:"id"`
	Version          *string  `json:"version"`
	MinForgetN       *int     `json:"min_forget_n"`
	BootstrapB       *int     `json:"bootstrap_b"`
	Confidence       *float64 `json:"confidence"`
	RetainSample     *int     `json:"retain_sample"`
	LossMargin       *float64 `json:"loss_margin"`
	DivergenceMargin *float64 `json:"divergence_margin"`
	MIAMargin        *float64 `json:"mia_margin"`
	ASRFloor         *float64 `json:"asr_floor"`
	ASRGapMax        *float64 `json:"asr_gap_max"`
	RetainDropMax    *float64 `json:"retain_drop_max"`
	ReferenceSeeds   *int     `json:"reference_seeds"` // optional; absent keeps the current value
}

// ParseEvaluationProfile strictly decodes a profile document: unknown keys, trailing data, missing keys and
// out-of-range values are all errors. `base` supplies ReferenceSeeds when the file omits it.
func ParseEvaluationProfile(raw []byte, base EvaluationProfile) (EvaluationProfile, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	var f profileFile
	if err := dec.Decode(&f); err != nil {
		return EvaluationProfile{}, errors.New("evaluation profile: malformed document")
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return EvaluationProfile{}, errors.New("evaluation profile: trailing data")
	}
	if f.ID == nil || f.Version == nil || f.MinForgetN == nil || f.BootstrapB == nil || f.Confidence == nil || f.RetainSample == nil ||
		f.LossMargin == nil || f.MIAMargin == nil || f.ASRFloor == nil || f.RetainDropMax == nil {
		return EvaluationProfile{}, errors.New("evaluation profile: a required key is missing")
	}
	p := EvaluationProfile{ID: *f.ID, Version: *f.Version, MinForgetN: *f.MinForgetN, BootstrapB: *f.BootstrapB, Confidence: *f.Confidence,
		RetainSample: *f.RetainSample, LossMargin: *f.LossMargin, MIAMargin: *f.MIAMargin, ASRFloor: *f.ASRFloor,
		RetainDropMax: *f.RetainDropMax, ASRGapMax: base.ASRGapMax,
		DivergenceMargin: base.DivergenceMargin, ReferenceSeeds: base.ReferenceSeeds}
	if f.DivergenceMargin != nil {
		p.DivergenceMargin = *f.DivergenceMargin
	} else if p.DivergenceMargin == 0 {
		p.DivergenceMargin = p.LossMargin
	}
	if f.ASRGapMax != nil {
		p.ASRGapMax = *f.ASRGapMax
	} else if p.ASRGapMax == 0 {
		p.ASRGapMax = .05 // profiles written before this field use the historical five-point tolerance
	}
	if f.ReferenceSeeds != nil {
		p.ReferenceSeeds = *f.ReferenceSeeds
	}
	if err := ValidateEvaluationProfile(p); err != nil {
		return EvaluationProfile{}, err
	}
	return p, nil
}

// loadProfileFile reads a bounded, regular file. The error names the variable, never the path or contents.
func loadProfileFile(path string, base EvaluationProfile) (EvaluationProfile, error) {
	fail := errors.New("LETHE_EVALUATION_PROFILE_FILE is unreadable or invalid")
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() > maxProfileFileBytes {
		return EvaluationProfile{}, fail
	}
	f, err := os.Open(path)
	if err != nil {
		return EvaluationProfile{}, fail
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, maxProfileFileBytes+1))
	if err != nil || len(raw) > maxProfileFileBytes {
		return EvaluationProfile{}, fail
	}
	p, err := ParseEvaluationProfile(raw, base)
	if err != nil {
		return EvaluationProfile{}, fmt.Errorf("LETHE_EVALUATION_PROFILE_FILE: %w", err)
	}
	return p, nil
}
