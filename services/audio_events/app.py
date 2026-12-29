"""Local YAMNet audio-event sidecar. Inference never downloads model weights."""
import asyncio
import os
import secrets
import threading
from concurrent.futures import ThreadPoolExecutor
from contextlib import asynccontextmanager

from fastapi import FastAPI, HTTPException, Request
from fastapi.responses import JSONResponse

from models import LICENSE, MODEL, RECIPE, REVISION, ModelUnavailable, install, installed
from paths import allowed_audio

MAX_BYTES = 1 * 1024 * 1024


def _refuse_shared_encryption_key(name):
    token = os.environ.get(name, "")
    key = os.environ.get("ENCRYPTION_KEY", "")
    if token and key and secrets.compare_digest(token, key):
        raise SystemExit(name + " must not be the same secret as ENCRYPTION_KEY")


_refuse_shared_encryption_key("AUDIO_EVENTS_TOKEN")
executor = ThreadPoolExecutor(max_workers=1)
model_lock = threading.Lock()


@asynccontextmanager
async def lifespan(app):
    yield
    executor.shutdown(wait=False)


app = FastAPI(lifespan=lifespan)


@app.middleware("http")
async def authenticate(request, call_next):
    token = os.environ.get("AUDIO_EVENTS_TOKEN", "")
    if token and not secrets.compare_digest(request.headers.get("authorization", ""), "Bearer " + token):
        return JSONResponse({"error": "unauthorized"}, status_code=401)
    length = request.headers.get("content-length")
    if length and (not length.isdigit() or int(length) > MAX_BYTES):
        return JSONResponse({"error": "request too large"}, status_code=413)
    return await call_next(request)


@app.get("/health")
def health():
    return {"ok": True, "device": "cpu"}


@app.get("/v1/models")
def list_models():
    try:
        manifest = installed()
        return {"models": [{"name": MODEL, "ready": True, "fingerprint": manifest["fingerprint"], "revision": REVISION, "license": LICENSE, "recipe": RECIPE, "kind": "audio-events"}]}
    except ModelUnavailable as exc:
        return {"models": [{"name": MODEL, "ready": False, "revision": REVISION, "license": LICENSE, "recipe": RECIPE, "kind": "audio-events", "error": str(exc)}]}


@app.get("/v1/capabilities")
def capabilities():
    return {"protocol": "rewind-audio-events-v1", **list_models(), "max_bytes": MAX_BYTES, "device": "cpu"}


@app.post("/v1/models/manage")
async def manage_model(request: Request):
    if not os.environ.get("AUDIO_EVENTS_TOKEN"):
        raise HTTPException(503, "model management requires AUDIO_EVENTS_TOKEN")
    data = await request.json()
    name, action = data.get("model"), data.get("action")
    if name != MODEL or action not in ("install", "load", "unload", "test"):
        raise HTTPException(422, "unsupported model operation")

    def operate():
        if not model_lock.acquire(blocking=False):
            raise HTTPException(409, "model is actively used")
        try:
            if action == "install":
                from inference import unload_model
                unload_model()
                return {"manifest": install()}
            if action == "unload":
                from inference import unload_model
                unload_model()
                return {"status": "completed", "action": action, "model": name}
            from inference import load_model
            model, fingerprint = load_model(force=action == "test")
            if action == "test":
                import numpy as np
                scores, _, _ = model(np.zeros(16000, dtype=np.float32))
                values = scores.numpy()
                if values.ndim != 2 or not values.size or not np.isfinite(values).all():
                    raise HTTPException(503, "YAMNet returned invalid scores")
                return {"inference": True, "device": "cpu", "fingerprint": fingerprint}
            return {"loaded": True, "fingerprint": fingerprint, "action": action}
        finally:
            model_lock.release()

    try:
        return await asyncio.get_running_loop().run_in_executor(executor, operate)
    except ModelUnavailable as exc:
        raise HTTPException(503, detail={"code": "waiting_model", "message": str(exc)}) from exc



async def _run_until_disconnect(request, run, cancelled):
    """Stop this request's remaining chunks when its HTTP caller disappears."""
    future = asyncio.get_running_loop().run_in_executor(executor, run)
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

@app.post("/v1/audio-events")
async def audio_events(request: Request):
    data = await request.json()
    name = data.get("model") or MODEL
    path = data.get("audio_path") or ""
    source_fingerprint = data.get("source_fingerprint") or ""
    config_version = data.get("config_version") or ""
    if name != MODEL or not source_fingerprint or config_version not in ("yamnet-events-v1", "yamnet-events-v2"):
        raise HTTPException(422, "unsupported model or missing input identity")
    if not allowed_audio(path):
        raise HTTPException(422, "audio_path must be a file under the temporary directory")
    try:
        installed()
    except ModelUnavailable as exc:
        raise HTTPException(503, detail={"code": "waiting_model", "message": str(exc)}) from exc

    cancelled = threading.Event()

    def run():
        if not model_lock.acquire(blocking=True, timeout=1):
            raise HTTPException(409, "model is actively used")
        try:
            from inference import InferenceError, analyze_wav
            try:
                result = analyze_wav(path, cancelled, data.get("excluded_regions"))
            except InferenceError as exc:
                raise HTTPException(422, str(exc)) from exc
            if config_version == "yamnet-events-v1":
                result["events"] = [event for event in result["events"] if event["kind"] in ("laughter", "applause")]
            result["source_fingerprint"] = source_fingerprint
            result["config_version"] = config_version
            return result
        finally:
            model_lock.release()

    try:
        return await _run_until_disconnect(request, run, cancelled)
    except ModelUnavailable as exc:
        raise HTTPException(503, detail={"code": "waiting_model", "message": str(exc)}) from exc


def create_app():
    return app
