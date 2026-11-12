package workerapi

import (
	"math"
	"strings"
	"testing"

	"github.com/google/uuid"
)

func good() CompleteInput {
	return CompleteInput{Attempt: 1, PathTaken: "train", Metrics: map[string]float64{"train_accuracy": 0.9},
		Artifacts: []ArtifactIn{{SlotID: uuid.New(), Checksum: strings.Repeat("a", 64), SizeBytes: 10}}}
}

func TestValidate_PayloadBombs(t *testing.T) {
	job := uuid.New()
	if err := good().Validate(job); err != nil {
		t.Fatal(err)
	}
	mut := map[string]func(*CompleteInput){
		"nan":         func(c *CompleteInput) { c.Metrics["x"] = math.NaN() },
		"inf":         func(c *CompleteInput) { c.Metrics["x"] = math.Inf(1) },
		"huge":        func(c *CompleteInput) { c.Metrics["x"] = 1e31 },
		"badname":     func(c *CompleteInput) { c.Metrics["Bad Name"] = 1 },
		"badchecksum": func(c *CompleteInput) { c.Artifacts[0].Checksum = "zz" },
		"neg size":    func(c *CompleteInput) { c.Artifacts[0].SizeBytes = -1 },
		"attempt0":    func(c *CompleteInput) { c.Attempt = 0 },
		"path":        func(c *CompleteInput) { c.PathTaken = "../x" },
		"17 artifacts": func(c *CompleteInput) {
			for i := 0; i < 16; i++ {
				c.Artifacts = append(c.Artifacts, c.Artifacts[0])
			}
		},
		"checkpoint other job": func(c *CompleteInput) {
			c.Checkpoint = &struct{ Key, Checksum string }{"checkpoints/" + uuid.NewString() + "/x", strings.Repeat("a", 64)}
		},
		"checkpoint traversal": func(c *CompleteInput) {
			c.Checkpoint = &struct{ Key, Checksum string }{"checkpoints/" + job.String() + "/../x", strings.Repeat("a", 64)}
		},
	}
	for name, m := range mut {
		c := good()
		m(&c)
		if err := c.Validate(job); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
}

func TestSanitize(t *testing.T) {
	got := Sanitize("a\x00b\nc\u202e" + strings.Repeat("é", 2000))
	if strings.ContainsAny(got, "\x00\n") || len(got) > 1024 {
		t.Fatalf("unsafe: len=%d", len(got))
	}
}
