// Package contracts embeds the single-source wire enums and error catalogue (instructions.md §5).
package contracts

import (
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"sort"
	"sync"
)

//go:embed enums.json
var enumsJSON []byte

// ErrorSpec is one entry of the error catalogue.
type ErrorSpec struct {
	HTTP      int  `json:"http"`
	Retryable bool `json:"retryable"`
}

// FailCodeSpec describes a code a worker may report on /fail. Retryable is decided here, by the server, never by the
// worker (lethe_implementation.md §4): a retryable failure is re-queued with its checkpoint, the rest are terminal.
type FailCodeSpec struct {
	Retryable bool `json:"retryable"`
}

// MetricRange bounds one platform evaluation metric (lethe.md §10: metric values are finite and range-checked).
type MetricRange struct {
	Min     float64 `json:"min"`
	Max     float64 `json:"max"`
	Integer bool    `json:"integer"`
}

// Enums mirrors enums.json.
type Enums struct {
	Version      string                  `json:"version"`
	Roles        []string                `json:"roles"`
	JobStatus    []string                `json:"job_status"`
	JobType      []string                `json:"job_type"`
	Backend      []string                `json:"backend_type"`
	Hardware     []string                `json:"hardware"`
	Guarantee    []string                `json:"guarantee"`
	RepairType   []string                `json:"repair_type"`
	RepairStatus []string                `json:"repair_status"`
	Errors       map[string]ErrorSpec    `json:"errors"`
	WorkerFail   map[string]FailCodeSpec `json:"worker_fail_codes"`
	EvalMetrics  map[string]MetricRange  `json:"eval_metrics"`
	LogEvents    []string                `json:"log_events"`
}

// Load parses the embedded catalogue; failure is a build defect and stops boot.
func Load() (Enums, error) {
	var e Enums
	if err := json.Unmarshal(enumsJSON, &e); err != nil {
		return Enums{}, fmt.Errorf("contracts: %w", err)
	}
	return e, nil
}

// Default parses the embedded catalogue once and shares the read-only result. Callers must not mutate it.
var Default = sync.OnceValues(Load)

// ErrBadMetrics is returned by CheckEvalMetrics; the caller fails the job as invalid_result (non-retryable).
var ErrBadMetrics = errors.New("evaluation metrics outside the contract")

// EvalMetricNames lists the metrics every evaluation result must carry, sorted.
func (e Enums) EvalMetricNames() []string {
	out := make([]string, 0, len(e.EvalMetrics))
	for n := range e.EvalMetrics {
		out = append(out, n)
	}
	sort.Strings(out)
	return out
}

// CheckEvalMetrics requires exactly the catalogue's metrics, each finite, inside its range and, where declared,
// integral. A missing table fails closed: no table means nothing can be accepted.
func (e Enums) CheckEvalMetrics(m map[string]float64) error {
	if len(e.EvalMetrics) == 0 || len(m) != len(e.EvalMetrics) {
		return ErrBadMetrics
	}
	for name, r := range e.EvalMetrics {
		v, ok := m[name]
		if !ok || math.IsNaN(v) || math.IsInf(v, 0) || v < r.Min || v > r.Max || (r.Integer && v != math.Trunc(v)) {
			return ErrBadMetrics
		}
	}
	return nil
}
