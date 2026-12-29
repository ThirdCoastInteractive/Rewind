import subprocess
import sys
import tempfile
import unittest
from pathlib import Path

class CompactionScratchTests(unittest.TestCase):
    def test_interrupted_packet_index_leaves_no_cache_database(self):
        # Deliberately bypass Python cleanup in a disposable child. Intercept the
        # packet scan after SQLite has opened and initialized the real database.
        with tempfile.TemporaryDirectory() as root:
            script = """
import os, sys
from pathlib import Path
from local_ranges import compact_cache_to_canonical, _CanonicalPacketIndex

class Cache:
    directory = Path(sys.argv[1])
    def snapshot(self):
        return [{'status': 'cached'}]

def interrupted(self, ffprobe):
    assert self.db.execute('PRAGMA database_list').fetchone()[2] == ''
    self.db.execute('CREATE TABLE scratch AS SELECT zeroblob(8388608) AS payload')
    self.db.commit()
    os._exit(37)

_CanonicalPacketIndex._probe_packets = interrupted
source = Cache.directory / 'source'
source.write_bytes(b'fixture')
compact_cache_to_canonical(Cache(), source)
"""
            result = subprocess.run([sys.executable, '-B', '-c', script, root],
                                    cwd=Path(__file__).parent, capture_output=True, timeout=20)
            self.assertEqual(result.returncode, 37, result.stderr)
            self.assertEqual(list(Path(root).iterdir()), [Path(root) / 'source'])
