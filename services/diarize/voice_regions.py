"""Time-local speaker evidence. No audio or provisional identities become references."""
from collections import Counter, defaultdict
from bisect import bisect_left
from contextlib import ExitStack, contextmanager
import logging
from pathlib import Path
import threading
import time
from uuid import UUID
from overlap_decoder import decoder

import numpy as np
import voice_embeddings as ve

# CPU budget per recording. Sample the whole timeline before filling gaps.
MAX_SOLO = 4096
log = logging.getLogger("uvicorn.error")

# The HTTP endpoint has a single worker in each queue. Only one may run
# inference or change the process-wide BLAS limits at any point.
_region_slot = threading.Lock()
_priority_waiting = threading.Event()


@contextmanager
def _region_turn(priority, cancelled, source):
    from threadpoolctl import threadpool_limits

    def check_cancelled():
        if cancelled.is_set():
            log.info("Voice regions cancelled video_id=%s priority=%s", source, priority)
            raise RuntimeError("voice regions cancelled")

    with ExitStack() as slot:
        def acquire():
            while True:
                check_cancelled()
                if not priority and _priority_waiting.is_set():
                    cancelled.wait(.2)
                elif _region_slot.acquire(timeout=.2):
                    slot.callback(_region_slot.release)
                    slot.enter_context(threadpool_limits(limits=1, user_api="blas"))
                    return

        def checkpoint():
            check_cancelled()
            if not priority and _priority_waiting.is_set():
                # Keep this recording's in-memory evidence, file position and
                # idle decoder alive. Do not restart an hours-long archive.
                log.info("Voice regions paused video_id=%s", source)
                slot.close()
                acquire()
                log.info("Voice regions resumed video_id=%s", source)

        check_cancelled()
        if priority:
            _priority_waiting.set()
        try:
            acquire()
            yield checkpoint
        finally:
            if priority:
                _priority_waiting.clear()


def _progress(source, stage, done, total, started):
    log.info("Voice regions progress video_id=%s stage=%s done=%d total=%d elapsed_s=%.1f",
             source, stage, done, total, time.monotonic() - started)


def pairs(turns, stats=None, triples=None):
    events = defaultdict(Counter)
    pooled = {t["speaker"] for t in turns if t.get("pooled")}
    for t in turns:
        events[float(t["start"])][t["speaker"]] += 1
        events[float(t["end"])][t["speaker"]] -= 1
    active = Counter()
    start = 0
    for end, changes in sorted(events.items()):
        if len(active)>1 and stats is not None:
            stats["detected"] += 1
            if len(active)>2:
                stats["multi_party"] += 1
            elif pooled.intersection(active):
                stats["pooled"] += 1
        if len(active) == 3 and triples is not None and not pooled.intersection(active):
            while end > start:
                stop = min(end, start + 8)
                triples.append((start, stop, tuple(sorted(active))))
                start = stop
        if len(active) == 2 and not pooled.intersection(active):
            while end > start:
                stop = min(end, start + 8)
                yield start, stop, tuple(sorted(active))
                start = stop
        active += changes
        start = end


def examples(segments):
    choices = [(a, b, key) for key, spans in segments.items() for a, b in spans if b-a >= 2.3]
    if len(choices) > MAX_SOLO:
        choices = [choices[i] for i in np.linspace(0, len(choices)-1, MAX_SOLO, dtype=int)]
    return sorted(choices)


def encode(encoder, samples):
    """Batch the exact partial windows used by VoiceEncoder.embed_utterance."""
    import torch
    from resemblyzer.audio import wav_to_mel_spectrogram
    windows, ranges = [], []
    for x in samples:
        rms = float(np.sqrt(np.mean(x*x))) if x.size else 0
        if rms < .0001 or len(x) < 32000:
            ranges.append(None)
            continue
        cuts, slices = encoder.compute_partial_slices(len(x), 1.3, .75)
        pcm = np.pad(x * (.05/rms), (0, max(0, cuts[-1].stop-len(x))))
        mel = wav_to_mel_spectrogram(pcm)
        ranges.append(slice(len(windows), len(windows)+len(slices)))
        windows.extend(mel[s] for s in slices)
    if not windows:
        return [None]*len(samples)
    with torch.inference_mode():
        vectors = encoder(torch.from_numpy(np.stack(windows)).to(encoder.device)).cpu().numpy()
    out = []
    for r in ranges:
        if r is None:
            out.append(None)
        else:
            v = vectors[r].mean(axis=0)
            out.append(v/max(float(np.linalg.norm(v)), 1e-9))
    return out


class Gallery:
    def __init__(self, refs):
        if not isinstance(refs, list) or not 2 <= len(refs) <= 1024:
            raise ValueError("invalid reference count")
        self.keys = [x["profile"] for x in refs]
        vectors = np.asarray([x["vector"] for x in refs], dtype=np.float32)
        if (vectors.shape != (len(refs), 256) or not np.isfinite(vectors).all()
                or not all(isinstance(k, str) and 0 < len(k) <= 36 for k in self.keys)):
            raise ValueError("invalid voice reference")
        self.matrix = vectors / np.maximum(1e-8, np.linalg.norm(vectors, axis=1, keepdims=True))

    def best(self, vector, floor=.85, margin=.08):
        if vector is None:
            return
        by_profile = {}
        for key, score in zip(self.keys, self.matrix @ vector):
            by_profile[key] = max(float(score), by_profile.get(key, -1))
        if len(by_profile) < 2:
            return
        (winner, score), (_, second) = sorted(by_profile.items(), key=lambda x: -x[1])[:2]
        if score >= floor and score-second >= margin:
            return dict(profile=winner, score=min(score, 1.), margin=score-second)


class TrackEvidence:
    """Find independent votes close to the overlap, even on a mixed track."""
    def __init__(self, found):
        self.tracks = defaultdict(list)
        for r in found:
            self.tracks[r["labels"][0]].append((r["start"],r))

    def anchor(self, k, at):
        votes = self.tracks.get(k, [])
        left = bisect_left(votes, (at-120,))
        near = [r for t,r in votes[left:bisect_left(votes,(at+120,))]]
        # Sparse sections can borrow a wider neighborhood, but votes
        # directly beside the passage must not be contradicted.
        close = near
        if len(near)<4:
            left = bisect_left(votes,(at-360,))
            near = [r for t,r in votes[left:bisect_left(votes,(at+360,))]]
        if len(near)<4:
            if len(votes)<12:
                return
            near = [r for _,r in votes]
            minimum = .9
        else:
            minimum = .8
        p,n = Counter(r["profile"] for r in near).most_common(1)[0]
        if n>=minimum*len(near) and (len(close)>=3 or all(r["profile"]==p for r in close)):
            v = [r for r in near if r["profile"]==p]
            return dict(profile=p,score=min(r["score"] for r in v),
                        margin=min(r["margin"] for r in v),inferred=True)


class SoloEdges:
    """Orient stems using the same speakers' uninterrupted solo speech at the join."""
    def __init__(self, turns, duration):
        self.spans = list(ve.exclusive_segments(turns, end=duration))

    def order(self, stems, origin, a, b, labels):
        # Never use the overlap itself, or silence between the two speakers,
        # as evidence for which stem carries which track.
        first = max(0, bisect_left(self.spans, (a - 1.,)) - 1)
        stop = bisect_left(self.spans, (b + .26,))
        votes = []
        for left, right, label in self.spans[first:stop]:
            if label not in labels or right < a - .26 or (left < b and right > a):
                continue
            left = max(left, origin, a - .9)
            right = min(right, origin + stems.shape[1] / 16000, b + .9)
            if right - left < .15:
                continue
            start = round((left + .04 - origin) * 16000)
            end = round((right - .04 - origin) * 16000)
            segment = stems[:, start:end]
            power = np.mean(segment * segment, axis=1)
            if not np.isfinite(power).all() or max(power) < .005 ** 2:
                continue
            db = 10 * np.log10((power[0] + 1e-10) / (power[1] + 1e-10))
            votes.append(db if label == labels[0] else -db)
        if not votes:
            return None
        best = max(votes, key=abs)
        sign = 1 if best > 0 else -1
        if abs(best) < 12 or any(sign * v < -4 for v in votes):
            return None
        return (0, 1) if sign == 1 else (1, 0)


def stream_words(stream, origin, start, end):
    # The last timestamp is the last spoken subtoken, never punctuation.
    # Keep a crossing word only if a real subtoken landed in the interval.
    for word, t, last in stream:
        if not word or not any(c.isalnum() for c in word):
            continue
        at = origin + t
        if start <= at < end:
            yield dict(text=word, at=at)
        elif start - .38 <= at < start <= origin + last < end:
            yield dict(text=word, at=origin + last)


def trio_order(stems, origin, turns, labels, start, end):
    """Choose among six permutations using nearby known activity, never loudness rank."""
    from itertools import permutations
    frame = 640
    samples = stems.shape[1] // frame
    times = origin + (np.arange(samples) + .5) * (frame / 16000)
    active = np.zeros((3, samples), dtype=bool)
    exclude = (times >= start - .04) & (times <= end + .04)
    for t in turns:
        if t["end"] < origin or t["start"] > end + 1.35:
            continue
        mask = (times >= t["start"]) & (times < t["end"])
        if t["speaker"] in labels:
            active[labels.index(t["speaker"])] |= mask
        else:
            exclude |= mask
    power = np.mean(stems[:, :samples * frame].reshape(3, samples, frame) ** 2, axis=2)
    valid = ~exclude & (power.max(axis=0) >= .005**2)
    votes = []
    for i in range(3):
        for j in range(i + 1, 3):
            which = valid & (active[i] != active[j])
            if which.sum() < 4:
                return None
            votes.append((i, j, which))
    def score(order):
        values = []
        for i, j, use in votes:
            p, q = order.index(i), order.index(j)
            db = 10 * np.log10((power[p, use] + 1e-10) / (power[q, use] + 1e-10))
            values.append(float(np.median(np.where(active[i, use], db, -db))))
        return min(values), sum(values)
    ranked = sorted(((score(p), p) for p in permutations(range(3))), reverse=True)
    (floor, total), winner = ranked[0]
    if floor >= 6 and total - ranked[1][0][1] >= 10:
        return winner


def three_speakers(child, audio, turns, spans, leaders, stats, checkpoint=lambda: None, source="unknown"):
    started = time.monotonic()
    for i, (a, b, labels) in enumerate(spans):
        checkpoint()
        if i % 12 == 0:
            _progress(source, "triples", i, len(spans), started)
        origin = max(0., a - 1.35)
        x = ve._read_sample(audio, [(origin, min(b + 1.35, len(audio) / 16000))], 11)
        stems = child.triple(np.pad(x, (0, max(0, 38400-len(x)))))
        stats["triple_examined"] += 1
        active = stems[:, round((a-origin)*16000):round((b-origin)*16000)]
        if not active.size:
            stats["triple_empty"] += 1
            continue
        rms = np.sqrt(np.mean(active * active, axis=1))
        reads = child.words(stems)
        if len(reads) != 3:
            raise ValueError("incomplete three-speaker response")
        streams = [list(stream_words(read, origin, a, b)) if power >= .0005 else []
                   for read, power in zip(reads, rms)]
        # Bleed between stems must not turn one line into multiple speakers.
        for i, stream in enumerate(streams):
            for j in range(i):
                def tokens(items):
                    return ["".join(c for c in w["text"] if c.isalnum()).casefold() for w in items]
                if stream and tokens(stream) == tokens(streams[j]) and abs(stream[0]["at"] - streams[j][0]["at"]) < .16:
                    streams[i if rms[i] < rms[j] else j] = []
        n = sum(bool(s) for s in streams)
        stats[("triple_empty", "triple_single", "triple_double", "triple_decoded")[n]] += 1
        if not n:
            continue
        support = [leaders.anchor(k, a) for k in labels]
        order = None
        if all(support) and len({r["profile"] for r in support}) == 3:
            order = trio_order(stems, origin, turns, labels, a, b)
        stats["triple_named" if order else "triple_anonymous"] += 1
        for i, words in enumerate(streams):
            who = support[order[i]] if order else dict(anonymous=True, profile="stream_" + str(i+1))
            yield dict(who, start=a, end=b, labels=labels, partial=n < 3, words=words)
    _progress(source, "triples", len(spans), len(spans), started)


def read_pair(child, stems, origin, a, b, labels, matches, stats):
    words = child.words(stems)
    if len(words) != 2:
        raise ValueError("incomplete separation response")
    streams = [list(stream_words(stream, origin, a, b)) for stream in words]
    if all(streams):
        stats["decoded"] += 1
    elif any(streams):
        # Store the readable side as supplementary text. Source word
        # reassignment still requires independent reads from both streams.
        stats["single_read"] += 1
    else:
        stats["activity_only"] += 1
        stats["no_words"] += 1
    partial = bool(streams[0]) != bool(streams[1])
    for match, tokens in zip(matches, streams):
        row = dict(match, start=a, end=b, labels=labels)
        if tokens:
            row["words"] = tokens
        if partial:
            row["partial"] = True
        yield row


def retry_missing_stream(child, audio, edges, leaders, labels, a, b, rows, stats):
    """A different context can restore a clipped token or change the stem order."""
    empty = not any(row.get("words") for row in rows)
    if edges is None or (not empty and not rows[0].get("partial")):
        return rows
    index = {row["profile"]: row for row in rows}
    anchors = [leaders.anchor(label, a) for label in labels]
    if not all(anchors) or {r["profile"] for r in anchors} != set(index):
        return rows
    pad = max(.8, (2.4 - (b - a)) / 2)
    origin = max(0., a - pad)
    x = ve._read_sample(audio, [(origin, min(b + pad, len(audio) / 16000))], 11)
    if len(x) < 16000:
        return rows
    stats["retry_attempts"] += 1
    stems = child.split([np.pad(x, (0, max(0, 38400 - len(x))))])[0]
    order = edges.order(stems, origin, a, b, labels)
    if order is None:
        return rows
    active = stems[:, round((a-origin)*16000):round((b-origin)*16000)]
    if not active.size or min(np.sqrt(np.mean(active * active, axis=1))) < .0005:
        return rows
    aligned = [anchors[k] for k in order]
    alt = list(read_pair(child, stems, origin, a, b, labels, aligned, Counter()))
    if empty:
        # Without a first-pass word to cross-check, require two distinct
        # readings and independent solo-based orientation on the new window.
        if not all(row.get("words") for row in alt):
            return rows
        lexical = [set("".join(c for c in w["text"] if c.isalnum()).casefold()
                       for w in r["words"]) for r in alt]
        if lexical[0] & lexical[1]:
            return rows
        stats["activity_only"] -= 1
        stats["no_words"] -= 1
        stats["decoded"] += 1
        stats["retry_empty_decoded"] += 1
        return alt
    if not all(row.get("words") for row in alt):
        return rows

    def tokens(row):
        return [("".join(c for c in w["text"] if c.isalnum()).casefold(), w["at"])
                for w in row["words"]]

    known, missing = sorted(alt, key=lambda r: not index[r["profile"]].get("words"))
    original = tokens(index[known["profile"]])
    # Require agreement on the named stream. Reject obvious duplicated
    # playback or a swapped stream rather than copying the same line twice.
    def agrees(row):
        other = tokens(row)
        return any(w == v and abs(t - u) <= .16
                   for w, t in original for v, u in other)
    if not agrees(known) or agrees(missing):
        return rows
    index[missing["profile"]]["words"] = missing["words"]
    for row in rows:
        del row["partial"]
    stats["single_read"] -= 1
    stats["decoded"] += 1
    stats["retry_decoded"] += 1
    return rows


def separate(child, encoder, gallery, audio, spans, frequent, leaders, stats, edges=None,
             checkpoint=lambda: None, source="unknown"):
    started = time.monotonic()
    # A constant-duration batch avoids wasting GPU time on padding. Iterate
    # through the entire list, including short interjections and the final tail.
    for i in range(0, len(spans), 12):
        checkpoint()
        if i % 48 == 0:
            _progress(source, "pairs", i, len(spans), started)
        batch = spans[i:i+12]
        inputs, bounds = [], []
        for a,b,labels in batch:
            pad = 1.35 if edges is not None else max(.8, (2.4-(b-a))/2)
            origin = max(0., a-pad)
            x = ve._read_sample(audio, [(origin, min(b+pad, len(audio)/16000))], 11)
            inputs.append(np.pad(x,(0,max(0,38400-len(x)))))
            bounds.append((origin,round((a-origin)*16000),round((b-origin)*16000)))
        stems = child.split(inputs)
        probes = []
        for ys,(_,left,right) in zip(stems,bounds):
            for y in ys:
                probes.append(y[left:right] if right-left>=32000 else y)
        voices = encode(encoder, probes)
        for j,(a,b,labels) in enumerate(batch):
            checkpoint()
            stats["examined"] += 1
            origin,left,right = bounds[j]
            ys = stems[j]
            if right<=left or min(np.sqrt(np.mean(y[left:right]**2)) for y in ys)<.0005:
                stats["weak_audio"] += 1
                continue
            matches = [gallery.best(v,.80,.02) for v in voices[2*j:2*j+2]]
            support = [leaders.anchor(k,a) for k in labels]
            supported = all(support) and len({w["profile"] for w in support})==2
            proposed = {w["profile"] for w in support} if supported else set()
            # Only transfer names to decoded streams if BOTH independent raw
            # winners agree with the local pair and prefer opposite stems.
            if supported and any(not m or m["margin"]<.06 for m in matches):
                vs = voices[2*j:2*j+2]
                soft = [gallery.best(v,.75,.012) for v in vs]
                if all(soft) and {m["profile"] for m in soft}==proposed:
                    if max(m["margin"] for m in soft)>=.055 and max(m["score"] for m in soft)>=.82:
                        matches = [next(dict(x,corroborated=True) for x in support if x["profile"]==m["profile"]) for m in soft]
            def decode(ordered):
                rows = list(read_pair(child, ys, origin, a, b, labels, ordered, stats))
                yield from retry_missing_stream(child, audio, edges, leaders, labels, a, b, rows, stats)

            def activity(reason):
                stats[reason]+=1
                # Local solo consensus establishes activity, never who said
                # each word. Conflicting high-confidence speech vetoes it.
                if supported and not any(m and m["score"]>=.85 and m["margin"]>=.08 and
                                         m["profile"] not in proposed for m in matches):
                    order = edges.order(ys, origin, a, b, labels) if edges is not None else None
                    if order is not None:
                        ordered = [support[k] for k in order]
                        conflict = any(m and m["score"] >= .85 and m["margin"] >= .08
                                       and m["profile"] != who["profile"]
                                       for m, who in zip(matches, ordered))
                        if not conflict:
                            stats["solo_edge"] += 1
                            yield from decode(ordered)
                            return
                        stats["edge_conflict"] += 1
                    stats["activity_only"] += 1
                    # The two names are credible, but stem order is unknown.
                    # Keep recovered text separate from both named tracks.
                    reads = child.words(ys)
                    if len(reads) != 2:
                        raise ValueError("incomplete unidentified stream response")
                    loose = [list(stream_words(s, origin, a, b)) for s in reads]
                    if any(loose):
                        stats["unordered_read"] += 1
                    for i, who in enumerate(support):
                        row = dict(**who, start=a, end=b, labels=labels)
                        if i == 0 and any(loose):
                            row["unassigned"] = loose
                        yield row
            # Stem distortion can reduce absolute similarity. Compare both
            # possible permutations only for independently anchored pairs.
            if supported and not all(matches) and b-a>=.32:
                vs = voices[2*j:2*j+2]
                if all(v is not None for v in vs):
                    scores = np.stack(vs) @ gallery.matrix.T
                    pair = np.stack([scores[:,[k==p["profile"] for k in gallery.keys]].max(axis=1)
                                     for p in support],axis=1)
                    best = pair.argmax(axis=1)
                    if (best[0]!=best[1] and pair.max(axis=1).min()>=.70 and
                        (scores.max(axis=1)-pair.max(axis=1)).max()<=.025 and
                        np.abs(pair[:,0]-pair[:,1]).min()>=.025 and
                        np.abs(pair[:,0]-pair[:,1]).sum()>=.10):
                        matches=[dict(support[k],corroborated=True) for k in best]
            if not all(matches):
                yield from activity("ambiguous_voice")
                continue
            names = {m["profile"] for m in matches}
            if len(names)<2 or not names.issubset(frequent):
                yield from activity("unconfirmed_pair")
                continue
            # Context is necessary to identify short voices. It must agree
            # with repeated solo evidence from both of the active tracks.
            agrees = names == proposed
            if ((b-a<2 and not agrees) or
                    (min(m["margin"] for m in matches)<.06 and
                     (not agrees or max(m["margin"] for m in matches)<.08))):
                yield from activity("track_conflict")
                continue
            yield from decode(matches)
    _progress(source, "pairs", len(spans), len(spans), started)


def resolve(path, turns, references, *, priority=False, cancelled=None):
    try:
        source = str(UUID(Path(path).parent.name))
    except ValueError:
        source = "unknown"
    log.info("Voice regions queued video_id=%s priority=%s", source, priority)
    with _region_turn(priority, cancelled or threading.Event(), source) as checkpoint:
        return _resolve(path, turns, references, checkpoint, source)


def _resolve(path, turns, references, checkpoint, source):
    import torch
    torch.set_num_threads(2)
    stats = Counter()
    gallery = Gallery(references)
    device = "cuda" if torch.cuda.is_available() and torch.cuda.mem_get_info()[0]>3*1024**3 else "cpu"
    log.info("Voice regions started video_id=%s encoder=%s", source, device)
    encoder = ve._load_encoder(device)
    found, counts = [], Counter()
    tracks = defaultdict(Counter)
    anchors = defaultdict(list)
    with ve.sf.SoundFile(path) as audio:
        if audio.channels != 1 or audio.samplerate != 16000:
            raise ValueError("expected mono 16kHz audio")
        choices = examples(ve._clean_intervals(turns, len(audio)/16000))
        started = time.monotonic()
        for i in range(0, len(choices), 24):
            checkpoint()
            if i % 480 == 0:
                _progress(source, "solo", i, len(choices), started)
            batch = choices[i:i+24]
            samples = [ve._trim_silence(ve._read_sample(audio, [(a,b)], 6)) for a,b,_ in batch]
            for (a,b,key), v in zip(batch, encode(encoder, samples)):
                match = gallery.best(v)
                if match:
                    counts[match["profile"]] += 1
                    anchors[match["profile"]].append(v)
                    tracks[key][match["profile"]] += 1
                    found.append(dict(**match, start=a, end=b, labels=[key]))
        _progress(source, "solo", len(choices), len(choices), started)
        frequent = {p for p,n in counts.items() if n >= 4}
        regions = [r for r in found if r["profile"] in frequent and
                   tracks[r["labels"][0]][r["profile"]] >= 3]
        triples = []
        spans = sorted(pairs(turns,stats,triples),key=lambda x:x[1]-x[0],reverse=True)
        stats["eligible"]=len(spans)
        stats["triple_eligible"] = len(triples)
        status = "insufficient_evidence"
        if spans or triples:
            checkpoint()
            with decoder() as child:
                status = "ready" if child else "unavailable"
                if child:
                    log.info("Voice overlap video_id=%s pairs=%d triples=%d separator=%s recognizer=cpu",
                             source, len(spans), len(triples), "cuda" if child.model is not None else "cpu")
                    # Temporary, per-episode acoustic adaptation. These centroids
                    # never enter enrollment or take part in scoring solo speech.
                    local = [dict(profile=k, vector=np.mean(vs, axis=0))
                             for k, vs in anchors.items() if k in frequent]
                    adapted = Gallery(references + local) if len(references)+len(local) <= 1024 else gallery
                    leaders = TrackEvidence(regions)
                    edges = SoloEdges(turns, len(audio) / 16000)
                    if triples:
                        import os
                        root = Path(os.getenv("ALIGNMENT_MODEL_DIR", "/models/alignment")) / "passage/sepformer-wsj03mix"
                        if all((root / (name + ".ckpt")).is_file() for name in ("masknet", "encoder", "decoder")):
                            regions.extend(three_speakers(child, audio, turns, triples, leaders, stats,
                                                         checkpoint, source))
                        else:
                            stats["triple_unavailable"] = len(triples)
                    regions.extend(separate(child, encoder, adapted, audio, spans, frequent, leaders, stats,
                                            edges, checkpoint, source))
    log.info("Voice regions finished video_id=%s elapsed_s=%.1f counts=%s",
             source, time.monotonic() - started, dict(stats))
    return dict(fingerprint=ve.model_fingerprint(), regions=regions, separation=status, counts=dict(stats))
