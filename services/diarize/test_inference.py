import builtins

import inference
import app


def test_cached_recipe_survives_batches_and_unloads(monkeypatch):
    import sys
    from types import SimpleNamespace
    from unittest.mock import Mock

    model = Mock()
    model.to.return_value = model
    loader = Mock()
    loader.from_pretrained.return_value = model
    cuda = Mock()
    cuda.is_available.return_value = True
    monkeypatch.setitem(sys.modules, "torch", SimpleNamespace(cuda=cuda, float16="float16", float32="float32"))
    monkeypatch.setitem(sys.modules, "transformers", SimpleNamespace(
        AutoProcessor=Mock(), AutoModelForAudioFrameClassification=loader))
    monkeypatch.setattr(inference, "_require_offline", lambda _: None)
    inference._load_model.cache_clear()
    try:
        for _ in range(2):
            inference._load_model("nemotron-3", "cuda", "same")
        assert loader.from_pretrained.call_count == 1
        inference._load_model("nemotron-3", "cuda", "new")
        assert loader.from_pretrained.call_count == 2
        inference.unload_model()
        assert not inference._load_model.cache_info().currsize
        cuda.empty_cache.assert_called_once()
    finally:
        inference._load_model.cache_clear()


def test_cuda_batch_preserves_independent_windows_and_mask(monkeypatch):
    import sys
    from types import SimpleNamespace
    from contextlib import nullcontext

    monkeypatch.setitem(sys.modules, "torch", SimpleNamespace(inference_mode=nullcontext))
    mask, logits = object(), object()

    class Inputs(dict):
        def to(self, device, dtype):
            assert (device, dtype) == ("cuda", "fp16")
            return self

    class Processor:
        def __call__(self, samples, sampling_rate):
            assert len(samples) == 2 and sampling_rate == 16000
            return Inputs(attention_mask=SimpleNamespace(cpu=lambda: mask))

        def extract_speaker_dict(self, actual, padding):
            assert actual is logits and padding is mask
            return [[{"Start": 0, "End": 2, "Speaker": 1}], []]

    class Model:
        device, dtype = "cuda", "fp16"

        def __call__(self, **inputs):
            return SimpleNamespace(logits=SimpleNamespace(cpu=lambda: logits))

    assert inference._forward_batch(Processor(), Model(), [[], []]) == [
        [{"start": 0.0, "end": 2.0, "speaker": "speaker_1"}], []]


def test_poisoned_cuda_signature_is_classified_without_exposing_traceback():
    error = RuntimeError(
        "torch.AcceleratorError: CUDA unknown error, Sticky error detected "
        "Returning 999 cuStreamIsCapturing"
    )
    assert app._is_cuda_context_poisoned(error)
    assert app._is_cuda_context_poisoned(RuntimeError("CUDA error: unknown error"))
    assert not app._is_cuda_context_poisoned(RuntimeError("torch.AcceleratorError: CUDA out of memory"))
    assert not app._is_cuda_context_poisoned(RuntimeError("invalid diarize response"))
    assert app.CUDA_POISONED_CODE == "cuda_context_poisoned"
    assert "/opt/diarize" not in app.CUDA_POISONED_MESSAGE


def test_forward_imports_torch(monkeypatch):
    real_import = builtins.__import__

    def tracking(name, globals=None, locals=None, fromlist=(), level=0):
        if name == "torch":
            raise ImportError("torch-sentinel")
        return real_import(name, globals, locals, fromlist, level)

    monkeypatch.setattr(builtins, "__import__", tracking)
    try:
        inference._forward(object(), object(), [])
    except ImportError as exc:
        assert "torch-sentinel" in str(exc)
    else:
        raise AssertionError("_forward did not import torch")


def test_music_regions_skip_work_without_shifting_source_time():
    spans = inference.selected_window_bounds(2000 * 16000, 16000, [{"start_ts": 2, "end_ts": 1800}])
    assert spans[0] == (0, 2 * 16000)
    assert spans[1][0] == 1800 * 16000
    assert all(start >= 1800 * 16000 or start + count <= 2 * 16000 for start, count in spans)
    assert spans[-1][0] + spans[-1][1] == 2000 * 16000


def test_empty_music_evidence_keeps_entire_audio():
    assert inference.selected_window_bounds(2000000, 16000, []) == inference.window_bounds(2000000, 16000)


def test_invalid_music_regions_rejected():
    import pytest
    for regions in [[{"start_ts": 5, "end_ts": 3}], [{"start_ts": float("nan"), "end_ts": 3}], "bad"]:
        with pytest.raises(inference.DiarizeError):
            inference.selected_window_bounds(2000000, 16000, regions)


def test_disconnected_request_stops_only_its_own_work():
    import asyncio
    import threading
    import time
    import app
    from fastapi import HTTPException
    class Disconnected:
        async def is_disconnected(self):
            return True
    cancelled = threading.Event()
    unrelated = threading.Event()
    done = threading.Event()
    def run():
        while not cancelled.wait(0.01):
            pass
        done.set()
        raise inference.DiarizeError("analysis cancelled")
    async def check():
        try:
            await app._run_until_disconnect(Disconnected(), run, cancelled)
        except HTTPException as exc:
            assert exc.status_code == 499
        else:
            raise AssertionError("disconnect did not cancel")
        for _ in range(100):
            if done.is_set():
                break
            await asyncio.sleep(0.01)
    asyncio.run(check())
    assert cancelled.is_set() and done.is_set()
    assert not unrelated.is_set()


def test_speech_at_start_of_new_island_is_not_discarded(monkeypatch):
    def unavailable(*args):
        raise RuntimeError("no embedding needed for source-clock test")
    monkeypatch.setattr(inference, "embed_speakers", unavailable)
    result = inference._stitch_voice_window(
        [{"start": 0.0, "end": 2.0, "speaker": "speaker_0"}],
        [{"start": 0.0, "end": 1.0, "speaker": "speaker_0"}],
        [], 16000, 1800.0, 20, {}, {}, overlap_seconds=0.0,
    )
    assert any(turn["start"] == 1800.0 and turn["end"] == 1801.0 for turn in result)


def test_late_host_and_overlapping_guest_keep_separate_tracks_at_cap(monkeypatch):
    def turn(start, end, speaker=0):
        return {"start": start, "end": end, "speaker": f"speaker_{speaker}"}

    monkeypatch.setattr(inference, "embed_speakers", lambda audio, *args: audio)
    timeline = inference.SpeakerTimeline()
    # Two brief replies and a host would have exhausted the three slots.
    timeline.add([turn(0, 10), turn(11, 11.4, 1), turn(13, 13.4, 2)],
                 {"speaker_0": [1., 0.]}, 16000, 0, 0)
    timeline.add([turn(0, 10), turn(5, 8, 1)], {"speaker_0": [0., 1.]}, 16000, 30, 0)
    timeline.add([turn(0, 9), turn(2, 8, 1)],
                 {"speaker_0": [0., 1.], "speaker_1": [1., 0.]}, 16000, 60, 0)
    out = timeline.finish(3)
    labels = {turn["start"]: turn["speaker"] for turn in out}
    assert labels[0] == labels[62]
    assert labels[30] == labels[60] != labels[62]
    assert labels[35] != labels[30]
    assert len(set(labels.values())) <= 3
    assert len(out) == 7


def test_long_session_tracks_boundary_without_unbounded_centroids(monkeypatch):
    timeline = inference.SpeakerTimeline()
    monkeypatch.setattr(inference, "embed_speakers", lambda audio, *args: audio)
    for i in range(100):
        vec = [0.] * 100
        vec[i] = 1.
        timeline.add([{"start": 0, "end": 4, "speaker": "speaker_0"}],
                     {"speaker_0": vec}, 16000, i * 5, 0)
    assert len(timeline.centroids) <= 4 * inference.MAX_SPEAKERS
    assert len(timeline.counts) == len(timeline.centroids)
    timeline.add([{"start": 0, "end": 5, "speaker": "speaker_1"}], {}, 16000, 498, 1)
    turns = timeline.finish(20)
    assert turns[-1]["start"] == 495 and turns[-1]["end"] == 503
    assert len(turns) == 100
    assert len({t["speaker"] for t in turns}) == 20
