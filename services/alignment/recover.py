"""Verify a disputed English token against two unprompted reads of the recording."""
from functools import lru_cache
import math
import os
from pathlib import Path
import re
import subprocess
import threading

from passage import decoded_words, lexeme

_lock = threading.Lock()


@lru_cache(maxsize=1)
def recognizer(model):
    import onnx_asr
    import onnxruntime
    options = onnxruntime.SessionOptions()
    options.intra_op_num_threads = max(1, min(8, int(os.getenv("ALIGNMENT_CPU_THREADS", "2"))))
    options.inter_op_num_threads = 1
    return onnx_asr.load_model(
        "nemo-parakeet-tdt-0.6b-v3", path=model, quantization="int8",
        providers=["CPUExecutionProvider"], sess_options=options,
    ).with_timestamps()


def locate(words, wanted, at):
    # A line repeated elsewhere in the excerpt is irrelevant. Two candidates
    # inside the search radius still cannot be distinguished by proximity.
    matches = [i for i, w in enumerate(words)
               if lexeme(w[0]) == wanted and abs(w[1]-at) <= 1.5]
    return matches[0] if len(matches) == 1 else None


def corroborate(reads, wanted, at, before, after):
    """Require the same occurrence and an adjacent transcript anchor."""
    positions = [locate(words, wanted, at) for words in reads]
    if None in positions or len(positions) != 2:
        return False
    a, b = (words[i] for words, i in zip(reads, positions))
    if abs(a[1]-b[1]) > .10 or abs(a[2]-b[2]) > .10:
        return False
    for delta, neighbor in [(-1, before), (1, after)]:
        if neighbor and all(
            0 <= i+delta < len(words) and lexeme(words[i+delta][0]) == neighbor
            for words, i in zip(reads, positions)
        ):
            return True
    return False


def measure(samples, origin, words, i, pad, align, contextual, *, extended=False, tail=.32):
    anchor = words[i][1]
    # Include a preceding word to keep pauses and trailing consonants from
    # being forced into the first word. This also handles sentence endings.
    first = i
    if contextual:
        while first > max(0, i-(4 if extended else 2)) and words[first-1][1] >= anchor-(2 if extended else 1.2):
            first -= 1
    last = i + (4 if extended else 2 if contextual else 6)
    phrase = [w for w in words[first:last] if w[1] < anchor+2.8]
    if len(phrase) < 2:
        return None
    offset = i-first
    left = max(origin, phrase[0][1]-pad)
    right = min(origin+len(samples)/16000, phrase[-1][2]+tail)
    clip = samples[round((left-origin)*16000):round((right-origin)*16000)]
    fields = [lexeme(w[0]) if contextual else w[0] for w in phrase]
    if not all(fields) or len(clip) < 1600:
        return None
    result = align(dict(language="en", start=left, end=right, text=" ".join(fields)),
                   samples=clip)
    aligned = result.get("words", [])
    if result.get("state") != "valid" or len(aligned) != len(phrase):
        return None
    w = aligned[offset]
    if not (lexeme(w["text"]) == lexeme(words[i][0]) and .45 <= w.get("score", 0) <= 1
            and abs(w["start"]-anchor) <= .28 and w["end"] >= words[i][2]-.08
            and (not offset or aligned[offset-1]["end"] <= w["start"])
            and (offset+1 == len(aligned) or w["end"] <= aligned[offset+1]["start"])):
        return None
    if extended:
        # A longer read is useful when a tight crop clips a consonant. Also
        # require a measured anchor on this crop, close to the ASR position.
        if not any(0 <= j < len(phrase) and .45 <= aligned[j].get("score", 0) <= 1
                   and lexeme(aligned[j]["text"]) == lexeme(phrase[j][0])
                   and abs(aligned[j]["start"]-phrase[j][1]) <= .28
                   for j in (offset-1, offset+1)):
            return None
    # Preserve the unprompted local word order for the caller to compare
    # against stale caption times. No transcript content is supplied to ASR.
    return dict(w, context=[lexeme(words[j][0]) if 0 <= j < len(words)
                            and abs(words[j][1]-anchor) <= 1.5 else ""
                            for j in (i-2, i-1, i+1, i+2)])


def agree(pair):
    a, b = pair
    return (a and b and abs(a["start"]-b["start"]) <= .1
            and abs(a["end"]-b["end"]) <= .1
            and min(a["end"], b["end"]) > max(a["start"], b["start"])
            and .06 <= max(a["end"], b["end"])-min(a["start"], b["start"]) <= 1)


def verify_pair(cuts, req, align, *, isolated=False, extended=False):
    reads = [cut[2] for cut in cuts]
    wanted, at = req["word"], float(req["at"])
    if not corroborate(reads, wanted, at, req.get("before"), req.get("after")):
        return []
    if extended:
        result = [measure(samples, origin, words, locate(words, wanted, at), pad,
                          align, True, extended=True)
                  for (samples, origin, words), pad in zip(cuts, (.22, .07))]
        return result if agree(result) else []
    attempts = []
    for contextual in (False, True):
        result = [measure(samples, origin, words, locate(words, wanted, at), pad, align, contextual)
                  for (samples, origin, words), pad in zip(cuts, (.18, .08))]
        attempts.append(result)
        if agree(result):
            break
    else:
        # At a speaker change one crop may lose the next voice. Accept
        # complementary contexts only if each crop has exactly one valid
        # measurement and both decodes agree on the two preceding words.
        valid = [[w for w in crop if w] for crop in zip(*attempts)]
        if any(len(crop) != 1 for crop in valid):
            return []
        result = [crop[0] for crop in valid]
        prefix = result[0]["context"][:2]
        if not all(prefix) or prefix != result[1]["context"][:2] or not agree(result):
            return []
    if isolated:
        for w, words in zip(result, reads):
            pos = locate(words, wanted, at)
            if pos >= 3 and words[pos][1]-words[pos-3][1] <= 1.5:
                w["isolated_prefix"] = [lexeme(v[0]) for v in words[pos-3:pos]]
    return result


@lru_cache(maxsize=1)
def separator(weights):
    import torch
    import torchaudio
    torch.set_num_threads(max(1, min(8, int(os.getenv("ALIGNMENT_CPU_THREADS", "2")))))
    model = torchaudio.models.conv_tasnet_base(num_sources=2).eval()
    model.load_state_dict(torch.load(weights, map_location="cpu", weights_only=True))
    return model


def voices(samples, weights):
    import numpy as np
    import torch
    from scipy.signal import resample_poly
    source = torch.from_numpy(resample_poly(samples, 1, 2))[None, None, :]
    with torch.inference_mode():
        stems = separator(weights)(source)[0].numpy()
    for stem in stems:
        y = resample_poly(stem, 2, 1).astype("float32")[:len(samples)]
        y *= .90 / max(.01, float(np.max(np.abs(y))))
        yield y


def local_pronunciation(cuts, req, align):
    """Resolve a reduced final consonant only after exact, unprompted
    identification by both reads. Keep the original word and the union
    of the full and spoken forms' measured edges.
    """
    wanted, at = req["word"], float(req["at"])
    if wanted != "fucking" or not req.get("before") or not req.get("after"):
        return []
    phrase = [req["before"], wanted, req["after"]]
    reads = []
    for _, _, words in cuts:
        matches = [i for i in range(1, len(words)-1)
                   if [lexeme(w[0]) for w in words[i-1:i+2]] == phrase]
        if len(matches) != 1 or abs(words[matches[0]][1]-at) > .5:
            return []
        i = matches[0]
        reads.append(words[i-1:i+2])
    if not corroborate(reads, wanted, at, phrase[0], phrase[2]):
        return []
    pair = []
    for (samples, origin, _), words, pad in zip(cuts, reads, (.14, .24)):
        left = max(origin, words[0][1]-pad)
        right = min(origin+len(samples)/16000, words[2][2]+.22)
        clip = samples[round((left-origin)*16000):round((right-origin)*16000)]
        bounds = []
        for spelling in (wanted, "fuckin"):
            fields = [phrase[0], spelling, phrase[2]]
            out = align(dict(language="en", start=left, end=right, text=" ".join(fields)), samples=clip)
            ws = out.get("words", [])
            if out.get("state") != "valid" or [lexeme(w["text"]) for w in ws] != fields:
                return []
            w = ws[1]
            if not (ws[0]["end"] <= w["start"] < w["end"] <= ws[2]["start"]
                    and abs(w["start"]-words[1][1]) <= .28 and w["end"] >= words[1][2]-.08
                    and any(.45 <= ws[j].get("score", 0) <= 1 and abs(ws[j]["start"]-words[j][1]) <= .28
                            for j in (0, 2))):
                return []
            bounds.append(w)
        if not agree(bounds) or not .45 <= bounds[1].get("score", 0) <= 1:
            return []
        pair.append(dict(text=wanted, score=bounds[1]["score"], pronunciation="fuckin",
                         start=min(w["start"] for w in bounds), end=max(w["end"] for w in bounds),
                         context=["", phrase[0], phrase[2], ""]))
    return pair if agree(pair) else []


def remaining_repeat(cuts, req, align):
    """The earlier copy has its own verified time. Never transfer that
    measurement to the last copy or use an unverified native time as proof.
    """
    prior, at = float(req["prior_end"]), float(req["at"])
    if not req.get("before") or not 0 < prior < at-.5:
        return []
    selected = []
    for y, start, words in cuts:
        matches = [i for i, w in enumerate(words) if lexeme(w[0]) == req["word"]
                   and prior+.15 < w[1] <= at+1.5]
        if len(matches) != 1:
            return []
        i = matches[0]
        if (not 0 < i < len(words)-1 or abs(words[i][1]-at) > .28
                or words[i-1][1] <= prior or lexeme(words[i-1][0]) != req["before"]):
            return []
        selected.append((y, start, words[i-1:i+2]))
    if lexeme(selected[0][2][2][0]) != lexeme(selected[1][2][2][0]):
        return []
    result = verify_pair(selected, req, align, extended=True)
    return result if all(w["start"] > prior and abs(w["start"]-at) <= .28 for w in result) else []


def close_reads(req, samples, origin, reader, align, trio=None):
    """A different pair of short crops, for negative receipts only.

    A repeat requires a unique two-sided phrase in both independent reads.
    A second speaker saying the target on another stem is always ambiguous.
    """
    at, wanted = float(req["at"]), req["word"]
    windows = []
    for lead, tail in ((2.4, 2.6), (2., 3.2)):
        a = max(0, round((at-lead-origin)*16000))
        b = min(len(samples), round((at+tail-origin)*16000))
        if b-a < 16000 or windows and windows[0][1] == origin+a/16000 and len(windows[0][0]) == b-a:
            return []
        windows.append((samples[a:b], origin+a/16000))

    def decode(y, start):
        return decoded_words(reader.recognize(y, sample_rate=16000), start, speech_only=True)

    def matches(ws):
        return [i for i, w in enumerate(ws) if lexeme(w[0]) == wanted and abs(w[1]-at) <= 1.5]

    cuts = [(y, start, decode(y, start)) for y, start in windows]
    if req.get("prior_end"):
        return remaining_repeat(cuts, req, align)
    if req.get("pronunciation_only"):
        return local_pronunciation(cuts, req, align)
    if req.get("repeat") or any(len(matches(ws)) > 1 for _, _, ws in cuts):
        before, after = req.get("before"), req.get("after")
        if not before or not after or wanted in (before, after):
            return []
        phrases = []
        for y, start, ws in cuts:
            indexes = [i for i in matches(ws) if 0 < i < len(ws)-1
                       and lexeme(ws[i-1][0]) == before and lexeme(ws[i+1][0]) == after]
            if len(indexes) != 1 or abs(ws[indexes[0]][1]-at) > .5:
                return []
            i = indexes[0]
            phrases.append((y, start, ws[i-1:i+2]))
        return verify_pair(phrases, req, align, extended=True) or local_pronunciation(cuts, req, align)

    pair = (verify_pair(cuts, req, align) or verify_pair(cuts, req, align, extended=True)
            or local_pronunciation(cuts, req, align))
    if pair or trio is None:
        return pair

    import numpy as np
    separated = []
    for y, start in windows:
        candidates = []
        for stem in trio(y):
            stem = stem * (.90 / max(.01, float(np.max(np.abs(stem)))))
            ws = decode(stem, start)
            candidates.extend([(stem, start, ws)] * len(matches(ws)))
        if len(candidates) != 1:
            return []
        separated.append(candidates[0])
    pair = verify_pair(separated, req, align, isolated=True)
    for w, (_, _, words) in zip(pair, separated):
        pos = locate(words, wanted, at)
        # A slow prefix can begin just outside the normal 1.5 s horizon.
        # This extension applies only to the verified isolated voice.
        if pos >= 2 and words[pos][1]-words[pos-2][1] <= 2:
            w["context"][0] = lexeme(words[pos-2][0])
        w["separated"] = True
    return pair


def recover_samples(req, samples, origin, reader, align, weights):
    at = float(req["at"])
    windows = []
    for lead, tail in [(3.4, 4.2), (2.4, 3.3), (3.0, 2.6)]:
        a, b = max(0, round((at-lead-origin)*16000)), round((at+tail-origin)*16000)
        if len(samples[a:b]) < 16000:
            return []
        windows.append((samples[a:b], origin+a/16000))
    if windows[0][1] == windows[1][1] and len(windows[0][0]) == len(windows[1][0]):
        return []

    def decode(y, start):
        words = decoded_words(reader.recognize(y, sample_rate=16000), start, speech_only=True)
        return y, start, words

    mixed = [decode(y, start) for y, start in windows[:2]]
    def candidates(cut):
        return [s for text, s, _ in cut[2] if lexeme(text) == req["word"] and abs(s-at) <= 1.5]

    if any(len(candidates(cut)) > 1 for cut in mixed):
        return []
    result = verify_pair(mixed, req, align)
    if result:
        return result
    # Short crops may omit an edge of an utterance. Use a distinct third
    # read only for missing speech, never to outvote contradictory positions.
    present = [cut for cut in mixed if candidates(cut)]
    if len(present) == 1 and not any(
            windows[2][1] == start and len(windows[2][0]) == len(y)
            for y, start in windows[:2]):
        third = decode(*windows[2])
        if len(candidates(third)) > 1:
            return []
        if candidates(third):
            present.append(third)
            result = verify_pair(present, req, align)
            if result:
                return result
    if len(present) == 2:
        result = verify_pair(present, req, align, extended=True)
        if result:
            return result
    if not weights.is_file():
        return []
    # Separation is expensive. Only try it on a failed mixed read. Require
    # exactly one candidate across both voices on each independent crop.
    isolated = []
    for index, (y, start) in enumerate(windows):
        if index == 2 and (not isolated or any(
                start == prev and len(y) == len(audio) for audio, prev in windows[:2])):
            break
        matches = []
        for stem in voices(y, weights):
            cut = decode(stem, start)
            matches.extend([cut] * len(candidates(cut)))
        if len(matches) > 1:
            return []
        if not matches:
            continue
        for other in isolated:
            if not corroborate([other[2], matches[0][2]], req["word"], at,
                               req.get("before"), req.get("after")):
                continue
            return verify_pair([other, matches[0]], req, align, isolated=True)
        isolated.append(matches[0])
    return []


def separated_word(req, samples, origin, reader, align, split):
    """Two people can say the same word in consecutive, overlapping turns.
    Identify the exact three-word phrase on a single stem in each crop.
    Never pick between simultaneous copies or rely on stem ordering.
    """
    at = float(req["at"])
    phrase = [req.get("before"), req["word"], req.get("after")]
    if not all(phrase) or phrase.count(req["word"]) != 1:
        return []
    cuts = []
    for lead, tail in ((3.6, 3.5), (4.9, 4.9)):
        a = max(0, round((at-lead-origin)*16000))
        b = min(len(samples), round((at+tail-origin)*16000))
        start = origin+a/16000
        if b-a < 16000 or (cuts and start == cuts[0][1] and b-a == len(cuts[0][0])):
            return []
        candidates = []
        for stem in split(samples[a:b]):
            words = decoded_words(reader.recognize(stem, sample_rate=16000), start, speech_only=True)
            for i, w in enumerate(words):
                if lexeme(w[0]) != phrase[1] or abs(w[1]-at) > .5:
                    continue
                triad = words[max(0, i-1):i+2]
                if [lexeme(v[0]) for v in triad] != phrase or triad[-1][1]-triad[0][1] > 2:
                    return []
                candidates.append((stem, start, triad))
        if len(candidates) != 1:
            return []
        cuts.append(candidates[0])
    if not corroborate([c[2] for c in cuts], phrase[1], at, phrase[0], phrase[2]):
        return []
    pair = [measure(stem, start, ws, 1, .31, align, True, extended=True, tail=.24)
            for stem, start, ws in cuts]
    if not agree(pair) or any(abs(w["start"]-at) > .5 for w in pair):
        return []
    return pair


def paired_word(req, samples, origin, reader, align):
    """Recheck a single word on two wider, unprompted reads. The other
    words are anchors only and are never included in the returned interval.
    """
    at, wanted = float(req["at"]), req["word"]
    if not (req.get("before") or req.get("after")):
        return []
    cuts = []
    for lead, tail in ((3.1, 3.5), (4.6, 4.1)):
        a = max(0, round((at-lead-origin)*16000))
        b = min(len(samples), round((at+tail-origin)*16000))
        start = origin+a/16000
        if b-a < 16000 or (cuts and start == cuts[0][1] and b-a == len(cuts[0][0])):
            return []
        audio = samples[a:b]
        words = decoded_words(reader.recognize(audio, sample_rate=16000), start, speech_only=True)
        i = locate(words, wanted, at)
        if i is None or abs(words[i][1]-at) > .7:
            return []
        cuts.append((audio, start, words, i))
    if not corroborate([c[2] for c in cuts], wanted, at, req.get("before"), req.get("after")):
        return []
    for radius in (1, 2):
        pair = []
        for (audio, start, words, i), pad in zip(cuts, (.12, .34)):
            lo = max(0, i-radius)
            phrase = words[lo:i+radius+1]
            if len(phrase) < 3:
                break
            token = measure(audio, start, phrase, i-lo, pad, align, True, extended=True)
            if not token:
                break
            pair.append(token)
        if len(pair) == 2 and agree(pair):
            return pair
    return []


def recover(req, align, cached_pcm=None):
    import numpy as np
    path = Path(req["audio_path"]).resolve(strict=True)
    root = Path(os.getenv("DOWNLOADS_DIR", "/downloads")).resolve(strict=True)
    wanted, at = req["word"], float(req["at"])
    if (not path.is_file() or not path.is_relative_to(root) or not math.isfinite(at)
            or at < 0 or not re.fullmatch("[a-z']{2,48}", wanted)):
        return []
    model = Path(os.getenv("ALIGNMENT_MODEL_DIR", "/models/alignment"))/"passage"/"parakeet"
    if not (model/"encoder-model.int8.onnx").is_file():
        return []
    with _lock:
        origin = max(0, at-5)
        pcm = cached_pcm(path, origin, origin+10) if cached_pcm else None
        if not pcm:
            pcm = subprocess.check_output([
                os.getenv("FFMPEG_CMD", "ffmpeg"), "-nostdin", "-v", "error", "-ss", str(origin),
                "-i", str(path), "-vn", "-t", "10", "-ac", "1", "-ar", "16000", "-f", "s16le", "-",
            ], timeout=90)
        samples = np.frombuffer(pcm, "<i2").astype("float32")/32768
        weights = model.parent/"conv_tasnet_base_libri2mix.pt"
        if req.get("boundary_phrase"):
            from boundary_phrase import recover_boundary
            return recover_boundary(req, samples, origin, recognizer(model), align)
        if req.get("edge_word") and req.get("dialogue"):
            from edge_stems import recover_edge_stems
            if not weights.is_file():
                return []
            return recover_edge_stems(req, samples, origin, recognizer(model), align,
                                      lambda y: voices(y, weights))
        if req.get("edge_word"):
            from edge_context import recover_edge
            return recover_edge(req, samples, origin, recognizer(model), align)
        if req.get("paired_word") and req.get("repeat"):
            from anchored_repeat import anchored_repeat
            return anchored_repeat(req, samples, origin, recognizer(model), align)
        if req.get("paired_word"):
            reader = recognizer(model)
            pair = paired_word(req, samples, origin, reader, align)
            if pair or not req.get("dialogue") or not weights.is_file():
                return pair
            return separated_word(req, samples, origin, reader, align, lambda y: voices(y, weights))
        if req.get("close_reads"):
            trio = None
            root = model.parent/"sepformer-wsj03mix"
            if req.get("dialogue") and (root/"masknet.ckpt").is_file():
                from voice_trio import split_three
                import torch
                torch.set_num_threads(max(1, min(8, int(os.getenv("ALIGNMENT_CPU_THREADS", "2")))))
                trio = lambda y: split_three(y, root)
            return close_reads(req, samples, origin, recognizer(model), align, trio)
        return recover_samples(req, samples, origin, recognizer(model), align, weights)
