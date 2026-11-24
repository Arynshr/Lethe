"""Worker entry point."""

from __future__ import annotations

import logging
import signal
import sys
from types import FrameType

from lethe_worker import capabilities, config
from lethe_worker.client import ApiError, Client, UnauthorizedError
from lethe_worker.errors import LetheError
from lethe_worker.logging_setup import setup
from lethe_worker.runner import Runner
from lethe_worker.strategies import discover


def main() -> int:
    setup()
    log = logging.getLogger("lethe.worker")
    try:
        cfg = config.load()
        strategies = discover()
    except LetheError as e:
        log.error("boot.refused", extra={"fields": {"code": e.code}})
        return 1
    except config.ConfigError as e:
        log.error("boot.refused", extra={"fields": {"code": "invalid_config", "reason": str(e)}})
        return 1
    cfg.workdir_root.mkdir(mode=0o700, parents=True, exist_ok=True)
    client = Client(cfg)
    if strategies:
        try:
            client.register_strategies([s.describe() for s in strategies.values()])
        except UnauthorizedError:
            log.error("worker.auth_rejected", extra={"fields": {"code": "unauthorized"}})
            return 1
        except ApiError as e:
            log.error("boot.strategy_registration_failed", extra={"fields": {"status": e.status, "code": e.code}})
            if e.status == 409:  # manifest differs from the registered one: refuse to run mismatched code
                return 1
    runner = Runner(cfg, client, capabilities.detect(), strategies=strategies)

    def _stop(_signum: int, _frame: FrameType | None) -> None:
        runner.stop.set()

    signal.signal(signal.SIGTERM, _stop)
    signal.signal(signal.SIGINT, _stop)
    return runner.run_forever()


if __name__ == "__main__":
    sys.exit(main())
