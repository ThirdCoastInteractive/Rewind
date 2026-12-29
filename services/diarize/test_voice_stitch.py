import unittest

from voice_stitch import COSINE_THRESHOLD, assign_by_cosine


def test_overlap_mismatch_cannot_poison_known_voice():
    from voice_stitch import update_centroids

    centroids = {"speaker_0": [1.0, 0.0]}
    counts = {"speaker_0": 4}
    for incompatible in ([0.0, 1.0], [1.0], [float("nan"), 0.0]):
        update_centroids(
            centroids, counts, {"local": incompatible}, {},
            {"local": "speaker_0"}, {}, {"local": "speaker_0"}, {"speaker_0"},
        )
        assert centroids == {"speaker_0": [1.0, 0.0]}
        assert counts == {"speaker_0": 4}


def test_stitch_sample_trims_boundaries_and_skips_brief_fragments(monkeypatch):
    import numpy as np
    import voice_stitch

    samples = np.arange(12 * 16000, dtype=np.float32)
    captured = []
    monkeypatch.setattr(voice_stitch, "_voice_encoder", lambda: object())
    monkeypatch.setattr(voice_stitch, "_embed", lambda encoder, audio: captured.append(audio) or [1.0, 0.0])
    turns = [
        {"start": 0, "end": 0.4, "speaker": "speaker_0"},
        {"start": 1, "end": 3, "speaker": "speaker_0"},
        {"start": 4, "end": 12, "speaker": "speaker_0"},
        {"start": 4, "end": 5, "speaker": "speaker_1"},
    ]
    result = voice_stitch.embed_speakers(samples, 16000, turns)
    assert result == {"speaker_0": [1.0, 0.0]}
    assert captured[0][0] == samples[round(1.15 * 16000)]
    assert captured[0][round(1.7 * 16000)] == samples[round(5.15 * 16000)]
    assert len(captured[0]) == 6 * 16000


class VoiceStitchTest(unittest.TestCase):
    def test_identical_centroids_match(self):
        shared = [1.0, 2.0, 3.0]
        got = assign_by_cosine({"speaker_0": shared}, {"speaker_0": list(shared)})
        self.assertEqual(got, {"speaker_0": "speaker_0"})
        self.assertGreaterEqual(1.0, COSINE_THRESHOLD)

    def test_orthogonal_centroids_do_not_match(self):
        got = assign_by_cosine(
            {"speaker_0": [1.0, 0.0]},
            {"speaker_1": [0.0, 1.0]},
        )
        self.assertEqual(got, {})

    def test_higher_cosine_wins(self):
        # Both globals clear 0.84. The identical one wins over the near one.
        got = assign_by_cosine(
            {
                "speaker_0": [1.0, 0.0],
                "speaker_1": [1.0, 0.4],
            },
            {"speaker_a": [1.0, 0.4]},
        )
        self.assertEqual(got, {"speaker_a": "speaker_1"})

    def test_second_local_cannot_take_a_used_global(self):
        got = assign_by_cosine(
            {"speaker_0": [1.0, 0.0]},
            {
                "speaker_a": [1.0, 0.0],
                "speaker_b": [0.85, 0.15],
            },
        )
        self.assertEqual(got, {"speaker_a": "speaker_0"})
        self.assertNotIn("speaker_b", got)


if __name__ == "__main__":
    unittest.main()
