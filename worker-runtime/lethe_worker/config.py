"""Worker configuration: the only module that reads the environment (SEC-SEC-10)."""

from __future__ import annotations

import os
from collections.abc import Mapping
from pathlib import Path
from urllib.parse import urlparse

from pydantic import BaseModel, ConfigDict, Field, SecretStr, ValidationError, field_validator

_TOKEN_ENV = "LETHE_WORKER_TOKEN"  # noqa: S105 (env var name, not a secret)


class ConfigError(ValueError):
    """A value-free configuration error safe to include in a local boot log."""


class WorkerConfig(BaseModel):
    model_config = ConfigDict(extra="forbid", frozen=True, strict=True)

    api_url: str
    token: SecretStr = Field(repr=False)
    workdir_root: Path
    artifact_root: Path
    insecure_local: bool = False

    @field_validator("token")
    @classmethod
    def _token_shape(cls, v: SecretStr) -> SecretStr:
        raw = v.get_secret_value()
        if not raw.startswith("lw_") or len(raw) < 67:
            raise ValueError("invalid worker token")
        return v


def load(env: Mapping[str, str] | None = None, *, scrub: bool = True) -> WorkerConfig:
    """Load config, then remove secrets from os.environ so plugins/children can't read them."""
    src = os.environ if env is None else env
    url = src.get("LETHE_API_URL", "")
    insecure = src.get("LETHE_INSECURE_LOCAL") == "1"
    u = urlparse(url)
    loopback = u.hostname in ("127.0.0.1", "localhost", "::1")
    if u.scheme != "https" and not (u.scheme == "http" and loopback and insecure):
        raise ConfigError("LETHE_API_URL requires https, or loopback http with LETHE_INSECURE_LOCAL=1")
    token = src.get(_TOKEN_ENV, "")
    if not token.startswith("lw_") or len(token) < 67:
        raise ConfigError("LETHE_WORKER_TOKEN is missing or has an invalid shape")
    try:
        cfg = WorkerConfig(
            api_url=url,
            token=SecretStr(token),
            workdir_root=Path(src.get("LETHE_WORKDIR", "/tmp/lethe-worker")),  # noqa: S108
            artifact_root=Path(src.get("LETHE_ARTIFACT_DIR", ".data/artifacts")),
            insecure_local=insecure,
        )
    except ValidationError as e:
        raise ConfigError("worker paths or local transport settings are invalid") from e
    if scrub and env is None:
        os.environ.pop(_TOKEN_ENV, None)
    return cfg
