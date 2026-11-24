package workerapi

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func validManifest() Manifest {
	t, n, r := true, int64(1<<20), 60000
	return Manifest{Name: "sisa", Version: "1.0.0", APIVersion: "v1", MinHardware: "cpu", ExactUnlearning: &t,
		SupportedMetrics: []string{"forget_acc"}, MaxStateBytes: &n, MaxRuntimeMs: &r, JobSpecSchema: json.RawMessage(`{"type":"object"}`)}
}

func TestManifestValidate_RejectsBadInput(t *testing.T) {
	cases := map[string]func(*Manifest){
		"bad_name":        func(m *Manifest) { m.Name = "Bad-Name" },
		"bad_version":     func(m *Manifest) { m.Version = "1.0" },
		"bad_api_version": func(m *Manifest) { m.APIVersion = "v2" },
		"bad_hardware":    func(m *Manifest) { m.MinHardware = "tpu" },
		"missing_exact":   func(m *Manifest) { m.ExactUnlearning = nil },
		"schema_not_obj":  func(m *Manifest) { m.JobSpecSchema = json.RawMessage(`[1]`) },
		"schema_missing":  func(m *Manifest) { m.JobSpecSchema = nil },
		"schema_too_big": func(m *Manifest) {
			m.JobSpecSchema = json.RawMessage(`{"x":"` + strings.Repeat("a", maxSchemaBytes) + `"}`)
		},
		"bad_metric":   func(m *Manifest) { m.SupportedMetrics = []string{"Bad Metric"} },
		"runtime_zero": func(m *Manifest) { z := 0; m.MaxRuntimeMs = &z },
	}
	for name, mut := range cases {
		m := validManifest()
		mut(&m)
		if err := m.Validate(); !errors.Is(err, ErrInvalidPayload) {
			t.Errorf("%s: want ErrInvalidPayload, got %v", name, err)
		}
	}
	if err := validManifest().Validate(); err != nil {
		t.Fatalf("valid manifest rejected: %v", err)
	}
}
