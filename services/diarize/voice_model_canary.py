"""Load and exercise the pinned CPU voice model using synthetic audio only."""
import json
import tempfile
from pathlib import Path

import numpy as np
import soundfile as sf

from voice_embeddings import EMBEDDING_DIM, SAMPLE_RATE, _load_encoder, model_fingerprint


def main():
    seconds = 4
    time = np.arange(SAMPLE_RATE * seconds, dtype=np.float32) / SAMPLE_RATE
    envelope = 0.5 + 0.5 * np.sin(2 * np.pi * 2.2 * time)
    samples = (0.08 * envelope * (np.sin(2 * np.pi * 180 * time) + 0.4 * np.sin(2 * np.pi * 370 * time))).astype(np.float32)
    with tempfile.TemporaryDirectory(prefix="rewind-voice-canary-") as directory:
        path = Path(directory) / "synthetic.wav"
        sf.write(path, samples, SAMPLE_RATE)
        audio, rate = sf.read(path, dtype="float32")
    if rate != SAMPLE_RATE or not np.isfinite(audio).all():
        raise RuntimeError("synthetic WAV verification failed")
    vector = np.asarray(_load_encoder("cpu").embed_utterance(audio), dtype=np.float64).reshape(-1)
    norm = float(np.linalg.norm(vector))
    if vector.size != EMBEDDING_DIM or not np.isfinite(vector).all() or abs(norm - 1.0) > 0.02:
        raise RuntimeError("CPU voice model returned an invalid embedding")
    print(json.dumps({"model": "resemblyzer", "fingerprint": model_fingerprint(), "dimensions": vector.size, "synthetic_seconds": seconds, "cpu_inference": "ok"}))


if __name__ == "__main__":
    main()
