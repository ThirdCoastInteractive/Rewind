from fastapi.testclient import TestClient
import pytest
import app
from models import MODELS, ModelUnavailable, installed

client = TestClient(app.app)


def test_health_and_empty_batch():
    assert client.get("/health").json()["ok"] is True
    response = client.post("/v1/classify", json={"items": []})
    assert response.status_code == 200
    assert response.json() == {"items": []}


def test_health_stays_responsive_while_scoring_checks_model_files(monkeypatch):
    import asyncio
    import threading

    import httpx

    started = threading.Event()
    release = threading.Event()

    def slow_installed(*_):
        started.set()
        if not release.wait(2):
            raise AssertionError("model check blocked the health request")
        raise ModelUnavailable("fixture weights missing")

    monkeypatch.setattr(app, "installed", slow_installed)

    async def exercise():
        async with httpx.AsyncClient(transport=httpx.ASGITransport(app=app.app), base_url="http://test") as client:
            classify = asyncio.create_task(client.post("/v1/classify", json={"items": [{"id": "1", "text": "hello"}]}))
            try:
                assert await asyncio.to_thread(started.wait, 1)
                response = await asyncio.wait_for(client.get("/health"), 1)
                assert response.json()["ok"] is True
                assert not classify.done()
            finally:
                release.set()
            result = await classify
            assert result.status_code == 503
            assert result.json()["detail"]["code"] == "waiting_model"

    asyncio.run(exercise())


def test_models_list_without_weights():
    payload = client.get("/v1/models").json()
    assert set(m["name"] for m in payload["models"]) == set(MODELS)
    assert payload["max_batch"] == 64


def test_classify_waiting_model_without_weights():
    response = client.post(
        "/v1/classify",
        json={"items": [{"id": "1", "text": "hello"}]},
    )
    assert response.status_code == 503
    assert "waiting_model" in response.text


def test_unsupported_model_names_raise():
    try:
        installed("not-a-model")
        assert False, "accepted unknown model"
    except ModelUnavailable:
        pass



def test_cancelled_batch_stops_between_items(monkeypatch):
    import threading

    cancelled = threading.Event()
    calls = []

    def classify(text, *_):
        calls.append(text)
        cancelled.set()
        return {"sentiment": 0.1, "toxicity": 0.2, "labels": {}}

    monkeypatch.setattr(app.runtime.engine, "classify", classify)
    result = app.runtime.classify_batch(
        [{"id": "1", "text": "first"}, {"id": "2", "text": "second"}],
        "sentiment", "toxicity", cancelled,
    )
    assert calls == ["first"]
    assert [item["id"] for item in result] == ["1"]
    cancelled.set()
    assert app.runtime.classify_batch([{"id": "3", "text": "queued"}], "sentiment", "toxicity", cancelled) == []


@pytest.mark.parametrize("stop", ["disconnect", "task_cancel"])
def test_disconnect_releases_batch_after_current_item(monkeypatch, stop):
    import asyncio
    import threading
    import pytest
    from fastapi import HTTPException

    started, release, finished = threading.Event(), threading.Event(), threading.Event()
    calls = []
    original = app.runtime.classify_batch

    def classify(text, *_):
        calls.append(text)
        started.set()
        assert release.wait(3), "fixture did not release current inference"
        return {"sentiment": 0.1, "toxicity": 0.2, "labels": {}}

    def batch(*args):
        try:
            return original(*args)
        finally:
            finished.set()

    class Request:
        disconnected = False

        async def is_disconnected(self):
            return self.disconnected

    monkeypatch.setattr(app.runtime.engine, "classify", classify)
    monkeypatch.setattr(app.runtime, "classify_batch", batch)

    async def exercise():
        request = Request()
        task = asyncio.create_task(app.classify_until_disconnect(
            request, [{"id": "1", "text": "first"}, {"id": "2", "text": "second"}], "sentiment", "toxicity",
        ))
        assert await asyncio.to_thread(started.wait, 2), "fixture inference did not start"
        try:
            if stop == "disconnect":
                request.disconnected = True
                with pytest.raises(HTTPException) as caught:
                    await asyncio.wait_for(task, 1)
                assert caught.value.status_code == 499
            else:
                task.cancel()
                with pytest.raises(asyncio.CancelledError):
                    await task
        finally:
            release.set()
        assert await asyncio.to_thread(finished.wait, 2), "cancelled batch retained its model lock"

    asyncio.run(exercise())
    assert calls == ["first"]
    assert app.runtime.lock.acquire(blocking=False)
    app.runtime.lock.release()



def test_connected_classify_returns_complete_batch(monkeypatch):
    monkeypatch.setattr(app, "installed", lambda _: {})
    monkeypatch.setattr(app.runtime.engine, "classify", lambda *_: {"sentiment": 0.1, "toxicity": 0.2, "labels": {}})
    response = client.post("/v1/classify", json={"items": [{"id": "1", "text": "first"}, {"id": "2", "text": "second"}]})
    assert response.status_code == 200
    assert [item["id"] for item in response.json()["items"]] == ["1", "2"]


def _write_model(root, name, payloads=None):
    import hashlib
    import json

    import models

    spec = models.MODELS[name]
    directory = root / name
    directory.mkdir(parents=True, exist_ok=True)
    files = {}
    for local in spec["files"]:
        payload = (payloads or {}).get(local, f"ok-{local}".encode())
        (directory / local).write_bytes(payload)
        files[local] = {"size": len(payload), "sha256": hashlib.sha256(payload).hexdigest()}
    body = {
        "name": name,
        "revision": spec["revision"],
        "recipe": spec["recipe"],
        "license": spec["license"],
        "kind": spec["kind"],
        "files": files,
    }
    body["fingerprint"] = hashlib.sha256(json.dumps(body, sort_keys=True).encode()).hexdigest()
    (directory / "manifest.json").write_text(json.dumps(body))
    return directory


def test_installed_does_not_hash_until_verify_or_stamp_change(tmp_path, monkeypatch):
    import os

    import models

    name = "twitter-roberta-sentiment"
    directory = _write_model(tmp_path, name)
    monkeypatch.setattr(models, "ROOT", tmp_path)
    monkeypatch.setattr(models, "VERIFIED", {})
    monkeypatch.setattr(models, "REJECTED", {})
    calls = []
    real_digest = models.digest

    def counting(path):
        calls.append(path.name)
        return real_digest(path)

    monkeypatch.setattr(models, "digest", counting)
    onnx = directory / "model.onnx"
    original = onnx.read_bytes()
    onnx.write_bytes(b"x" * len(original))

    assert models.installed(name)["name"] == name
    assert calls == []

    with pytest.raises(ModelUnavailable, match="checksum mismatch"):
        models.installed(name, verify=True)
    assert calls == ["config.json", "tokenizer.json", "tokenizer_config.json", "model.onnx"]
    hashed = len(calls)
    with pytest.raises(ModelUnavailable, match="checksum mismatch"):
        models.installed(name)
    assert len(calls) == hashed

    onnx.write_bytes(original)
    os.utime(onnx, ns=(onnx.stat().st_atime_ns, onnx.stat().st_mtime_ns + 10_000_000))
    assert models.installed(name)["fingerprint"]
    assert len(calls) == hashed
    models.installed(name, verify=True)
    assert len(calls) == hashed + 4

    stamped = len(calls)
    os.utime(onnx, ns=(onnx.stat().st_atime_ns, onnx.stat().st_mtime_ns + 10_000_000))
    models.installed(name)
    assert len(calls) == stamped + 4
    models.installed(name)
    assert len(calls) == stamped + 4


def test_health_does_not_wait_for_checksum(monkeypatch):
    import threading
    import time
    from concurrent.futures import ThreadPoolExecutor

    gate = threading.Event()
    seen = []

    def slow_installed(name, verify=False):
        seen.append(verify)
        gate.wait(3)
        raise ModelUnavailable(f"waiting_model: {name}")

    monkeypatch.setattr(app, "installed", slow_installed)
    monkeypatch.setattr(app, "executor", ThreadPoolExecutor(max_workers=2))
    started = time.monotonic()
    with TestClient(app.app) as lifespan_client:
        try:
            response = lifespan_client.get("/health")
            elapsed = time.monotonic() - started
            body = response.json()
            assert response.status_code == 200
            assert elapsed < 1, "health waited on model checksum"
            assert body["ok"] is True
            assert body["device"] == app.runtime.device
        finally:
            gate.set()
        deadline = time.monotonic() + 2
        while len(seen) < len(MODELS) and time.monotonic() < deadline:
            time.sleep(0.01)
    assert seen == [True] * len(MODELS)
