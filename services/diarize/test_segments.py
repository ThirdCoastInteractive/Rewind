import tempfile
import unittest
from pathlib import Path

from paths import allowed_audio
from segments import clean_diarization, compact_speakers, normalize_segments, overlap_matches, segments_from_probs, stitch_window


class SegmentsTest(unittest.TestCase):
    def test_merges_a_run_and_keeps_overlap(self):
        silence = [0.0, 0.0]
        both = [0.9, 0.8]
        probs = [silence, both, both, [0.9, 0.1], silence]
        got = segments_from_probs(probs, frame_sec=0.01, threshold=0.5)
        self.assertEqual(
            got,
            [
                {"start": 0.01, "end": 0.04, "speaker": "speaker_0"},
                {"start": 0.01, "end": 0.03, "speaker": "speaker_1"},
            ],
        )

    def test_threshold_and_channel_past_the_cap(self):
        frame = [0.49] + [0.0] * 19 + [1.0]
        self.assertEqual(segments_from_probs([frame, frame]), [])
        hot = [0.5] + [0.0] * 19 + [1.0]
        got = segments_from_probs([hot])
        self.assertEqual(got, [{"start": 0.0, "end": 0.01, "speaker": "speaker_0"}])

    def test_stitch_keeps_a_voice_across_the_overlap(self):
        first = [{"start": 0.0, "end": 4.0, "speaker": "speaker_0"}]
        # The second window's speaker_0 is talking in the overlap and after it.
        second = [{"start": 0.0, "end": 6.0, "speaker": "speaker_0"}]
        got = stitch_window(first, second, window_start=3.0, overlap=2.0, max_speakers=20)
        self.assertEqual(
            got,
            [
                {"start": 0.0, "end": 4.0, "speaker": "speaker_0"},
                {"start": 5.0, "end": 9.0, "speaker": "speaker_0"},
            ],
        )

    def test_stitch_assigns_a_new_voice(self):
        first = [{"start": 0.0, "end": 2.0, "speaker": "speaker_0"}]
        second = [{"start": 2.0, "end": 5.0, "speaker": "speaker_0"}]
        got = stitch_window(first, second, window_start=3.0, overlap=1.0, max_speakers=20)
        self.assertEqual(got[-1]["speaker"], "speaker_1")
        self.assertEqual(got[-1]["start"], 5.0)

    def test_crosstalk_is_not_boundary_identity_evidence(self):
        prior = [
            {"start": 0.0, "end": 6.0, "speaker": "speaker_0"},
            {"start": 4.0, "end": 6.0, "speaker": "speaker_1"},
        ]
        current = [
            {"start": 0.0, "end": 2.5, "speaker": "speaker_2"},
            {"start": 1.0, "end": 3.0, "speaker": "speaker_3"},
        ]
        self.assertEqual(overlap_matches(prior, current, window_start=4.0, overlap=2.0), {})
        self.assertEqual(overlap_matches(prior, current, window_start=3.0, overlap=3.0), {"speaker_2": "speaker_0"})

    def test_cleanup_keeps_genuine_overlap_and_short_solo_speech(self):
        turns = [
            {"start": 0.0, "end": 2.0, "speaker": "speaker_0"},
            {"start": 1.0, "end": 1.16, "speaker": "speaker_1"},
            {"start": 1.5, "end": 2.5, "speaker": "speaker_2"},
            {"start": 2.0, "end": 3.0, "speaker": "speaker_0"},
            {"start": 4.0, "end": 4.08, "speaker": "speaker_1"},
        ]
        self.assertEqual(clean_diarization(turns), [
            {"start": 0.0, "end": 3.0, "speaker": "speaker_0"},
            {"start": 1.5, "end": 2.5, "speaker": "speaker_2"},
            {"start": 4.0, "end": 4.08, "speaker": "speaker_1"},
        ])

    def test_ambiguous_handoff_does_not_pin_identity(self):
        prior = [
            {"start": 0, "end": 2, "speaker": "speaker_0"},
            {"start": 2, "end": 3, "speaker": "speaker_1"},
        ]
        mixed = [{"start": 0, "end": 2, "speaker": "speaker_2"}]
        self.assertEqual(overlap_matches(prior, mixed, 1, 2), {})
        self.assertEqual(overlap_matches(mixed, prior, 0, 2), {"speaker_0": "speaker_2"})

    def test_label_budget_protects_sustained_tracks_and_preserves_overlap(self):
        turns = [
            {"start": 0, "end": 5, "speaker": "speaker_0"},
            {"start": 10, "end": 10.9, "speaker": "speaker_1"},
            {"start": 12, "end": 14, "speaker": "speaker_2"},
            {"start": 18, "end": 19, "speaker": "speaker_51"},
            {"start": 18, "end": 19, "speaker": "speaker_52"},
            {"start": 20, "end": 50, "speaker": "speaker_121"},
        ]
        windows = [{"speaker_0"}, {"speaker_1", "speaker_2"},
                   {"speaker_51", "speaker_52"}, {"speaker_121"}]
        out = compact_speakers(turns, windows, 4)
        self.assertEqual(len(out), len(turns))
        self.assertEqual(len({t["speaker"] for t in out}), 4)
        self.assertNotEqual(out[3]["speaker"], out[4]["speaker"])
        self.assertEqual(sum(t["speaker"] == out[-1]["speaker"] for t in out), 1)
        self.assertEqual(sum(t["speaker"] == out[0]["speaker"] for t in out), 1)

    def test_stitch_folds_past_the_cap(self):
        first = [{"start": 0.0, "end": 4.0, "speaker": "speaker_0"}]
        second = [{"start": 1.5, "end": 6.0, "speaker": "speaker_3"}]
        got = stitch_window(first, second, window_start=3.0, overlap=2.0, max_speakers=1)
        self.assertTrue(all(turn["speaker"] == "speaker_0" for turn in got))

    def test_full_cap_does_not_glue_two_voices_in_one_window(self):
        # Both ids already exist, and the cap is full, so nobody gets a new one.
        # The second local voice starts after the overlap and must stay off
        # speaker_0, who is still talking in this window.
        prior = [
            {"start": 0.0, "end": 4.0, "speaker": "speaker_0"},
            {"start": 0.0, "end": 1.0, "speaker": "speaker_1"},
        ]
        local = [
            {"start": 0.0, "end": 6.0, "speaker": "speaker_0"},
            {"start": 2.5, "end": 6.0, "speaker": "speaker_1"},
        ]
        got = stitch_window(prior, local, window_start=3.0, overlap=2.0, max_speakers=2)
        fresh = [turn["speaker"] for turn in got if turn["start"] >= 5.0]
        self.assertEqual(fresh, ["speaker_0", "speaker_1"])

    def test_normalize_drops_past_the_cap(self):
        raw = [
            {"Start": 1.0, "End": 2.0, "Speaker": 20},
            {"Start": 0.0, "End": 1.5, "Speaker": 1},
            {"Start": 2.0, "End": 3.0, "Speaker": 8},
            {"start": 1.2, "end": 1.2, "speaker": "speaker_0"},
        ]
        self.assertEqual(
            normalize_segments(raw),
            [
                {"start": 0.0, "end": 1.5, "speaker": "speaker_1"},
                {"start": 2.0, "end": 3.0, "speaker": "speaker_8"},
            ],
        )

    def test_window_bounds_overlap_and_cover_every_frame(self):
        from inference import WINDOW_SECONDS, window_bounds

        rate = 16000
        window = int(round(WINDOW_SECONDS * rate))
        self.assertGreater(window, 1)
        nframes = window * 2 + 17
        spans = window_bounds(nframes, rate)
        self.assertGreaterEqual(len(spans), 2)
        covered = 0
        for index, (start, count) in enumerate(spans):
            self.assertGreater(count, 0)
            self.assertLessEqual(start + count, nframes)
            if index == 0:
                self.assertEqual(start, 0)
            else:
                self.assertLess(start, covered)
            covered = max(covered, start + count)
        self.assertEqual(covered, nframes)

    def test_audio_path_stays_in_temp(self):
        self.assertFalse(allowed_audio(__file__))
        handle = tempfile.NamedTemporaryFile(suffix=".wav", delete=False)
        handle.close()
        try:
            self.assertTrue(allowed_audio(handle.name))
            outside = Path(tempfile.gettempdir()).parent / "rewind-diarize-not-temp.wav"
            self.assertFalse(allowed_audio(str(outside)))
        finally:
            Path(handle.name).unlink(missing_ok=True)


if __name__ == "__main__":
    unittest.main()


def test_pooled_tracks_stay_separate_from_single_voice_samples():
    # One stable talker and two adjacent, independent short turns with
    # one output label available to share between them.
    turns = [{"start": 0, "end": 10, "speaker": "speaker_1"},
             {"start": 12, "end": 14, "speaker": "speaker_2"},
             {"start": 14, "end": 16, "speaker": "speaker_3"}]
    out = compact_speakers(turns, [{t["speaker"]} for t in turns], 2)
    assert len(out) == 3
    assert out[1]["end"] == out[2]["start"] == 14
    assert out[1]["speaker"] == out[2]["speaker"]
    assert out[1]["pooled"] and out[2]["pooled"]
    assert "pooled" not in out[0]
    assert all("pooled" not in t for t in turns)
