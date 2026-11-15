"""Entry point: `python -m lethe_worker`. Secrets are read once and scrubbed from the environment."""

from __future__ import annotations

import logging
import signal
import sys
from types import FrameType

from lethe_worker import capabilities, config
from lethe_worker.client import Client
from lethe_worker.logging_setup import setup
from lethe_worker.runner import Runner


def main() -> int:
    setup()
    try:
        cfg = config.load()
    except ValueError:
        logging.getLogger("lethe.worker").error("boot.refused", extra={"fields": {"code": "invalid_config"}})
        return 1
    cfg.workdir_root.mkdir(mode=0o700, parents=True, exist_ok=True)
    runner = Runner(cfg, Client(cfg), capabilities.detect())

    def _stop(_signum: int, _frame: FrameType | None) -> None:
        runner.stop.set()

    signal.signal(signal.SIGTERM, _stop)
    signal.signal(signal.SIGINT, _stop)
    return runner.run_forever()


if __name__ == "__main__":
    sys.exit(main())
