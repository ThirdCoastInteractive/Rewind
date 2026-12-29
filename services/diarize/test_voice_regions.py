from collections import Counter
from concurrent.futures import ThreadPoolExecutor
import threading
import unittest
from unittest.mock import Mock, patch

import numpy as np

import voice_regions as vr


class RegionsTest(unittest.TestCase):
    def test_priority_pauses_archive_between_pairs_then_resumes_same_job(self):
        events = []
        archive_ready = threading.Event()

        def archive():
            with vr._region_turn(False, threading.Event(), "archive") as checkpoint:
                events.append("before")
                archive_ready.set()
                self.assertTrue(vr._priority_waiting.wait(3))
                checkpoint()
                events.append("after")

        with ThreadPoolExecutor(1) as pool:
            background = pool.submit(archive)
            self.assertTrue(archive_ready.wait(3))
            with vr._region_turn(True, threading.Event(), "foreground") as checkpoint:
                checkpoint()
                self.assertFalse(background.done())
                events.append("foreground")
            background.result(timeout=3)
        self.assertEqual(events, ["before", "foreground", "after"])
        self.assertFalse(vr._region_slot.locked())
        self.assertFalse(vr._priority_waiting.is_set())

    def test_cancelled_archive_while_paused_and_failed_priority_release_slot(self):
        cancelled = threading.Event()
        archived = threading.Event()

        def archive():
            with vr._region_turn(False, cancelled, "archive") as checkpoint:
                archived.set()
                self.assertTrue(vr._priority_waiting.wait(3))
                checkpoint()
                self.fail("cancelled archive ran another pair")

        with ThreadPoolExecutor(1) as pool:
            background = pool.submit(archive)
            self.assertTrue(archived.wait(3))
            with self.assertRaisesRegex(ValueError, "test error"):
                with vr._region_turn(True, threading.Event(), "foreground"):
                    cancelled.set()
                    with self.assertRaisesRegex(RuntimeError, "cancelled"):
                        background.result(timeout=3)
                    raise ValueError("test error")
        self.assertFalse(vr._region_slot.locked())
        self.assertFalse(vr._priority_waiting.is_set())

    def test_cancelled_queued_job_skips_inference(self):
        cancelled = threading.Event()
        cancelled.set()
        with patch.object(vr, "_resolve") as resolve:
            with self.assertRaisesRegex(RuntimeError, "cancelled"):
                vr.resolve("/tmp/source.wav", [], [], priority=True, cancelled=cancelled)
            resolve.assert_not_called()
        self.assertFalse(vr._priority_waiting.is_set())

    def test_spoken_subtoken_inside_but_not_trailing_punctuation(self):
        stream = [("earlier", .1, 1.01), ("word", .91, 1.01),
                  ("?", .94, 1.02), ("late", 1.2, 1.3)]
        self.assertEqual(list(vr.stream_words(stream, 0., 1., 1.2)),
                         [dict(text="word", at=1.01)])

    def test_empty_retry_needs_two_distinct_reads(self):
        child, edges, leaders = Mock(), Mock(), Mock()
        leaders.anchor.side_effect = lambda label, at: {"profile": label}
        edges.order.return_value = (1, 0)
        child.split.return_value = [np.full((2, 38400), .05, dtype=np.float32)]
        for answer, expected in [([], 0), ([("YES.", 1.1, 1.15)], 0), ([("No", 1.1, 1.15)], 1)]:
            child.words.return_value = [[("Yes", 1.1, 1.15)], answer]
            counts = Counter(activity_only=1, no_words=1)
            with patch.object(vr.ve, "_read_sample", return_value=np.ones(38400)):
                vr.retry_missing_stream(child, range(64000), edges, leaders, ("a", "b"),
                                        2., 2.4, [{"profile": "a"}, {"profile": "b"}], counts)
            self.assertEqual(counts["decoded"], expected)
            self.assertEqual(counts["activity_only"], 1 - expected)

    def test_three_speaker_intervals_and_unidentified_readings(self):
        ts = [dict(start=0, end=8.5, speaker=k) for k in "abc"]
        triples = []
        self.assertEqual(list(vr.pairs(ts, Counter(), triples)), [])
        self.assertEqual([s[:2] for s in triples], [(0, 8), (8, 8.5)])
        child = Mock()
        child.triple.return_value = np.full((3, 160000), .03, dtype=np.float32)
        child.words.return_value = [[("Wait", .1, .2)], [("What", .2, .25)], [("Right", .31, .4)]]
        counts = Counter()
        with patch.object(vr.ve, "_read_sample", return_value=np.ones(160000)):
            out = list(vr.three_speakers(child, range(160000), ts, triples[:1],
                                          vr.TrackEvidence([]), counts))
        self.assertEqual(counts["triple_decoded"], 1)
        self.assertEqual(len(out), 3)
        self.assertTrue(all(r["anonymous"] for r in out))
        self.assertEqual([r["words"][0]["text"] for r in out], ["Wait", "What", "Right"])
        ts[1]["pooled"] = True
        triples = []
        list(vr.pairs(ts, Counter(), triples))
        self.assertFalse(triples)

    def test_three_way_permutation_needs_distinct_activity(self):
        turns = [dict(start=t, end=3., speaker=k) for t,k in enumerate("abc")]
        ys = np.full((3, 48000), .001, dtype=np.float32)
        self.assertIsNone(vr.trio_order(ys, 0., turns, ("a","b","c"), 2., 3.))
        for stem, begin in enumerate([2,0,1]):
            ys[stem, begin*16000:] = .1
        self.assertEqual(vr.trio_order(ys, 0., turns, ("a","b","c"), 2., 3.), (2,0,1))

    def test_retry_keeps_initial_words_and_rechecks_stem_order(self):
        child, edges, leaders = Mock(), Mock(), Mock()
        leaders.anchor.side_effect = lambda label, at: {"profile": label}
        edges.order.return_value = (1, 0)
        child.split.return_value = [np.full((2, 38400), .05, dtype=np.float32)]
        for answer, anchor, recovered in [
            ("No", "Yes!", True), ("Yes", "Yes!", False), ("No", "Unrelated", False)
        ]:
            child.words.return_value = [[(answer, 1.1, 1.2)], [(anchor, 1.05, 1.2)]]
            rows = [{"profile": "a", "partial": True, "words": [{"text": "YES", "at": 2.1}]},
                    {"profile": "b", "partial": True}]
            counts = Counter(single_read=1)
            with patch.object(vr.ve, "_read_sample", return_value=np.ones(38400)):
                result = vr.retry_missing_stream(child, range(64000), edges, leaders,
                                                 ("a", "b"), 2., 2.4, rows, counts)
            self.assertEqual(result[0]["words"][0]["text"], "YES")
            self.assertEqual(bool(result[1].get("words")), recovered)
            self.assertEqual(counts["decoded"], int(recovered))
            self.assertEqual(counts["single_read"], 1 - int(recovered))
            self.assertTrue(all(bool(r.get("partial")) != recovered for r in result))

    def test_orientation_needs_clear_consistent_solo_audio(self):
        turns = [dict(start=0, end=1.4, speaker="a"), dict(start=1, end=2, speaker="b")]
        edges = vr.SoloEdges(turns, 2)
        stems = np.full((2, 32000), .01, dtype=np.float32)
        def order():
            return edges.order(stems, 0, 1., 1.4, ("a", "b"))
        self.assertIsNone(order())
        stems[1, :16000] = .1
        self.assertEqual(order(), (1, 0))
        stems[1, 22400:] = .1
        self.assertIsNone(order())
        stems[1, 22400:] = .001
        self.assertEqual(order(), (1, 0))
        stems[:] *= .001
        self.assertIsNone(order())

    def test_no_tokens_outside_overlap_or_empty_response(self):
        child = Mock()
        child.words.return_value = [[("before", .8, .9)], [("after", 1.3, 1.4)]]
        counts = Counter()
        args = (child, None, 0., 1., 1.3, ("a", "b"), [{"profile": "a"}, {"profile": "b"}], counts)
        result = list(vr.read_pair(*args))
        self.assertEqual(counts["activity_only"], 1)
        self.assertTrue(all("words" not in r for r in result))
        child.words.return_value = [[]]
        with self.assertRaises(ValueError):
            list(vr.read_pair(*args))

    def test_margin_is_against_next_person_not_the_same_person(self):
        v, w = np.eye(256, dtype=np.float32)[:2]
        refs = [dict(profile="a", vector=v), dict(profile="a", vector=v),
                dict(profile="b", vector=w)]
        gallery = vr.Gallery(refs)
        self.assertEqual(gallery.best(v)["profile"], "a")
        self.assertIsNone(gallery.best(.86*v+.85*w))
        self.assertIsNone(gallery.best(.74*v+.32*w))

    def test_pooled_or_three_way_overlap_never_becomes_a_pair(self):
        ts = [dict(start=0, end=20, speaker="a"), dict(start=1, end=19, speaker="b"),
              dict(start=4, end=9, speaker="c", pooled=True)]
        self.assertEqual(list(vr.pairs(ts)), [(1, 4, ("a", "b")), (9, 17, ("a", "b")),
                                              (17, 19, ("a", "b"))])
        ts[1]["pooled"] = True
        self.assertEqual(list(vr.pairs(ts)), [])

    def test_no_recording_limit_or_missing_tail(self):
        turns = [dict(start=i, end=i+.12, speaker=k) for i in range(130) for k in ("a","b")]
        rows = list(vr.pairs(turns))
        self.assertEqual(len(rows),130)
        rows = list(vr.pairs([dict(start=0,end=8.2,speaker=k) for k in ("a","b")]))
        self.assertEqual([b for _,b,_ in rows],[8,8.2])

    def test_local_votes_handle_a_mixed_track(self):
        votes = [dict(start=i, labels=["a"], profile=name, score=.90, margin=.09)
                 for name,offset in [("A",0),("B",500)] for i in range(offset,offset+5)]
        evidence = vr.TrackEvidence(votes)
        self.assertEqual(evidence.anchor("a",3)["profile"], "A")
        self.assertEqual(evidence.anchor("a",503)["profile"], "B")
        self.assertIsNone(evidence.anchor("a",250))

    def test_full_batches_and_tail_keep_activity_distinct_from_words(self):
        # Exercise the separator, including the first item past the former limit.
        a, b = np.eye(256, dtype=np.float32)[:2]
        gallery = vr.Gallery([dict(profile="A", vector=a), dict(profile="B", vector=b)])
        votes = [dict(start=i, labels=[k], profile=k.upper(), score=.91, margin=.10)
                 for k in ("a", "b") for i in range(5)]
        spans = [(i, i + .4, ("a", "b")) for i in range(1, 50)]
        samples = np.full(38400, .05, dtype=np.float32)
        child = Mock()
        child.split.side_effect = lambda xs: [(samples, samples) for x in xs]
        child.words.side_effect = [([("yes", 1.1, 1.2)], [])] * 48 + [
            ([("yes", 1.1, 1.2)], [("no", 1.15, 1.25)])]
        counts = Counter()
        with patch.object(vr.ve, "_read_sample", return_value=samples), patch.object(
            vr, "encode", side_effect=lambda _, xs: [a, b] * (len(xs) // 2)
        ):
            rows = list(vr.separate(child, None, gallery, range(51 * 16000), spans,
                                    {"A", "B"}, vr.TrackEvidence(votes), counts))
        self.assertEqual(counts["examined"], 49)
        self.assertEqual(counts["single_read"], 48)
        self.assertEqual(counts["decoded"], 1)
        self.assertEqual(len(rows), 98)
        self.assertTrue(all(r["partial"] for r in rows[:-2]))
        self.assertTrue(all("words" not in r for r in rows[1:-2:2]))
        self.assertEqual([r["words"][0]["text"] for r in rows[-2:]], ["yes", "no"])

    def test_limit_is_distributed(self):
        spans = [(i*3, i*3+3) for i in range(vr.MAX_SOLO+100)]
        selected = vr.examples({"s": spans})
        self.assertEqual(len(selected), vr.MAX_SOLO)
        self.assertEqual(selected[-1][1], spans[-1][1])
        self.assertEqual(selected[0][0], 0)
