#!/usr/bin/env python3
"""Generate bounded seeded Parquet evidence fixtures; never downloads or reads external data."""

from __future__ import annotations

import argparse
import json
from pathlib import Path

import numpy as np
import pyarrow as pa
import pyarrow.parquet as pq


def generate(path: Path, manifest: Path, *, seed: int, rows: int, poison_fraction: float) -> None:
    if not 300 <= rows <= 10_000 or not 0 <= poison_fraction <= 0.2:
        raise ValueError("generator bounds exceeded")
    rng = np.random.default_rng(seed)
    labels = np.arange(rows, dtype=np.int64) % 2
    features = rng.normal(labels[:, None] * 2.0 - 1.0, 0.8, (rows, 8)).astype(np.float32)
    order = rng.permutation(rows)
    split = np.full(rows, "train", dtype=object)
    split[order[int(rows * 0.7) : int(rows * 0.85)]] = "val"
    split[order[int(rows * 0.85) :]] = "test"
    train_positions = np.flatnonzero(split == "train")
    count = max(1, int(len(train_positions) * poison_fraction)) if poison_fraction else 0
    poisoned = np.sort(rng.choice(train_positions, count, replace=False)) if count else np.empty(0, dtype=np.int64)
    half = len(poisoned) // 2
    label_flip = poisoned[:half]
    backdoor = poisoned[half:]
    labels[label_flip] = 1 - labels[label_flip]
    features[backdoor, :2] = 6.0
    labels[backdoor] = 1
    ids = np.asarray([f"synthetic-{seed}-{index}" for index in range(rows)], dtype=object)
    columns: dict[str, pa.Array] = {
        "sample_id": pa.array(ids, type=pa.string()),
        "label": pa.array(labels, type=pa.int64()),
        "split": pa.array(split, type=pa.string()),
    }
    for index in range(features.shape[1]):
        columns[f"feature_{index}"] = pa.array(features[:, index], type=pa.float32())
    path.parent.mkdir(parents=True, exist_ok=True)
    pq.write_table(pa.table(columns), path, compression="zstd")
    manifest.write_text(
        json.dumps(
            {
                "seed": seed,
                "label_flip_ids": ids[label_flip].tolist(),
                "backdoor_ids": ids[backdoor].tolist(),
                "train_clean_ids": ids[(split == "train") & ~np.isin(np.arange(rows), poisoned)].tolist(),
                "backdoor_probe": {"feature_indices": [0, 1], "values": [6.0, 6.0], "target_class": 1},
            },
            separators=(",", ":"),
        ),
        encoding="utf-8",
    )


def main() -> None:
    parser = argparse.ArgumentParser()
    parser.add_argument("output", type=Path)
    parser.add_argument("--manifest", type=Path, required=True)
    parser.add_argument("--seed", type=int, default=7)
    parser.add_argument("--rows", type=int, default=600)
    parser.add_argument("--poison-fraction", type=float, default=0.05)
    args = parser.parse_args()
    generate(args.output, args.manifest, seed=args.seed, rows=args.rows, poison_fraction=args.poison_fraction)


if __name__ == "__main__":
    main()
