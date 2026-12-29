"""Local Resemblyzer embeddings for explicitly requested speaker matching."""
from __future__ import annotations

import hashlib
import math
from functools import lru_cache
from itertools import combinations
from pathlib import Path

import numpy as np
import soundfile as sf

from segments import MAX_SPEAKERS, exclusive_segments

MODEL = "resemblyzer"
SAMPLE_RATE = 16000
EMBEDDING_DIM = 256
MIN_SEGMENT_SECONDS = 3.0
MIN_FRAGMENT_SECONDS = 0.5
MIN_SAMPLES = 3
MIN_SPEECH_SECONDS = 12.0
MAX_SAMPLES = 5
MAX_SPEECH_SECONDS = 30.0
MAX_SEGMENT_SECONDS = 6.0
MIN_REFERENCE_SPEECH_SECONDS = 30.0
MAX_REFERENCE_SAMPLES = 8
RESERVE_SAMPLES = 3
EDGE_TRIM_SECONDS = 0.15
CENTROID_COSINE_FLOOR = 0.78
TARGET_RMS = 0.05
LONG_TRACK_SAMPLES = 12
HOUR_TRACK_SAMPLES = 36
SPEAKER_LABELS = frozenset(f"speaker_{index}" for index in range(MAX_SPEAKERS))


class VoiceEmbeddingError(ValueError):
    """Raised when the WAV, turns, or model output is invalid."""


def _fingerprint() -> str:
    import resemblyzer
    from importlib.metadata import version

    package_version = version("Resemblyzer")
    if package_version != "0.1.4":
        raise RuntimeError("Resemblyzer 0.1.4 is required")
    package_dir = Path(resemblyzer.__file__).resolve().parent
    checkpoint = package_dir / "pretrained.pt"
    if not checkpoint.is_file():
        raise RuntimeError("Resemblyzer bundled checkpoint is missing")
    digest = hashlib.sha256()
    digest.update(b"resemblyzer=0.1.4\nrecipe=voice-match-v3-rms05\n")
    digest.update(package_version.encode("ascii"))
    digest.update(b"\n")
    for source_path in sorted([*package_dir.glob("*.py"), checkpoint]):
        digest.update(source_path.name.encode("utf-8") + b"\0")
        with source_path.open("rb") as source:
            for block in iter(lambda: source.read(1024 * 1024), b""):
                digest.update(block)
    return "resemblyzer-0.1.4:" + digest.hexdigest()


@lru_cache(maxsize=1)
def model_fingerprint() -> str:
    """Return a fingerprint of the installed recipe and bundled checkpoint."""
    return _fingerprint()


@lru_cache(maxsize=2)
def _load_encoder(device: str):
    from resemblyzer import VoiceEncoder

    return VoiceEncoder(device=device, verbose=False)


def _clean_intervals(turns: list[dict], duration: float) -> dict[str, list[tuple[float, float]]]:
    validated = []
    pooled = set()
    for turn in turns:
        try:
            start, end, speaker = float(turn["start"]), float(turn["end"]), turn["speaker"]
        except (KeyError, TypeError, ValueError) as exc:
            raise VoiceEmbeddingError("invalid diarization turn") from exc
        if not isinstance(speaker, str) or not speaker or not math.isfinite(start) or not math.isfinite(end):
            raise VoiceEmbeddingError("invalid diarization turn")
        if speaker not in SPEAKER_LABELS:
            raise VoiceEmbeddingError(f"speaker is outside speaker_0..speaker_{MAX_SPEAKERS - 1}")
        if start < 0 or end <= start or end > duration + 0.05:
            raise VoiceEmbeddingError("diarization turn is outside audio bounds")
        validated.append({"start": start, "end": end, "speaker": speaker})
        if turn.get("pooled"):
            pooled.add(speaker)
    by_speaker: dict[str, list[tuple[float, float]]] = {}
    for start, end, speaker in exclusive_segments(validated, end=duration):
        # Pooled tracks still mask every other speaker during crosstalk.
        if speaker in pooled:
            continue
        left, right = start + EDGE_TRIM_SECONDS, end - EDGE_TRIM_SECONDS
        while right - left >= MIN_FRAGMENT_SECONDS:
            chunk_end = min(right, left + MAX_SEGMENT_SECONDS)
            by_speaker.setdefault(speaker, []).append((left, chunk_end))
            left = chunk_end
    return by_speaker


def _sample_groups(segments):
    """Prefer intact utterances, then assemble disjoint clean fragments."""
    spare = []
    for start, end in segments:
        if end - start >= MIN_SEGMENT_SECONDS:
            yield [(start, end)]
        else:
            spare.append((start, end))
    group = []
    seconds = 0.0
    for start, end in spare:
        if seconds + end - start > MAX_SEGMENT_SECONDS:
            yield group
            group, seconds = [], 0.0
        group.append((start, end))
        seconds += end - start
    if seconds >= MIN_SEGMENT_SECONDS:
        yield group


def _trim_silence(samples: np.ndarray, preprocessor=None) -> np.ndarray:
    """Remove non-speech frames with the package's WebRTC VAD recipe."""
    if samples.size == 0 or not np.isfinite(samples).all():
        return np.empty(0, dtype=np.float32)
    if preprocessor is None:
        from resemblyzer.audio import trim_long_silences

        preprocessor = trim_long_silences
    cleaned = np.asarray(preprocessor(samples), dtype=np.float32).reshape(-1)
    if cleaned.size == 0 or not np.isfinite(cleaned).all():
        return np.empty(0, dtype=np.float32)
    return cleaned


def _distributed_groups(segments, count):
    """Try speech across the recording before filling in earlier gaps."""
    groups = list(_sample_groups(segments))
    if len(groups) <= count:
        yield from groups
        return
    selected = np.linspace(0, len(groups) - 1, count, dtype=int).tolist()
    for index in selected:
        yield groups[index]
    # Spread the reserve across the gaps too. A burst of crosstalk near
    # the start should not decide every replacement sample.
    selected = set(selected)
    remaining = [index for index in range(len(groups)) if index not in selected]
    for pos in np.linspace(0, len(remaining)-1, min(RESERVE_SAMPLES, len(remaining)), dtype=int):
        selected.add(remaining[pos])
        yield groups[remaining[pos]]
    for index, group in enumerate(groups):
        if index not in selected:
            yield group


def _consistent_samples(embeddings, seconds, limit, min_seconds):
    """Return a stable majority of mutually compatible observed samples."""
    n = len(embeddings)
    if n < MIN_SAMPLES or sum(seconds) < min_seconds:
        return []
    matrix = np.stack(embeddings)
    similarity = matrix @ matrix.T
    compatible = similarity >= CENTROID_COSINE_FLOOR
    np.fill_diagonal(compatible, False)
    # At most 11 observations. A single mixed sample can be close to two
    # different speakers even when their separate samples disagree. Require
    # each sample to agree with a majority of its peers, not counting
    # itself, and only keep the common core of tied groups.
    majority = max(MIN_SAMPLES, n // 2 + 1)
    for size in range(n, majority - 1, -1):
        core = None
        for group in combinations(range(n), size):
            if all(sum(bool(compatible[a, b]) for b in group) > (size - 1) / 2 for a in group):
                core = set(group) if core is None else core.intersection(group)
                if len(core) < majority:
                    return []
        if core is None:
            continue
        # Short interruptions must not outvote longer clean speech.
        if sum(seconds[i] for i in core) <= sum(seconds) / 2:
            return []
        keep = sorted(core, key=lambda i: (-seconds[i], i))[:limit]
        return sorted(keep) if sum(seconds[i] for i in keep) >= min_seconds else []
    return []


def _long_consensus(embeddings, seconds):
    """Require a majority by count and time without an exponential subset search."""
    if len(embeddings) < MIN_SAMPLES:
        return []
    matrix = np.stack(embeddings)
    indices = np.arange(len(matrix))
    durations = np.asarray(seconds)
    while len(indices) >= MIN_SAMPLES and 2 * len(indices) > len(matrix):
        speech = durations[indices].sum()
        if speech < MIN_SPEECH_SECONDS or 2 * speech <= durations.sum():
            return []
        # Compare each sample to the other retained samples, excluding itself.
        subset = matrix[indices]
        peers = subset.sum(axis=0) - subset
        norms = np.linalg.norm(peers, axis=1)
        keep = (norms > 1e-8) & ((peers * subset).sum(axis=1) >= CENTROID_COSINE_FLOOR * norms)
        if keep.all():
            return indices.tolist()
        indices = indices[keep]
    return []


def build_voice_embeddings(audio_path: str, device: str, turns: list[dict], encoder_factory=None, speech_preprocessor=None, *, reference=False) -> dict:
    """Build conservative normalized speaker centroids from the current video turns."""
    if device not in ("cpu", "cuda"):
        raise VoiceEmbeddingError("device must be cpu or cuda")
    path = Path(audio_path)
    try:
        info = sf.info(str(path))
    except Exception as exc:
        raise VoiceEmbeddingError("audio_path is not a readable WAV") from exc
    if info.samplerate != SAMPLE_RATE or info.channels != 1 or info.frames <= 0:
        raise VoiceEmbeddingError("audio must be nonempty 16 kHz mono WAV")
    duration = info.frames / info.samplerate
    intervals = _clean_intervals(turns, duration)
    if encoder_factory is None:
        try:
            encoder = _load_encoder(device)
        except Exception as exc:
            raise RuntimeError("voice model could not be loaded") from exc
    else:
        try:
            encoder = encoder_factory(device=device, verbose=False)
        except Exception as exc:
            raise RuntimeError("voice model could not be loaded") from exc
    min_seconds = MIN_REFERENCE_SPEECH_SECONDS if reference else MIN_SPEECH_SECONDS
    max_samples = MAX_REFERENCE_SAMPLES if reference else MAX_SAMPLES
    output = []
    with sf.SoundFile(str(path)) as audio:
        for speaker, segments in intervals.items():
            embeddings, seconds = [], []
            solo_seconds = sum(b - a for a, b in segments)
            long_track = not reference and solo_seconds >= 60
            limit = LONG_TRACK_SAMPLES if long_track else max_samples
            if long_track and solo_seconds >= 3600:
                # Hours of accumulated speech can span hundreds of changes
                # between hosts and clips. Sample across the full duration.
                limit = HOUR_TRACK_SAMPLES
            for group in _distributed_groups(segments, limit):
                if len(embeddings) >= (limit if long_track else limit + RESERVE_SAMPLES):
                    break
                if not long_track and len(embeddings) == limit and _consistent_samples(embeddings, seconds, limit, min_seconds):
                    break
                samples = _read_sample(audio, group, MAX_SEGMENT_SECONDS)
                clean = _trim_silence(samples, speech_preprocessor)
                speech_seconds = clean.size / SAMPLE_RATE
                if speech_seconds < MIN_SEGMENT_SECONDS:
                    continue
                rms = float(np.sqrt(np.mean(clean * clean)))
                if not math.isfinite(rms) or rms < 1e-4:
                    continue
                # The model consumes linear mel power. Unit RMS exaggerates
                # channel and background features shared by different voices.
                clean = clean * (TARGET_RMS / rms)
                vector = np.asarray(encoder.embed_utterance(clean), dtype=np.float64).reshape(-1)
                norm = float(np.linalg.norm(vector))
                if vector.size != EMBEDDING_DIM or not np.isfinite(vector).all() or not math.isfinite(norm) or norm < 1e-8:
                    raise VoiceEmbeddingError("voice encoder returned an invalid embedding")
                embeddings.append(vector / norm)
                seconds.append(speech_seconds)
            keep = _long_consensus(embeddings, seconds) if long_track else _consistent_samples(embeddings, seconds, max_samples, min_seconds)
            if not keep:
                continue
            matrix, seconds = np.stack([embeddings[i] for i in keep]), [seconds[i] for i in keep]
            centroid = matrix.mean(axis=0)
            centroid /= np.linalg.norm(centroid)
            item = {"speaker": speaker, "vector": centroid.tolist(), "sample_count": len(seconds), "speech_seconds": round(sum(seconds), 3)}
            if long_track and min(sum(seconds[::2]), sum(seconds[1::2])) >= MIN_SPEECH_SECONDS and len(seconds) >= 6:
                # Disjoint interleaved samples, never two views of the same audio.
                halves = [matrix[i::2].mean(axis=0) for i in (0, 1)]
                if all(np.linalg.norm(h) > 1e-8 for h in halves):
                    item["checks"] = [(h / np.linalg.norm(h)).tolist() for h in halves]
            output.append(item)
    return {"embeddings": output, "fingerprint": model_fingerprint()}


def _read_sample(audio, group, available):
    remaining = int(available * SAMPLE_RATE)
    pieces = []
    for start, end in group:
        first = int(start * SAMPLE_RATE)
        count = min(int(end * SAMPLE_RATE) - first, remaining)
        if count <= 0:
            break
        try:
            audio.seek(first)
            piece = audio.read(count, dtype="float32")
        except (OSError, RuntimeError, ValueError) as exc:
            raise VoiceEmbeddingError("could not read requested audio interval") from exc
        if piece.size != count or not np.isfinite(piece).all():
            raise VoiceEmbeddingError("audio interval is invalid")
        pieces.append(piece)
        remaining -= count
    return np.concatenate(pieces) if pieces else np.empty(0, dtype=np.float32)
