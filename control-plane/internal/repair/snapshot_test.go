package repair

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"lethe/control-plane/internal/store"
)

func TestEncodeSnapshotIsCanonicalAndVerifiable(t *testing.T) {
	report := map[string]any{"b": 1, "a": map[string]any{"z": true, "y": []int{1, 2}}, "statement": "source data not purged."}
	first, sum, err := encodeSnapshot(report)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 20; i++ {
		again, againSum, err := encodeSnapshot(report)
		if err != nil || again != first || string(againSum) != string(sum) {
			t.Fatalf("snapshot encoding is not deterministic")
		}
	}
	if !strings.HasPrefix(first, `{"a":`) || !strings.Contains(first, `"snapshot":{"kind":"approval","version":"1"}`) {
		t.Fatalf("unexpected canonical form: %s", first)
	}
	if err := verifySnapshot(first, sum); err != nil {
		t.Fatalf("valid snapshot rejected: %v", err)
	}
	if _, ok := report["snapshot"]; ok {
		t.Fatal("encodeSnapshot must not mutate its input")
	}
}

func TestVerifySnapshotRejectsTamperingAndBadDigests(t *testing.T) {
	text, sum, err := encodeSnapshot(map[string]any{"statement": "x"})
	if err != nil {
		t.Fatal(err)
	}
	for name, tc := range map[string]struct {
		text string
		sum  []byte
	}{
		"edited text":  {strings.Replace(text, `"x"`, `"y"`, 1), sum},
		"empty digest": {text, nil},
		"short digest": {text, sum[:16]},
		"flipped bit":  {text, append([]byte{sum[0] ^ 1}, sum[1:]...)},
	} {
		if err := verifySnapshot(tc.text, tc.sum); !errors.Is(err, store.ErrCorrupt) {
			t.Errorf("%s: want ErrCorrupt, got %v", name, err)
		}
	}
}

func TestEncodeSnapshotEnforcesSizeCap(t *testing.T) {
	if _, _, err := encodeSnapshot(map[string]any{"big": strings.Repeat("a", maxSnapshotBytes)}); err == nil {
		t.Fatal("oversize snapshot must be refused")
	}
	if !json.Valid([]byte(`{}`)) {
		t.Fatal("sanity")
	}
}
