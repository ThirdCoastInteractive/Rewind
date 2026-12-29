import unittest
from types import SimpleNamespace

from edge_context import recover_edge


class EdgeContextTests(unittest.TestCase):
    def test_middle_repeat_uses_all_six_tokens(self):
        def check(copies):
            leads = iter([3.3, 4.2])

            def recognize(audio, sample_rate):
                lead = next(leads)
                return SimpleNamespace(tokens=[" word", " it"]*copies,
                                       timestamps=[lead-.35+i*.34 for i in range(2*copies)])

            def align(req, samples):
                return dict(state="valid", words=[
                    dict(text=w, start=4.65+i*.34, end=4.85+i*.34, score=.75)
                    for i, w in enumerate(req["text"].split())])

            return recover_edge(dict(at=5, word="word", before="it", after="it",
                                     paired_word=True, repeat=True), range(160000), 0,
                                SimpleNamespace(recognize=recognize), align)

        self.assertEqual([round(w["start"], 2) for w in check(3)], [5.33, 5.33])
        self.assertFalse(check(2))
        self.assertFalse(check(4))

    def test_devoiced_ending_needs_identical_alignment(self):
        def check(shift):
            leads = iter([4.8, 3.3])

            def recognize(audio, sample_rate):
                lead = next(leads)
                return SimpleNamespace(tokens=[" are", " fucked", " like"],
                                       timestamps=[lead-.24, lead, lead+.35])

            def align(req, samples):
                words = []
                for token in req["text"].split():
                    start = {"are":4.76, "fucked":5, "fuckt":5+shift, "like":5.35}[token]
                    words.append(dict(text=token, start=start, end=start+.16,
                                      score=.32 if token == "fucked" else .75))
                return dict(state="valid", words=words)

            return recover_edge(dict(at=5, word="fucked", before="are", after="like"),
                                range(160000), 0, SimpleNamespace(recognize=recognize), align)

        self.assertEqual([w["text"] for w in check(.02)], ["fucked"]*2)
        self.assertFalse(check(.15))

    def pair(self, *, mismatch=False, shift=0, score=.75, repeat=False, omitted=False):
        leads = iter([4.8, 3.3, 4.9])
        calls = []

        def recognize(audio, sample_rate):
            lead = next(leads)
            word = " other" if omitted and lead != 4.8 else " word"
            return SimpleNamespace(
                tokens=[" is" if mismatch else " the", word, " word" if repeat else " next"],
                timestamps=[lead-.3, lead, lead+.3])

        def align(req, samples):
            calls.append(req)
            delta = shift if req["start"] < 4.46 else 0
            timings = {"the": (4.7, 4.9), "word": (5+delta, 5.16+delta), "next": (5.3, 5.6)}
            return dict(state="valid", words=[
                dict(text=text, score=score if text == "word" else .9,
                     start=timings[text][0], end=timings[text][1])
                for text in req["text"].split()])

        return recover_edge(dict(at=5, word="word", before="the", after="different"),
                            range(160000), 0, SimpleNamespace(recognize=recognize), align)

    def test_anchor_from_previous_caption_never_extends_the_mute(self):
        result = self.pair()
        self.assertEqual([(w["start"], w["end"]) for w in result], [(5, 5.16)]*2)

    def test_both_reads_must_agree(self):
        for kwargs in (dict(mismatch=True), dict(shift=.12), dict(score=.42),
                       dict(repeat=True), dict(omitted=True)):
            with self.subTest(kwargs=kwargs):
                self.assertFalse(self.pair(**kwargs))
