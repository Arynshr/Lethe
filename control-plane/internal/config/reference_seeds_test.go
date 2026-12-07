package config

import (
	"strings"
	"testing"
)

func TestReferenceSeedsEnvIsBounded(t *testing.T) {
	for _, bad := range []string{"0", "6", "-1", "two", "1.5"} {
		vars := good(t)
		vars["LETHE_REFERENCE_SEEDS"] = bad
		_, err := Load(env(vars))
		if err == nil || !strings.Contains(err.Error(), "LETHE_REFERENCE_SEEDS") {
			t.Errorf("value %q must be rejected by name, got %v", bad, err)
		}
	}
	for _, value := range []string{"1", "3", "5"} {
		vars := good(t)
		vars["LETHE_REFERENCE_SEEDS"] = value
		cfg, err := Load(env(vars))
		if err != nil {
			t.Errorf("value %q must be accepted, got %v", value, err)
		}
		if cfg.Evaluation.ReferenceSeeds != int(value[0]-'0') {
			t.Errorf("value %q was not applied to the evaluation profile", value)
		}
	}
}
