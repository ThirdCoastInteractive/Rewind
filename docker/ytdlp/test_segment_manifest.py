import tempfile
import threading
import time
import json
import unittest
from pathlib import Path
from unittest.mock import patch

try:
    from .segment_manifest import ManifestConflict, SegmentManifest, SegmentRecord
except ImportError:
    from segment_manifest import ManifestConflict, SegmentManifest, SegmentRecord


def rec(seq, uri=None, disc=0, pdt=None):
    return SegmentRecord(seq, disc, 2.0, uri or f"https://cdn.test/live/{seq}.ts?token=secret", pdt)


class SegmentManifestTests(unittest.TestCase):
    def setUp(self):
        self.temp = tempfile.TemporaryDirectory()
        self.root = Path(self.temp.name)
        self.store = SegmentManifest(self.root, "broadcast", "video-720p")

    def tearDown(self):
        self.temp.cleanup()

    def test_rolling_playlist_retains_old_segments_and_ignores_tokens(self):
        first = [rec(10), rec(11)]
        self.store.observe(first)
        self.store.commit(first[0], b"ten")
        self.store.observe([rec(11, "https://cdn.test/live/11.ts?token=rotated"), rec(12)])
        snap = self.store.snapshot()
        self.assertEqual([x["sequence"] for x in snap], [10, 11, 12])
        self.assertNotIn("token", self.store.journal_path.read_text())
        self.assertEqual([x["sequence"] for x in self.store.missing()], [11, 12])

    def test_restart_replays_cached_segment_with_rotated_signed_url(self):
        original = rec(14)
        self.store.observe([original])
        self.store.commit(original, b"persistent bytes")
        restarted = SegmentManifest(self.root, "broadcast", "video-720p")
        rotated = rec(14, "https://cdn.test/live/14.ts?token=rotated")
        observed = restarted.observe([rotated])
        self.assertEqual(observed[0]["status"], "cached")
        self.assertEqual(restarted.load(rotated), b"persistent bytes")

    def test_live_refresh_checks_identity_but_only_opens_unpublished_blobs(self):
        records = [rec(i) for i in range(40, 44)]
        self.store.set_origin(records[0])
        self.store.observe(records)
        for record in (records[0], records[1], records[3]):
            self.store.commit(record, str(record.sequence).encode())
        with patch.object(self.store, "_verified", wraps=self.store._verified) as verify:
            work = self.store.observe(records, published_count=2)
            self.assertEqual([(e["sequence"], e["status"]) for e in work], [(42, "missing"), (43, "cached")])
            self.assertEqual([call.args[0]["sequence"] for call in verify.call_args_list], [43])
        with self.assertRaises(ManifestConflict):
            self.store.observe([rec(40, "https://cdn.test/replaced.ts")], published_count=2)
        self.assertEqual(len(self.store.observe(records)), 4)

    def test_conflicting_resource_range_or_program_time_is_rejected(self):
        original = rec(4, pdt="2026-10-18T00:00:00Z")
        self.store.observe([original])
        with self.assertRaises(ManifestConflict):
            self.store.observe([rec(4, "https://cdn.test/other.ts", pdt=original.program_time)])
        changed_time = rec(4, pdt="2026-10-18T00:00:03Z")
        with self.assertRaises(ManifestConflict):
            self.store.observe([changed_time])
        ranged = SegmentRecord(4, 0, 2, original.uri, original.program_time, (0, 10))
        with self.assertRaises(ManifestConflict):
            self.store.observe([ranged])

    def test_encryption_and_init_identity_conflicts_are_rejected(self):
        original = SegmentRecord(5, 0, 2, "https://cdn.test/5.ts?token=one",
                                 key_identity="AES-128:sha256:first",
                                 init_identity={"resource_path": "/init.mp4", "byte_range": [0, 64]})
        self.store.observe([original])
        changed_key = SegmentRecord(5, 0, 2, "https://cdn.test/5.ts?token=two",
                                    key_identity="AES-128:sha256:second",
                                    init_identity=original.init_identity)
        with self.assertRaises(ManifestConflict):
            self.store.observe([changed_key])
        changed_init = SegmentRecord(5, 0, 2, original.uri, key_identity=original.key_identity,
                                     init_identity={"resource_path": "/other-init.mp4", "byte_range": [0, 64]})
        with self.assertRaises(ManifestConflict):
            self.store.observe([changed_init])

    def test_gap_blocks_prefix_until_filled_and_reordered_observation_is_safe(self):
        records = [rec(20), rec(21), rec(22)]
        self.store.observe(records)
        self.store.commit(records[2], b"22")
        self.store.commit(records[0], b"20")
        self.assertEqual([e["sequence"] for e in self.store.contiguous_prefix()], [20])
        self.store.commit(records[1], b"21")
        self.assertEqual([e["sequence"] for e in self.store.contiguous_prefix()], [20, 21, 22])
        self.store.observe([records[2], records[0], records[1]])
        self.assertEqual([e["sequence"] for e in self.store.contiguous_prefix()], [20, 21, 22])

    def test_contiguous_suffix_skips_published_cursor_and_waits_for_gap_repair(self):
        records = [rec(40), rec(41), rec(42), rec(43)]
        self.store.observe(records)
        for record in (records[0], records[2], records[3]):
            self.store.commit(record, str(record.sequence).encode())
        self.assertEqual([e["sequence"] for e in self.store.contiguous_suffix(1)], [])
        self.store.commit(records[1], b"41")
        self.assertEqual([e["sequence"] for e in self.store.contiguous_suffix(1)], [41, 42, 43])
        self.assertEqual([e["sequence"] for e in self.store.contiguous_prefix()], [40, 41, 42, 43])

    def test_contiguous_suffix_stops_before_corrupt_unpublished_blob(self):
        records = [rec(50), rec(51), rec(52)]
        self.store.observe(records)
        for record in records:
            self.store.commit(record, str(record.sequence).encode())
        entry = self.store.snapshot()[1]
        (self.store.directory / entry["blob"]).write_bytes(b"corrupt")
        self.assertEqual([e["sequence"] for e in self.store.contiguous_suffix(1)], [])
        self.assertEqual([e["sequence"] for e in self.store.contiguous_suffix(2)], [52])

    def test_contiguous_suffix_rejects_invalid_cursor(self):
        with self.assertRaises(ValueError):
            self.store.contiguous_suffix(-1)
        with self.assertRaises(ValueError):
            self.store.contiguous_suffix(True)

    def test_origin_survives_rolling_window_and_prevents_truncated_publication(self):
        original = [rec(30), rec(31), rec(32)]
        self.store.observe(original)
        self.store.set_origin(original[0])
        self.store.commit(original[1], b"31")
        self.store.commit(original[2], b"32")
        self.assertEqual(self.store.contiguous_prefix(), [])
        self.store.observe(original[1:])
        self.store.commit(original[0], b"30")
        self.assertEqual([e["sequence"] for e in self.store.contiguous_prefix()], [30, 31, 32])

    def test_corrupt_blob_is_refetchable_and_repaired(self):
        segment = rec(8)
        self.store.observe([segment])
        entry = self.store.commit(segment, b"original")
        (self.store.directory / entry["blob"]).write_bytes(b"damaged")
        self.assertIsNone(self.store.load(segment))
        self.assertEqual(self.store.missing()[0]["status"], "corrupt")
        self.assertEqual(self.store.observe([segment])[0]["status"], "corrupt")
        self.store.commit(segment, b"original")
        self.assertEqual(self.store.observe([segment])[0]["status"], "cached")
        self.assertEqual(self.store.load(segment), b"original")

    def test_empty_segment_body_is_rejected(self):
        segment = rec(6)
        self.store.observe([segment])
        with self.assertRaises(ValueError):
            self.store.commit(segment, b"")
        self.assertEqual(self.store.missing()[0]["status"], "missing")

    def test_commit_repairs_same_size_corruption(self):
        segment = rec(9)
        self.store.observe([segment])
        entry = self.store.commit(segment, b"original")
        blob = self.store.directory / entry["blob"]
        blob.write_bytes(b"damaged")
        repaired = self.store.commit(segment, b"original")
        self.assertEqual(self.store.load(segment), b"original")
        self.assertEqual(repaired["sha256"], entry["sha256"])

    def test_receipt_is_atomic_and_carries_only_capture_scope(self):
        receipt = self.store.record_receipt(self.root / "live.ts.part", state="active", published_count=12)
        value = json.loads(receipt.read_text())
        self.assertEqual(receipt.name, "rewind-segment-capture.receipt")
        self.assertEqual(value["cache_directory"], str(self.store.directory.resolve()))
        self.assertEqual((value["session_id"], value["rendition_id"]), ("broadcast", "video-720p"))
        self.assertEqual((value["state"], value["published_count"]), ("active", 12))
        self.assertNotIn("token", receipt.read_text())

    def test_compaction_commits_pointer_before_blob_cleanup(self):
        segment = rec(18)
        self.store.observe([segment])
        original = self.store.commit(segment, b"verified segment")
        proof = {"0:18": {"canonical": str(self.root / "canonical.mp4"),
                           "canonical_sha256": "a" * 64, "canonical_size": 123,
                           "canonical_mtime_ns": 456, "canonical_inode": 789,
                           "ranges": {"0": {"start": 10, "end": 20, "packet_sha256": "b" * 64}},
                           "segment_sha256": original["sha256"], "blob": original["blob"],
                           "pts_offset": 0.0, "dts_offset": 0.0}}
        self.assertEqual(self.store.compact(proof), 1)
        entry = self.store.snapshot()[0]
        self.assertEqual(entry["status"], "published")
        self.assertIsNone(entry["blob"])
        self.assertEqual(entry["compacted_blob"], original["blob"])
        self.assertFalse((self.store.directory / original["blob"]).exists())

    def test_unsafe_persisted_blob_path_is_never_loaded(self):
        segment = rec(7)
        self.store.observe([segment])
        entry = self.store.commit(segment, b"data")
        entry["blob"] = "../../outside"
        with self.store.capture_lock():
            data = self.store._read()
            data["segments"]["0:7"]["blob"] = "../../outside"
            self.store._checkpoint(data)
        self.assertIsNone(self.store.load(segment))

    def test_orphan_atomic_temp_files_do_not_replace_valid_manifest(self):
        segment = rec(1)
        self.store.observe([segment])
        with self.store.capture_lock():
            self.store._checkpoint(self.store._read())
        before = self.store.manifest_path.read_bytes()
        (self.store.directory / "manifest-interrupted.tmp").write_text("partial")
        recovered = SegmentManifest(self.root, "broadcast", "video-720p")
        self.assertEqual(recovered.snapshot()[0]["sequence"], 1)
        self.assertEqual(recovered.manifest_path.read_bytes(), before)

    def test_journal_replays_complete_records_and_discards_only_torn_tail(self):
        segment = rec(2)
        self.store.observe([segment])
        with self.store.journal_path.open("ab") as journal:
            journal.write(b'{"op":"upsert"')
        recovered = SegmentManifest(self.root, "broadcast", "video-720p")
        self.assertEqual(recovered.snapshot()[0]["sequence"], 2)
        self.assertTrue(recovered.journal_path.read_bytes().endswith(b"\n"))

    def test_checkpoint_replay_is_idempotent(self):
        records = [rec(n) for n in range(100, 228)]
        self.store.observe(records)
        self.assertEqual(self.store._journal_events, 0)
        recovered = SegmentManifest(self.root, "broadcast", "video-720p")
        self.assertEqual(len(recovered.snapshot()), 128)

    def test_crash_after_checkpoint_before_journal_clear_replays_idempotently(self):
        segment = rec(40)
        self.store.observe([segment])
        with self.store.capture_lock():
            self.store._write(self.store._read())
        recovered = SegmentManifest(self.root, "broadcast", "video-720p")
        self.assertEqual([entry["sequence"] for entry in recovered.snapshot()], [40])

    def test_capture_lock_serializes_other_instances(self):
        other = SegmentManifest(self.root, "broadcast", "video-720p")
        acquired = threading.Event()
        def acquire():
            with other.capture_lock():
                acquired.set()
        with self.store.capture_lock():
            thread = threading.Thread(target=acquire)
            thread.start()
            time.sleep(0.05)
            self.assertFalse(acquired.is_set())
        thread.join(2)
        self.assertTrue(acquired.is_set())


if __name__ == "__main__":
    unittest.main()
