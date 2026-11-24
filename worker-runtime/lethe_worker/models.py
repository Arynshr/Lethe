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


class DriftSpec(_Wire):
    """`drift_check.v1`: KS of the head-dataset reference against an uploaded batch; metrics only, no output slots."""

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
