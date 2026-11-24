from __future__ import annotations

from types import SimpleNamespace

import numpy as np
from lethe_gradient_reversal.strategy import GradientReversal
from lethe_unlearning_numpy import Model
from lethe_worker.datareader import Rows
from lethe_worker.templates import Params, train


class Ctx:
    def __init__(self, model: bytes, rows: Rows, forgotten: np.ndarray) -> None:
        self.model, self.rows = model, rows
        self.classification = SimpleNamespace(
            forgotten_pos=forgotten,
            exclusion_json=lambda: b'{"version":1,"ids":["1"]}',
        )
        self.outputs: dict[str, bytes] = {}

    def read_input(self, *_args: object) -> bytes:
        return self.model

    def read_dataset(self, _spec: object) -> Rows:
        return self.rows

    def check(self) -> None:
        return None

    def write_output(self, kind: str, value: bytes) -> dict[str, object]:
        self.outputs[kind] = value
        return {"slot_id": "00000000-0000-0000-0000-000000000001", "checksum": "0" * 64, "size_bytes": len(value)}


def fixture() -> tuple[bytes, Rows]:
    rng = np.random.default_rng(4)
    x = np.vstack([rng.normal(-1, 0.4, (100, 4)), rng.normal(1, 0.4, (100, 4))]).astype(np.float32)
    y = np.array([0] * 100 + [1] * 100, dtype=np.int64)
    model, _ = train("logreg_softmax", x, y, Params(epochs=20, seed=3))
    return model, Rows(x, y, np.arange(len(y), dtype=np.int64), len(y))


def test_manifest_v2_declares_bounded_compatibility() -> None:
    manifest = GradientReversal().describe()
    assert manifest["version"] == "1.0.0" and manifest["manifest_schema_version"] == "v2"
    assert manifest["compatible_training_modes"] == ["standard"] and manifest["exact_unlearning"] is False


def test_gradient_reversal_executes_bounded_update() -> None:
    base, rows = fixture()
    ctx = Ctx(base, rows, np.arange(5, dtype=np.int64))
    before = Model.parse(base).loss(rows.x[:5], rows.y[:5])
    out = GradientReversal().execute(
        {"base_model": {"key": "models/m", "checksum": "0" * 64}, "dataset": {}, "strategy_params": {"steps": 5}},
        ctx,
    )
    assert out["path_taken"] == "gradient_reversal" and set(ctx.outputs) == {"model", "exclusion_list"}
    assert Model.parse(ctx.outputs["model"]).loss(rows.x[:5], rows.y[:5]) > before
