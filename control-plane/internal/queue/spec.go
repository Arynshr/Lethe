package queue

import "github.com/google/uuid"

// SpecVersionTrain is job_spec_schema_version for train jobs.
const SpecVersionTrain = "train.v1"

// SpecVersionSISATrain is job_spec_schema_version for strategy (SISA) train jobs.
const SpecVersionSISATrain = "sisa_train.v1"

// SpecVersionSISAUnlearn / SpecVersionEvaluate are job_spec_schema_version for repair jobs (Phase 2).
const (
	SpecVersionSISAUnlearn = "sisa_unlearn.v1"
	SpecVersionEvaluate    = "evaluate.v1"
)

// SpecVersionDriftCheck is job_spec_schema_version for drift_check jobs (Phase 3).
const SpecVersionDriftCheck = "drift_check.v1"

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

// Spec is the job_spec built only from DB rows (SEC-WRK-08).
type Spec struct {
	Kind             string       `json:"kind"`
	ModelID          uuid.UUID    `json:"model_id"`
	DatasetVersionID uuid.UUID    `json:"dataset_version_id"`
	Dataset          DatasetRef   `json:"dataset"`
	Slots            []Slot       `json:"slots"`
	CheckpointPrefix string       `json:"checkpoint_prefix"`
	Params           TrainParams  `json:"params"`
	Strategy         *StrategyRef `json:"strategy,omitempty"`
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
}
