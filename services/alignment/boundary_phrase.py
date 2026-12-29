"""Resolve a cue-edge dispute against neighboring speech on two crops."""

from passage import decoded_words, lexeme
from recover import agree, corroborate, measure


def _candidate(words, key, at, left, right):
    # Proximity alone cannot distinguish the two turns of a repeat.
    nearby = [i for i, w in enumerate(words) if lexeme(w[0]) == key and abs(w[1]-at) <= 1.5]
    if len(nearby) == 1:
        return nearby[0]
    exact = [i for i in nearby if 0 < i < len(words)-1
             and lexeme(words[i-1][0]) == left and lexeme(words[i+1][0]) == right]
    if len(exact) != 1 or abs(words[exact[0]][1]-at) > .5:
        return None
    i = exact[0]
    if any(abs(words[j][1]-words[i][1]) < .6 for j in nearby if j != i):
        return None
    return i


def recover_boundary(req, samples, origin, reader, align):
    """Use a caption on the other side of the boundary as an anchor.

    Both crops must have matching target and anchor tokens. Only the
    measured target is returned. Go checks the full surrounding phrase
    against this occurrence and rejects conflicting neighboring captions.
    """
    left, key, right = req.get("before"), req["word"], req.get("after")
    if not left or not right or key in (left, right):
        return []
    at = float(req["at"])
    cuts = []
    for lead, tail in ((3.7, 4.2), (4.95, 4.95), (4.4, 3.8)):
        a = max(0, round((at-lead-origin)*16000))
        b = min(len(samples), round((at+tail-origin)*16000))
        start = origin+a/16000
        if b-a < 16000 or (cuts and start == cuts[0][1] and b-a == len(cuts[0][0])):
            return []
        y = samples[a:b]
        words = decoded_words(reader.recognize(y, sample_rate=16000), start, speech_only=True)
        # An empty region in one crop can be a clipped recognition.
        # Never replace a conflicting word or a competing occurrence.
        if not any(abs(w[1]-at) <= 1.5 for w in words):
            continue
        i = _candidate(words, key, at, left, right)
        if i is None or not (0 < i < len(words)-1):
            return []
        if [lexeme(w[0]) for w in words[i-1:i+2]] != [left, key, right]:
            return []
        if words[i+1][1]-words[i-1][1] > 1.7:
            return []
        cuts.append((y, start, words, i))
        if len(cuts) == 2:
            break
    if len(cuts) != 2 or not corroborate([ws[i-1:i+2] for _, _, ws, i in cuts], key, at, left, right):
        return []
    for radius in (1, 2):
        pair = []
        for (y, start, ws, i), pad in zip(cuts, (.18, .31)):
            lo = max(0, i-radius)
            w = measure(y, start, ws[lo:i+radius+1], i-lo, pad, align,
                        True, extended=True, tail=.24)
            if not w:
                break
            w["context"] = [lexeme(ws[j][0]) if 0 <= j < len(ws)
                            and abs(ws[j][1]-ws[i][1]) <= 1.5 else ""
                            for j in (i-2, i-1, i+1, i+2)]
            pair.append(w)
        if len(pair) == 2 and agree(pair):
            return pair
    return []
