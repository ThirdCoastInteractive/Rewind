import unittest
from types import SimpleNamespace
from unittest.mock import Mock

from recover import close_reads, local_pronunciation, remaining_repeat


class ShortReads(unittest.TestCase):
    def test_reduced_pronunciation_needs_exact_reads_and_both_boundaries(self):
        req = dict(word="fucking", at=1, before="my", after="word")
        words = [["my", .7, .82], ["fucking", 1, 1.14], ["word", 1.3, 1.5]]
        cuts = [(range(32000), 0, words), (range(30000), .05, words)]
        for text, delta, score, expected in [("fucking", 0, .6, True),
                                             ("fuckin", 0, .6, False),
                                             ("fucking", .15, .6, False),
                                             ("fucking", 0, .4, False)]:
            words[1][0] = text
            def align(req, samples):
                token = req["text"].split()[1]
                shift = delta if token == "fuckin" else 0
                return dict(state="valid", words=[
                    dict(text="my", start=.7, end=.88, score=.8),
                    dict(text=token, start=1+shift, end=1.2, score=score if token=="fuckin" else .4),
                    dict(text="word", start=1.25, end=1.5, score=.8)])
            self.assertEqual(bool(local_pronunciation(cuts, req, align)), expected)

    def test_last_repeat_needs_an_earlier_measured_copy(self):
        words = [["my", .7, .82], ["word", 1, 1.14], ["here", 1.3, 1.5]]
        cuts = [(range(32000), 0, words), (range(30000), .05, words)]
        for prior, ok in [(.25, True), (0, False), (.8, False)]:
            req = dict(word="word", before="my", at=1, prior_end=prior)
            def align(req, samples):
                return dict(state="valid", words=[dict(text=t, start=a, end=b, score=.7) for t,a,b in words])
            self.assertEqual(bool(remaining_repeat(cuts, req, align)), ok)

    def test_repeated_word_requires_unique_left_and_right_context(self):
        req = dict(word="word", before="my", after="first", at=5, repeat=True)
        for second, success in [("last", True), ("first", False)]:
            reader = Mock()
            reader.recognize.side_effect = [
                SimpleNamespace(tokens=[" my", " word", " first", " my", " word", " "+second],
                                timestamps=[offset+d for d in (-.3, 0, .4, .7, 1.1, 1.4)])
                for offset in (2.4, 2.)]
            def align(req, samples):
                self.assertEqual(req["text"], "my word first")
                return dict(state="valid", words=[
                    dict(text=t, start=s, end=s+.2, score=.75)
                    for t, s in zip(("my", "word", "first"), (4.7, 5., 5.4))])
            result = close_reads(req, range(160000), 0, reader, align)
            self.assertEqual(bool(result), success)

    def test_same_crop_cannot_confirm_itself(self):
        reader = Mock()
        self.assertFalse(close_reads(dict(word="word", at=.5), range(24000), 0, reader, Mock()))
        reader.recognize.assert_not_called()

    def test_separated_read_needs_one_candidate_per_crop(self):
        import numpy as np
        req = dict(word="word", at=5, before="my")
        empty = SimpleNamespace(tokens=[], timestamps=[])
        voice = SimpleNamespace(tokens=[" my", " word"], timestamps=[2., 2.4])
        reader = Mock()
        reader.recognize.side_effect = [empty, empty, voice, empty, voice]
        align = Mock()
        result = close_reads(req, np.ones(160000), 0, reader, align, lambda y: [y, y, y])
        self.assertFalse(result)
        align.assert_not_called()
