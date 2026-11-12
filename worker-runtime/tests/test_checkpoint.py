import hashlib
from pathlib import Path

import pytest

from lethe_worker.checkpoint import read_verified, write_atomic
from lethe_worker.errors import ArtifactCorruptError, InvalidResultError


def test_roundtrip_and_checksum(tmp_path: Path) -> None:
    w = write_atomic(tmp_path, "job1/model.safetensors", b"abc")
    assert w.checksum == hashlib.sha256(b"abc").hexdigest()
    assert read_verified(tmp_path, "job1/model.safetensors", w.checksum, 10) == b"abc"
    assert not list(tmp_path.rglob("*.tmp"))


def test_write_once(tmp_path: Path) -> None:
    write_atomic(tmp_path, "j/a", b"1")
    with pytest.raises(InvalidResultError):
        write_atomic(tmp_path, "j/a", b"2")


def test_corruption_detected_non_retryable(tmp_path: Path) -> None:
    w = write_atomic(tmp_path, "j/a", b"1")
    w.path.write_bytes(b"2")
    with pytest.raises(ArtifactCorruptError) as e:
        read_verified(tmp_path, "j/a", w.checksum, 10)
    assert e.value.retryable is False


@pytest.mark.parametrize(
    "key",
    ["", "../x", "a/../../x", "/abs", "a//b", "a\\b", "a%2e%2e/b", "a\x00b", "./a", "x" * 300],
)
def test_rejects_adversarial_keys(tmp_path: Path, key: str) -> None:
    with pytest.raises(InvalidResultError):
        write_atomic(tmp_path, key, b"x")


def test_symlink_escape_refused(tmp_path: Path) -> None:
    root = tmp_path / "root"
    root.mkdir()
    (root / "link").symlink_to(tmp_path)
    with pytest.raises(InvalidResultError):
        write_atomic(root, "link/pwn", b"x")
