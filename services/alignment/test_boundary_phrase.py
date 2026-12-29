import unittest
from types import SimpleNamespace

from boundary_phrase import recover_boundary


class BoundaryPhraseTest(unittest.TestCase):
    def read(self, *, duplicate=False, shift=0, score=.71, left="all", blank=False, conflict=False):
        leads = iter([3.7, 4.95+shift, 4.4])

        def recognize(samples, sample_rate):
            t = next(leads)
            if blank and t == 4.95:
                return SimpleNamespace(tokens=[], timestamps=[])
            tokens = [" all", " word", " there"]
            if conflict and t == 4.95:
                tokens[1] = " disagreement"
            stamps = [t+.3, t+.6, t+.9]
            if duplicate:
                tokens *= 2
                stamps += [v-1 for v in stamps]
            return SimpleNamespace(tokens=tokens, timestamps=stamps)

        def align(req, samples):
            return dict(state="valid", words=[
                dict(text="all", start=5.3, end=5.5, score=.82),
                dict(text="word", start=5.6, end=5.85, score=score),
                dict(text="there", start=5.9, end=6.1, score=.78)])

        return recover_boundary(dict(at=5, before=left, word="word", after="there"),
                                range(160000), 0, SimpleNamespace(recognize=recognize), align)

    def test_only_target_moves(self):
        self.assertEqual([(w["start"], w["end"]) for w in self.read()], [(5.6, 5.85)]*2)
        self.assertEqual([(w["start"], w["end"]) for w in self.read(blank=True)], [(5.6, 5.85)]*2)

    def test_refuse_wrong_or_unconfirmed_occurrence(self):
        for kw in (dict(duplicate=True), dict(shift=.17), dict(score=.4), dict(left="other"), dict(conflict=True)):
            self.assertFalse(self.read(**kw))
