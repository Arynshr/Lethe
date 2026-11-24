//go:build integration

package scheduler_test

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"lethe/control-plane/internal/scheduler"
	"lethe/control-plane/internal/store"
	"lethe/control-plane/internal/testkit"
)

type env struct {
	ctx   context.Context
	su    *pgx.Conn
	sw    *scheduler.Sweeper
	clock *testkit.Clock
	user  uuid.UUID
	wrk   uuid.UUID
}

func setup(t *testing.T) env {
	t.Helper()
	pg := testkit.NewDB(t)
	ctx := context.Background()
	su, err := pgx.Connect(ctx, pg.SuperDSN)
	if err != nil {
		t.Fatal("superuser connect failed")
	}
	t.Cleanup(func() { su.Close(ctx) })
	db, err := store.Open(ctx, pg.AppDSN, 4)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(db.Close)
	e := env{ctx: ctx, su: su, clock: testkit.NewClock(), user: uuid.New(), wrk: uuid.New()}
	e.sw = &scheduler.Sweeper{DB: db, Now: e.clock.Now, StaleAfter: 90 * time.Second}
	must(t, su, `INSERT INTO users(id,email,role) VALUES ($1,'sweep@example.test','admin')`, e.user)
	must(t, su, `INSERT INTO workers(id,name,backend_type) VALUES ($1,'w1','local')`, e.wrk)
	return e
}

func must(t *testing.T, c *pgx.Conn, sql string, args ...any) {
	t.Helper()
	if _, err := c.Exec(context.Background(), sql, args...); err != nil {
		t.Fatalf("seed: %v", err)
	}
}

// running seeds a running job whose timestamps are relative to the fake clock.
func (e env) running(t *testing.T, retry, maxRetries, maxRuntimeMs int, startedAgo, receiptAgo time.Duration) uuid.UUID {
	t.Helper()
	id := uuid.New()
	now := e.clock.Now()
	must(t, e.su, `INSERT INTO jobs (id, dedup_key, type, status, backend_type, max_runtime_ms, job_spec, job_spec_schema_version,
		retry_count, max_retries, lease_owner, attempt, started_at, last_receipt_at, created_by)
		VALUES ($1,$2,'train','running','local',$3,'{}','v1',$4,$5,$6,1,$7,$8,$9)`,
		id, id.String(), maxRuntimeMs, retry, maxRetries, e.wrk, now.Add(-startedAgo), now.Add(-receiptAgo), e.user)
	return id
}

type state struct {
	Status    string
	Retry     int
	NoLease   bool
	ErrorCode *string
}

func (e env) get(t *testing.T, id uuid.UUID) state {
	t.Helper()
	var s state
	err := e.su.QueryRow(e.ctx, `SELECT status, retry_count, lease_owner IS NULL, error_code FROM jobs WHERE id=$1`, id).Scan(&s.Status, &s.Retry, &s.NoLease, &s.ErrorCode)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func (e env) audits(t *testing.T, id uuid.UUID, action string) int {
	t.Helper()
	var n int
	if err := e.su.QueryRow(e.ctx, `SELECT count(*) FROM audit_logs WHERE resource_id=$1 AND action=$2`, id, action).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestSweep_StaleJobRequeuedWithRetryCount(t *testing.T) {
	e := setup(t)
	id := e.running(t, 0, 3, 600000, 5*time.Minute, 100*time.Second)
	if err := e.sw.Once(e.ctx); err != nil {
		t.Fatal(err)
	}
	s := e.get(t, id)
	if s.Status != "queued" || s.Retry != 1 || !s.NoLease {
		t.Fatalf("want queued/retry=1/lease released, got %+v", s)
	}
	if e.audits(t, id, "job_stale") != 1 || e.audits(t, id, "job_retry_queued") != 1 {
		t.Fatal("stale and retry audit rows must be written in the same transaction")
	}
}

func TestSweep_FreshReceiptIsLeftAlone(t *testing.T) {
	e := setup(t)
	id := e.running(t, 0, 3, 600000, time.Minute, 10*time.Second)
	if err := e.sw.Once(e.ctx); err != nil {
		t.Fatal(err)
	}
	if s := e.get(t, id); s.Status != "running" {
		t.Fatalf("fresh job must stay running, got %s", s.Status)
	}
}

func TestSweep_StalenessUsesInjectedClock(t *testing.T) {
	e := setup(t)
	id := e.running(t, 0, 3, 600000, time.Minute, 10*time.Second)
	e.clock.Advance(2 * time.Minute) // no sleeping: time moves, receipt ages
	if err := e.sw.Once(e.ctx); err != nil {
		t.Fatal(err)
	}
	if s := e.get(t, id); s.Status != "queued" {
		t.Fatalf("aged receipt must go stale and requeue, got %s", s.Status)
	}
}

func TestSweep_RetriesExhaustedFails(t *testing.T) {
	e := setup(t)
	id := e.running(t, 3, 3, 600000, 5*time.Minute, 100*time.Second)
	if err := e.sw.Once(e.ctx); err != nil {
		t.Fatal(err)
	}
	s := e.get(t, id)
	if s.Status != "failed" || s.ErrorCode == nil || *s.ErrorCode != scheduler.ErrCodeRetriesExhausted {
		t.Fatalf("want failed/retries_exhausted, got %+v", s)
	}
}

func TestSweep_MaxRuntimeKillsDespiteFreshHeartbeat(t *testing.T) {
	e := setup(t)
	id := e.running(t, 0, 3, 600000, 11*time.Minute, time.Second) // heartbeating, but past 10 min
	if err := e.sw.Once(e.ctx); err != nil {
		t.Fatal(err)
	}
	s := e.get(t, id)
	if s.Status != "failed" || s.ErrorCode == nil || *s.ErrorCode != scheduler.ErrCodeMaxRuntime {
		t.Fatalf("want failed/max_runtime_exceeded, got %+v", s)
	}
	if e.audits(t, id, "max_runtime_exceeded") != 1 {
		t.Fatal("max-runtime kill must be audited")
	}
}

func TestSweep_ZombieCompleteAfterReclaimIsStale(t *testing.T) {
	e := setup(t)
	id := e.running(t, 0, 3, 600000, 5*time.Minute, 100*time.Second)
	if err := e.sw.Once(e.ctx); err != nil {
		t.Fatal(err)
	}
	// The old worker's fenced call (attempt 1) no longer matches a running job.
	err := store.Heartbeat(e.ctx, e.sw.DB.Pool(), id, store.Fence{Worker: e.wrk, Attempt: 1})
	if err != store.ErrStale {
		t.Fatalf("zombie heartbeat must be ErrStale, got %v", err)
	}
}

// reclaim runs scheduler.Reclaim in its own transaction and reports whether the job was re-queued and which job
// ids OnFailed saw.
func (e env) reclaim(id uuid.UUID, fence *store.Fence, cause, exhausted string) (bool, []uuid.UUID, error) {
	var ended []uuid.UUID
	var requeued bool
	err := e.sw.DB.Tx(e.ctx, func(q store.Q) error {
		ended = nil
		var err error
		requeued, err = scheduler.Reclaim(e.ctx, q, id, fence, cause, store.Patch{ErrorCode: &exhausted},
			func(_ context.Context, _ store.Q, job uuid.UUID, code string) error {
				if code != exhausted {
					return store.ErrConflict
				}
				ended = append(ended, job)
				return nil
			})
		return err
	})
	return requeued, ended, err
}

func TestReclaim_RetryableFailureRequeuesAndKeepsCheckpoint(t *testing.T) {
	e := setup(t)
	id := e.running(t, 0, 3, 600000, time.Minute, time.Second)
	must(t, e.su, `UPDATE jobs SET checkpoint_uri='checkpoints/x/state.json', checkpoint_checksum=$2 WHERE id=$1`, id, "f0f0f0f0f0f0f0f0f0f0f0f0f0f0f0f0f0f0f0f0f0f0f0f0f0f0f0f0f0f0f0f0")
	requeued, ended, err := e.reclaim(id, &store.Fence{Worker: e.wrk, Attempt: 1}, "internal", "internal")
	if err != nil || !requeued || len(ended) != 0 {
		t.Fatalf("want requeued without ending the repair, got requeued=%v ended=%v err=%v", requeued, ended, err)
	}
	s := e.get(t, id)
	if s.Status != "queued" || s.Retry != 1 || !s.NoLease {
		t.Fatalf("want queued/retry 1/lease released, got %+v", s)
	}
	var cp *string
	if err := e.su.QueryRow(e.ctx, `SELECT checkpoint_uri FROM jobs WHERE id=$1`, id).Scan(&cp); err != nil || cp == nil {
		t.Fatalf("checkpoint must survive the retry: %v %v", cp, err)
	}
	if e.audits(t, id, "job_stale") != 1 || e.audits(t, id, "job_retry_queued") != 1 {
		t.Fatal("stale and retry audits must be written in the same transaction")
	}
}

func TestReclaim_ExhaustedRetriesFailTheJobWithTheWorkersCodeAndEndTheRepair(t *testing.T) {
	e := setup(t)
	id := e.running(t, 3, 3, 600000, time.Minute, time.Second)
	requeued, ended, err := e.reclaim(id, &store.Fence{Worker: e.wrk, Attempt: 1}, "internal", "internal")
	if err != nil || requeued || len(ended) != 1 || ended[0] != id {
		t.Fatalf("want terminal failure that ends the repair, got requeued=%v ended=%v err=%v", requeued, ended, err)
	}
	if s := e.get(t, id); s.Status != "failed" || s.ErrorCode == nil || *s.ErrorCode != "internal" {
		t.Fatalf("want failed/internal, got %+v", s)
	}
	if e.audits(t, id, "job_fail") != 1 {
		t.Fatal("terminal failure must be audited")
	}
}

func TestReclaim_FenceMismatchChangesNothing(t *testing.T) {
	e := setup(t)
	id := e.running(t, 0, 3, 600000, time.Minute, time.Second)
	for name, f := range map[string]store.Fence{"wrong attempt": {Worker: e.wrk, Attempt: 2}, "other worker": {Worker: uuid.New(), Attempt: 1}} {
		if _, _, err := e.reclaim(id, &f, "internal", "internal"); err == nil {
			t.Fatalf("%s: a zombie's /fail must be refused", name)
		}
		if s := e.get(t, id); s.Status != "running" || s.Retry != 0 {
			t.Fatalf("%s: state changed: %+v", name, s)
		}
	}
}
