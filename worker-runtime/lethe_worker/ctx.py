"""The only handle a plugin receives (SEC-RUN-03): job-scoped, confined, no credentials/env/network."""

from __future__ import annotations

import re
from collections.abc import Callable, Mapping
from pathlib import Path
from uuid import UUID

from lethe_worker.checkpoint import read_verified, write_atomic
from lethe_worker.errors import InvalidResultError
from lethe_worker.models import Checkpoint, Slot
from lethe_worker.uri import validate_key

MAX_STATE_BYTES = 16 << 20
_NAME = re.compile(r"^[a-z0-9_.-]{1,64}$")


class JobCtx:
    def __init__(
        self,
        *,
        root: Path,
        job_id: UUID,
        attempt: int,
        prefix: str,
        slots: Mapping[str, Slot],
        resume: Checkpoint | None,
        report: Callable[[str, str], None],
        lost: Callable[[], bool],
        wait: Callable[[float], bool],
    ) -> None:
        if prefix != f"checkpoints/{job_id}":  # the server builds this; anything else is a poisoned spec
            raise InvalidResultError("checkpoint prefix does not belong to this job")
        self._root, self._attempt, self._prefix = root, attempt, prefix
        self._slots, self._resume = dict(slots), resume
        self._report, self._lost, self._wait = report, lost, wait

    def read_input(self, key: str, checksum: str, max_bytes: int) -> bytes:
        validate_key(key, "datasets")
        return read_verified(self._root, key, checksum, max_bytes)  # checksum BEFORE parsing

    def resume_state(self) -> bytes | None:
        if self._resume is None:
            return None
        validate_key(self._resume.uri, self._prefix)  # must be this job's own lineage (SEC-ART-09)
        return read_verified(self._root, self._resume.uri, self._resume.checksum, MAX_STATE_BYTES)

    def checkpoint(self, name: str, data: bytes) -> None:
        """Atomic write (tmp → checksum → rename), then report it so a retry resumes here."""
        if not _NAME.fullmatch(name) or len(data) > MAX_STATE_BYTES:
            raise InvalidResultError("invalid checkpoint")
        key = f"{self._prefix}/{self._attempt}_{name}"  # attempt-qualified: keys are write-once
        validate_key(key, self._prefix)
        written = write_atomic(self._root, key, data)
        self._report(key, written.checksum)

    def write_output(self, kind: str, data: bytes) -> dict[str, object]:
        slot = self._slots.get(kind)
        if slot is None:
            raise InvalidResultError("no output slot for kind")
        validate_key(slot.key, "models")
        w = write_atomic(self._root, slot.key, data)
        return {"slot_id": str(slot.slot_id), "checksum": w.checksum, "size_bytes": w.size_bytes}

    def check(self) -> None:
        if self._lost():
            raise InterruptedError

    def sleep_ms(self, ms: int) -> None:
        if self._wait(max(0, min(ms, 5000)) / 1000):  # returns early (True) when the lease is lost
            raise InterruptedError
