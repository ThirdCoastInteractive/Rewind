"""Check the actual installation ZIP before publishing a release."""
import argparse
import io
from pathlib import Path
import posixpath
import re
import subprocess
import zipfile


SKILLS = {"clip", "longform", "shortform", "youtube-review",
          "timeline-and-calendar", "review", "setup"}
REFERENCES = {
    "rewind-clip/references/audio-review.md",
    "rewind-clip/references/titles-and-covers.md",
    "rewind-clip/references/mcp-tools.md",
    "rewind-longform/references/episode-coverage.md",
}
LAUNCH = {
    ".env.example", "docker-compose.yml", "docker-compose.gpu.yml", "hwaccel.ml.yml", "Start Rewind.cmd",
    "scripts/start-rewind.sh", "scripts/start-rewind.ps1",
    "scripts/rewind-maintenance.ps1",
    "docs/getting-started.md", "docs/editorial-migration.md", "docs/mcp.md", "docs/youtube-upload-recovery.md",
    "docs/clipping.md", "docs/editorial-routes.md", "docs/editorial-verification.md",
    "docs/models.md", "docs/installation-verification.md", "scripts/test-ml-compose.py",
    "scripts/test-linux-install.sh", "scripts/test-desktop-install.ps1",
}


def check(files, read):
    missing = LAUNCH - files
    if missing:
        raise SystemExit(f"Missing installation files: {sorted(missing)}")
    expected = {f".agents/skills/rewind-{s}/SKILL.md" for s in SKILLS}
    expected.update(f".agents/skills/{p}" for p in REFERENCES)
    skills = {p for p in files if p.startswith(".agents/skills/")}
    if skills != expected:
        raise SystemExit(f"Public skill inventory differs: {sorted(skills ^ expected)}")
    finder = read(".agents/skills/rewind-clip/references/mcp-tools.md").decode("utf-8")
    inventory = read("docs/editorial-routes.md").decode("utf-8")
    for op in ("get_review_audio_batch", "preview_project_contact_sheet",
               "get_project_preview", "cancel_project_preview", "record_validation_evidence"):
        group = "validation" if op == "record_validation_evidence" else "edits"
        route = f"POST /api/v1/{group}/{op}"
        if f"**`{op}`**" not in finder or route not in finder or route not in inventory:
            raise SystemExit(f"Missing editorial tool or HTTP route: {op}")
    for op in ("get_model_workspace", "scan_processing_hardware", "benchmark_model", "install_model", "assign_processing_model"):
        route = f"POST /api/v1/models/{op}"
        if f"**`{op}`**" not in finder or route not in finder or route not in inventory:
            raise SystemExit(f"Missing processing tool or HTTP route: {op}")
    for path in skills:
        # Git for Windows can export markdown with CRLF in a local ZIP.
        # Only the Unix launchers below require a specific line ending.
        text = read(path).decode("utf-8").replace("\r\n", "\n")
        if path.endswith("/SKILL.md") and not text.startswith("---\nname: " + path.split("/")[-2] + "\n"):
            raise SystemExit(f"Incorrect skill metadata: {path}")
        for target in re.findall(r"\]\(([^)\s]+)\)", text):
            if "://" in target or target.startswith("#"):
                continue
            link = posixpath.normpath(posixpath.join(posixpath.dirname(path), target.split("#")[0]))
            if link not in files:
                raise SystemExit(f"Broken skill link: {path} -> {target}")
    for path in ("scripts/start-rewind.sh", "scripts/test-linux-install.sh"):
        if b"\r" in read(path):
            raise SystemExit(f"Expected Unix line endings: {path}")


if __name__ == "__main__":
    parser = argparse.ArgumentParser()
    parser.add_argument("--commit", help="Read a public commit using git archive")
    args = parser.parse_args()
    if args.commit:
        raw = subprocess.check_output(["git", "archive", "--format=zip", args.commit])
        with zipfile.ZipFile(io.BytesIO(raw)) as package:
            files = {p for p in package.namelist() if not p.endswith("/")}
            for p in files:
                if p == ".env" or p.startswith(("bin/", ".grok/", ".codex/")) or p.endswith((".rwb", "rewind.key")):
                    raise SystemExit(f"Private installation data present: {p}")
            check(files, package.read)
    else:
        root = Path(__file__).resolve().parents[1]
        files = {p for p in LAUNCH if (root / p).is_file()}
        files.update(p.relative_to(root).as_posix() for p in (root / ".agents/skills").rglob("*") if p.is_file())
        check(files, lambda p: (root / p).read_bytes())
    print("Installation files, public skills and linked references checked.")
