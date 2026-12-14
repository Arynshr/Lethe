"""Canonical safetensors writer: identical tensors always produce identical bytes (stable checksums).

`safetensors.numpy.save` orders header entries by an internal hash order, so equal models can serialize differently.
The output here is the standard safetensors layout (read by `safetensors.numpy.load`) with sorted names and
sorted data offsets. Only fixed-width numeric dtypes are accepted; nothing is executed or pickled (SEC-ART-01).
"""

from __future__ import annotations

import json
import struct
from typing import cast

import numpy as np

_DTYPES = {"float32": "F32", "float64": "F64", "int32": "I32", "int64": "I64", "uint8": "U8"}


def canonical_save(tensors: dict[str, np.ndarray], metadata: dict[str, str] | None = None) -> bytes:
    header: dict[str, object] = {}
    if metadata:
        if not all(type(k) is str and type(v) is str for k, v in metadata.items()):
            raise ValueError("metadata must map strings to strings")
        header["__metadata__"] = dict(sorted(metadata.items()))
    chunks: list[bytes] = []
    offset = 0
    for name in sorted(tensors):
        array = np.ascontiguousarray(tensors[name])
        dtype = _DTYPES.get(array.dtype.name)
        if dtype is None or name == "__metadata__":
            raise ValueError("unsupported tensor dtype or name")
        raw = array.astype(array.dtype.newbyteorder("<"), copy=False).tobytes()
        header[name] = {"dtype": dtype, "shape": list(array.shape), "data_offsets": [offset, offset + len(raw)]}
        chunks.append(raw)
        offset += len(raw)
    encoded = json.dumps(header, separators=(",", ":")).encode("utf-8")
    encoded += b" " * (-len(encoded) % 8)
    return struct.pack("<Q", len(encoded)) + encoded + b"".join(chunks)


# --- bounded reader (SEC-ART-02) -----------------------------------------------------------------------------------
# The reference parser already rejects structural attacks (offset/shape mismatch, overlap, oversize header). These
# limits add what it does not: a tensor-count cap, a dtype allowlist equal to what the writer emits, a rank cap and a
# smaller header cap, all checked on the header BEFORE any tensor is materialised. Total bytes are bounded by the
# caller's input cap (ctx.read_input).
MAX_TENSORS = 256
MAX_HEADER_BYTES = 1 << 20
MAX_RANK = 4
_READ_DTYPES = frozenset(_DTYPES.values())


def bounded_load(data: bytes) -> dict[str, np.ndarray]:
    """`safetensors.numpy.load` with explicit limits; raises ValueError for anything outside them."""
    from safetensors.numpy import load

    if len(data) < 8:
        raise ValueError("artifact is too short to be safetensors")
    (size,) = struct.unpack("<Q", data[:8])
    if size > MAX_HEADER_BYTES or 8 + size > len(data):
        raise ValueError("artifact header is out of bounds")
    try:
        parsed: object = json.loads(data[8 : 8 + size])
    except (ValueError, UnicodeDecodeError) as e:
        raise ValueError("artifact header is not valid JSON") from e
    if not isinstance(parsed, dict):
        raise ValueError("artifact header is not an object")
    header = cast("dict[str, object]", parsed)
    entries = [v for k, v in header.items() if k != "__metadata__"]
    if len(entries) > MAX_TENSORS:
        raise ValueError("artifact has too many tensors")
    for entry in entries:
        if not isinstance(entry, dict):
            raise ValueError("artifact tensor entry is malformed")
        fields = cast("dict[str, object]", entry)
        if fields.get("dtype") not in _READ_DTYPES:
            raise ValueError("artifact tensor dtype is not allowed")
        shape = fields.get("shape")
        if not isinstance(shape, list):
            raise ValueError("artifact tensor shape is not allowed")
        dims = cast("list[object]", shape)
        if len(dims) > MAX_RANK or not all(type(n) is int and n >= 0 for n in dims):
            raise ValueError("artifact tensor shape is not allowed")
    return load(data)
