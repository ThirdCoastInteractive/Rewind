"""Offline Nemotron 3 Diarization. Float16 on CUDA, float32 on CPU. Never bfloat16.

A long file is read and forwarded one offline chunk at a time. Loading an
eight-hour WAV and running one forward pass gets the sidecar SIGKILL'd, which
the Go client reports as EOF.
"""
import math
import logging
import wave
from functools import lru_cache

import numpy as np

from models import MODELS, ROOT, installed
from segments import MAX_SPEAKERS, compact_speakers, normalize_segments, segments_from_probs, stitch_window, window_speaker_map
from voice_stitch import embed_speakers, link_window, update_centroids

# The checkpoint's own offline profile: (340 + 40) * 80 ms = 30.4 s.
OFFLINE_CHUNK = 340
OFFLINE_RIGHT_CONTEXT = 40
OFFLINE_FIFO = 40
OFFLINE_CACHE_UPDATE = 300
# (340 + 40) * 80 ms. The forward never sees more than one of these.
WINDOW_SECONDS = (OFFLINE_CHUNK + OFFLINE_RIGHT_CONTEXT) * 0.08
# The profile's right context. Speaker ids are matched across this overlap.
OVERLAP_SECONDS = OFFLINE_RIGHT_CONTEXT * 0.08
# One offline chunk is 30.4s. The cap is the WAV the client posts, not one forward.
# 24h of 16 kHz mono pcm_s16le is about 2.8 GB. Past that, refuse.
MAX_AUDIO_SECONDS = 24 * 3600
# Bound GPU memory and cancellation latency independently of recording length.
CUDA_BATCH_WINDOWS = 8


class DiarizeError(Exception):
    pass


def _check_wav(handle):
    if handle.getnchannels() != 1 or handle.getframerate() != 16000 or handle.getsampwidth() != 2:
        raise DiarizeError("audio must be 16 kHz mono pcm_s16le")


def wav_duration(path):
    with wave.open(path, "rb") as handle:
        _check_wav(handle)
        return handle.getnframes() / float(handle.getframerate())


def window_bounds(nframes, rate, window_seconds=WINDOW_SECONDS, overlap_seconds=OVERLAP_SECONDS):
    """Frame spans that cover the file. Each step keeps the overlap."""
    if rate <= 0 or nframes < 0:
        raise DiarizeError("audio has no sample rate")
    window = int(round(window_seconds * rate))
    overlap = int(round(overlap_seconds * rate))
    if window < 1:
        raise DiarizeError("diarize window is empty")
    if overlap >= window:
        overlap = 0
    spans = []
    start = 0
    while start < nframes:
        count = min(window, nframes - start)
        spans.append((start, count))
        if start + count >= nframes:
            break
        start += window - overlap
    return spans


def read_wav_span(path, start_frame, count):
    with wave.open(path, "rb") as handle:
        _check_wav(handle)
        handle.setpos(start_frame)
        frames = handle.readframes(count)
    if not frames:
        return np.zeros(0, dtype=np.float32)
    return np.frombuffer(frames, dtype=np.int16).astype(np.float32) / 32768.0


def selected_window_bounds(nframes, rate, excluded=None):
    """Keep source frame positions, including unknown audio; never concatenate time."""
    if excluded is None:
        return window_bounds(nframes, rate)
    if not isinstance(excluded, list):
        raise DiarizeError("excluded_regions must be an array")
    spans = []
    for item in excluded:
        try:
            start, end = float(item["start_ts"]), float(item["end_ts"])
        except (KeyError, TypeError, ValueError):
            raise DiarizeError("invalid excluded region")
        if not math.isfinite(start) or not math.isfinite(end) or start < 0 or end <= start:
            raise DiarizeError("invalid excluded region")
        spans.append((min(nframes, int(start * rate)), min(nframes, int(end * rate))))
    spans.sort()
    kept = []
    cursor = 0
    for start, end in spans:
        if start > cursor:
            kept.extend((cursor + offset, count) for offset, count in window_bounds(start - cursor, rate))
        cursor = max(cursor, end)
    if cursor < nframes:
        kept.extend((cursor + offset, count) for offset, count in window_bounds(nframes - cursor, rate))
    return kept


@lru_cache(maxsize=1)
def _load_model(model_name, device, fingerprint):
    """One verified recipe and device at a time, shared across live requests."""
    import torch
    from transformers import AutoModelForAudioFrameClassification, AutoProcessor

    if device == "cuda" and not torch.cuda.is_available():
        raise DiarizeError("cuda requested but this process has no CUDA device")
    directory = str(ROOT / model_name)
    processor = AutoProcessor.from_pretrained(directory, local_files_only=True)
    model = AutoModelForAudioFrameClassification.from_pretrained(directory, local_files_only=True)
    model = model.to(device=device, dtype=torch.float16 if device == "cuda" else torch.float32)
    model.eval()
    _require_offline(model)
    return processor, model


def unload_model():
    if _load_model.cache_info().currsize:
        import torch
        _load_model.cache_clear()
        if torch.cuda.is_available():
            torch.cuda.empty_cache()


def diarize_path(path, model_name, device, max_speakers=20, excluded_regions=None, cancelled=None):
    if model_name not in MODELS:
        raise DiarizeError("unsupported model")
    device = "cuda" if device == "cuda" else "cpu"
    try:
        max_speakers = int(max_speakers)
    except (TypeError, ValueError):
        max_speakers = 20
    if max_speakers < 1:
        max_speakers = 1
    if max_speakers > 20:
        max_speakers = 20
    # installed() verifies the pinned digest on first use and when the
    # manifest or file stamps change. Live windows reuse that verification.
    manifest = installed(model_name)
    with wave.open(path, "rb") as handle:
        _check_wav(handle)
        rate = handle.getframerate()
        nframes = handle.getnframes()
    if nframes == 0:
        return [], manifest["fingerprint"]
    duration = nframes / float(rate)
    if duration > MAX_AUDIO_SECONDS:
        raise DiarizeError(f"audio longer than {MAX_AUDIO_SECONDS:.0f}s")
    if cancelled is not None and cancelled.is_set():
        raise DiarizeError("analysis cancelled")
    import torch
    # The CPU stitching encoder is small. Avoid competing with the caption
    # worker by using every host thread for every short utterance.
    if device == "cuda" and torch.get_num_threads() > 2:
        torch.set_num_threads(2)
    processor, model = _load_model(model_name, device, manifest["fingerprint"])
    timeline = SpeakerTimeline()
    previous_end = 0
    windows = selected_window_bounds(nframes, rate, excluded_regions)
    batch = CUDA_BATCH_WINDOWS if device == "cuda" else 1
    for index in range(0, len(windows), batch):
        if cancelled is not None and cancelled.is_set():
            raise DiarizeError("analysis cancelled")
        spans = windows[index:index + batch]
        samples = [read_wav_span(path, start, count) for start, count in spans]
        if any(audio.size != count for (_, count), audio in zip(spans, samples)):
            raise DiarizeError("audio ended before the selected window")
        results = _forward_batch(processor, model, samples)
        for (start, count), audio, local in zip(spans, samples, results, strict=True):
            if cancelled is not None and cancelled.is_set():
                raise DiarizeError("analysis cancelled")
            overlap_seconds = min(OVERLAP_SECONDS, max(0.0, (previous_end - start) / float(rate)))
            previous_end = start + count
            timeline.add(local, audio, rate, start / float(rate), overlap_seconds)
    if device == "cuda":
        torch.cuda.empty_cache()
    if cancelled is not None and cancelled.is_set():
        raise DiarizeError("analysis cancelled")
    return timeline.finish(max_speakers), manifest["fingerprint"]


class SpeakerTimeline:
    """Track temporary identities independently of the output label budget."""

    def __init__(self):
        self.turns = []
        self.windows = []
        self.previous = []
        self.centroids = {}
        self.counts = {}
        self.cursor = 0

    def add(self, local, audio, rate, start, overlap):
        # Only the preceding window can cover this boundary. Avoid scanning
        # the entire episode for every 27.2 seconds of new audio.
        previous = self.previous if overlap else []
        merged = _stitch_voice_window(
            previous, local, audio, rate, start, self.cursor + MAX_SPEAKERS,
            self.centroids, self.counts, overlap, first_unused=self.cursor,
        )
        self.previous = merged[len(previous):]
        self.turns.extend(self.previous)
        self.windows.append({t["speaker"] for t in self.previous})
        self.cursor += len({t["speaker"] for t in local})
        # Retain well-supported voices and recent candidates with bounded
        # CPU and memory, even if every window contains a different guest.
        budget = 4 * MAX_SPEAKERS
        if len(self.centroids) > budget:
            stale = sorted(self.centroids, key=lambda s: self.counts[s])
            for speaker in stale[:-budget]:
                del self.centroids[speaker]
                del self.counts[speaker]

    def finish(self, max_speakers):
        return compact_speakers(self.turns, self.windows, max_speakers)


def _stitch_voice_window(global_turns, local_turns, audio, rate, window_start, max_speakers, centroids, counts, overlap_seconds=OVERLAP_SECONDS, first_unused=0):
    """Overlap-stitch one window. Voice labels are applied only when embed works."""
    stitch_local = local_turns
    pinned = None
    mapping = None
    packed = None
    try:
        local_centroids = embed_speakers(audio, rate, local_turns)
        stitch_local, pinned, origin, voice_map, overlap_map = link_window(
            global_turns,
            local_turns,
            centroids,
            local_centroids,
            window_start,
            overlap_seconds,
        )
        packed = (local_centroids, origin, voice_map, overlap_map)
    except Exception:
        logging.getLogger(__name__).warning(
            "Voice continuity failed at %.3fs; using overlap-only speaker mapping",
            window_start, exc_info=True,
        )
        stitch_local = local_turns
        pinned = None
        mapping = None
        packed = None
    mapping = window_speaker_map(
        global_turns, stitch_local, window_start, overlap_seconds,
        max_speakers, pinned, first_unused,
    )
    merged = stitch_window(
        global_turns,
        stitch_local,
        window_start,
        overlap_seconds,
        max_speakers,
        pinned,
        mapping=mapping,
    )
    if packed is not None and mapping is not None:
        local_centroids, origin, voice_map, overlap_map = packed
        try:
            update_centroids(
                centroids,
                counts,
                local_centroids,
                origin,
                mapping,
                voice_map,
                overlap_map,
                {turn["speaker"] for turn in merged},
            )
        except Exception:
            logging.getLogger(__name__).warning(
                "Voice centroid update failed at %.3fs", window_start, exc_info=True,
            )
    return merged


def _forward(processor, model, audio):
    return _forward_batch(processor, model, [audio])[0]


def _forward_batch(processor, model, samples):
    # torch is imported in diarize_path, which does not make it global.
    import torch

    inputs = processor(samples, sampling_rate=16000)
    inputs = inputs.to(model.device, dtype=model.dtype)
    with torch.inference_mode():
        # Each row is an independent offline window. No shared speaker cache.
        logits = model(**inputs).logits
    mask = inputs.get("attention_mask") if hasattr(inputs, "get") else None
    if hasattr(processor, "extract_speaker_dict"):
        # The processor walks speakers using many nonzero()/tolist() calls.
        # Synchronize once for the batch instead of once per speaker/edge.
        raw = processor.extract_speaker_dict(logits.cpu(), mask.cpu() if mask is not None else None)
        return [normalize_segments(item) for item in raw]
    probs = logits.detach().float().sigmoid().cpu()
    if mask is not None:
        probs *= mask.cpu()[..., None]
    return [segments_from_probs(row.tolist()) for row in probs]


def _require_offline(model):
    config = model.config
    got = (
        int(config.chunk_length),
        int(config.chunk_right_context),
        int(config.fifo_length),
        int(config.speaker_cache_update_period),
    )
    want = (OFFLINE_CHUNK, OFFLINE_RIGHT_CONTEXT, OFFLINE_FIFO, OFFLINE_CACHE_UPDATE)
    if got != want:
        raise DiarizeError(f"checkpoint offline profile {got} is not {want}")
