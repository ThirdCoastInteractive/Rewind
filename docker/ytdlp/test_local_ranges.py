"""Offline tests for packet-anchored local HLS range recovery."""
import json
import shutil
import subprocess
import tempfile
import unittest
from pathlib import Path
import sys

sys.path.insert(0, str(Path(__file__).parent))
from segment_manifest import SegmentManifest, SegmentRecord
from local_ranges import LocalRangeError, load_config, reuse_missing, _probe, _CanonicalPacketIndex


@unittest.skipUnless(shutil.which('ffmpeg') and shutil.which('ffprobe'), 'ffmpeg tools required')
class LocalRangesTests(unittest.TestCase):
    def fixture(self, root, duration=3, covered_segments=None):
        media = root / 'media'
        media.mkdir()
        source = media / 'source.ts'
        subprocess.run(['ffmpeg', '-hide_banner', '-loglevel', 'error', '-y', '-f', 'lavfi',
                        '-i', f'testsrc=size=160x120:rate=10:duration={duration}', '-f', 'lavfi',
                        '-i', f'sine=frequency=440:sample_rate=48000:duration={duration}', '-map', '0:v', '-map', '1:a',
                        '-c:a', 'aac', '-b:a', '64k', '-c:v', 'libx264',
                        '-preset', 'ultrafast', '-pix_fmt', 'yuv420p', '-g', '10', '-keyint_min', '10',
                        '-sc_threshold', '0', '-f', 'mpegts', str(source)], check=True)
        pattern = str(media / 'seg%d.ts')
        subprocess.run(['ffmpeg', '-hide_banner', '-loglevel', 'error', '-y', '-i', str(source),
                        '-c', 'copy', '-f', 'segment', '-segment_time', '1', '-reset_timestamps', '0',
                        '-segment_format', 'mpegts', pattern], check=True)
        segments = sorted(media.glob('seg*.ts'))
        self.assertEqual(len(segments), duration)
        joined = media / 'joined.ts'
        joined.write_bytes(b''.join(path.read_bytes() for path in segments[:covered_segments]))
        return joined, segments

    def setup_cache(self, root, segment_files, anchors=(0, 2)):
        cache = SegmentManifest(root / 'cache', 'Kick:capture', '1080p|1920|1080|h264|||https://media.example/index.m3u8')
        durations = [max(p['pts'] + p['duration'] for p in _probe(path, 'ffprobe')['packets']) -
                     min(p['pts'] for p in _probe(path, 'ffprobe')['packets']) for path in segment_files]
        records = [SegmentRecord(i, 0, durations[i], f'https://media.example/seg{i}.ts',
                                 f'2026-10-18T18:16:3{i}.000Z') for i in range(len(segment_files))]
        cache.observe(records)
        for index in anchors:
            cache.commit(records[index], segment_files[index].read_bytes())
        return cache, records

    def test_reuses_only_bracketed_missing_middle_from_packet_anchors(self):
        with tempfile.TemporaryDirectory() as temp:
            root = Path(temp)
            source, segments = self.fixture(root)
            cache, records = self.setup_cache(root, segments)
            reused = reuse_missing(cache, records, 'Kick:capture', '1080p', [source])
            self.assertEqual(set(reused), {(0, 1)})
            self.assertTrue(reused[(0, 1)])

    def test_reuses_two_consecutive_missing_segments_from_one_remuxed_source(self):
        with tempfile.TemporaryDirectory() as temp:
            root = Path(temp)
            source, segments = self.fixture(root, duration=5, covered_segments=4)
            cache, records = self.setup_cache(root, segments, anchors=(0, 3))
            reused = reuse_missing(cache, records, 'Kick:capture', '1080p', [source])
            self.assertEqual(set(reused), {(0, 1), (0, 2)})
            self.assertTrue(all(reused[key] for key in reused))

    def test_production_commit_mode_spools_and_commits_multiple_segments(self):
        with tempfile.TemporaryDirectory() as temp:
            root = Path(temp)
            source, segments = self.fixture(root, duration=5, covered_segments=4)
            cache, records = self.setup_cache(root, segments, anchors=(0, 3))
            committed = reuse_missing(cache, records, 'Kick:capture', '1080p', [source],
                                      commit_recovered=True)
            self.assertEqual(committed, {(0, 1), (0, 2)})
            self.assertTrue(all(cache.load(records[index]) for index in (1, 2)))

    def test_configured_source_packet_scan_is_disk_backed(self):
        with tempfile.TemporaryDirectory() as temp:
            root = Path(temp)
            source, segments = self.fixture(root, duration=3, covered_segments=2)
            anchor = _probe(segments[0], 'ffprobe')
            with tempfile.TemporaryDirectory(dir=str(root)) as index_dir:
                index = _CanonicalPacketIndex(Path(index_dir) / 'source.sqlite', source,
                                              'ffmpeg', 'ffprobe')
                try:
                    for stream_id in index.streams:
                        wanted = [packet for packet in anchor['packets'] if packet['stream'] == stream_id]
                        match = index.match(stream_id, wanted)
                        self.assertIsNotNone(match)
                        self.assertEqual(len(match[1]), len(wanted))
                        self.assertEqual([row[2] for row in match[1]], [packet['hash'] for packet in wanted])
                    count = index.db.execute('SELECT COUNT(*) FROM packets').fetchone()[0]
                    self.assertGreater(count, sum(len([p for p in anchor['packets'] if p['stream'] == sid])
                                                   for sid in index.streams))
                finally:
                    index.close()

    def test_unchanged_source_reuses_persistent_packet_index(self):
        with tempfile.TemporaryDirectory() as temp:
            root = Path(temp)
            source, segments = self.fixture(root)
            cache, records = self.setup_cache(root, segments)
            first = reuse_missing(cache, records, 'Kick:capture', '1080p', [source])
            self.assertEqual(set(first), {(0, 1)})
            from unittest.mock import patch
            with patch('local_ranges._CanonicalPacketIndex._probe_packets', side_effect=AssertionError('source reprobed')):
                second = reuse_missing(cache, records, 'Kick:capture', '1080p', [source])
            self.assertEqual(set(second), {(0, 1)})

    def test_descriptor_without_matching_capture_has_no_local_claim(self):
        with tempfile.TemporaryDirectory() as temp:
            path = Path(temp) / 'ranges.json'
            path.write_text(json.dumps({'version': 1, 'captures': [{'session_id': 'other', 'rendition_id': 'r',
                                        'sources': [str(Path(temp) / 'source.ts')]}]}))
            self.assertEqual(load_config(str(path), 'session', 'r'), [])


class CompactReceiptTests(unittest.TestCase):
    def test_missing_cache_directory_is_a_named_error(self):
        from local_ranges import _compact_receipt
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            receipt = root / 'receipt.json'
            canonical = root / 'video.mp4'
            canonical.write_bytes(b'canonical')
            missing = root / 'missing-cache'
            receipt.write_text(json.dumps({
                'version': 1,
                'state': 'closed',
                'cache_directory': str(missing),
                'session_id': 'session',
                'rendition_id': 'rendition',
            }))
            with self.assertRaises(LocalRangeError) as raised:
                _compact_receipt(receipt, canonical)
        self.assertIn('capture cache directory is missing', str(raised.exception))
        self.assertIn(str(missing), str(raised.exception))


if __name__ == '__main__':
    unittest.main()
