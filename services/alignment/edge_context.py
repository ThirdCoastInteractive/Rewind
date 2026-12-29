"""Measure a word at a caption break using the spoken phrase on either side."""

from passage import decoded_words, lexeme
from recover import agree, corroborate, measure


def _devoiced_past(cuts, before, after, at, align):
    """The past ending after /k/ sounds like /t/. Confirm the whole word
    first, then check the devoiced ending against the same two neighbors.
    The measured span must cover both spellings on both crops.
    """
    if not before or not after:
        return []
    pair = []
    for (audio, start, words, i), pad in zip(cuts, (.17, .31)):
        if i < 1 or i+1 >= len(words):
            return []
        phrase = words[i-1:i+2]
        fields = [lexeme(w[0]) for w in phrase]
        if fields != [before, "fucked", after] or phrase[2][1]-phrase[0][1] > 1.5:
            return []
        left = max(start, phrase[0][1]-pad)
        right = min(start+len(audio)/16000, phrase[2][2]+.24)
        samples = audio[round((left-start)*16000):round((right-start)*16000)]
        bounds = []
        for spelling in ("fucked", "fuckt"):
            tokens = [before, spelling, after]
            result = align(dict(start=left, end=right, language="en", text=" ".join(tokens)),
                           samples=samples)
            ws = result.get("words", [])
            if result.get("state") != "valid" or [lexeme(w["text"]) for w in ws] != tokens:
                return []
            word = ws[1]
            if not (ws[0]["end"] <= word["start"] < word["end"] <= ws[2]["start"]
                    and abs(word["start"]-at) <= .5 and abs(word["start"]-phrase[1][1]) <= .28
                    and word["end"] >= phrase[1][2]-.08
                    and any(.45 <= ws[j].get("score", 0) <= 1
                            and abs(ws[j]["start"]-phrase[j][1]) <= .28 for j in (0, 2))):
                return []
            bounds.append(word)
        if not agree(bounds) or not .45 <= bounds[1].get("score", 0) <= 1:
            return []
        pair.append(dict(text="fucked", pronunciation="fuckt", score=bounds[1]["score"],
                         start=min(w["start"] for w in bounds), end=max(w["end"] for w in bounds),
                         context=["", before, after, ""]))
    return pair if agree(pair) else []


def _read(samples, origin, at, wanted, reader, lead, tail):
    first = max(0, round((at-lead-origin)*16000))
    last = min(len(samples), round((at+tail-origin)*16000))
    if last-first < 16000:
        return None
    audio = samples[first:last]
    start = origin + first/16000
    words = decoded_words(reader.recognize(audio, sample_rate=16000), start, speech_only=True)
    candidates = [i for i, w in enumerate(words)
                  if lexeme(w[0]) == wanted and abs(w[1]-at) <= 1.5]
    if not candidates:
        return ()
    if len(candidates) != 1 or abs(words[candidates[0]][1]-at) > 1:
        return None
    return audio, start, words, candidates[0]


def _middle_of_three(req, samples, origin, reader, align):
    """Verify the whole repeated six-word sequence before measuring the middle word."""
    at, word, anchor = float(req["at"]), req["word"], req.get("before")
    if not anchor or word == anchor or req.get("after") != anchor:
        return []
    cuts = []
    for lead, tail in ((3.3, 3.7), (4.2, 4.4)):
        a = max(0, round((at-lead-origin)*16000))
        b = min(len(samples), round((at+tail-origin)*16000))
        start, audio = origin+a/16000, samples[a:b]
        if b-a < 16000 or (cuts and start == cuts[0][1] and len(audio) == len(cuts[0][0])):
            return []
        ws = decoded_words(reader.recognize(audio, sample_rate=16000), start, speech_only=True)
        matches = [i for i, w in enumerate(ws) if lexeme(w[0]) == word and abs(w[1]-at) <= 1.5]
        if len(matches) != 3:
            return []
        if any(0 <= k < len(ws) and lexeme(ws[k][0]) == word
               for k in (matches[0]-2, matches[0]+6)):
            return []
        phrase = ws[matches[0]:matches[0]+6]
        if ([lexeme(w[0]) for w in phrase] != [word, anchor]*3
                or abs(phrase[2][1]-at) > .5
                or not phrase[0][1] < at < phrase[4][1]):
            return []
        cuts.append((audio, start, phrase))
    for i, (x, y) in enumerate(zip(cuts[0][2], cuts[1][2])):
        if abs(x[1]-y[1]) > (.1 if i%2 == 0 else .15):
            return []
    pair = [measure(audio, start, phrase, 2, pad, align, True, extended=True, tail=.24)
            for (audio, start, phrase), pad in zip(cuts, (.17, .31))]
    if not agree(pair):
        return []
    for target, (_, _, phrase) in zip(pair, cuts):
        if not (phrase[1][1] < target["start"] < target["end"] <= phrase[3][1]):
            return []
    return pair


def recover_edge(req, samples, origin, reader, align):
    """Require a unique unprompted word plus a shared neighboring anchor.

    A short cue may omit the preceding article or the start of the next
    sentence. Use longer audio to identify the phrase, then bound the
    returned measurements to the word itself on both reads.
    """
    at, wanted = float(req["at"]), req["word"]
    before, after = req.get("before"), req.get("after")
    if req.get("repeat") and req.get("paired_word"):
        return _middle_of_three(req, samples, origin, reader, align)
    if not (before or after) or wanted in (before, after) or req.get("repeat"):
        return []
    cuts = []
    pads = []
    for lead, tail, pad in ((4.8, 5., .17), (3.3, 3.7, .31), (4.9, 4.9, .27)):
        cut = _read(samples, origin, at, wanted, reader, lead, tail)
        # Retry a missing recognition on a wider crop, never a repeated
        # occurrence or a conflicting placement. Keep two exact reads.
        if cut == () and cuts:
            continue
        if not cut or (cuts and cut[1] == cuts[0][1] and len(cut[0]) == len(cuts[0][0])):
            return []
        cuts.append(cut)
        pads.append(pad)
        if len(cuts) == 2:
            break
    if len(cuts) != 2:
        return []
    if not corroborate([c[2] for c in cuts], wanted, at, before, after):
        return []
    if wanted == "fucked":
        pair = _devoiced_past(cuts, before, after, at, align)
        if pair:
            return pair
    # Keep both anchors where possible. A one-sided phrase must still
    # contain the matching anchor in both decodes and alignment windows.
    for left, right in ((1, 1), (2, 0), (0, 2), (2, 2)):
        pair = []
        for (audio, start, words, i), pad in zip(cuts, pads):
            low = max(0, i-left)
            phrase = words[low:i+right+1]
            index = i-low
            if len(phrase) < 2:
                break
            hit = measure(audio, start, phrase, index, pad, align, True, extended=True, tail=.24)
            if not hit or abs(hit["start"]-at) > 1:
                break
            pair.append(hit)
        if len(pair) != 2 or not agree(pair):
            continue
        if ((before and all(w["context"][1] == before for w in pair))
                or (after and all(w["context"][2] == after for w in pair))):
            return pair
    return []
