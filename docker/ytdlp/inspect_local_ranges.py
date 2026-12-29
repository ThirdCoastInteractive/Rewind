"""Print a scoped local-ranges descriptor from an explicit yt-dlp info JSON."""
from __future__ import annotations

import argparse
import json
import sys
from pathlib import Path

try:
    from yt_dlp.downloader.segment_capture import _rendition_id, _safe_session_id
except ImportError as exc:  # installed package API is required for exact identity logic
    raise SystemExit('run with the Rewind pinned yt-dlp Python: ' + str(exc))


def descriptor_entry(info_path: Path, source: Path) -> dict:
    info = json.loads(info_path.read_text(encoding='utf-8'))
    if not isinstance(info, dict):
        raise ValueError('info JSON must contain one media object')
    playlist_url = info.get('url')
    if not isinstance(playlist_url, str) or not playlist_url.startswith(('http://', 'https://')):
        raise ValueError('info JSON has no explicit selected format URL; refusing to guess a rendition')
    if not source.is_absolute():
        raise ValueError('--source must be an absolute path')
    return {
        'session_id': _safe_session_id(info),
        'rendition_id': _rendition_id(info, playlist_url),
        'sources': [str(source)],
    }


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--info', required=True, type=Path, help='explicit yt-dlp .info.json file')
    parser.add_argument('--source', required=True, type=Path, help='absolute local MPEG-TS candidate')
    args = parser.parse_args()
    try:
        entry = descriptor_entry(args.info, args.source)
    except (OSError, ValueError, KeyError) as exc:
        print(f'inspect-local-ranges: {exc}', file=sys.stderr)
        return 2
    print(json.dumps({'version': 1, 'captures': [entry]}, indent=2))
    return 0


if __name__ == '__main__':
    raise SystemExit(main())
