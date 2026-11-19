//go:build integration

package store_test

import (
	"context"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"lethe/control-plane/internal/store"
	"lethe/control-plane/internal/testkit"
)

func TestSetCheckpoint_IsFenced(t *testing.T) {
	pg := testkit.NewDB(t)
	ctx := context.Background()
	su, err := pgx.Connect(ctx, pg.SuperDSN)
	if err != nil {
		t.Fatal("superuser connect failed")
	}
	defer su.Close(ctx)
	user, wrk, job := uuid.New(), uuid.New(), uuid.New()
	for _, s := range []struct {
		sql  string
		args []any
	}{
		{`INSERT INTO users(id,email,role) VALUES ($1,'cp@example.test','admin')`, []any{user}},
		{`INSERT INTO workers(id,name,backend_type) VALUES ($1,'w1','local')`, []any{wrk}},
		{`INSERT INTO jobs (id, dedup_key, type, status, backend_type, max_runtime_ms, job_spec, job_spec_schema_version,
			lease_owner, attempt, started_at, last_receipt_at, created_by)
			VALUES ($1,$1::uuid::text,'train','running','local',600000,'{}','v1',$2,2,now(),now(),$3)`, []any{job, wrk, user}},
	} {
		if _, err := su.Exec(ctx, s.sql, s.args...); err != nil {
			t.Fatal(err)
		}
	}
	db := openApp(t, pg)
	key, sum := "checkpoints/"+job.String()+"/2_shard0.safetensors", strings.Repeat("b", 64)
	if err := store.SetCheckpoint(ctx, db.Pool(), job, store.Fence{Worker: wrk, Attempt: 1}, key, sum); err != store.ErrStale {
		t.Fatalf("wrong attempt must be ErrStale, got %v", err)
	}
	if err := store.SetCheckpoint(ctx, db.Pool(), job, store.Fence{Worker: uuid.New(), Attempt: 2}, key, sum); err != store.ErrStale {
		t.Fatalf("other worker must be ErrStale, got %v", err)
	}
	if has, _ := store.JobHasCheckpoint(ctx, db.Pool(), job); has {
		t.Fatal("rejected calls must not store a checkpoint")
	}
	if err := store.SetCheckpoint(ctx, db.Pool(), job, store.Fence{Worker: wrk, Attempt: 2}, key, sum); err != nil {
		t.Fatalf("valid fence: %v", err)
	}
	if has, _ := store.JobHasCheckpoint(ctx, db.Pool(), job); !has {
		t.Fatal("checkpoint must be recorded")
	}
}
