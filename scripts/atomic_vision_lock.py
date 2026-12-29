#!/usr/bin/env python3
"""Generate the vision lock without truncating the current lock on failure."""

import os
from pathlib import Path
import re
import subprocess
import tempfile


ROOT = Path(__file__).resolve().parents[1]
TARGET = ROOT / "services" / "vision" / "requirements.lock"


def lock_commands():
    compose = ["docker", "compose", "-f", "docker-compose.integration.yml"]
    return (
        compose + ["build", "vision-lockgen"],
        compose + ["run", "--rm", "--no-deps", "vision-lockgen", "pip", "freeze",
        "--exclude", "onnxruntime", "--exclude", "onnxruntime-gpu",
        ],
    )


def write_lock(output: bytes, target: Path = TARGET) -> None:
    lines = [line.strip() for line in output.decode("utf-8").splitlines() if line.strip()]
    if not lines or any(not re.fullmatch(r"[A-Za-z0-9][A-Za-z0-9._-]*==[^=\s]+", line) for line in lines):
        raise RuntimeError("vision lock generator returned non-requirement output")
    if not any(line.lower() == "insightface==0.7.3" for line in lines):
        raise RuntimeError("generated vision lock is missing pinned insightface==0.7.3")
    data = ("\n".join(lines) + "\n").encode("utf-8")


    fd, temporary = tempfile.mkstemp(prefix="requirements.lock.", suffix=".tmp", dir=target.parent)
    try:
        with os.fdopen(fd, "wb") as output:
            output.write(data)
            output.flush()
            os.fsync(output.fileno())
        os.replace(temporary, target)
    finally:
        if os.path.exists(temporary):
            os.unlink(temporary)


def generate(run=subprocess.run, target: Path = TARGET) -> int:
    build, freeze = lock_commands()
    result = run(build, cwd=ROOT, check=False)
    if result.returncode:
        return result.returncode
    result = run(freeze, cwd=ROOT, stdout=subprocess.PIPE, check=False)
    if result.returncode:
        return result.returncode
    write_lock(result.stdout, target)
    return 0


def main() -> int:
    return generate()


if __name__ == "__main__":
    raise SystemExit(main())
