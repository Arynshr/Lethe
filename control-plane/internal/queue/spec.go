package queue

import (
	"github.com/google/uuid"

	"lethe/control-plane/internal/config"
)

// SpecVersionTrain is job_spec_schema_version for train jobs.
const SpecVersionTrain = "train.v1"
const SpecVersionTrainV2 = "train.v2"

// SpecVersionSISATrain is job_spec_schema_version for strategy (SISA) train jobs.
const SpecVersionSISATrain = "sisa_train.v1"

// SpecVersionSISAUnlearn / SpecVersionEvaluate are job_spec_schema_version for repair jobs (Phase 2).
const (
	SpecVersionSISAUnlearn = "sisa_unlearn.v1"
	SpecVersionUnlearnV2   = "unlearn.v2"
	SpecVersionEvaluate    = "evaluate.v1"
	SpecVersionEvaluateV2  = "evaluate.v2"
)

// SpecVersionDriftCheck is job_spec_schema_version for drift_check jobs (Phase 3).
const SpecVersionDriftCheck = "drift_check.v1"

// SpecVersionDriftCheckV2 adds the labelled regression comparison (ADR-0015). Workers that only know v1 fail such a
// job non-retryably as `unsupported`, so deploy workers before the control plane for this change.
const SpecVersionDriftCheckV2 = "drift_check.v2"

// ArtifactRef is an internal key + sha256 handed to a worker (never returned to users).
type ArtifactRef struct {
	Key      string `json:"key"`
	Checksum string `json:"checksum"`
}

// StrategyRef names the registered, enabled strategy a job runs (resolved from the DB, SEC-WRK-08).
type StrategyRef struct {
	Name    string `json:"name"`
	Version string `json:"version"`
}

// Slot is a server-allocated output artifact slot; the key is generated server-side (SEC-ART-04).
type Slot struct {
	SlotID uuid.UUID `json:"slot_id"`
	Kind   string    `json:"kind"`
	Key    string    `json:"key"`
}

// DatasetRef is the job's input dataset (internal key; never returned to users).
type DatasetRef struct {
	Key       string       `json:"key"`
	Checksum  string       `json:"checksum"`
	SizeBytes int64        `json:"size_bytes"`
	Exclusion *ArtifactRef `json:"exclusion,omitempty"` // cumulative tombstones; the worker's DataReader always applies it
}

// TrainParams are the bounded tunables of a train job.
type TrainParams struct {
	Seed         int `json:"seed"`
	MaxIter      int `json:"max_iter"`
	Shards       int `json:"shards,omitempty"`         // strategy jobs only
	ShardDelayMs int `json:"shard_delay_ms,omitempty"` // bounded pacing knob for fault tests
}

// TemplateRef resolves only build-time-installed code.
type TemplateRef struct {
	Name    string `json:"name"`
	Version string `json:"version"`
}

// TemplateParams are the complete bounded parameters for the two installed numpy templates.
type TemplateParams struct {
	Epochs       int     `json:"epochs"`
	BatchSize    int     `json:"batch_size"`
	LearningRate float64 `json:"learning_rate"`
	L2           float64 `json:"l2"`
	Seed         int     `json:"seed"`
	HiddenUnits  int     `json:"hidden_units,omitempty"`
	Shards       int     `json:"shards,omitempty"`
}

// TrainSpecV2 fixes the model template and mode from the model row; clients cannot select modules or code.
type TrainSpecV2 struct {
	Kind             string         `json:"kind"`
	ModelID          uuid.UUID      `json:"model_id"`
	DatasetVersionID uuid.UUID      `json:"dataset_version_id"`
	Dataset          DatasetRef     `json:"dataset"`
	Template         TemplateRef    `json:"template"`
	TrainingMode     string         `json:"training_mode"`
	Parameters       TemplateParams `json:"parameters"`
	Slots            []Slot         `json:"slots"`
	CheckpointPrefix string         `json:"checkpoint_prefix"`
}

// Spec is the job_spec built only from DB rows (SEC-WRK-08).
type Spec struct {
	Kind             string          `json:"kind"`
	ModelID          uuid.UUID       `json:"model_id"`
	DatasetVersionID uuid.UUID       `json:"dataset_version_id"`
	Dataset          DatasetRef      `json:"dataset"`
	Slots            []Slot          `json:"slots"`
	CheckpointPrefix string          `json:"checkpoint_prefix"`
	Params           TrainParams     `json:"params"`
	Strategy         *StrategyRef    `json:"strategy,omitempty"`
	Template         *TemplateRef    `json:"template,omitempty"`
	TrainingMode     string          `json:"training_mode,omitempty"`
	Parameters       *TemplateParams `json:"parameters,omitempty"`
}

// CandidateDataset is the pre-allocated derived dataset version an unlearn job will produce.
type CandidateDataset struct {
	VersionID uuid.UUID `json:"version_id"`
	Key       string    `json:"key"`
}

// UnlearnSpec is the `sisa_unlearn.v1` job_spec. Slots are empty until the worker's /plan is allowed (server-allocated).
type UnlearnSpec struct {
	Kind             string           `json:"kind"`
	Strategy         StrategyRef      `json:"strategy"`
	RepairID         uuid.UUID        `json:"repair_id"`
	ModelID          uuid.UUID        `json:"model_id"`
	DatasetVersionID uuid.UUID        `json:"dataset_version_id"`
	Dataset          DatasetRef       `json:"dataset"`
	BaseModel        ArtifactRef      `json:"base_model"`
	IDList           ArtifactRef      `json:"id_list"`
	CandidateDataset CandidateDataset `json:"candidate_dataset"`
	Slots            []Slot           `json:"slots"`
	CheckpointPrefix string           `json:"checkpoint_prefix"`
	StrategyParams   map[string]any   `json:"strategy_params,omitempty"`
}

// EvaluationProfile is frozen into an evaluation job at creation. Later config changes never reinterpret history.
type EvaluationProfile struct {
	ID               string  `json:"id"`
	Version          string  `json:"version"`
	MinForgetN       int     `json:"min_forget_n"`
	BootstrapB       int     `json:"bootstrap_b"`
	Confidence       float64 `json:"confidence"`
	RetainSample     int     `json:"retain_sample"`
	LossMargin       float64 `json:"loss_margin"`
	DivergenceMargin float64 `json:"divergence_margin,omitempty"`
	MIAMargin        float64 `json:"mia_margin"`
	ASRFloor         float64 `json:"asr_floor"`
	ASRGapMax        float64 `json:"asr_gap_max,omitempty"`
	RetainDropMax    float64 `json:"retain_drop_max"`
	// ReferenceSeeds > 1 runs that many reference retrains (ADR-0012). Omitted when 1 so older workers (strict schema) keep working.
	ReferenceSeeds int `json:"reference_seeds,omitempty"`
}

// ProfileFromConfig converts the validated process profile to its wire form. ReferenceSeeds of 1 is omitted so older
// workers with a strict schema keep working (ADR-0012).
func ProfileFromConfig(c config.EvaluationProfile) EvaluationProfile {
	seeds := c.ReferenceSeeds
	if seeds <= 1 {
		seeds = 0
	}
	return EvaluationProfile{ID: c.ID, Version: c.Version, MinForgetN: c.MinForgetN, BootstrapB: c.BootstrapB, Confidence: c.Confidence,
		RetainSample: c.RetainSample, LossMargin: c.LossMargin, DivergenceMargin: c.DivergenceMargin,
		MIAMargin: c.MIAMargin, ASRFloor: c.ASRFloor,
		RetainDropMax: c.RetainDropMax, ASRGapMax: c.ASRGapMax, ReferenceSeeds: seeds}
}

// DefaultEvaluationProfile is the built-in profile, the only fallback when a service is built without one.
func DefaultEvaluationProfile() EvaluationProfile {
	return ProfileFromConfig(config.DefaultEvaluationProfile())
}

// BackdoorProbe is declarative bounded probe data; it never selects code.
type BackdoorProbe struct {
	FeatureIndices []int     `json:"feature_indices"`
	Values         []float64 `json:"values"`
	TargetClass    int       `json:"target_class"`
}

// EvaluateSpecV2 covers dataset validation, baseline, influence pre-check and candidate comparison. Fields not
// relevant to a kind stay absent; workers validate the exact per-kind shape before any read.
type EvaluateSpecV2 struct {
	Kind                        string             `json:"kind"`
	EvaluationKind              string             `json:"evaluation_kind"`
	RepairID                    *uuid.UUID         `json:"repair_id,omitempty"`
	ModelID                     *uuid.UUID         `json:"model_id,omitempty"`
	ModelVersionID              *uuid.UUID         `json:"model_version_id,omitempty"`
	ReferenceBaseModelVersionID *uuid.UUID         `json:"reference_base_model_version_id,omitempty"`
	DatasetVersionID            uuid.UUID          `json:"dataset_version_id"`
	Dataset                     DatasetRef         `json:"dataset"`
	BaseModel                   *ArtifactRef       `json:"base_model,omitempty"`
	CandidateModel              *ArtifactRef       `json:"candidate_model,omitempty"`
	CandidateExclusion          *ArtifactRef       `json:"candidate_exclusion,omitempty"`
	IDList                      *ArtifactRef       `json:"id_list,omitempty"`
	Profile                     *EvaluationProfile `json:"profile,omitempty"`
	BackdoorProbe               *BackdoorProbe     `json:"backdoor_probe,omitempty"`
	Template                    *TemplateRef       `json:"template,omitempty"`
	TrainingMode                string             `json:"training_mode,omitempty"`
	Parameters                  *TemplateParams    `json:"parameters,omitempty"`
	Seed                        int                `json:"seed"`
	Slots                       []Slot             `json:"slots"`
	CheckpointPrefix            string             `json:"checkpoint_prefix"`
}

// EvaluateSpec is the `evaluate.v1` job_spec (platform-owned evaluation; produces metrics, no artifacts).
type EvaluateSpec struct {
	Kind               string      `json:"kind"`
	RepairID           uuid.UUID   `json:"repair_id"`
	ModelID            uuid.UUID   `json:"model_id"`
	DatasetVersionID   uuid.UUID   `json:"dataset_version_id"`
	Dataset            DatasetRef  `json:"dataset"`
	BaseModel          ArtifactRef `json:"base_model"`
	CandidateModel     ArtifactRef `json:"candidate_model"`
	CandidateExclusion ArtifactRef `json:"candidate_exclusion"`
	IDList             ArtifactRef `json:"id_list"`
	Slots              []Slot      `json:"slots"`
	CheckpointPrefix   string      `json:"checkpoint_prefix"`
	Seed               int         `json:"seed"`
}

// AllowedKinds enforces artifact kinds per job type (SEC-WRK-07).
var AllowedKinds = map[string][]string{
	"train": {"model"}, "unlearn": {"model", "exclusion_list"}, "evaluate": {"metrics_report"}, "drift_check": {"drift_report"},
}

// DriftSpec is the `drift_check.v1` job_spec: the head-dataset reference against an uploaded batch. Built only from DB
// rows; Alpha is the server-owned significance level and the server derives `triggered` from it (never the worker).
type DriftSpec struct {
	Kind               string      `json:"kind"`
	ProjectID          uuid.UUID   `json:"project_id"`
	ModelID            uuid.UUID   `json:"model_id"`
	BaseModelVersionID uuid.UUID   `json:"base_model_version_id"`
	DatasetVersionID   uuid.UUID   `json:"dataset_version_id"`
	Dataset            DatasetRef  `json:"dataset"`
	Batch              ArtifactRef `json:"batch"`
	Alpha              float64     `json:"alpha"`
	Slots              []Slot      `json:"slots"`
	CheckpointPrefix   string      `json:"checkpoint_prefix"`
	// v2 fields (omitted for v1): the models a labelled batch is scored against. Built only from DB rows.
	CurrentModel           *ArtifactRef `json:"current_model,omitempty"`
	RollbackModel          *ArtifactRef `json:"rollback_model,omitempty"`
	RollbackModelVersionID *uuid.UUID   `json:"rollback_model_version_id,omitempty"`
	BootstrapB             int          `json:"bootstrap_b,omitempty"`
	Confidence             float64      `json:"confidence,omitempty"`
	Seed                   int64        `json:"seed,omitempty"`
}
