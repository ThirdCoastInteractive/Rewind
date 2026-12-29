"""Filesystem bounds for audio the sidecar is allowed to read."""
import os
import tempfile
from pathlib import Path


def allowed_audio(path):
    try:
        resolved = Path(path).resolve(strict=True)
    except OSError:
        return False
    if not resolved.is_file():
        return False
    roots = [Path(tempfile.gettempdir()).resolve()]
    extra = os.environ.get("AUDIO_EVENTS_AUDIO_ROOT", "").strip()
    if extra:
        roots.append(Path(extra).resolve())
    return any(resolved == root or root in resolved.parents for root in roots)
