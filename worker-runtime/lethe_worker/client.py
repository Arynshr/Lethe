"""Control-plane client: TLS verify on, redirects off, explicit timeouts (SEC-WRK-10)."""

from __future__ import annotations

from typing import Any
from uuid import UUID

import httpx

from lethe_worker.config import WorkerConfig
from lethe_worker.errors import LetheError
from lethe_worker.models import Claim, PlanResponse, Slot

_TIMEOUT = httpx.Timeout(connect=5.0, read=45.0, write=15.0, pool=5.0)


class StaleAttemptError(LetheError):
    """409 stale_attempt: the lease is gone (cancelled, reclaimed, terminal). Abandon the job."""

    def __init__(self) -> None:
        super().__init__("stale_attempt", "stale attempt", retryable=False)


class PlanDeniedError(LetheError):
    """409 plan_denied: the plan was infeasible or denied; the job is already ended server-side. Abandon it."""

    def __init__(self) -> None:
        super().__init__("plan_denied", "plan denied", retryable=False)


class UnauthorizedError(LetheError):
    """401: the token is revoked or invalid. The worker exits (SEC fail-closed matrix)."""

    def __init__(self) -> None:
        super().__init__("unauthorized", "worker token rejected", retryable=False)


class ApiError(LetheError):
    def __init__(self, status: int, code: str) -> None:
        super().__init__(code, f"api error {status}", retryable=status >= 500 or status == 429)
        self.status = status


class Client:
    def __init__(self, cfg: WorkerConfig, transport: httpx.BaseTransport | None = None) -> None:
        self._http = httpx.Client(
            base_url=cfg.api_url,
            timeout=_TIMEOUT,
            follow_redirects=False,
            verify=True,
            transport=transport,
            headers={
                "Authorization": f"Bearer {cfg.token.get_secret_value()}",
                "Accept": "application/json",
            },
        )

    def close(self) -> None:
        self._http.close()

    def _post(self, path: str, body: dict[str, Any], timeout: float | None = None) -> httpx.Response:
        try:
            r = self._http.post(path, json=body, timeout=timeout if timeout else _TIMEOUT)
        except httpx.HTTPError as e:
            raise ApiError(503, "unreachable") from e
        if r.status_code == 401:
            raise UnauthorizedError
        if r.status_code == 409 and _code(r) == "stale_attempt":
            raise StaleAttemptError
        if r.status_code == 409 and _code(r) == "plan_denied":
            raise PlanDeniedError
        if r.status_code >= 300:
            raise ApiError(r.status_code, _code(r))
        return r

    def claim(self, caps: dict[str, object], wait_ms: int) -> Claim | None:
        body = {"worker_api_version": "v1", "capabilities": caps, "wait_ms": wait_ms}
        r = self._post("/v1/worker/claim", body, timeout=wait_ms / 1000 + 15)
        return (
            None if r.status_code == 204 else Claim.model_validate_json(r.content)
        )  # JSON mode: strict yet accepts UUID strings

    def heartbeat(self, job: UUID, attempt: int, elapsed_ms: int, checkpoint: tuple[str, str] | None = None) -> None:
        body: dict[str, Any] = {"attempt": attempt, "elapsed_ms": elapsed_ms}
        if checkpoint is not None:
            body["checkpoint"] = {"key": checkpoint[0], "checksum": checkpoint[1]}
        self._post(f"/v1/worker/jobs/{job}/heartbeat", body)

    def register_strategies(self, manifests: list[dict[str, Any]]) -> None:
        self._post("/v1/worker/strategies", {"manifests": manifests})

    def plan(self, job: UUID, attempt: int, path: str, kinds: list[str], counts: dict[str, int]) -> list[Slot]:
        body: dict[str, Any] = {
            "attempt": attempt,
            "path_taken": path,
            "artifacts": [{"kind": k} for k in kinds],
            "counts": counts,
        }
        r = self._post(f"/v1/worker/jobs/{job}/plan", body)
        return PlanResponse.model_validate_json(r.content).slots

    def complete(self, job: UUID, body: dict[str, Any]) -> None:
        self._post(f"/v1/worker/jobs/{job}/complete", body)

    def fail(self, job: UUID, attempt: int, code: str, message: str) -> None:
        self._post(
            f"/v1/worker/jobs/{job}/fail",
            {"attempt": attempt, "code": code, "message": message[:1024]},
        )


def _code(r: httpx.Response) -> str:
    try:
        c = r.json().get("code")
    except ValueError:
        return "internal"
    return c if isinstance(c, str) else "internal"
