"""Artifact key validation, mirroring the control plane's ValidateKey (SEC-ART-03)."""

from __future__ import annotations

import re

from lethe_worker.errors import InvalidResultError

_MAX_KEY = 512
_ALLOWED = re.compile(r"[A-Za-z0-9._/-]+")


def validate_key(key: str, *prefixes: str) -> str:
    """Accept only ASCII allowlisted keys with no empty/./.. segments under one of `prefixes`.

    The allowlist excludes schemes, userinfo, query, fragment, backslash, NUL, '%' and Unicode;
    the trailing separator on the prefix keeps `models/a` from matching `models/ab`.
    """
    if not key or len(key) > _MAX_KEY or key.startswith("/") or key.endswith("/") or not _ALLOWED.fullmatch(key):
        raise InvalidResultError("invalid artifact key")
    if any(seg in ("", ".", "..") for seg in key.split("/")):
        raise InvalidResultError("invalid artifact key")
    for p in prefixes:
        pre = p.rstrip("/") + "/"
        if key.startswith(pre) and len(key) > len(pre):
            return key
    raise InvalidResultError("invalid artifact key")
