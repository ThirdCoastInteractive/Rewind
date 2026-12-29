import unittest
import struct

from segments import intervals


class SegmentTests(unittest.TestCase):
    def test_hysteresis_merges_a_short_gap_and_keeps_peak_and_mean(self):
        events = intervals("laughter", [0.1, 0.6, 0.3, 0.1, 0.5], [0.48, 0.96, 1.44, 1.92, 2.40], 4.0)
        self.assertEqual(len(events), 1)
        event = events[0]
        self.assertEqual(event["kind"], "laughter")
        self.assertEqual(event["start_ts"], 0.48)
        self.assertEqual(event["end_ts"], 2.88)
        self.assertEqual(event["score_peak"], 0.6)
        self.assertTrue(0.46 < event["score_mean"] < 0.47)


    def test_short_spikes_and_unknown_classes_are_rejected(self):
        self.assertEqual(intervals("applause", [0.9], [0.48], 3.0), [])
        with self.assertRaises(ValueError):
            intervals("unknown", [0.9], [0.48], 3.0)


    def test_intervals_clamp_to_source_duration(self):
        events = intervals("applause", [0.9, 0.8], [2.88, 3.36], 3.0)
        self.assertEqual(events[0]["end_ts"], 3.0)

    def test_float32_scores_round_with_mean_not_above_peak(self):
        score = struct.unpack("f", struct.pack("f", 0.6))[0]
        event = intervals("laughter", [score, score], [0.48, 0.96], 2.0)[0]
        self.assertEqual(event["score_peak"], event["score_mean"])

    def test_speech_is_kept_at_lower_confidence_than_music(self):
        self.assertEqual(len(intervals("speech", [0.3, 0.2], [0.48, 0.96], 3.0)), 1)
        self.assertEqual(intervals("music", [0.3, 0.2], [0.48, 0.96], 3.0), [])
        self.assertEqual(len(intervals("music", [0.9, 0.8], [0.48, 0.96], 3.0)), 1)
