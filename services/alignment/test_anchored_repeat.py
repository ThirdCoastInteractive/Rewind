import unittest
from types import SimpleNamespace

from anchored_repeat import anchored_repeat


class RepeatTests(unittest.TestCase):
    def check(self, changed=False, score=.7, shift=0, duplicate=False):
        leads = iter([2.2, 2.8])

        def recognize(samples, sample_rate):
            lead = next(leads)
            anchor = " it" if changed and lead > 2.5 else " you"
            tokens = [anchor, " really", " really"]
            times = [lead-.72, lead-.38, lead]
            if duplicate:
                tokens.append(" really")
                times.append(lead+.4)
            return SimpleNamespace(tokens=tokens, timestamps=times)

        offsets = iter([0, shift])

        def align(req, samples):
            delta = next(offsets)
            return dict(state="valid", words=[
                dict(text="you", start=4.3, end=4.5, score=.7),
                dict(text="really", start=4.62, end=4.9, score=.8),
                dict(text="really", start=5+delta, end=5.24, score=score)])

        return anchored_repeat(dict(at=5, word="really", before="really", after=""),
                               range(160000), 0, SimpleNamespace(recognize=recognize), align)

    def test_adjacent_copies(self):
        self.assertEqual([w["start"] for w in self.check()], [5, 5])
        for args in [dict(changed=True), dict(score=.44), dict(shift=.15), dict(duplicate=True)]:
            self.assertFalse(self.check(**args))
