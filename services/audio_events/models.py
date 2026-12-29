"""Explicitly installed, version-pinned YAMNet model management."""
import hashlib
import json
import os
from pathlib import Path
import shutil
import tempfile
import urllib.request

MODEL = "yamnet"
REVISION = "google-yamnet-1"
MODEL_URL = "https://tfhub.dev/google/yamnet/1?tf-hub-format=compressed"
LICENSE = "Apache-2.0"
RECIPE = "yamnet-audioset-reactions-v1"
ROOT = Path(os.environ.get("AUDIO_EVENTS_MODEL_DIR", "/models/audio_events")).resolve()
MODEL_DIR = ROOT / MODEL
VERIFIED = {}


class ModelUnavailable(Exception):
    pass


def _sha(path):
    digest = hashlib.sha256()
    with path.open("rb") as source:
        for block in iter(lambda: source.read(1024 * 1024), b""):
            digest.update(block)
    return digest.hexdigest()


def _manifest_for(directory, verify=True):
    try:
        manifest = json.loads((directory / "manifest.json").read_text())
        fingerprint = manifest.pop("fingerprint")
        if hashlib.sha256(json.dumps(manifest, sort_keys=True).encode()).hexdigest() != fingerprint:
            raise ValueError("manifest fingerprint mismatch")
        if manifest.get("revision") != REVISION or manifest.get("recipe") != RECIPE:
            raise ValueError("model revision or recipe mismatch")
        for relative, expected in manifest["files"].items():
            path = (directory / relative).resolve()
            if directory.resolve() not in path.parents or not path.is_file() or path.stat().st_size != expected["size"]:
                raise ValueError(f"missing or incomplete model file {relative}")
            stamps = (path.stat().st_size, path.stat().st_mtime_ns)
            cached = VERIFIED.get((fingerprint, relative)) == stamps
            if (verify or not cached) and _sha(path) != expected["sha256"]:
                raise ValueError(f"checksum mismatch {relative}")
            VERIFIED[(fingerprint, relative)] = stamps
        manifest["fingerprint"] = fingerprint
        return manifest
    except (OSError, ValueError, KeyError, TypeError) as exc:
        raise ModelUnavailable(f"waiting_model: {exc}") from exc


def installed(verify=False):
    return _manifest_for(MODEL_DIR, verify=verify)


def install():
    ROOT.mkdir(parents=True, exist_ok=True)
    staging = Path(tempfile.mkdtemp(prefix=".yamnet-install-", dir=ROOT))
    archive = staging / "model.tar.gz"
    unpacked = staging / "unpacked"
    unpacked.mkdir()
    try:
        request = urllib.request.Request(MODEL_URL, headers={"User-Agent": "Rewind-audio-events/1"})
        with urllib.request.urlopen(request, timeout=300) as source, archive.open("wb") as out:
            shutil.copyfileobj(source, out, length=1024 * 1024)
        import tarfile
        with tarfile.open(archive, "r:gz") as tar:
            for member in tar.getmembers():
                target = (unpacked / member.name).resolve()
                if unpacked.resolve() not in target.parents and target != unpacked.resolve():
                    raise ModelUnavailable("model archive contains an unsafe path")
                if not (member.isfile() or member.isdir()):
                    raise ModelUnavailable("model archive contains an unsupported entry")
            tar.extractall(unpacked)
        files = {}
        for path in sorted(p for p in unpacked.rglob("*") if p.is_file()):
            relative = path.relative_to(unpacked).as_posix()
            files[relative] = {"size": path.stat().st_size, "sha256": _sha(path)}
        if not files or not (unpacked / "saved_model.pb").is_file():
            raise ModelUnavailable("YAMNet archive is missing saved_model.pb")
        manifest = {"name": MODEL, "revision": REVISION, "recipe": RECIPE, "license": LICENSE, "kind": "audio-events", "source": MODEL_URL, "files": files}
        manifest["fingerprint"] = hashlib.sha256(json.dumps(manifest, sort_keys=True).encode()).hexdigest()
        (unpacked / "manifest.json").write_text(json.dumps(manifest, sort_keys=True, indent=2))
        backup = ROOT / ".yamnet-old"
        if backup.exists():
            shutil.rmtree(backup)
        if MODEL_DIR.exists():
            os.replace(MODEL_DIR, backup)
        os.replace(unpacked, MODEL_DIR)
        if backup.exists():
            shutil.rmtree(backup)
        VERIFIED.clear()
        return installed(verify=True)
    finally:
        shutil.rmtree(staging, ignore_errors=True)
