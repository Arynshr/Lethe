package repair

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"errors"

	"github.com/google/uuid"

	"lethe/control-plane/internal/registry"
	"lethe/control-plane/internal/store"
)

const (
	snapshotVersion  = "1"
	maxSnapshotBytes = 65536 // mirrors the evidence_snapshot_size CHECK
)

// encodeSnapshot renders the evidence report as canonical JSON (encoding/json sorts map keys) and hashes the exact
// bytes that will be stored. The report is already an allowlisted DTO: no URIs, sample IDs, reason, hashes of data or leases.
func encodeSnapshot(report map[string]any) (string, []byte, error) {
	out := make(map[string]any, len(report)+1)
	for k, v := range report {
		out[k] = v
	}
	out["snapshot"] = map[string]any{"version": snapshotVersion, "kind": "approval"}
	raw, err := json.Marshal(out)
	if err != nil {
		return "", nil, err
	}
	if len(raw) > maxSnapshotBytes {
		return "", nil, errors.New("evidence snapshot exceeds the size cap") // fail closed: approval does not proceed
	}
	sum := sha256.Sum256(raw)
	return string(raw), sum[:], nil
}

// verifySnapshot recomputes the digest in constant time (SEC-ART-10: never serve unverified content).
func verifySnapshot(text string, sum []byte) error {
	actual := sha256.Sum256([]byte(text))
	if subtle.ConstantTimeCompare(actual[:], sum) != 1 {
		return store.ErrCorrupt
	}
	return nil
}

// recordSnapshot builds the report from rows visible in the approval transaction and stores it; it returns the hex-free digest.
func (s *Service) recordSnapshot(ctx context.Context, q store.Q, id uuid.UUID) ([]byte, error) {
	report, err := s.buildEvidence(ctx, q, id)
	if err != nil {
		return nil, err
	}
	text, sum, err := encodeSnapshot(report)
	if err != nil {
		return nil, err
	}
	if err := store.WriteEvidenceSnapshot(ctx, q, id, text, sum); err != nil {
		return nil, err
	}
	return sum, nil
}

// Snapshot is the immutable approval-time report (operator). Missing until the repair is approved (404).
func (s *Service) Snapshot(ctx context.Context, a registry.Actor, id uuid.UUID) (json.RawMessage, []byte, error) {
	if !a.AtLeast("operator") {
		return nil, nil, registry.ErrForbidden
	}
	text, sum, err := store.GetEvidenceSnapshot(ctx, s.DB.Pool(), id)
	if err != nil {
		return nil, nil, err
	}
	if err := verifySnapshot(text, sum); err != nil {
		return nil, nil, err
	}
	return json.RawMessage(text), sum, nil
}
