"""In-process memoization of reference retrains (ADR-0012).

The key is a SHA-256 over the template, hyperparameters and the exact training bytes, so a hit is by construction the
same computation: training is deterministic and models serialize canonically (ADR-0010). Nothing is persisted, shared
between workers or trusted from the server, so the cache adds no trust boundary and no artifact kind. It is bounded and
dies with the worker process. The per-job workdir cleanup remains separate from this in-memory cache.
"""

from __future__ import annotations

import hashlib
import threading
from collections import OrderedDict
from collections.abc import Callable
from dataclasses import astuple

import numpy as np

from lethe_worker.templates import Params

DEFAULT_MAX_ENTRIES = 16  # models are <= ~20k float64 parameters (<= 160 KiB each): worst case a few MiB


def _digest(
    template: str, rows_x: np.ndarray, rows_y: np.ndarray, params: Params, identity: tuple[str, str] | None = None
) -> str:
    h = hashlib.sha256()
    h.update(
        repr(
            (identity, template, astuple(params), rows_x.shape, str(rows_x.dtype), rows_y.shape, str(rows_y.dtype))
        ).encode()
    )
    h.update(np.ascontiguousarray(rows_x).tobytes())
    h.update(np.ascontiguousarray(rows_y).tobytes())
    return h.hexdigest()


class ReferenceCache:
    def __init__(self, max_entries: int = DEFAULT_MAX_ENTRIES) -> None:
        if max_entries < 1:
            raise ValueError("max_entries must be positive")
        self._max = max_entries
        self._items: OrderedDict[str, bytes] = OrderedDict()
        self._lock = threading.Lock()
        self.hits = 0
        self.misses = 0

    def __len__(self) -> int:
        return len(self._items)

    def clear(self) -> None:
        with self._lock:
            self._items.clear()
            self.hits = self.misses = 0

    def get_or_train(
        self,
        template: str,
        rows_x: np.ndarray,
        rows_y: np.ndarray,
        params: Params,
        trainer: Callable[[], bytes],
        identity: tuple[str, str] | None = None,
    ) -> bytes:
        key = _digest(template, rows_x, rows_y, params, identity)
        with self._lock:
            cached = self._items.get(key)
            if cached is not None:
                self._items.move_to_end(key)
                self.hits += 1
                return cached
        model = trainer()  # outside the lock: training can take seconds
        with self._lock:
            self.misses += 1
            self._items[key] = model
            self._items.move_to_end(key)
            while len(self._items) > self._max:
                self._items.popitem(last=False)
        return model


REFERENCE_CACHE = ReferenceCache()
