package workerapi

import (
	"context"
	"errors"

	"github.com/google/uuid"

	"lethe/control-plane/internal/store"
)

// ValidateCheckpoint accepts only a sha256 and a key under the job's own checkpoint prefix (SEC-ART-03).
func ValidateCheckpoint(job uuid.UUID, cp store.CheckpointRef) error {
	if !hex64.MatchString(cp.Checksum) {
		return ErrInvalidPayload
	}
	if _, err := store.ValidateKey(cp.Key, "checkpoints/"+job.String()); err != nil {
		return ErrInvalidPayload
	}
	return nil
}

// HeartbeatWithCheckpoint refreshes receipt time and, when given, records the checkpoint in the same fenced UPDATE.
func (s *Service) HeartbeatWithCheckpoint(ctx context.Context, w store.Worker, job uuid.UUID, attempt int, cp *store.CheckpointRef) error {
	if cp == nil {
		return s.Heartbeat(ctx, w, job, attempt)
	}
	if err := ValidateCheckpoint(job, *cp); err != nil {
		return err
	}
	f := store.Fence{Worker: w.ID, Attempt: attempt}
	err := store.SetCheckpoint(ctx, s.DB.Pool(), job, f, cp.Key, cp.Checksum)
	if errors.Is(err, store.ErrStale) {
		return s.stale(ctx, w, job, f)
	}
	return err
}
