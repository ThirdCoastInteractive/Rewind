"""ONNX inference using published model configuration."""
import json
from io import BytesIO
import numpy as np
import onnxruntime as ort
from PIL import Image, ImageOps
from tokenizers import Tokenizer
from models import ROOT, SUBJECT_INSTALL_ACTION, SUBJECT_MODEL, installed, ModelUnavailable, require_readable

Image.MAX_IMAGE_PIXELS = 24_000_000

def array_string(vector):
    vector = np.asarray(vector, dtype=np.float32).reshape(-1)
    if len(vector) != 512 or not np.isfinite(vector).all() or np.linalg.norm(vector) == 0:
        raise ValueError("invalid embedding")
    return json.dumps(vector.tolist(), separators=(",", ":"), allow_nan=False)

class Engine:
    def __init__(self, device="cpu"):
        self.device = device
        if device == "cuda" and "CUDAExecutionProvider" not in ort.get_available_providers():
            raise RuntimeError("CUDA provider unavailable")
        self.providers = ["CUDAExecutionProvider", "CPUExecutionProvider"] if device == "cuda" else ["CPUExecutionProvider"]
        self.sessions = {}
        self.tokenizers = {}
        self.faces = {}

    def session(self, name, component):
        key = (name, component)
        if key not in self.sessions:
            installed(name)
            opts = ort.SessionOptions()
            opts.intra_op_num_threads = 2
            opts.inter_op_num_threads = 1
            path = ROOT / name / component / "model.onnx"
            require_readable(path)
            session = ort.InferenceSession(str(path), sess_options=opts, providers=self.providers)
            if self.device == "cuda" and session.get_providers()[0] != "CUDAExecutionProvider":
                raise RuntimeError("CUDA session unexpectedly fell back to CPU")
            self.sessions[key] = session
        return self.sessions[key]

    def clip(self, name, component, payload):
        if name != "ViT-B-32__openai":
            raise ModelUnavailable("unsupported CLIP model")
        session = self.session(name, component)
        if component == "visual":
            cfg = json.loads((ROOT / name / "visual/preprocess_cfg.json").read_text())
            size = cfg["size"]
            size = size[0] if isinstance(size, list) else size
            w, h = payload.size
            target = (size, int(h / w * size)) if w < h else (int(w / h * size), size)
            interpolation = getattr(Image.Resampling, cfg["interpolation"].upper())
            image = payload.resize(target, interpolation)
            x, y = int(round((image.width - size) / 2)), int(round((image.height - size) / 2))
            image = image.crop((x, y, x + size, y + size))
            pixels = np.asarray(image, dtype=np.float32) / 255.0
            pixels = (pixels - np.array(cfg["mean"], dtype=np.float32)) / np.array(cfg["std"], dtype=np.float32)
            tensor = pixels.transpose(2, 0, 1)[None]
        elif component == "textual":
            if name not in self.tokenizers:
                cfg = json.loads((ROOT / name / "textual/tokenizer_config.json").read_text())
                token = Tokenizer.from_file(str(ROOT / name / "textual/tokenizer.json"))
                pad = cfg["pad_token"]
                token.enable_padding(length=77, pad_id=token.token_to_id(pad), pad_token=pad)
                token.enable_truncation(max_length=77)
                self.tokenizers[name] = token
            tensor = np.array([self.tokenizers[name].encode(" ".join(payload.split())).ids], dtype=np.int32)
        else:
            raise ValueError("unsupported CLIP component")
        return array_string(session.run(None, {session.get_inputs()[0].name: tensor})[0][0])

    def recognize(self, name, image, min_score):
        if name not in ("buffalo_l", "antelopev2"):
            raise ModelUnavailable("unsupported face model")
        if name not in self.faces:
            from insightface.model_zoo.scrfd import SCRFD
            from insightface.model_zoo.arcface_onnx import ArcFaceONNX
            detector = SCRFD(str(ROOT / name / "detection/model.onnx"), session=self.session(name, "detection"))
            recognizer = ArcFaceONNX(str(ROOT / name / "recognition/model.onnx"), session=self.session(name, "recognition"))
            detector.prepare(0 if self.device == "cuda" else -1, input_size=(640, 640))
            self.faces[name] = detector, recognizer
        from insightface.app.common import Face
        detector, recognizer = self.faces[name]
        detector.det_thresh = min_score
        pixels = np.asarray(image)[:, :, ::-1].copy()
        boxes, landmarks = detector.detect(pixels, input_size=(640, 640))
        result = []
        for box, points in zip(boxes, landmarks if landmarks is not None else []):
            face = Face(kps=points)
            embedding = recognizer.get(pixels, face)
            x1, y1, x2, y2 = np.rint(box[:4]).astype(int)
            result.append({
                "boundingBox": {"x1": int(max(0, x1)), "y1": int(max(0, y1)), "x2": int(min(image.width, x2)), "y2": int(min(image.height, y2))},
                "embedding": array_string(embedding),
                "score": float(box[4]),
            })
        return result

    def subject_mask(self, image):
        # A missing segmenter is an error. Do not substitute a face ellipse.
        try:
            installed(SUBJECT_MODEL, verify=True)
        except ModelUnavailable as exc:
            if exc.cause == "model_unreadable" or "cause=model_unreadable" in str(exc):
                raise
            raise ModelUnavailable(
                f"subject segmenter not installed: model={SUBJECT_MODEL} action={SUBJECT_INSTALL_ACTION} ({exc})",
                cause=exc.cause or "model_missing",
            ) from exc
        with Image.open(BytesIO(image)) as im:
            if im.width * im.height > 24_000_000:
                raise ValueError("image exceeds pixel limit")
            frame = ImageOps.exif_transpose(im).convert("RGB")
        session = self.session(SUBJECT_MODEL, "segmentation")
        inputs, outputs = session.get_inputs(), session.get_outputs()
        if len(inputs) != 1 or inputs[0].name != "pixel_values" or len(outputs) != 1 or outputs[0].name != "alphas":
            raise ModelUnavailable(f"unsupported subject segmenter: model={SUBJECT_MODEL}")
        resized = frame.resize((256, 256), Image.Resampling.BILINEAR)
        pixels = np.asarray(resized, dtype=np.float32) / 255.0
        if pixels.shape != (256, 256, 3):
            raise ValueError("subject frame must be RGB")
        tensor = np.ascontiguousarray(pixels.transpose(2, 0, 1)[None])
        plane = np.asarray(session.run(["alphas"], {"pixel_values": tensor})[0], dtype=np.float32)
        if plane.shape != (1, 1, 256, 256) or not np.isfinite(plane).all():
            raise ValueError("subject segmenter returned an unexpected mask")
        plane = plane[0, 0]
        if float(plane.min()) < -1e-3 or float(plane.max()) > 1 + 1e-3:
            raise ValueError("subject segmenter returned a non-probability mask")
        mask = Image.fromarray(np.rint(np.clip(plane, 0.0, 1.0) * 255).astype(np.uint8), mode="L")
        if mask.size != frame.size:
            mask = mask.resize(frame.size, Image.Resampling.BILINEAR)
        out = BytesIO()
        mask.save(out, format="PNG")
        return out.getvalue(), frame.width, frame.height

    def predict(self, entries, image=None, text=None):
        if (image is None) == (text is None):
            raise ValueError("provide exactly one image or text")
        payload = text
        if image is not None:
            with Image.open(BytesIO(image)) as im:
                if im.width * im.height > 24_000_000:
                    raise ValueError("image exceeds pixel limit")
                payload = ImageOps.exif_transpose(im).convert("RGB")
        out = {}
        if not entries or set(entries) - {"clip", "facial-recognition"}:
            raise ValueError("unsupported inference tasks")
        for task, components in entries.items():
            if task == "clip":
                component = "visual" if image is not None else "textual"
                if set(components) != {component}:
                    raise ValueError("CLIP component does not match payload")
                out[task] = self.clip(components[component]["modelName"], component, payload)
            else:
                if image is None or set(components) != {"detection", "recognition"}:
                    raise ValueError("face inference requires image, detection, and recognition")
                detector, recognizer = components["detection"], components["recognition"]
                if detector["modelName"] != recognizer["modelName"]:
                    raise ValueError("face models must match")
                score = float(detector.get("options", {}).get("minScore", 0.7))
                if not 0 <= score <= 1:
                    raise ValueError("invalid detection threshold")
                out[task] = self.recognize(detector["modelName"], payload, score)
        if image is not None:
            out.update(imageWidth=payload.width, imageHeight=payload.height)
        return out
