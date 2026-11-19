package queue

import "github.com/google/uuid"

// SpecVersionTrain is job_spec_schema_version for train jobs.
const SpecVersionTrain = "train.v1"

// SpecVersionSISATrain is job_spec_schema_version for strategy (SISA) train jobs.
const SpecVersionSISATrain = "sisa_train.v1"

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
	Key       string `json:"key"`
	Checksum  string `json:"checksum"`
	SizeBytes int64  `json:"size_bytes"`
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

// AllowedKinds enforces artifact kinds per job type (SEC-WRK-07).
var AllowedKinds = map[string][]string{
	"train": {"model"}, "unlearn": {"model", "strategy_state"}, "evaluate": {"metrics_report"}, "drift_check": {"drift_report"},
}
