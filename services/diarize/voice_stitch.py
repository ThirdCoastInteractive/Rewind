"""Link diarize windows by voice when the overlap did not.

Centroids are plain lists of floats. assign_by_cosine does not load a model.
embed_speakers embeds one window of PCM, never the whole file.
"""

import logging
import math

from segments import exclusive_segments

# A pair below this cosine is a different voice. Equal to it still matches.
COSINE_THRESHOLD = 0.84
_MIN_SPEECH_SECONDS = 1.5
_MAX_SPEECH_SECONDS = 6.0
_EDGE_TRIM_SECONDS = 0.15
_MIN_FRAGMENT_SECONDS = 0.5
_ENCODER_RATE = 16000
_ENCODER = None


class VoiceStitchUnavailable(Exception):
    """Resemblyzer is not importable or its encoder failed to load."""


def assign_by_cosine(global_centroids, local_centroids, threshold=0.84):
    """Map each local speaker to one global speaker, greedy by cosine.

    The highest pair wins. A pair below the threshold is not a match.
    One global id is used at most once.
    """
    pairs = []
    for local, local_vec in (local_centroids or {}).items():
        for glob, global_vec in (global_centroids or {}).items():
            score = _cosine(local_vec, global_vec)
            if score < threshold:
                continue
            pairs.append((score, str(local), str(glob), local, glob))
    pairs.sort(key=lambda item: (-item[0], item[1], item[2]))
    mapping = {}
    used_local = set()
    used_global = set()
    for _score, _local_key, _global_key, local, glob in pairs:
        if local in used_local or glob in used_global:
            continue
        mapping[local] = glob
        used_local.add(local)
        used_global.add(glob)
    return mapping


def embed_speakers(audio, sample_rate, turns):
    """Return {speaker: centroid} for one window. Raise if Resemblyzer is missing.

    Speakers with less than 1.5s of speech in this window are skipped.
    Each speaker is capped at 6 seconds. audio is float32 PCM for this window.
    """
    encoder = _voice_encoder()
    import numpy as np

    samples = np.asarray(audio, dtype=np.float32).reshape(-1)
    try:
        rate = int(sample_rate)
    except (TypeError, ValueError) as exc:
        raise VoiceStitchUnavailable("invalid sample rate") from exc
    if rate <= 0 or samples.size == 0:
        return {}
    by_speaker = {}
    for start, end, speaker in exclusive_segments(turns or [], end=samples.size / rate):
        start += _EDGE_TRIM_SECONDS
        end -= _EDGE_TRIM_SECONDS
        if end - start >= _MIN_FRAGMENT_SECONDS:
            by_speaker.setdefault(speaker, []).append((start, end))
    centroids = {}
    for speaker, intervals in by_speaker.items():
        if _duration(intervals) < _MIN_SPEECH_SECONDS:
            continue
        chunk = _take(samples, rate, intervals, _MAX_SPEECH_SECONDS)
        if chunk is None:
            continue
        if rate != _ENCODER_RATE:
            chunk = _resample(chunk, rate)
            if chunk is None:
                continue
        vector = _embed(encoder, chunk)
        if vector is not None:
            centroids[speaker] = vector
    return centroids


def relabel_unmatched(turns, voice_map):
    """Move voice-matched speakers onto the global id without merging clusters.

    Returns (turns, pinned, origin). pinned is a local label on the returned
    turns -> global id for stitch_window. origin maps the input speaker to the
    label on the returned turns. A global id that another local speaker is
    still using is pinned instead of rewritten, so the two clusters stay apart.
    """
    turns = list(turns or [])
    present = {turn["speaker"] for turn in turns}
    accepted = {}
    for local, glob in (voice_map or {}).items():
        if local in present and glob:
            accepted[local] = glob
    pinned = {}
    while True:
        rejected = []
        for local, glob in accepted.items():
            occupant_moves = glob in accepted and accepted[glob] != glob
            if glob in present and glob != local and not occupant_moves:
                rejected.append(local)
        if not rejected:
            break
        for local in rejected:
            pinned[local] = accepted.pop(local)
    if accepted:
        temps = {local: f"__voice_{index}" for index, local in enumerate(sorted(accepted, key=str))}
        phase = []
        for turn in turns:
            speaker = temps.get(turn["speaker"], turn["speaker"])
            phase.append({**turn, "speaker": speaker})
        back = {temp: accepted[local] for local, temp in temps.items()}
        turns = []
        for turn in phase:
            speaker = back.get(turn["speaker"], turn["speaker"])
            turns.append({**turn, "speaker": speaker})
        for glob in accepted.values():
            pinned.setdefault(glob, glob)
    origin = {speaker: accepted.get(speaker, speaker) for speaker in present}
    return turns, pinned or None, origin


def link_window(global_turns, local_turns, global_centroids, local_centroids, window_start, overlap, threshold=0.84):
    """Relabel locals the overlap missed when their voice matches a global centroid."""
    from segments import overlap_matches

    overlap_map = overlap_matches(global_turns, local_turns, window_start, overlap)
    used = set(overlap_map.values())
    free_globals = {speaker: vec for speaker, vec in (global_centroids or {}).items() if speaker not in used}
    free_locals = {speaker: vec for speaker, vec in (local_centroids or {}).items() if speaker not in overlap_map}
    voice_map = assign_by_cosine(free_globals, free_locals, threshold)
    relabeled, pinned, origin = relabel_unmatched(local_turns, voice_map)
    return relabeled, pinned, origin, voice_map, overlap_map


def update_centroids(centroids, counts, local_centroids, origin, mapping, voice_map, overlap_map, output_speakers):
    """Running mean for a voice that was matched, or the first centroid of a new id.

    A speaker folded in only because the id cap was hit does not move the mean.
    """
    output_speakers = output_speakers or set()
    for local in sorted(local_centroids or {}, key=str):
        vec = local_centroids[local]
        if not vec:
            continue
        final = (mapping or {}).get((origin or {}).get(local, local))
        if not final:
            continue
        linked = (overlap_map or {}).get(local) == final or (voice_map or {}).get(local) == final
        known = final in centroids
        if not linked and (known or final not in output_speakers):
            continue
        prev = centroids.get(final)
        n = counts.get(final, 0)
        if linked and prev:
            # Timing agreement can be wrong around overlap and laughter. It must
            # not drag a known voice toward a different speaker for later windows.
            if n <= 0 or _cosine(prev, vec) < COSINE_THRESHOLD:
                continue
            centroids[final] = [(prev[i] * n + float(vec[i])) / (n + 1) for i in range(len(prev))]
            counts[final] = n + 1
            continue
        centroids[final] = [float(value) for value in vec]
        counts[final] = 1


def _cosine(left, right):
    if not left or not right or len(left) != len(right):
        return 0.0
    dot = norm_l = norm_r = 0.0
    for raw_left, raw_right in zip(left, right):
        a = float(raw_left)
        b = float(raw_right)
        if not math.isfinite(a) or not math.isfinite(b):
            return 0.0
        dot += a * b
        norm_l += a * a
        norm_r += b * b
    if norm_l <= 0.0 or norm_r <= 0.0:
        return 0.0
    score = dot / (math.sqrt(norm_l) * math.sqrt(norm_r))
    if not math.isfinite(score):
        return 0.0
    return score


def _voice_encoder():
    global _ENCODER
    try:
        from resemblyzer import VoiceEncoder
    except Exception as exc:
        raise VoiceStitchUnavailable("resemblyzer is unavailable") from exc
    if _ENCODER is None:
        try:
            # CPU: the diarizer already owns the CUDA device for the window forward.
            _ENCODER = VoiceEncoder(device="cpu", verbose=False)
        except Exception as exc:
            raise VoiceStitchUnavailable("resemblyzer is unavailable") from exc
    return _ENCODER


def _duration(intervals):
    return sum(end - start for start, end in intervals)


def _take(samples, rate, intervals, max_seconds):
    import numpy as np

    parts = []
    remaining = max_seconds
    limit = int(samples.size)
    for start, end in intervals:
        if remaining <= 1e-6:
            break
        span = min(end - start, remaining)
        if span <= 0:
            continue
        first = int(round(start * rate))
        last = int(round((start + span) * rate))
        if first < 0:
            first = 0
        if last > limit:
            last = limit
        if last <= first:
            continue
        piece = samples[first:last]
        if not np.isfinite(piece).all():
            return None
        parts.append(np.ascontiguousarray(piece, dtype=np.float32))
        remaining -= (last - first) / float(rate)
    if not parts:
        return None
    return np.concatenate(parts)


def _resample(chunk, source_rate):
    import numpy as np

    try:
        import librosa
    except Exception as exc:
        raise VoiceStitchUnavailable("resemblyzer is unavailable") from exc
    try:
        resampled = librosa.resample(chunk, orig_sr=source_rate, target_sr=_ENCODER_RATE)
    except Exception as exc:
        raise VoiceStitchUnavailable("resemblyzer is unavailable") from exc
    return np.ascontiguousarray(resampled, dtype=np.float32)


def _embed(encoder, chunk):
    import numpy as np

    if chunk.size == 0:
        return None
    rms = float(np.sqrt(np.mean(chunk * chunk)))
    if not math.isfinite(rms) or rms < 1e-5:
        return None
    try:
        from resemblyzer import normalize_volume
        from resemblyzer.hparams import audio_norm_target_dBFS

        prepared = normalize_volume(chunk, audio_norm_target_dBFS, increase_only=True)
        vector = encoder.embed_utterance(np.ascontiguousarray(prepared, dtype=np.float32))
        vector = np.asarray(vector, dtype=np.float64).reshape(-1)
    except Exception:
        logging.getLogger(__name__).warning("Voice embedding failed", exc_info=True)
        return None
    if vector.size == 0 or not np.isfinite(vector).all():
        return None
    norm = float(np.linalg.norm(vector))
    if not math.isfinite(norm) or norm < 1e-8:
        return None
    return [float(value) for value in vector]
