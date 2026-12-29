"""Explicit, revision-pinned model installation; inference never downloads weights."""
import argparse
import hashlib
import json
import os
from pathlib import Path
import tempfile
import urllib.request

SUBJECT_MODEL = "mediapipe_selfie_segmentation"
CLIP_MODEL = "ViT-B-32__openai"
SUBJECT_INSTALL_ACTION = f"install {SUBJECT_MODEL}: python3 models.py {SUBJECT_MODEL} --accept-subject-license"

MODELS = {
    CLIP_MODEL: {
        "revision": "a857c8de2c07bbcfa6646adfcf31b798845afa1e",
        "license": "OpenAI CLIP MIT",
        "capability": "Visual search and indexing",
        "recipe": "openclip-rgb-center-crop-v1",
        "files": ["config.json", "visual/model.onnx", "visual/preprocess_cfg.json", "textual/model.onnx", "textual/tokenizer.json", "textual/tokenizer_config.json"],
    },
    "antelopev2": {
        "revision": "51ca7e153bccebdbae224779e23c9c243e2fec85",
        "license": "InsightFace pretrained weights: non-commercial research only",
        "capability": "Face detection and recognition",
        "recipe": "scrfd640-arcface112-v1",
        "files": ["detection/model.onnx", "recognition/model.onnx"],
    },
    "buffalo_l": {
        "revision": "d09715916a0778919a770c343533641e250b8699",
        "license": "InsightFace pretrained weights: non-commercial research only",
        "capability": "Face detection and recognition",
        "recipe": "scrfd640-arcface112-v1",
        "files": ["detection/model.onnx", "recognition/model.onnx"],
    },
    SUBJECT_MODEL: {
        "revision": "6d8b63c54c040422b7ec8adca7ec0776f32659db",
        "license": "Apache-2.0; Google MediaPipe selfie segmentation weights, ONNX conversion by onnx-community",
        "capability": "Person cutouts for thumbnails",
        "recipe": "mediapipe-selfie-256-person-mask-v1",
        "repo": "onnx-community/mediapipe_selfie_segmentation",
        "files": ["segmentation/model.onnx"],
        "remote_files": {"segmentation/model.onnx": "onnx/model.onnx"},
        "dimensions": 256,
    },
}
ROOT = Path(os.environ.get("VISION_MODEL_DIR", "/models/vision"))
VERIFIED = {}


def prepare_model_storage(names=()):
    """Prepare requested allowlisted directories for the unprivileged installer."""
    import pwd
    account = pwd.getpwnam("appuser")
    uid, gid = account.pw_uid, account.pw_gid
    override = os.environ.get("REWIND_LINUX_USER")
    if override:
        uid, gid = map(int, override.split(":"))
        if uid <= 0 or gid <= 0:
            raise ValueError("model installation requires an unprivileged account")
        # The launcher selects the bind mount owner's UID. Named volumes still
        # come from the image, so prepare their root for that account as well.
        for runtime in ("audio_events", "diarize", "imagegen"):
            os.chown(Path("/runtime") / runtime, uid, gid, follow_symlinks=False)
    for name in names or (CLIP_MODEL, SUBJECT_MODEL):
        if name not in MODELS:
            raise ValueError("unsupported model directory")
        directory = ROOT / name
        if directory.is_symlink():
            raise ValueError(f"refusing linked model directory: {directory}")
        directory.mkdir(parents=True, exist_ok=True)
        for path in (directory, *directory.rglob("*")):
            stat = path.lstat()
            if stat.st_uid != uid or stat.st_gid != gid:
                os.chown(path, uid, gid, follow_symlinks=False)

class ModelUnavailable(Exception):
    def __init__(self, message="", cause=""):
        super().__init__(message)
        self.cause = cause


def _uid():
    getuid = getattr(os, "getuid", None)
    if getuid is None:
        return "unknown"
    return getuid()


def require_readable(path):
    """Reject an existing model file or directory this uid cannot read.

    Missing paths are left to the caller. A mode-600 root-owned ONNX file
    stats successfully and then fails inside ONNX Runtime with EACCES; this
    reports the path, uid, and readiness cause before that.
    """
    path = Path(path)
    if path.is_absolute():
        cursor = Path(path.anchor)
        parts = path.relative_to(cursor).parts
    else:
        cursor = Path.cwd()
        parts = path.parts
    for part in parts:
        cursor = cursor / part
        if not cursor.exists():
            return
        if cursor.is_dir():
            ok = os.access(cursor, os.R_OK) and os.access(cursor, os.X_OK)
        else:
            ok = os.access(cursor, os.R_OK)
        if not ok:
            raise ModelUnavailable(
                f"waiting_model: cause=model_unreadable path={cursor} uid={_uid()}",
                cause="model_unreadable",
            )


def publish_dir(path):
    """Create path and make it and its parents through ROOT traversable (755)."""
    path.mkdir(parents=True, exist_ok=True)
    root = ROOT.resolve()
    current = path.resolve()
    first = True
    while True:
        try:
            os.chmod(current, 0o755)
        except OSError:
            if first:
                raise
            break
        first = False
        if current == root or current.parent == current or root not in current.parents:
            break
        current = current.parent


def publish_tree(directory):
    """Files 644, directories 755, so a root install is readable by appuser."""
    publish_dir(directory)
    for node in directory.rglob("*"):
        if node.is_symlink():
            continue
        if node.is_dir():
            mode = 0o755
        elif node.is_file() and os.name != "nt":
            # Windows reports chmod 0644 as 0666. POSIX installs must be 0644
            # so appuser can read root-owned ONNX weights.
            mode = 0o644
        else:
            continue
        try:
            os.chmod(node, mode)
        except OSError:
            if node.is_file():
                raise

def digest(path):
    h = hashlib.sha256()
    with path.open("rb") as f:
        for block in iter(lambda: f.read(1024 * 1024), b""):
            h.update(block)
    return h.hexdigest()

def installed(name, verify=False):
    if name not in MODELS:
        raise ModelUnavailable("unsupported model")
    directory = ROOT / name
    manifest_path = directory / "manifest.json"
    require_readable(manifest_path)
    try:
        manifest = json.loads(manifest_path.read_text())
        spec = MODELS[name]
        fingerprint = manifest.pop("fingerprint")
        if hashlib.sha256(json.dumps(manifest, sort_keys=True).encode()).hexdigest() != fingerprint:
            raise ValueError("manifest fingerprint mismatch")
        manifest["fingerprint"] = fingerprint
        if manifest["revision"] != spec["revision"] or manifest["recipe"] != spec["recipe"]:
            raise ValueError("model revision or recipe mismatch")
        stamps = tuple((file, (directory / file).stat().st_size, (directory / file).stat().st_mtime_ns) for file in spec["files"])
        verify = verify or VERIFIED.get(name) != (fingerprint, stamps)
        for file in spec["files"]:
            path = directory / file
            require_readable(path)
            if not path.is_file() or path.stat().st_size != manifest["files"][file]["size"]:
                raise ValueError(f"missing or incomplete {file}")
            if verify and digest(path) != manifest["files"][file]["sha256"]:
                raise ValueError(f"checksum mismatch {file}")
        VERIFIED[name] = (fingerprint, stamps)
        return manifest
    except (OSError, ValueError, KeyError) as exc:
        if isinstance(exc, PermissionError):
            failed = getattr(exc, "filename", None) or directory
            raise ModelUnavailable(
                f"waiting_model: cause=model_unreadable path={failed} uid={_uid()}",
                cause="model_unreadable",
            ) from exc
        raise ModelUnavailable(f"waiting_model: {name}: {exc}") from exc

def _weight_url(name, spec, file):
    repo = spec.get("repo") or f"immich-app/{name}"
    remote = spec.get("remote_files", {}).get(file, file)
    return f"https://huggingface.co/{repo}/resolve/{spec['revision']}/{remote}"

def install(name, accept_face_license=False, accept_subject_license=False):
    if name in ("buffalo_l", "antelopev2") and not accept_face_license:
        raise ValueError(f"{name} requires --accept-insightface-license; see InsightFace's non-commercial research model terms")
    if name == SUBJECT_MODEL and not accept_subject_license:
        raise ValueError(f"{name} requires --accept-subject-license; Apache-2.0 MediaPipe selfie segmentation weights download only from this explicit install step")
    spec = MODELS[name]
    directory = ROOT / name
    publish_dir(directory)
    manifest = {"name": name, "revision": spec["revision"], "recipe": spec["recipe"], "license": spec["license"], "dimensions": int(spec.get("dimensions", 512)), "files": {}}
    for file in spec["files"]:
        target = directory / file
        publish_dir(target.parent)
        url = _weight_url(name, spec, file)
        fd, temporary = tempfile.mkstemp(dir=target.parent, prefix=".install-")
        try:
            # The installer may run as root while the vision service runs as
            # an unprivileged user. Publish public model artifacts as
            # world-readable files before the atomic rename.
            os.fchmod(fd, 0o644)
            with os.fdopen(fd, "wb") as out, urllib.request.urlopen(url, timeout=120) as source:
                while block := source.read(1024 * 1024):
                    out.write(block)
            os.replace(temporary, target)
        finally:
            if os.path.exists(temporary):
                os.unlink(temporary)
        manifest["files"][file] = {"size": target.stat().st_size, "sha256": digest(target)}
    manifest["fingerprint"] = hashlib.sha256(json.dumps(manifest, sort_keys=True).encode()).hexdigest()
    temporary = directory / "manifest.json.new"
    temporary.write_text(json.dumps(manifest, indent=2))
    temporary.chmod(0o644)
    os.replace(temporary, directory / "manifest.json")
    publish_tree(directory)
    return manifest

if __name__ == "__main__":
    parser = argparse.ArgumentParser()
    parser.add_argument("name", choices=MODELS)
    parser.add_argument("--accept-insightface-license", action="store_true")
    parser.add_argument("--accept-subject-license", action="store_true")
    args = parser.parse_args()
    print(json.dumps(install(args.name, args.accept_insightface_license, args.accept_subject_license), indent=2))
