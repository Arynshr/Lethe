#!/usr/bin/env python3
"""Generate a seeded synthetic drift batch (safetensors: X, optional y). Test/demo tooling only; never downloads data.

The distribution matches scripts/generate_synthetic.py (two classes, 8 features): label l has mean 2l-1, sd 0.8.
`--shift` adds a constant to every feature (covariate shift); `--unlabelled` omits y.
"""

from __future__ import annotations

import argparse
from pathlib import Path

import numpy as np

from lethe_worker.serialization import canonical_save


def make(path: Path, *, seed: int, rows: int, shift: float, labelled: bool) -> None:
    if not 40 <= rows <= 20_000 or not -10.0 <= shift <= 10.0:
        raise ValueError("generator bounds exceeded")
    rng = np.random.default_rng(seed)
    y = rng.permutation(np.arange(rows, dtype=np.int64) % 2)
    x = (rng.normal(y[:, None] * 2.0 - 1.0, 0.8, (rows, 8)) + shift).astype(np.float32)
    tensors: dict[str, np.ndarray] = {"X": x}  # type: ignore[type-arg]
    if labelled:
        tensors["y"] = y
    path.write_bytes(canonical_save(tensors))
    path.chmod(0o600)


if __name__ == "__main__":
    p = argparse.ArgumentParser()
    p.add_argument("path", type=Path)
    p.add_argument("--seed", type=int, default=11)
    p.add_argument("--rows", type=int, default=400)
    p.add_argument("--shift", type=float, default=0.0)
    p.add_argument("--unlabelled", action="store_true")
    a = p.parse_args()
    make(a.path, seed=a.seed, rows=a.rows, shift=a.shift, labelled=not a.unlabelled)
