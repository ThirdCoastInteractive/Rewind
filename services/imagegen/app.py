"""SDXL-Lightning plate and clipart sidecar.

This process never downloads weights and never accepts a photograph.
Inference loads the local UNet only after an operator install stamp exists.
"""

from __future__ import annotations

import base64
import io
import json
import os
import traceback
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

HOST = os.environ.get("IMAGEGEN_BIND", "127.0.0.1")
PORT = int(os.environ.get("IMAGEGEN_PORT", "3008"))
STAMP = os.environ.get("IMAGEGEN_STAMP", "/models/imagegen/installed.json")
UNET_NAME = "sdxl_lightning_4step_unet.safetensors"
UNET_SHA = "39a90a8a2a25c1372633c1e8eb1a96f85eab937bcb58cfc6ec9baf66242ec23c"


def stamp():
    try:
        with open(STAMP, "r", encoding="utf-8") as handle:
            data = json.load(handle)
    except OSError:
        return None
    if data.get("unet_sha256") != UNET_SHA:
        return None
    if not data.get("base_dir") or not data.get("unet"):
        return None
    return data


class Handler(BaseHTTPRequestHandler):
    protocol_version = "HTTP/1.1"

    def log_message(self, fmt, *args):
        return

    def do_GET(self):
        if self.path.split("?", 1)[0] != "/health":
            self._json(404, {"error": "not found"})
            return
        ready = stamp() is not None
        self._json(200 if ready else 503, {"ok": ready, "model": "ByteDance/SDXL-Lightning", "steps": 4})

    def do_POST(self):
        if self.path.split("?", 1)[0] != "/generate":
            self._json(404, {"error": "not found"})
            return
        length = int(self.headers.get("Content-Length", "0") or 0)
        if length < 1 or length > 1_000_000:
            self._json(400, {"error": "prompt body is required"})
            return
        try:
            payload = json.loads(self.rfile.read(length).decode("utf-8"))
        except json.JSONDecodeError:
            self._json(400, {"error": "prompt body is required"})
            return
        if payload.get("image") or payload.get("frame_id") or payload.get("init_image"):
            self._json(400, {"error": "photographic frames are not sent to image generation"})
            return
        info = stamp()
        if info is None:
            self._json(503, {"error": "image generation weights are not installed"})
            return
        self._started = False
        try:
            self._generate(payload, info)
        except Exception as exc:  # noqa: BLE001 — the worker maps OOM and missing weights
            text = str(exc)
            low = text.lower()
            oom = "out of memory" in low or ("cuda" in low and "memory" in low)
            if getattr(self, "_started", False):
                err = "CUDA out of memory" if oom else (text or "image generation failed")
                try:
                    self.wfile.write((json.dumps({"error": err}) + "\n").encode("utf-8"))
                except OSError:
                    return
                return
            if oom:
                self._json(503, {"error": "CUDA out of memory", "wait_reason": "vram"})
                return
            traceback.print_exc()
            self._json(500, {"error": text or "image generation failed"})

    def _generate(self, payload, info):
        import torch
        from diffusers import EulerDiscreteScheduler, StableDiffusionXLPipeline, UNet2DConditionModel
        from safetensors.torch import load_file

        prompt = str(payload.get("prompt") or "").strip()
        if not prompt:
            self._json(400, {"error": "prompt is required"})
            return
        negative = str(payload.get("negative") or "")
        width = int(payload.get("width") or 1024)
        height = int(payload.get("height") or 1024)
        seed = int(payload.get("seed") or 0)
        steps = 4
        device = "cuda" if torch.cuda.is_available() else "cpu"
        dtype = torch.float16 if device == "cuda" else torch.float32
        base = info["base_dir"]
        unet = UNet2DConditionModel.from_pretrained(base, subfolder="unet", local_files_only=True, torch_dtype=dtype)
        unet.load_state_dict(load_file(info["unet"], device="cpu"))
        pipe = StableDiffusionXLPipeline.from_pretrained(
            base, unet=unet, torch_dtype=dtype, local_files_only=True, add_watermarker=False
        )
        pipe.scheduler = EulerDiscreteScheduler.from_config(pipe.scheduler.config, timestep_spacing="trailing")
        pipe = pipe.to(device)
        pipe.set_progress_bar_config(disable=True)

        self.send_response(200)
        self.send_header("Content-Type", "application/x-ndjson")
        self.send_header("Cache-Control", "no-store")
        self.end_headers()
        self._started = True

        def on_step(_pipe, step, _timestep, callback_kwargs):
            line = json.dumps({"step": int(step) + 1, "steps": steps}) + "\n"
            self.wfile.write(line.encode("utf-8"))
            self.wfile.flush()
            return callback_kwargs

        generator = torch.Generator(device=device).manual_seed(seed)
        result = pipe(
            prompt=prompt,
            negative_prompt=negative,
            num_inference_steps=steps,
            guidance_scale=0,
            width=width,
            height=height,
            generator=generator,
            callback_on_step_end=on_step,
        )
        image = result.images[0]
        del pipe
        del unet
        if device == "cuda":
            torch.cuda.empty_cache()
        buf = io.BytesIO()
        image.save(buf, format="PNG")
        done = json.dumps({"step": steps, "steps": steps, "png_b64": base64.b64encode(buf.getvalue()).decode("ascii")}) + "\n"
        self.wfile.write(done.encode("utf-8"))
        self.wfile.flush()

    def _json(self, status, payload):
        raw = json.dumps(payload).encode("utf-8")
        self.send_response(status)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(raw)))
        self.end_headers()
        self.wfile.write(raw)


def main():
    ThreadingHTTPServer((HOST, PORT), Handler).serve_forever()


if __name__ == "__main__":
    main()
