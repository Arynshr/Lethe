package store

import (
	"context"
	"errors"

	"github.com/google/uuid"
)

// ErrCorrupt means a stored artifact-like record failed its integrity check; maps to artifact_corrupt (SEC-ART-10).
var ErrCorrupt = errors.New("stored record failed integrity verification")

// WriteEvidenceSnapshot stores the approval snapshot once. The conditional UPDATE and the write-once trigger both
// refuse a second write (ErrConflict); it must run inside the approval transaction (ADR-0011).
func WriteEvidenceSnapshot(ctx context.Context, q Q, id uuid.UUID, text string, sum []byte) error {
	tag, err := q.Exec(ctx, `UPDATE repair_requests SET evidence_snapshot=$2, evidence_snapshot_sha256=$3
		WHERE id=$1 AND evidence_snapshot IS NULL`, id, text, sum)
	if err != nil {
		if IsCheck(err) {
			return ErrConflict
		}
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrConflict
	}
	return nil
}

// GetEvidenceSnapshot returns the stored text and digest; ErrNotFound until the repair has been approved.
func GetEvidenceSnapshot(ctx context.Context, q Q, id uuid.UUID) (string, []byte, error) {
	var text *string
	var sum []byte
	err := q.QueryRow(ctx, `SELECT evidence_snapshot, evidence_snapshot_sha256 FROM repair_requests WHERE id=$1`, id).Scan(&text, &sum)
	if err != nil {
		return "", nil, mapNoRows(err)
	}
	if text == nil || sum == nil {
		return "", nil, ErrNotFound
	}
	return *text, sum, nil
}
