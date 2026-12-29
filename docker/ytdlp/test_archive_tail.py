import tempfile
import unittest
from pathlib import Path
from unittest.mock import patch
import shutil

import archive_tail as replay


class Replay(unittest.TestCase):
    def test_video_packets_without_duration_use_pts(self):
        rows = [dict(stream_index=0, pts_time="10.2"),
                dict(stream_index=1, pts_time="10.19", duration_time="0.021")]
        self.assertEqual(replay.end_time(rows), 10.2)
        self.assertEqual(replay.end_time(rows[:1]), 0)

    def test_compatible_encoder_changes_preserve_track_clocks(self):
        def tracks(profile=b"profile", sps=b"sps", clock="1/90000", audio="aac"):
            return [("h264", (profile, sps, b"pps", b"pixel"), clock, 1920, 1080), (audio, "1/48000")]
        self.assertTrue(replay.compatible_tracks(tracks(), tracks(sps=b"new encoder")))
        self.assertFalse(replay.compatible_tracks(tracks(), tracks(profile=b"other")))
        self.assertFalse(replay.compatible_tracks(tracks(), tracks(clock="1/30000")))
        self.assertFalse(replay.compatible_tracks(tracks(), tracks(audio="other")))

    def test_only_closed_bounded_suffix(self):
        playlist = "#EXTM3U\n" + "".join(f"#EXTINF:2,\n{i}.ts\n" for i in range(45))
        for extra in ("", "#EXT-X-DISCONTINUITY\n#EXT-X-ENDLIST"):
            with self.assertRaises(replay.Review):
                replay.timeline("https://x.pscp.tv/list", playlist+extra, 70)
        duration, suffix = replay.timeline("https://x.pscp.tv/list", playlist+"#EXT-X-ENDLIST", 70)
        self.assertEqual(duration, 90)
        self.assertEqual(suffix[0], (52., "https://x.pscp.tv/26.ts"))
        self.assertEqual(len(suffix), 19)

    def test_host_guard(self):
        for url in ["file:///secret", "https://localhost:8080", "https://x.pscp.tv.example.org"]:
            with self.assertRaises(replay.Review):
                replay.download(url, 100)

    @unittest.skipUnless(shutil.which("ffmpeg") and shutil.which("ffprobe"), "requires FFmpeg")
    def test_truncated_faststart_does_not_trust_header(self):
        with tempfile.TemporaryDirectory() as root:
            root = Path(root)
            playlist = root / "index.m3u8"
            source = root / "source.mp4"
            replay.run("ffmpeg", "-loglevel", "error", "-f", "lavfi", "-i",
                       "testsrc2=s=128x96:r=25", "-f", "lavfi", "-i",
                       "sine=frequency=817:sample_rate=48000", "-t", "90",
                       "-c:v", "libx264", "-g", "50", "-sc_threshold", "0",
                       "-c:a", "aac", "-f", "hls", "-hls_time", "2", "-hls_list_size", "0", playlist)
            full = root / "full.ts"
            full.write_bytes(b"".join((root / f"index{i}.ts").read_bytes() for i in range(45)))
            replay.run("ffmpeg", "-v", "error", "-i", full, "-c", "copy", "-bsf:a", "aac_adtstoasc",
                       "-movflags", "+faststart", source)
            with source.open("r+b") as f:
                f.truncate(int(source.stat().st_size * .81))
            self.assertGreater(replay.streams(source)[0], 89)
            self.assertTrue(65 < replay.playable_end(source, 90) < 80)
            before = source.read_bytes()
            actual = replay.run
            def cmd(*args, **kwargs):
                if args[0] == "yt-dlp":
                    return b"https://example.pscp.tv/index.m3u8"
                return actual(*args, **kwargs)
            def get(url, _):
                return (root / url.split("/")[-1]).read_bytes()
            with patch.object(replay, "run", cmd), patch.object(replay, "download", get):
                result = replay.stage(source, root, "https://x.com/i/broadcasts/abc", "replay-5500", "90")
                self.assertEqual(result["state"], "verified")
                self.assertLess(result["fragments"], 22)
                self.assertAlmostEqual(result["duration"], 90, delta=.25)
                # A rounded playlist can look longer even though the final
                # audio packets and video frames already match the replay.
                candidate = root / "candidate.mp4"
                self.assertTrue(replay.matching_end(candidate, candidate, 0))
                self.assertFalse(replay.matching_end(candidate, candidate, 1.25))
                # Clean, remuxed early EOF with matching but stale metadata.
                short = root / "short.mp4"
                actual("ffmpeg", "-v", "error", "-i", root / "candidate.mp4",
                       "-t", "69", "-c", "copy", "-movflags", "+faststart", short)
                result = replay.stage(short, root, "https://x.com/i/broadcasts/abc", "replay-5500", "69")
                self.assertEqual(result["state"], "verified")
                self.assertAlmostEqual(result["duration"], 90, delta=.25)
                with patch.object(replay, "fetch_tail", side_effect=AssertionError("healthy file downloaded media")):
                    result = replay.stage(root / "candidate.mp4", root, "https://x.com/i/broadcasts/abc", "replay-5500", "90")
                    self.assertEqual(result["state"], "complete")
            self.assertEqual(source.read_bytes(), before)


if __name__ == "__main__":
    unittest.main()
