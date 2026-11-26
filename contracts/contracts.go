// Package contracts embeds the single-source wire enums and error catalogue (instructions.md §5).
package contracts

import (
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
	"sync"
)

//go:embed enums.json
var enumsJSON []byte

//go:embed model-templates.json
var templatesJSON []byte

//go:embed metric-catalog.json
var metricCatalogJSON []byte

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
	Version            string                  `json:"version"`
	Roles              []string                `json:"roles"`
	JobStatus          []string                `json:"job_status"`
	JobType            []string                `json:"job_type"`
	Backend            []string                `json:"backend_type"`
	Hardware           []string                `json:"hardware"`
	Guarantee          []string                `json:"guarantee"`
	RepairType         []string                `json:"repair_type"`
	RepairStatus       []string                `json:"repair_status"`
	Errors             map[string]ErrorSpec    `json:"errors"`
	WorkerFail         map[string]FailCodeSpec `json:"worker_fail_codes"`
	EvalMetrics        map[string]MetricRange  `json:"eval_metrics"`
	LogEvents          []string                `json:"log_events"`
	EvaluationKind     []string                `json:"evaluation_kind"`
	Justification      []string                `json:"justification_category"`
	PrecheckOutcome    []string                `json:"precheck_outcome"`
	RuleState          []string                `json:"rule_state"`
	StrategyIneligible []string                `json:"strategy_ineligibility"`
	ResidualRisk       []string                `json:"residual_risk"`
}

// Parameter describes one bounded, declarative template/strategy input. Clients render this data; they never
// select code, modules or paths.
type Parameter struct {
	Type    string   `json:"type"`
	Minimum *float64 `json:"minimum,omitempty"`
	Maximum *float64 `json:"maximum,omitempty"`
	Default any      `json:"default"`
	Enum    []string `json:"enum,omitempty"`
}

// ModelTemplate is one immutable, build-time-installed model template.
type ModelTemplate struct {
	Name            string               `json:"name"`
	Version         string               `json:"version"`
	Task            string               `json:"task"`
	FeatureTypes    []string             `json:"feature_types"`
	TrainingModes   []string             `json:"training_modes"`
	ArtifactFormat  string               `json:"artifact_format"`
	MaxFeatures     int                  `json:"max_features"`
	MaxClasses      int                  `json:"max_classes"`
	MaxParameters   int                  `json:"max_parameters"`
	ParameterSchema map[string]Parameter `json:"parameter_schema"`
}

// TemplateCatalogue is the immutable template wire document.
type TemplateCatalogue struct {
	Version   string          `json:"version"`
	Templates []ModelTemplate `json:"templates"`
}

// MetricSpec defines one closed aggregate metric.
type MetricSpec struct {
	Minimum   float64 `json:"minimum"`
	Maximum   float64 `json:"maximum"`
	Direction string  `json:"direction"`
}

// MetricCatalogue defines the closed metric names and interval grammar.
type MetricCatalogue struct {
	Version  string                `json:"version"`
	Subjects []string              `json:"subjects"`
	Sets     []string              `json:"sets"`
	Metrics  map[string]MetricSpec `json:"metrics"`
	Suffixes []string              `json:"suffixes"`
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

// LoadTemplates parses the embedded, build-time-only template catalogue.
func LoadTemplates() (TemplateCatalogue, error) {
	var c TemplateCatalogue
	if err := json.Unmarshal(templatesJSON, &c); err != nil {
		return TemplateCatalogue{}, fmt.Errorf("template contracts: %w", err)
	}
	if c.Version == "" || len(c.Templates) == 0 {
		return TemplateCatalogue{}, errors.New("template contracts: empty catalogue")
	}
	return c, nil
}

// Templates parses the catalogue once. Callers must treat it as read-only.
var Templates = sync.OnceValues(LoadTemplates)

// FindTemplate resolves an exact immutable template identity.
func (c TemplateCatalogue) FindTemplate(name, version string) (ModelTemplate, bool) {
	for _, t := range c.Templates {
		if t.Name == name && t.Version == version {
			return t, true
		}
	}
	return ModelTemplate{}, false
}

// LoadMetricCatalogue parses the closed evidence metric catalogue.
func LoadMetricCatalogue() (MetricCatalogue, error) {
	var c MetricCatalogue
	if err := json.Unmarshal(metricCatalogJSON, &c); err != nil {
		return MetricCatalogue{}, fmt.Errorf("metric contracts: %w", err)
	}
	if c.Version == "" || len(c.Metrics) == 0 {
		return MetricCatalogue{}, errors.New("metric contracts: empty catalogue")
	}
	return c, nil
}

// Metrics parses the catalogue once. Callers must treat it as read-only.
var Metrics = sync.OnceValues(LoadMetricCatalogue)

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

// CheckEvidenceMetrics validates aggregate v2 evidence names, intervals and catalogue bounds. Candidate results are
// intentionally extensible within this closed grammar, unlike the fixed legacy evaluate.v1 metric table.
func (c MetricCatalogue) CheckEvidenceMetrics(m map[string]float64) error {
	if len(c.Metrics) == 0 || len(m) == 0 || len(m) > 200 {
		return ErrBadMetrics
	}
	suffix := map[string]bool{"ci_low": true, "ci_high": true, "n": true}
	baseName := func(name string) (string, string) {
		parts := strings.Split(name, ".")
		if len(parts) > 1 && suffix[parts[len(parts)-1]] {
			return strings.Join(parts[:len(parts)-1], "."), parts[len(parts)-1]
		}
		return name, ""
	}
	for name, value := range m {
		if math.IsNaN(value) || math.IsInf(value, 0) {
			return ErrBadMetrics
		}
		base, end := baseName(name)
		parts := strings.Split(base, ".")
		valid, metric := false, ""
		if len(parts) == 3 {
			valid = contains(c.Subjects, parts[0]) && contains(c.Sets, parts[1])
			metric = parts[2]
			if parts[0] == "ref" && parts[1] == "holdout" && parts[2] == "prediction_divergence" {
				valid = true
			}
			if (parts[0] == "delta" || parts[0] == "gap") && contains(c.Sets, parts[1]) {
				valid = true
			}
		} else if base == "ref.param_l2" && end == "" {
			valid, metric = true, "param_l2"
		}
		spec, known := c.Metrics[metric]
		if !valid || !known || end == "n" && (value < 0 || value != math.Trunc(value)) {
			return ErrBadMetrics
		}
		if end != "n" && parts[0] != "delta" && parts[0] != "gap" && (value < spec.Minimum || value > spec.Maximum) {
			return ErrBadMetrics
		}
	}
	for _, name := range []string{"base.retain.accuracy", "cand.retain.accuracy", "ref.retain.accuracy", "delta.retain.accuracy", "ref.holdout.prediction_divergence"} {
		point, a := m[name]
		low, b := m[name+".ci_low"]
		high, d := m[name+".ci_high"]
		n, e := m[name+".n"]
		if !a || !b || !d || !e || math.IsNaN(point) || low > high || n < 0 || n != math.Trunc(n) {
			return ErrBadMetrics
		}
	}
	return nil
}

func contains(values []string, value string) bool {
	for _, candidate := range values {
		if candidate == value {
			return true
		}
	}
	return false
}
