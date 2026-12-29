import unittest
from types import SimpleNamespace

from edge_stems import recover_edge_stems


class TestEdgeStems(unittest.TestCase):
    def check(self, *, pronoun=False, duplicate=False, mismatch=False, weak=False, tagged=False):
        lead = iter([4.9, 4.9, 4.4, 4.4] if tagged else [3.6, 3.6] + [4.4 if pronoun else 4.9]*2)
        speech = [" You're", " word"] if pronoun else [" word", " seven"]
        wrong = [" other", " word"] if pronoun else [" word", " nine"]
        second = speech if duplicate else [" no", " way"]
        stems = iter([speech, second, second, wrong if mismatch else speech])

        def recognize(audio, sample_rate):
            start = next(lead) - (.3 if pronoun else 0)
            return SimpleNamespace(tokens=next(stems), timestamps=[start, start+.3])

        def align(req, samples):
            start = 4.7 if pronoun else 5
            return dict(state="valid", words=[
                dict(text=text, start=start+i*.3, end=start+i*.3+.2, score=.3 if weak else .75)
                for i, text in enumerate(req["text"].split())])

        req = dict(at=5, word="word", before="you're" if pronoun else "", after="" if pronoun else "seven", close_reads=tagged)
        return recover_edge_stems(req, range(160000), 0, SimpleNamespace(recognize=recognize), align,
                                  lambda audio: (audio, audio))

    def test_two_separated_reads_must_agree(self):
        self.assertEqual(len(self.check(tagged=True)), 2)
        self.assertFalse(self.check(tagged=True, duplicate=True))
        for pronoun in (False, True):
            with self.subTest(pronoun=pronoun):
                pair = self.check(pronoun=pronoun)
                self.assertEqual([(w["start"],w["end"],w["separated"]) for w in pair], [(5,5.2,True)]*2)
                self.assertFalse(self.check(pronoun=pronoun, duplicate=True))
                self.assertFalse(self.check(pronoun=pronoun, mismatch=True))
                self.assertFalse(self.check(pronoun=pronoun, weak=True))
