"""WhisperX alignment and bounded verification of disputed words."""
import contextlib
from collections import deque
from functools import lru_cache
import json
import math
import os
import re
import subprocess
import sys
import tempfile
import threading
import time
import wave
from pathlib import Path
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

_models = {}
class _InferenceQueue:
    """Serialize model access, granting at least every fourth turn to waiting bulk work."""
    def __init__(self):
        self.condition = threading.Condition()
        self.lanes = {True: deque(), False: deque()}
        self.streak = 0
        self.busy = False

    def _next(self):
        return bool(self.lanes[True]) and (not self.lanes[False] or self.streak < 3)

    @contextlib.contextmanager
    def slot(self, playback):
        ticket = object()
        lane = self.lanes[playback]
        with self.condition:
            lane.append(ticket)
            try:
                self.condition.wait_for(
                    lambda: not self.busy and self._next() == playback and lane[0] is ticket)
            finally:
                lane.remove(ticket)
                self.condition.notify_all()
            self.busy = True
            self.streak = self.streak + 1 if playback and self.lanes[False] else 0
        try:
            yield
        finally:
            with self.condition:
                self.busy = False
                self.condition.notify_all()


_align_queue = _InferenceQueue()
# The threaded handler resets these for every request. Recovery may call
# align_payload several times for independent windows on the same thread.
_request = threading.local()
_EDGE_TOLERANCE = 0.05
_TOKEN_RE = re.compile(r"[^\W_]+(?:'[^\W_]+)*", re.UNICODE)


def _normalize_language(lang):
    raw = str(lang or "").strip().replace("_", "-")
    if not raw:
        return ""
    base = raw.split("-", 1)[0].lower()
    if base in ("", "und"):
        return ""
    return base


def _normalize_text(text):
    return str(text or "").replace("\u2019", "'").replace("\u2018", "'")


def _compare_tokens(text):
    return _TOKEN_RE.findall(_normalize_text(text).lower())


def align_payload(req, runtime=None, *, samples=None):
    """Align supplied transcript text and return explicit result state."""
    audio=Path(req.get("audio_path", "")); text=_normalize_text(req.get("text", "")); lang=_normalize_language(req.get("language", "")); start=float(req.get("start",0)); end=float(req.get("end",0))
    if not text.strip() or (samples is None and not audio.is_file()) or start<0 or end<=start: return {"state":"unalignable","words":[],"error":"missing_input"}
    if not lang:
        if str(req.get("language", "")).strip():
            return {"state":"unsupported_language","words":[],"error":"unsupported language"}
        return {"state":"unalignable","words":[],"error":"missing_input"}
    try:
        threads = max(1, min(8, int(os.getenv("ALIGNMENT_CPU_THREADS", "2"))))
        os.environ.setdefault("OMP_NUM_THREADS", str(threads))
        os.environ.setdefault("MKL_NUM_THREADS", str(threads))
        import whisperx
        try:
            import torch
            torch.set_num_threads(threads)
        except ImportError:
            pass
        device="cpu"
        model_name=req.get("model")
        if model_name in (None,"","default"):
            model_name=None
        key=(lang,model_name or "default",req.get("version",""))
        span=end-start
        queued = time.monotonic()
        with _align_queue.slot(getattr(_request, "playback", False)):
            _request.wait = getattr(_request, "wait", 0) + time.monotonic() - queued
            if key not in _models:
                try:
                    with contextlib.redirect_stdout(sys.stderr):
                        model, meta = whisperx.load_align_model(
                            language_code=lang, device=device, model_name=model_name,
                            model_dir=os.getenv("ALIGNMENT_MODEL_DIR", "/models/alignment"),
                        )
                except ValueError as exc:
                    # WhisperX also raises ValueError for model download failures.
                    # Workers can retry a missing model, but skip unsupported languages.
                    state = ("unsupported_language" if "no default align-model" in str(exc).lower()
                             else "missing_model")
                    return {"state": state, "words": [], "error": str(exc)}
                _models[key]=(model,meta)
            model,meta=_models[key]
            audio_data = whisperx.load_audio(str(audio)) if samples is None else samples
            segments=[{"text":text,"start":0.0,"end":span}]
            with contextlib.redirect_stdout(sys.stderr):
                result=whisperx.align(segments,model,meta,audio_data,device,return_char_alignments=False)
        words=[]
        missing=False
        for seg in result.get("segments",[]):
            for w in seg.get("words",[]):
                word=_normalize_text(w.get("word",""));ws=w.get("start");we=w.get("end")
                if not word:continue
                item={"text":word}
                score=w.get("score")
                if isinstance(score,(int,float)) and math.isfinite(score): item["score"]=float(score)
                if ws is None or we is None or not (math.isfinite(ws) and math.isfinite(we)):
                    missing=True;item["start"]=None;item["end"]=None;words.append(item);continue
                if -_EDGE_TOLERANCE <= ws < 0:
                    ws = 0.0
                if span < we <= span + _EDGE_TOLERANCE:
                    we = span
                if 0 <= ws < span and we == ws:
                    we = min(ws + 0.01, span)
                if ws < 0 or we <= ws or we > span: missing=True
                item["start"]=ws+start;item["end"]=we+start
                words.append(item)
        prev = start
        for w in words:
            if w["start"] is None or w["end"] is None:
                missing=True
                continue
            if w["start"] < prev:
                if prev - w["start"] <= _EDGE_TOLERANCE and w["end"] > prev:
                    w["start"] = prev
                else:
                    missing=True
                    continue
            if w["end"] <= w["start"]:
                missing=True
                continue
            prev = w["end"]
        expected = _compare_tokens(text); returned = _compare_tokens(" ".join(w["text"] for w in words))
        if expected != returned: missing=True
        return {"state":"partial_unalignable" if missing else ("valid" if words else "unalignable"),"words":words,"language":lang}
    except (ImportError,FileNotFoundError) as e: return {"state":"missing_model","words":[],"error":str(e)}
    except Exception as e: return {"state":"error","words":[],"error":str(e)}

@lru_cache(maxsize=128)
def _probe_duration(source, command, identity):
    # Reopening a multi-hour recording for each of two windows per word
    # repeatedly reads the same container index. Never retain a failed probe.
    probe = subprocess.run([
        command, "-v", "error", "-show_entries", "format=duration",
        "-of", "default=noprint_wrappers=1:nokey=1", str(source),
    ], capture_output=True, text=True, timeout=30)
    if probe.returncode != 0:
        raise ValueError("duration unavailable")
    duration = float(probe.stdout.strip())
    if not math.isfinite(duration) or duration <= 0:
        raise ValueError("invalid duration")
    return duration


def _source_duration(source):
    st = source.stat()
    identity = (st.st_dev, st.st_ino, st.st_size, st.st_mtime_ns, st.st_ctime_ns)
    return _probe_duration(source, os.getenv("FFPROBE_CMD", "ffprobe"), identity)


def _cached_pcm(source, duration, start, end):
    """Read a bounded PCM slice from the ML worker's matching full-file cache."""
    _request.audio = "ffmpeg"
    side = source.with_name(".rewind-audio-16k.json")
    audio = source.with_name(".rewind-audio-16k.wav")
    try:
        if (side.is_symlink() or audio.is_symlink() or not side.is_file()
                or side.stat().st_size > 8192 or not audio.is_file()):
            return False
        stat = source.stat()
        expected = dict(source_path=str(source), size=stat.st_size, modtime=stat.st_mtime_ns)
        if json.loads(side.read_text(encoding="utf-8")) != expected:
            return False
        first, last = round(start * 16000), round(end * 16000)
        with wave.open(str(audio), "rb") as pcm:
            if (pcm.getnchannels() != 1 or pcm.getframerate() != 16000 or pcm.getsampwidth() != 2
                    or abs(pcm.getnframes() / 16000 - duration) > _EDGE_TOLERANCE
                    or first < 0 or last > pcm.getnframes() or not 0 < last - first <= 120 * 16000):
                return False
            pcm.setpos(first)
            data = pcm.readframes(last - first)
        if len(data) != 2 * (last - first) or json.loads(side.read_text(encoding="utf-8")) != expected:
            return False
        if source.stat().st_mtime_ns != stat.st_mtime_ns or source.stat().st_size != stat.st_size:
            return False
        _request.audio = "pcm"
        return data
    except (OSError, ValueError, EOFError, wave.Error):
        return False


def _recover_pcm(source, start, end):
    try:
        duration = _source_duration(source)
    except (ValueError, OSError, subprocess.TimeoutExpired):
        return False
    return _cached_pcm(source, duration, start, min(end, duration))


def align_source_payload(req):
    """Extract and align only the requested cue window from a shared source file."""
    try:
        source = Path(req.get("audio_path", "")).resolve(strict=True)
        downloads = Path(os.getenv("DOWNLOADS_DIR", "/downloads")).resolve(strict=True)
        if not source.is_file() or not source.is_relative_to(downloads):
            return {"state":"unalignable","words":[],"error":"source_outside_downloads"}
        start = float(req.get("start", 0))
        end = float(req.get("end", 0))
        pad = float(req.get("context_pad", 1.25))
        if not math.isfinite(start) or not math.isfinite(end) or not math.isfinite(pad) or start < 0 or end <= start or pad < 0 or pad > 5 or end-start+2*pad > 120:
            return {"state":"unalignable","words":[],"error":"invalid_source_range"}
        source_start = max(0, start-pad)
        source_end = end+pad
        try:
            duration = _source_duration(source)
        except ValueError:
            return {"state":"unalignable","words":[],"error":"source_duration_unavailable"}
        if start >= duration or end > duration+0.05:
            return {"state":"unalignable","words":[],"error":"cue_outside_source"}
        source_end = min(source_end, duration)
        if source_end <= source_start or source_end-source_start > 120:
            return {"state":"unalignable","words":[],"error":"invalid_extraction_window"}
        scratch_root = Path(os.getenv("ALIGNMENT_SCRATCH_DIR", "/runtime/alignment"))
        scratch_root.mkdir(parents=True, exist_ok=True)
        with tempfile.TemporaryDirectory(prefix="cue-", dir=scratch_root) as tmp:
            excerpt = Path(tmp) / "cue.wav"
            command = [
                os.getenv("FFMPEG_CMD", "ffmpeg"), "-nostdin", "-hide_banner", "-loglevel", "error",
                "-ss", f"{source_start:.6f}", "-i", str(source), "-t", f"{source_end-source_start:.6f}",
                "-vn", "-ac", "1", "-ar", "16000", "-c:a", "pcm_s16le", "-y", str(excerpt),
            ]
            pcm = _cached_pcm(source, duration, source_start, source_end)
            samples = None
            if pcm:
                # Same s16le conversion as whisperx.load_audio. Avoid a temporary
                # WAV and spawning another ffmpeg for every verification window.
                import numpy as np
                samples = np.frombuffer(pcm, "<i2").astype("float32") / 32768
            else:
                completed = subprocess.run(command, capture_output=True, text=True, timeout=180)
                if completed.returncode != 0 or not excerpt.is_file() or excerpt.stat().st_size == 0:
                    return {"state":"unalignable","words":[],"error":"audio_extract_failed"}
            aligned = align_payload({
                "audio_path": str(excerpt), "text": req.get("text", ""),
                "language": req.get("language", ""), "start": source_start, "end": source_end,
                "model": req.get("model", "default"), "version": req.get("version", ""),
            }, samples=samples)
            if aligned.get("state") == "valid":
                for word in aligned.get("words", []):
                    ws, we = word.get("start"), word.get("end")
                    if ws is None or we is None or ws < source_start - _EDGE_TOLERANCE or we > source_end + _EDGE_TOLERANCE:
                        return {"state":"partial_unalignable","words":aligned.get("words",[]),"error":"word_outside_source_range"}
                    if ws < source_start:
                        word["start"] = source_start
                    if we > source_end:
                        word["end"] = source_end
                    if word["end"] <= word["start"]:
                        return {"state":"partial_unalignable","words":aligned.get("words",[]),"error":"word_outside_source_range"}
            return aligned
    except (ValueError, OSError, subprocess.TimeoutExpired) as e:
        return {"state":"error","words":[],"error":str(e)}

class Handler(BaseHTTPRequestHandler):
    def do_GET(self):
        if self.path != "/health":
            self.send_error(404)
            return
        self.send_response(200)
        self.send_header("Content-Type", "application/json")
        self.end_headers()
        self.wfile.write(b'{"state":"ready"}')

    def do_POST(self):
        if self.path not in ("/align", "/recover-word"):
            self.send_error(404)
            return
        try:
            length = int(self.headers.get("Content-Length", "0"))
            if length <= 0 or length > 1_048_576:
                raise ValueError("invalid request size")
            req = json.loads(self.rfile.read(length))
            _request.playback = self.headers.get("X-Rewind-Alignment-Priority") == "playback"
            _request.wait = 0
            _request.audio = None
            if self.path == "/recover-word":
                from recover import recover
                result = {"measurements": recover(req, align_payload, _recover_pcm)}
            else:
                result = align_source_payload(req)
            body = json.dumps(result).encode()
            self.send_response(200)
            self.send_header("Content-Type", "application/json")
            self.send_header("X-Rewind-Alignment-Wait-Ms", str(round(_request.wait * 1000)))
            if _request.audio:
                self.send_header("X-Rewind-Alignment-Audio", _request.audio)
            self.send_header("Content-Length", str(len(body)))
            self.end_headers()
            self.wfile.write(body)
        except Exception as e:
            body = json.dumps({"state":"error","words":[],"error":str(e)}).encode()
            self.send_response(400)
            self.send_header("Content-Type", "application/json")
            self.send_header("Content-Length", str(len(body)))
            self.end_headers()
            self.wfile.write(body)

    def log_message(self, fmt, *args):
        print("alignment: " + fmt % args, file=sys.stderr, flush=True)

def main():
    if len(sys.argv) > 1 and sys.argv[1] == "serve":
        host = os.getenv("ALIGNMENT_BIND", "0.0.0.0")
        port = int(os.getenv("ALIGNMENT_PORT", "3007"))
        ThreadingHTTPServer((host, port), Handler).serve_forever()
        return
    for line in sys.stdin:
        try: print(json.dumps(align_payload(json.loads(line))), flush=True)
        except Exception as e: print(json.dumps({"state":"error","words":[],"error":str(e)}), flush=True)

if __name__=="__main__": main()
