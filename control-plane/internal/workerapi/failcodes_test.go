package workerapi

import "testing"

func TestFailSpec_CatalogueDecidesRetryability(t *testing.T) {
	if s, ok := failSpec("internal"); !ok || !s.Retryable {
		t.Fatalf("internal must be a retryable catalogue code, got %+v ok=%v", s, ok)
	}
	for _, code := range []string{"artifact_corrupt", "unsupported", "invalid_result", "max_runtime_exceeded"} {
		if s, ok := failSpec(code); !ok || s.Retryable {
			t.Errorf("%s must be a known, non-retryable code, got %+v ok=%v", code, s, ok)
		}
	}
	for _, code := range []string{"", "nope", "INTERNAL", "retries_exhausted"} {
		if _, ok := failSpec(code); ok {
			t.Errorf("unknown code %q must be rejected", code)
		}
	}
}
