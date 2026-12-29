"""Install Rewind's segment downloader into the pinned yt-dlp source tree."""

from __future__ import annotations

import argparse
import shutil
from pathlib import Path


DISPATCH_MARKER = "# Rewind segment capture dispatch"
LIVE_DISPATCH = (
    "    if os.environ.get('REWIND_SEGMENT_CACHE', '').strip() "
    "and protocol in ('m3u8', 'm3u8_native') and info_dict.get('is_live') is True:\n"
    "        from .segment_capture import SegmentCaptureFD\n"
    "        return SegmentCaptureFD\n"
)
OLD_DISPATCH = (
    "    if os.environ.get('REWIND_SEGMENT_CACHE', '').strip() "
    "and protocol in ('m3u8', 'm3u8_native'):\n"
    "        from .segment_capture import SegmentCaptureFD\n"
    "        return SegmentCaptureFD\n"
)
REPLAY_DISPATCH = (
    "    if os.environ.get('REWIND_SEGMENT_CACHE', '').strip() and protocol == 'm3u8_native' "
    "and info_dict.get('extractor_key') == 'KickVOD' and info_dict.get('ext') == 'mp4':\n"
    "        from .segment_capture import KickVODFD\n"
    "        return KickVODFD\n"
)


def install(package_dir: Path, source_dir: Path) -> None:
    downloader_dir = package_dir / 'downloader'
    init_path = downloader_dir / '__init__.py'
    kick_path = package_dir / 'extractor' / 'kick.py'
    if not init_path.is_file() or not kick_path.is_file():
        raise RuntimeError(f'not a yt-dlp source package: {package_dir}')

    shutil.copy2(source_dir / 'segment_capture.py', downloader_dir / 'segment_capture.py')
    shutil.copy2(source_dir / 'segment_manifest.py', downloader_dir / 'segment_manifest.py')
    shutil.copy2(source_dir / 'local_ranges.py', downloader_dir / 'local_ranges.py')

    source = init_path.read_text(encoding='utf-8')
    if DISPATCH_MARKER not in source:
        imports = 'from ..utils import NO_DEFAULT, determine_protocol\n'
        if source.count(imports) != 1:
            raise RuntimeError('pinned downloader import anchor changed')
        source = source.replace(imports, f'import os\n\n{imports}', 1)
        function = "def _get_suitable_downloader(info_dict, protocol, params, default):\n    \"\"\"Get the downloader class that can handle the info dict.\"\"\"\n"
        if source.count(function) != 1:
            raise RuntimeError('pinned downloader selection anchor changed')
        dispatch = function + f"    {DISPATCH_MARKER}\n" + LIVE_DISPATCH + REPLAY_DISPATCH
        source = source.replace(function, dispatch, 1)
        init_path.write_text(source, encoding='utf-8')
    elif OLD_DISPATCH in source:
        init_path.write_text(source.replace(OLD_DISPATCH, LIVE_DISPATCH + REPLAY_DISPATCH, 1), encoding='utf-8')
    elif LIVE_DISPATCH not in source:
        raise RuntimeError('segment dispatch marker exists but the live condition could not be updated')
    elif REPLAY_DISPATCH not in source:
        init_path.write_text(source.replace(LIVE_DISPATCH, LIVE_DISPATCH + REPLAY_DISPATCH, 1), encoding='utf-8')

    kick = kick_path.read_text(encoding='utf-8')
    if "info['rewind_capture_id'] = video_id" not in kick:
        live_anchor = "        subs = self._live_chat_subtitles(\n            info.get('id') or channel,"
        if kick.count(live_anchor) != 1 or kick.count("video_id = self._live_video_id(response, channel)") != 1:
            raise RuntimeError('pinned Kick live identity anchors changed')
        kick = kick.replace(live_anchor, "        if video_id:\n            info['rewind_capture_id'] = video_id\n" + live_anchor, 1)
        vod_anchor = "        # An open DVR is the growing from-start playlist."
        if kick.count(vod_anchor) != 1 or "info = {\n            'id': video_id," not in kick:
            raise RuntimeError('pinned Kick VOD identity anchors changed')
        kick = kick.replace(vod_anchor, "        info['rewind_capture_id'] = video_id\n" + vod_anchor, 1)
        kick_path.write_text(kick, encoding='utf-8')


def main() -> None:
    parser = argparse.ArgumentParser()
    parser.add_argument('--package-dir', type=Path, required=True, help='path to yt_dlp package directory')
    parser.add_argument('--source-dir', type=Path, default=Path(__file__).resolve().parent)
    args = parser.parse_args()
    install(args.package_dir, args.source_dir)


if __name__ == '__main__':
    main()
