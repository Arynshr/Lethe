package workerapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"regexp"

	"lethe/control-plane/internal/audit"
	"lethe/control-plane/internal/store"
)

const (
	maxManifests   = 16
	maxSchemaBytes = 16384
)

var (
	strategyName = regexp.MustCompile(`^[a-z][a-z0-9_]{0,62}$`)
	semver       = regexp.MustCompile(`^[0-9]{1,4}\.[0-9]{1,4}\.[0-9]{1,4}$`)
)

// Manifest is the strictly typed strategy manifest: data only, never executed (SEC-WRK-13).
type Manifest struct {
	Name                    string          `json:"name"`
	Version                 string          `json:"version"`
	APIVersion              string          `json:"api_version"`
	MinHardware             string          `json:"min_hardware"`
	ExactUnlearning         *bool           `json:"exact_unlearning"`
	SupportedMetrics        []string        `json:"supported_metrics"`
	MaxStateBytes           *int64          `json:"max_state_bytes"`
	MaxRuntimeMs            *int            `json:"max_runtime_ms"`
	JobSpecSchema           json.RawMessage `json:"job_spec_schema"`
	ManifestSchemaVersion   string          `json:"manifest_schema_version,omitempty"`
	CompatibleTemplates     []string        `json:"compatible_templates,omitempty"`
	CompatibleTrainingModes []string        `json:"compatible_training_modes,omitempty"`
	MaxParameterCount       *int            `json:"max_parameter_count,omitempty"`
	ParameterSchema         json.RawMessage `json:"parameter_schema,omitempty"`
}

// Validate rejects anything outside the manifest contract; unknown fields are already refused by the decoder.
func (m Manifest) Validate() error {
	schema := bytes.TrimSpace(m.JobSpecSchema)
	switch {
	case !strategyName.MatchString(m.Name), !semver.MatchString(m.Version), m.APIVersion != apiVersion,
		m.MinHardware != "cpu" && m.MinHardware != "gpu", m.ExactUnlearning == nil,
		m.MaxStateBytes == nil || *m.MaxStateBytes < 1 || *m.MaxStateBytes > maxSizeBytes,
		m.MaxRuntimeMs == nil || *m.MaxRuntimeMs < 1 || *m.MaxRuntimeMs > 86400000,
		len(m.SupportedMetrics) > 16,
		len(schema) < 2 || len(schema) > maxSchemaBytes || schema[0] != '{':
		return ErrInvalidPayload
	}
	for _, s := range m.SupportedMetrics {
		if !metricName.MatchString(s) {
			return ErrInvalidPayload
		}
	}
	if m.ManifestSchemaVersion != "" && m.ManifestSchemaVersion != "v2" {
		return ErrInvalidPayload
	}
	if m.ManifestSchemaVersion == "v2" {
		if len(m.CompatibleTemplates) == 0 || len(m.CompatibleTemplates) > 8 ||
			len(m.CompatibleTrainingModes) == 0 || len(m.CompatibleTrainingModes) > 2 ||
			m.MaxParameterCount == nil || *m.MaxParameterCount < 1 || *m.MaxParameterCount > 1_000_000 ||
			len(bytes.TrimSpace(m.ParameterSchema)) < 2 || len(m.ParameterSchema) > maxSchemaBytes {
			return ErrInvalidPayload
		}
		for _, mode := range m.CompatibleTrainingModes {
			if mode != "standard" && mode != "sisa" {
				return ErrInvalidPayload
			}
		}
	}
	return nil
}

// RegisterStrategies stores new manifests disabled. A changed manifest for an existing (name, version)
// is rejected and audited (SEC-WRK-13); an identical re-registration is idempotent.
func (s *Service) RegisterStrategies(ctx context.Context, w store.Worker, ms []Manifest) error {
	if len(ms) == 0 || len(ms) > maxManifests {
		return ErrInvalidPayload
	}
	for i := range ms {
		if err := ms[i].Validate(); err != nil {
			return err
		}
	}
	for _, m := range ms {
		body, err := json.Marshal(m)
		if err != nil {
			return ErrInvalidPayload
		}
		err = s.DB.Tx(ctx, func(q store.Q) error {
			id := s.NewID()
			existing, err := store.RegisterStrategy(ctx, q, id, m.Name, m.Version, m.APIVersion, body, w.ID)
			if err != nil || existing {
				return err
			}
			return audit.Write(ctx, q, audit.Entry{Action: audit.StrategyRegister, ResourceType: "strategy", ResourceID: &id})
		})
		if errors.Is(err, store.ErrConflict) {
			wid := w.ID
			_ = s.DB.Tx(ctx, func(q store.Q) error {
				return audit.Write(ctx, q, audit.Entry{Action: audit.ManifestConflict, ResourceType: "worker", ResourceID: &wid})
			})
			return err
		}
		if err != nil {
			return err
		}
	}
	return nil
}
