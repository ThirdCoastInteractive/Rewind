import sys
from concurrent.futures import ThreadPoolExecutor
from types import SimpleNamespace

from fastapi.testclient import TestClient

import app as sidecar


def test_region_priority_and_disconnect_are_request_scoped(monkeypatch):
    import asyncio
    import threading
    from fastapi import HTTPException
    import voice_regions

    callers = []
    started = threading.Event()
    stopped = threading.Event()

    class Request:
        def __init__(self, priority):
            self.priority = priority

        async def json(self):
            return {"audio_path": "/tmp/source.wav", "turns": [], "priority": self.priority}

        async def is_disconnected(self):
            return self.priority is True and started.is_set()

    def resolve(*args, priority, cancelled):
        callers.append((priority, threading.current_thread().name, cancelled))
        if priority:
            started.set()
            if cancelled.wait(timeout=3):
                stopped.set()
        return {"regions": []}

    async def check():
        try:
            await sidecar.voice_regions(Request(True))
        except HTTPException as exc:
            assert exc.status_code == 499
        else:
            raise AssertionError("did not cancel disconnected priority request")
        assert await sidecar.voice_regions(Request("true")) == {"regions": []}

    monkeypatch.setattr(sidecar, "allowed_audio", lambda path: True)
    monkeypatch.setattr(voice_regions, "resolve", resolve)
    with ThreadPoolExecutor(1, thread_name_prefix="fg") as fg, ThreadPoolExecutor(1, thread_name_prefix="bg") as bg:
        monkeypatch.setattr(sidecar, "priority_region_executor", fg)
        monkeypatch.setattr(sidecar, "region_executor", bg)
        asyncio.run(check())
    assert stopped.is_set()
    assert callers[0][0] and callers[0][1].startswith("fg")
    assert not callers[1][0] and callers[1][1].startswith("bg")
    assert not callers[1][2].is_set()


def test_model_probe_runs_waveform_through_inference(monkeypatch):
    import os
    import wave

    paths = []

    def infer(path, name, device, limit):
        paths.append(path)
        assert (name, device, limit) == ("nemotron-3", "cpu", 2)
        with wave.open(path, "rb") as audio:
            assert (audio.getframerate(), audio.getnchannels(), audio.getsampwidth()) == (16000, 1, 2)
            assert audio.getnframes() == 48000
            assert any(audio.readframes(500))
        return [], "actual-checkpoint"

    monkeypatch.setattr(sidecar, "executor", ThreadPoolExecutor(max_workers=1))
    monkeypatch.setenv("DIARIZE_TOKEN", "probe")
    monkeypatch.setitem(sys.modules, "inference", SimpleNamespace(diarize_path=infer))
    with TestClient(sidecar.app) as client:
        result = client.post(
            "/v1/models/manage",
            headers={"Authorization": "Bearer probe"},
            json={"action": "test", "model": "nemotron-3", "device": "cpu"},
        )
    assert result.status_code == 200
    assert result.json() == {"inference": True, "fingerprint": "actual-checkpoint", "device": "cpu"}
    assert len(paths) == 1 and not os.path.exists(paths[0])


def test_diarize_and_voice_endpoints_remain_separate(monkeypatch):
    path = "/tmp/synthetic.wav"
    turns = [{"start": 0.0, "end": 4.0, "speaker": "speaker_0"}]
    monkeypatch.setenv("DIARIZE_TOKEN", "")
    monkeypatch.setattr(sidecar, "allowed_audio", lambda candidate: candidate == path)
    monkeypatch.setattr(sidecar, "installed", lambda _name: {"fingerprint": "nemotron-test"})
    monkeypatch.setattr(sidecar, "model_fingerprint", lambda: "resemblyzer-test")
    monkeypatch.setattr(
        sidecar,
        "build_voice_embeddings",
        lambda audio_path, device, got_turns, **kwargs: {
            "embeddings": [{"speaker": "speaker_0", "vector": [1.0] * 256, "sample_count": 3, "speech_seconds": 12.0}],
            "fingerprint": "resemblyzer-test",
        },
    )
    sys.modules["inference"] = SimpleNamespace(
        DiarizeError=type("DiarizeError", (Exception,), {}),
        diarize_path=lambda _path, _name, _device, _max_speakers, _excluded_regions=None, _cancelled=None: (turns, "nemotron-test"),
    )
    try:
        with TestClient(sidecar.app) as client:
            diarized = client.post("/v1/diarize", json={"audio_path": path, "device": "cpu"})
            assert diarized.status_code == 200
            assert diarized.json() == {
                "turns": turns,
                "fingerprint": "nemotron-test",
                "model": "nemotron-3",
                "cap_hit": False,
            }

            embedded = client.post(
                "/v1/voice-embeddings",
                json={"audio_path": path, "device": "cpu", "turns": turns},
            )
            assert embedded.status_code == 200
            assert embedded.json()["fingerprint"] == "resemblyzer-test"
            assert embedded.json()["embeddings"][0]["speaker"] == "speaker_0"

            long_video_turns = [
                {"start": index * 2 + 0.123, "end": index * 2 + 1.234, "speaker": "speaker_19"}
                for index in range(18308)
            ]
            longer = client.post(
                "/v1/voice-embeddings",
                json={"audio_path": path, "device": "cpu", "turns": long_video_turns},
            )
            assert longer.status_code == 200
            assert int(longer.request.headers["content-length"]) > sidecar.MAX_BYTES
    finally:
        sys.modules.pop("inference", None)


def test_poisoned_cuda_context_returns_safe_restart_signal(monkeypatch):
    path = "/tmp/synthetic.wav"
    monkeypatch.setenv("DIARIZE_TOKEN", "")
    monkeypatch.setattr(sidecar, "allowed_audio", lambda candidate: candidate == path)
    monkeypatch.setattr(sidecar, "installed", lambda _name: {"fingerprint": "nemotron-test"})
    monkeypatch.setattr(sidecar, "_cuda_poisoned", False)
    monkeypatch.setattr(sidecar, "_last_error", "")
    monkeypatch.setattr(sidecar, "executor", ThreadPoolExecutor(max_workers=1))

    def fail_with_cuda_error(*_args):
        raise RuntimeError(
            "torch.AcceleratorError: CUDA unknown error, Sticky error detected "
            "Returning 999 cuStreamIsCapturing"
        )

    original = sys.modules.get("inference")
    sys.modules["inference"] = SimpleNamespace(
        DiarizeError=type("DiarizeError", (Exception,), {}),
        diarize_path=fail_with_cuda_error,
    )
    try:
        with TestClient(sidecar.app) as client:
            response = client.post("/v1/diarize", json={"audio_path": path, "device": "cuda"})
            assert response.status_code == 503
            assert response.json() == {
                "detail": {
                    "code": sidecar.CUDA_POISONED_CODE,
                    "message": sidecar.CUDA_POISONED_MESSAGE,
                }
            }
            assert "AcceleratorError" not in response.text
            assert sidecar._cuda_poisoned
            assert sidecar.health()["last_error"] == sidecar.CUDA_POISONED_CODE
            assert sidecar.health()["ok"] is False

            blocked = client.post("/v1/diarize", json={"audio_path": path, "device": "cuda"})
            assert blocked.status_code == 503
            assert blocked.json()["detail"]["code"] == sidecar.CUDA_POISONED_CODE
    finally:
        if original is None:
            sys.modules.pop("inference", None)
        else:
            sys.modules["inference"] = original
