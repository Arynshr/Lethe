package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const goodProfile = `{"id":"tight","version":"2","min_forget_n":20,"bootstrap_b":500,"confidence":0.9,"retain_sample":2000,
 "loss_margin":0.03,"mia_margin":0.03,"asr_floor":0.2,"retain_drop_max":0.01}`

func TestShippedProfileFileEqualsTheBuiltInDefault(t *testing.T) {
	if DefaultEvaluationProfile().Version != "2" {
		t.Fatal("signed evidence requires a new default profile version")
	}
	if DefaultEvaluationProfile().ASRGapMax != .05 {
		t.Fatal("candidate-reference ASR tolerance must be frozen in the profile")
	}
	raw, err := os.ReadFile(filepath.Join("..", "..", "..", "configs", "evaluation-profile.json"))
	if err != nil {
		t.Fatal(err)
	}
	got, err := ParseEvaluationProfile(raw, EvaluationProfile{ReferenceSeeds: 1})
	if err != nil {
		t.Fatalf("shipped profile must validate: %v", err)
	}
	if got != DefaultEvaluationProfile() {
		t.Fatalf("configs/evaluation-profile.json drifted from the built-in default:\nfile: %+v\ncode: %+v", got, DefaultEvaluationProfile())
	}
}

func TestParseEvaluationProfile_AcceptsANewVersionedProfile(t *testing.T) {
	p, err := ParseEvaluationProfile([]byte(goodProfile), EvaluationProfile{ReferenceSeeds: 3})
	if err != nil {
		t.Fatal(err)
	}
	if p.ID != "tight" || p.Version != "2" || p.RetainDropMax != .01 || p.ReferenceSeeds != 3 {
		t.Fatalf("unexpected profile %+v (reference_seeds must fall back to the base value)", p)
	}
}

func TestParseEvaluationProfile_Rejects(t *testing.T) {
	mut := func(old, new string) string { return strings.Replace(goodProfile, old, new, 1) }
	cases := map[string]string{
		"not json":                         `nope`,
		"trailing data":                    goodProfile + ` {}`,
		"unknown key":                      mut(`"id"`, `"extra":1,"id"`),
		"missing key":                      mut(`"asr_floor":0.2,`, ``),
		"bad id":                           mut(`"tight"`, `"Tight!"`),
		"bad version":                      mut(`"2"`, `"0"`),
		"retain drop loosened":             mut(`"retain_drop_max":0.01`, `"retain_drop_max":0.05`),
		"retain drop negative":             mut(`"retain_drop_max":0.01`, `"retain_drop_max":-0.01`),
		"bootstrap above worker bound":     mut(`"bootstrap_b":500`, `"bootstrap_b":5000`),
		"bootstrap too small":              mut(`"bootstrap_b":500`, `"bootstrap_b":10`),
		"confidence one":                   mut(`"confidence":0.9`, `"confidence":1`),
		"mia margin above worker bound":    mut(`"mia_margin":0.03`, `"mia_margin":0.9`),
		"retain sample above bound":        mut(`"retain_sample":2000`, `"retain_sample":9000`),
		"min forget n zero":                mut(`"min_forget_n":20`, `"min_forget_n":0`),
		"reference seeds out of range":     mut(`"retain_drop_max":0.01`, `"retain_drop_max":0.01,"reference_seeds":9`),
		"zero asr gap tolerance":           mut(`"retain_drop_max":0.01`, `"retain_drop_max":0.01,"asr_gap_max":0`),
		"default@1 with different numbers": mut(`"id":"tight","version":"2"`, `"id":"default","version":"1"`),
	}
	for name, doc := range cases {
		if _, err := ParseEvaluationProfile([]byte(doc), EvaluationProfile{ReferenceSeeds: 1}); err == nil {
			t.Errorf("%s: must be rejected", name)
		}
	}
}

func TestDefaultAtVersionTwoIsImmutableButOperationalKnobsAreNot(t *testing.T) {
	d := DefaultEvaluationProfile()
	d.ReferenceSeeds = 3
	if err := ValidateEvaluationProfile(d); err != nil {
		t.Fatalf("reference_seeds does not redefine a profile version: %v", err)
	}
	d.LossMargin = .5
	if err := ValidateEvaluationProfile(d); err == nil {
		t.Fatal("changing a number under default@2 must be refused")
	}
}

func TestLegacyDefaultAtVersionOneCanStillBeRead(t *testing.T) {
	raw := []byte(`{"id":"default","version":"1","min_forget_n":10,"bootstrap_b":1000,"confidence":0.95,
		"retain_sample":5000,"loss_margin":0.02,"mia_margin":0.02,"asr_floor":0.1,"retain_drop_max":0.02}`)
	p, err := ParseEvaluationProfile(raw, EvaluationProfile{ReferenceSeeds: 1})
	if err != nil || p.Version != "1" {
		t.Fatalf("legacy profile unavailable: %+v %v", p, err)
	}
}

func with(m map[string]string, kv ...string) func(string) string {
	for i := 0; i < len(kv); i += 2 {
		m[kv[i]] = kv[i+1]
	}
	return env(m)
}

func TestLoad_ProfileFileIsOptionalStrictAndNeverEchoed(t *testing.T) {
	good1 := writeProfile(t, goodProfile)
	c, err := Load(with(good(t), "LETHE_EVALUATION_PROFILE_FILE", good1))
	if err != nil || c.Evaluation.ID != "tight" || c.Evaluation.MinForgetN != 20 {
		t.Fatalf("a valid profile file must be applied, got %v %+v", err, c.Evaluation)
	}
	if c, err = Load(env(good(t))); err != nil || c.Evaluation != DefaultEvaluationProfile() {
		t.Fatalf("without a file the built-in default applies, got %v", err)
	}
	bad := writeProfile(t, strings.Replace(goodProfile, `"retain_drop_max":0.01`, `"retain_drop_max":0.9`, 1))
	if _, err = Load(with(good(t), "LETHE_EVALUATION_PROFILE_FILE", bad)); err == nil {
		t.Fatal("a loosened hard rule must refuse to boot")
	}
	if _, err = Load(with(good(t), "LETHE_EVALUATION_PROFILE_FILE", filepath.Join(t.TempDir(), "missing.json"))); err == nil {
		t.Fatal("an unreadable profile file must refuse to boot")
	} else if strings.Contains(err.Error(), "missing.json") {
		t.Fatal("errors must name the variable, never the path (SEC-SEC-07)")
	}
	big := writeProfile(t, strings.Repeat(" ", 9000)+goodProfile)
	if _, err = Load(with(good(t), "LETHE_EVALUATION_PROFILE_FILE", big)); err == nil {
		t.Fatal("an oversized profile file must be refused")
	}
	c, err = Load(with(good(t), "LETHE_EVALUATION_PROFILE_FILE", good1, "LETHE_REFERENCE_SEEDS", "4"))
	if err != nil || c.Evaluation.ReferenceSeeds != 4 {
		t.Fatalf("LETHE_REFERENCE_SEEDS must override the file: %v %+v", err, c.Evaluation)
	}
}

func writeProfile(t *testing.T, doc string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "profile.json")
	if err := os.WriteFile(p, []byte(doc), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}
