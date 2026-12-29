import unittest

from recover import corroborate


class SpeechRecovery(unittest.TestCase):
    def test_missing_crop_uses_distinct_confirmation_not_a_vote(self):
        from recover import recover_samples
        from unittest.mock import Mock, patch
        from types import SimpleNamespace
        reader = Mock()
        req = {"at":5,"word":"word","before":"my"}
        first = SimpleNamespace(tokens=[" my"," word"], timestamps=[3,3.4])
        missing = SimpleNamespace(tokens=[], timestamps=[])
        third = SimpleNamespace(tokens=[" my"," word"], timestamps=[2.6,3])
        conflict = SimpleNamespace(tokens=[" my"," word"], timestamps=[2,2.7])
        weights = Mock()
        weights.is_file.return_value = False
        def align(req, samples):
            return {"state":"valid","words":[
                {"text":"my","start":4.6,"end":4.9,"score":.72},
                {"text":"word","start":5,"end":5.2,"score":.8}]}
        reader.recognize.side_effect = [first, missing, third]
        self.assertEqual(len(recover_samples(req,range(160000),0,reader,align,weights)), 2)
        reader.recognize.side_effect = [first, conflict]
        self.assertEqual(recover_samples(req,range(160000),0,reader,align,weights), [])

    def test_extended_crop_needs_measured_neighbor_on_each_read(self):
        from recover import verify_pair
        words = [["my",1.5,1.7], ["word",2,2.2]]
        cuts = [(range(64000),0,words),(range(48000),1,words)]
        for anchor, target, count in [(.7,.8,2),(.1,.8,0),(.7,.2,0)]:
            def align(req, samples):
                return {"state":"valid","words":[
                    {"text":"my","start":1.5,"end":1.8,"score":anchor},
                    {"text":"word","start":2,"end":2.3,"score":target}]}
            pair = verify_pair(cuts, {"word":"word","at":2,"before":"my"}, align, extended=True)
            self.assertEqual(len(pair), count)

    def test_same_word_needs_shared_neighbor_and_timing(self):
        a = [["my", 9.5, 9.6], ["word.", 10, 10.16], ["here", 10.4, 10.5]]
        b = [["the", 9.6, 9.7], ["Word", 10.04, 10.2], ["here!", 10.42, 10.55]]

        def agreed(reads):
            return corroborate(reads, "word", 10, "my", "here")

        self.assertTrue(agreed([a, b]))
        self.assertFalse(agreed([a, b[:2]]))
        self.assertFalse(agreed([a, b + [["word", 10.7, 10.9]]]))
        self.assertFalse(agreed([a, b[:1] + [["word", 10.15, 10.3]] + b[2:]]))
        self.assertFalse(agreed([a, b[:1] + [["other", 10, 10.2]] + b[2:]]))
        self.assertFalse(corroborate([a, b], "word", 12, "my", "here"))

    def test_only_distant_duplicates_are_irrelevant(self):
        from recover import locate
        words = [["word", 7, 7.3], ["word", 10, 10.3], ["word", 12, 12.3]]
        self.assertEqual(locate(words, "word", 10), 1)
        self.assertIsNone(locate(words, "word", 11))

    def test_punctuation_does_not_extend_speech(self):
        from passage import decoded_words
        from types import SimpleNamespace
        result = SimpleNamespace(tokens=[" wor", "d", "."], timestamps=[0, .2, .7])
        self.assertEqual(decoded_words(result, 1, speech_only=True), [["word.", 1, 1.2]])
        self.assertEqual(decoded_words(result, 1), [["word.", 1, 1.7]])

    def test_ending_uses_preceding_context(self):
        from recover import verify_pair
        def align(req, samples):
            self.assertEqual(req["text"], "my word")
            return {"state": "valid", "words": [
                {"text":"my","start":1.5,"end":1.8,"score":.81},
                {"text":"word","start":2,"end":2.3,"score":.82}]}
        cuts = [(range(64000), 0, [["my",1.5,1.7], ["word.",2,2.2]]),
                (range(48000), 1, [["my",1.52,1.72], ["word",2.02,2.2]])]
        pair = verify_pair(cuts, {"word":"word","at":2,"before":"my"}, align)
        self.assertEqual(len(pair), 2)
        self.assertEqual(pair[0]["context"], ["", "my", "", ""])

    def test_no_duplicate_speaker_guess(self):
        from recover import recover_samples
        from unittest.mock import Mock, patch
        from types import SimpleNamespace
        reader = Mock()
        missing = SimpleNamespace(tokens=[], timestamps=[])
        voice = SimpleNamespace(tokens=[" my"," word"], timestamps=[3,3.4])
        reader.recognize.side_effect = [missing, missing, voice, voice]
        with patch("recover.voices", return_value=[range(32000),range(32000)]):
            align = Mock()
            out = recover_samples({"at":5,"word":"word","before":"my"},
                                  range(160000),0,reader,align,Mock())
            self.assertEqual(out, [])
            align.assert_not_called()

    def test_complementary_context_still_needs_two_independent_reads(self):
        from recover import verify_pair
        from unittest.mock import patch
        req = {"word":"word","at":4,"before":"last"}
        words = [["this",3.4,3.5],["is",3.6,3.7],["last",3.8,3.9],["word.",4.,4.2]]
        cuts = [(None, 1, words), (None, 2, words)]
        w = dict(start=4.,end=4.24,score=.7,context=["is","last","",""])
        for measurements, accepted in [
            ([None, w, w, None], True),
            ([None, w, None, w], False),
            ([None, w, dict(w,start=4.13), None], False),
            ([None, w, dict(w,context=["another","last","",""]), None], False),
        ]:
            with patch("recover.measure", side_effect=measurements):
                result = verify_pair(cuts, req, None, isolated=True)
                self.assertEqual(bool(result), accepted)
                if accepted:
                    self.assertEqual(result[0]["isolated_prefix"], ["this","is","last"])
