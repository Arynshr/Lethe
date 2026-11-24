package workerapi

import (
	"errors"
	"strings"
	"testing"

	"github.com/google/uuid"

	"lethe/control-plane/internal/store"
)

func TestValidateCheckpoint(t *testing.T) {
	job, other := uuid.New(), uuid.New()
	sum := strings.Repeat("a", 64)
	cases := map[string]store.CheckpointRef{
		"other_jobs_prefix": {Key: "checkpoints/" + other.String() + "/1_s.safetensors", Checksum: sum},
		"traversal":         {Key: "checkpoints/" + job.String() + "/../x", Checksum: sum},
		"bad_checksum":      {Key: "checkpoints/" + job.String() + "/1_s.safetensors", Checksum: "zz"},
		"outside_prefix":    {Key: "models/" + job.String() + "/m", Checksum: sum},
		"prefix_collision":  {Key: "checkpoints/" + job.String() + "x/m", Checksum: sum},
	}
	for name, cp := range cases {
		if err := ValidateCheckpoint(job, cp); !errors.Is(err, ErrInvalidPayload) {
			t.Errorf("%s: want ErrInvalidPayload, got %v", name, err)
		}
	}
	ok := store.CheckpointRef{Key: "checkpoints/" + job.String() + "/1_shard0.safetensors", Checksum: sum}
	if err := ValidateCheckpoint(job, ok); err != nil {
		t.Fatalf("valid checkpoint rejected: %v", err)
	}
}
