"""Render the published Compose files without pulling images or starting Docker."""
import json
import os
from pathlib import Path
import subprocess
import tempfile


ROOT = Path(__file__).resolve().parents[1]
REGISTRY = "ghcr.io/thirdcoastinteractive"


def check(compose, version, suffix):
    # Test selection from the user's .env, independent of the checkout and shell.
    env = os.environ.copy()
    for key in ("ML_IMAGE_SUFFIX", "REWIND_VERSION", "ML_RUNTIME", "WHISPER_DEVICE",
                "VISION_DEVICE", "TEXTCLS_DEVICE", "OLLAMA_LLM_LIBRARY", "COMPOSE_FILE"):
        env.pop(key, None)
    for key in ("POSTGRES_PASSWORD", "ENCRYPTION_KEY", "SESSION_SECRET",
                "DIARIZE_TOKEN", "VISION_TOKEN", "AUDIO_EVENTS_TOKEN"):
        env[key] = "fixture-" + key
    with tempfile.TemporaryDirectory() as tmp:
        settings = Path(tmp) / ".env"
        text = (ROOT / ".env.example").read_text(encoding="utf-8")
        if version:
            text += f"\nREWIND_VERSION={version}\n"
        if suffix:
            text += f"\nML_IMAGE_SUFFIX={suffix}\n"
        settings.write_text(text, encoding="utf-8")
        raw = subprocess.check_output([
            "docker", "compose", "--env-file", str(settings), "-f", compose,
            "config", "--format", "json",
        ], cwd=ROOT, env=env)
    services = json.loads(raw)["services"]
    tag = version or "latest"
    assert services["rewind"]["image"] == f"{REGISTRY}/rewind:{tag}"
    assert services["postgres"]["image"] == f"{REGISTRY}/rewind-postgres-vector:{tag}"
    for name in ("rewind-ml", "vision-model-storage"):
        assert services[name]["image"] == f"{REGISTRY}/rewind-ml:{tag}{suffix}", name
    device = "cuda" if suffix else "cpu"
    worker = services["rewind-ml"]["environment"]
    assert worker["ML_RUNTIME"] == f"runtime-{device}"
    for key in ("WHISPER_DEVICE", "VISION_DEVICE", "TEXTCLS_DEVICE"):
        assert worker[key] == device, key
    for name, service in services.items():
        reservations = service.get("deploy", {}).get("resources", {}).get("reservations", {})
        devices = reservations.get("devices", [])
        if suffix and name == "rewind-ml":
            assert len(devices) == 1 and devices[0]["driver"] == "nvidia"
            assert "gpu" in devices[0]["capabilities"]
        else:
            assert not devices and not service.get("gpus"), name
    print(f"{compose} {tag}{suffix} passed")


if __name__ == "__main__":
    for filename in ("docker-compose.yml", "docker-compose.example.yml"):
        for pin in ("", "1.2.3"):
            for variant in ("", "-cuda"):
                check(filename, pin, variant)
