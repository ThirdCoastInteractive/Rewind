"""Run pinned yt-dlp segment-capture tests in an isolated disposable container."""

from __future__ import annotations

import json
import subprocess
import sys
from pathlib import Path


ROOT = Path(__file__).resolve().parents[1]
SOURCE = ROOT / 'docker' / 'ytdlp'


def run(command: list[str], *, capture: bool = False) -> subprocess.CompletedProcess[str]:
    return subprocess.run(command, cwd=ROOT, text=True, check=True, capture_output=capture)


def main() -> int:
    image_result = run(['docker', 'compose', '-f', 'docker-compose.dev.yml', 'config', '--format', 'json'], capture=True)
    config = json.loads(image_result.stdout)
    image = config['services']['rewind'].get('image') or f'{config["name"]}-rewind'

    script = r"""set -eu
package_dir="$(/opt/ytdlp/bin/python -c 'import pathlib, yt_dlp; print(pathlib.Path(yt_dlp.__file__).parent)')"
site_dir="$(dirname "$package_dir")"
/opt/ytdlp/bin/python -c 'import importlib.metadata as m, json, pathlib, urllib.request, yt_dlp; expected = pathlib.Path("/tmp/ytdlp-tests/revision.txt").read_text().strip(); direct = json.loads(m.distribution("yt-dlp").read_text("direct_url.json")); assert direct.get("vcs_info", {}).get("commit_id") == expected, "image yt-dlp revision does not match mounted revision"; source = urllib.request.urlopen(f"https://raw.githubusercontent.com/yt-dlp/yt-dlp/{expected}/yt_dlp/extractor/kick.py", timeout=30).read(); assert source.startswith(b"import "), "pinned Kick source is empty or unexpected"; (pathlib.Path(yt_dlp.__file__).parent / "extractor" / "kick.py").write_bytes(source)'
if [ -d "$package_dir/extractor/__pycache__" ]; then
    find "$package_dir/extractor/__pycache__" -name 'kick*.pyc' -delete
fi
git -C "$site_dir" apply --check --include=yt_dlp/extractor/kick.py /tmp/ytdlp-tests/rewind.patch
git -C "$site_dir" apply --include=yt_dlp/extractor/kick.py /tmp/ytdlp-tests/rewind.patch
/opt/ytdlp/bin/python /tmp/ytdlp-tests/install_segment_capture.py --package-dir "$package_dir" --source-dir /tmp/ytdlp-tests
/opt/ytdlp/bin/python /tmp/ytdlp-tests/install_segment_capture.py --package-dir "$package_dir" --source-dir /tmp/ytdlp-tests
/opt/ytdlp/bin/python /tmp/ytdlp-tests/test_patched_extractors.py
/opt/ytdlp/bin/python /tmp/ytdlp-tests/test_fourthwall.py
/opt/ytdlp/bin/python /tmp/ytdlp-tests/test_segment_dispatch.py
/opt/ytdlp/bin/python /tmp/ytdlp-tests/test_segment_manifest.py
/opt/ytdlp/bin/python /tmp/ytdlp-tests/test_segment_capture.py
/opt/ytdlp/bin/python /tmp/ytdlp-tests/test_local_ranges.py
/opt/ytdlp/bin/python /tmp/ytdlp-tests/test_local_reuse_integration.py
"""
    command = [
        'docker', 'run', '--rm', '--user', 'root',
        '--mount', f'type=bind,source={SOURCE.resolve()},target=/tmp/ytdlp-tests,readonly',
        '--entrypoint', 'sh', image, '-ec', script,
    ]
    run(command)
    return 0


if __name__ == '__main__':
    raise SystemExit(main())
