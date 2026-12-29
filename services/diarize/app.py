"""Local speaker-diarization sidecar. Weights load only after an explicit install."""
import asyncio
import os
import secrets
import tempfile
import threading
from concurrent.futures import ThreadPoolExecutor
from contextlib import asynccontextmanager
from pathlib import Path

from fastapi import FastAPI, HTTPException, Request
from fastapi.responses import JSONResponse

from models import MODELS, ROOT, ModelUnavailable, install, installed
from paths import allowed_audio
from voice_embeddings import VoiceEmbeddingError, build_voice_embeddings, model_fingerprint

MAX_BYTES = 1 * 1024 * 1024
MAX_VOICE_BYTES = 8 * 1024 * 1024
MAX_VOICE_TURNS = 65536


def _refuse_shared_encryption_key(name):
    token = os.environ.get(name, "")
    key = os.environ.get("ENCRYPTION_KEY", "")
    if token and key and secrets.compare_digest(token, key):
        raise SystemExit(name + " must not be the same secret as ENCRYPTION_KEY")


_refuse_shared_encryption_key("DIARIZE_TOKEN")
executor = ThreadPoolExecutor(max_workers=1)
region_executor = ThreadPoolExecutor(max_workers=1)
priority_region_executor = ThreadPoolExecutor(max_workers=1)
lock = threading.Lock()
_health_lock = threading.Lock()
_last_error = ""
_cuda_poisoned = False
_restart_count = 0

CUDA_POISONED_CODE = "cuda_context_poisoned"
CUDA_POISONED_MESSAGE = "CUDA inference context failed; sidecar restart required"


def _is_cuda_context_poisoned(exc):
    text = (type(exc).__name__ + ": " + str(exc)).lower()
    if "cuda" not in text and "acceleratorerror" not in text:
        return False
    return any(marker in text for marker in (
        "sticky error detected",
        "custreamiscapturing",
        "cuda unknown",
        "cuda error: unknown error",
    ))


def _cuda_context_failure():
    global _cuda_poisoned, _last_error
    with _health_lock:
        _cuda_poisoned = True
        _last_error = CUDA_POISONED_CODE


def _raise_if_cuda_poisoned():
    with _health_lock:
        poisoned = _cuda_poisoned
    if poisoned:
        raise HTTPException(503, detail={"code": CUDA_POISONED_CODE, "message": CUDA_POISONED_MESSAGE})


def _clamp_max_speakers(value):
    """Missing, 0, or non-numeric means 20. Otherwise keep the value in 1..20."""
    if isinstance(value, bool):
        return 20
    try:
        if isinstance(value, float) and not value.is_integer():
            return 20
        number = int(value)
    except (TypeError, ValueError, OverflowError):
        return 20
    if number == 0:
        return 20
    if number < 1:
        return 1
    if number > 20:
        return 20
    return number


def _counter_candidates():
    root_path = None
    try:
        if ROOT.is_dir():
            root_path = ROOT / "restart_count"
    except OSError:
        root_path = None
    fallback = None
    try:
        temp = Path(tempfile.gettempdir())
        if temp.is_dir():
            fallback = temp / "rewind-diarize-restart-count"
    except OSError:
        fallback = None
    return root_path, fallback


def _increment_counter(path):
    current = 0
    if path.is_file():
        text = path.read_text(encoding="utf-8").strip()
        if text:
            current = int(text)
        if current < 0:
            raise ValueError("negative restart count")
    updated = current + 1
    path.write_text(str(updated), encoding="utf-8")
    return updated


def _bump_restart_count():
    global _restart_count
    _restart_count = 0
    root_path, fallback = _counter_candidates()
    if root_path is not None:
        try:
            _restart_count = _increment_counter(root_path)
            return
        except ValueError:
            _restart_count = 0
            return
        except OSError:
            _restart_count = 0
    if fallback is None:
        return
    try:
        _restart_count = _increment_counter(fallback)
    except (OSError, ValueError):
        _restart_count = 0


def _set_last_error(message):
    global _last_error
    with _health_lock:
        _last_error = message


try:
    _bump_restart_count()
except Exception:
    _restart_count = 0


@asynccontextmanager
async def lifespan(app):
    yield
    executor.shutdown(wait=False)
    region_executor.shutdown(wait=False)
    priority_region_executor.shutdown(wait=False)


app = FastAPI(lifespan=lifespan)


@app.middleware("http")
async def authenticate(request, call_next):
    token = os.environ.get("DIARIZE_TOKEN", "")
    if token and not secrets.compare_digest(request.headers.get("authorization", ""), "Bearer " + token):
        return JSONResponse({"error": "unauthorized"}, status_code=401)
    length = request.headers.get("content-length")
    max_bytes = MAX_VOICE_BYTES if request.url.path in ("/v1/voice-embeddings", "/v1/voice-regions") else MAX_BYTES
    if length and (not length.isdigit() or int(length) > max_bytes):
        return JSONResponse({"error": "request too large"}, status_code=413)
    return await call_next(request)


@app.get("/health")
def health():
    with _health_lock:
        last_error = _last_error
        cuda_poisoned = _cuda_poisoned
        restart_count = _restart_count
    return {
        "ok": not cuda_poisoned,
        "device": os.environ.get("DIARIZE_DEVICE", "cpu"),
        "last_error": last_error,
        "cuda_poisoned": cuda_poisoned,
        "restart_count": restart_count,
    }


@app.get("/v1/models")
def list_models():
    models = []
    for name, spec in MODELS.items():
        try:
            manifest = installed(name)
            models.append(
                {
                    "name": name,
                    "ready": True,
                    "fingerprint": manifest["fingerprint"],
                    "revision": manifest["revision"],
                    "license": manifest["license"],
                    "recipe": manifest["recipe"],
                    "kind": spec["kind"],
                }
            )
        except ModelUnavailable as exc:
            models.append({"name": name, "ready": False, "kind": spec["kind"], "error": str(exc)})
    try:
        voice = {"name": "resemblyzer", "kind": "voice_embedding", "ready": True, "fingerprint": model_fingerprint()}
    except Exception as exc:
        voice = {"name": "resemblyzer", "kind": "voice_embedding", "ready": False, "error": str(exc)}
    models.append(voice)
    return {"models": models}


@app.get("/v1/voice-model")
def voice_model():
    try:
        return {"name": "resemblyzer", "kind": "voice_embedding", "ready": True, "fingerprint": model_fingerprint()}
    except Exception as exc:
        return {"name": "resemblyzer", "kind": "voice_embedding", "ready": False, "error": str(exc)}


def _test_model(name, device):
    # Use the same WAV decode, processor and forward pass as an episode.
    # A synthetic tone may produce no speech turns. Its fingerprint comes
    # from verified weights after successful inference, never from metadata.
    import math
    import struct
    import wave

    from inference import diarize_path

    if device not in ("cpu", "cuda"):
        raise HTTPException(422, "device must be cpu or cuda")
    _raise_if_cuda_poisoned()
    with tempfile.TemporaryDirectory(prefix="rewind-speaker-") as scratch:
        path = os.path.join(scratch, "probe.wav")
        with wave.open(path, "wb") as audio:
            audio.setparams((1, 2, 16000, 0, "NONE", "not compressed"))
            audio.writeframes(
                b"".join(struct.pack("<h", int(5000 * math.sin(2 * math.pi * 220 * i / 16000))) for i in range(48000))
            )
        _, fingerprint = diarize_path(path, name, device, 2)
    return {"inference": True, "fingerprint": fingerprint, "device": device}


@app.post("/v1/models/manage")
async def manage_model(request: Request):
    if not os.environ.get("DIARIZE_TOKEN"):
        raise HTTPException(503, "model management requires DIARIZE_TOKEN")
    data = await request.json()
    name, action = data.get("model"), data.get("action")
    if name not in MODELS or action not in ("install", "load", "unload", "test", "remove"):
        raise HTTPException(422, "unsupported model operation")

    def operate():
        if not lock.acquire(blocking=False):
            raise HTTPException(409, "model is actively used")
        try:
            if action in ("unload", "install", "remove"):
                from inference import unload_model
                unload_model()
            if action == "install":
                return install(name)
            if action == "test":
                return _test_model(name, data.get("device") or os.environ.get("DIARIZE_DEVICE", "cpu"))
            if action == "load":
                return {"loaded": True, "manifest": installed(name, verify=True)}
            if action == "remove":
                import shutil

                directory = (ROOT / name).resolve()
                if directory.parent != ROOT.resolve() or (ROOT / name).is_symlink():
                    raise HTTPException(422, "invalid model directory")
                if directory.exists():
                    shutil.rmtree(directory)
            return {"status": "completed", "action": action, "model": name}
        finally:
            lock.release()

    return await asyncio.get_running_loop().run_in_executor(executor, operate)



async def _run_until_disconnect(request, run, cancelled, *, pool=None):
    """Stop this request's remaining chunks when its HTTP caller disappears."""
    future = asyncio.get_running_loop().run_in_executor(pool or executor, run)
    try:
        while not future.done():
            if await request.is_disconnected():
                cancelled.set()
                # Consume the thread's eventual exception without a warning.
                future.add_done_callback(lambda done: done.exception() if not done.cancelled() else None)
                raise HTTPException(499, "analysis cancelled by caller")
            await asyncio.wait([future], timeout=0.25)
        return await future
    finally:
        if not future.done():
            cancelled.set()

@app.post("/v1/diarize")
async def diarize(request: Request):
    data = await request.json()
    name = data.get("model") or "nemotron-3"
    path = data.get("audio_path") or ""
    device = data.get("device") or os.environ.get("DIARIZE_DEVICE", "cpu")
    max_speakers = _clamp_max_speakers(data.get("max_speakers"))
    if device not in ("cpu", "cuda"):
        raise HTTPException(422, "device must be cpu or cuda")
    if name not in MODELS:
        raise HTTPException(422, "unsupported model")
    if not allowed_audio(path):
        raise HTTPException(422, "audio_path must be a file under the temp directory")
    try:
        installed(name)
    except ModelUnavailable as exc:
        raise HTTPException(503, detail={"code": "waiting_model", "message": str(exc)}) from exc

    cancelled = threading.Event()

    def run():
        if not lock.acquire(blocking=True, timeout=1):
            raise HTTPException(409, "model is actively used")
        try:
            _raise_if_cuda_poisoned()
            from inference import DiarizeError, diarize_path

            try:
                turns, fingerprint = diarize_path(path, name, device, max_speakers, data.get("excluded_regions"), cancelled)
                distinct = {turn["speaker"] for turn in turns}
                body = {
                    "turns": turns,
                    "fingerprint": fingerprint,
                    "model": name,
                    "cap_hit": len(distinct) == max_speakers,
                }
            except DiarizeError as exc:
                if cancelled.is_set():
                    raise HTTPException(499, "analysis cancelled by caller") from exc
                _set_last_error(str(exc).strip() or "diarize failed")
                status = 413 if str(exc).startswith("audio longer than") else 422
                raise HTTPException(status, str(exc)) from exc
            except Exception as exc:
                if _is_cuda_context_poisoned(exc):
                    _cuda_context_failure()
                    raise HTTPException(503, detail={"code": CUDA_POISONED_CODE, "message": CUDA_POISONED_MESSAGE}) from None
                _set_last_error(str(exc).strip() or exc.__class__.__name__)
                raise
            _set_last_error("")
            return body
        finally:
            lock.release()

    try:
        return await _run_until_disconnect(request, run, cancelled)
    except ModelUnavailable as exc:
        raise HTTPException(503, detail={"code": "waiting_model", "message": str(exc)}) from exc


@app.post("/v1/voice-embeddings")
async def voice_embeddings(request: Request):
    data = await request.json()
    path = data.get("audio_path") or ""
    device = data.get("device") or os.environ.get("DIARIZE_DEVICE", "cpu")
    turns = data.get("turns")
    reference = data.get("reference", False)
    if device not in ("cpu", "cuda"):
        raise HTTPException(422, "device must be cpu or cuda")
    if not isinstance(turns, list) or len(turns) > MAX_VOICE_TURNS:
        raise HTTPException(422, "turns must be a bounded list")
    if not isinstance(reference, bool):
        raise HTTPException(422, "reference must be a boolean")
    if not allowed_audio(path):
        raise HTTPException(422, "audio_path must be a file under the temp directory")
    try:
        model_fingerprint()
    except Exception as exc:
        raise HTTPException(503, detail={"code": "waiting_model", "message": str(exc)}) from exc

    def run():
        if not lock.acquire(blocking=True, timeout=1):
            raise HTTPException(409, "model is actively used")
        try:
            _raise_if_cuda_poisoned()
            return build_voice_embeddings(path, device, turns, reference=reference)
        except RuntimeError as exc:
            raise HTTPException(503, detail={"code": "waiting_model", "message": str(exc)}) from exc
        except VoiceEmbeddingError as exc:
            raise HTTPException(422, str(exc)) from exc
        finally:
            lock.release()

    return await asyncio.get_running_loop().run_in_executor(executor, run)


@app.post("/v1/voice-regions")
async def voice_regions(request: Request):
    from voice_regions import resolve
    data = await request.json()
    path, turns = data.get("audio_path") or "", data.get("turns")
    if not allowed_audio(path) or not isinstance(turns, list) or len(turns) > MAX_VOICE_TURNS:
        raise HTTPException(422, "invalid voice region input")
    priority = data.get("priority") is True
    cancelled = threading.Event()

    def run():
        return resolve(path, turns, data.get("references"), priority=priority, cancelled=cancelled)

    try:
        return await _run_until_disconnect(
            request, run, cancelled, pool=priority_region_executor if priority else region_executor)
    except (KeyError, ValueError, TypeError) as exc:
        raise HTTPException(422, "invalid audio, turns or references") from exc


def create_app():
    return app
