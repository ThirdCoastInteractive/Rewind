"""Smoke-test dispatch before yt-dlp's default FFmpeg HLS selection."""

from __future__ import annotations

import os
import inspect
import unittest
from unittest.mock import patch

from yt_dlp.downloader import FFmpegFD, HlsFD, _get_suitable_downloader
from yt_dlp.downloader.segment_capture import KickVODFD, SegmentCaptureFD
from yt_dlp.utils import NO_DEFAULT
from yt_dlp.extractor.kick import KickIE, KickVODIE


class SegmentDispatchTests(unittest.TestCase):
    def select(self, protocol, live=True):
        return _get_suitable_downloader(
            {'protocol': protocol, 'is_live': live, 'to_stdout': False}, protocol, {}, NO_DEFAULT)

    def test_opted_in_hls_dispatch_precedes_live_ffmpeg_route(self):
        with patch.dict(os.environ, {'REWIND_SEGMENT_CACHE': '/spool/segments/test-user'}):
            self.assertIs(self.select('m3u8'), SegmentCaptureFD)
            self.assertIs(self.select('m3u8_native'), SegmentCaptureFD)

    def test_unrelated_protocols_and_unopted_hls_keep_default_routes(self):
        with patch.dict(os.environ, {}, clear=False):
            os.environ.pop('REWIND_SEGMENT_CACHE', None)
            self.assertIs(self.select('m3u8'), FFmpegFD)
            self.assertIs(self.select('m3u8_native', live=False), HlsFD)
            self.assertIsNot(self.select('https'), SegmentCaptureFD)

    def test_only_kick_vod_media_checks_for_live_recovery(self):
        with patch.dict(os.environ, {'REWIND_SEGMENT_CACHE': '/spool/segments/test-user'}):
            self.assertIs(self.select('m3u8_native', live=False), HlsFD)
            self.assertIs(self.select('m3u8', live=True), SegmentCaptureFD)
            vod = {'extractor_key': 'KickVOD', 'protocol': 'm3u8_native', 'ext': 'mp4', 'to_stdout': False}
            self.assertIs(_get_suitable_downloader(vod, 'm3u8_native', {}, NO_DEFAULT), KickVODFD)
            self.assertIs(_get_suitable_downloader(dict(vod, ext='vtt'), 'm3u8_native', {}, NO_DEFAULT), HlsFD)

    def test_kick_live_and_vod_share_stable_capture_identity(self):
        self.assertEqual(inspect.getsource(KickIE._real_extract).count("info['rewind_capture_id'] = video_id"), 1)
        self.assertEqual(inspect.getsource(KickVODIE._real_extract).count("info['rewind_capture_id'] = video_id"), 1)


if __name__ == '__main__':
    unittest.main()
