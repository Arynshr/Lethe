//go:build integration

package store_test

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"lethe/control-plane/internal/store"
	"lethe/control-plane/internal/testkit"
)

func TestStrategies_RegisterDisabledImmutableAndGrants(t *testing.T) {
	pg := testkit.NewDB(t)
	ctx := context.Background()
	su, err := pgx.Connect(ctx, pg.SuperDSN)
	if err != nil {
		t.Fatal("superuser connect failed")
	}
	defer su.Close(ctx)
	wid := uuid.New()
	if _, err := su.Exec(ctx, `INSERT INTO workers(id,name,backend_type) VALUES ($1,'w1','local')`, wid); err != nil {
		t.Fatal(err)
	}
	db := openApp(t, pg)
	m1, m2 := []byte(`{"name":"sisa","version":"1.0.0","min_hardware":"cpu"}`), []byte(`{"name":"sisa","version":"1.0.0","min_hardware":"gpu"}`)
	reg := func(m []byte) (bool, error) {
		var ex bool
		err := db.Tx(ctx, func(q store.Q) error {
			var e error
			ex, e = store.RegisterStrategy(ctx, q, uuid.New(), "sisa", "1.0.0", "v1", m, wid)
			return e
		})
		return ex, err
	}
	if ex, err := reg(m1); err != nil || ex {
		t.Fatalf("first registration: existing=%v err=%v", ex, err)
	}
	if ex, err := reg(m1); err != nil || !ex {
		t.Fatalf("identical re-registration must be an idempotent no-op: existing=%v err=%v", ex, err)
	}
	if _, err := reg(m2); !errors.Is(err, store.ErrConflict) {
		t.Fatalf("changed manifest must conflict, got %v", err)
	}
	var enabled bool
	if err := su.QueryRow(ctx, `SELECT enabled FROM unlearning_strategies WHERE name='sisa'`).Scan(&enabled); err != nil || enabled {
		t.Fatalf("new strategies register disabled (err=%v enabled=%v)", err, enabled)
	}
	// Grants: the app role may flip `enabled` but never rewrite a manifest.
	c, err := pgx.Connect(ctx, pg.AppDSN)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close(ctx)
	if _, err := c.Exec(ctx, `UPDATE unlearning_strategies SET manifest='{}'::jsonb`); err == nil {
		t.Fatal("lethe_app must not UPDATE manifest")
	}
	if _, err := c.Exec(ctx, `UPDATE unlearning_strategies SET enabled=true`); err != nil {
		t.Fatalf("lethe_app must UPDATE enabled: %v", err)
	}
	if _, err := c.Exec(ctx, `DELETE FROM unlearning_strategies`); err == nil {
		t.Fatal("lethe_app must not DELETE strategies")
	}
}
