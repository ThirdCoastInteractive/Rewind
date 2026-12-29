"""Match spoken numbers and split contractions around a word obscured by another voice."""

from passage import decoded_words, lexeme
from recover import agree, corroborate, measure


def recover_edge_stems(req, samples, origin, reader, align, split):
    before, after = req.get("before"), req.get("after")
    target, at = req["word"], float(req["at"])
    if not (before or after) or target in (before, after) or req.get("repeat"):
        return []
    cuts = []
    # Keep the short pronoun cue clear of any next speaker. The two
    # separations use distinct source cuts even for a one-word reply.
    pronoun = before in ("you're", "we're", "they're")
    windows = ((3.6, 3.5), (4.4, 3.9) if pronoun else (4.9, 4.9))
    if req.get("close_reads"):
        if before or not after or len(after) < 3:
            return []
        windows = ((4.9, 4.9), (4.4, 3.9))
    for lead, tail in windows:
        a = max(0, round((at-lead-origin)*16000))
        b = min(len(samples), round((at+tail-origin)*16000))
        start = origin + a/16000
        if b-a < 16000 or (cuts and cuts[0][1] == start and len(cuts[0][0]) == b-a):
            return []
        candidates = []
        for stem in split(samples[a:b]):
            words = decoded_words(reader.recognize(stem, sample_rate=16000), start, speech_only=True)
            for i, word in enumerate(words):
                if lexeme(word[0]) == target and abs(word[1]-at) <= 1.5:
                    candidates.append((stem, start, words, i))
        if len(candidates) != 1:
            return []
        stem, start, words, i = candidates[0]
        if (abs(words[i][1]-at) > .75
                or (before and (i == 0 or lexeme(words[i-1][0]) != before))
                or (after and (i+1 == len(words) or lexeme(words[i+1][0]) != after))):
            return []
        low = i-int(bool(before))
        phrase = words[low:i+1+int(bool(after))]
        if phrase[-1][1]-phrase[0][1] > 1.5:
            return []
        cuts.append((stem, start, phrase, i-low))
    if not corroborate([c[2] for c in cuts], target, at, before, after):
        return []
    pair = [measure(stem, start, phrase, index, pad, align, True, extended=True, tail=.24)
            for (stem, start, phrase, index), pad in zip(cuts, (.17, .17 if pronoun else .31))]
    if not agree(pair):
        return []
    for token in pair:
        token["separated"] = True
    return pair
