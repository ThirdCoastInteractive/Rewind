"""Verify a unique word in overlapping English speech on two independent source cuts."""
import contextlib
import json
import math
import os
from pathlib import Path
import re
import subprocess
import sys
import tempfile

from app import align_payload


def lexeme(text):
    return re.sub(r"^[^\w]+|[^\w]+$", "", text).casefold()


def decoded_words(result, origin, *, speech_only=False):
    words = []
    for token, stamp in zip(result.tokens, result.timestamps):
        if not words or token.startswith(" "):
            words.append([token.strip(), origin + stamp, origin + stamp])
        else:
            words[-1][0] += token
            # Punctuation can be emitted well into the pause after speech.
            if not speech_only or any(c.isalnum() for c in token):
                words[-1][2] = origin + stamp
    return words


def measure_cut(source, origin, limit, start, end, wanted, pad, separator, recognizer, tmp):
    import numpy as np
    import torch
    from scipy.io import wavfile
    from scipy.signal import resample_poly

    pcm = subprocess.check_output([
        os.getenv("FFMPEG_CMD", "ffmpeg"), "-nostdin", "-loglevel", "error",
        "-ss", str(origin), "-i", source, "-t", str(limit-origin), "-vn",
        "-ac", "1", "-ar", "8000", "-f", "s16le", "pipe:1",
    ], timeout=90)
    samples = np.frombuffer(pcm, "<i2").astype("float32") / 32768
    if not samples.size:
        return None
    with torch.inference_mode():
        voices = separator(torch.from_numpy(samples)[None, None, :])[0].numpy()
    matches = []
    for voice in voices:
        y = resample_poly(voice, 2, 1).astype("float32")
        y *= .90 / max(.01, float(np.max(np.abs(y))))
        words = decoded_words(recognizer.recognize(y, sample_rate=16000), origin)
        for i, (surface, anchor, _) in enumerate(words):
            if lexeme(surface) == wanted and start <= anchor < end:
                matches.append((y, words[i:i+9], anchor))
    if len(matches) != 1:
        return None
    y, phrase, anchor = matches[0]
    if len(phrase) < 3:
        return None
    # Start near the unprompted onset. Including the entire preceding silence
    # in a forced alignment can stretch the first word back across that silence.
    left = max(origin, anchor-pad)
    right = min(origin + len(y)/16000, phrase[-1][2]+.30, anchor+4)
    if right <= left:
        return None
    clip = y[round((left-origin)*16000):round((right-origin)*16000)]
    wavfile.write(tmp, 16000, (clip*32767).astype("<i2"))
    aligned = align_payload(dict(audio_path=str(tmp), language="en", start=left, end=right,
                                 text=" ".join(w[0] for w in phrase)))
    words = aligned.get("words", [])
    if aligned["state"] != "valid" or len(words) < 3:
        return None
    word = words[0]
    a, b, score = word["start"], word["end"], word.get("score", 0)
    if not (lexeme(word["text"]) == wanted and score >= .45 and start <= a < b <= end
            and b-a <= 1 and abs(a-anchor) <= .32 and b <= words[1]["start"]):
        return None
    return dict(start=a, end=b, score=score, following=[lexeme(w[0]) for w in phrase[1:3]])


def verify(req):
    start, end = req["start"], req["end"]
    if not (0 <= start < end and end-start <= 20):
        return []
    model_dir = Path(os.getenv("ALIGNMENT_MODEL_DIR", "/models/alignment"))
    weights = model_dir / "passage/conv_tasnet_base_libri2mix.pt"
    parakeet = model_dir / "passage/parakeet"
    if not weights.is_file() or not (parakeet / "encoder-model.int8.onnx").is_file():
        return []
    import torch
    import torchaudio
    import onnx_asr
    import onnxruntime

    threads = max(1, min(8, int(os.getenv("ALIGNMENT_CPU_THREADS", "2"))))
    torch.set_num_threads(threads)
    separator = torchaudio.models.conv_tasnet_base(num_sources=2).eval()
    separator.load_state_dict(torch.load(weights, map_location="cpu", weights_only=True))
    opts = onnxruntime.SessionOptions()
    opts.intra_op_num_threads, opts.inter_op_num_threads = threads, 1
    recognizer = onnx_asr.load_model("nemo-parakeet-tdt-0.6b-v3", path=parakeet,
                                    quantization="int8", providers=["CPUExecutionProvider"],
                                    sess_options=opts).with_timestamps()
    with tempfile.TemporaryDirectory(prefix="rewind-voice-") as tmp:
        spans = []
        for before, after, pad in [(2, 3, .20), (0, 2, .10)]:
            span = measure_cut(req["source"], max(0, math.floor(start)-before),
                               math.ceil(end)+after, start, end, req["word"], pad,
                               separator, recognizer, Path(tmp)/"voice.wav")
            if span is None:
                return []
            spans.append(span)
        return spans


if __name__ == "__main__":
    with contextlib.redirect_stdout(sys.stderr):
        spans = verify(json.load(sys.stdin))
    print(json.dumps(spans, allow_nan=False))
