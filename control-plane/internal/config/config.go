// Package config is the only place that reads the environment (instructions.md §5).
package config

import (
	"encoding/base64"
	"errors"
	"fmt"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
)

const (
	minJWTKeyBytes     = 32
	minDistinctBytes   = 16
	maxJWTLifetime     = 8 * time.Hour
	defaultListenAddr  = "127.0.0.1:8080"
	defaultJWTIssuer   = "lethe"
	defaultJWTLifetime = 8 * time.Hour
)

// Drift significance bounds (mirrored by policy.DriftAlphaMin/Max; config is a leaf and imports nothing internal).
const (
	DefaultDriftAlpha = 0.01
	MinDriftAlpha     = 1e-6
	MaxDriftAlpha     = 0.1
)

var placeholders = []string{"changeme", "secret", "replace_me", "password", "example"}

// Config is the typed, validated configuration. Never log or marshal it whole (SEC-SEC-04).
type Config struct {
	ListenAddr     string
	DatabaseURL    Secret
	JWTKey         Secret // raw key bytes
	JWTIssuer      string
	JWTAudience    string
	JWTMaxLifetime time.Duration
	ArtifactDir    string   // dev filesystem backend root (SEC-ART-07)
	AdmissionLimit int      // queued+running per backend (dev default 1)
	TrustedProxies []string // TRUSTED_PROXIES (SEC-API-11)
	MaxUploadBytes int64
	MaxRuntimeMs   map[string]int
	DriftAlpha     float64       // default KS significance level; a per-upload override stays within [MinDriftAlpha, MaxDriftAlpha]
	MetricsAddr    string        // optional loopback-only metrics listener; empty = disabled (SEC-FS-03)
	StaleAfter     time.Duration // no receipt for this long ⇒ stale (90 s, lethe.md §9.8)
	SweepInterval  time.Duration // scheduler tick (15 s)
	Evaluation     EvaluationProfile
}

// EvaluationProfile is non-secret, frozen into each evaluation job at creation (R-STAT).
type EvaluationProfile struct {
	ID, Version                                         string
	MinForgetN, BootstrapB, RetainSample                int
	ReferenceSeeds                                      int
	Confidence, LossMargin, MIAMargin, DivergenceMargin float64
	ASRFloor, ASRGapMax, RetainDropMax                  float64
}

// Env reads one variable; entry points pass it to loaders so os.Getenv stays inside config.
func Env(k string) string { return os.Getenv(k) }

// FromEnv loads configuration from the process environment.
func FromEnv() (Config, error) { return Load(os.Getenv) }

// Load reads and validates configuration; any failure must stop the boot before a port opens.
// Error text names variables only, never values (SEC-SEC-07).
func Load(getenv func(string) string) (Config, error) {
	var errs []error
	c := Config{
		ListenAddr:     orDefault(getenv("LETHE_LISTEN_ADDR"), defaultListenAddr),
		JWTIssuer:      orDefault(getenv("LETHE_JWT_ISSUER"), defaultJWTIssuer),
		JWTAudience:    getenv("LETHE_JWT_AUDIENCE"),
		JWTMaxLifetime: defaultJWTLifetime,
		ArtifactDir:    orDefault(getenv("LETHE_ARTIFACT_DIR"), ".data/artifacts"),
		AdmissionLimit: 1,
		MaxUploadBytes: 64 << 20,
		StaleAfter:     90 * time.Second,
		SweepInterval:  15 * time.Second,
		MaxRuntimeMs:   map[string]int{"train": 600000, "unlearn": 3600000, "evaluate": 600000, "drift_check": 600000},
		Evaluation:     DefaultEvaluationProfile(),
	}
	if v := getenv("TRUSTED_PROXIES"); v != "" {
		for _, p := range strings.Split(v, ",") {
			if p = strings.TrimSpace(p); p != "" {
				c.TrustedProxies = append(c.TrustedProxies, p)
			}
		}
	}
	c.DriftAlpha = DefaultDriftAlpha
	if v := getenv("LETHE_DRIFT_ALPHA"); v != "" {
		f, err := strconv.ParseFloat(v, 64)
		if err != nil || !(f >= MinDriftAlpha && f <= MaxDriftAlpha) { // also rejects NaN
			errs = append(errs, errors.New("LETHE_DRIFT_ALPHA must be 0.000001..0.1"))
		} else {
			c.DriftAlpha = f
		}
	}
	if v := getenv("LETHE_METRICS_ADDR"); v != "" {
		if !IsLoopbackAddr(v) {
			errs = append(errs, errors.New("LETHE_METRICS_ADDR must be a loopback host:port"))
		} else {
			c.MetricsAddr = v
		}
	}
	if v := getenv("LETHE_ADMISSION_LIMIT"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > 1000 {
			errs = append(errs, errors.New("LETHE_ADMISSION_LIMIT must be 1..1000"))
		} else {
			c.AdmissionLimit = n
		}
	}
	if v := getenv("LETHE_EVALUATION_PROFILE_FILE"); v != "" {
		if p, err := loadProfileFile(v, c.Evaluation); err != nil {
			errs = append(errs, err)
		} else {
			c.Evaluation = p
		}
	}
	if v := getenv("LETHE_REFERENCE_SEEDS"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > 5 {
			errs = append(errs, errors.New("LETHE_REFERENCE_SEEDS must be 1..5"))
		} else {
			c.Evaluation.ReferenceSeeds = n
		}
	}
	if v := getenv("LETHE_MAX_UPLOAD_BYTES"); v != "" {
		n, err := strconv.ParseInt(v, 10, 64)
		if err != nil || n < 1 || n > 1<<30 {
			errs = append(errs, errors.New("LETHE_MAX_UPLOAD_BYTES must be 1..1073741824"))
		} else {
			c.MaxUploadBytes = n
		}
	}
	for _, e := range []struct {
		name string
		dst  *time.Duration
		min  int
		max  int
	}{{"LETHE_STALE_AFTER_S", &c.StaleAfter, 5, 3600}, {"LETHE_SWEEP_INTERVAL_S", &c.SweepInterval, 1, 300}} {
		if v := getenv(e.name); v != "" {
			n, err := strconv.Atoi(v)
			if err != nil || n < e.min || n > e.max {
				errs = append(errs, errors.New(e.name+" out of range"))
			} else {
				*e.dst = time.Duration(n) * time.Second
			}
		}
	}
	if c.JWTAudience == "" {
		errs = append(errs, errors.New("LETHE_JWT_AUDIENCE is required"))
	}
	if v := getenv("LETHE_JWT_MAX_LIFETIME"); v != "" {
		d, err := time.ParseDuration(v)
		if err != nil || d <= 0 || d > maxJWTLifetime {
			errs = append(errs, errors.New("LETHE_JWT_MAX_LIFETIME must be a positive duration <= 8h"))
		} else {
			c.JWTMaxLifetime = d
		}
	}
	key, err := parseJWTKey(getenv("JWT_SIGNING_KEY"))
	if err != nil {
		errs = append(errs, err)
	}
	c.JWTKey = key
	dsn, err := parseDatabaseURL(getenv("DATABASE_URL"))
	if err != nil {
		errs = append(errs, err)
	}
	c.DatabaseURL = dsn
	if len(errs) > 0 {
		return Config{}, errors.Join(errs...)
	}
	return c, nil
}

func orDefault(v, d string) string {
	if v == "" {
		return d
	}
	return v
}

func hasPlaceholder(s string) bool {
	l := strings.ToLower(s)
	for _, p := range placeholders {
		if strings.Contains(l, p) {
			return true
		}
	}
	return false
}

func parseJWTKey(raw string) (Secret, error) {
	bad := errors.New("JWT_SIGNING_KEY must be base64 of >= 32 random bytes (not a placeholder)")
	if raw == "" || hasPlaceholder(raw) {
		return Secret{}, bad
	}
	b, err := base64.StdEncoding.DecodeString(raw)
	if err != nil {
		if b, err = base64.RawURLEncoding.DecodeString(raw); err != nil {
			return Secret{}, bad
		}
	}
	if len(b) < minJWTKeyBytes {
		return Secret{}, bad
	}
	seen := map[byte]struct{}{}
	for _, x := range b {
		seen[x] = struct{}{}
	}
	if len(seen) < minDistinctBytes {
		return Secret{}, bad
	}
	return NewSecret(string(b)), nil
}

func parseDatabaseURL(raw string) (Secret, error) {
	bad := errors.New("DATABASE_URL must be a postgres URL (verify-full required for non-loopback hosts)")
	if raw == "" || hasPlaceholder(strings.ReplaceAll(raw, "password", "")) {
		return Secret{}, bad
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "postgres" && u.Scheme != "postgresql") || u.Hostname() == "" {
		return Secret{}, bad
	}
	switch u.Hostname() {
	case "127.0.0.1", "localhost", "::1":
	default:
		if u.Query().Get("sslmode") != "verify-full" {
			return Secret{}, fmt.Errorf("%w", bad) // SEC-DB-03
		}
	}
	return NewSecret(raw), nil
}

// LoadMigrator reads the migrator DSN (separate credential, SEC-DB-01); used only by the migrate command.
func LoadMigrator(getenv func(string) string) (Secret, error) {
	return parseDatabaseURL(getenv("MIGRATOR_DATABASE_URL"))
}

// Bootstrap carries the first-admin inputs (SEC-SEC-08).
type Bootstrap struct {
	Email    string
	Password Secret
}

// LoadBootstrap reads the bootstrap admin inputs from the environment.
func LoadBootstrap(getenv func(string) string) (Bootstrap, error) {
	e, p := strings.TrimSpace(getenv("LETHE_BOOTSTRAP_ADMIN_EMAIL")), getenv("LETHE_BOOTSTRAP_ADMIN_PASSWORD")
	if e == "" || p == "" {
		return Bootstrap{}, errors.New("LETHE_BOOTSTRAP_ADMIN_EMAIL and LETHE_BOOTSTRAP_ADMIN_PASSWORD are required")
	}
	return Bootstrap{Email: e, Password: NewSecret(p)}, nil
}

// Safe returns the non-secret settings that boot logs may print (SEC-SEC-04).
func (c Config) Safe() map[string]string {
	host := ""
	if u, err := url.Parse(c.DatabaseURL.Reveal()); err == nil {
		host = u.Host + u.Path
	}
	return map[string]string{
		"listen_addr": c.ListenAddr, "jwt_issuer": c.JWTIssuer, "jwt_audience": c.JWTAudience,
		"jwt_max_lifetime": c.JWTMaxLifetime.String(), "database": host,
		"admission_limit": strconv.Itoa(c.AdmissionLimit),
		"drift_alpha":     strconv.FormatFloat(c.DriftAlpha, 'g', -1, 64), "metrics_addr": c.MetricsAddr,
	}
}
