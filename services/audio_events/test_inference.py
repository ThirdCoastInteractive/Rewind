import threading
import unittest

import numpy as np

from inference import CHUNK_SECONDS, SAMPLE_RATE, InferenceError, _run_chunks


class Scores:
    def __init__(self, values):
        self.values = values

    def numpy(self):
        return self.values


class SeamModel:
    def __init__(self):
        self.calls = 0

    def __call__(self, waveform):
        self.calls += 1
        if self.calls == 1:
            values = np.zeros((0, 2), dtype=np.float32)
        else:
            values = np.zeros((3, 2), dtype=np.float32)
            values[:, 0] = 0.7
        return Scores(values), None, None


def test_managed_audio_probe_validates_scores(monkeypatch):
    import app
    import inference
    from fastapi.testclient import TestClient
    client = TestClient(app.app)
    monkeypatch.setenv("AUDIO_EVENTS_TOKEN", "fixture")
    for score, expected in [(0.5, 200), (float("nan"), 503)]:
        def model(wave):
            assert wave.shape == (SAMPLE_RATE,)
            return Scores(np.array([[score]])), None, None

        monkeypatch.setattr(inference, "load_model", lambda force: (model, "weights"))
        result = client.post("/v1/models/manage", headers={"Authorization": "Bearer fixture"},
                             json={"model": "yamnet", "action": "test"})
        assert result.status_code == expected
        if expected == 200:
            assert result.json() == {"device": "cpu", "fingerprint": "weights", "inference": True}


class InferenceChunkTests(unittest.TestCase):
    def test_chunk_after_seam_keeps_absolute_times(self):
        # Keep the input large enough to cross the ten-minute core boundary.
        audio = np.zeros((CHUNK_SECONDS + 2) * SAMPLE_RATE, dtype=np.int16)
        model = SeamModel()
        output = _run_chunks(audio, SAMPLE_RATE, model, {"laughter": 0, "applause": 1}, CHUNK_SECONDS + 2)
        self.assertEqual(model.calls, 2)
        self.assertTrue(output["events"])
        self.assertEqual(output["events"][0]["kind"], "laughter")
        self.assertTrue(599.0 < output["events"][0]["start_ts"] < 601.0)

    def test_cancelled_request_does_not_start_next_chunk(self):
        cancelled = threading.Event()
        class CancellingModel(SeamModel):
            def __call__(self, audio):
                result = super().__call__(audio)
                cancelled.set()
                return result
        model = CancellingModel()
        audio = np.zeros((CHUNK_SECONDS + 2) * SAMPLE_RATE, dtype=np.int16)
        with self.assertRaisesRegex(InferenceError, "cancelled"):
            _run_chunks(audio, SAMPLE_RATE, model, {"laughter": 0}, CHUNK_SECONDS + 2, cancelled=cancelled)
        self.assertEqual(model.calls, 1)

    def test_fully_excluded_chunk_skips_the_model(self):
        audio = np.zeros(10 * SAMPLE_RATE, dtype=np.int16)
        model = SeamModel()
        output = _run_chunks(
            audio, SAMPLE_RATE, model, {"laughter": 0}, 10,
            excluded=[{"start_ts": 0, "end_ts": 10}],
        )
        self.assertEqual(model.calls, 0)
        self.assertEqual(output["events"], [])
        self.assertEqual(output["coverage"]["end_ts"], 10)

    def test_partial_exclusion_drops_centers_inside_the_range(self):
        class DenseModel:
            def __init__(self):
                self.calls = 0

            def __call__(self, waveform):
                self.calls += 1
                count = max(1, int(round(len(waveform) / SAMPLE_RATE / 0.48)))
                values = np.full((count, 1), 0.9, dtype=np.float32)
                return Scores(values), None, None

        audio = np.zeros(10 * SAMPLE_RATE, dtype=np.int16)
        model = DenseModel()
        output = _run_chunks(
            audio, SAMPLE_RATE, model, {"laughter": 0}, 10,
            excluded=[{"start_ts": 0, "end_ts": 5}],
        )
        self.assertEqual(model.calls, 1)
        self.assertTrue(output["events"])
        for event in output["events"]:
            self.assertGreaterEqual(event["start_ts"], 4.5)
            self.assertLess(event["start_ts"], 10)
