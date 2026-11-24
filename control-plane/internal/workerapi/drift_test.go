package workerapi

import (
	"math"
	"testing"
)

func TestValidDriftMetrics(t *testing.T) {
	cases := []struct {
		name string
		m    map[string]float64
		ok   bool
	}{
		{"valid", map[string]float64{"drift_score": 0.2, "drift_p_value": 0.001}, true},
		{"bounds", map[string]float64{"drift_score": 1, "drift_p_value": 0}, true},
		{"missing p", map[string]float64{"drift_score": 0.2}, false},
		{"missing score", map[string]float64{"drift_p_value": 0.2}, false},
		{"extra metric", map[string]float64{"drift_score": 0.2, "drift_p_value": 0.1, "worker_note": 1}, false},
		{"score out of range", map[string]float64{"drift_score": 1.5, "drift_p_value": 0.1}, false},
		{"negative p", map[string]float64{"drift_score": 0.5, "drift_p_value": -0.1}, false},
		{"nan", map[string]float64{"drift_score": math.NaN(), "drift_p_value": 0.1}, false},
	}
	for _, c := range cases {
		if got := validDriftMetrics(c.m); got != c.ok {
			t.Errorf("%s: got %v want %v", c.name, got, c.ok)
		}
	}
}
