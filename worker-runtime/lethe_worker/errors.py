"""Typed errors: every error is explicitly retryable or not (instructions.md §6)."""

from __future__ import annotations


class LetheError(Exception):
    """Base error carrying a contract error `code` and `retryable` flag."""

    def __init__(self, code: str, message: str, *, retryable: bool) -> None:
        super().__init__(message)
        self.code = code
        self.retryable = retryable


class ArtifactCorruptError(LetheError):
    """Checksum mismatch on read (SEC-ART-10): never retried."""

    def __init__(self) -> None:
        super().__init__("artifact_corrupt", "artifact checksum mismatch", retryable=False)


class InvalidResultError(LetheError):
    def __init__(self, message: str = "invalid result") -> None:
        super().__init__("invalid_result", message, retryable=False)
