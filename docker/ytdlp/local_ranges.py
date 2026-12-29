"""Proof-gated reuse of MPEG-TS ranges bracketed by cached HLS segments."""
from __future__ import annotations

import hashlib
from contextlib import closing
import functools
import bisect
import argparse
import json
import os
import re
import subprocess
import tempfile
import statistics
import sqlite3
from pathlib import Path


class LocalRangeError(ValueError):
    """Raised when a configured local source claims coverage that cannot be proven."""


class CaptureBusyError(LocalRangeError):
    """The capture lock is held by an active download; retry compaction later."""


_runtime_source_stamps: dict[str, tuple[tuple[int, int, int], str]] = {}
_PACKET_FORMAT_VERSION = 3
_MAX_SINGLE_GAP_PACKETS = 25_000
_MAX_RECOVERED_SEGMENT_BYTES = 64 * 1024 * 1024


def _same_stream_map(left: dict, right: dict) -> bool:
    return left.keys() == right.keys() and all(left[key][:7] == right[key][:7] for key in left)


def _file_stamp(path: Path) -> tuple[int, int, int]:
    value = path.stat()
    return value.st_size, value.st_mtime_ns, value.st_ino


def _atomic_json(path: Path, value: dict) -> None:
    path.parent.mkdir(parents=True, exist_ok=True)
    temp = path.with_suffix(path.suffix + '.tmp')
    with temp.open('w', encoding='utf-8') as stream:
        json.dump(value, stream, sort_keys=True, separators=(',', ':'))
        stream.flush()
        os.fsync(stream.fileno())
    os.replace(temp, path)


@functools.lru_cache(maxsize=64)
def _canonical_hashes(path_text: str, stamp: tuple[int, int, int], stream_id: int,
                      codec: str, ffmpeg: str) -> tuple[str, ...]:
    path = Path(path_text)
    cmd = [ffmpeg, '-hide_banner', '-loglevel', 'error', '-i', str(path), '-map', f'0:{stream_id}', '-c', 'copy']
    if codec == 'h264':
        cmd += ['-bsf:v', 'h264_mp4toannexb,filter_units=remove_types=7|8|9']
    elif codec == 'aac':
        cmd += ['-bsf:a', 'aac_adtstoasc']
    cmd += ['-f', 'framehash', '-hash', 'sha256', 'pipe:1']
    result = subprocess.run(cmd, capture_output=True, text=True)
    if result.returncode:
        raise LocalRangeError(f'cannot canonicalize stream {stream_id} in {path}: {result.stderr.strip()}')
    hashes = []
    for line in result.stdout.splitlines():
        line = line.strip()
        if line and not line.startswith('#'):
            fields = [part.strip() for part in line.split(',')]
            if len(fields) >= 6 and re.fullmatch(r'[0-9a-fA-F]{64}', fields[5]):
                hashes.append(fields[5].lower())
    return tuple(hashes)


def _probe_uncached(path: Path, ffprobe: str, ffmpeg: str = 'ffmpeg') -> dict:
    proc = subprocess.run([
        ffprobe, '-v', 'error', '-show_streams', '-show_packets', '-show_data_hash', 'sha256',
        '-show_entries', 'stream=index,codec_type,codec_name,profile,width,height,sample_rate,channels,time_base:'
        'packet=stream_index,pts,pts_time,dts,dts_time,duration,duration_time,flags,data_hash',
        '-of', 'json', str(path)], capture_output=True, text=True)
    if proc.returncode:
        raise LocalRangeError(f'ffprobe failed for {path}: {proc.stderr.strip()}')
    result = json.loads(proc.stdout)
    streams = {int(s['index']): (s.get('codec_type'), s.get('codec_name'), s.get('profile'),
                                 int(s['width']) if s.get('width') else None,
                                 int(s['height']) if s.get('height') else None,
                                 int(s['sample_rate']) if s.get('sample_rate') else None,
                                 int(s['channels']) if s.get('channels') else None,
                                 s.get('time_base'))
               for s in result.get('streams', [])}
    packets = []
    for p in result.get('packets', []):
        if not all(k in p for k in ('data_hash', 'pts_time', 'dts_time')):
            raise LocalRangeError(f'incomplete packet fingerprint or timestamps in {path}')
        stream_id = int(p['stream_index'])
        packets.append({'stream': stream_id, 'hash': p['data_hash'].split(':')[-1],
                        'pts': float(p['pts_time']), 'dts': float(p['dts_time']),
                        'pts_ticks': int(p['pts']), 'dts_ticks': int(p['dts']),
                        'duration_ticks': int(p.get('duration') or 0),
                        'duration': float(p.get('duration_time') or 0),
                        'key': 'K' in p.get('flags', '')})
    if not packets:
        raise LocalRangeError(f'no timestamped compressed packets in {path}')
    stat_info = path.stat()
    stamp = (stat_info.st_size, stat_info.st_mtime_ns, stat_info.st_ino)
    for stream_id, stream in streams.items():
        codec = next((s.get('codec_name') for s in result.get('streams', []) if int(s['index']) == stream_id), '')
        if codec in ('h264', 'aac'):
            hashes = _canonical_hashes(str(path.resolve()), stamp, stream_id, codec, ffmpeg)
            selected = [p for p in packets if p['stream'] == stream_id]
            if len(hashes) != len(selected):
                raise LocalRangeError(f'canonical packet count differs in stream {stream_id} of {path}: framehash {len(hashes)} vs ffprobe {len(selected)}')
            for packet, digest in zip(selected, hashes):
                packet['hash'] = digest
    return {'streams': streams, 'packets': packets}


@functools.lru_cache(maxsize=64)
def _probe_cached(path_text: str, stamp: tuple[int, int, int], ffprobe: str, ffmpeg: str) -> dict:
    return _probe_uncached(Path(path_text), ffprobe, ffmpeg)


def _probe(path: Path, ffprobe: str, ffmpeg: str = 'ffmpeg') -> dict:
    state = path.stat()
    stamp = (state.st_size, state.st_mtime_ns, state.st_ino)
    return _probe_cached(str(path.resolve()), stamp, ffprobe, ffmpeg)


def _match_anchor(source_by_stream: dict[int, list[tuple[int, dict]]], anchor_packets: list[dict]):
    """Match each elementary stream independently while preserving its packet order."""
    streams = sorted({p['stream'] for p in anchor_packets})
    found = []
    for stream in streams:
        wanted = [p for p in anchor_packets if p['stream'] == stream]
        hay, positions = source_by_stream.get(stream, ([], {}))
        wanted_hashes = [p['hash'] for p in wanted]
        hits = [i for i in positions.get(wanted_hashes[0], [])
                if [p['hash'] for _, p in hay[i:i + len(wanted)]] == wanted_hashes]
        if len(hits) != 1:
            return None
        for j, anchor_packet in enumerate(wanted):
            source_index, source_packet = hay[hits[0] + j]
            found.append((source_index, source_packet, anchor_packet))
    return (min(x[0] for x in found), max(x[0] for x in found), found, True)


def _seek_packet_offset(canonical: Path, stream_id: int, media_type: str, wanted: list[dict],
                        seek_dts: float, end_dts: float, seek_from_start: bool, ffmpeg: str) -> int:
    """Derive the stream-copy filter offset from the actual bounded FFmpeg seek."""
    output_hashes = []
    command = [ffmpeg, '-hide_banner', '-loglevel', 'error', '-copyts']
    if not seek_from_start:
        command += ['-seek_timestamp', '1', '-ss', f'{seek_dts:.9f}']
    command += ['-i', str(canonical), '-to', f'{end_dts + .5:.9f}', '-map', f'0:{stream_id}', '-c', 'copy']
    if media_type == 'video':
        command += ['-bsf:v', 'h264_mp4toannexb,filter_units=remove_types=7|8|9']
    elif media_type == 'audio':
        command += ['-bsf:a', 'aac_adtstoasc']
    else:
        raise LocalRangeError(f'unsupported stream type in bounded seek: {media_type}')
    command += ['-f', 'framehash', '-hash', 'sha256', 'pipe:1']
    process = subprocess.Popen(command, stdout=subprocess.PIPE, stderr=subprocess.DEVNULL, text=True)
    wanted_hashes = [p['hash'] for p in wanted]
    recent = []
    hits = []
    seen = 0
    try:
        assert process.stdout is not None
        for line in process.stdout:
            line = line.strip()
            if not line or line.startswith('#'):
                continue
            fields = [field.strip() for field in line.split(',')]
            if len(fields) < 6 or not re.fullmatch(r'[0-9a-fA-F]{64}', fields[5]):
                raise LocalRangeError('bounded FFmpeg seek returned an invalid framehash record')
            recent.append(fields[5].lower())
            if len(recent) > len(wanted_hashes):
                del recent[0]
            seen += 1
            if len(recent) == len(wanted_hashes) and recent == wanted_hashes:
                hits.append(seen - len(wanted_hashes))
                if len(hits) > 1:
                    raise LocalRangeError('bounded FFmpeg seek packet run is ambiguous')
        if process.wait() != 0:
            raise LocalRangeError('bounded FFmpeg seek failed')
    finally:
        if process.poll() is None:
            process.kill()
            process.wait()
        if process.stdout:
            process.stdout.close()
    if len(hits) != 1:
        raise LocalRangeError(f'bounded FFmpeg seek did not uniquely locate stream {stream_id} packet run')
    return hits[0]


class _CanonicalPacketIndex:
    """Disk-backed packet index; memory stays bounded by ffprobe/ffmpeg pipe buffers."""

    def __init__(self, db_path: Path | str, canonical: Path, ffmpeg: str, ffprobe: str):
        self.canonical = canonical
        self.db = sqlite3.connect(db_path)
        self.db.execute('PRAGMA journal_mode=OFF')
        self.db.execute('PRAGMA synchronous=OFF')
        self.db.execute('CREATE TABLE packets (stream_id INTEGER, ordinal INTEGER, hash TEXT, pts REAL, dts REAL, duration REAL, pts_ticks INTEGER, dts_ticks INTEGER, duration_ticks INTEGER, keyframe INTEGER, PRIMARY KEY(stream_id, ordinal))')
        self.db.execute('CREATE INDEX packet_hash_lookup ON packets(stream_id, hash, ordinal)')
        self.streams = {}
        try:
            self._probe_packets(ffprobe)
            self._framehash(ffmpeg)
            self.db.execute('CREATE INDEX packet_dts_lookup ON packets(stream_id, dts)')
            self.db.commit()
        except Exception:
            self.db.close()
            raise

    def close(self):
        self.db.close()

    @classmethod
    def open_cached(cls, db_path: Path, canonical: Path, streams: dict):
        index = cls.__new__(cls)
        index.canonical = canonical
        index.db = sqlite3.connect(db_path)
        index.streams = {int(key): tuple(value) for key, value in streams.items()}
        try:
            if not index.db.execute("SELECT 1 FROM sqlite_master WHERE type='table' AND name='packets'").fetchone():
                raise sqlite3.DatabaseError('packet table missing')
            index.canonical_counts = {int(stream_id): int(count) for stream_id, count in index.db.execute(
                'SELECT stream_id,MAX(ordinal)+1 FROM packets GROUP BY stream_id')}
            if not index.canonical_counts:
                raise sqlite3.DatabaseError('packet index is empty')
            if index.db.execute('SELECT 1 FROM packets WHERE hash IS NULL LIMIT 1').fetchone():
                raise sqlite3.DatabaseError('packet hashes are incomplete')
            return index
        except Exception:
            index.db.close()
            raise

    def _probe_packets(self, ffprobe):
        command = [ffprobe, '-v', 'error', '-show_streams', '-show_packets',
                   '-show_entries', 'stream=index,codec_type,codec_name,profile,width,height,sample_rate,channels,time_base:packet=stream_index,pts,pts_time,dts,dts_time,duration,duration_time,flags',
                   '-of', 'compact=p=1:nk=0', str(self.canonical)]
        process = subprocess.Popen(command, stdout=subprocess.PIPE, stderr=subprocess.DEVNULL, text=True)
        ordinals = {}
        batch = []
        try:
            assert process.stdout is not None
            for line in process.stdout:
                values = {}
                parts = line.rstrip('\n').split('|')
                if not parts:
                    continue
                for part in parts[1:]:
                    key, sep, value = part.partition('=')
                    if sep:
                        values[key] = value
                if parts[0] == 'stream':
                    stream_id = int(values['index'])
                    width = values.get('width')
                    height = values.get('height')
                    channels = values.get('channels')
                    self.streams[stream_id] = (values.get('codec_type'), values.get('codec_name'),
                                               values.get('profile'), int(width) if width else None,
                                               int(height) if height else None,
                                               int(values['sample_rate']) if values.get('sample_rate') else None,
                                               int(channels) if channels else None, values.get('time_base'))
                elif parts[0] == 'packet':
                    stream_id = int(values['stream_index'])
                    if not all(values.get(key) not in (None, 'N/A') for key in ('pts', 'pts_time', 'dts', 'dts_time')):
                        raise LocalRangeError(f'incomplete canonical packet timestamps in {self.canonical}')
                    ordinal = ordinals.get(stream_id, 0)
                    ordinals[stream_id] = ordinal + 1
                    batch.append((stream_id, ordinal, None, float(values['pts_time']), float(values['dts_time']),
                                  float(values.get('duration_time') or 0), int(values['pts']), int(values['dts']),
                                  int(values.get('duration') or 0), int('K' in values.get('flags', ''))))
                    if len(batch) >= 4096:
                        self.db.executemany('INSERT INTO packets VALUES (?,?,?,?,?,?,?,?,?,?)', batch)
                        batch.clear()
            if batch:
                self.db.executemany('INSERT INTO packets VALUES (?,?,?,?,?,?,?,?,?,?)', batch)
            if process.wait() != 0:
                raise LocalRangeError(f'ffprobe failed for {self.canonical}')
        finally:
            if process.poll() is None:
                process.kill()
                process.wait()
            if process.stdout:
                process.stdout.close()
        self.canonical_counts = ordinals

    def _framehash(self, ffmpeg):
        for stream_id, stream in self.streams.items():
            command = [ffmpeg, '-hide_banner', '-loglevel', 'error', '-i', str(self.canonical),
                       '-map', f'0:{stream_id}', '-c', 'copy']
            codec = stream[1]
            if codec == 'h264':
                command += ['-bsf:v', 'h264_mp4toannexb,filter_units=remove_types=7|8|9']
            elif codec == 'aac':
                command += ['-bsf:a', 'aac_adtstoasc']
            command += ['-f', 'framehash', '-hash', 'sha256', 'pipe:1']
            process = subprocess.Popen(command, stdout=subprocess.PIPE, stderr=subprocess.DEVNULL, text=True)
            ordinal = 0
            batch = []
            try:
                assert process.stdout is not None
                for line in process.stdout:
                    line = line.strip()
                    if not line or line.startswith('#'):
                        continue
                    fields = [field.strip() for field in line.split(',')]
                    if len(fields) < 6 or not re.fullmatch(r'[0-9a-fA-F]{64}', fields[5]):
                        raise LocalRangeError(f'invalid framehash record for {self.canonical}')
                    batch.append((fields[5].lower(), stream_id, ordinal))
                    ordinal += 1
                    if len(batch) >= 4096:
                        self.db.executemany('UPDATE packets SET hash=? WHERE stream_id=? AND ordinal=?', batch)
                        batch.clear()
                if batch:
                    self.db.executemany('UPDATE packets SET hash=? WHERE stream_id=? AND ordinal=?', batch)
                if process.wait() != 0:
                    raise LocalRangeError(f'ffmpeg framehash failed for stream {stream_id} in {self.canonical}')
            finally:
                if process.poll() is None:
                    process.kill()
                    process.wait()
                if process.stdout:
                    process.stdout.close()
            if ordinal != self.canonical_counts.get(stream_id, 0):
                raise LocalRangeError(f'canonical packet/framehash count differs for stream {stream_id} in {self.canonical}: {ordinal} vs {self.canonical_counts.get(stream_id, 0)}')
        missing = self.db.execute('SELECT 1 FROM packets WHERE hash IS NULL LIMIT 1').fetchone()
        if missing:
            raise LocalRangeError(f'canonical packet hashes are incomplete for {self.canonical}')

    def match(self, stream_id: int, wanted: list[dict]):
        hashes = [p['hash'] for p in wanted]
        if not hashes:
            return None
        if len(hashes) > 1:
            candidates = self.db.execute(
                'SELECT a.ordinal FROM packets a JOIN packets b ON b.stream_id=a.stream_id AND b.ordinal=a.ordinal+1 '
                'WHERE a.stream_id=? AND a.hash=? AND b.hash=? ORDER BY a.ordinal', (stream_id, hashes[0], hashes[1]))
        else:
            candidates = self.db.execute('SELECT ordinal FROM packets WHERE stream_id=? AND hash=? ORDER BY ordinal',
                                         (stream_id, hashes[0]))
        matched = None
        for candidate in candidates:
            start = candidate[0]
            rows = self.db.execute('SELECT stream_id,ordinal,hash,pts,dts,duration,pts_ticks,dts_ticks,duration_ticks,keyframe '
                                   'FROM packets WHERE stream_id=? AND ordinal>=? AND ordinal<? ORDER BY ordinal',
                                   (stream_id, start, start + len(hashes))).fetchall()
            if len(rows) == len(hashes) and [row[2] for row in rows] == hashes:
                if matched is not None:
                    return None
                matched = (start, rows)
        return matched

    @staticmethod
    def as_packet(row):
        return {'stream': row[0], 'ordinal': row[1], 'hash': row[2], 'pts': row[3], 'dts': row[4],
                'duration': row[5], 'pts_ticks': row[6], 'dts_ticks': row[7],
                'duration_ticks': row[8], 'key': bool(row[9])}

    def range(self, stream_id: int, start: int, end: int) -> list[dict]:
        rows = self.db.execute('SELECT stream_id,ordinal,hash,pts,dts,duration,pts_ticks,dts_ticks,duration_ticks,keyframe '
                               'FROM packets WHERE stream_id=? AND ordinal>=? AND ordinal<? ORDER BY ordinal',
                               (stream_id, start, end)).fetchall()
        return [self.as_packet(row) for row in rows]

    def match_proof(self, stream_id: int, proof: dict):
        """Rebase a published segment using its bounded count and ordered digest."""
        count = int(proof['end']) - int(proof['start'])
        if count <= 0:
            return None
        candidates = self.db.execute(
            'SELECT a.ordinal FROM packets a JOIN packets b ON b.stream_id=a.stream_id AND b.ordinal=a.ordinal+? '
            'WHERE a.stream_id=? AND a.hash=? AND b.hash=? ORDER BY a.ordinal',
            (count - 1, stream_id, proof.get('first_packet_hash'), proof.get('last_packet_hash')))
        unique = None
        exact = None
        match_count = 0
        for (start,) in candidates:
            packets = self.range(stream_id, start, start + count)
            if len(packets) != count:
                continue
            signature = hashlib.sha256('\n'.join(p['hash'] for p in packets).encode()).hexdigest()
            if signature != proof.get('packet_sha256'):
                continue
            item = (start, packets)
            match_count += 1
            unique = item
            if (abs(packets[0]['pts'] - float(proof.get('source_pts', packets[0]['pts']))) <= .002 and
                    abs(packets[0]['dts'] - float(proof.get('source_dts', packets[0]['dts']))) <= .002):
                exact = item
        return unique if match_count == 1 else exact

    def preceding_keyframe(self, stream_id: int, before_dts: float):
        row = self.db.execute('SELECT dts FROM packets WHERE stream_id=? AND keyframe=1 AND dts<? ORDER BY ordinal DESC LIMIT 1',
                              (stream_id, before_dts)).fetchone()
        return row[0] if row else None

    def count_between(self, stream_id: int, start_dts: float, end_dts: float) -> int:
        return self.db.execute('SELECT COUNT(*) FROM packets WHERE stream_id=? AND dts>=? AND dts<?',
                               (stream_id, start_dts, end_dts)).fetchone()[0]

    def count_through(self, stream_id: int, start_dts: float, end_dts: float) -> int:
        return self.db.execute('SELECT COUNT(*) FROM packets WHERE stream_id=? AND dts>=? AND dts<=?',
                               (stream_id, start_dts, end_dts)).fetchone()[0]

    def extent(self, stream_id: int):
        """Return the source PTS extent without materializing its packet stream."""
        return self.db.execute('SELECT MIN(pts), MAX(pts+duration) FROM packets WHERE stream_id=?',
                               (stream_id,)).fetchone()


def compact_cache_to_canonical(cache, canonical: Path, *, ffmpeg: str = 'ffmpeg',
                               ffprobe: str = 'ffprobe') -> int:
    """Prove segment runs against a disk-backed canonical packet index, then compact."""
    entries = cache.snapshot()
    if not any(item.get('status') in ('cached', 'published') for item in entries):
        return 0
    try:
        if canonical.is_symlink() or not canonical.is_file():
            raise LocalRangeError(f'canonical source is not a regular non-symlink file: {canonical}')
        canonical = canonical.resolve(strict=True)
    except OSError as exc:
        raise LocalRangeError(f'cannot inspect canonical source {canonical}: {exc}') from exc
    if not canonical.is_file():
        raise LocalRangeError(f'canonical source is not a regular file: {canonical}')
    state = canonical.stat()
    size, mtime, inode = state.st_size, state.st_mtime_ns, state.st_ino
    if all(item.get('status') == 'published' and item.get('canonical') == str(canonical) and
           item.get('canonical_size') == size and item.get('canonical_mtime_ns') == mtime and
           item.get('canonical_inode') == inode for item in entries):
        return cache.compact({})
    digest, size, mtime, inode = _stable_digest(canonical)
    proofs = {}
    previous_ends = {}
    previous_sequence = None
    previous_discontinuity = None
    # An empty filename gives SQLite a private, temporary disk database.
    # A killed proof worker cannot strand a named packet index in the spool.
    # Reusable source indexes elsewhere still receive an explicit path.
    with closing(_CanonicalPacketIndex('', canonical, ffmpeg, ffprobe)) as index:
       media_streams = index.streams
       stream_types = [stream[0] for stream in media_streams.values()]
       if len(stream_types) != 2 or set(stream_types) != {'video', 'audio'}:
           raise LocalRangeError(f'canonical compaction supports one video and one audio stream, found {stream_types}')
       video_stream_id = next(sid for sid, value in media_streams.items() if value[0] == 'video')
       for entry in entries:
        if previous_sequence is None or entry['sequence'] != previous_sequence + 1 or entry['discontinuity'] != previous_discontinuity:
            previous_ends = {}
        previous_sequence, previous_discontinuity = entry['sequence'], entry['discontinuity']
        if entry.get('status') not in ('cached', 'published'):
            previous_ends = {}
            continue
        old_pts_offset = float(entry.get('pts_offset', 0.0))
        old_dts_offset = float(entry.get('dts_offset', 0.0))
        if entry.get('status') == 'published':
            ranges = entry.get('ranges') or {}
            rebased = {}
            shifts = {}
            earliest = min(float(value['source_dts']) for value in ranges.values())
            seek_dts = index.preceding_keyframe(video_stream_id, earliest)
            seek_from_start = seek_dts is None
            if seek_from_start:
                seek_dts = earliest
            for sid_text, old in ranges.items():
                sid = int(sid_text)
                match = index.match_proof(sid, old)
                if match is None:
                    raise LocalRangeError(f'canonical replacement does not uniquely prove segment {entry["sequence"]} stream {sid}')
                start, selected = match
                end = start + len(selected)
                if sid in previous_ends and start != previous_ends[sid]:
                    previous_ends = {}
                previous_ends[sid] = end
                first, last = selected[0], selected[-1]
                new = dict(old, start=start, end=end, source_pts=first['pts'], source_dts=first['dts'],
                           source_end_dts=last['dts'] + last['duration'],
                           source_dts_ticks=first['dts_ticks'],
                           source_end_dts_ticks=last['dts_ticks'] + last['duration_ticks'],
                           seek_dts=seek_dts, seek_from_start=seek_from_start)
                new['seek_start'] = (0 if seek_from_start else
                    index.count_through(sid, seek_dts, first['dts']) if new['media_type'] == 'audio' else
                    index.count_between(sid, seek_dts, first['dts']))
                new['seek_start'] = _seek_packet_offset(canonical, sid, new['media_type'], selected,
                    seek_dts, last['dts'] + last['duration'], seek_from_start, ffmpeg)
                shift_pts = float(old.get('source_pts', first['pts'])) + old_pts_offset - first['pts']
                shift_dts = float(old.get('source_dts', first['dts'])) + old_dts_offset - first['dts']
                shifts[sid] = (shift_pts, shift_dts)
                rebased[sid_text] = new
            if video_stream_id not in shifts:
                raise LocalRangeError(f'canonical replacement lacks video timestamp mapping for segment {entry["sequence"]}')
            proofs[f'{entry["discontinuity"]}:{entry["sequence"]}'] = {
                'canonical': str(canonical), 'canonical_sha256': digest, 'canonical_size': size,
                'canonical_mtime_ns': mtime, 'canonical_inode': inode, 'ranges': rebased,
                'segment_sha256': entry.get('segment_sha256'), 'blob': entry.get('compacted_blob'),
                'pts_offset': shifts[video_stream_id][0], 'dts_offset': shifts[video_stream_id][1]}
            continue
        blob = cache.directory / entry.get('blob', entry.get('compacted_blob', ''))
        segment = _probe(blob, ffprobe, ffmpeg)
        if not _same_stream_map(segment['streams'], media_streams):
            raise LocalRangeError(f'canonical stream map differs for segment {entry["sequence"]}: {segment["streams"]!r} != {media_streams!r}')
        pairs = {}
        for sid in sorted(media_streams):
            wanted = [p for p in segment['packets'] if p['stream'] == sid]
            match = index.match(sid, wanted)
            if match is None:
                # A failed cached entry is a gap; only this sequence remains uncompactable.
                previous_ends = {}
                continue
            pairs[sid] = (match[0], match[1], wanted)
        if len(pairs) != len(media_streams):
            continue
        video_packets = pairs[video_stream_id][1]
        if not video_packets or not video_packets[0][-1]:
            raise LocalRangeError(f'canonical range lacks a verified video keyframe at segment {entry["sequence"]}')
        earliest = min(rows[0][4] for _, rows, _ in pairs.values())
        seek_dts = index.preceding_keyframe(video_stream_id, earliest)
        seek_from_start = seek_dts is None
        if seek_from_start:
            seek_dts = earliest
        ranges = {}
        shifts = {}
        for sid, (start, rows, wanted) in pairs.items():
            selected = [index.as_packet(row) for row in rows]
            if sid in previous_ends and start != previous_ends[sid]:
                previous_ends = {}
            previous_ends[sid] = start + len(selected)
            signature = hashlib.sha256('\n'.join(p['hash'] for p in selected).encode()).hexdigest()
            if signature != hashlib.sha256('\n'.join(p['hash'] for p in wanted).encode()).hexdigest():
                raise LocalRangeError(f'canonical packet signature differs at segment {entry["sequence"]}')
            shift_pts = wanted[0]['pts'] - selected[0]['pts']
            shift_dts = wanted[0]['dts'] - selected[0]['dts']
            if abs(shift_pts - shift_dts) > .002:
                raise LocalRangeError(f'canonical timestamp mapping differs at segment {entry["sequence"]}')
            shifts[sid] = (shift_pts, shift_dts)
            end_packet = selected[-1]
            seek_count = _seek_packet_offset(canonical, sid, media_streams[sid][0], selected,
                                             seek_dts, end_packet['dts'] + end_packet['duration'],
                                             seek_from_start, ffmpeg)
            ranges[str(sid)] = {'start': start, 'end': start + len(selected), 'packet_sha256': signature,
                'source_pts': selected[0]['pts'], 'source_dts': selected[0]['dts'],
                'source_end_dts': end_packet['dts'] + end_packet['duration'],
                'media_type': media_streams[sid][0], 'first_packet_hash': selected[0]['hash'],
                'last_packet_hash': end_packet['hash'], 'source_dts_ticks': selected[0]['dts_ticks'],
                'source_end_dts_ticks': end_packet['dts_ticks'] + end_packet['duration_ticks'],
                'time_base': media_streams[sid][7], 'seek_dts': seek_dts,
                'seek_from_start': seek_from_start, 'seek_start': max(0, seek_count)}
        if video_stream_id not in shifts:
            raise LocalRangeError(f'canonical packet proof lacks video timestamp mapping at segment {entry["sequence"]}')
        video_selected = [index.as_packet(row) for row in video_packets]
        actual_duration = video_selected[-1]['dts'] + video_selected[-1]['duration'] - video_selected[0]['dts']
        if actual_duration <= 0 or abs(actual_duration - float(entry['duration'])) > .03:
            raise LocalRangeError(f'canonical duration differs at segment {entry["sequence"]}')
        proofs[f'{entry["discontinuity"]}:{entry["sequence"]}'] = {
            'canonical': str(canonical), 'canonical_sha256': digest, 'canonical_size': size,
            'canonical_mtime_ns': mtime, 'canonical_inode': inode, 'ranges': ranges,
            'segment_sha256': entry.get('sha256', entry.get('segment_sha256')),
            'blob': entry.get('blob', entry.get('compacted_blob')),
            'pts_offset': shifts[video_stream_id][0], 'dts_offset': shifts[video_stream_id][1]}
    if _stable_digest(canonical) != (digest, size, mtime, inode):
        raise LocalRangeError(f'canonical source changed during packet proof: {canonical}')
    return cache.compact(proofs)


def extract_published_range(entry: dict, cache_dir: Path, *, ffmpeg: str = 'ffmpeg',
                            ffprobe: str = 'ffprobe') -> bytes:
    """Extract and recheck one compacted range; never fall back to the network."""
    try:
        source = Path(entry.get('canonical', '')).resolve(strict=True)
    except OSError as exc:
        raise LocalRangeError(f'published canonical source is missing for segment {entry.get("sequence")}: {exc}') from exc
    state = source.stat()
    if (state.st_size != entry.get('canonical_size') or state.st_mtime_ns != entry.get('canonical_mtime_ns') or
            state.st_ino != entry.get('canonical_inode')):
        raise LocalRangeError(f'published canonical source changed for segment {entry.get("sequence")}')
    ranges = entry.get('ranges')
    if not isinstance(ranges, dict) or not ranges:
        raise LocalRangeError(f'published range proof is missing for segment {entry.get("sequence")}')
    with tempfile.TemporaryDirectory(dir=str(cache_dir)) as tmp:
        output = Path(tmp) / 'published-range.ts'
        if not all('media_type' in item and 'source_end_dts' in item for item in ranges.values()):
            raise LocalRangeError(f'published range lacks bounded seek metadata for segment {entry.get("sequence")}')
        video_ids = [sid for sid, item in ranges.items() if item['media_type'] == 'video']
        audio_ids = [sid for sid, item in ranges.items() if item['media_type'] == 'audio']
        if len(video_ids) != 1 or len(audio_ids) != 1:
            raise LocalRangeError(f'published range has unsupported streams for segment {entry.get("sequence")}')
        start = min(float(item['seek_dts']) for item in ranges.values())
        end = max(float(item['source_end_dts']) for item in ranges.values())
        duration = end - start
        if duration <= 0:
            raise LocalRangeError(f'published range has invalid bounded seek duration for segment {entry.get("sequence")}')
        command = [ffmpeg, '-hide_banner', '-loglevel', 'error', '-y']
        if not all(item.get('seek_from_start') for item in ranges.values()):
            command += ['-seek_timestamp', '1', '-ss', f'{start:.9f}']
        command += ['-copyts', '-i', str(source), '-to', f'{end + 0.5:.9f}']
        for stream_id in sorted(ranges, key=int):
            command += ['-map', f'0:{stream_id}']
        video_id, audio_id = int(video_ids[0]), int(audio_ids[0])
        video_proof, audio_proof = ranges[str(video_id)], ranges[str(audio_id)]
        def ordinal_filter(proof):
            count = proof['end'] - proof['start']
            return f"noise=drop='lt(n\\,{proof['seek_start']})+gte(n\\,{proof['seek_start'] + count})':amount=0"
        command += ['-c', 'copy', '-bsf:v', ordinal_filter(video_proof), '-bsf:a', ordinal_filter(audio_proof),
                    '-avoid_negative_ts', 'disabled', '-muxdelay', '0', '-muxpreload', '0',
                    '-mpegts_copyts', '1', '-output_ts_offset', str(entry.get('pts_offset', 0)),
                    '-f', 'mpegts', str(output)]
        result = subprocess.run(command, capture_output=True, text=True)
        if result.returncode or not output.is_file() or output.stat().st_size < 188:
            size = output.stat().st_size if output.is_file() else 0
            raise LocalRangeError(f'published range extraction failed for segment {entry.get("sequence")} (exit {result.returncode}, bytes {size}, seek {start:.3f}+{duration:.3f}): {result.stderr.strip()}')
        extracted = _probe(output, ffprobe, ffmpeg)
        output_by_type = {value[0]: sid for sid, value in extracted['streams'].items()}
        for stream_id, proof in ranges.items():
            media_type = proof['media_type']
            output_stream = output_by_type.get(media_type)
            if output_stream is None:
                raise LocalRangeError(f'published range lost stream {media_type} for segment {entry.get("sequence")}')
            packets = [p for p in extracted['packets'] if p['stream'] == output_stream]
            signature = hashlib.sha256('\n'.join(p['hash'] for p in packets).encode()).hexdigest()
            if signature != proof['packet_sha256']:
                first = packets[0]['dts'] if packets else None
                last = packets[-1]['dts'] if packets else None
                expected_hashes = proof.get('packet_hashes', [])
                first_index = expected_hashes.index(packets[0]['hash']) if packets and packets[0]['hash'] in expected_hashes else None
                raise LocalRangeError(f'published range packet proof failed for segment {entry.get("sequence")} ({media_type}, got {len(packets)} packets {first}..{last}, expected DTS {proof["source_dts"]}..{proof["source_end_dts"]}, count {proof["end"] - proof["start"]}, first packet index in expected range {first_index}, boundary hashes {packets[0]["hash"][:12] if packets else "none"}/{packets[-1]["hash"][:12] if packets else "none"} != {proof.get("first_packet_hash", "")[:12]}/{proof.get("last_packet_hash", "")[:12]}, digest {signature[:12]} != {proof["packet_sha256"][:12]})')
        return output.read_bytes()


def _remux_gap_run(source: Path, packet_index: _CanonicalPacketIndex, streams: dict, lm: list, rm: list,
                   gap_records: list, shift_pts: float, shift_dts: float,
                   cadence_by_stream: dict, cache_dir: Path, ffmpeg: str, ffprobe: str):
    """Partition an anchored run using disk-backed ordinal ranges, one segment at a time."""
    video_ids = [sid for sid, stream in streams.items() if stream[0] == 'video']
    audio_ids = [sid for sid, stream in streams.items() if stream[0] == 'audio']
    if len(video_ids) != 1 or len(audio_ids) != 1 or set(video_ids + audio_ids) != set(streams):
        raise LocalRangeError('consecutive local recovery supports one video and one audio stream')
    video_id, audio_id = video_ids[0], audio_ids[0]
    ordinal_ranges = {}
    for sid in streams:
        left = [i for i, packet, _ in lm if packet['stream'] == sid]
        right = [i for i, packet, _ in rm if packet['stream'] == sid]
        if not left or not right:
            raise LocalRangeError(f'anchor lacks packets for stream {sid}')
        lo, hi = max(left), min(right)
        if hi <= lo + 1:
            raise LocalRangeError(f'empty local interval for stream {sid}')
        ordinal_ranges[sid] = (lo + 1, hi)

    video_start, video_end = ordinal_ranges[video_id]
    first_video = packet_index.range(video_id, video_start, video_start + 1)[0]
    video_start_dts = first_video['dts']
    video_cuts = [video_start]
    cumulative = 0.0
    for record in gap_records[:-1]:
        cumulative += float(record.duration)
        target = video_start_dts + cumulative
        tolerance = max(0.03, cadence_by_stream[video_id][1])
        row = packet_index.db.execute(
            'SELECT ordinal FROM packets WHERE stream_id=? AND ordinal>? AND ordinal<? AND keyframe=1 '
            'ORDER BY ABS(dts-?), ordinal LIMIT 1',
            (video_id, video_cuts[-1], video_end, target)).fetchone()
        if row is None:
            raise LocalRangeError('missing keyframe at an interior local segment boundary')
        cut = row[0]
        cut_packet = packet_index.range(video_id, cut, cut + 1)[0]
        if abs(cut_packet['dts'] - target) > tolerance:
            raise LocalRangeError('video keyframe does not align with playlist segment boundary')
        video_cuts.append(cut)
    video_cuts.append(video_end)
    if any(a >= b for a, b in zip(video_cuts, video_cuts[1:])):
        raise LocalRangeError('empty video segment in local interval')

    boundaries = [video_start_dts]
    cumulative = 0.0
    for record in gap_records:
        cumulative += float(record.duration)
        boundaries.append(video_start_dts + cumulative)
    audio_start, audio_end = ordinal_ranges[audio_id]
    audio_cuts = [audio_start]
    for boundary in boundaries[1:-1]:
        row = packet_index.db.execute(
            'SELECT MIN(ordinal) FROM packets WHERE stream_id=? AND ordinal>=? AND ordinal<? AND dts>=?',
            (audio_id, audio_cuts[-1], audio_end, boundary)).fetchone()
        audio_cuts.append(row[0] if row and row[0] is not None else audio_end)
    audio_cuts.append(audio_end)
    if any(a >= b for a, b in zip(audio_cuts, audio_cuts[1:])):
        raise LocalRangeError('empty audio segment in local interval')
    ranges_by_segment = []
    for idx, record in enumerate(gap_records):
        by_stream = {video_id: (video_cuts[idx], video_cuts[idx + 1]),
                     audio_id: (audio_cuts[idx], audio_cuts[idx + 1])}
        for sid in streams:
            start, end = by_stream[sid]
            packet_count = end - start
            if packet_count <= 0:
                raise LocalRangeError(f'empty stream {sid} in segment {record.sequence}')
            cadence, tolerance = cadence_by_stream[sid]
            previous = None
            cursor = packet_index.db.execute(
                'SELECT dts,duration,keyframe FROM packets WHERE stream_id=? AND ordinal>=? AND ordinal<? ORDER BY ordinal',
                (sid, start, end))
            first = last = None
            for dts, duration, keyframe in cursor:
                if first is None:
                    first = (dts, duration, keyframe)
                if abs(duration - cadence) > tolerance or (
                        previous is not None and abs((dts - previous) - cadence) > tolerance):
                    raise LocalRangeError(f'packet cadence is not continuous in segment {record.sequence}')
                previous = dts
                last = (dts, duration, keyframe)
            if first is None or last is None:
                raise LocalRangeError(f'empty stream {sid} in segment {record.sequence}')
            by_stream[sid] = (start, end, first, last)
        video = by_stream[video_id]
        if not video[2][2]:
            raise LocalRangeError(f'video segment {record.sequence} does not start on a keyframe')
        actual = video[3][0] + video[3][1] - video[2][0]
        if abs(actual - float(record.duration)) > 0.03:
            raise LocalRangeError(f'video duration for segment {record.sequence} differs from playlist')
        ranges_by_segment.append(by_stream)

    with tempfile.TemporaryDirectory(dir=str(cache_dir)) as tmp:
        paths = [Path(tmp) / f'range-{i}.ts' for i in range(len(gap_records))]
        cmd = [ffmpeg, '-hide_banner', '-loglevel', 'error', '-y', '-copyts', '-i', str(source)]
        output_streams = sorted(streams)
        for idx, path in enumerate(paths):
            for sid in output_streams:
                cmd += ['-map', f'0:{sid}']
            video_start_ord, video_end_ord = ranges_by_segment[idx][video_id][:2]
            audio_start_ord, audio_end_ord = ranges_by_segment[idx][audio_id][:2]
            cmd += ['-c', 'copy', '-bsf:v',
                    f"noise=drop='lt(n\\,{video_start_ord})+gte(n\\,{video_end_ord})':amount=0",
                    '-bsf:a', f"noise=drop='lt(n\\,{audio_start_ord})+gte(n\\,{audio_end_ord})':amount=0",
                    '-avoid_negative_ts', 'disabled', '-muxdelay', '0', '-muxpreload', '0',
                    '-mpegts_copyts', '1', '-output_ts_offset', f'{shift_pts:.9f}',
                    '-f', 'mpegts', str(path)]
        remux = subprocess.run(cmd, capture_output=True, text=True)
        if remux.returncode:
            raise LocalRangeError('ffmpeg multi-segment extraction failed: ' + remux.stderr.strip())
        for idx, (record, path) in enumerate(zip(gap_records, paths)):
            if not path.exists() or path.stat().st_size < 188:
                raise LocalRangeError(f'ffmpeg produced an empty local segment {record.sequence}')
            if path.stat().st_size > _MAX_RECOVERED_SEGMENT_BYTES:
                raise LocalRangeError(f'local segment {record.sequence} exceeds bounded recovery size limit')
            raw = path.read_bytes()
            actual_media = _probe(path, ffprobe)
            actual_by_type = {actual_media['streams'][sid][0]: sid for sid in actual_media['streams']}
            if set(actual_by_type) != {'video', 'audio'}:
                raise LocalRangeError('remux changed the local stream map')
            signature = {}
            for sid in streams:
                source_type = streams[sid][0]
                out_id = actual_by_type[source_type]
                got = [p for p in actual_media['packets'] if p['stream'] == out_id]
                start, end = ranges_by_segment[idx][sid][:2]
                wanted = packet_index.range(sid, start, end)
                if [p['hash'] for p in got] != [p['hash'] for p in wanted]:
                    raise LocalRangeError(f'local segment {record.sequence} packet hashes differ for {source_type}')
                if any(abs(a['pts'] - (b['pts'] + shift_pts)) > 0.002 or
                       abs(a['dts'] - (b['dts'] + shift_dts)) > 0.002
                       for a, b in zip(got, wanted)):
                    raise LocalRangeError(f'local segment {record.sequence} timestamps differ for {source_type}')
                signature[sid] = [(p['hash'], p['pts'], p['dts']) for p in got]
            yield (record, raw, signature, sum(end - start for start, end, *_ in ranges_by_segment[idx].values()))


def _stable_digest(path: Path) -> tuple[str, int, int, int]:
    before = path.stat()
    digest = hashlib.sha256()
    with path.open('rb') as stream:
        for block in iter(lambda: stream.read(1024 * 1024), b''):
            digest.update(block)
    after = path.stat()
    state = lambda s: (s.st_size, s.st_mtime_ns, s.st_ino)
    if state(before) != state(after):
        raise LocalRangeError(f'local source changed while verifying: {path}')
    return digest.hexdigest(), after.st_size, after.st_mtime_ns, after.st_ino


def load_config(path: str, session_id: str, rendition_id: str) -> list[Path]:
    """Load sources for an exact capture from the trusted server config."""
    try:
        data = json.loads(Path(path).read_text(encoding='utf-8'))
    except (OSError, ValueError) as exc:
        raise LocalRangeError(f'cannot read REWIND_LOCAL_RANGES: {exc}') from exc
    if not isinstance(data, dict) or data.get('version') != 1:
        raise LocalRangeError('unsupported REWIND_LOCAL_RANGES version')
    captures = data.get('captures')
    if not isinstance(captures, list):
        raise LocalRangeError('local range descriptor requires a captures list')
    for entry in captures:
        if (not isinstance(entry, dict) or not isinstance(entry.get('session_id'), str) or not entry['session_id'] or
                not isinstance(entry.get('rendition_id'), str) or not entry['rendition_id'] or
                not isinstance(entry.get('sources'), list) or not entry['sources'] or
                any(not isinstance(p, str) or not Path(p).is_absolute() for p in entry['sources'])):
            raise LocalRangeError('each local range capture needs IDs and absolute source paths')
    matches = [entry for entry in captures if isinstance(entry, dict) and
               entry.get('session_id') == session_id and entry.get('rendition_id') == rendition_id]
    if not matches:
        return []
    if len(matches) != 1:
        raise LocalRangeError('local range descriptor has duplicate entries for this capture')
    sources = matches[0].get('sources')
    if not isinstance(sources, list) or not sources or any(not isinstance(p, str) or not Path(p).is_absolute() for p in sources):
        raise LocalRangeError('local range descriptor requires absolute source paths')
    return [Path(p) for p in sources]


def _signature_summary(signature: dict[int, list[tuple[str, float, float]]]) -> dict:
    summary = {}
    for stream_id, packets in signature.items():
        digest = hashlib.sha256()
        for packet_hash, pts, dts in packets:
            digest.update(packet_hash.encode('ascii'))
            digest.update(f'\n{round(pts * 1000)}:{round(dts * 1000)}\n'.encode('ascii'))
        summary[stream_id] = (len(packets), digest.hexdigest())
    return summary


def _spool_segment(spool_dir: Path, key: tuple[int, int], raw: bytes) -> Path:
    path = spool_dir / f'{key[0]}-{key[1]}.ts'
    path.write_bytes(raw)
    return path


def _reuse_missing_impl(cache, records, session_id: str, rendition_id: str, source_paths: list[Path],
                        spool_dir: Path, ffmpeg: str = 'ffmpeg', ffprobe: str = 'ffprobe') -> dict[tuple[int, int], Path]:
    """Reuse exact consecutive TS intervals bracketed by unique cached anchors."""
    if not source_paths:
        return {}
    snapshot = cache.snapshot()
    by_key = {(int(e['discontinuity']), int(e['sequence'])): e for e in snapshot if e.get('status') == 'cached'}
    record_by_key = {(r.discontinuity, r.sequence): r for r in records}
    missing = {key for key in record_by_key if key not in by_key}
    if not missing:
        return {}
    cached_by_disc = {}
    for disc, sequence in by_key:
        if (disc, sequence) not in record_by_key:
            continue
        cached_by_disc.setdefault(disc, []).append(sequence)
    for sequences in cached_by_disc.values():
        sequences.sort()
    needed_anchor_keys = set()
    for disc, sequence in missing:
        sequences = cached_by_disc.get(disc, [])
        position = bisect.bisect_left(sequences, sequence)
        lower = sequences[:position]
        upper = sequences[position:]
        if lower and upper:
            needed_anchor_keys.update(((disc, lower[-1]), (disc, upper[0])))
        elif len(lower) >= 2:
            needed_anchor_keys.update(((disc, lower[-2]), (disc, lower[-1])))
        elif len(upper) >= 2:
            needed_anchor_keys.update(((disc, upper[0]), (disc, upper[1])))
    anchors = []
    for key in sorted(needed_anchor_keys):
        entry = by_key[key]
        local = _probe(cache.directory / entry['blob'], ffprobe)
        if len(local['packets']) >= 2:
            anchors.append((key, local))
    if len(anchors) < 2:
        raise LocalRangeError('configured local source has no pair of cached original segment anchors')
    result = {}
    result_signatures = {}
    debug = []
    verified_proofs = []
    outside_by_source = []
    source_failures = []
    for source in source_paths:
        source = source.resolve(strict=True)
        if not source.is_file():
            raise LocalRangeError(f'local source is not a regular file: {source}')
        source_key = str(source)
        stamp = _file_stamp(source)
        previous_runtime = _runtime_source_stamps.get(source_key)
        if previous_runtime is not None and previous_runtime[0] != stamp:
            raise LocalRangeError(f'local source changed after verification: {source}')
        persisted = cache.directory / 'local-verification'
        persisted.mkdir(parents=True, exist_ok=True)
        identity_key = hashlib.sha256(source_key.encode()).hexdigest()
        identity_memo = persisted / f'source-{identity_key}.json'
        previous = None
        try:
            previous = json.loads(identity_memo.read_text(encoding='utf-8'))
        except (OSError, ValueError, TypeError):
            # An incomplete identity memo cannot authorize reuse; the stable content
            # digest and packet proof below will rebuild it.
            pass
        if previous and previous.get('path') == source_key and tuple(previous.get('stamp', ())) != stamp:
            raise LocalRangeError(f'local source changed after verification: {source}')
        index_path = persisted / f'index-{identity_key}.sqlite'
        packet_index = None
        digest = None
        if (previous and previous.get('path') == source_key and previous.get('packet_format') == _PACKET_FORMAT_VERSION
                and tuple(previous.get('stamp', ())) == stamp and previous.get('sha256')
                and index_path.is_file()):
            digest = previous['sha256']
            try:
                packet_index = _CanonicalPacketIndex.open_cached(index_path, source, previous['streams'])
            except (OSError, ValueError, TypeError, KeyError, sqlite3.DatabaseError):
                packet_index = None
        if packet_index is None:
            digest, size, mtime, inode = _stable_digest(source)
            if (size, mtime, inode) != stamp:
                raise LocalRangeError(f'local source changed after verification: {source}')
            if previous_runtime is not None and previous_runtime[1] != digest:
                raise LocalRangeError(f'local source changed after verification: {source}')
            if (previous and previous.get('path') == source_key and tuple(previous.get('stamp', ())) == stamp and
                    previous.get('sha256') != digest):
                raise LocalRangeError(f'local source changed after verification: {source}')
            try:
                index_path.unlink()
            except FileNotFoundError:
                pass
            packet_index = _CanonicalPacketIndex(index_path, source, ffmpeg, ffprobe)
        _runtime_source_stamps[source_key] = (stamp, digest)
        size, mtime, _inode = stamp
        with tempfile.TemporaryDirectory(dir=str(cache.directory)) as index_tmp:
            try:
                media = {'streams': packet_index.streams}
                _atomic_json(identity_memo, {'path': source_key, 'sha256': digest, 'stamp': list(stamp),
                                            'packet_format': _PACKET_FORMAT_VERSION,
                                            'streams': {str(k): list(v) for k, v in media['streams'].items()}})
                memo = persisted / f'{digest}.json'
                _atomic_json(memo, {'packet_format': _PACKET_FORMAT_VERSION,
                                    'sha256': digest, 'size': size, 'mtime_ns': mtime,
                                    'streams': {str(k): list(v) for k, v in media['streams'].items()}})
                matched = []
                for key, anchor in anchors:
                    if not _same_stream_map(media['streams'], anchor['streams']):
                        debug.append(f'{source.name} stream map differs for anchor {key}')
                        continue
                    pairs = []
                    complete = True
                    for stream_id in sorted({p['stream'] for p in anchor['packets']}):
                        wanted = [p for p in anchor['packets'] if p['stream'] == stream_id]
                        found = packet_index.match(stream_id, wanted)
                        if not found:
                            complete = False
                            break
                        start, rows = found
                        pairs.extend((start + offset, packet_index.as_packet(row), packet)
                                     for offset, (row, packet) in enumerate(zip(rows, wanted)))
                    if complete and pairs:
                        video_streams = [sid for sid, stream in media['streams'].items() if stream[0] == 'video']
                        if len(video_streams) != 1:
                            raise LocalRangeError('cannot classify local source coverage without exactly one video stream')
                        video_pairs = [item for item in pairs if item[1]['stream'] == video_streams[0]]
                        start = min(packet['dts'] for _, packet, _ in video_pairs)
                        end = max(packet['dts'] + packet['duration'] for _, packet, _ in video_pairs)
                        matched.append((key, start, end, anchor['packets'], pairs, True))
                    else:
                        debug.append(f'{source.name} packet run did not match anchor {key}')
                matched.sort(key=lambda x: x[1])
                debug.append(f'{source.name}: {len(matched)} unique packet anchors')
                if not matched:
                    source_failures.append(f'{source}: no unique cached segment anchor matched')
                    outside_by_source.append(set())
                    continue
                for left_i, left in enumerate(matched):
                    for right in matched[left_i + 1:]:
                        (ld, ls), lstart, lend, lp, lm, left_complete = left
                        (rd, rs), rstart, rend, rp, rm, right_complete = right
                        if ld != rd or rs <= ls or rstart <= lend:
                            continue
                        if not left_complete:
                            continue
                        gap_records = [record_by_key[(ld, seq)] for seq in range(ls + 1, rs)
                                       if (ld, seq) in record_by_key]
                        if len(gap_records) != rs - ls - 1 or not gap_records:
                            continue
                        # Anchors must prove one stable source-to-playlist timestamp translation at both ends.
                        first_left = min(lm, key=lambda x: x[1]['dts'])
                        first_right = min(rm, key=lambda x: x[1]['dts'])
                        shift_pts = first_left[2]['pts'] - first_left[1]['pts']
                        shift_dts = first_left[2]['dts'] - first_left[1]['dts']
                        debug.append(f'pair {ls}->{rs} shift={shift_pts}/{shift_dts}')
                        if abs(shift_pts - shift_dts) > 0.002:
                            continue
                        if abs((first_right[2]['pts'] - first_right[1]['pts']) - shift_pts) > 0.002:
                            continue
                        if abs((first_right[2]['dts'] - first_right[1]['dts']) - shift_dts) > 0.002:
                            continue
                        # Every cached packet in both anchors must imply the same PTS/DTS translation.
                        if any(abs((a['pts'] - s['pts']) - shift_pts) > 0.002 or
                               abs((a['dts'] - s['dts']) - shift_dts) > 0.002 for _, s, a in lm + rm):
                            continue
                        # Establish a stable cadence from both authenticated runs. A remuxer
                        # can hide a dropped frame by extending the preceding packet duration;
                        # checking timestamp adjacency against durations alone would accept it.
                        cadence_by_stream = {}
                        cadence_valid = True
                        for stream_id in media['streams']:
                            cadence_samples = []
                            for run in (lm, rm):
                                run_packets = [p for _, p, _ in run if p['stream'] == stream_id]
                                run_packets.sort(key=lambda p: p['dts'])
                                cadence_samples.extend(p['duration'] for p in run_packets if p['duration'] > 0)
                                cadence_samples.extend(b['dts'] - a['dts'] for a, b in zip(run_packets, run_packets[1:]))
                            if len(cadence_samples) < 4 or any(value <= 0 for value in cadence_samples):
                                cadence_valid = False
                                break
                            cadence = statistics.median(cadence_samples)
                            tolerance = max(0.001, cadence * 0.02)
                            if any(abs(value - cadence) > tolerance for value in cadence_samples):
                                cadence_valid = False
                                break
                            cadence_by_stream[stream_id] = (cadence, tolerance)
                        if not cadence_valid:
                            debug.append(f'{source.name} has variable or insufficient anchor cadence')
                            continue
                        if len(gap_records) > 1:
                            try:
                                recovered_run = _remux_gap_run(source, packet_index, media['streams'], lm, rm,
                                                               gap_records, shift_pts, shift_dts,
                                                               cadence_by_stream, cache.directory, ffmpeg, ffprobe)
                            except LocalRangeError as exc:
                                debug.append(str(exc))
                                continue
                            if _file_stamp(source) != stamp:
                                raise LocalRangeError(f'local source changed during interval verification: {source}')
                            for record, raw, signature, packet_count in recovered_run:
                                segment_key = (ld, record.sequence)
                                previous_signature = result_signatures.get(segment_key)
                                if previous_signature is not None:
                                    same = previous_signature == _signature_summary(signature)
                                    if not same:
                                        raise LocalRangeError(f'configured local sources prove conflicting packets for segment {segment_key}')
                                else:
                                    result[segment_key] = _spool_segment(spool_dir, segment_key, raw)
                                    result_signatures[segment_key] = _signature_summary(signature)
                                verified_proofs.append({
                                    'source': str(source), 'source_sha256': digest, 'source_size': size,
                                    'session_id': session_id, 'rendition_id': rendition_id,
                                    'discontinuity': ld, 'sequence': record.sequence,
                                    'program_time': record.program_time, 'duration': record.duration,
                                    'left_anchor_sequence': ls, 'right_anchor_sequence': rs,
                                    'source_to_playlist_pts_offset': shift_pts,
                                    'source_to_playlist_dts_offset': shift_dts,
                                    'packet_count': packet_count,
                                    'segment_sha256': hashlib.sha256(raw).hexdigest(),
                                })
                            continue
                        stream_bounds, stream_ranges = {}, {}
                        interior_count = 0
                        for stream_id in media['streams']:
                            left_indices = [i for i, p, _ in lm if p['stream'] == stream_id]
                            right_indices = [i for i, p, _ in rm if p['stream'] == stream_id]
                            if not left_indices or not right_indices:
                                stream_bounds = {}
                                break
                            first, last = max(left_indices), min(right_indices)
                            start, end = first + 1, last
                            packet_count = end - start
                            if packet_count <= 0:
                                stream_bounds = {}
                                break
                            interior_count += packet_count
                            if interior_count > _MAX_SINGLE_GAP_PACKETS:
                                raise LocalRangeError('single local segment exceeds bounded packet verification limit')
                            left_packet = packet_index.range(stream_id, first, first + 1)[0]
                            cadence, tolerance = cadence_by_stream[stream_id]
                            if abs(left_packet['duration'] - cadence) > tolerance:
                                stream_bounds = {}
                                break
                            first_row = last_row = None
                            previous_dts = left_packet['dts']
                            valid_interval = True
                            cursor = packet_index.db.execute(
                                'SELECT pts,dts,duration,keyframe FROM packets WHERE stream_id=? AND ordinal>=? AND ordinal<? ORDER BY ordinal',
                                (stream_id, start, end))
                            for pts, dts, duration, keyframe in cursor:
                                if abs(duration - cadence) > tolerance or abs((dts - previous_dts) - cadence) > tolerance:
                                    valid_interval = False
                                    break
                                row = (pts, dts, duration, keyframe)
                                if first_row is None:
                                    first_row = row
                                last_row = row
                                previous_dts = dts
                            if not valid_interval:
                                stream_bounds = {}
                                break
                            if first_row is None or last_row is None:
                                stream_bounds = {}
                                break
                            right_packet = packet_index.range(stream_id, last, last + 1)[0]
                            if abs((right_packet['dts'] - previous_dts) - cadence) > tolerance:
                                stream_bounds = {}
                                break
                            stream_ranges[stream_id] = (start, end)
                            # Packet selection must follow decode order; PTS reordering can
                            # drop B-frames at otherwise valid segment boundaries.
                            stream_bounds[stream_id] = (first_row[1], last_row[1] + last_row[2])
                        if len(stream_bounds) != len(media['streams']):
                            debug.append('stream anchor interval missing')
                            continue
                        start_time, end_time = stream_bounds[next(i for i, s in media['streams'].items() if s[0] == 'video')]
                        expected = float(gap_records[0].duration)
                        if end_time <= start_time or abs(end_time - start_time - expected) > 0.03:
                            debug.append(f'video duration {end_time-start_time} != {expected}')
                            continue
                        video_streams = [i for i, s in media['streams'].items() if s[0] == 'video']
                        audio_streams = [i for i, s in media['streams'].items() if s[0] == 'audio']
                        if len(video_streams) != 1 or len(audio_streams) != 1 or not interior_count:
                            debug.append('unsupported stream set')
                            continue
                        first_video = packet_index.range(video_streams[0], *stream_ranges[video_streams[0]])[0]
                        if not first_video['key']:
                            debug.append('first video packet is not keyframe')
                            continue
                        with tempfile.TemporaryDirectory(dir=str(cache.directory)) as tmp:
                            candidate = Path(tmp) / 'range.ts'
                            # Select the exact stream packet ordinals between the authenticated
                            # anchors. Timestamp predicates are unsafe here: MP4->TS can
                            # rescale audio DTS by a frame while retaining the same payloads.
                            stream_ordinals = dict(stream_ranges)
                            vf_start, vf_end = stream_ordinals[video_streams[0]]
                            af_start, af_end = stream_ordinals[audio_streams[0]]
                            vf = f"noise=drop='lt(n\\,{vf_start})+gte(n\\,{vf_end})':amount=0"
                            af = f"noise=drop='lt(n\\,{af_start})+gte(n\\,{af_end})':amount=0"
                            cmd = [ffmpeg, '-hide_banner', '-loglevel', 'error', '-y', '-copyts', '-i', str(source),
                                   '-map', '0', '-c', 'copy', '-bsf:v', vf, '-bsf:a', af,
                                   '-avoid_negative_ts', 'disabled', '-muxdelay', '0', '-muxpreload', '0',
                                   '-mpegts_copyts', '1', '-output_ts_offset', f'{shift_pts:.9f}', '-f', 'mpegts', str(candidate)]
                            remux = subprocess.run(cmd, capture_output=True, text=True)
                            if remux.returncode or not candidate.exists() or candidate.stat().st_size < 188:
                                debug.append('ffmpeg extraction failed: ' + remux.stderr.strip())
                                continue
                            if candidate.stat().st_size > _MAX_RECOVERED_SEGMENT_BYTES:
                                raise LocalRangeError('single local segment exceeds bounded recovery size limit')
                            raw = candidate.read_bytes()
                            recovered = _probe(candidate, ffprobe)['packets']
                            recovered_by_stream = {sid: [p for p in recovered if p['stream'] == sid] for sid in media['streams']}
                        proof_ok = True
                        for sid, expected_packets in recovered_by_stream.items():
                            start, end = stream_ranges[sid]
                            source_cursor = iter(packet_index.range(sid, start, end))
                            for output_packet in expected_packets:
                                source_packet = next(source_cursor, None)
                                if (source_packet is None or output_packet['hash'] != source_packet['hash'] or
                                        abs(output_packet['pts'] - (source_packet['pts'] + shift_pts)) > 0.002 or
                                        abs(output_packet['dts'] - (source_packet['dts'] + shift_dts)) > 0.002):
                                    proof_ok = False
                                    break
                            if not proof_ok or next(source_cursor, None) is not None:
                                proof_ok = False
                                break
                        if not proof_ok:
                            debug.append('packet signatures or timestamps differ after remux')
                            continue
                        if _file_stamp(source) != stamp:
                            raise LocalRangeError(f'local source changed during interval verification: {source}')
                        segment_key = (ld, gap_records[0].sequence)
                        signature = {sid: [(p['hash'], p['pts'], p['dts']) for p in recovered_by_stream[sid]]
                                     for sid in recovered_by_stream}
                        previous_signature = result_signatures.get(segment_key)
                        if previous_signature is not None:
                            same = previous_signature == _signature_summary(signature)
                            if not same:
                                raise LocalRangeError(f'configured local sources prove conflicting packets for segment {segment_key}')
                        else:
                            result[segment_key] = _spool_segment(spool_dir, segment_key, raw)
                            result_signatures[segment_key] = _signature_summary(signature)
                        verified_proofs.append({
                            'source': str(source), 'source_sha256': digest, 'source_size': size,
                            'session_id': session_id, 'rendition_id': rendition_id,
                            'discontinuity': ld, 'sequence': gap_records[0].sequence,
                            'program_time': gap_records[0].program_time, 'duration': gap_records[0].duration,
                            'left_anchor_sequence': ls, 'right_anchor_sequence': rs,
                            'source_to_playlist_pts_offset': shift_pts,
                            'source_to_playlist_dts_offset': shift_dts,
                            'packet_count': interior_count, 'segment_sha256': hashlib.sha256(raw).hexdigest(),
                        })
                source_outside = set()
                if matched:
                    video_streams = [i for i, s in media['streams'].items() if s[0] == 'video']
                    if len(video_streams) != 1:
                        raise LocalRangeError('cannot classify local source coverage without exactly one video stream')
                    video_stream = video_streams[0]
                    source_start, source_end = packet_index.extent(video_stream)
                    first_anchor = min(matched, key=lambda x: x[1])
                    last_anchor = max(matched, key=lambda x: x[1])
                    first_video = [p for _, p, _ in first_anchor[4] if p['stream'] == video_stream]
                    last_video = [p for _, p, _ in last_anchor[4] if p['stream'] == video_stream]
                    if not first_video or not last_video:
                        raise LocalRangeError('video stream lacks authenticated boundary packets')
                    first_anchor_start = min(p['pts'] for p in first_video)
                    last_anchor_end = min(p['pts'] for p in last_video) + record_by_key[last_anchor[0]].duration
                    matched_sequences = [item[0][1] for item in matched]
                    for key in missing - set(result):
                        disc, sequence = key
                        lower = [s for d, s in ((item[0][0], item[0][1]) for item in matched)
                                 if d == disc and s < sequence]
                        upper = [s for d, s in ((item[0][0], item[0][1]) for item in matched)
                                 if d == disc and s > sequence]
                        if lower and upper:
                            continue
                        if sequence > max(matched_sequences) and disc == last_anchor[0][0]:
                            if source_end > last_anchor_end + 0.03:
                                continue
                            source_outside.add(key)
                            continue  # The configured source ends at the authenticated anchor; remote tail is outside it.
                        if sequence < min(matched_sequences) and disc == first_anchor[0][0]:
                            if source_start < first_anchor_start - 0.03:
                                continue
                            source_outside.add(key)
                            continue  # The source starts at the authenticated anchor; earlier media is outside it.
                outside_by_source.append(source_outside)
                if _file_stamp(source) != stamp:
                    raise LocalRangeError(f'local source changed during packet verification: {source}')

            finally:
                packet_index.close()
    unresolved = missing - set(result)
    if unresolved:
        safe_outside = set.intersection(*outside_by_source) if outside_by_source and all(outside_by_source) else set()
        unsafe = unresolved - safe_outside
        if source_failures:
            debug.extend(source_failures)
        if unsafe:
            raise LocalRangeError('configured local source cannot prove or exclude coverage for segments '
                                  + ', '.join(f'{d}:{s}' for d, s in sorted(unsafe))
                                  + ' (' + '; '.join(debug) + ')')
    if verified_proofs:
        proof_dir = cache.directory / 'local-verification'
        proof_dir.mkdir(parents=True, exist_ok=True)
        for proof in verified_proofs:
            proof_path = proof_dir / f"{proof['discontinuity']}-{proof['sequence']}-{proof['segment_sha256']}.json"
            _atomic_json(proof_path, proof)
    return result


def reuse_missing(cache, records, session_id: str, rendition_id: str, source_paths: list[Path],
                  ffmpeg: str = 'ffmpeg', ffprobe: str = 'ffprobe', *,
                  commit_recovered: bool = False):
    """Reuse verified local ranges, spooling cross-source results to bound memory.

    Callers that need to publish into the manifest should set ``commit_recovered``;
    that path commits one segment at a time and returns its keys. The default keeps
    the historical bytes mapping for small standalone callers and tests.
    """
    if not source_paths:
        return set() if commit_recovered else {}
    with tempfile.TemporaryDirectory(dir=str(cache.directory)) as tmp:
        spooled = _reuse_missing_impl(cache, records, session_id, rendition_id, source_paths,
                                      Path(tmp), ffmpeg, ffprobe)
        if commit_recovered:
            record_by_key = {(record.discontinuity, record.sequence): record for record in records}
            for key, path in spooled.items():
                cache.commit(record_by_key[key], path.read_bytes())
                path.unlink()
            return set(spooled)
        return {key: path.read_bytes() for key, path in spooled.items()}


def _compact_receipt(receipt_path: Path, canonical_path: Path) -> dict:
    if receipt_path.is_symlink() or not receipt_path.is_file():
        raise LocalRangeError(f'capture receipt is not a regular non-symlink file: {receipt_path}')
    try:
        receipt = json.loads(receipt_path.read_text(encoding='utf-8'))
    except (OSError, ValueError) as exc:
        raise LocalRangeError(f'cannot read capture receipt {receipt_path}: {exc}') from exc
    if not isinstance(receipt, dict) or receipt.get('version') != 1:
        raise LocalRangeError(f'unsupported capture receipt: {receipt_path}')
    if receipt.get('state') not in ('closed', 'active', 'complete'):
        raise LocalRangeError(f'capture receipt has invalid state: {receipt_path}')
    try:
        from .segment_manifest import SegmentManifest
    except ImportError:  # standalone offline fixture execution
        from segment_manifest import SegmentManifest
    cache_value = receipt.get('cache_directory') or ''
    try:
        cache_dir = Path(cache_value).resolve(strict=True)
    except FileNotFoundError as exc:
        raise LocalRangeError(f'capture cache directory is missing: {cache_value}') from exc
    cache = SegmentManifest(cache_dir.parent, receipt.get('session_id', ''), receipt.get('rendition_id', ''))
    if cache.directory.resolve() != cache_dir:
        raise LocalRangeError('capture receipt cache scope does not match its identity')
    lock = cache.capture_lock(blocking=False)
    try:
        lock.__enter__()
    except (BlockingIOError, OSError) as exc:
        raise CaptureBusyError(f'capture cache is active; compaction deferred: {exc}') from exc
    try:
        compacted = compact_cache_to_canonical(cache, canonical_path)
        sha256, size, mtime_ns, inode = _stable_digest(canonical_path)
        completed = dict(receipt)
        completed.update(state='complete', canonical_path=str(canonical_path.resolve()),
                         canonical={'size': size, 'mtime_ns': mtime_ns, 'inode': inode,
                                    'sha256': sha256}, compacted=compacted)
        _atomic_json(receipt_path, completed)
        return {'status': 'complete', 'canonical': completed['canonical'], 'compacted': compacted}
    finally:
        lock.__exit__(None, None, None)


if __name__ == '__main__':
    parser = argparse.ArgumentParser(description='Compact proven HLS segment blobs into canonical MP4 ranges')
    parser.add_argument('--compact-receipt', type=Path, required=True)
    parser.add_argument('--canonical', type=Path, required=True)
    args = parser.parse_args()
    try:
        print(json.dumps(_compact_receipt(args.compact_receipt, args.canonical),
                         sort_keys=True, separators=(',', ':')))
    except CaptureBusyError as exc:
        print(f'capture-busy: {exc}', file=__import__('sys').stderr)
        raise SystemExit(75)
    except LocalRangeError as exc:
        print(f'local-range-error: {exc}', file=__import__('sys').stderr)
        raise SystemExit(1)
