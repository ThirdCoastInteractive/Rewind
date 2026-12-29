"""Bounded installed-model canary; never downloads weights or enrolls archive media."""
import json
import os
import time
import resource
from io import BytesIO
import numpy as np
from PIL import Image, ImageDraw
from inference import Engine
from models import installed, ModelUnavailable

FACE_ENTRIES = {"facial-recognition": {
    "detection": {"modelName": "antelopev2", "options": {"minScore": 0.7}},
    "recognition": {"modelName": "antelopev2"},
}}

def main():
    device = os.environ.get("VISION_DEVICE", "cpu")
    engine = Engine(device)
    images = []
    for color in ("red", "green", "blue"):
        im = Image.new("RGB", (640, 360), color)
        ImageDraw.Draw(im).rectangle((200, 100, 440, 260), fill="white")
        out = BytesIO(); im.save(out, "JPEG"); images.append(out.getvalue())
    started = time.monotonic()
    vectors = []
    for raw in images:
        result = engine.predict({"clip": {"visual": {"modelName": "ViT-B-32__openai"}}}, image=raw)
        vector = np.array(json.loads(result["clip"]))
        assert vector.shape == (512,) and np.isfinite(vector).all()
        vectors.append(vector / np.linalg.norm(vector))
    repeated = json.loads(engine.predict({"clip": {"visual": {"modelName": "ViT-B-32__openai"}}}, image=images[0])["clip"])
    assert np.dot(vectors[0], repeated / np.linalg.norm(repeated)) > .9999
    text = engine.predict({"clip": {"textual": {"modelName": "ViT-B-32__openai"}}}, text="a red background " * 200)
    assert len(json.loads(text["clip"])) == 512
    face = "not_installed"
    try:
        manifest = installed("antelopev2", verify=True)
    except ModelUnavailable:
        pass
    else:
        assert "non-commercial research only" in manifest["license"]
        result = engine.predict(FACE_ENTRIES, image=images[0])
        assert isinstance(result.get("facial-recognition"), list)
        assert result["imageWidth"] == 640 and result["imageHeight"] == 360
        # Exercise the recognition graph too: blank detector inputs usually find
        # no faces, so detection alone does not validate the new R100 weights.
        _, recognizer = engine.faces["antelopev2"]
        crop = np.arange(112 * 112 * 3, dtype=np.uint8).reshape(112, 112, 3)
        first = np.asarray(recognizer.get_feat(crop)).reshape(-1)
        second = np.asarray(recognizer.get_feat(crop)).reshape(-1)
        assert first.shape == (512,) and np.isfinite(first).all() and np.linalg.norm(first) > 0
        assert np.allclose(first, second, rtol=1e-5, atol=1e-5)
        face = "passed"
    print(json.dumps({"device": device, "seconds": time.monotonic() - started, "peak_rss_kib": resource.getrusage(resource.RUSAGE_SELF).ru_maxrss, "clip": "passed", "face": face}))

if __name__ == "__main__":
    main()
