"""Persistent, gap-aware HLS segment capture for Rewind downloads.

The downloader supports MPEG-TS and simple fMP4 HLS with identity AES-128.
It uses yt-dlp's configured networking stack so extractor headers and cookies
continue to apply to refreshed playlists and segment requests.
"""

from __future__ import annotations

import hashlib
import json
import math
import os
import re
import stat
import time
import contextlib
from pathlib import Path
from urllib.parse import urljoin, urlsplit, urlunsplit

from yt_dlp.downloader.common import FileDownloader
from yt_dlp.downloader.hls import HlsFD
from yt_dlp.networking import Request
from yt_dlp.utils import DownloadError
from yt_dlp.aes import aes_cbc_decrypt_bytes, unpad_pkcs7

try:
    from .segment_manifest import ManifestConflict, SegmentManifest, SegmentRecord
    from .local_ranges import LocalRangeError, load_config as load_local_range_config, reuse_missing
except ImportError:  # standalone offline fixture execution
    from segment_manifest import ManifestConflict, SegmentManifest, SegmentRecord
    from local_ranges import LocalRangeError, load_config as load_local_range_config, reuse_missing


class UnsupportedPlaylist(ValueError):
    """Raised when an HLS playlist cannot be captured without risking corruption."""


def _preflight_local_ranges(config_path, session, rendition, temp_name, filename):
    sources = []
    if config_path and os.path.lexists(config_path):
        if not stat.S_ISREG(os.lstat(config_path).st_mode):
            raise LocalRangeError('REWIND_LOCAL_RANGES must name a regular non-symlink file')
        sources = load_local_range_config(config_path, session, rendition)
    for source in sources:
        try:
            source_path = source.resolve(strict=True)
        except OSError as exc:
            raise LocalRangeError(f'configured local source is unavailable: {source}: {exc}') from exc
        for target in (temp_name, filename):
            if os.path.normcase(os.path.abspath(source_path)) == os.path.normcase(os.path.abspath(target)):
                raise LocalRangeError(f'local source collides with capture output: {source_path}')
            if os.path.lexists(target):
                try:
                    if os.path.samefile(source_path, target):
                        raise LocalRangeError(f'local source collides with capture output: {source_path}')
                except OSError:
                    pass
    if os.path.lexists(temp_name):
        mode = os.lstat(temp_name).st_mode
        if not stat.S_ISREG(mode):
            raise LocalRangeError(f'refusing to replace non-regular capture output: {temp_name}')
    return sources


def _capture_receipt_for_resume(temp_name, cache, session, rendition):
    receipt_path = os.path.join(os.path.dirname(temp_name), 'rewind-segment-capture.receipt')
    if not os.path.lexists(receipt_path):
        raise LocalRangeError(f'cannot resume existing capture output without its receipt: {temp_name}')
    mode = os.lstat(receipt_path).st_mode
    if not stat.S_ISREG(mode):
        raise LocalRangeError(f'refusing to read non-regular capture receipt: {receipt_path}')
    try:
        with open(receipt_path, 'r', encoding='utf-8') as stream:
            receipt = json.load(stream)
    except (OSError, ValueError) as exc:
        raise LocalRangeError(f'cannot read capture resume receipt: {exc}') from exc
    if not isinstance(receipt, dict):
        raise LocalRangeError('capture resume receipt is not an object')
    expected_cache = os.path.normcase(os.path.abspath(str(cache.directory.resolve())))
    try:
        receipt_cache = os.path.normcase(os.path.abspath(receipt['cache_directory']))
    except (KeyError, TypeError):
        receipt_cache = ''
    if (receipt.get('version') != 1 or receipt_cache != expected_cache or
            receipt.get('session_id') != session or receipt.get('rendition_id') != rendition or
            receipt.get('output_name') != os.path.basename(temp_name) or
            receipt.get('state') not in ('active', 'closed')):
        raise LocalRangeError('capture receipt does not match the existing output, cache, session, and rendition')
    count = receipt.get('published_count')
    if not isinstance(count, int) or isinstance(count, bool) or count < 0:
        raise LocalRangeError('capture receipt has an invalid published fragment count')
    st = os.stat(temp_name)
    # Older receipt versions were atomically installed after output fsync.
    # For these check the generation order and exact length below.
    unchanged = (receipt['output_stamp'] == [st.st_size, st.st_mtime_ns, st.st_ino]
                 if 'output_stamp' in receipt else st.st_mtime_ns <= os.stat(receipt_path).st_mtime_ns)
    return count, unchanged


def _compare_existing_prefix(temp_name, prefix, map_bytes, receipt_count, unchanged):
    """Verify an existing .part is exactly a map plus complete cached segments."""
    if os.path.islink(temp_name) or not stat.S_ISREG(os.lstat(temp_name).st_mode):
        raise LocalRangeError(f'refusing to resume non-regular capture output: {temp_name}')
    size = os.path.getsize(temp_name)
    boundaries = [len(map_bytes)]
    for entry in prefix:
        entry_size = entry.get('size')
        if not isinstance(entry_size, int) or entry_size <= 0:
            raise LocalRangeError('cached segment has an invalid size during capture resume')
        boundaries.append(boundaries[-1] + entry_size)
    try:
        count = boundaries.index(size)
    except ValueError as exc:
        raise LocalRangeError('existing capture output ends inside a segment or beyond the verified cache prefix; preserved without modification') from exc
    if receipt_count > count:
        raise LocalRangeError('capture receipt is ahead of the existing output; preserved without modification')

    def compare_bytes(stream, expected, label):
        offset = 0
        while offset < len(expected):
            chunk = stream.read(min(1024 * 1024, len(expected) - offset))
            if not chunk or chunk != expected[offset:offset + len(chunk)]:
                raise LocalRangeError(f'existing capture output does not match verified {label}; preserved without modification')
            offset += len(chunk)

    try:
        with open(temp_name, 'rb') as stream:
            compare_bytes(stream, map_bytes, 'HLS initialization map')
            for i, entry in enumerate(prefix[:count]):
                blob_name = entry.get('blob')
                if not isinstance(blob_name, str) or not re.fullmatch(r'segments/[0-9a-f]{64}\.bin', blob_name):
                    raise LocalRangeError('cached segment has an unsafe blob path during capture resume')
                # An unchanged committed file only needs boundary checks.
                # A changed file or unacknowledged tail gets a full check.
                if unchanged and receipt_count == count and 0 < i < count - 1:
                    stream.seek(entry['size'], os.SEEK_CUR)
                    continue
                digest = hashlib.sha256()
                remaining = entry['size']
                while remaining:
                    chunk = stream.read(min(remaining, 4 * 1024 * 1024))
                    if not chunk:
                        raise LocalRangeError('unexpected end of capture during resume')
                    digest.update(chunk)
                    remaining -= len(chunk)
                if digest.hexdigest() != entry.get('sha256') or blob_name != f'segments/{digest.hexdigest()}.bin':
                    raise LocalRangeError('existing capture output does not match verified cached segment; preserved without modification')
            if stream.read(1):
                raise LocalRangeError('existing capture output has an unverified tail; preserved without modification')
    except OSError as exc:
        raise LocalRangeError(f'cannot verify existing capture output: {exc}') from exc
    return count


def _open_capture_append(path):
    if os.path.islink(path) or not stat.S_ISREG(os.lstat(path).st_mode):
        raise LocalRangeError(f'refusing to append to non-regular capture output: {path}')
    flags = os.O_WRONLY | os.O_APPEND
    if hasattr(os, 'O_NOFOLLOW'):
        flags |= os.O_NOFOLLOW
    fd = os.open(path, flags)
    if not stat.S_ISREG(os.fstat(fd).st_mode):
        os.close(fd)
        raise LocalRangeError(f'refusing to append to non-regular capture output: {path}')
    return os.fdopen(fd, 'ab')


def _create_capture_output(path):
    flags = os.O_WRONLY | os.O_CREAT | os.O_EXCL
    if hasattr(os, 'O_NOFOLLOW'):
        flags |= os.O_NOFOLLOW
    fd = os.open(path, flags, 0o666)
    if not stat.S_ISREG(os.fstat(fd).st_mode):
        os.close(fd)
        raise LocalRangeError(f'refusing to create non-regular capture output: {path}')
    with os.fdopen(fd, 'wb'):
        pass


def _append_capture_bytes(path, raw):
    with _open_capture_append(path) as stream:
        stream.write(raw)
        stream.flush()
        os.fsync(stream.fileno())


def _attrs(raw: str) -> dict[str, str]:
    result = {}
    for match in re.finditer(r'([A-Z0-9-]+)=("(?:[^"\\]|\\.)*"|[^,]*)', raw):
        value = match.group(2).strip()
        result[match.group(1)] = value[1:-1] if value.startswith('"') else value
    return result


def _safe_session_id(info: dict) -> str:
    """Build stable capture scope without signed query strings."""
    extractor = str(info.get('extractor_key') or info.get('extractor') or 'unknown')
    video_id = str(info.get('id') or '')
    capture_id = str(info.get('rewind_capture_id') or '')
    if capture_id:
        provider = 'kick' if extractor.lower().startswith('kick') else extractor
        return f'{provider}:{capture_id}'
    if not video_id:
        raise UnsupportedPlaylist('HLS capture requires a stable media id')
    return f'{extractor}:{video_id}'


def _rendition_id(info: dict, playlist_url: str) -> str:
    parts = urlsplit(playlist_url)
    path = urlunsplit((parts.scheme.lower(), parts.netloc.lower(), parts.path, '', ''))
    fields = (info.get('format_id'), info.get('width'), info.get('height'),
              info.get('vcodec'), info.get('acodec'), info.get('language'), path)
    return '|'.join('' if value is None else str(value) for value in fields)


def _capture_origin(cache):
    try:
        return cache.origin()
    except (OSError, ValueError):
        return None


def _normalized_resource(uri: str) -> str:
    parts = urlsplit(uri)
    return urlunsplit((parts.scheme.lower(), parts.netloc.lower(), parts.path, '', ''))


def _is_kick_live_dvr_url(url: str, info: dict) -> bool:
    parts = urlsplit(url)
    extractor = str(info.get('extractor_key') or info.get('extractor') or '').lower()
    format_id = str(info.get('format_id') or '').lower()
    return bool(info.get('is_live') and extractor.startswith('kick') and
                format_id.startswith('dvr-') and
                (parts.hostname or '').lower() == 'stream.kick.com' and
                '/media/hls/' in parts.path)


def _playlist_refresh_url(url: str, info: dict, nonce: int) -> str:
    """Bypass Kick's long-lived cache for live DVR media playlists only."""
    if not _is_kick_live_dvr_url(url, info):
        return url
    parts = urlsplit(url)
    query = '&'.join(item for item in parts.query.split('&')
                     if item.partition('=')[0] != '_rewind_live')
    query = f'{query}&' if query else ''
    return urlunsplit((parts.scheme, parts.netloc, parts.path,
                       f'{query}_rewind_live={nonce}', parts.fragment))


def parse_media_playlist(text: str, playlist_url: str) -> tuple[list[SegmentRecord], dict]:
    """Parse a selected HLS media playlist and reject unsafe feature combinations."""
    if not text.lstrip().startswith('#EXTM3U'):
        raise UnsupportedPlaylist('selected HLS URL did not return a media playlist')
    seq = 0
    disc_seq = 0
    disc = 0
    duration = None
    byte_range = None
    previous_range_end: dict[str, int] = {}
    program_time = None
    init_map = None
    init_map_identity = None
    encryption = None
    decryptors = {}
    records = []
    endlist = False
    has_discontinuity = False
    target = 5.0
    for line in (line.strip() for line in text.splitlines()):
        if not line:
            continue
        if line.startswith('#EXT-X-MEDIA-SEQUENCE:'):
            seq = int(line.partition(':')[2])
        elif line.startswith('#EXT-X-DISCONTINUITY-SEQUENCE:'):
            disc_seq = int(line.partition(':')[2]); disc = disc_seq
        elif line == '#EXT-X-DISCONTINUITY':
            disc += 1
            has_discontinuity = True
        elif line.startswith('#EXT-X-TARGETDURATION:'):
            target = max(1.0, float(line.partition(':')[2]))
        elif line.startswith('#EXTINF:'):
            duration = float(line.partition(':')[2].split(',', 1)[0])
        elif line.startswith('#EXT-X-PROGRAM-DATE-TIME:'):
            program_time = line.partition(':')[2]
        elif line.startswith('#EXT-X-BYTERANGE:'):
            spec = line.partition(':')[2]
            length_s, sep, offset_s = spec.partition('@')
            byte_range = (int(offset_s) if sep else None, int(length_s))
        elif line.startswith('#EXT-X-MAP:'):
            attrs = _attrs(line.partition(':')[2])
            if not attrs.get('URI'):
                raise UnsupportedPlaylist('HLS initialization map has no URI')
            map_uri = urljoin(playlist_url, attrs['URI'])
            map_identity = (_normalized_resource(map_uri), attrs.get('BYTERANGE'))
            if init_map_identity is not None and map_identity != init_map_identity:
                raise UnsupportedPlaylist('multiple HLS initialization maps are unsupported')
            if encryption:
                raise UnsupportedPlaylist('encrypted HLS initialization maps are unsupported')
            init_map_identity = map_identity
            init_map = {'uri': map_uri, 'range': attrs.get('BYTERANGE')}
        elif line.startswith('#EXT-X-KEY:'):
            attrs = _attrs(line.partition(':')[2])
            method = attrs.get('METHOD', 'NONE')
            if method == 'NONE':
                encryption = None
            elif method == 'AES-128' and attrs.get('KEYFORMAT', 'identity') == 'identity' and attrs.get('URI'):
                key_uri = urljoin(playlist_url, attrs['URI'])
                iv_text = attrs.get('IV')
                encryption = {'uri': key_uri, 'iv': iv_text}
            else:
                raise UnsupportedPlaylist('only identity AES-128 HLS encryption is supported')
        elif line == '#EXT-X-ENDLIST':
            endlist = True
        elif line.startswith('#'):
            continue
        else:
            if duration is None:
                raise UnsupportedPlaylist('HLS segment appeared without EXTINF')
            uri = urljoin(playlist_url, line)
            resolved_range = None
            if byte_range:
                offset, length = byte_range
                if offset is None:
                    offset = previous_range_end.get(_normalized_resource(uri))
                    if offset is None:
                        raise UnsupportedPlaylist('implicit HLS byte range has no preceding range')
                resolved_range = (offset, length)
                previous_range_end[_normalized_resource(uri)] = offset + length
            key_identity = None
            init_identity = None
            if init_map:
                map_path = _normalized_resource(init_map['uri'])
                init_range = init_map.get('range')
                init_identity = {'resource_path': map_path, 'byte_range': init_range}
            if encryption:
                key_path = _normalized_resource(encryption['uri'])
                iv = int(encryption['iv'], 16).to_bytes(16, 'big') if encryption['iv'] else seq.to_bytes(16, 'big')
                key_identity = hashlib.sha256((key_path + '|' + iv.hex()).encode()).hexdigest()
                decryptors[(seq, disc)] = {'uri': encryption['uri'], 'iv': iv}
            records.append(SegmentRecord(seq, disc, duration, uri, program_time, resolved_range,
                                         key_identity, init_identity))
            seq += 1
            duration = byte_range = program_time = None
    if not records:
        raise UnsupportedPlaylist('HLS media playlist contains no complete segments')
    return records, {'endlist': endlist, 'target_duration': target, 'init_map': init_map,
                     'has_discontinuity': has_discontinuity,
                     'decryptors': decryptors}


class KickVODFD(HlsFD):
    """Bridge a linked Kick retry to its live cache without changing ordinary VOD resumes."""

    def real_download(self, filename, info_dict):
        dest = Path(filename).parent
        receipt = dest.parent / 'rewind-segment-capture.receipt'
        # The Go worker isolates a linked channel retry in <job>/recording.
        # A native fragment index counts whole TS files, never DVR byte ranges.
        tail = os.environ.get('REWIND_KICK_DVR_TAIL') == '1'
        tail_source = None
        if tail and (dest.name != 'recording' or not os.path.lexists(receipt)
                     or os.path.lexists(self.ytdl_filename(filename))):
            self.report_error('Cannot resume Kick tail without an unambiguous live checkpoint')
            return False
        if (dest.name != 'recording' or not os.path.lexists(receipt)
                or os.path.lexists(self.ytdl_filename(filename))):
            return super().real_download(filename, info_dict)
        try:
            st = receipt.lstat()
            if not stat.S_ISREG(st.st_mode) or st.st_size > 65536:
                raise ValueError('invalid live receipt')
            saved = json.loads(receipt.read_text(encoding='utf-8'))
            # Edge-only captures do not have the VOD's byte-range timeline.
            if not tail and isinstance(saved, dict) and str(saved.get('rendition_id', '')).startswith('live-'):
                return super().real_download(filename, info_dict)
            replay = self._replay_info(info_dict, saved)
            if tail:
                name = saved.get('output_name')
                if (not isinstance(name, str) or not name.endswith('.part') or Path(name).name != name
                        or '\\' in name or dest.is_symlink() or not saved.get('published_count')):
                    raise ValueError('invalid live output checkpoint')
                # Reuse the assembled TS. An interrupted legacy reconstruction in
                # recording/ is neither authoritative nor safe to concatenate.
                tail_source = str(receipt.parent / name)
        except (ValueError, OSError) as exc:
            self.report_error(f'Cannot safely resume Kick recording: {exc}')
            return False
        self.to_screen('[download] Checking Kick DVR timeline for missing ranges')
        capture = SegmentCaptureFD(self.ydl, self.params)
        capture._progress_hooks = self._progress_hooks
        return capture.real_download(filename, replay, tail_source=tail_source)

    @staticmethod
    def _replay_info(info, saved):
        # Derive the URL from the freshly selected VOD, never from the receipt.
        parts = urlsplit(info.get('url') or '')
        if (parts.scheme != 'https' or parts.netloc != 'stream.kick.com'
                or '/media/hls/' not in parts.path or not parts.path.endswith('/playlist.m3u8')
                or not info.get('id') or info.get('rewind_capture_id') != info['id']):
            raise ValueError('unrecognized Kick recording or playlist')
        url = parts._replace(path=parts.path.removesuffix('playlist.m3u8') + 'byte-range-variant.m3u8').geturl()
        replay = dict(info, url=url, format_id='dvr-' + str(info.get('format_id')))
        session = _safe_session_id(replay)
        rendition = _rendition_id(replay, url)
        cache = SegmentManifest.scope_directory(os.environ['REWIND_SEGMENT_CACHE'], session, rendition)
        if (not isinstance(saved, dict) or saved.get('version') != 1 or saved.get('state') not in ('active', 'closed')
                or saved.get('session_id') != session or saved.get('rendition_id') != rendition
                or saved.get('cache_directory') != str(cache.resolve())
                or not any((cache / name).is_file() for name in ('manifest.json', 'manifest.journal'))):
            raise ValueError('live cache does not match this user, broadcast and rendition')
        return replay


class SegmentCaptureFD(FileDownloader):
    """Capture HLS segments into a persistent cache and publish a contiguous prefix."""

    FD_NAME = 'rewind_segment_capture'

    @staticmethod
    def supports_manifest(manifest, info_dict):
        return bool(info_dict.get('is_live')) and str(info_dict.get('protocol', '')).startswith('m3u8')

    def _request(self, url, info_dict, byte_range=None):
        headers = dict(info_dict.get('http_headers') or {})
        if byte_range:
            offset, length = byte_range
            headers['Range'] = f'bytes={offset}-{offset + length - 1}'
        response = self.ydl.urlopen(Request(url, headers=headers))
        with contextlib.closing(response):
            if byte_range:
                status = getattr(response, 'status', getattr(response, 'status_code', None))
                response_headers = getattr(response, 'headers', {}) or {}
                content_range = response_headers.get('Content-Range') or response_headers.get('content-range')
                offset, length = byte_range
                if status != 206 or not content_range or not content_range.startswith(f'bytes {offset}-{offset + length - 1}/'):
                    raise IOError('HLS byte-range response did not honor the requested range')
                body = response.read(length + 1)
                if len(body) != length:
                    raise IOError('HLS byte-range response length mismatch')
                return body
            return response.read()

    def real_download(self, filename, info_dict, *, tail_source=None):
        if info_dict.get('section_start') is not None or info_dict.get('section_end') is not None:
            self.report_error('HLS segment capture does not support section-limited downloads')
            return False
        cache_root = os.environ.get('REWIND_SEGMENT_CACHE', '').strip()
        if not cache_root:
            self.report_error('REWIND_SEGMENT_CACHE is required for HLS segment capture')
            return False
        playlist_url = info_dict.get('url')
        if not playlist_url:
            self.report_error('HLS capture requires a selected media playlist URL')
            return False
        temp_name = tail_source or self.temp_name(filename)
        headers = dict(info_dict.get('http_headers') or {})
        if _is_kick_live_dvr_url(playlist_url, info_dict):
            headers['Cache-Control'] = 'no-cache, no-store'
            headers['Pragma'] = 'no-cache'
        session = _safe_session_id(info_dict)
        rendition = _rendition_id(info_dict, playlist_url)
        local_ranges_path = os.environ.get('REWIND_LOCAL_RANGES', '').strip()
        try:
            # The legacy input is often itself a .part file. Complete this check
            # before constructing the cache or creating any output directories.
            local_sources = _preflight_local_ranges(local_ranges_path, session, rendition,
                                                    temp_name, filename)
        except LocalRangeError as exc:
            self.report_error(f'HLS capture stopped safely: {exc}')
            return False
        cache = SegmentManifest(cache_root, session, rendition)
        start = time.monotonic()
        endlist_retries = 0
        published_count = 0
        published_seconds = 0.0
        output_initialized = False
        try:
            with cache.capture_lock():
                os.makedirs(os.path.dirname(os.path.abspath(temp_name)), exist_ok=True)
                if os.path.lexists(filename):
                    raise LocalRangeError(f'refusing to replace existing completed capture output: {filename}')
                resume_needed = os.path.lexists(temp_name)
                if tail_source and not resume_needed:
                    raise LocalRangeError('live checkpoint disappeared; refusing a full replay download')
                if resume_needed and (os.path.islink(temp_name) or not stat.S_ISREG(os.lstat(temp_name).st_mode)):
                    raise LocalRangeError(f'refusing to resume non-regular capture output: {temp_name}')
                receipt_count, unchanged = (_capture_receipt_for_resume(temp_name, cache, session, rendition)
                                            if resume_needed else (0, False))
                # Output is created only after the first playlist passes validation.
                fixed_map = None
                map_seen = False
                map_bytes = b''
                last_incremental_publish = time.monotonic()
                unpublished_commits = 0
                initial_prefix_scan_done = False

                def publish_due(force=False):
                    nonlocal published_count, last_incremental_publish, unpublished_commits, initial_prefix_scan_done
                    nonlocal published_seconds
                    # Do not append cache entries until the output has either
                    # been safely resumed or exclusively created after the
                    # playlist's initialization map has been validated.
                    if not output_initialized:
                        return
                    now = time.monotonic()
                    # Publish immediately when the first segment is verified so
                    # a long DVR backlog has a playable prefix. Thereafter, batch
                    # prefix scans to avoid a full-manifest walk for every segment.
                    first_scan = published_count == 0 and unpublished_commits > 0 and not initial_prefix_scan_done
                    if not force and not first_scan and now - last_incremental_publish < 2.0:
                        return
                    suffix = cache.contiguous_suffix(published_count)
                    last_incremental_publish = now
                    if not suffix:
                        return
                    # An empty startup scan (or a scan before a gap closes)
                    # must not consume the immediate first-prefix publish.
                    initial_prefix_scan_done = True
                    published_count, size = self._publish(temp_name, suffix, published_count, cache, info_dict, start)
                    cache.record_receipt(temp_name, state='active', published_count=published_count)
                    published_seconds += math.fsum(entry['duration'] for entry in suffix)
                    hours, remainder = divmod(int(published_seconds), 3600)
                    minutes, seconds = divmod(remainder, 60)
                    self.to_screen(f'[download] segment capture: {published_count} contiguous fragments, '
                                   f'{size} bytes, captured {hours:02d}:{minutes:02d}:{seconds:02d}')
                    unpublished_commits = 0

                while True:
                    refresh_url = _playlist_refresh_url(playlist_url, info_dict, time.monotonic_ns())
                    response = self.ydl.urlopen(Request(refresh_url, headers=headers))
                    with contextlib.closing(response):
                        final_playlist_url = response.url
                        manifest_text = response.read().decode('utf-8', 'replace')
                    records, meta = parse_media_playlist(manifest_text, final_playlist_url)
                    if meta['has_discontinuity']:
                        raise UnsupportedPlaylist('HLS discontinuities are retained in cache but cannot be concatenated safely')
                    replay = info_dict.get('extractor_key') == 'KickVOD' and not info_dict.get('is_live')
                    if replay:
                        duration = float(info_dict.get('duration') or 0)
                        if (not meta['endlist'] or any(r.sequence != i for i, r in enumerate(records))
                                or cache.origin() != {'sequence': 0, 'discontinuity': records[0].discontinuity}
                                or duration <= 0 or not math.isclose(sum(r.duration for r in records), duration, abs_tol=2)):
                            raise UnsupportedPlaylist('Kick DVR playlist does not cover the completed recording')
                    if records and cache.origin() is None:
                        cache.set_origin(records[0])
                    origin = cache.origin()
                    if origin:
                        records = [r for r in records if r.sequence >= origin['sequence']]
                        if any(r.discontinuity != origin['discontinuity'] for r in records):
                            raise UnsupportedPlaylist('HLS discontinuity timeline changed during capture')
                    if not records:
                        raise UnsupportedPlaylist('playlist no longer contains the fixed capture origin')
                    # On resume the output itself is checked against every
                    # acknowledged digest. Keep cache checks for the suffix.
                    skip = receipt_count if resume_needed else published_count
                    observed = cache.observe(records, published_count=skip)
                    if replay and cache.segment_count() != len(records):
                        raise UnsupportedPlaylist('Kick DVR playlist omits previously observed segments')
                    if tail_source:
                        if not (0 < skip <= len(records)) or meta['init_map']:
                            raise UnsupportedPlaylist('Kick DVR tail does not match the saved transport stream')
                        pending = [records[e['sequence']] for e in observed if e['status'] != 'cached']
                        if any(not r.byte_range for r in pending):
                            raise UnsupportedPlaylist('Kick DVR tail requires explicit byte ranges')
                        needed = sum(r.byte_range[1] for r in pending)
                        if needed > 256 * 1024 * 1024:
                            raise UnsupportedPlaylist('Kick DVR gap exceeds automatic tail repair limit of 256 MiB')
                        self.to_screen(f'[download] Kick DVR tail: reusing {skip} fragments, '
                                       f'fetching {len(pending)} missing ranges ({needed} bytes)')
                    unpublished_commits += sum(1 for record in observed if record['status'] == 'cached')
                    publish_due()
                    local_reused = {}
                    if local_sources and not tail_source:
                        local_reused = reuse_missing(cache, records, session, rendition, local_sources,
                                                     commit_recovered=True)
                        unpublished_commits += len(local_reused)
                        publish_due()
                    map_identity = None if not meta['init_map'] else (
                        _normalized_resource(meta['init_map']['uri']), meta['init_map'].get('range'))
                    if not map_seen:
                        fixed_map = map_identity
                        map_seen = True
                        if fixed_map:
                            map_bytes = self._load_map(cache, meta['init_map'], info_dict)
                    elif map_identity != fixed_map:
                        raise UnsupportedPlaylist('changing EXT-X-MAP is unsupported for one capture output')
                    if not output_initialized:
                        if resume_needed:
                            if os.path.islink(temp_name) or not stat.S_ISREG(os.lstat(temp_name).st_mode):
                                raise LocalRangeError(f'refusing to resume non-regular capture output: {temp_name}')
                            self.to_screen(f'[download] Checking resume checkpoint for {receipt_count} saved fragments')
                            prefix = cache.contiguous_suffix(0, verify_from_output=receipt_count)
                            published_count = _compare_existing_prefix(temp_name, prefix, map_bytes, receipt_count, unchanged)
                            self.to_screen(f'[download] Resuming after {published_count} saved fragments')
                            published_seconds = math.fsum(entry['duration'] for entry in prefix[:published_count])
                            resume_needed = False
                        else:
                            _create_capture_output(temp_name)
                            if map_bytes:
                                _append_capture_bytes(temp_name, map_bytes)
                        output_initialized = True
                        publish_due(force=True)
                    current_records = {(r.sequence, r.discontinuity): r for r in records}
                    keys = {}
                    for record in observed:
                        if record['status'] == 'cached':
                            continue
                        origin = _capture_origin(cache)
                        if origin and record['sequence'] < origin['sequence']:
                            continue
                        source = current_records.get((record['sequence'], record['discontinuity']))
                        if source is None:
                            continue
                        if (source.discontinuity, source.sequence) in local_reused:
                            # Reuse commits verified segments one at a time so a long
                            # recovered interval never accumulates in memory here.
                            continue
                        if record['status'] == 'published':
                            local_body = cache.load(source)
                            if local_body is None:
                                raise LocalRangeError(f"published local range unavailable for segment {record['discontinuity']}:{record['sequence']}")
                            cache.commit(source, local_body)
                            unpublished_commits += 1
                            publish_due()
                            continue
                        try:
                            body = self._request(source.uri, info_dict, source.byte_range)
                            if not body:
                                raise IOError('HLS segment response was empty')
                            decrypt = meta['decryptors'].get((source.sequence, source.discontinuity))
                            if decrypt:
                                key_path = _normalized_resource(decrypt['uri'])
                                key = keys.get(key_path)
                                if key is None:
                                    key = self._request(decrypt['uri'], info_dict)
                                    keys[key_path] = key
                                if len(key) != 16:
                                    raise IOError('HLS AES-128 key has an invalid length')
                                body = unpad_pkcs7(aes_cbc_decrypt_bytes(body, key, decrypt['iv']))
                        except Exception:
                            # Keep going so later fragments survive a transient gap.
                            continue
                        cache.commit(source, body)
                        unpublished_commits += 1
                        publish_due()
                    publish_due(force=True)
                    cache.record_receipt(temp_name, state='active', published_count=published_count)
                    if meta['endlist']:
                        total = cache.segment_count()
                        if published_count > 0 and published_count == total:
                            if os.path.lexists(filename):
                                raise LocalRangeError(f'refusing to replace existing completed capture output: {filename}')
                            self.try_rename(temp_name, filename)
                            # Docker Desktop's Windows bind mounts can report a successful
                            # rename before stat can see the target while a snapshot reader
                            # still holds the old file open. Wait briefly for that reader.
                            completed = None
                            for retries_left in range(240, -1, -1):
                                try:
                                    completed = os.stat(filename)
                                    break
                                except FileNotFoundError:
                                    if retries_left:
                                        self._sleep(0.25)
                            if completed is None or not stat.S_ISREG(completed.st_mode) or completed.st_size == 0:
                                raise IOError('completed HLS capture was not published')
                            cache.record_receipt(filename, state='closed', published_count=published_count)
                            self._hook_progress({'status': 'finished', 'filename': filename,
                                                 'downloaded_bytes': completed.st_size,
                                                 'elapsed': time.monotonic() - start}, info_dict)
                            return True
                        if endlist_retries < 3:
                            endlist_retries += 1
                            continue
                        cache.record_receipt(temp_name, state='closed', published_count=published_count)
                        self.report_error('HLS playlist ended with an unresolved segment gap; cache retained')
                        return False
                    self._sleep(max(1.0, min(meta['target_duration'] / 2, 10.0)))
        except (UnsupportedPlaylist, ManifestConflict, LocalRangeError) as exc:
            if output_initialized and os.path.exists(temp_name):
                cache.record_receipt(temp_name, state='closed', published_count=published_count)
            self.report_error(f'HLS capture stopped safely: {exc}')
            return False
        except DownloadError:
            # report_error has already set the failure status; do not turn it
            # into a warning or report the same failure a second time.
            raise
        except Exception as exc:
            if output_initialized and os.path.exists(temp_name):
                cache.record_receipt(temp_name, state='closed', published_count=published_count)
            # A False return alone does not set YoutubeDL's process exit code.
            # The Go worker must receive a failure, even when a playable prefix
            # and its durable cache survived the interruption.
            self.report_error(f'HLS segment capture interrupted; verified cache retained: {exc}')
            return False

    def _sleep(self, seconds):
        time.sleep(seconds)

    def _load_map(self, cache, init_map, info_dict):
        """Reuse a clear fMP4 init section, refreshing signed URLs only on cache miss."""
        uri = init_map['uri']
        key = hashlib.sha256((_normalized_resource(uri) + '|' + str(init_map.get('range'))).encode()).hexdigest()
        metadata_path = cache.directory / f'map-{key}.json'
        try:
            metadata = json.loads(metadata_path.read_text(encoding='utf-8'))
            blob = metadata['blob']
            if not re.fullmatch(r'map-[0-9a-f]{64}\.bin', blob):
                raise ValueError('invalid map blob name')
            body_path = cache.directory / blob
            raw = body_path.read_bytes()
            if len(raw) == metadata['size'] and hashlib.sha256(raw).hexdigest() == metadata['sha256']:
                return raw
        except (OSError, ValueError, KeyError, TypeError):
            pass
        byte_range = None
        if init_map.get('range'):
            length_s, sep, offset_s = init_map['range'].partition('@')
            if not sep:
                raise UnsupportedPlaylist('implicit initialization-map byte range is unsupported')
            byte_range = (int(offset_s), int(length_s))
        raw = self._request(uri, info_dict, byte_range)
        if not raw:
            raise IOError('HLS initialization map response was empty')
        digest = hashlib.sha256(raw).hexdigest()
        blob_name = f'map-{digest}.bin'
        body_path = cache.directory / blob_name
        temp = body_path.with_suffix('.tmp')
        with open(temp, 'wb') as stream:
            stream.write(raw)
            stream.flush()
            os.fsync(stream.fileno())
        os.replace(temp, body_path)
        meta_temp = metadata_path.with_suffix('.tmp')
        meta_temp.write_text(json.dumps({'blob': blob_name, 'size': len(raw),
                                         'sha256': digest}), encoding='utf-8')
        os.replace(meta_temp, metadata_path)
        return raw

    def _publish(self, temp_name, suffix, published_count, cache, info_dict, started):
        # The manifest verifies only the contiguous suffix; the published cursor
        # marks bytes already appended and durably recorded in the receipt.
        appended = published_count
        with _open_capture_append(temp_name) as stream:
            for entry in suffix:
                # contiguous_suffix verified each unpublished blob under the session lock.
                raw = (cache.directory / entry['blob']).read_bytes()
                stream.write(raw)
                appended += 1
            stream.flush()
            os.fsync(stream.fileno())
        published_count = appended
        size = os.path.getsize(temp_name)
        self._hook_progress({'status': 'downloading', 'filename': temp_name,
                             'downloaded_bytes': size, 'elapsed': time.monotonic() - started,
                             'fragment_index': published_count, 'fragment_count': None}, info_dict)
        return published_count, size
