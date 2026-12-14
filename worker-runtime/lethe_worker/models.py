"""Wire models: strict, extra=forbid, finite numbers only (SEC-WRK-05; contracts/worker)."""

from __future__ import annotations

from typing import Annotated, Any, Literal
from uuid import UUID

from pydantic import BaseModel, ConfigDict, Field


class _Wire(BaseModel):
    model_config = ConfigDict(extra="forbid", frozen=True, strict=True, allow_inf_nan=False)


Sha256 = Annotated[str, Field(pattern=r"^[0-9a-f]{64}$")]


class Slot(_Wire):
    slot_id: UUID
    kind: Literal["model", "exclusion_list"]
    key: str


class PlanResponse(_Wire):
    slots: Annotated[list[Slot], Field(max_length=16)]


class ArtifactRef(_Wire):
    key: str
    checksum: Sha256


class DatasetRef(_Wire):
    key: str
    checksum: Sha256
    size_bytes: Annotated[int, Field(ge=0, le=1 << 30)]
    exclusion: ArtifactRef | None = None  # cumulative tombstones; DataReader always applies it


class TrainParams(_Wire):
    seed: int
    max_iter: Annotated[int, Field(ge=1, le=1000)]


class TrainSpec(_Wire):
    kind: Literal["train"]
    model_id: UUID
    dataset_version_id: UUID
    dataset: DatasetRef
    slots: Annotated[list[Slot], Field(min_length=1, max_length=16)]
    checkpoint_prefix: str
    params: TrainParams


class TemplateRef(_Wire):
    name: Literal["logreg_softmax", "mlp_small", "gaussian_nb"]
    version: Literal["1"]


class TemplateParams(_Wire):
    epochs: Annotated[int, Field(ge=1, le=50)]
    batch_size: Annotated[int, Field(ge=1, le=512)]
    learning_rate: Annotated[float, Field(ge=0.000001, le=1.0)]
    l2: Annotated[float, Field(ge=0.0, le=1.0)]
    seed: int
    hidden_units: Annotated[int, Field(ge=1, le=64)] | None = None
    shards: Annotated[int, Field(ge=2, le=8)] | None = None


class TrainSpecV2(_Wire):
    kind: Literal["train"]
    model_id: UUID
    dataset_version_id: UUID
    dataset: DatasetRef
    template: TemplateRef
    training_mode: Literal["standard", "sisa"]
    parameters: TemplateParams
    slots: Annotated[list[Slot], Field(min_length=1, max_length=16)]
    checkpoint_prefix: str


class Checkpoint(_Wire):
    uri: str
    checksum: Sha256


class Claim(_Wire):
    """Claim response. job_spec stays raw so unknown job types fail as `unsupported`, not as a crash."""

    job_id: UUID
    attempt: Annotated[int, Field(ge=1)]
    type: Literal["train", "unlearn", "evaluate", "drift_check"]
    job_spec: dict[str, Any]
    job_spec_schema_version: Annotated[str, Field(max_length=32)]
    required_hardware: Literal["cpu", "gpu"]
    max_runtime_ms: Annotated[int, Field(ge=1)]
    checkpoint: Checkpoint | None = None


class StrategyRef(_Wire):
    name: Annotated[str, Field(pattern=r"^[a-z][a-z0-9_]{0,62}$")]
    version: Annotated[str, Field(pattern=r"^[0-9]{1,4}\.[0-9]{1,4}\.[0-9]{1,4}$")]


class StrategyParams(_Wire):
    seed: int
    max_iter: Annotated[int, Field(ge=1, le=1000)]
    shards: Annotated[int, Field(ge=2, le=16)]
    shard_delay_ms: Annotated[int, Field(ge=0, le=5000)] = 0


class StrategySpec(_Wire):
    """Strategy train job (`sisa_train.v1`): same shape as TrainSpec plus the strategy reference."""

    kind: Literal["train"]
    strategy: StrategyRef
    model_id: UUID
    dataset_version_id: UUID
    dataset: DatasetRef
    slots: Annotated[list[Slot], Field(min_length=1, max_length=16)]
    checkpoint_prefix: str
    params: StrategyParams
    template: TemplateRef | None = None
    training_mode: Literal["sisa"] | None = None
    parameters: TemplateParams | None = None


class CandidateDataset(_Wire):
    version_id: UUID
    key: str


class UnlearnSpec(_Wire):
    """`sisa_unlearn.v1`: slots are empty until /plan is allowed."""

    kind: Literal["unlearn"]
    strategy: StrategyRef
    repair_id: UUID
    model_id: UUID
    dataset_version_id: UUID
    dataset: DatasetRef
    base_model: ArtifactRef
    id_list: ArtifactRef
    candidate_dataset: CandidateDataset
    slots: Annotated[list[Slot], Field(max_length=16)]
    checkpoint_prefix: str
    strategy_params: dict[str, int | float | str] = Field(default_factory=dict)


class EvaluateSpec(_Wire):
    """`evaluate.v1`: platform evaluation; no output slots, metrics only."""

    kind: Literal["evaluate"]
    repair_id: UUID
    model_id: UUID
    dataset_version_id: UUID
    dataset: DatasetRef
    base_model: ArtifactRef
    candidate_model: ArtifactRef
    candidate_exclusion: ArtifactRef
    id_list: ArtifactRef
    slots: Annotated[list[Slot], Field(max_length=0)]
    checkpoint_prefix: str
    seed: int


class EvaluationProfile(_Wire):
    # (id, version) identifies a profile; the control plane guarantees one meaning per pair (default@1 is immutable).
    id: Annotated[str, Field(pattern=r"^[a-z][a-z0-9_]{0,31}$")]
    version: Annotated[str, Field(pattern=r"^[1-9][0-9]{0,3}$")]
    min_forget_n: Annotated[int, Field(ge=1, le=10_000)]
    bootstrap_b: Annotated[int, Field(ge=1, le=2_000)]
    confidence: Annotated[float, Field(gt=0.0, lt=1.0)]
    retain_sample: Annotated[int, Field(ge=1, le=5_000)]
    loss_margin: Annotated[float, Field(ge=0.0)]
    divergence_margin: Annotated[float, Field(gt=0.0, le=1.0)] = 0.02
    mia_margin: Annotated[float, Field(ge=0.0, le=0.5)]
    asr_floor: Annotated[float, Field(ge=0.0, le=1.0)]
    asr_gap_max: Annotated[float, Field(gt=0.0, le=1.0)] = 0.05
    retain_drop_max: Annotated[float, Field(ge=0.0, le=1.0)]
    reference_seeds: Annotated[int, Field(ge=1, le=5)] = 1  # absent from older control planes: single reference


class BackdoorProbe(_Wire):
    feature_indices: Annotated[list[Annotated[int, Field(ge=0, lt=128)]], Field(min_length=1, max_length=16)]
    values: Annotated[list[float], Field(min_length=1, max_length=16)]
    target_class: Annotated[int, Field(ge=0, lt=20)]


class EvaluateSpecV2(_Wire):
    kind: Literal["evaluate"]
    evaluation_kind: Literal["dataset_validation", "baseline", "influence_precheck", "candidate"]
    repair_id: UUID | None = None
    model_id: UUID | None = None
    model_version_id: UUID | None = None
    reference_base_model_version_id: UUID | None = None
    dataset_version_id: UUID
    dataset: DatasetRef
    base_model: ArtifactRef | None = None
    candidate_model: ArtifactRef | None = None
    candidate_exclusion: ArtifactRef | None = None
    id_list: ArtifactRef | None = None
    profile: EvaluationProfile | None = None
    backdoor_probe: BackdoorProbe | None = None
    template: TemplateRef | None = None
    training_mode: Literal["standard", "sisa"] | None = None
    parameters: TemplateParams | None = None
    seed: int
    slots: Annotated[list[Slot], Field(max_length=0)]
    checkpoint_prefix: str


class DriftSpec(_Wire):
    """`drift_check.v1/v2`: KS of the head reference against an uploaded batch; v2 adds a labelled model comparison."""

    kind: Literal["drift_check"]
    project_id: UUID
    model_id: UUID
    base_model_version_id: UUID
    dataset_version_id: UUID
    dataset: DatasetRef
    batch: ArtifactRef
    alpha: Annotated[float, Field(gt=0.0, lt=1.0)]
    slots: Annotated[list[Slot], Field(max_length=0)]
    checkpoint_prefix: str
    # `drift_check.v2` (ADR-0015): models a labelled batch is scored against. All optional so v1 specs still validate.
    current_model: ArtifactRef | None = None
    rollback_model: ArtifactRef | None = None
    rollback_model_version_id: UUID | None = None
    bootstrap_b: Annotated[int, Field(ge=100, le=2_000)] | None = None
    confidence: Annotated[float, Field(gt=0.0, lt=1.0)] | None = None
    seed: Annotated[int, Field(ge=0, le=2**32)] | None = None
