// Command server is the Lethe control plane: serve, migrate, bootstrap-admin, check-config.
package main

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/google/uuid"

	"lethe/contracts"
	"lethe/control-plane/internal/api"
	"lethe/control-plane/internal/audit"
	"lethe/control-plane/internal/auth"
	"lethe/control-plane/internal/config"
	"lethe/control-plane/internal/policy"
	"lethe/control-plane/internal/queue"
	"lethe/control-plane/internal/registry"
	"lethe/control-plane/internal/repair"
	"lethe/control-plane/internal/scheduler"
	"lethe/control-plane/internal/store"
	"lethe/control-plane/internal/workerapi"
	"lethe/frontend"
)

const (
	exitConfig = 1
	exitUsage  = 2
	exitExists = 3 // bootstrap-admin refused: an admin already exists
)

func main() {
	log := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	if len(os.Args) < 2 {
		log.Error("boot.refused", "code", "unsupported", "reason", "usage: server serve|migrate|bootstrap-admin|ensure-admin|check-config|check-ready")
		os.Exit(exitUsage)
	}
	os.Exit(run(log, os.Args[1]))
}

func run(log *slog.Logger, cmd string) int {
	switch cmd {
	case "migrate":
		dsn, err := config.LoadMigrator(config.Env)
		if err != nil {
			log.Error("boot.refused", "code", "invalid_config", "detail", err.Error())
			return exitConfig
		}
		if err := store.MigrateUp(dsn.Reveal()); err != nil {
			log.Error("migrate.failed", "code", "internal")
			return 1
		}
		log.Info("migrate.ok")
		return 0
	case "check-config", "check-ready", "serve", "bootstrap-admin", "ensure-admin":
	default:
		log.Error("boot.refused", "code", "unsupported")
		return exitUsage
	}
	cfg, err := config.FromEnv() // missing/weak secret → exit before any port or job (SEC-SEC-07)
	if err != nil {
		log.Error("boot.refused", "code", "invalid_config", "detail", err.Error())
		return exitConfig
	}
	switch cmd {
	case "check-config":
		args := make([]any, 0, 8)
		for k, v := range cfg.Safe() {
			args = append(args, k, v)
		}
		log.Info("config.ok", args...)
		return 0
	case "check-ready":
		return checkReady(log, cfg)
	case "bootstrap-admin":
		return bootstrap(log, cfg, false)
	case "ensure-admin":
		return bootstrap(log, cfg, true)
	}
	return serve(log, cfg)
}

func checkReady(log *slog.Logger, cfg config.Config) int {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	db, err := store.Open(ctx, cfg.DatabaseURL.Reveal(), 2)
	if err != nil || db.Ping(ctx) != nil {
		log.Error("ready.failed", "code", "service_unavailable", "reason", "database_unreachable")
		return 1
	}
	defer db.Close()
	if err := store.CheckSchema(ctx, db.Pool()); err != nil {
		log.Error("ready.failed", "code", "service_unavailable", "reason", "database_migrations_required")
		return 1
	}
	admin, err := store.AnyAdminExists(ctx, db.Pool())
	if err != nil || !admin {
		log.Error("ready.failed", "code", "service_unavailable", "reason", "bootstrap_admin_required")
		return 1
	}
	if _, err := store.NewFS(cfg.ArtifactDir, time.Now); err != nil {
		log.Error("ready.failed", "code", "service_unavailable", "reason", "artifact_backend_unavailable")
		return 1
	}
	log.Info("ready.ok")
	return 0
}

func hasher() (*auth.Hasher, error) { return auth.NewHasher(auth.DefaultParams, 4, nil) }

func bootstrap(log *slog.Logger, cfg config.Config, existingIsSuccess bool) int {
	b, err := config.LoadBootstrap(config.Env)
	if err != nil {
		log.Error("boot.refused", "code", "invalid_config", "detail", err.Error())
		return exitConfig
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	db, err := store.Open(ctx, cfg.DatabaseURL.Reveal(), 2)
	if err != nil {
		log.Error("bootstrap.failed", "code", "service_unavailable")
		return 1
	}
	defer db.Close()
	preflight, cancelPreflight := context.WithTimeout(ctx, 10*time.Second)
	defer cancelPreflight()
	if err := db.Ping(preflight); err != nil {
		log.Error("boot.refused", "code", "service_unavailable", "reason", "database_unreachable")
		return 1
	}
	if err := store.CheckSchema(preflight, db.Pool()); err != nil {
		log.Error("boot.refused", "code", "service_unavailable", "reason", "database_migrations_required")
		return 1
	}
	h, err := hasher()
	if err != nil {
		return 1
	}
	hash, err := h.Hash(b.Password.Reveal())
	if err != nil {
		log.Error("bootstrap.failed", "code", "validation_failed", "reason", "password must be 12-128 characters")
		return exitConfig
	}
	id := uuid.New()
	err = db.Tx(ctx, func(q store.Q) error {
		if _, err := q.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext('bootstrap-admin'))`); err != nil {
			return err
		}
		if ok, err := store.AnyAdminExists(ctx, q); err != nil || ok {
			if err == nil {
				err = store.ErrConflict
			}
			return err
		}
		if err := store.InsertUser(ctx, q, id, b.Email, &hash, "admin"); err != nil {
			return err
		}
		if err := store.EnsureSystemUser(ctx, q); err != nil {
			return err
		}
		return audit.Write(ctx, q, audit.Entry{Action: audit.BootstrapAdmin, ResourceType: "user", ResourceID: &id})
	})
	switch {
	case errors.Is(err, store.ErrConflict):
		if existingIsSuccess {
			log.Info("bootstrap.exists", "code", "already_initialized")
			return 0
		}
		log.Warn("bootstrap.refused", "code", "conflict", "reason", "an admin already exists")
		return exitExists
	case err != nil:
		log.Error("bootstrap.failed", "code", "internal")
		return 1
	}
	log.Info("bootstrap.ok", "user_id", id)
	return 0
}

func serve(log *slog.Logger, cfg config.Config) int {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	enums, err := contracts.Load()
	if err != nil {
		log.Error("boot.refused", "code", "internal")
		return 1
	}
	db, err := store.Open(ctx, cfg.DatabaseURL.Reveal(), 10)
	if err != nil {
		log.Error("boot.refused", "code", "service_unavailable")
		return 1
	}
	defer db.Close()
	preflight, cancelPreflight := context.WithTimeout(ctx, 10*time.Second)
	defer cancelPreflight()
	if err := db.Ping(preflight); err != nil {
		log.Error("boot.refused", "code", "service_unavailable", "reason", "database_unreachable")
		return 1
	}
	if err := store.CheckSchema(preflight, db.Pool()); err != nil {
		log.Error("boot.refused", "code", "service_unavailable", "reason", "database_migrations_required")
		return 1
	}
	admin, err := store.AnyAdminExists(preflight, db.Pool())
	if err != nil || !admin {
		log.Error("boot.refused", "code", "service_unavailable", "reason", "bootstrap_admin_required")
		return 1
	}
	fs, err := store.NewFS(cfg.ArtifactDir, time.Now)
	if err != nil {
		log.Error("boot.refused", "code", "internal", "reason", "artifact backend")
		return 1
	}
	h, err := hasher()
	if err != nil {
		return 1
	}
	tok, err := auth.NewTokenService(auth.TokenConfig{Key: []byte(cfg.JWTKey.Reveal()), Issuer: cfg.JWTIssuer, Audience: cfg.JWTAudience,
		MaxLifetime: cfg.JWTMaxLifetime, Leeway: 10 * time.Second, Now: time.Now})
	if err != nil {
		log.Error("boot.refused", "code", "invalid_config")
		return exitConfig
	}
	sched := &scheduler.Pull{Limit: cfg.AdmissionLimit, MaxRuntime: cfg.MaxRuntimeMs, SeenWithin: 5 * time.Minute}
	agg := audit.NewAggregator(time.Minute, time.Now)
	referenceSeeds := cfg.Evaluation.ReferenceSeeds
	if referenceSeeds <= 1 {
		referenceSeeds = 0 // omitted on the wire: the single-reference default needs no field
	}
	profile := queue.EvaluationProfile{ID: cfg.Evaluation.ID, Version: cfg.Evaluation.Version, MinForgetN: cfg.Evaluation.MinForgetN,
		BootstrapB: cfg.Evaluation.BootstrapB, Confidence: cfg.Evaluation.Confidence, RetainSample: cfg.Evaluation.RetainSample,
		LossMargin: cfg.Evaluation.LossMargin, MIAMargin: cfg.Evaluation.MIAMargin, ASRFloor: cfg.Evaluation.ASRFloor,
		RetainDropMax: cfg.Evaluation.RetainDropMax, ReferenceSeeds: referenceSeeds}
	rs := &repair.Service{DB: db, FS: fs, Sched: sched, Thresholds: policy.DefaultThresholds(), NewID: uuid.New, Profile: profile,
		MaxDriftBytes: cfg.MaxUploadBytes, MinUpRate: 1024}
	ui, err := frontend.FS()
	if err != nil {
		log.Error("boot.refused", "code", "ui_embed_failed")
		return exitConfig
	}
	deps := api.Deps{UI: ui, Cfg: cfg, DB: db, Log: log, Contracts: enums, Now: time.Now, Agg: agg,
		Auth:   &auth.Service{Tokens: tok, Hasher: h, Throttle: auth.NewThrottle(time.Now), DB: db},
		Reg:    &registry.Service{DB: db, FS: fs, Sched: sched, Hasher: h, MaxUpload: cfg.MaxUploadBytes, MinUpRate: 1024, JobEnded: rs.OnJobEnded},
		Repair: rs,
		Worker: &workerapi.Service{DB: db, Sched: sched, Agg: agg, Log: log, Poll: 500 * time.Millisecond, MaxWait: 30 * time.Second,
			Sleep: sleepCtx, NewID: uuid.New, Repairs: rs, Drift: rs, Profile: profile}}
	app, routes, err := api.New(deps)
	if err == nil {
		err = api.Verify(app, routes)
	}
	if err != nil {
		log.Error("boot.refused", "code", "internal", "reason", "route registry")
		return 1
	}
	listener, err := net.Listen("tcp", cfg.ListenAddr)
	if err != nil {
		log.Error("server.failed", "code", "listen_failed")
		return 1
	}
	sweeper := &scheduler.Sweeper{DB: db, Now: time.Now, StaleAfter: cfg.StaleAfter, Log: log, OnFailed: rs.OnJobEnded}
	swDone := make(chan struct{})
	go func() { defer close(swDone); sweeper.Run(ctx, cfg.SweepInterval) }()
	mDone := make(chan struct{})
	if cfg.MetricsAddr == "" {
		close(mDone)
	} else {
		go func() {
			defer close(mDone)
			if err := api.ServeMetrics(ctx, cfg.MetricsAddr, api.MetricsHandler(api.NewDBMetricSource(db))); err != nil {
				log.Error("metrics.failed", "code", "internal")
			}
		}()
		log.Info("metrics.listening", "listen_addr", cfg.MetricsAddr)
	}
	errc := make(chan error, 1)
	go func() { errc <- app.Listener(listener) }()
	log.Info("server.listening", "listen_addr", cfg.ListenAddr)
	select {
	case <-ctx.Done():
		_ = app.ShutdownWithTimeout(35 * time.Second)
		<-swDone
		<-mDone
		log.Info("server.stopped")
		return 0
	case err := <-errc:
		log.Error("server.failed", "code", "internal", "err_type", errType(err))
		return 1
	}
}

func errType(err error) string {
	if err == nil {
		return "nil"
	}
	return "listen"
}

func sleepCtx(ctx context.Context, d time.Duration) {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
	case <-t.C:
	}
}
