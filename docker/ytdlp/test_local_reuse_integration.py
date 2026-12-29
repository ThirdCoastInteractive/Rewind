"""End-to-end tests for reusing an A/V legacy file during HLS gap repair."""

import json
import math
import os
import shutil
import subprocess
import tempfile
import unittest
from collections import Counter
from pathlib import Path
import sys

from yt_dlp import YoutubeDL

sys.path.insert(0, str(Path(__file__).parent))
from segment_capture import SegmentCaptureFD, _rendition_id, _safe_session_id
from segment_manifest import SegmentManifest, SegmentRecord


class Response:
    def __init__(self, url, body):
        self.url = url
        self.body = body

    def read(self):
        return self.body

    def close(self):
        pass


class FixtureYDL(YoutubeDL):
    def __init__(self, playlist, segments):
        super().__init__({'quiet': True, 'no_warnings': True})
        self.playlist = playlist
        self.segments = segments
        self.requests = Counter()
        self.errors = []

    def urlopen(self, request):
        from urllib.parse import urlsplit
        path = urlsplit(request.url).path
        self.requests[path] += 1
        if path == '/index.m3u8':
            return Response(request.url, self.playlist.encode())
        if path not in self.segments:
            raise OSError(f'unexpected fixture request: {request.url}')
        return Response(request.url, self.segments[path])

    def report_error(self, message, *args, **kwargs):
        self.errors.append(str(message))

    def close(self):
        pass


class FastCapture(SegmentCaptureFD):
    def _sleep(self, _seconds):
        pass


def _run(command):
    return subprocess.run(command, check=True, capture_output=True, text=True)


def _ffprobe(path, *args):
    result = _run(['ffprobe', '-v', 'error', *args, '-of', 'json', str(path)])
    return json.loads(result.stdout)


def _make_av_fixture(root, b_frames=0, *, duration=4,
                     video_source=None, tone=880, legacy_segments=3,
                     audio_rate=48000, gop=10, timestamp_offset=0):
    video_source = video_source or f'testsrc=size=160x120:rate=10:duration={duration}'
    media = root / 'media'
    media.mkdir(parents=True)
    source = media / 'source.ts'
    _run([
        'ffmpeg', '-hide_banner', '-loglevel', 'error', '-y',
        '-f', 'lavfi', '-i', video_source,
        '-f', 'lavfi', '-i', f'sine=frequency={tone}:sample_rate={audio_rate}:duration={duration}',
        '-map', '0:v:0', '-map', '1:a:0', '-c:v', 'libx264', '-preset', 'ultrafast',
        '-pix_fmt', 'yuv420p', '-g', str(gop), '-keyint_min', str(gop), '-sc_threshold', '0',
        '-bf', str(b_frames), '-force_key_frames', 'expr:gte(t,n_forced*1)',
        '-c:a', 'aac', '-b:a', '96k', '-shortest',
        '-output_ts_offset', str(timestamp_offset), '-f', 'mpegts', str(source),
    ])
    pattern = str(media / 'seg%d.ts')
    playlist_path = media / 'fixture.m3u8'
    _run([
        'ffmpeg', '-hide_banner', '-loglevel', 'error', '-y', '-i', str(source),
        '-c', 'copy', '-f', 'hls', '-hls_time', '1', '-hls_flags', 'independent_segments',
        '-hls_segment_filename', pattern, str(playlist_path),
    ])
    segments = sorted(media.glob('seg*.ts'))
    assert len(segments) == duration, [p.name for p in segments]
    durations = [float(line.partition(':')[2].rstrip(','))
                 for line in playlist_path.read_text(encoding='utf-8').splitlines()
                 if line.startswith('#EXTINF:')]
    assert len(durations) == len(segments)

    # Build the legacy MP4 from complete playlist segments, including the AAC
    # tail packets that can extend slightly beyond the video boundary.
    covered_ts = media / f'covered-0-through-{legacy_segments - 1}.ts'
    with covered_ts.open('wb') as stream:
        for segment in segments[:legacy_segments]:
            stream.write(segment.read_bytes())
    legacy = media / 'legacy.mp4'
    _run(['ffmpeg', '-hide_banner', '-loglevel', 'error', '-y', '-copyts', '-i', str(covered_ts),
          '-map', '0', '-c', 'copy', '-avoid_negative_ts', 'disabled',
          '-movflags', '+faststart', str(legacy)])
    return source, legacy, segments, durations


def _info(base):
    return {
        'url': f'{base}/index.m3u8?token=fixture', 'id': 'legacy-av-fixture',
        'extractor_key': 'Kick', 'rewind_capture_id': 'legacy-av-session',
        'format_id': 'av-test', 'width': 160, 'height': 120,
        'vcodec': 'h264', 'acodec': 'aac', 'protocol': 'm3u8_native',
        'is_live': True, 'http_headers': {},
    }


def _records(base, durations):
    return [SegmentRecord(i, 0, durations[i], f'{base}/seg{i}.ts') for i in range(4)]


def _playlist(durations):
    target = math.ceil(max(durations))
    entries = ''.join(f'#EXTINF:{duration:.6f},\nseg{i}.ts?token=rotated\n'
                      for i, duration in enumerate(durations))
    return (f'#EXTM3U\n#EXT-X-VERSION:3\n#EXT-X-TARGETDURATION:{target}\n'
            '#EXT-X-MEDIA-SEQUENCE:0\n' + entries + '#EXT-X-ENDLIST\n')


def _configure_cache(root, info, base, durations, segment_files, *, anchors):
    session = _safe_session_id(info)
    rendition = _rendition_id(info, info['url'])
    cache = SegmentManifest(root, session, rendition)
    records = _records(base, durations)
    cache.observe(records)
    cache.set_origin(records[0])
    for index in anchors:
        cache.commit(records[index], segment_files[index].read_bytes())
    return cache, records, session, rendition


def _write_descriptor(path, session, rendition, source):
    path.write_text(json.dumps({
        'version': 1,
        'captures': [{'session_id': session, 'rendition_id': rendition,
                      'sources': [str(source.resolve())]}],
    }), encoding='utf-8')


def _capture(cache_root, descriptor, output, ydl, info):
    names = ('REWIND_SEGMENT_CACHE', 'REWIND_LOCAL_RANGES')
    previous = {name: os.environ.get(name) for name in names}
    try:
        os.environ['REWIND_SEGMENT_CACHE'] = str(cache_root)
        os.environ['REWIND_LOCAL_RANGES'] = str(descriptor)
        fd = FastCapture(ydl, {})
        fd._hook_progress = lambda *_args, **_kwargs: None
        return fd.real_download(str(output), info), fd
    finally:
        for name, value in previous.items():
            if value is None:
                os.environ.pop(name, None)
            else:
                os.environ[name] = value


def _assert_complete_av(path, *, pts_monotonic=True, video_frames=40):
    probe = _ffprobe(path, '-count_frames', '-show_streams', '-show_packets',
                     '-show_entries', 'stream=index,codec_type,nb_read_frames:'
                     'packet=stream_index,pts_time,dts_time')
    streams = probe['streams']
    video = next(s for s in streams if s['codec_type'] == 'video')
    audio = next(s for s in streams if s['codec_type'] == 'audio')
    assert int(video['nb_read_frames']) == video_frames, video
    assert audio.get('nb_read_frames') is not None
    packets = {}
    for packet in probe['packets']:
        packets.setdefault(int(packet['stream_index']), []).append(packet)
    for stream in streams:
        items = packets[int(stream['index'])]
        dts = [float(p['dts_time']) for p in items if 'dts_time' in p]
        pts = [float(p['pts_time']) for p in items if 'pts_time' in p]
        assert len(dts) > 1 and all(b >= a for a, b in zip(dts, dts[1:])), (stream, dts[:10])
        assert len(pts) > 1
        if pts_monotonic or stream['codec_type'] != 'video':
            assert all(b >= a for a, b in zip(pts, pts[1:])), (stream, pts[:10])
        else:
            assert any(b < a for a, b in zip(pts, pts[1:])), (stream, pts[:10])


def _write_packet_damaged_mp4(source, output):
    # The noise BSF drops one packet in each stream and leaves neighboring PTS/DTS intact.
    _run([
        'ffmpeg', '-hide_banner', '-loglevel', 'error', '-y', '-copyts', '-i', str(source),
        '-map', '0', '-c', 'copy', '-bsf:v', r"noise=drop='eq(n\,15)':amount=0",
        '-bsf:a', r"noise=drop='eq(n\,70)':amount=0", '-avoid_negative_ts', 'disabled',
        '-movflags', '+faststart', str(output),
    ])


def _write_duplicate_anchor_mp4(root, segments, output):
    # Insert a second copy of sequence 0 between sequences 1 and 2. The concat
    # demuxer offsets timestamps while preserving the repeated encoded packets.
    manifest = root / 'duplicate-anchor.ffconcat'
    manifest.write_text('ffconcat version 1.0\n' + ''.join(
        f"file '{path.as_posix()}'\n" for path in (segments[0], segments[1], segments[0], segments[2])),
        encoding='utf-8')
    _run(['ffmpeg', '-hide_banner', '-loglevel', 'error', '-y', '-f', 'concat', '-safe', '0',
          '-i', str(manifest), '-map', '0', '-c', 'copy', '-avoid_negative_ts', 'disabled',
          '-movflags', '+faststart', str(output)])


def _assert_one_packet_removed_per_stream(source, damaged):
    fields = 'packet=stream_index,data_hash,pts_time,dts_time'
    original = _ffprobe(source, '-show_packets', '-show_data_hash', 'sha256', '-show_entries', fields)['packets']
    changed = _ffprobe(damaged, '-show_packets', '-show_data_hash', 'sha256', '-show_entries', fields)['packets']

    def per_stream(packets):
        result = {}
        for packet in packets:
            result.setdefault(int(packet['stream_index']), []).append(
                (packet['data_hash'].split(':')[-1], packet['pts_time'], packet['dts_time']))
        return result

    before, after = per_stream(original), per_stream(changed)
    assert set(before) >= {0, 1} and set(after) == set(before)
    expected_ordinals = {0: 15, 1: 70}
    for stream_id, ordinal in expected_ordinals.items():
        wanted, found = before[stream_id], after[stream_id]
        assert len(wanted) == len(found) + 1, (stream_id, len(wanted), len(found))
        assert 0 < ordinal < len(wanted) - 1
        assert wanted[:ordinal] + wanted[ordinal + 1:] == found, (stream_id, ordinal)


@unittest.skipUnless(shutil.which('ffmpeg') and shutil.which('ffprobe'),
                     'ffmpeg and ffprobe are required')
class LocalReuseIntegrationTests(unittest.TestCase):
    def test_multiple_sources_union_verified_coverage_but_reject_unclassified_tail(self):
        with tempfile.TemporaryDirectory() as directory:
            tmp_path = Path(directory)
            _source, legacy, segment_files, durations = _make_av_fixture(tmp_path)
            unrelated = tmp_path / 'unrelated.mp4'
            _run(['ffmpeg', '-hide_banner', '-loglevel', 'error', '-y', '-f', 'lavfi',
                  '-i', 'testsrc=size=160x120:rate=10:duration=4', '-c:v', 'libx264',
                  '-pix_fmt', 'yuv420p', '-g', '10', '-f', 'mp4', str(unrelated)])
            info = _info('https://media.example')
            cache_root = tmp_path / 'cache-multiple-sources'
            cache, records, session, rendition = _configure_cache(
                cache_root, info, 'https://media.example', durations, segment_files, anchors=(0, 2))
            from local_ranges import reuse_missing

            recovered = reuse_missing(cache, records[:3], session, rendition, [unrelated, legacy])
            self.assertIn((0, 1), recovered)
            cache.commit(records[1], recovered[(0, 1)])
            with self.assertRaisesRegex(Exception, 'cannot prove or exclude coverage'):
                reuse_missing(cache, records, session, rendition, [unrelated, legacy])

    def test_two_consecutive_missing_segments_are_recovered_before_remote_tail(self):
        with tempfile.TemporaryDirectory() as directory:
            tmp_path = Path(directory)
            _source, legacy, segment_files, durations = _make_av_fixture(
                tmp_path, duration=5, legacy_segments=4)
            base = 'https://media.example'
            info = _info(base)
            cache_root = tmp_path / 'cache-two-segment-gap'
            cache, _records_list, session, rendition = _configure_cache(
                cache_root, info, base, durations, segment_files, anchors=(0, 3))
            descriptor = tmp_path / 'local-ranges-two-segment-gap.json'
            _write_descriptor(descriptor, session, rendition, legacy)
            ydl = FixtureYDL(_playlist(durations), {'/seg4.ts': segment_files[4].read_bytes()})
            output = tmp_path / 'assembled-two-segment-gap.ts'

            ok, _fd = _capture(cache_root, descriptor, output, ydl, info)

            self.assertTrue(ok, ydl.errors)
            for sequence in range(4):
                self.assertEqual(ydl.requests[f'/seg{sequence}.ts'], 0)
            self.assertEqual(ydl.requests['/seg4.ts'], 1)
            _assert_complete_av(output, video_frames=50)

            # Compare exact compressed packet sequences against the five original
            # HLS segments, including every AAC packet and all recovered video frames.
            from local_ranges import _probe
            expected = {}
            for segment in segment_files:
                for packet in _probe(segment, 'ffprobe')['packets']:
                    expected.setdefault(packet['stream'], []).append(packet['hash'])
            actual = {}
            for packet in _probe(output, 'ffprobe')['packets']:
                actual.setdefault(packet['stream'], []).append(packet['hash'])
            self.assertEqual(actual, expected)

    def test_av_legacy_mp4_reuses_middle_and_fetches_only_uncovered_tail(self):
        with tempfile.TemporaryDirectory() as directory:
            tmp_path = Path(directory)
            _source, legacy, segment_files, durations = _make_av_fixture(tmp_path)
            base = 'https://media.example'
            info = _info(base)
            playlist = _playlist(durations)
            cache_root = tmp_path / 'cache'
            cache, _records, session, rendition = _configure_cache(
                cache_root, info, base, durations, segment_files, anchors=(0, 2))
            self.assertEqual(len(cache.contiguous_prefix()), 1)
            descriptor = tmp_path / 'local-ranges.json'
            _write_descriptor(descriptor, session, rendition, legacy)
            ydl = FixtureYDL(playlist, {'/seg3.ts': segment_files[3].read_bytes()})
            output = tmp_path / 'assembled.ts'

            ok, _fd = _capture(cache_root, descriptor, output, ydl, info)

            self.assertTrue(ok, ydl.errors)
            self.assertEqual(ydl.requests['/seg0.ts'], 0)
            self.assertEqual(ydl.requests['/seg1.ts'], 0)
            self.assertEqual(ydl.requests['/seg2.ts'], 0)
            self.assertEqual(ydl.requests['/seg3.ts'], 1)
            self.assertTrue(output.is_file() and output.stat().st_size > 0)
            _assert_complete_av(output)

    def test_b_frame_legacy_mp4_reuses_exact_range_and_keeps_decode_timestamps_monotonic(self):
        with tempfile.TemporaryDirectory() as directory:
            tmp_path = Path(directory)
            _source, legacy, segment_files, durations = _make_av_fixture(tmp_path, b_frames=2)
            base = 'https://media.example'
            info = _info(base)
            cache_root = tmp_path / 'cache-bframes'
            _cache, _records_list, session, rendition = _configure_cache(
                cache_root, info, base, durations, segment_files, anchors=(0, 2))
            descriptor = tmp_path / 'local-ranges-bframes.json'
            _write_descriptor(descriptor, session, rendition, legacy)
            ydl = FixtureYDL(_playlist(durations), {'/seg3.ts': segment_files[3].read_bytes()})
            output = tmp_path / 'assembled-bframes.ts'

            ok, _fd = _capture(cache_root, descriptor, output, ydl, info)

            self.assertTrue(ok, ydl.errors)
            self.assertEqual(ydl.requests['/seg1.ts'], 0)
            self.assertEqual(ydl.requests['/seg3.ts'], 1)
            _assert_complete_av(output, pts_monotonic=False)

    def test_packet_holes_in_both_streams_are_rejected_before_segment_fetch(self):
        with tempfile.TemporaryDirectory() as directory:
            tmp_path = Path(directory)
            _source, legacy, segment_files, durations = _make_av_fixture(tmp_path)
            damaged = tmp_path / 'dropped-audio-video-packets.mp4'
            _write_packet_damaged_mp4(legacy, damaged)
            _assert_one_packet_removed_per_stream(legacy, damaged)
            base = 'https://media.example'
            info = _info(base)
            cache_root = tmp_path / 'cache-dropped-packets'
            _cache, _records_list, session, rendition = _configure_cache(
                cache_root, info, base, durations, segment_files, anchors=(0, 2))
            descriptor = tmp_path / 'local-ranges-dropped-packets.json'
            _write_descriptor(descriptor, session, rendition, damaged)
            ydl = FixtureYDL(_playlist(durations), {f'/seg{i}.ts': file.read_bytes()
                                                    for i, file in enumerate(segment_files)})
            output = tmp_path / 'must-not-fetch-dropped.ts'

            ok, _fd = _capture(cache_root, descriptor, output, ydl, info)

            self.assertFalse(ok)
            self.assertTrue(all(ydl.requests[f'/seg{i}.ts'] == 0 for i in range(4)),
                            dict(ydl.requests))
            self.assertTrue(ydl.errors, 'rejected local packet holes must report a reason')

    def test_source_changed_after_packet_verification_is_rejected_before_fetch(self):
        with tempfile.TemporaryDirectory() as directory:
            tmp_path = Path(directory)
            _source, legacy, segment_files, durations = _make_av_fixture(tmp_path)
            base = 'https://media.example'
            info = _info(base)
            cache_root = tmp_path / 'cache-source-change'
            cache, records, session, rendition = _configure_cache(
                cache_root, info, base, durations, segment_files, anchors=(0, 2))
            from local_ranges import reuse_missing
            self.assertIn((0, 1), reuse_missing(cache, records, session, rendition, [legacy]))
            with legacy.open('ab') as stream:
                stream.write(b'changed-after-verification')
            descriptor = tmp_path / 'local-ranges-source-change.json'
            _write_descriptor(descriptor, session, rendition, legacy)
            ydl = FixtureYDL(_playlist(durations), {f'/seg{i}.ts': file.read_bytes()
                                                    for i, file in enumerate(segment_files)})
            output = tmp_path / 'must-not-fetch-changed.ts'

            ok, _fd = _capture(cache_root, descriptor, output, ydl, info)

            self.assertFalse(ok)
            self.assertTrue(all(ydl.requests[f'/seg{i}.ts'] == 0 for i in range(4)),
                            dict(ydl.requests))
            self.assertTrue(any('changed after verification' in message.lower() for message in ydl.errors),
                            ydl.errors)

    def test_source_equal_to_output_part_is_rejected_without_truncation_or_network(self):
        with tempfile.TemporaryDirectory() as directory:
            tmp_path = Path(directory)
            _source, legacy, segment_files, durations = _make_av_fixture(tmp_path)
            base = 'https://media.example'
            info = _info(base)
            cache_root = tmp_path / 'cache-output-collision'
            _cache, _records_list, session, rendition = _configure_cache(
                cache_root, info, base, durations, segment_files, anchors=(0, 2))
            output = tmp_path / 'capture.ts'
            part_source = Path(str(output) + '.part')
            part_source.write_bytes(legacy.read_bytes())
            original = part_source.read_bytes()
            descriptor = tmp_path / 'local-ranges-output-collision.json'
            _write_descriptor(descriptor, session, rendition, part_source)
            ydl = FixtureYDL(_playlist(durations), {'/seg3.ts': segment_files[3].read_bytes()})

            ok, _fd = _capture(cache_root, descriptor, output, ydl, info)

            self.assertFalse(ok)
            self.assertEqual(part_source.read_bytes(), original)
            self.assertFalse(ydl.requests, dict(ydl.requests))
            self.assertTrue(any('collid' in message.lower() for message in ydl.errors), ydl.errors)

    def test_later_poll_with_only_remote_tail_returns_no_reuse(self):
        with tempfile.TemporaryDirectory() as directory:
            tmp_path = Path(directory)
            _source, legacy, segment_files, durations = _make_av_fixture(tmp_path)
            base = 'https://media.example'
            info = _info(base)
            cache_root = tmp_path / 'cache-remote-tail'
            cache, records, session, rendition = _configure_cache(
                cache_root, info, base, durations, segment_files, anchors=(0, 2))
            from local_ranges import reuse_missing
            recovered = reuse_missing(cache, records, session, rendition, [legacy])
            self.assertEqual(set(recovered), {(0, 1)})
            cache.commit(records[1], recovered[(0, 1)])

            self.assertEqual(reuse_missing(cache, records, session, rendition, [legacy]), {})

    def test_compacted_segments_reuse_canonical_ranges_without_segment_network(self):
        with tempfile.TemporaryDirectory() as directory:
            tmp_path = Path(directory)
            _source, _legacy, segment_files, durations = _make_av_fixture(tmp_path)
            base = 'https://media.example'
            info = _info(base)
            cache_root = tmp_path / 'cache-compaction'
            cache, records, _session, _rendition = _configure_cache(
                cache_root, info, base, durations, segment_files, anchors=range(len(segment_files)))
            original_blobs = {entry['blob'] for entry in cache.snapshot()}
            joined = tmp_path / 'joined.ts'
            with joined.open('wb') as stream:
                for segment in segment_files:
                    stream.write(segment.read_bytes())
            canonical = tmp_path / 'canonical.mp4'
            _run(['ffmpeg', '-hide_banner', '-loglevel', 'error', '-y', '-copyts', '-i', str(joined),
                  '-map', '0', '-c', 'copy', '-avoid_negative_ts', 'disabled',
                  '-movflags', '+faststart', str(canonical)])

            from local_ranges import compact_cache_to_canonical
            removed = compact_cache_to_canonical(cache, canonical)

            self.assertEqual(removed, len(original_blobs))
            self.assertTrue(all(not (cache.directory / item['compacted_blob']).exists()
                                for item in cache.snapshot() if item.get('compacted_blob')))
            for record in records:
                body = cache.load(record)
                self.assertIsNotNone(body, f'local range missing for {record.sequence}')
                self.assertGreaterEqual(len(body), 188)

    def test_compaction_skips_manifest_gaps_and_compacts_proven_islands(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            _source, _legacy, segments, durations = _make_av_fixture(root)
            base = 'https://media.example'
            cache, records, _session, _rendition = _configure_cache(
                root / 'cache', _info(base), base, durations, segments, anchors=(0, 2, 3))
            joined = root / 'all.ts'
            joined.write_bytes(b''.join(path.read_bytes() for path in segments))
            canonical = root / 'canonical.mp4'
            _run(['ffmpeg', '-hide_banner', '-loglevel', 'error', '-y', '-copyts', '-i', str(joined),
                  '-map', '0', '-c', 'copy', '-avoid_negative_ts', 'disabled',
                  '-movflags', '+faststart', str(canonical)])

            from local_ranges import compact_cache_to_canonical
            compact_cache_to_canonical(cache, canonical)

            states = {entry['sequence']: entry['status'] for entry in cache.snapshot()}
            self.assertEqual(states, {0: 'published', 1: 'missing', 2: 'published', 3: 'published'})
            for index in (0, 2, 3):
                self.assertIsNotNone(cache.load(records[index]))

    def test_completed_receipt_rebases_after_appended_and_prepended_publication(self):
        for position in ('append', 'prepend'):
            with self.subTest(position=position), tempfile.TemporaryDirectory() as directory:
                root = Path(directory)
                _source, _legacy, segments, durations = _make_av_fixture(root / 'base')
                _source2, _legacy2, variant_segments, _durations2 = _make_av_fixture(
                    root / 'variant', b_frames=2, audio_rate=44100, tone=1330)
                base = 'https://media.example'
                cache, records, _session, _rendition = _configure_cache(
                    root / 'cache', _info(base), base, durations, segments, anchors=range(4))
                original_ts = root / 'original.ts'
                original_ts.write_bytes(b''.join(path.read_bytes() for path in segments))
                canonical = root / 'canonical.mp4'
                _run(['ffmpeg', '-hide_banner', '-loglevel', 'error', '-y', '-copyts', '-i', str(original_ts),
                      '-map', '0', '-c', 'copy', '-avoid_negative_ts', 'disabled',
                      '-movflags', '+faststart', str(canonical)])
                receipt = cache.record_receipt(root / 'capture.mp4', state='closed')
                script = Path(__file__).with_name('local_ranges.py')
                result = subprocess.run([sys.executable, str(script), '--compact-receipt', str(receipt),
                                         '--canonical', str(canonical)], capture_output=True, text=True)
                self.assertEqual(result.returncode, 0, result.stderr)
                self.assertEqual(json.loads(result.stdout)['status'], 'complete')
                self.assertTrue(all(not (cache.directory / entry['compacted_blob']).exists()
                                    for entry in cache.snapshot()))

                replacement_ts = root / f'{position}.ts'
                content = [path.read_bytes() for path in segments]
                variant = variant_segments[0].read_bytes()
                replacement_ts.write_bytes(variant + b''.join(content) if position == 'prepend'
                                           else b''.join(content) + variant)
                _run(['ffmpeg', '-hide_banner', '-loglevel', 'error', '-y', '-copyts',
                      '-i', str(replacement_ts), '-map', '0', '-c', 'copy',
                      '-avoid_negative_ts', 'disabled', '-movflags', '+faststart', str(canonical)])

                result = subprocess.run([sys.executable, str(script), '--compact-receipt', str(receipt),
                                         '--canonical', str(canonical)], capture_output=True, text=True)
                self.assertEqual(result.returncode, 0, result.stderr)
                self.assertEqual(json.loads(result.stdout)['status'], 'complete')
                self.assertEqual(json.loads(receipt.read_text(encoding='utf-8'))['state'], 'complete')
                for record in records:
                    self.assertIsNotNone(cache.load(record), f'{position} rebase lost segment {record.sequence}')

    def test_compaction_and_replay_with_nonzero_timestamps_b_frames_gop_and_aac_rates(self):
        for sample_rate, b_frames, gop, offset in ((44100, 0, 10, 7), (48000, 2, 20, 11)):
            with self.subTest(sample_rate=sample_rate, b_frames=b_frames, gop=gop), \
                    tempfile.TemporaryDirectory() as directory:
                root = Path(directory)
                _source, _legacy, segments, durations = _make_av_fixture(
                    root, b_frames=b_frames, audio_rate=sample_rate, gop=gop,
                    timestamp_offset=offset)
                base = 'https://media.example'
                cache, records, _session, _rendition = _configure_cache(
                    root / 'cache', _info(base), base, durations, segments, anchors=range(4))
                joined = root / 'joined.ts'
                joined.write_bytes(b''.join(path.read_bytes() for path in segments))
                canonical = root / 'canonical.mp4'
                _run(['ffmpeg', '-hide_banner', '-loglevel', 'error', '-y', '-copyts', '-i', str(joined),
                      '-map', '0', '-c', 'copy', '-avoid_negative_ts', 'disabled',
                      '-movflags', '+faststart', str(canonical)])
                from local_ranges import compact_cache_to_canonical
                compact_cache_to_canonical(cache, canonical)
                for record in records:  # first, middle and final local ranges
                    body = cache.load(record)
                    self.assertIsNotNone(body, f'could not replay sequence {record.sequence}')
                    self.assertGreaterEqual(len(body), 188)

    def test_overlapping_sources_that_disagree_on_range_are_rejected_before_fetch(self):
        with tempfile.TemporaryDirectory() as directory:
            tmp_path = Path(directory)
            _source, legacy, segment_files, durations = _make_av_fixture(tmp_path)
            alternate_root = tmp_path / 'alternate'
            _source2, _legacy2, alternate_segments, _durations2 = _make_av_fixture(
                alternate_root, video_source='testsrc2=size=160x120:rate=10:duration=4', tone=1100)
            conflicting = tmp_path / 'conflicting-range.mp4'
            covered_ts = tmp_path / 'conflicting-range.ts'
            with covered_ts.open('wb') as stream:
                for segment in (segment_files[0], alternate_segments[1], segment_files[2]):
                    stream.write(segment.read_bytes())
            _run(['ffmpeg', '-hide_banner', '-loglevel', 'error', '-y', '-copyts', '-i', str(covered_ts),
                  '-map', '0', '-c', 'copy', '-avoid_negative_ts', 'disabled',
                  '-movflags', '+faststart', str(conflicting)])
            base = 'https://media.example'
            info = _info(base)
            cache_root = tmp_path / 'cache-overlap'
            _cache, _records_list, session, rendition = _configure_cache(
                cache_root, info, base, durations, segment_files, anchors=(0, 2))
            descriptor = tmp_path / 'local-ranges-overlap.json'
            descriptor.write_text(json.dumps({
                'version': 1,
                'captures': [{'session_id': session, 'rendition_id': rendition,
                              'sources': [str(legacy.resolve()), str(conflicting.resolve())]}],
            }), encoding='utf-8')
            ydl = FixtureYDL(_playlist(durations), {f'/seg{i}.ts': file.read_bytes()
                                                    for i, file in enumerate(segment_files)})
            output = tmp_path / 'must-not-fetch-overlap.ts'

            ok, _fd = _capture(cache_root, descriptor, output, ydl, info)

            self.assertFalse(ok)
            self.assertTrue(all(ydl.requests[f'/seg{i}.ts'] == 0 for i in range(4)),
                            dict(ydl.requests))
            self.assertTrue(ydl.errors, 'overlapping conflicting local ranges must report a reason')

    def test_duplicated_anchor_run_is_rejected_as_ambiguous_before_fetch(self):
        with tempfile.TemporaryDirectory() as directory:
            tmp_path = Path(directory)
            _source, _legacy, segment_files, durations = _make_av_fixture(tmp_path)
            duplicated = tmp_path / 'duplicated-anchor.mp4'
            _write_duplicate_anchor_mp4(tmp_path, segment_files, duplicated)
            base = 'https://media.example'
            info = _info(base)
            cache_root = tmp_path / 'cache-duplicate-anchor'
            _cache, _records_list, session, rendition = _configure_cache(
                cache_root, info, base, durations, segment_files, anchors=(0, 2))
            descriptor = tmp_path / 'local-ranges-duplicate-anchor.json'
            _write_descriptor(descriptor, session, rendition, duplicated)
            ydl = FixtureYDL(_playlist(durations), {f'/seg{i}.ts': file.read_bytes()
                                                    for i, file in enumerate(segment_files)})
            output = tmp_path / 'must-not-fetch-ambiguous.ts'

            ok, _fd = _capture(cache_root, descriptor, output, ydl, info)

            self.assertFalse(ok)
            self.assertTrue(all(ydl.requests[f'/seg{i}.ts'] == 0 for i in range(4)),
                            dict(ydl.requests))
            self.assertTrue(ydl.errors, 'ambiguous repeated anchors must report a reason')


    def test_av_local_source_without_two_cached_anchors_fails_before_segment_fetch(self):
        with tempfile.TemporaryDirectory() as directory:
            tmp_path = Path(directory)
            _source, legacy, segment_files, durations = _make_av_fixture(tmp_path)
            base = 'https://media.example'
            info = _info(base)
            playlist = _playlist(durations)
            cache_root = tmp_path / 'cache-no-anchors'
            _cache, _records_list, session, rendition = _configure_cache(
                cache_root, info, base, durations, segment_files, anchors=())
            descriptor = tmp_path / 'local-ranges-no-anchors.json'
            _write_descriptor(descriptor, session, rendition, legacy)
            ydl = FixtureYDL(playlist, {f'/seg{i}.ts': file.read_bytes()
                                        for i, file in enumerate(segment_files)})
            output = tmp_path / 'must-not-fetch.ts'

            ok, _fd = _capture(cache_root, descriptor, output, ydl, info)

            self.assertFalse(ok)
            self.assertTrue(all(ydl.requests[f'/seg{i}.ts'] == 0 for i in range(4)),
                            dict(ydl.requests))
            self.assertTrue(any('anchor' in message.lower() for message in ydl.errors), ydl.errors)


if __name__ == '__main__':
    unittest.main()
