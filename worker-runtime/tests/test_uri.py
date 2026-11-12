import pytest

from lethe_worker.errors import InvalidResultError
from lethe_worker.uri import validate_key

BAD = [
    "",
    "/models/abc/x",
    "models/abc/",
    "models/abc",
    "models/abcd/x",
    "models/abc/../x",
    "models/abc/./x",
    "models/abc//x",
    "models\\abc\\x",
    "models/abc/x\x00",
    "models/abc/%2e%2e/x",
    "s3://b/models/abc/x",
    "u@models/abc/x",
    "models/abc/x?y",
    "models/abc/x#f",
    "models/abc/é",
    "MODELS/abc/x",
    "models/abc/" + "a" * 600,
    "models/abc/x y",
    "file:models/abc/x",
]


@pytest.mark.parametrize("key", BAD)
def test_rejects(key: str) -> None:
    with pytest.raises(InvalidResultError):
        validate_key(key, "models/abc")


def test_accepts_and_prefix_collision() -> None:
    assert validate_key("models/abc/m-1/model.safetensors", "models/abc")
    with pytest.raises(InvalidResultError):
        validate_key("models/ab/x", "models/abc")
