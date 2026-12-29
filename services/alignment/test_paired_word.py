import unittest
from types import SimpleNamespace

from recover import paired_word, separated_word


class PairedWordTests(unittest.TestCase):
    def test_separated_turn_needs_one_exact_phrase_on_each_crop(self):
        def check(other, shift=0, score=.81):
            stems = {}

            def split(audio):
                main = [" you", " word", " again"]
                for tokens in ([main, other] if len(audio) < 120000 else [other, main]):
                    stem = range(len(audio))
                    stems[id(stem)] = tokens
                    yield stem

            leads = iter([3.6, 3.6, 4.9+shift, 4.9+shift])

            def recognize(audio, sample_rate):
                lead = next(leads)
                return SimpleNamespace(tokens=stems[id(audio)], timestamps=[lead-.35, lead, lead+.35])

            def align(req, samples):
                return dict(state="valid", words=[
                    dict(text="you", start=4.7, end=4.92, score=.86),
                    dict(text="word", start=5, end=5.28, score=score),
                    dict(text="again", start=5.34, end=5.7, score=.74)])

            return separated_word(dict(at=5, word="word", before="you", after="again"),
                                  range(160000), 0, SimpleNamespace(recognize=recognize), align, split)

        self.assertEqual([(w["start"], w["end"]) for w in check([])], [(5, 5.28)]*2)
        self.assertFalse(check([" you", " word", " again"]))
        self.assertFalse(check([" another", " word", " here"]))
        self.assertFalse(check([], shift=.17))
        self.assertFalse(check([], score=.39))

    def check_pair(self, *, shift=0, score=.74, before="the", repeat=False):
        offsets = iter([3.1, 4.6])
        windows = iter([0, shift, 0, shift])

        def recognize(audio, sample_rate):
            lead = next(offsets)
            tokens = [" the", " word", " word" if repeat else " now"]
            return SimpleNamespace(tokens=tokens, timestamps=[lead-.26, lead, lead+.31])

        def align(req, samples):
            delta = next(windows)
            return dict(state="valid", words=[
                dict(text="the", start=4.74, end=4.92, score=.83),
                dict(text="word", start=5+delta, end=5.2, score=score),
                dict(text="now", start=5.31, end=5.5, score=.72)])

        return paired_word(dict(at=5, word="word", before=before), range(160000), 0,
                           SimpleNamespace(recognize=recognize), align)

    def test_context_stays_outside_word(self):
        pair = self.check_pair(shift=.04)
        self.assertEqual([(w["start"], w["end"]) for w in pair], [(5, 5.2), (5.04, 5.2)])

    def test_rejects_ambiguous_or_weak_readings(self):
        for params in (dict(repeat=True), dict(score=.4), dict(before="other"), dict(shift=.12)):
            self.assertFalse(self.check_pair(**params))
