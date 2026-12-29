"""Persistent, append-only storage for verified HLS segments."""

from __future__ import annotations

import contextlib
try:
    import fcntl
except ImportError:  # pragma: no cover - exercised on Windows
    fcntl = None
    import msvcrt
import hashlib
import json
import math
import os
import re
import tempfile
import threading
from dataclasses import dataclass
from pathlib import Path
from typing import Iterable
from urllib.parse import urlsplit, urlunsplit


class ManifestConflict(ValueError):
    """Raised when a playlist reuses an identity for different media."""


@dataclass(frozen=True)
class SegmentRecord:
    sequence: int
    discontinuity: int
    duration: float
    uri: str
    program_time: str | None = None
    byte_range: tuple[int, int] | None = None  # (offset, length)
    key_identity: str | None = None  # canonical method/URI path/key hash; never raw key material
    init_identity: dict | None = None  # canonical resource path and optional byte range


def _resource_path(uri: str) -> str:
    parts = urlsplit(uri)
    # The query can contain rotating credentials. Keep only the stable resource path.
    if parts.scheme or parts.netloc:
        return urlunsplit((parts.scheme.lower(), parts.netloc.lower(), parts.path, "", ""))
    return parts.path.split("?", 1)[0].split("#", 1)[0]


class SegmentManifest:
    """Stores HLS segment bytes and a durable manifest for one broadcast rendition."""

    VERSION = 1

    @staticmethod
    def scope_directory(root: str | Path, session_id: str, rendition_id: str) -> Path:
        scope = hashlib.sha256((session_id + "\0" + rendition_id).encode()).hexdigest()
        return Path(root) / scope

    def __init__(self, root: str | Path, session_id: str, rendition_id: str):
        self._scope_session = session_id
        self._scope_rendition = rendition_id
        self.directory = self.scope_directory(root, session_id, rendition_id)
        self.blobs = self.directory / "segments"
        self.manifest_path = self.directory / "manifest.json"
        self.journal_path = self.directory / "manifest.journal"
        self.lock_path = self.directory / "manifest.lock"
        self.blobs.mkdir(parents=True, exist_ok=True)
        self._thread_lock = threading.RLock()
        self._lock_state = threading.local()
        self._verified_cache: dict[str, tuple[int, int, bool]] = {}
        self._manifest_cache: dict | None = None
        self._journal_events = 0
        self._sequence_discontinuity: dict[int, int] = {}

    @contextlib.contextmanager
    def _locked(self, blocking: bool = True):
        with self._thread_lock:
            depth = getattr(self._lock_state, "depth", 0)
            if depth:
                self._lock_state.depth = depth + 1
                try:
                    yield
                finally:
                    self._lock_state.depth -= 1
                return
            with self.lock_path.open("a+b") as lock_file:
                if fcntl:
                    flags = fcntl.LOCK_EX if blocking else (fcntl.LOCK_EX | fcntl.LOCK_NB)
                    fcntl.flock(lock_file.fileno(), flags)
                else:
                    lock_file.seek(0)
                    if lock_file.tell() == 0:
                        lock_file.write(b"0")
                        lock_file.flush()
                    lock_file.seek(0)
                    mode = msvcrt.LK_LOCK if blocking else msvcrt.LK_NBLCK
                    msvcrt.locking(lock_file.fileno(), mode, 1)
                self._lock_state.depth = 1
                self._manifest_cache = None
                try:
                    yield
                finally:
                    self._manifest_cache = None
                    self._lock_state.depth = 0
                    if fcntl:
                        fcntl.flock(lock_file.fileno(), fcntl.LOCK_UN)
                    else:
                        lock_file.seek(0)
                        msvcrt.locking(lock_file.fileno(), msvcrt.LK_UNLCK, 1)

    def capture_lock(self, blocking: bool = True):
        """Hold the cross-process lock for a capture session; operations are reentrant."""
        return self._locked(blocking=blocking)

    @staticmethod
    def _key(record: SegmentRecord) -> str:
        return f"{record.discontinuity}:{record.sequence}"

    @staticmethod
    def _identity(record: SegmentRecord) -> dict:
        return {"resource_path": _resource_path(record.uri),
                "byte_range": list(record.byte_range) if record.byte_range else None,
                "key_identity": record.key_identity,
                "init_identity": record.init_identity}

    def _read(self) -> dict:
        if getattr(self._lock_state, "depth", 0) and self._manifest_cache is not None:
            return self._manifest_cache
        try:
            data = json.loads(self.manifest_path.read_text(encoding="utf-8"))
        except FileNotFoundError:
            data = {"version": self.VERSION, "origin": None, "segments": {}}
        except (json.JSONDecodeError, UnicodeDecodeError) as exc:
            raise ManifestConflict("manifest is unreadable; refusing to overwrite it") from exc
        if data.get("version") != self.VERSION or not isinstance(data.get("segments"), dict):
            raise ManifestConflict("unsupported manifest format")
        self._journal_events = 0
        try:
            raw = self.journal_path.read_bytes()
        except FileNotFoundError:
            raw = b""
        lines = raw.splitlines(keepends=True)
        valid_bytes = 0
        for i, line in enumerate(lines):
            if not line.endswith(b"\n"):
                # A crash may leave only the final append incomplete.
                if i != len(lines) - 1:
                    raise ManifestConflict("manifest journal has an incomplete interior record")
                break
            try:
                event = json.loads(line)
            except (json.JSONDecodeError, UnicodeDecodeError) as exc:
                raise ManifestConflict("manifest journal contains an invalid complete record") from exc
            if event.get("op") == "upsert" and isinstance(event.get("entry"), dict):
                entry = event["entry"]
                data["segments"][f"{entry['discontinuity']}:{entry['sequence']}"] = entry
            elif event.get("op") == "origin":
                data["origin"] = event["origin"]
            else:
                raise ManifestConflict("manifest journal contains an unsupported record")
            valid_bytes += len(line)
            self._journal_events += 1
        if valid_bytes != len(raw):
            with self.journal_path.open("r+b") as journal:
                journal.truncate(valid_bytes)
                journal.flush()
                os.fsync(journal.fileno())
        self._manifest_cache = data
        self._sequence_discontinuity = {entry["sequence"]: entry["discontinuity"]
                                        for entry in data["segments"].values()}
        return data

    def _append_event(self, event: dict) -> None:
        payload = json.dumps(event, sort_keys=True, separators=(",", ":")).encode() + b"\n"
        journal_created = not self.journal_path.exists()
        with self.journal_path.open("ab") as journal:
            journal.write(payload)
            journal.flush()
            os.fsync(journal.fileno())
        if journal_created:
            self._fsync_directory(self.directory)
        if event["op"] == "upsert":
            entry = event["entry"]
            self._manifest_cache["segments"][f"{entry['discontinuity']}:{entry['sequence']}"] = entry
            self._sequence_discontinuity[entry["sequence"]] = entry["discontinuity"]
        else:
            self._manifest_cache["origin"] = event["origin"]
        self._journal_events += 1
        if self._journal_events >= 128:
            self._checkpoint(self._manifest_cache)

    def _checkpoint(self, data: dict) -> None:
        self._write(data)
        fd, temp_name = tempfile.mkstemp(prefix="journal-", suffix=".tmp", dir=self.directory)
        try:
            with os.fdopen(fd, "wb") as stream:
                stream.flush()
                os.fsync(stream.fileno())
            os.replace(temp_name, self.journal_path)
            self._fsync_directory(self.directory)
        finally:
            if os.path.exists(temp_name):
                os.unlink(temp_name)
        self._journal_events = 0

    def _write(self, data: dict) -> None:
        fd, temp_name = tempfile.mkstemp(prefix="manifest-", suffix=".tmp", dir=self.directory)
        try:
            with os.fdopen(fd, "w", encoding="utf-8") as stream:
                json.dump(data, stream, sort_keys=True, separators=(",", ":"))
                stream.flush()
                os.fsync(stream.fileno())
            os.replace(temp_name, self.manifest_path)
            self._manifest_cache = data
            self._fsync_directory(self.directory)
        finally:
            if os.path.exists(temp_name):
                os.unlink(temp_name)

    @staticmethod
    def _fsync_directory(path: Path) -> None:
        """Persist directory-entry changes on platforms that support directory fsync."""
        if os.name == "nt":
            return
        dir_fd = os.open(path, os.O_RDONLY)
        try:
            os.fsync(dir_fd)
        finally:
            os.close(dir_fd)

    def observe(self, records: Iterable[SegmentRecord], *, published_count: int = 0) -> list[dict]:
        """Validate the whole playlist, returning work after the durable output prefix.

        Only the active writer knows how many consecutive segments it appended.
        An initial observation (including resume) still checks every cached blob.
        """
        with self._locked():
            data = self._read()
            origin = data.get("origin")
            observed = []
            for record in records:
                if (not isinstance(record.sequence, int) or isinstance(record.sequence, bool) or
                        not isinstance(record.discontinuity, int) or isinstance(record.discontinuity, bool) or
                        record.sequence < 0 or record.discontinuity < 0 or
                        not isinstance(record.duration, (int, float)) or not math.isfinite(record.duration) or
                        record.duration <= 0):
                    raise ValueError("sequence/discontinuity must be nonnegative integers and duration finite positive")
                if record.byte_range is not None and (len(record.byte_range) != 2 or
                        any(not isinstance(v, int) or isinstance(v, bool) or v < 0 for v in record.byte_range) or
                        record.byte_range[1] == 0):
                    raise ValueError("byte range must contain a nonnegative offset and positive length")
                key = self._key(record)
                previous_disc = self._sequence_discontinuity.get(record.sequence)
                if previous_disc is not None and previous_disc != record.discontinuity:
                    raise ManifestConflict(f"media sequence {record.sequence} changed discontinuity timeline")
                identity = self._identity(record)
                old = data["segments"].get(key)
                if old:
                    if old["identity"] != identity:
                        raise ManifestConflict(f"resource changed for segment {key}")
                    if old.get("program_time") and record.program_time and old["program_time"] != record.program_time:
                        raise ManifestConflict(f"program time changed for segment {key}")
                    if old["duration"] != record.duration:
                        raise ManifestConflict(f"duration changed for segment {key}")
                    updated = old
                    if record.program_time and not old.get("program_time"):
                        updated = dict(old, program_time=record.program_time)
                        self._append_event({"op": "upsert", "entry": updated})
                    # Repeated DVR playlists can contain hours of history. Check
                    # metadata above, but avoid filesystem I/O per past fragment.
                    if (origin and record.discontinuity == origin["discontinuity"]
                            and origin["sequence"] <= record.sequence < origin["sequence"] + published_count):
                        continue
                    observed.append(updated)
                else:
                    entry = {
                        "sequence": record.sequence,
                        "discontinuity": record.discontinuity,
                        "duration": record.duration,
                        "program_time": record.program_time,
                        "identity": identity,
                        "status": "missing",
                        "blob": None,
                        "sha256": None,
                        "size": None,
                    }
                    self._append_event({"op": "upsert", "entry": entry})
                    observed.append(entry)
            result = []
            for entry in observed:
                item = dict(entry)
                if item["status"] == "cached" and not self._verified(item):
                    item["status"] = "corrupt"
                result.append(item)
            return result

    def _verified(self, entry: dict) -> bool:
        if entry.get("status") != "cached" or not entry.get("blob"):
            return False
        digest = entry.get("sha256")
        expected = f"segments/{digest}.bin" if isinstance(digest, str) and re.fullmatch(r"[0-9a-f]{64}", digest) else None
        if entry.get("blob") != expected or not isinstance(entry.get("size"), int) or entry["size"] < 0:
            return False
        path = self.directory / entry["blob"]
        if path.is_symlink() or path.parent.resolve() != self.blobs.resolve():
            return False
        try:
            stat = path.stat()
        except OSError:
            return False
        stamp = (stat.st_size, stat.st_mtime_ns)
        cached = self._verified_cache.get(str(path))
        if cached and cached[:2] == stamp:
            return cached[2]
        try:
            raw = path.read_bytes()
        except OSError:
            return False
        valid = len(raw) == entry["size"] and hashlib.sha256(raw).hexdigest() == entry["sha256"]
        self._verified_cache[str(path)] = (stamp[0], stamp[1], valid)
        return valid

    def _snapshot(self, data: dict) -> list[dict]:
        out = []
        for entry in sorted(data["segments"].values(), key=lambda e: (e["discontinuity"], e["sequence"])):
            item = dict(entry)
            if item["status"] == "cached" and not self._verified(item):
                item["status"] = "corrupt"
            out.append(item)
        return out

    def segment_count(self) -> int:
        """Count timeline entries without opening every previously published blob."""
        with self._locked():
            return len(self._read()["segments"])

    def snapshot(self) -> list[dict]:
        """Return ordered manifest entries with cache integrity reflected in status."""
        with self._locked():
            return self._snapshot(self._read())

    def set_origin(self, record: SegmentRecord) -> None:
        """Set the first segment required for publication; the origin cannot move."""
        with self._locked():
            data = self._read()
            origin = {"sequence": record.sequence, "discontinuity": record.discontinuity}
            if data.get("origin") not in (None, origin):
                raise ManifestConflict("capture origin cannot be changed")
            if data.get("origin") is None:
                self._append_event({"op": "origin", "origin": origin})

    def origin(self) -> dict | None:
        """Return the durable capture origin, if one has been established."""
        with self._locked():
            value = self._read().get("origin")
            return dict(value) if value else None

    def missing(self) -> list[dict]:
        """Return entries that need fetching, including missing or corrupt cached files."""
        return [entry for entry in self.snapshot() if entry["status"] != "cached"]

    def commit(self, record: SegmentRecord, content: bytes) -> dict:
        """Persist bytes for an observed segment and atomically mark them verified."""
        if not content:
            raise ValueError("empty HLS segment content cannot be committed")
        digest = hashlib.sha256(content).hexdigest()
        relative = f"segments/{digest}.bin"
        target = self.directory / relative
        with self._locked():
            data = self._read()
            key = self._key(record)
            entry = data["segments"].get(key)
            if not entry or entry["identity"] != self._identity(record):
                raise ManifestConflict(f"segment {key} was not observed with this resource identity")
            target_valid = False
            if target.exists() and target.stat().st_size == len(content):
                try:
                    target_valid = hashlib.sha256(target.read_bytes()).hexdigest() == digest
                except OSError:
                    target_valid = False
            if not target_valid:
                fd, temp_name = tempfile.mkstemp(prefix="segment-", dir=self.blobs)
                try:
                    with os.fdopen(fd, "wb") as stream:
                        stream.write(content)
                        stream.flush()
                        os.fsync(stream.fileno())
                    os.replace(temp_name, target)
                    self._fsync_directory(self.blobs)
                finally:
                    if os.path.exists(temp_name):
                        os.unlink(temp_name)
            for field in ("canonical", "canonical_sha256", "canonical_size", "canonical_mtime_ns",
                          "canonical_inode", "ranges", "pts_offset", "dts_offset"):
                entry.pop(field, None)
            entry.update(status="cached", blob=relative, sha256=digest, size=len(content))
            self._verified_cache[str(target)] = (len(content), target.stat().st_mtime_ns, True)
            self._append_event({"op": "upsert", "entry": entry})
            return dict(entry)

    def record_receipt(self, output_path: str | Path, *, state: str = "active",
                       published_count: int = 0) -> Path:
        """Persist capture identity beside the published spool media for ingest."""
        receipt = Path(output_path).parent / "rewind-segment-capture.receipt"
        payload = {"version": 1, "cache_directory": str(self.directory.resolve()),
                   "session_id": self._scope_session, "rendition_id": self._scope_rendition,
                   "output_name": Path(output_path).name, "state": state,
                   "published_count": max(0, int(published_count))}
        if state == "active" and os.path.isfile(output_path):
            st = os.stat(output_path)
            payload["output_stamp"] = [st.st_size, st.st_mtime_ns, st.st_ino]
        fd, temp_name = tempfile.mkstemp(prefix="capture-receipt-", dir=receipt.parent)
        try:
            with os.fdopen(fd, "w", encoding="utf-8") as stream:
                json.dump(payload, stream, sort_keys=True, separators=(",", ":"))
                stream.flush()
                os.fsync(stream.fileno())
            os.replace(temp_name, receipt)
            self._fsync_directory(receipt.parent)
        finally:
            if os.path.exists(temp_name):
                os.unlink(temp_name)
        return receipt

    def load(self, record: SegmentRecord) -> bytes | None:
        """Load a verified segment, returning None when it must be fetched again."""
        with self._locked():
            data = self._read()
            entry = data["segments"].get(self._key(record))
            if not entry or entry["identity"] != self._identity(record):
                return None
            if entry.get("status") == "cached" and self._verified(entry):
                return (self.directory / entry["blob"]).read_bytes()
            if entry.get("status") == "published":
                try:
                    from .local_ranges import extract_published_range
                except ImportError:  # standalone offline fixture execution
                    from local_ranges import extract_published_range
                return extract_published_range(entry, self.directory)
            return None

    def compact(self, proofs: dict[str, dict]) -> int:
        """Commit proof-backed canonical ranges, then unlink only their redundant blobs."""
        with self._locked():
            data = self._read()
            entries = data["segments"]
            for key, proof in proofs.items():
                entry = entries.get(key)
                if not entry or entry.get("status") not in ("cached", "published"):
                    raise ManifestConflict(f"segment {key} changed before canonical range commit")
                if entry.get("status") == "cached" and not self._verified(entry):
                    raise ManifestConflict(f"segment {key} changed before canonical range commit")
                expected_sha = entry.get("sha256") if entry.get("status") == "cached" else entry.get("segment_sha256")
                if proof.get("segment_sha256") != expected_sha:
                    raise ManifestConflict(f"segment {key} proof does not match cached content")
            for key, proof in proofs.items():
                updated = dict(entries[key])
                if updated.get("status") == "cached":
                    updated["compacted_blob"] = updated.get("blob")
                updated.update(status="published", blob=None, canonical=proof["canonical"],
                               canonical_sha256=proof["canonical_sha256"],
                               canonical_size=proof["canonical_size"],
                               canonical_mtime_ns=proof["canonical_mtime_ns"],
                               canonical_inode=proof["canonical_inode"],
                               ranges=proof["ranges"], segment_sha256=proof["segment_sha256"],
                               pts_offset=proof["pts_offset"], dts_offset=proof["dts_offset"])
                self._append_event({"op": "upsert", "entry": updated})
            still_used = {entry.get("blob") for entry in entries.values()
                          if entry.get("status") == "cached" and entry.get("blob")}
            removed = 0
            for entry in entries.values():
                if entry.get("status") != "published":
                    continue
                relative = entry.get("compacted_blob")
                if not relative or relative in still_used or not re.fullmatch(r"segments/[0-9a-f]{64}\.bin", relative):
                    continue
                path = self.directory / relative
                if path.is_symlink() or path.parent.resolve() != self.blobs.resolve():
                    continue
                try:
                    path.unlink()
                    removed += 1
                except FileNotFoundError:
                    pass
            if removed:
                self._fsync_directory(self.blobs)
            return removed

    def contiguous_prefix(self) -> list[dict]:
        """Return verified entries from the fixed capture origin up to the first gap."""
        entries = self.snapshot()
        if not entries:
            return []
        with self._locked():
            data = self._read()
        origin = data.get("origin") or {"sequence": entries[0]["sequence"], "discontinuity": entries[0]["discontinuity"]}
        expected_seq = origin["sequence"]
        if not any(e["sequence"] == expected_seq and e["discontinuity"] == origin["discontinuity"] for e in entries):
            return []
        result = []
        ordered = sorted((e for e in entries if e["sequence"] >= expected_seq), key=lambda e: e["sequence"])
        for entry in ordered:
            if entry["sequence"] != expected_seq or entry["status"] != "cached":
                return result
            result.append(entry)
            expected_seq += 1
        return result

    def contiguous_suffix(self, after_count: int, *, verify_from_output: int = 0) -> list[dict]:
        """Return contiguous entries. Resume checks acknowledged bytes in the spool itself."""
        if not isinstance(after_count, int) or isinstance(after_count, bool) or after_count < 0:
            raise ValueError("published prefix count must be a nonnegative integer")
        with self._locked():
            data = self._read()
            entries = data["segments"]
            if not entries:
                return []
            origin = data.get("origin")
            if origin is None:
                first = min(entries.values(), key=lambda e: (e["discontinuity"], e["sequence"]))
                origin = {"sequence": first["sequence"], "discontinuity": first["discontinuity"]}
            expected_seq = origin["sequence"] + after_count
            result = []
            while True:
                entry = entries.get(f"{origin['discontinuity']}:{expected_seq}")
                if entry is None or entry.get("status") != "cached":
                    return result
                item = dict(entry)
                if len(result) + after_count >= verify_from_output and not self._verified(item):
                    return result
                result.append(item)
                expected_seq += 1
