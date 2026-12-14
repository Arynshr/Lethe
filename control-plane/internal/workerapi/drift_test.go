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
		{"labelled, current only", with(ks, "batch.n", 200, "batch.current.accuracy", .8), true},
		{"labelled with rollback comparison", with(ks, "batch.n", 200, "batch.current.accuracy", .7, "batch.rollback.accuracy", .8,
			"batch.delta.accuracy", .1, "batch.delta.accuracy.ci_low", .02, "batch.delta.accuracy.ci_high", .18), true},
		{"nan accuracy in a labelled group", with(ks, "batch.n", 200, "batch.current.accuracy", math.NaN()), false},
		{"nan interval bound", with(ks, "batch.n", 200, "batch.current.accuracy", .7, "batch.rollback.accuracy", .8,
			"batch.delta.accuracy", .1, "batch.delta.accuracy.ci_low", math.NaN(), "batch.delta.accuracy.ci_high", .2), false},
		{"partial labelled group", with(ks, "batch.n", 200), false},
		{"partial rollback group", with(ks, "batch.n", 200, "batch.current.accuracy", .7, "batch.rollback.accuracy", .8), false},
		{"fractional batch size", with(ks, "batch.n", 200.5, "batch.current.accuracy", .8), false},
		{"accuracy above one", with(ks, "batch.n", 200, "batch.current.accuracy", 1.2), false},
		{"inverted interval", with(ks, "batch.n", 200, "batch.current.accuracy", .7, "batch.rollback.accuracy", .8,
			"batch.delta.accuracy", .1, "batch.delta.accuracy.ci_low", .2, "batch.delta.accuracy.ci_high", .05), false},
		{"unknown name in a labelled group", with(ks, "batch.n", 200, "batch.current.accuracy", .8, "batch.surprise", 1, "x", 1), false},
		{"six metrics is not a shape", with(ks, "batch.n", 200, "batch.current.accuracy", .8, "a", 1, "b", 1), false},
	}
	for _, c := range cases {
		if got := validDriftMetrics(c.m); got != c.ok {
			t.Errorf("%s: got %v want %v", c.name, got, c.ok)
		}
	}
}

var ks = map[string]float64{"drift_score": 0.2, "drift_p_value": 0.001}

// with returns a copy of base extended with name/value pairs.
func with(base map[string]float64, kv ...any) map[string]float64 {
	out := map[string]float64{}
	for k, v := range base {
		out[k] = v
	}
	for i := 0; i < len(kv); i += 2 {
		switch v := kv[i+1].(type) {
		case int:
			out[kv[i].(string)] = float64(v)
		case float64:
			out[kv[i].(string)] = v
		}
	}
	return out
}
