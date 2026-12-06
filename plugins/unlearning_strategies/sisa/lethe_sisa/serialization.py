"""Canonical safetensors writer: identical tensors always produce identical bytes (stable checksums).

`safetensors.numpy.save` orders header entries by an internal hash order, so equal models can serialize differently.
The output here is the standard safetensors layout (read by `safetensors.numpy.load`) with sorted names and
sorted data offsets. Only fixed-width numeric dtypes are accepted; nothing is executed or pickled (SEC-ART-01).
"""

from __future__ import annotations

import json
import struct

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
