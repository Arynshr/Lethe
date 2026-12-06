//go:build integration

package store_test

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"lethe/control-plane/internal/queue"
	"lethe/control-plane/internal/store"
	"lethe/control-plane/internal/testkit"
)

func openApp(t *testing.T, pg testkit.PG) *store.DB {
	t.Helper()
	db, err := store.Open(context.Background(), pg.AppDSN, 8)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(db.Close)
	return db
}

// SEC-DB-01/02: as lethe_app, audit tampering and DDL fail; normal DML works.
func TestGrants_AppRole(t *testing.T) {
	pg := testkit.NewDB(t)
	ctx := context.Background()
	c, err := pgx.Connect(ctx, pg.AppDSN)
	if err != nil {
		t.Fatal("connect as lethe_app failed")
	}
	defer c.Close(ctx)
	allow := []string{
		`SELECT 1 FROM users LIMIT 1`,
		`INSERT INTO audit_logs(id,action,resource_type) VALUES (gen_random_uuid(),'grants_probe','probe')`,
	}
	deny := []string{
		`UPDATE audit_logs SET action='x'`, `DELETE FROM audit_logs`, `TRUNCATE audit_logs`,
		`CREATE TABLE grants_probe_t(i int)`, `DROP TABLE users`, `ALTER TABLE users ADD COLUMN x int`,
		`DELETE FROM model_versions`, `DELETE FROM dataset_versions`, `DELETE FROM jobs`,
		`CREATE ROLE evil`, `DROP SCHEMA public CASCADE`,
	}
	for _, s := range allow {
		if _, err := c.Exec(ctx, s); err != nil {
			t.Errorf("should succeed: %s: %v", s, err)
		}
	}
	for _, s := range deny {
		if _, err := c.Exec(ctx, s); err == nil {
			t.Errorf("should be denied: %s", s)
		}
	}
}

func TestMigrations_UpDownUp(t *testing.T) {
	pg := testkit.NewDB(t)
	if err := store.MigrateSteps(pg.MigratorDSN, -1); err != nil {
		t.Fatalf("down: %v", err)
	}
	if err := store.MigrateUp(pg.MigratorDSN); err != nil {
		t.Fatalf("re-up: %v", err)
	}
}

type seed struct{ user, worker, project, model, dsv uuid.UUID }

func seedAll(t *testing.T, db *store.DB) seed {
	t.Helper()
	ctx := context.Background()
	s := seed{uuid.New(), uuid.New(), uuid.New(), uuid.New(), uuid.New()}
	ds := uuid.New()
	err := db.Tx(ctx, func(q store.Q) error {
		h := "x"
		if err := store.InsertUser(ctx, q, s.user, "a@example.test", &h, "admin"); err != nil {
			return err
		}
		if err := store.InsertWorker(ctx, q, s.worker, "w1", "local", uuid.New(), []byte("hash-"+s.worker.String())); err != nil {
			return err
		}
		if err := store.InsertProject(ctx, q, s.project, "p", s.user); err != nil {
			return err
		}
		if err := store.InsertDataset(ctx, q, ds, s.project, "d"); err != nil {
			return err
		}
		if _, err := store.AppendDatasetVersion(ctx, q, ds, s.dsv, nil, "datasets/"+ds.String()+"/"+s.dsv.String()+"/data.safetensors", "00", 1); err != nil {
			return err
		}
		if err := store.CompleteDatasetValidation(ctx, q, s.dsv, true, []byte(`{"row_count":1}`)); err != nil {
			return err
		}
		return store.InsertModel(ctx, q, s.model, s.project, "m")
	})
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func newJob(t *testing.T, db *store.DB, by uuid.UUID) uuid.UUID {
	t.Helper()
	id := uuid.New()
	err := db.Tx(context.Background(), func(q store.Q) error {
		_, _, err := store.InsertJobDedup(context.Background(), q, store.NewJob{ID: id, CreatedBy: by, DedupKey: id.String(), Type: "train",
			BackendType: "local", Hardware: "cpu", MaxRuntimeMs: 1000, Spec: []byte(`{"kind":"train"}`), SpecVersion: "train.v1"})
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func TestClaimRace_OneWinner(t *testing.T) {
	pg := testkit.NewDB(t)
	db := openApp(t, pg)
	s := seedAll(t, db)
	newJob(t, db, s.user)
	var wins atomic.Int32
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_ = db.Tx(context.Background(), func(q store.Q) error {
				c, err := store.ClaimNext(context.Background(), q, s.worker, "local", false)
				if err == nil && c != nil {
					wins.Add(1)
				}
				return err
			})
		}()
	}
	wg.Wait()
	if wins.Load() != 1 {
		t.Fatalf("claim winners = %d, want 1", wins.Load())
	}
}

func TestFence_StaleAndTerminal(t *testing.T) {
	pg := testkit.NewDB(t)
	db := openApp(t, pg)
	ctx := context.Background()
	s := seedAll(t, db)
	id := newJob(t, db, s.user)
	var attempt int
	_ = db.Tx(ctx, func(q store.Q) error {
		c, err := store.ClaimNext(ctx, q, s.worker, "local", false)
		if err != nil || c == nil {
			t.Fatalf("claim: %v %v", c, err)
		}
		attempt = c.Attempt
		return nil
	})
	other := uuid.New()
	if err := store.Heartbeat(ctx, db.Pool(), id, store.Fence{Worker: other, Attempt: attempt}); err != store.ErrStale {
		t.Errorf("other worker heartbeat: %v", err)
	}
	if err := store.Heartbeat(ctx, db.Pool(), id, store.Fence{Worker: s.worker, Attempt: attempt + 1}); err != store.ErrStale {
		t.Errorf("wrong attempt heartbeat: %v", err)
	}
	f := store.Fence{Worker: s.worker, Attempt: attempt}
	if err := store.Transition(ctx, db.Pool(), id, queue.Running, queue.Succeeded, &f, store.Patch{}); err != nil {
		t.Fatalf("complete: %v", err)
	}
	if err := store.Transition(ctx, db.Pool(), id, queue.Running, queue.Succeeded, &f, store.Patch{}); err != store.ErrStale {
		t.Errorf("replayed complete must be stale: %v", err)
	}
	if err := store.Transition(ctx, db.Pool(), id, queue.Succeeded, queue.Queued, nil, store.Patch{}); err != store.ErrConflict {
		t.Errorf("terminal must not move: %v", err)
	}
	var d time.Duration
	_ = d
}

func TestAppendDatasetVersion_ConcurrentCandidates(t *testing.T) {
	pg := testkit.NewDB(t)
	db := openApp(t, pg)
	s := seedAll(t, db)
	ctx := context.Background()
	var ds uuid.UUID
	_ = db.Pool().QueryRow(ctx, `SELECT dataset_id FROM dataset_versions WHERE id=$1`, s.dsv).Scan(&ds)
	var ok atomic.Int32
	var wg sync.WaitGroup
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			v := uuid.New()
			err := db.Tx(ctx, func(q store.Q) error {
				_, err := store.AppendDatasetVersion(ctx, q, ds, v, &s.dsv, "datasets/"+ds.String()+"/"+v.String()+"/d.safetensors", "00", 1)
				return err
			})
			switch err {
			case nil:
				ok.Add(1)
			default:
				t.Errorf("unexpected: %v", err)
			}
		}()
	}
	wg.Wait()
	if ok.Load() != 6 {
		t.Fatalf("ok=%d, want 6 candidates", ok.Load())
	}
	var count, distinctVersions int
	if err := db.Pool().QueryRow(ctx, `SELECT COUNT(*), COUNT(DISTINCT version_no) FROM dataset_versions
		WHERE dataset_id=$1 AND parent_version_id=$2 AND status='candidate'`, ds, s.dsv).Scan(&count, &distinctVersions); err != nil {
		t.Fatal(err)
	}
	if count != 6 || distinctVersions != 6 {
		t.Fatalf("candidates=%d distinct version numbers=%d, want 6/6", count, distinctVersions)
	}
}
