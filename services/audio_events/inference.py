"""CPU YAMNet inference using a model installed through the management endpoint."""
import csv
import threading

import numpy as np
from scipy.io import wavfile

from models import MODEL_DIR, ModelUnavailable, installed
from segments import FRAME_HOP, intervals

SAMPLE_RATE = 16000
CHUNK_SECONDS = 600
MAX_SECONDS = 24 * 60 * 60
TARGET_LABELS = {"Laughter": "laughter", "Applause": "applause", "Speech": "speech", "Music": "music"}
_model = None
_model_fingerprint = None
_load_lock = threading.Lock()


class InferenceError(Exception):
    pass


def load_model(force=False):
    """Load the verified local YAMNet SavedModel into the CPU runtime."""
    global _model, _model_fingerprint
    manifest = installed(verify=force or _model is None)
    if _model is not None and _model_fingerprint == manifest["fingerprint"]:
        return _model, manifest["fingerprint"]
    with _load_lock:
        if _model is not None and _model_fingerprint == manifest["fingerprint"]:
            return _model, manifest["fingerprint"]
        import tensorflow as tf
        tf.config.set_visible_devices([], "GPU")
        _model = tf.saved_model.load(str(MODEL_DIR))
        _model_fingerprint = manifest["fingerprint"]
        return _model, _model_fingerprint


def unload_model():
    """Release the SavedModel from memory."""
    global _model, _model_fingerprint
    with _load_lock:
        _model = None
        _model_fingerprint = None


def _target_indices(model):
    import tensorflow as tf

    path = model.class_map_path().numpy().decode("utf-8")
    indices = {}
    with tf.io.gfile.GFile(path) as source:
        for row in csv.DictReader(source):
            if row["display_name"] in TARGET_LABELS:
                indices[TARGET_LABELS[row["display_name"]]] = int(row["index"])
    if set(indices) != set(TARGET_LABELS.values()):
        raise InferenceError("YAMNet model is missing a required AudioSet class")
    return indices


def analyze_wav(path, cancelled=None, excluded=None):
    """Run chunked inference and return absolute event times and source coverage."""
    if cancelled is not None and cancelled.is_set():
        raise InferenceError("analysis cancelled")
    model, fingerprint = load_model()
    try:
        sample_rate, audio = wavfile.read(path, mmap=True)
    except (OSError, ValueError) as exc:
        raise InferenceError(f"unable to read audio WAV: {exc}") from exc
    if sample_rate != SAMPLE_RATE or audio.ndim != 1 or audio.dtype != np.int16:
        raise InferenceError("audio must be mono signed 16-bit PCM at 16000 Hz")
    sample_count = len(audio)
    duration = sample_count / SAMPLE_RATE
    if duration <= 0 or duration > MAX_SECONDS:
        raise InferenceError("audio duration must be between 0 and 24 hours")
    labels = _target_indices(model)
    return _run_chunks(audio, sample_rate, model, labels, duration, fingerprint, cancelled, excluded)


def _excluded_spans(excluded):
    spans = []
    if not excluded:
        return spans
    for item in excluded:
        if not isinstance(item, dict):
            continue
        try:
            start = float(item.get("start_ts"))
            end = float(item.get("end_ts"))
        except (TypeError, ValueError):
            continue
        if end > start:
            spans.append((start, end))
    spans.sort()
    return spans


def _center_inside(center, spans):
    for start, end in spans:
        if start <= center < end:
            return True
        if start > center:
            return False
    return False


def _core_excluded(core_start, core_end, spans):
    """True when the half-open core sits entirely inside excluded spans."""
    if core_end <= core_start:
        return True
    cursor = core_start
    for start, end in spans:
        if end <= cursor:
            continue
        if start > cursor + 1e-6:
            return False
        if end > cursor:
            cursor = end
        if cursor >= core_end - 1e-6:
            return True
    return cursor >= core_end - 1e-6


def _run_chunks(audio, sample_rate, model, labels, duration, fingerprint="test-model", cancelled=None, excluded=None):
    """Run bounded overlapping chunks; exposed for deterministic seam tests."""
    sample_count = len(audio)
    chunk_samples = CHUNK_SECONDS * SAMPLE_RATE
    context_samples = int(2 * FRAME_HOP * SAMPLE_RATE)
    spans = _excluded_spans(excluded)
    centers = []
    scores = {kind: [] for kind in labels}
    for core_start in range(0, sample_count, chunk_samples):
        if cancelled is not None and cancelled.is_set():
            raise InferenceError("analysis cancelled")
        core_end = min(sample_count, core_start + chunk_samples)
        core_start_s = core_start / sample_rate
        core_end_s = core_end / sample_rate
        if _core_excluded(core_start_s, core_end_s, spans):
            continue
        input_start = max(0, core_start - context_samples)
        input_end = min(sample_count, core_end + context_samples)
        chunk = np.asarray(audio[input_start:input_end], dtype=np.float32) / 32768.0
        frame_scores, _, _ = model(chunk)
        if cancelled is not None and cancelled.is_set():
            raise InferenceError("analysis cancelled")
        values = frame_scores.numpy()
        for index, row in enumerate(values):
            center = input_start / SAMPLE_RATE + (index + 1) * FRAME_HOP
            # Each global frame is owned by exactly one core; context frames
            # make the model's overlapping 0.96 s patches safe at chunk seams.
            if center < core_start / sample_rate or center >= core_end / sample_rate:
                continue
            if _center_inside(center, spans):
                continue
            centers.append(center)
            for kind, label_index in labels.items():
                scores[kind].append(float(row[label_index]))
    if cancelled is not None and cancelled.is_set():
        raise InferenceError("analysis cancelled")
    events = []
    for kind in labels:
        events.extend(intervals(kind, scores[kind], centers, duration))
    events.sort(key=lambda event: (event["start_ts"], event["kind"], event["end_ts"]))
    return {"events": events, "model_digest": fingerprint, "coverage": {"start_ts": 0.0, "end_ts": duration}}
