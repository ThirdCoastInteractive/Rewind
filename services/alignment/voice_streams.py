"""Bounded local multi-speaker decoding for the diarization service.

The dedicated alignment interpreter has torchaudio and Parakeet. Audio travels
only over the subprocess pipes. Neither audio nor decoded text goes to logs.
"""
import json
import os
from pathlib import Path
import sys

import numpy as np


def main():
    from recover import separator, recognizer
    from passage import decoded_words
    import torch
    from scipy.signal import resample_poly
    root = Path(os.getenv("ALIGNMENT_MODEL_DIR", "/models/alignment")) / "passage"
    weights = root / "conv_tasnet_base_libri2mix.pt"
    speech = root / "parakeet"
    if "--export" in sys.argv:
        # Serialize the trusted local checkpoint directly to the GPU worker.
        import io
        buffer = io.BytesIO()
        torch.jit.save(torch.jit.script(separator(weights)), buffer)
        sys.stdout.buffer.write(buffer.getvalue())
        return
    model = None
    audio = []
    for line in sys.stdin.buffer:
        if line.startswith(b"triple "):
            from voice_trio import split_three
            count = int(line.split()[1])
            if not 16000 <= count <= 12*16000:
                raise ValueError("invalid three-speaker interval")
            x = np.frombuffer(sys.stdin.buffer.read(count * 4), dtype="<f4")
            if x.size != count or not np.isfinite(x).all():
                raise ValueError("invalid three-speaker input")
            torch.set_num_threads(2)
            stems = split_three(x, root / "sepformer-wsj03mix")
            sys.stdout.buffer.write(stems.tobytes())
            sys.stdout.buffer.flush()
            continue
        if line.startswith(b"decode "):
            count = int(line.split()[1])
            if not 1 <= count <= 12*16000:
                raise ValueError("invalid separated length")
            channels = int(line.split()[2]) if len(line.split()) == 3 else 2
            if channels not in (2, 3):
                raise ValueError("invalid stream count")
            samples = np.frombuffer(sys.stdin.buffer.read(4*channels*count), dtype="<f4").reshape(channels, count)
            if not np.isfinite(samples).all():
                raise ValueError("nonfinite separated audio")
            audio = [y * (.85 / max(.01, float(np.max(np.abs(y))))) for y in samples]
            line = b"words\n"
        if line == b"words\n":
            reader = recognizer(speech)
            reads = reader.recognize(list(audio), sample_rate=16000)
            result = [decoded_words(read, 0, speech_only=True) for read in reads]
            sys.stdout.buffer.write(json.dumps(result).encode("utf8") + b"\n")
        else:
            count = int(line)
            if not 16000 <= count <= 16000 * 12:
                raise ValueError("invalid speech interval")
            x = np.frombuffer(sys.stdin.buffer.read(count * 4), dtype="<f4")
            if x.size != count or not np.isfinite(x).all():
                raise ValueError("invalid speech input")
            if model is None:
                model = separator(weights)
            with torch.inference_mode():
                stems = model(torch.from_numpy(resample_poly(x, 1, 2))[None, None, :])[0].numpy()
            audio = []
            for stem in stems:
                y = resample_poly(stem, 2, 1)[:count].astype("<f4")
                sys.stdout.buffer.write(y.tobytes())
                audio.append(y * (.85 / max(.01, float(np.max(np.abs(y))))))
        sys.stdout.buffer.flush()


if __name__ == "__main__":
    main()
