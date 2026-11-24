package api

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"regexp"
	"sort"
	"strings"
	"time"

	"lethe/control-plane/internal/config"
	"lethe/control-plane/internal/store"
)

// MetricRow is one gauge sample: a family, up to two enum label values and a count. Never IDs, users or free text.
type MetricRow struct {
	Family, L1, L2 string
	N              int64
}

// MetricSource supplies scrape-time counts.
type MetricSource interface {
	MetricCounts(ctx context.Context) ([]MetricRow, error)
}

var (
	labelValue     = regexp.MustCompile(`^[a-z_]{1,32}$`)
	metricFamilies = map[string][2]string{"lethe_jobs": {"type", "status"}, "lethe_repairs": {"type", "status"}, "lethe_drift_events": {"triggered", ""}}
)

// RenderMetrics writes Prometheus text exposition. Unknown families, non-enum label values and negative counts are
// dropped, so no caller can smuggle an identifier or injection into the output.
func RenderMetrics(rows []MetricRow) string {
	ok := make([]MetricRow, 0, len(rows))
	for _, r := range rows {
		keys, known := metricFamilies[r.Family]
		if !known || r.N < 0 || !labelValue.MatchString(r.L1) || (keys[1] != "" && !labelValue.MatchString(r.L2)) {
			continue
		}
		ok = append(ok, r)
	}
	sort.Slice(ok, func(i, j int) bool {
		a, b := ok[i], ok[j]
		if a.Family != b.Family {
			return a.Family < b.Family
		}
		if a.L1 != b.L1 {
			return a.L1 < b.L1
		}
		return a.L2 < b.L2
	})
	var sb strings.Builder
	last := ""
	for _, r := range ok {
		keys := metricFamilies[r.Family]
		if r.Family != last {
			fmt.Fprintf(&sb, "# TYPE %s gauge\n", r.Family)
			last = r.Family
		}
		if keys[1] == "" {
			fmt.Fprintf(&sb, "%s{%s=%q} %d\n", r.Family, keys[0], r.L1, r.N)
		} else {
			fmt.Fprintf(&sb, "%s{%s=%q,%s=%q} %d\n", r.Family, keys[0], r.L1, keys[1], r.L2, r.N)
		}
	}
	return sb.String()
}

// MetricsHandler serves GET /metrics only. It exists solely on the loopback listener (SEC-API-13).
func MetricsHandler(src MetricSource) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Cache-Control", "no-store")
		h.Set("X-Content-Type-Options", "nosniff")
		if r.URL.Path != "/metrics" {
			http.NotFound(w, r)
			return
		}
		if r.Method != http.MethodGet {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
		defer cancel()
		rows, err := src.MetricCounts(ctx)
		if err != nil {
			http.Error(w, "unavailable", http.StatusServiceUnavailable) // no internals
			return
		}
		h.Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
		_, _ = w.Write([]byte(RenderMetrics(rows)))
	})
}

// ServeMetrics runs the metrics listener until ctx ends. It refuses any non-loopback address (SEC-FS-05) and owns its
// shutdown.
func ServeMetrics(ctx context.Context, addr string, h http.Handler) error {
	if !config.IsLoopbackAddr(addr) {
		return errors.New("metrics listener must be loopback")
	}
	srv := &http.Server{Addr: addr, Handler: h, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 10 * time.Second,
		WriteTimeout: 10 * time.Second, IdleTimeout: 30 * time.Second, MaxHeaderBytes: 8 << 10}
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return err
	}
	errc := make(chan error, 1)
	go func() { errc <- srv.Serve(ln) }()
	select {
	case <-ctx.Done():
		sctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		return srv.Shutdown(sctx)
	case err := <-errc:
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return err
	}
}

type dbSource struct{ db *store.DB }

// NewDBMetricSource computes gauges from the database at scrape time (read-only aggregates).
func NewDBMetricSource(db *store.DB) MetricSource { return dbSource{db: db} }

func (d dbSource) MetricCounts(ctx context.Context) ([]MetricRow, error) {
	rows, err := store.MetricCounts(ctx, d.db.Pool())
	if err != nil {
		return nil, err
	}
	out := make([]MetricRow, 0, len(rows))
	for _, r := range rows {
		out = append(out, MetricRow{Family: r.Family, L1: r.L1, L2: r.L2, N: r.N})
	}
	return out, nil
}
