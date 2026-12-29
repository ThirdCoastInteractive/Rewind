"""Locate a particular repeated word by its two spoken neighbors."""

from passage import decoded_words, lexeme
from recover import agree, measure


def _match(words, req):
    word, at = req["word"], float(req["at"])
    before, after = req.get("before"), req.get("after")
    if not before and not after:
        return None
    # A phrase at a caption edge needs two anchors on the available side.
    offset = 0 if not before else 2 if not after else 1
    found = []
    for i, token in enumerate(words):
        if lexeme(token[0]) != word or abs(token[1]-at) > 1.5 or i < offset:
            continue
        group = words[i-offset:i-offset+3]
        if len(group) != 3 or group[-1][1]-group[0][1] > 2:
            continue
        keys = [lexeme(w[0]) for w in group]
        if keys.count(word) == 3:
            return None
        if (not all(keys) or len(set(keys)) < 2
                or (before and keys[offset-1] != before)
                or (after and keys[offset+1] != after)):
            continue
        found.append((group, offset))
    if len(found) != 1 or abs(found[0][0][offset][1]-at) > .5:
        return None
    return found[0]


def anchored_repeat(req, samples, origin, reader, align):
    """Accept only the same ordered trigram on two independent crops.
    The caller verifies both anchors against the source caption and rejects
    collisions with other measured occurrences.
    """
    at = float(req["at"])
    cuts = []
    windows = ((2.2, 2.4), (2.8, 2.9)) if req.get("before") else ((.65, 3.95), (1.25, 4.45))
    for lead, tail in windows:
        a = max(0, round((at-lead-origin)*16000))
        b = min(len(samples), round((at+tail-origin)*16000))
        if b-a < 16000 or (cuts and (a, b) == cuts[0][:2]):
            return []
        audio = samples[a:b]
        start = origin+a/16000
        words = decoded_words(reader.recognize(audio, sample_rate=16000), start, speech_only=True)
        match = _match(words, req)
        if not match:
            return []
        group, i = match
        cuts.append((a, b, audio, start, group, i))
    for x, y in zip(cuts[0][4], cuts[1][4]):
        if lexeme(x[0]) != lexeme(y[0]) or abs(x[1]-y[1]) > .1 or abs(x[2]-y[2]) > .1:
            return []
    # At an opening word, a long left pad can pull in the previous speaker.
    # Only use a tight pair if both recognitions give distinct source crops.
    pads = (.32, .12)
    if not req.get("before"):
        left_delta = abs(cuts[0][4][0][1] - cuts[1][4][0][1])
        right_delta = abs(cuts[0][4][-1][2] - cuts[1][4][-1][2])
        if max(left_delta, right_delta) >= .02:
            pads = (.12, .12)
    pair = [measure(audio, start, group, i, pad, align, True, extended=True)
            for (_, _, audio, start, group, i), pad in zip(cuts, pads)]
    if not agree(pair) or any(abs(w["start"]-at) > .5 for w in pair):
        return []
    return pair
