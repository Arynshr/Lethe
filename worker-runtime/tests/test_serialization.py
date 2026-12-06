import importlib.util
from collections.abc import Callable
from pathlib import Path
from typing import cast

import numpy as np
import pytest
from safetensors.numpy import load

from lethe_worker.serialization import canonical_save
from lethe_worker.templates import Params, train


def test_same_tensors_always_serialize_to_identical_bytes() -> None:
    rng = np.random.default_rng(0)
    x, y = rng.normal(size=(60, 4)).astype(np.float32), np.repeat([0, 1, 2], 20)
    for name in ("logreg_softmax", "mlp_small", "gaussian_nb"):
        assert len({train(name, x, y, Params())[0] for _ in range(30)}) == 1, name


def test_round_trips_through_the_reference_loader_for_every_supported_dtype() -> None:
    tensors = {
        "z_f64": np.arange(6, dtype=np.float64).reshape(2, 3),
        "a_f32": np.arange(4, dtype=np.float32),
        "m_i64": np.array([5, -3], dtype=np.int64),
        "i32": np.array([[1]], dtype=np.int32),
        "u8": np.array([1, 2, 3], dtype=np.uint8),
        "empty": np.zeros((0, 3), dtype=np.float32),
    }
    data = canonical_save(tensors, {"template": "t", "version": "1"})
    loaded = load(data)
    assert set(loaded) == set(tensors)
    for name, value in tensors.items():
        assert loaded[name].dtype == value.dtype and np.array_equal(loaded[name], value), name
    assert canonical_save(dict(reversed(list(tensors.items()))), {"version": "1", "template": "t"}) == data


def test_rejects_unsupported_dtype_name_and_metadata() -> None:
    with pytest.raises(ValueError):
        canonical_save({"x": np.array([True])})
    with pytest.raises(ValueError):
        canonical_save({"__metadata__": np.zeros(1, dtype=np.float32)})
    with pytest.raises(ValueError):
        canonical_save({"x": np.zeros(1, dtype=np.float32)}, {"k": 1})  # type: ignore[dict-item]


def test_non_native_byte_order_is_written_little_endian() -> None:
    big = np.array([1.5, -2.25], dtype=">f8")
    assert np.array_equal(load(canonical_save({"x": big}))["x"], np.array([1.5, -2.25]))


def _load_copy(path: Path) -> Callable[..., bytes]:
    spec = importlib.util.spec_from_file_location(f"_copy_{path.parent.name}", path)
    assert spec is not None and spec.loader is not None
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return cast("Callable[..., bytes]", module.canonical_save)


def test_plugin_copies_stay_byte_identical_to_the_worker_serializer() -> None:
    # Plugins depend on `ctx` only, so each package carries its own copy; this guards against drift.
    root = Path(__file__).resolve().parents[2] / "plugins" / "unlearning_strategies"
    copies = [
        _load_copy(root / "sisa" / "lethe_sisa" / "serialization.py"),
        _load_copy(root / "common" / "lethe_unlearning_numpy" / "serialization.py"),
    ]
    tensors = {"b": np.arange(4, dtype=np.float64), "a": np.array([1, 2], dtype=np.int64)}
    meta = {"template": "t", "version": "1"}
    assert all(copy(tensors, meta) == canonical_save(tensors, meta) for copy in copies)
