"""Offline tests for persistent HLS segment capture and gap repair."""

import os
import sys
import tempfile
import shutil
import subprocess
import threading
import json
import hashlib
from collections import Counter
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path
from unittest.mock import patch
from yt_dlp import YoutubeDL
from yt_dlp.utils import DownloadError

sys.path.insert(0, str(Path(__file__).parent))

from segment_capture import (KickVODFD, SegmentCaptureFD, _playlist_refresh_url, _rendition_id,
                             _safe_session_id, parse_media_playlist)
from segment_manifest import SegmentManifest


class Response:
    def __init__(self, url, body):
        self.url = url
        self.body = body
        self.status = 200
        self.headers = {}

    def read(self, size=None):
        return self.body[:size]

    def close(self):
        pass


class FixtureYDL(YoutubeDL):
    def __init__(self, playlist, segments, fail_once=(), fail_always=()):
        super().__init__({'quiet': True, 'no_warnings': True})
        self.playlist = playlist
        self.segments = segments
        self.fail_once = set(fail_once)
        self.fail_always = set(fail_always)
        self.seen_failures = set()
        self.requests = Counter()
        self.errors = []
        self.warnings = []
        self.playlist_requests = 0
        self.request_log = []

    def urlopen(self, request):
        url = request.url
        self.request_log.append((url, dict(request.headers)))
        path = url.split('?', 1)[0]
        self.requests[path] += 1
        if path.endswith('.m3u8'):
            self.playlist_requests += 1
            playlist = self.playlist
            if isinstance(playlist, list):
                playlist = playlist[min(self.playlist_requests - 1, len(playlist) - 1)]
            return Response(url, playlist.encode())
        if path in self.fail_always or (path in self.fail_once and path not in self.seen_failures):
            self.seen_failures.add(path)
            raise OSError('fixture transient failure')
        body = self.segments[path]
        range_header = request.headers.get('Range')
        if range_header:
            first, last = map(int, range_header.removeprefix('bytes=').split('-'))
            body = body[first:last + 1]
            response = Response(url, body)
            response.status = 206
            response.headers['Content-Range'] = f'bytes {first}-{last}/100'
            return response
        return Response(url, body)

    def close(self):
        pass

    def report_error(self, message, *args, **kwargs):
        self.errors.append(str(message))

    def report_warning(self, message, *args, **kwargs):
        self.warnings.append(str(message))


class StaleKickCDNFixture(FixtureYDL):
    """Model a CDN that caches identical playlist URLs but refreshes new ones."""

    def __init__(self, playlists, segments):
        super().__init__(playlists, segments)
        self.playlist_cache = {}
        self.unique_playlist_urls = 0

    def urlopen(self, request):
        url = request.url
        path = url.split('?', 1)[0]
        if path.endswith('.m3u8'):
            self.request_log.append((url, dict(request.headers)))
            self.playlist_requests += 1
            if url in self.playlist_cache:
                if self.playlist_requests > 2:
                    raise OSError('fixture stopped after repeated stale playlist')
                return Response(url, self.playlist_cache[url])
            playlist = self.playlist[min(self.unique_playlist_urls, len(self.playlist) - 1)]
            self.unique_playlist_urls += 1
            body = playlist.encode()
            self.playlist_cache[url] = body
            return Response(url, body)
        return super().urlopen(request)


class FastCapture(SegmentCaptureFD):
    def _sleep(self, seconds):
        pass


def make_playlist(token='first', endlist=True, map_line=''):
    tail = '#EXT-X-ENDLIST\n' if endlist else ''
    return (
        '#EXTM3U\n#EXT-X-VERSION:3\n#EXT-X-TARGETDURATION:4\n'
        '#EXT-X-MEDIA-SEQUENCE:40\n' + map_line +
        '#EXTINF:4.0,\nseg0.ts?token=' + token + '\n'
        '#EXTINF:4.0,\nseg1.ts?token=' + token + '\n'
        '#EXTINF:4.0,\nseg2.ts?token=' + token + '\n' + tail)


def make_info(url='https://media.example/index.m3u8?token=one'):
    return {
        'url': url,
        'id': 'capture-1',
        'extractor_key': 'Kick',
        'rewind_capture_id': 'shared-video-id',
        'format_id': '1080p',
        'width': 1920,
        'height': 1080,
        'vcodec': 'h264',
        'acodec': 'aac',
        'protocol': 'm3u8_native',
        'is_live': True,
        'http_headers': {'Referer': 'https://media.example/'},
    }


def run_capture(cache, output, ydl, info=None):
    os.environ['REWIND_SEGMENT_CACHE'] = cache
    fd = FastCapture(ydl, {})
    fd._hook_progress = lambda *args, **kwargs: None
    fd._sleep = lambda _seconds: None
    return fd.real_download(str(output), info or make_info()), fd


def test_parser_handles_sequence_discontinuity_and_ranges():
    playlist = (
        '#EXTM3U\n#EXT-X-MEDIA-SEQUENCE:7\n#EXT-X-DISCONTINUITY-SEQUENCE:2\n'
        '#EXTINF:2,\nfile.ts\n#EXT-X-DISCONTINUITY\n'
        '#EXT-X-BYTERANGE:3@4\n#EXTINF:2,\nfile.ts\n#EXT-X-BYTERANGE:2\n'
        '#EXTINF:2,\nfile.ts\n#EXT-X-ENDLIST\n')
    records, meta = parse_media_playlist(playlist, 'https://x.test/list.m3u8')
    assert [(r.sequence, r.discontinuity) for r in records] == [(7, 2), (8, 3), (9, 3)]
    assert records[1].byte_range == (4, 3)
    assert records[2].byte_range == (7, 2)
    assert meta['endlist']
    assert meta['has_discontinuity']


def test_kick_live_dvr_refresh_bypasses_cache_and_keeps_child_identity():
    url = ('https://stream.kick.com/3c81249a5ce0/ivs/v1/196233775518/TzFobmY7rFLd/'
           '2026/10/20/0/28/EXkZVdFX1i8r/media/hls/1080p60/byte-range-variant.m3u8'
           '?token=a%2Fb&expires=123#playlist')
    info = make_info(url)
    info['format_id'] = 'dvr-1080p60'
    first = _playlist_refresh_url(url, info, 101)
    second = _playlist_refresh_url(first, info, 202)
    assert first == url.split('?', 1)[0] + '?token=a%2Fb&expires=123&_rewind_live=101#playlist'
    assert second == url.split('?', 1)[0] + '?token=a%2Fb&expires=123&_rewind_live=202#playlist'
    playlist = '#EXTM3U\n#EXT-X-MEDIA-SEQUENCE:1\n#EXTINF:4,\nsegment.ts?sig=abc\n'
    first_records, _ = parse_media_playlist(playlist, first)
    second_records, _ = parse_media_playlist(playlist, second)
    assert first_records[0].uri == second_records[0].uri == url.split('/1080p60/', 1)[0] + '/1080p60/segment.ts?sig=abc'

    assert _playlist_refresh_url(url, {**info, 'is_live': False}, 303) == url
    assert _playlist_refresh_url(url.replace('stream.kick.com', 'cdn.kick.com'), info, 303) == url.replace('stream.kick.com', 'cdn.kick.com')
    assert _playlist_refresh_url('https://stream.kick.com/other/index.m3u8', info, 303) == 'https://stream.kick.com/other/index.m3u8'
    assert _playlist_refresh_url(url, {**info, 'format_id': 'live-1080p60'}, 303) == url


def test_capture_refreshes_kick_dvr_playlist_each_poll():
    with tempfile.TemporaryDirectory() as temp:
        url = ('https://stream.kick.com/channel/ivs/v1/196233775518/session/media/hls/'
               '1080p60/byte-range-variant.m3u8?token=signed')
        info = make_info(url)
        info['format_id'] = 'dvr-1080p60'
        first = '#EXTM3U\n#EXT-X-TARGETDURATION:2\n#EXT-X-MEDIA-SEQUENCE:1\n#EXTINF:2,\nseg0.ts\n'
        second = ('#EXTM3U\n#EXT-X-TARGETDURATION:2\n#EXT-X-MEDIA-SEQUENCE:1\n'
                  '#EXTINF:2,\nseg0.ts\n#EXTINF:2,\nseg1.ts\n#EXT-X-ENDLIST\n')
        prefix = url.split('byte-range-variant.m3u8', 1)[0]
        ydl = StaleKickCDNFixture([first, second], {
            prefix + 'seg0.ts': b'first',
            prefix + 'seg1.ts': b'second',
        })
        output = os.path.join(temp, 'kick.ts')
        ok, _fd = run_capture(os.path.join(temp, 'cache'), output, ydl, info)
        assert ok, ydl.errors + ydl.warnings
        playlist_requests = [(request_url, headers) for request_url, headers in ydl.request_log
                             if request_url.split('?', 1)[0] == url.split('?', 1)[0]]
        assert len(playlist_requests) == 2
        assert ydl.unique_playlist_urls == 2
        assert playlist_requests[0][0] != playlist_requests[1][0]
        assert all('token=signed' in request_url and '_rewind_live=' in request_url
                   for request_url, _headers in playlist_requests)
        assert all(headers.get('Cache-Control') == 'no-cache, no-store' and
                   headers.get('Pragma') == 'no-cache'
                   for _request_url, headers in playlist_requests)
        assert Path(output).read_bytes() == b'firstsecond'


def test_kick_vod_retry_reuses_only_matching_live_ranges():
    base = 'https://stream.kick.com/ivs/session/media/hls/1080p60/'
    live = dict(make_info(base + 'byte-range-variant.m3u8?old'), format_id='dvr-1080p60')
    vod = dict(live, is_live=False, id=live['rewind_capture_id'], extractor_key='KickVOD',
               format_id='1080p60', url=base + 'playlist.m3u8?new', duration=16)
    start = ('#EXTM3U\n#EXTINF:4,\n#EXT-X-BYTERANGE:2@0\n0.ts\n'
             '#EXTINF:4,\n#EXT-X-BYTERANGE:2@2\n0.ts\n#EXTINF:4,\n1.ts\n')
    full = start + '#EXTINF:4,\n2.ts\n#EXT-X-ENDLIST\n'
    with tempfile.TemporaryDirectory() as temp:
        original = Path(temp) / 'live.mp4'
        dest = Path(temp) / 'recording' / 'vod.mp4'
        cache = os.path.join(temp, 'cache')
        first = FixtureYDL(start + '#EXT-X-ENDLIST\n', {base + '0.ts': b'abcd'})
        ok, _ = run_capture(cache, original, first, live)
        assert not ok and Path(str(original) + '.part').read_bytes() == b'abcd'
        receipt = Path(temp) / 'rewind-segment-capture.receipt'
        saved = receipt.read_bytes()
        with patch.dict(os.environ, {'REWIND_SEGMENT_CACHE': str(Path(temp) / 'other-user')}):
            wrong = FixtureYDL(full, {})
            assert not KickVODFD(wrong, {}).real_download(str(dest), vod)
            assert wrong.errors and not wrong.requests
        for changes in ({'height': 720}, {'id': 'other', 'rewind_capture_id': 'other'},
                        {'url': vod['url'].replace('/session/', '/another/')}):
            wrong = FixtureYDL(full, {})
            assert not KickVODFD(wrong, {}).real_download(str(dest), dict(vod, **changes))
            assert wrong.errors and not wrong.requests
        for short in (start, start + '#EXT-X-ENDLIST\n'):
            incomplete = FixtureYDL(short, {})
            assert not KickVODFD(incomplete, {}).real_download(str(dest), vod)
            assert incomplete.errors and not dest.exists()
        gap = FixtureYDL(full, {base + '2.ts': b'gh'})
        assert not KickVODFD(gap, {}).real_download(str(dest), vod)
        assert gap.requests[base + '0.ts'] == 0 and gap.requests[base + '2.ts'] == 1
        retry = FixtureYDL(full, {base + '1.ts': b'ef'})
        assert KickVODFD(retry, {}).real_download(str(dest), vod), retry.errors
        assert retry.requests == {base + 'byte-range-variant.m3u8': 1, base + '1.ts': 1}
        assert retry.request_log[0][0].endswith('?new')
        assert dest.read_bytes() == b'abcdefgh'
        assert receipt.read_bytes() == saved and Path(str(original) + '.part').read_bytes() == b'abcd'


def test_kick_tail_resumes_assembled_output_without_scanning_old_blobs():
    base = 'https://stream.kick.com/ivs/session/media/hls/1080p60/'
    live = dict(make_info(base + 'byte-range-variant.m3u8'), format_id='dvr-1080p60')
    vod = dict(live, is_live=False, id=live['rewind_capture_id'], extractor_key='KickVOD',
               format_id='1080p60', url=base + 'playlist.m3u8', duration=24)
    def playlist(n):
        return '#EXTM3U\n' + ''.join(f'#EXTINF:4,\n#EXT-X-BYTERANGE:2@{2*i}\n0.ts\n' for i in range(n)) + '#EXT-X-ENDLIST\n'
    with tempfile.TemporaryDirectory() as temp:
        original = Path(temp) / 'live.mp4'
        dest = Path(temp) / 'recording' / 'vod.mp4'
        dest.parent.mkdir()
        media = {base + '0.ts': b'abcdefghijkl'}
        first = FixtureYDL(playlist(4), media)
        ok, _ = run_capture(os.path.join(temp, 'cache'), original, first, live)
        assert ok
        part = original.rename(str(original) + '.part')
        saved = json.loads((part.parent / 'rewind-segment-capture.receipt').read_text())
        saved.update(state='active', output_name=part.name)
        (part.parent / 'rewind-segment-capture.receipt').write_text(json.dumps(saved))
        legacy = Path(str(dest) + '.part')
        legacy.write_bytes(b'interrupted copy')
        with patch.dict(os.environ, {'REWIND_KICK_DVR_TAIL': '1'}):
            wrong = FixtureYDL(playlist(5), media)
            assert not KickVODFD(wrong, {}).real_download(str(dest), vod)
            assert part.read_bytes() == b'abcdefgh' and not dest.exists()
            retry = FixtureYDL(playlist(6), media)
            verify = SegmentManifest._verified
            def only_tail(cache, entry):
                assert entry['sequence'] >= 4
                return verify(cache, entry)
            with patch.object(SegmentManifest, '_verified', only_tail):
                assert KickVODFD(retry, {}).real_download(str(dest), vod), retry.errors
            assert [h['Range'] for url, h in retry.request_log if url.endswith('.ts')] == ['bytes=8-9', 'bytes=10-11']
            assert dest.read_bytes() == b'abcdefghijkl' and not part.exists()
            assert legacy.read_bytes() == b'interrupted copy'
            assert json.loads((dest.parent / 'rewind-segment-capture.receipt').read_text())['published_count'] == 6


def test_kick_vod_native_checkpoint_takes_precedence():
    with tempfile.TemporaryDirectory() as temp, patch('segment_capture.HlsFD.real_download', return_value=True) as native:
        dest = Path(temp) / 'recording' / 'vod.mp4'
        dest.parent.mkdir()
        fd = KickVODFD(FixtureYDL('', {}), {})
        assert fd.real_download(str(dest), {})
        receipt = Path(temp) / 'rewind-segment-capture.receipt'
        receipt.write_text('{"rendition_id":"live-720p"}')
        assert fd.real_download(str(dest), {})
        receipt.write_text('{}')
        Path(fd.ytdl_filename(str(dest))).write_text('checkpoint')
        assert fd.real_download(str(dest), {})
        assert native.call_count == 3


def test_gap_repair_reuses_later_segments_and_signed_url_refresh():
    with tempfile.TemporaryDirectory() as temp:
        paths = [f'https://media.example/seg{i}.ts' for i in range(3)]
        ydl1 = FixtureYDL(make_playlist(), dict(zip(paths, [b'A', b'B', b'C'])), fail_always=[paths[1]])
        out1 = os.path.join(temp, 'first.ts')
        ok, _ = run_capture(temp, out1, ydl1)
        assert not ok
        assert open(out1 + '.part', 'rb').read() == b'A'
        assert ydl1.requests[paths[2]] == 1  # later segment survives the gap

        ydl2 = FixtureYDL(make_playlist(token='rotated'), dict(zip(paths, [b'A', b'B', b'C'])))
        info2 = make_info('https://media.example/index.m3u8?token=two')
        ok, _ = run_capture(temp, os.path.join(temp, 'second.ts'), ydl2, info2)
        assert ok
        assert ydl2.requests[paths[0]] == 0
        assert ydl2.requests[paths[1]] == 1
        assert ydl2.requests[paths[2]] == 0
        assert open(os.path.join(temp, 'second.ts'), 'rb').read() == b'ABC'


def test_contiguous_prefix_is_published_during_long_playlist_backlog():
    with tempfile.TemporaryDirectory() as temp:
        entries = 40
        playlist = ('#EXTM3U\n#EXT-X-MEDIA-SEQUENCE:10\n' + ''.join(
            f'#EXTINF:4.0,\nseg{i}.ts\n' for i in range(entries)) + '#EXT-X-ENDLIST\n')
        paths = [f'https://media.example/seg{i}.ts' for i in range(entries)]
        ydl = FixtureYDL(playlist, {path: bytes([i]) for i, path in enumerate(paths)})
        output = os.path.join(temp, 'backlog.ts')
        os.environ['REWIND_SEGMENT_CACHE'] = temp

        class ObserveIncrementalCapture(FastCapture):
            def __init__(self, *args, **kwargs):
                super().__init__(*args, **kwargs)
                self.prefix_at_second_request = None
                self.publish_calls = 0

            def _request(self, url, info_dict, byte_range=None):
                if url.endswith('/seg1.ts'):
                    with open(output + '.part', 'rb') as stream:
                        self.prefix_at_second_request = stream.read()
                return super()._request(url, info_dict, byte_range)

            def _publish(self, *args, **kwargs):
                self.publish_calls += 1
                return super()._publish(*args, **kwargs)

        fd = ObserveIncrementalCapture(ydl, {})
        fd._hook_progress = lambda *args, **kwargs: None
        assert fd.real_download(output, make_info()), (ydl.errors, ydl.warnings)
        assert fd.prefix_at_second_request == bytes([0])
        assert fd.publish_calls <= 3, fd.publish_calls
        assert Path(output).read_bytes() == bytes(range(entries))


def seed_resume_state(cache_root, output, playlist, payloads, existing_output, receipt_count, mutate_receipt=None):
    info = make_info('https://media.example/resume.m3u8')
    records, _meta = parse_media_playlist(playlist, info['url'])
    cache = SegmentManifest(cache_root, _safe_session_id(info), _rendition_id(info, info['url']))
    cache.set_origin(records[0])
    cache.observe(records)
    for record, body in zip(records, payloads):
        cache.commit(record, body)
    part_path = output + '.part'
    Path(part_path).write_bytes(existing_output)
    receipt_path = cache.record_receipt(part_path, state='active', published_count=receipt_count)
    if mutate_receipt:
        receipt = json.loads(receipt_path.read_text())
        mutate_receipt(receipt)
        receipt_path.write_text(json.dumps(receipt))
    return part_path, receipt_path


def test_resume_recovers_complete_segment_tail_after_receipt_lag_without_refetch():
    with tempfile.TemporaryDirectory() as temp:
        payloads = [b'first-segment', b'second-segment', b'third-segment']
        playlist = ('#EXTM3U\n#EXT-X-MEDIA-SEQUENCE:10\n' + ''.join(
            f'#EXTINF:4.0,\nseg{i}.ts\n' for i in range(3)) + '#EXT-X-ENDLIST\n')
        output = os.path.join(temp, 'resume.ts')
        part, _receipt = seed_resume_state(temp, output, playlist, payloads,
                                           payloads[0] + payloads[1], receipt_count=1)
        info = make_info('https://media.example/resume.m3u8')
        ydl = FixtureYDL(playlist, {f'https://media.example/seg{i}.ts': body for i, body in enumerate(payloads)})
        with patch.object(FastCapture, 'to_screen') as log:
            ok, _fd = run_capture(temp, output, ydl, info)
        assert ok
        assert any('captured 00:00:12' in call.args[0] for call in log.call_args_list)
        assert Path(output).read_bytes() == b''.join(payloads)
        assert all(ydl.requests[f'https://media.example/seg{i}.ts'] == 0 for i in range(3))
        assert not os.path.exists(part)


def test_resume_fmp4_reuses_cached_map_and_segment_without_duplicate_bytes():
    with tempfile.TemporaryDirectory() as temp:
        playlist = ('#EXTM3U\n#EXT-X-MEDIA-SEQUENCE:10\n'
                    '#EXT-X-MAP:URI="init.mp4"\n#EXTINF:4.0,\nseg0.m4s\n#EXT-X-ENDLIST\n')
        info = make_info('https://media.example/resume.m3u8')
        records, meta = parse_media_playlist(playlist, info['url'])
        cache = SegmentManifest(temp, _safe_session_id(info), _rendition_id(info, info['url']))
        cache.set_origin(records[0])
        cache.observe(records)
        segment = b'cached-fragment'
        cache.commit(records[0], segment)

        map_body = b'cached-init-map'
        map_uri = meta['init_map']['uri']
        map_key = hashlib.sha256(
            (map_uri.split('?', 1)[0] + '|' + str(meta['init_map'].get('range'))).encode()).hexdigest()
        map_digest = hashlib.sha256(map_body).hexdigest()
        map_blob = f'map-{map_digest}.bin'
        (cache.directory / map_blob).write_bytes(map_body)
        (cache.directory / f'map-{map_key}.json').write_text(
            json.dumps({'blob': map_blob, 'size': len(map_body), 'sha256': map_digest}))

        output = os.path.join(temp, 'resume.mp4')
        part = output + '.part'
        Path(part).write_bytes(map_body + segment)
        cache.record_receipt(part, state='active', published_count=1)
        ydl = FixtureYDL(playlist, {
            'https://media.example/init.mp4': b'wrong-refetched-map',
            'https://media.example/seg0.m4s': b'wrong-refetched-segment',
        })
        ok, _fd = run_capture(temp, output, ydl, info)
        assert ok, ydl.errors + ydl.warnings
        assert Path(output).read_bytes() == map_body + segment
        assert ydl.requests['https://media.example/init.mp4'] == 0
        assert ydl.requests['https://media.example/seg0.m4s'] == 0


def test_resume_rejects_mismatched_output_without_mutating_it():
    with tempfile.TemporaryDirectory() as temp:
        payloads = [b'first', b'second']
        playlist = '#EXTM3U\n#EXT-X-MEDIA-SEQUENCE:10\n#EXTINF:4,\nseg0.ts\n#EXTINF:4,\nseg1.ts\n#EXT-X-ENDLIST\n'
        output = os.path.join(temp, 'mismatch.ts')
        part, receipt = seed_resume_state(temp, output, playlist, payloads, b'xxxxx', receipt_count=1)
        before = Path(part).read_bytes()
        receipt_before = Path(receipt).read_bytes()
        ydl = FixtureYDL(playlist, {'https://media.example/seg0.ts': payloads[0], 'https://media.example/seg1.ts': payloads[1]})
        ok, _fd = run_capture(temp, output, ydl, make_info('https://media.example/resume.m3u8'))
        assert not ok
        assert Path(part).read_bytes() == before
        assert Path(receipt).read_bytes() == receipt_before
        assert not os.path.exists(output)


def test_resume_requires_receipt_and_matching_scope():
    playlist = '#EXTM3U\n#EXT-X-MEDIA-SEQUENCE:10\n#EXTINF:4,\nseg0.ts\n#EXT-X-ENDLIST\n'
    for name, mutation in [('missing', 'missing'), ('wrong-scope', 'wrong-scope')]:
        with tempfile.TemporaryDirectory() as temp:
            output = os.path.join(temp, name + '.ts')
            part, receipt = seed_resume_state(temp, output, playlist, [b'known-segment'], b'known-segment', 1,
                                               (lambda value: value.update(session_id='other:session')) if mutation == 'wrong-scope' else None)
            receipt_bytes = Path(receipt).read_bytes()
            if mutation == 'missing':
                Path(receipt).unlink()
            ydl = FixtureYDL(playlist, {'https://media.example/seg0.ts': b'known-segment'})
            ok, _fd = run_capture(temp, output, ydl, make_info('https://media.example/resume.m3u8'))
            assert not ok
            assert Path(part).read_bytes() == b'known-segment'
            if mutation == 'missing':
                assert not Path(receipt).exists()
            else:
                assert Path(receipt).read_bytes() == receipt_bytes
            assert ydl.requests['https://media.example/seg0.ts'] == 0


def test_resume_rejects_torn_segment_tail_without_truncating():
    with tempfile.TemporaryDirectory() as temp:
        playlist = '#EXTM3U\n#EXT-X-MEDIA-SEQUENCE:10\n#EXTINF:4,\nseg0.ts\n#EXT-X-ENDLIST\n'
        output = os.path.join(temp, 'torn.ts')
        part, receipt = seed_resume_state(temp, output, playlist, [b'whole-segment'], b'whole', receipt_count=0)
        before, receipt_before = Path(part).read_bytes(), Path(receipt).read_bytes()
        ydl = FixtureYDL(playlist, {'https://media.example/seg0.ts': b'whole-segment'})
        ok, _fd = run_capture(temp, output, ydl, make_info('https://media.example/resume.m3u8'))
        assert not ok
        assert Path(part).read_bytes() == before
        assert Path(receipt).read_bytes() == receipt_before
        assert ydl.requests['https://media.example/seg0.ts'] == 0


def test_map_and_byte_range_are_cached_and_published():
    with tempfile.TemporaryDirectory() as temp:
        playlist = (
            '#EXTM3U\n#EXT-X-MEDIA-SEQUENCE:1\n#EXT-X-MAP:URI="init.mp4"\n'
            '#EXT-X-BYTERANGE:3@2\n#EXTINF:2,\nmedia.mp4\n#EXT-X-ENDLIST\n')
        ydl = FixtureYDL(playlist, {
            'https://media.example/init.mp4': b'INIT',
            'https://media.example/media.mp4': b'0123456789',
        })
        info = make_info('https://media.example/index.m3u8')
        out = os.path.join(temp, 'capture.mp4')
        ok, _ = run_capture(temp, out, ydl, info)
        assert ok
        assert open(out, 'rb').read() == b'INIT234'
        assert ydl.requests['https://media.example/media.mp4'] == 1
        receipt = json.loads(Path(temp, 'rewind-segment-capture.receipt').read_text())
        assert receipt['state'] == 'closed'
        assert receipt['published_count'] == 1
        assert receipt['output_name'] == 'capture.mp4'


def test_final_rename_waits_for_visibility_on_windows_bind_mount():
    with tempfile.TemporaryDirectory() as temp:
        playlist = '#EXTM3U\n#EXT-X-MEDIA-SEQUENCE:1\n#EXTINF:1,\nseg.ts\n#EXT-X-ENDLIST\n'
        body = b'complete media segment'
        ydl = FixtureYDL(playlist, {'https://media.example/seg.ts': body})
        output = os.path.join(temp, 'capture.ts')
        real_stat = os.stat
        hidden = 0

        def delayed_stat(path, *args, **kwargs):
            nonlocal hidden
            result = real_stat(path, *args, **kwargs)
            if path == output and hidden < 2:
                hidden += 1
                raise FileNotFoundError(path)
            return result

        with patch('segment_capture.os.stat', side_effect=delayed_stat):
            ok, _ = run_capture(temp, output, ydl)

        assert ok and hidden == 2
        assert Path(output).read_bytes() == body
        receipt = json.loads(Path(temp, 'rewind-segment-capture.receipt').read_text())
        assert receipt['state'] == 'closed' and receipt['output_name'] == 'capture.ts'


def test_encrypted_playlist_fails_before_creating_output():
    with tempfile.TemporaryDirectory() as temp:
        playlist = ('#EXTM3U\n#EXT-X-MEDIA-SEQUENCE:1\n'
                    '#EXT-X-KEY:METHOD=SAMPLE-AES,URI="key.bin"\n'
                    '#EXTINF:1,\nseg.ts\n#EXT-X-ENDLIST\n')
        ydl = FixtureYDL(playlist, {})
        output = os.path.join(temp, 'capture.ts')
        ok, fd = run_capture(temp, output, ydl)
        assert not ok
        assert not os.path.exists(output + '.part')
        assert any('AES-128' in error for error in ydl.errors)


def test_aes128_key_is_fetched_only_for_missing_segment():
    from Cryptodome.Cipher import AES
    with tempfile.TemporaryDirectory() as temp:
        key = bytes(range(16))
        iv = (7).to_bytes(16, 'big')
        plain = b'clear-media-segment'
        padding = 16 - len(plain) % 16
        encrypted = AES.new(key, AES.MODE_CBC, iv).encrypt(plain + bytes([padding]) * padding)
        playlist = ('#EXTM3U\n#EXT-X-MEDIA-SEQUENCE:7\n'
                    '#EXT-X-KEY:METHOD=AES-128,URI="key.bin"\n'
                    '#EXTINF:1,\nseg.ts?token=one\n#EXT-X-ENDLIST\n')
        ydl = FixtureYDL(playlist, {
            'https://media.example/key.bin': key,
            'https://media.example/seg.ts': encrypted,
        })
        info = make_info()
        out = os.path.join(temp, 'clear.ts')
        ok, _ = run_capture(temp, out, ydl, info)
        assert ok
        assert open(out, 'rb').read() == plain
        assert ydl.requests['https://media.example/key.bin'] == 1
        assert ydl.requests['https://media.example/seg.ts'] == 1
        # A later job reuses decrypted bytes without another key or media request.
        ydl2 = FixtureYDL(playlist.replace('token=one', 'token=two'), ydl.segments)
        info['url'] = 'https://media.example/index.m3u8?token=two'
        out2 = os.path.join(temp, 'clear-again.ts')
        ok, _ = run_capture(temp, out2, ydl2, info)
        assert ok
        assert open(out2, 'rb').read() == plain
        assert ydl2.requests['https://media.example/key.bin'] == 0
        assert ydl2.requests['https://media.example/seg.ts'] == 0


def test_section_limited_download_fails_before_network_or_output():
    with tempfile.TemporaryDirectory() as temp:
        ydl = FixtureYDL('', {})
        info = make_info()
        info['section_start'] = 10
        output = os.path.join(temp, 'section.ts')
        ok, _ = run_capture(temp, output, ydl, info)
        assert not ok
        assert not ydl.requests
        assert not os.path.exists(output + '.part')


def test_rolling_discontinuity_sequence_fails_before_appending_new_timeline():
    with tempfile.TemporaryDirectory() as temp:
        first = ('#EXTM3U\n#EXT-X-MEDIA-SEQUENCE:5\n#EXT-X-TARGETDURATION:2\n'
                 '#EXTINF:1,\nseg0.ts\n')
        rolled = ('#EXTM3U\n#EXT-X-MEDIA-SEQUENCE:6\n'
                  '#EXT-X-DISCONTINUITY-SEQUENCE:1\n#EXTINF:1,\nseg1.ts\n#EXT-X-ENDLIST\n')
        ydl = FixtureYDL([first, rolled], {
            'https://media.example/seg0.ts': b'first-period',
            'https://media.example/seg1.ts': b'second-period',
        })
        output = os.path.join(temp, 'rolling.ts')
        ok, _ = run_capture(temp, output, ydl)
        assert not ok
        assert open(output + '.part', 'rb').read() == b'first-period'
        assert any('discontinuity timeline' in error for error in ydl.errors)


def test_missing_blob_during_publish_never_finalizes_partial_media():
    with tempfile.TemporaryDirectory() as temp:
        class BrokenPublishCapture(FastCapture):
            def _publish(self, temp_name, prefix, published_count, cache, info_dict, started):
                if prefix:
                    prefix[0] = dict(prefix[0], blob='segments/missing.bin')
                return super()._publish(temp_name, prefix, published_count, cache, info_dict, started)
        ydl = FixtureYDL(make_playlist(), {
            'https://media.example/seg0.ts': b'A',
            'https://media.example/seg1.ts': b'B',
            'https://media.example/seg2.ts': b'C',
        })
        os.environ['REWIND_SEGMENT_CACHE'] = temp
        fd = BrokenPublishCapture(ydl, {})
        output = os.path.join(temp, 'broken.ts')
        assert not fd.real_download(output, make_info())
        assert os.path.exists(output + '.part')
        assert not os.path.exists(output)
        assert ydl.errors, 'an interrupted capture must set an error, not just warn'


def test_capture_io_error_sets_ytdlp_failure_exit_code():
    """A retained prefix must never make the Go worker mark a capture succeeded."""
    class ExitCodeYDL(FixtureYDL):
        def report_error(self, message, *args, **kwargs):
            # Exercise YoutubeDL's real exit-code path rather than the fixture's
            # error collector. ignoreerrors lets us inspect the return code.
            self.params['ignoreerrors'] = True
            return YoutubeDL.report_error(self, message, *args, **kwargs)

    class BrokenDiskCapture(FastCapture):
        def _publish(self, *args, **kwargs):
            raise OSError(5, 'Input/output error')

    with tempfile.TemporaryDirectory() as temp:
        os.environ['REWIND_SEGMENT_CACHE'] = temp
        ydl = ExitCodeYDL(make_playlist(), {
            'https://media.example/seg0.ts': b'A',
            'https://media.example/seg1.ts': b'B',
            'https://media.example/seg2.ts': b'C',
        })
        output = os.path.join(temp, 'interrupted.ts')
        assert not BrokenDiskCapture(ydl, {}).real_download(output, make_info())
        assert ydl._download_retcode != 0, 'yt-dlp would otherwise exit successfully'
        assert not os.path.exists(output)


def test_real_ytdlp_networking_and_ffmpeg_gap_repair():
    """Exercise the real Request/ydl networking path and verify assembled TS media."""
    if not shutil.which('ffmpeg') or not shutil.which('ffprobe'):
        raise AssertionError('pinned image must provide ffmpeg and ffprobe')
    from yt_dlp import YoutubeDL

    with tempfile.TemporaryDirectory() as temp:
        media_dir = Path(temp) / 'media'
        media_dir.mkdir()
        source = media_dir / 'source.ts'
        subprocess.run([
            'ffmpeg', '-hide_banner', '-loglevel', 'error', '-y',
            '-f', 'lavfi', '-i', 'testsrc=size=160x120:rate=10:duration=3',
            '-c:v', 'libx264', '-preset', 'ultrafast', '-pix_fmt', 'yuv420p',
            '-g', '10', '-keyint_min', '10', '-sc_threshold', '0',
            '-f', 'mpegts', str(source),
        ], check=True)
        segment_pattern = str(media_dir / 'seg%d.ts')
        subprocess.run([
            'ffmpeg', '-hide_banner', '-loglevel', 'error', '-y', '-i', str(source),
            '-c', 'copy', '-f', 'segment', '-segment_time', '1',
            '-segment_format', 'mpegts', segment_pattern,
        ], check=True)
        segment_files = sorted(media_dir.glob('seg*.ts'))
        assert len(segment_files) >= 2
        segments = {f'/{path.name}': path.read_bytes() for path in segment_files}
        state = {'fail_middle': True, 'counts': Counter()}
        class Handler(BaseHTTPRequestHandler):
            def log_message(self, *_args):
                pass
            def do_GET(self):
                path = self.path.split('?', 1)[0]
                state['counts'][path] += 1
                if path == '/index.m3u8':
                    names = sorted(segments)
                    body = ('#EXTM3U\n#EXT-X-VERSION:3\n#EXT-X-TARGETDURATION:2\n'
                            '#EXT-X-MEDIA-SEQUENCE:0\n' + ''.join(
                                f'#EXTINF:1.0,\n{name.lstrip("/")}?token={state["counts"][path]}\n'
                                for name in names) + '#EXT-X-ENDLIST\n').encode()
                elif path == '/seg1.ts' and state['fail_middle']:
                    self.send_response(503); self.end_headers(); return
                elif path in segments:
                    body = segments[path]
                else:
                    self.send_response(404); self.end_headers(); return
                self.send_response(200); self.send_header('Content-Length', str(len(body)))
                self.end_headers(); self.wfile.write(body)
        server = ThreadingHTTPServer(('127.0.0.1', 0), Handler)
        thread = threading.Thread(target=server.serve_forever, daemon=True)
        thread.start()
        try:
            base = f'http://127.0.0.1:{server.server_port}'
            info = make_info(base + '/index.m3u8?token=first')
            info['protocol'] = 'm3u8_native'
            info['id'] = 'real-fixture'
            cache_root = str(Path(temp) / 'cache')
            os.environ['REWIND_SEGMENT_CACHE'] = cache_root
            ydl = YoutubeDL({'quiet': True, 'no_warnings': True})
            fd = SegmentCaptureFD(ydl, {})
            first_out = str(Path(temp) / 'first.ts')
            try:
                fd.real_download(first_out, info)
            except DownloadError as exc:
                assert 'unresolved segment gap' in str(exc)
            else:
                raise AssertionError('an unresolved gap must fail the yt-dlp process')
            assert state['counts']['/seg2.ts'] == 1, dict(state['counts'])
            assert state['counts']['/seg1.ts'] == 4, dict(state['counts'])
            state['fail_middle'] = False
            info['url'] = base + '/index.m3u8?token=rotated'
            second_out = str(Path(temp) / 'second.ts')
            assert fd.real_download(second_out, info)
            assert state['counts']['/seg1.ts'] == 5, dict(state['counts'])
            assert state['counts']['/seg0.ts'] == 1
            assert state['counts']['/seg1.ts'] == 5, dict(state['counts'])
            assert state['counts']['/seg2.ts'] == 1, dict(state['counts'])
            media_counts_after_gap_fill = {path: state['counts'][path] for path in segments}
            state['fail_middle'] = False
            info['url'] = base + '/index.m3u8?token=third'
            third_out = str(Path(temp) / 'third.ts')
            assert fd.real_download(third_out, info)
            assert {path: state['counts'][path] for path in segments} == media_counts_after_gap_fill, dict(state['counts'])
            final_mp4 = str(Path(temp) / 'assembled.mp4')
            subprocess.run(['ffmpeg', '-hide_banner', '-loglevel', 'error', '-y', '-i', third_out,
                            '-c', 'copy', '-movflags', '+faststart', final_mp4], check=True)
            probe = subprocess.run([
                'ffprobe', '-v', 'error', '-count_frames', '-show_entries',
                'format=duration:stream=nb_read_frames', '-of', 'default=nw=1', final_mp4,
            ], check=True, capture_output=True, text=True)
            values = dict(line.split('=', 1) for line in probe.stdout.splitlines() if '=' in line)
            assert 2.5 <= float(values['duration']) <= 3.5, probe.stdout
            assert int(values['nb_read_frames']) == 30, probe.stdout
        finally:
            server.shutdown()
            server.server_close()


if __name__ == '__main__':
    test_parser_handles_sequence_discontinuity_and_ranges()
    test_kick_live_dvr_refresh_bypasses_cache_and_keeps_child_identity()
    test_capture_refreshes_kick_dvr_playlist_each_poll()
    test_kick_vod_retry_reuses_only_matching_live_ranges()
    test_kick_vod_native_checkpoint_takes_precedence()
    test_kick_tail_resumes_assembled_output_without_scanning_old_blobs()
    test_gap_repair_reuses_later_segments_and_signed_url_refresh()
    test_contiguous_prefix_is_published_during_long_playlist_backlog()
    test_resume_recovers_complete_segment_tail_after_receipt_lag_without_refetch()
    test_resume_fmp4_reuses_cached_map_and_segment_without_duplicate_bytes()
    test_resume_rejects_mismatched_output_without_mutating_it()
    test_resume_requires_receipt_and_matching_scope()
    test_resume_rejects_torn_segment_tail_without_truncating()
    test_map_and_byte_range_are_cached_and_published()
    test_final_rename_waits_for_visibility_on_windows_bind_mount()
    test_encrypted_playlist_fails_before_creating_output()
    test_aes128_key_is_fetched_only_for_missing_segment()
    test_section_limited_download_fails_before_network_or_output()
    test_rolling_discontinuity_sequence_fails_before_appending_new_timeline()
    test_missing_blob_during_publish_never_finalizes_partial_media()
    test_capture_io_error_sets_ytdlp_failure_exit_code()
    test_real_ytdlp_networking_and_ffmpeg_gap_repair()
