"""Hardware capability detection. Never assumes a GPU (instructions.md §8)."""

from __future__ import annotations

import importlib.util
import logging
from dataclasses import dataclass
from typing import Any

log = logging.getLogger(__name__)


@dataclass(frozen=True)
class Capabilities:
    cuda_available: bool
    gpu_count: int
    total_vram_mb: int | None

    def as_wire(self) -> dict[str, object]:
        return {
            "cuda_available": self.cuda_available,
            "gpu_count": self.gpu_count,
            "total_vram_mb": self.total_vram_mb,
        }


def detect() -> Capabilities:
    """CPU unless torch is installed and reports CUDA. torch lives only in GPU worker images."""
    if importlib.util.find_spec("torch") is None:
        return Capabilities(False, 0, None)
    torch: Any = importlib.import_module("torch")  # optional, GPU images only

    if not torch.cuda.is_available():
        log.warning("cuda_unavailable_falling_back_to_cpu")
        return Capabilities(False, 0, None)
    n = int(torch.cuda.device_count())
    vram = sum(int(torch.cuda.get_device_properties(i).total_memory) for i in range(n)) // (1024 * 1024)
    return Capabilities(True, n, vram)
