//go:build integration

package testkit

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"net/url"
	"os"
	"testing"

	"github.com/jackc/pgx/v5"

	"lethe/control-plane/internal/store"
)

// PG is an isolated migrated database. URLs hold credentials: never log them.
type PG struct{ AppDSN, MigratorDSN, SuperDSN, Name string }

func env(t testing.TB, k string) string {
	t.Helper()
	v := os.Getenv(k)
	if v == "" {
		t.Fatalf("integration tests need %s (run via `make test-int`)", k)
	}
	return v
}

func withUser(t testing.TB, base, user, pw, db string) string {
	u, err := url.Parse(base)
	if err != nil {
		t.Fatal("bad superuser url")
	}
	u.User = url.UserPassword(user, pw)
	u.Path = "/" + db
	return u.String()
}

// NewDB creates, migrates (as lethe_migrator) and later drops a fresh database.
func NewDB(t testing.TB) PG {
	t.Helper()
	ctx := context.Background()
	super := env(t, "LETHE_TEST_SUPERUSER_URL")
	su, _ := url.Parse(super)
	spw, _ := su.User.Password()
	b := make([]byte, 6)
	_, _ = rand.Read(b)
	name := "lethe_t_" + hex.EncodeToString(b)
	admin, err := pgx.Connect(ctx, super)
	if err != nil {
		t.Fatal("cannot connect as superuser")
	}
	defer admin.Close(ctx)
	if _, err := admin.Exec(ctx, `CREATE DATABASE `+name); err != nil {
		t.Fatalf("create database: %v", err)
	}
	t.Cleanup(func() {
		c, err := pgx.Connect(ctx, super)
		if err == nil {
			_, _ = c.Exec(ctx, `DROP DATABASE IF EXISTS `+name+` WITH (FORCE)`)
			c.Close(ctx)
		}
	})
	pg := PG{Name: name, SuperDSN: withUser(t, super, su.User.Username(), spw, name)}
	pg.MigratorDSN = withUser(t, super, "lethe_migrator", env(t, "LETHE_TEST_MIGRATOR_PASSWORD"), name)
	pg.AppDSN = withUser(t, super, "lethe_app", env(t, "LETHE_TEST_APP_PASSWORD"), name)
	sc, err := pgx.Connect(ctx, pg.SuperDSN)
	if err != nil {
		t.Fatal("cannot connect to test database")
	}
	defer sc.Close(ctx)
	for _, s := range []string{
		`REVOKE CREATE ON SCHEMA public FROM PUBLIC`,
		`GRANT CREATE, USAGE ON SCHEMA public TO lethe_migrator`,
		`GRANT USAGE ON SCHEMA public TO lethe_app`,
	} {
		if _, err := sc.Exec(ctx, s); err != nil {
			t.Fatalf("schema grants: %v", err)
		}
	}
	if err := store.MigrateUp(pg.MigratorDSN); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	return pg
}
