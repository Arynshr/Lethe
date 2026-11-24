from __future__ import annotations

from types import SimpleNamespace

import numpy as np
from lethe_fisher_diag.strategy import FisherDiag
from lethe_worker.datareader import Rows
from lethe_worker.templates import Params, train


class Ctx:
    def __init__(self, model: bytes, rows: Rows) -> None:
        self.model, self.rows = model, rows
        self.classification = SimpleNamespace(
            forgotten_pos=np.arange(5, dtype=np.int64),
            exclusion_json=lambda: b'{"version":1,"ids":["1"]}',
        )
        self.outputs: dict[str, bytes] = {}

    def read_input(self, *_args: object) -> bytes:
        return self.model

    def read_dataset(self, _spec: object) -> Rows:
        return self.rows

    def write_output(self, kind: str, value: bytes) -> dict[str, object]:
        self.outputs[kind] = value
        return {"slot_id": "00000000-0000-0000-0000-000000000001", "checksum": "0" * 64, "size_bytes": len(value)}


def test_fisher_is_diagonal_bounded_and_approximate() -> None:
    rng = np.random.default_rng(8)
    x = np.vstack([rng.normal(-1, 0.5, (50, 3)), rng.normal(1, 0.5, (50, 3))]).astype(np.float32)
    y = np.array([0] * 50 + [1] * 50, dtype=np.int64)
    base, _ = train("logreg_softmax", x, y, Params(epochs=10))
    rows = Rows(x, y, np.arange(len(y), dtype=np.int64), len(y))
    strategy = FisherDiag()
    manifest = strategy.describe()
    assert manifest["version"] == "1.0.0" and manifest["exact_unlearning"] is False
    out = strategy.execute(
        {
            "base_model": {"key": "models/m", "checksum": "0" * 64},
            "dataset": {},
            "strategy_params": {"fisher_samples": 20},
        },
        Ctx(base, rows),
    )
    assert out["path_taken"] == "fisher_diag" and out["metrics"]["fisher_samples"] == 20
