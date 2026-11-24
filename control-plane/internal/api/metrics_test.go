package api

import (
	"strings"
	"testing"
)

func TestRenderMetrics_EnumLabelsOnlyAndDeterministic(t *testing.T) {
	out := RenderMetrics([]MetricRow{
		{Family: "lethe_jobs", L1: "train", L2: "queued", N: 2},
		{Family: "lethe_jobs", L1: "drift_check", L2: "succeeded", N: 1},
		{Family: "lethe_drift_events", L1: "true", N: 3},
		{Family: "lethe_jobs", L1: "tr\"ain", L2: "queued", N: 9},        // label injection dropped
		{Family: "lethe_jobs", L1: "9f1c-uuid-like", L2: "queued", N: 9}, // non-enum (identifier-like) dropped
		{Family: "lethe_secret", L1: "x", L2: "y", N: 1},                 // unknown family dropped
		{Family: "lethe_jobs", L1: "train", L2: "running", N: -1},        // negative dropped
	})
	want := "# TYPE lethe_drift_events gauge\nlethe_drift_events{triggered=\"true\"} 3\n" +
		"# TYPE lethe_jobs gauge\nlethe_jobs{type=\"drift_check\",status=\"succeeded\"} 1\nlethe_jobs{type=\"train\",status=\"queued\"} 2\n"
	if out != want {
		t.Fatalf("got:\n%s\nwant:\n%s", out, want)
	}
	if strings.Contains(out, "uuid") || strings.Contains(out, "secret") {
		t.Fatal("identifier-like or unknown content leaked")
	}
}
