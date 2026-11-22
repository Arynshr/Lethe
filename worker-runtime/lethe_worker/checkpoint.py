"""Atomic artifact writer: tmp -> checksum -> atomic rename; checksum verified on every read."""

from __future__ import annotations

import hashlib
import os
import secrets
from dataclasses import dataclass
from pathlib import Path

from lethe_worker.errors import ArtifactCorruptError, InvalidResultError

_MAX_KEY = 200


@dataclass(frozen=True)
class Written:
    path: Path
    checksum: str
    size_bytes: int


def _confine(root: Path, key: str) -> Path:
    if not key or len(key) > _MAX_KEY or "\x00" in key or "\\" in key or "%" in key or key.startswith("/"):
        raise InvalidResultError("invalid artifact key")
    if any(part in ("", ".", "..") for part in key.split("/")):
        raise InvalidResultError("invalid artifact key")
    root_r = root.resolve()
    target = (root_r / key).resolve()
    if not str(target).startswith(str(root_r) + os.sep):
        raise InvalidResultError("artifact key escapes root")
    return target


def write_atomic(root: Path, key: str, data: bytes) -> Written:
    """Write `data` at `root/key` exactly once."""
    target = _confine(root, key)
    target.parent.mkdir(mode=0o700, parents=True, exist_ok=True)
    digest = hashlib.sha256(data).hexdigest()
    if target.exists():
        # A retry after a crash between write and /complete re-derives identical bytes
        if hashlib.sha256(target.read_bytes()).hexdigest() == digest:
            return Written(target, digest, len(data))
        raise InvalidResultError("artifact already exists")
    tmp = target.with_name(f".{secrets.token_hex(8)}.tmp")
    fd = os.open(tmp, os.O_WRONLY | os.O_CREAT | os.O_EXCL, 0o600)
    try:
        with os.fdopen(fd, "wb") as f:
            f.write(data)
            f.flush()
            os.fsync(f.fileno())
        os.link(tmp, target)  # fails if target appeared meanwhile: write-once
    finally:
        tmp.unlink(missing_ok=True)
    return Written(target, digest, len(data))


def read_verified(root: Path, key: str, expected_sha256: str, max_bytes: int) -> bytes:
    """Read and verify the checksum BEFORE any parsing."""
    target = _confine(root, key)
    if target.stat().st_size > max_bytes:
        raise InvalidResultError("artifact too large")
    data = target.read_bytes()
    if not secrets.compare_digest(hashlib.sha256(data).hexdigest(), expected_sha256):
        raise ArtifactCorruptError
    return data
