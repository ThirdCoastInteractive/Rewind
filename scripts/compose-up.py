"""Build and start the source-build stack in docker-compose.dev.yml.

`make up` is the local workflow. Docker's layer cache decides which image
steps rerun. People installing Rewind run `docker compose up -d` and pull
published images instead.

Pass --service rewind to build and start only the web image, or --no-build to
start what is already built.
"""
from __future__ import annotations

import argparse
import os
import secrets
import subprocess
import sys
from pathlib import Path


ROOT = Path(__file__).resolve().parent.parent
SERVICES = ("postgres", "rewind", "rewind-ml")

HOST_DIRS = [
    "bin/runtime",
    "bin/models/whisper",
    "bin/models/ollama",
    "bin/models/gguf",
    "bin/model-catalog",
    "bin/model-secrets",
    "bin/models/vision",
    "bin/models/diarize",
    "bin/models/audio_events",
    "bin/dev/clickstack/data",
    "bin/dev/clickstack/logs",
    "bin/spool",
    "bin/exports",
]


def load_dotenv(path: Path) -> dict[str, str]:
    values: dict[str, str] = {}
    if not path.is_file():
        return values
    for raw in path.read_text(encoding="utf-8").splitlines():
        line = raw.strip()
        if not line or line.startswith("#") or "=" not in line:
            continue
        key, value = line.split("=", 1)
        values[key.strip()] = value.strip().strip('"').strip("'")
    return values


def merged_env() -> dict[str, str]:
    env = load_dotenv(ROOT / ".env")
    env.update({k: v for k, v in os.environ.items() if v})
    return env


def wants_gpu(env: dict[str, str]) -> bool:
    runtime = env.get("ML_RUNTIME", "").lower()
    device = env.get("WHISPER_DEVICE", env.get("VISION_DEVICE", "")).lower()
    return "cuda" in runtime or "rocm" in runtime or device in {"cuda", "rocm"}


def compose_env() -> dict[str, str]:
    env = os.environ.copy()
    env.setdefault("BUILDX_BUILDER", "rewind")
    merged = merged_env()
    # The GPU overlay no longer selects a Dockerfile target. The dev compose
    # file interpolates ML_RUNTIME, so a CUDA device still builds runtime-cuda.
    if wants_gpu(merged):
        runtime = merged.get("ML_RUNTIME", "").lower()
        if "rocm" not in runtime and runtime != "runtime-cuda":
            env["ML_RUNTIME"] = "runtime-cuda"
    if env.get("COMPOSE_FILE"):
        return env
    dev = ROOT / "docker-compose.dev.yml"
    if not dev.is_file():
        print("docker-compose.dev.yml is missing.", file=sys.stderr)
        print("make up builds from source. Install published images with: docker compose up -d", file=sys.stderr)
        raise SystemExit(1)
    files = ["docker-compose.dev.yml"]
    observability = ROOT / "docker-compose.observability.yml"
    if observability.is_file():
        files.append(observability.name)
    if wants_gpu(merged):
        files.append("docker-compose.gpu.yml")
    override = ROOT / "docker-compose.override.yml"
    if override.is_file() and override.name not in files:
        files.append(override.name)
    env["COMPOSE_FILE"] = os.pathsep.join(files)
    return env


def compose(args: list[str], env: dict[str, str], check: bool = True) -> subprocess.CompletedProcess:
    cmd = ["docker", "compose", *args]
    print("+", " ".join(cmd), flush=True)
    return subprocess.run(cmd, cwd=ROOT, env=env, check=check)


def ensure_host_dirs() -> None:
    for rel in HOST_DIRS:
        (ROOT / rel).mkdir(parents=True, exist_ok=True)


def ensure_clickstack_secrets() -> None:
    """Persist local ClickStack ingestion and session secrets in the ignored .env file."""
    env_path = ROOT / ".env"
    merged = merged_env()
    missing = {
        name: secrets.token_hex(32)
        for name in ("CLICKSTACK_API_KEY", "CLICKSTACK_SESSION_SECRET")
        if not merged.get(name, "").strip()
    }
    if not missing:
        return

    with env_path.open("a", encoding="utf-8", newline="\n") as env_file:
        if env_path.stat().st_size:
            env_file.write("\n")
        env_file.write("# Local ClickStack secrets (created by make up).\n")
        for name, value in missing.items():
            env_file.write(f"{name}={value}\n")
    print("Created missing local ClickStack secrets in .env.", flush=True)


def build_targets(args: argparse.Namespace) -> list[str]:
    if args.no_build:
        return []
    if args.service:
        return [args.service]
    if args.force and not args.rebuild:
        return list(dict.fromkeys(args.force))
    return list(SERVICES)


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--rebuild", action="store_true", help="build every service; Docker cache still applies")
    parser.add_argument("--force", action="append", default=[], metavar="SERVICE", choices=SERVICES,
                        help="build and start only this service (repeatable)")
    parser.add_argument("--no-build", action="store_true", help="never build, just start")
    parser.add_argument("--dry-run", action="store_true", help="print the build decision and exit")
    parser.add_argument("--build-only", action="store_true", help="build images without restarting services")
    parser.add_argument("--service", choices=SERVICES, help="build and start only this service, without dependencies")
    args = parser.parse_args()

    os.chdir(ROOT)
    if (ROOT / "docker-compose.observability.yml").is_file():
        ensure_clickstack_secrets()
    env = compose_env()
    ensure_host_dirs()
    print(f"compose files: {env.get('COMPOSE_FILE', 'docker-compose.yml')}", flush=True)

    targets = build_targets(args)
    if args.dry_run:
        print("build:", ", ".join(targets) or "(none)", flush=True)
        return 0
    if targets:
        compose(["build", *targets], env)
    if args.build_only:
        return 0

    if args.service:
        services = [args.service]
        if args.service == "rewind":
            services.append("clickstack")
        command = ["up", "-d", "--no-deps", *services]
    elif len(args.force) == 1 and not args.rebuild:
        services = [args.force[0]]
        if args.force[0] == "rewind":
            services.append("clickstack")
        command = ["up", "-d", "--no-deps", *services]
    else:
        command = ["up", "-d", "--remove-orphans"]
    if "--no-deps" in command and "rewind-ml" in command:
        compose(["run", "--rm", "--no-deps", "vision-model-storage"], env)
    compose(command, env)
    return 0


if __name__ == "__main__":
    try:
        raise SystemExit(main())
    except subprocess.CalledProcessError as err:
        raise SystemExit(err.returncode) from err
