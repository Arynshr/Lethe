package store

import (
	"context"
	"time"

	"github.com/google/uuid"
)

// Worker is the server-side worker record; Backend is authoritative (SEC-WRK-03).
type Worker struct {
	ID      uuid.UUID
	Name    string
	Backend string
}

// InsertWorker creates a worker and its first token hash in one call site transaction.
func InsertWorker(ctx context.Context, q Q, id uuid.UUID, name, backend string, tokenID uuid.UUID, tokenHash []byte) error {
	if _, err := q.Exec(ctx, `INSERT INTO workers (id, name, backend_type) VALUES ($1,$2,$3)`, id, name, backend); err != nil {
		if IsUnique(err) {
			return ErrConflict
		}
		return err
	}
	_, err := q.Exec(ctx, `INSERT INTO worker_tokens (id, worker_id, token_hash) VALUES ($1,$2,$3)`, tokenID, id, tokenHash)
	return err
}

// WorkerByTokenHash is the dedicated auth query for token_hash. revoked is true when the token or
// worker is revoked (so use of a revoked token can be audited, SEC-WRK-02).
func WorkerByTokenHash(ctx context.Context, q Q, hash []byte) (w Worker, revoked bool, err error) {
	var tr, wr *time.Time
	err = q.QueryRow(ctx, `SELECT w.id, w.name, w.backend_type, t.revoked_at, w.revoked_at
		FROM worker_tokens t JOIN workers w ON w.id=t.worker_id WHERE t.token_hash=$1`, hash).
		Scan(&w.ID, &w.Name, &w.Backend, &tr, &wr)
	return w, tr != nil || wr != nil, mapNoRows(err)
}

// RevokeWorker revokes the worker and all its tokens.
func RevokeWorker(ctx context.Context, q Q, id uuid.UUID) error {
	tag, err := q.Exec(ctx, `UPDATE workers SET revoked_at=now() WHERE id=$1 AND revoked_at IS NULL`, id)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	_, err = q.Exec(ctx, `UPDATE worker_tokens SET revoked_at=now() WHERE worker_id=$1 AND revoked_at IS NULL`, id)
	return err
}

// TouchWorker records reported capability hints and last-seen (hints only, never grants).
func TouchWorker(ctx context.Context, q Q, id uuid.UUID, cuda bool, gpus int, vram *int) error {
	_, err := q.Exec(ctx, `UPDATE workers SET last_seen_at=now(), cuda_available=$2, gpu_count=$3, total_vram_mb=$4 WHERE id=$1`,
		id, cuda, gpus, vram)
	return err
}

// EligibleGPUWorkers counts recently seen, non-revoked workers of a backend reporting CUDA.
func EligibleGPUWorkers(ctx context.Context, q Q, backend string, seenWithin time.Duration) (int, error) {
	var n int
	err := q.QueryRow(ctx, `SELECT count(*) FROM workers WHERE backend_type=$1 AND revoked_at IS NULL
		AND cuda_available AND last_seen_at > now() - make_interval(secs => $2)`, backend, seenWithin.Seconds()).Scan(&n)
	return n, err
}

// RunningJobOf reports whether a worker already holds a running job (one claim per worker).
func RunningJobOf(ctx context.Context, q Q, worker uuid.UUID) (bool, error) {
	var n int
	err := q.QueryRow(ctx, `SELECT count(*) FROM jobs WHERE lease_owner=$1 AND status='running'`, worker).Scan(&n)
	return n > 0, err
}

// RotateWorkerToken revokes every live token of a non-revoked worker and stores the new hash in one
// transaction; the old token stops working on its next request (SEC-SEC-12, SEC-WRK-02).
func RotateWorkerToken(ctx context.Context, q Q, id, tokenID uuid.UUID, hash []byte) error {
	var one int
	if err := q.QueryRow(ctx, `SELECT 1 FROM workers WHERE id=$1 AND revoked_at IS NULL FOR UPDATE`, id).Scan(&one); err != nil {
		if mapNoRows(err) == ErrNotFound {
			return ErrNotFound
		}
		return err
	}
	if _, err := q.Exec(ctx, `UPDATE worker_tokens SET revoked_at=now() WHERE worker_id=$1 AND revoked_at IS NULL`, id); err != nil {
		return err
	}
	_, err := q.Exec(ctx, `INSERT INTO worker_tokens (id, worker_id, token_hash) VALUES ($1,$2,$3)`, tokenID, id, hash)
	return err
}

// WorkerRow is the admin projection of a worker: identity, reported hints and lifecycle. Token hashes are never
// selected (they live in worker_tokens and only the dedicated auth query reads them).
type WorkerRow struct {
	ID                  uuid.UUID
	Name, Backend       string
	CudaAvailable       bool
	GPUCount            int
	TotalVRAMMb         *int
	LastSeenAt, Revoked *time.Time
	CreatedAt           time.Time
}

// ListWorkers returns workers newest first.
func ListWorkers(ctx context.Context, q Q, after *Cursor, limit int) ([]WorkerRow, error) {
	rows, err := q.Query(ctx, `SELECT id, name, backend_type, cuda_available, gpu_count, total_vram_mb, last_seen_at, revoked_at, created_at
		FROM workers WHERE ($1::timestamptz IS NULL OR (created_at, id) < ($1::timestamptz, $2::uuid))
		ORDER BY created_at DESC, id DESC LIMIT $3`, after.T(), after.ID(), limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []WorkerRow
	for rows.Next() {
		var w WorkerRow
		if err := rows.Scan(&w.ID, &w.Name, &w.Backend, &w.CudaAvailable, &w.GPUCount, &w.TotalVRAMMb, &w.LastSeenAt, &w.Revoked, &w.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, w)
	}
	return out, rows.Err()
}
