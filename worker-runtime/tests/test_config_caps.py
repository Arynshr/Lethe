import pytest

from lethe_worker import capabilities, config

TOKEN = "lw_" + "a" * 64


def test_cpu_fallback_when_no_torch() -> None:
    c = capabilities.detect()
    assert c.gpu_count >= 0 and (c.cuda_available or c.gpu_count == 0)


def test_https_required() -> None:
    with pytest.raises(ValueError):
        config.load({"LETHE_API_URL": "http://example.net", "LETHE_WORKER_TOKEN": TOKEN}, scrub=False)


def test_http_only_loopback_with_flag() -> None:
    with pytest.raises(ValueError):
        config.load({"LETHE_API_URL": "http://127.0.0.1:8080", "LETHE_WORKER_TOKEN": TOKEN}, scrub=False)
    cfg = config.load(
        {
            "LETHE_API_URL": "http://127.0.0.1:8080",
            "LETHE_WORKER_TOKEN": TOKEN,
            "LETHE_INSECURE_LOCAL": "1",
        },
        scrub=False,
    )
    assert TOKEN not in repr(cfg) and TOKEN not in str(cfg)


def test_bad_token_rejected() -> None:
    with pytest.raises(ValueError):
        config.load({"LETHE_API_URL": "https://x.example", "LETHE_WORKER_TOKEN": "nope"}, scrub=False)
