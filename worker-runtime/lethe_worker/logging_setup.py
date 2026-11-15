"""Structured JSON logging with constant event messages (SEC-LOG-01/04); stdout only."""

from __future__ import annotations

import json
import logging
import sys
from typing import cast

_SAFE = (str, int, float, bool, type(None))


class JsonFormatter(logging.Formatter):
    def format(self, record: logging.LogRecord) -> str:
        out: dict[str, object] = {
            "time": self.formatTime(record),
            "level": record.levelname.lower(),
            "msg": record.getMessage(),
        }
        raw: object = getattr(record, "fields", {})
        if isinstance(raw, dict):
            for k, v in cast("dict[object, object]", raw).items():
                out[str(k)] = (
                    (v if isinstance(v, _SAFE) else "?") if not isinstance(v, str) else v[:200].replace("\n", " ")
                )
        return json.dumps(out)


def setup() -> None:
    h = logging.StreamHandler(sys.stdout)
    h.setFormatter(JsonFormatter())
    root = logging.getLogger()
    root.handlers[:] = [h]
    root.setLevel(logging.INFO)
    logging.getLogger("httpx").setLevel(logging.WARNING)  # no HTTP debug logging
