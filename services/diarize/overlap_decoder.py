"""Batched separation on the installed CUDA runtime, with CPU fallback."""
from contextlib import contextmanager
import io
import json
import logging
import os
from pathlib import Path
import subprocess
import threading

import numpy as np


@contextmanager
def watchdog(child):
    # Bound one IPC exchange, never the cumulative duration of a recording.
    timer = threading.Timer(180, child.kill)
    timer.start()
    try:
        yield
    finally:
        timer.cancel()


class Decoder:
    def __init__(self, child, model):
        self.child, self.model = child, model

    def split(self, samples):
        if self.model is not None:
            try:
                return self.gpu(samples)
            except RuntimeError:
                logging.exception("GPU separation failed, retrying batch locally on CPU")
                self.model = None
        result = []
        p = self.child
        for x in samples:
            with watchdog(p):
                p.stdin.write(str(len(x)).encode()+b"\n"+x.astype("<f4").tobytes())
                p.stdin.flush()
                data = p.stdout.read(8*len(x))
                if len(data) != 8*len(x):
                    raise RuntimeError("speech separator stopped early")
                result.append(np.frombuffer(data, dtype="<f4").reshape(2, -1))
        return result

    def gpu(self, samples):
        import torch
        from scipy.signal import resample_poly
        # Similar-length clips share a batch. Keep both outputs at exactly
        # the original sample count so token onsets remain in source time.
        size = max(map(len, samples))
        x = np.stack([np.pad(y, (0, size-len(y))) for y in samples])
        x = resample_poly(x, 1, 2, axis=-1)
        with torch.inference_mode():
            tensor = torch.from_numpy(x).unsqueeze(1).to("cuda")
            stems = self.model(tensor).cpu().numpy()
        if not np.isfinite(stems).all():
            raise RuntimeError("nonfinite output from separator")
        pcm = resample_poly(stems, 2, 1, axis=-1)
        return [s[:, :len(y)] for s,y in zip(pcm, samples)]

    def triple(self, samples):
        p = self.child
        with watchdog(p):
            p.stdin.write(b"triple " + str(len(samples)).encode() + b"\n" + samples.astype("<f4").tobytes())
            p.stdin.flush()
            raw = p.stdout.read(12 * len(samples))
            if len(raw) != 12 * len(samples):
                raise RuntimeError("three-speaker separator stopped early")
            return np.frombuffer(raw, dtype="<f4").reshape(3, len(samples))

    def words(self, stems):
        p = self.child
        with watchdog(p):
            p.stdin.write(f"decode {stems.shape[1]} {len(stems)}\n".encode()+stems.astype("<f4").tobytes())
            p.stdin.flush()
            return json.loads(p.stdout.readline())


@contextmanager
def decoder():
    import torch
    interpreter = Path("/runtime/alignment/bin/python")
    script = Path("/opt/alignment/voice_streams.py")
    weights = Path(os.getenv("ALIGNMENT_MODEL_DIR", "/models/alignment")) / "passage"
    if not (interpreter.is_file() and script.is_file() and
            (weights/"conv_tasnet_base_libri2mix.pt").is_file() and (weights/"parakeet").is_dir()):
        yield None
        return
    env = dict(os.environ, OPENBLAS_NUM_THREADS="1", PYTHONPATH="/opt/alignment")
    model = None
    if torch.cuda.is_available() and os.getenv("VOICE_SEPARATION_DEVICE","auto") != "cpu":
        try:
            if torch.cuda.mem_get_info()[0] > 3*1024**3:
                # The alignment runtime has the model definition and checkpoint.
                # Pass only the internally generated graph across environments.
                raw = subprocess.check_output([str(interpreter), str(script), "--export"],
                                              timeout=120, env=env)
                model = torch.jit.load(io.BytesIO(raw), map_location="cuda").eval()
        except (RuntimeError, OSError, subprocess.SubprocessError, ValueError):
            logging.exception("Using CPU separation")
    with subprocess.Popen([str(interpreter), "-u", str(script)], stdin=subprocess.PIPE,
                          stdout=subprocess.PIPE, env=env) as p:
        try:
            yield Decoder(p, model)
        finally:
            p.kill()
