"""Inspect a closed X replay. Stage a verified MP4 without modifying the master."""
import concurrent.futures
import hashlib
import json
import math
from pathlib import Path
import re
import shutil
import subprocess
import sys
import threading
import urllib.parse
import urllib.request

LIMIT = 8 << 30
SEGMENT_LIMIT = 24 << 20


class Review(Exception):
    """The recording needs manual inspection. Never replace a questionable cut."""


def require(ok, message):
    if not ok:
        raise Review(message)


def run(*args, timeout=120):
    # Never put signed source addresses or command lines in logs.
    return subprocess.check_output(args, stderr=subprocess.DEVNULL, timeout=timeout)


def avcc(path):
    raw = run("ffprobe", "-v", "error", "-select_streams", "v:0", "-show_data",
              "-show_entries", "stream=extradata", path)
    data = b"".join(bytes.fromhex(line[10:49].decode()) for line in raw.splitlines()
                    if re.match(rb"^[0-9a-f]{8}: ", line))
    require(len(data) > 8 and data[0] == 1, "invalid H264 configuration")
    # TS muxers may pad SPS/PPS units with trailing_zero_8bits.
    out = [data[:6]]
    i = 6
    for group in range(2):
        if group == 0:
            count = data[5] & 31
        else:
            count = data[i]
            i += 1
        require(count == 1, "unrecognized AVC parameters")
        size = int.from_bytes(data[i:i+2], "big")
        i += 2
        require(0 < size <= len(data)-i, "invalid AVC parameters")
        out.append(data[i:i+size].rstrip(b"\x00"))
        i += size
    return (*out, data[i:])


def streams(path):
    data = json.loads(run("ffprobe", "-v", "error", "-show_format", "-show_streams",
                          "-show_data_hash", "sha256", "-of", "json", path))
    tracks = data["streams"]
    require([s["codec_name"] for s in tracks] == ["h264", "aac"],
            "needs one H264 video and one AAC audio stream")
    duration = float(data["format"]["duration"])
    require(math.isfinite(duration) and duration > 0, "invalid MP4 duration")
    return duration, [(s.get("codec_name"), avcc(path) if s["codec_name"] == "h264" else s.get("extradata_hash"), s.get("time_base"),
                       s.get("width"), s.get("height"), s.get("channels"), s.get("sample_rate"))
                      for s in tracks]


def packets(path, start, length, digest=False):
    args = ["ffprobe", "-v", "error", "-read_intervals", f"{max(0,start):.6f}%+{length}",
            "-show_packets", "-show_entries",
            "packet=stream_index,pts_time,dts_time,duration_time,pos,size,flags,data_hash",
            "-of", "json"]
    if digest:
        args.extend(["-show_data_hash", "sha256"])
    raw = json.loads(run(*args, path))
    limit = path.stat().st_size
    return [p for p in raw.get("packets", []) if "C" not in p["flags"] and
            int(p["pos"]) + int(p["size"]) <= limit]


def end_time(rows):
    # Some ffprobe builds omit duration_time on variable-rate H.264.
    # The PTS itself remains a conservative lower bound on playable length.
    return min(max((float(p["pts_time"]) + float(p.get("duration_time", 0))
                    for p in rows if p["stream_index"] == s), default=0) for s in (0, 1))


def playable_end(path, duration):
    # A faststart MP4 may retain hours of packet offsets past the physical EOF.
    # Search keyframe intervals, never decode the entire prefix to discover it.
    end = end_time(packets(path, duration - 8, 20))
    if end >= duration - 1:
        return end
    lo, hi = 0., duration
    for _ in range(19):
        if hi - lo < 1:
            break
        mid = (lo + hi) / 2
        seen = end_time(packets(path, mid, 14))
        end = max(end, seen)
        if seen > mid:
            lo = mid
        else:
            hi = mid
    return end


class NoRedirect(urllib.request.HTTPRedirectHandler):
    def redirect_request(self, *args):
        raise Review("redirected X media URL")


def download(url, cap):
    u = urllib.parse.urlsplit(url)
    require(u.scheme == "https" and u.hostname and u.port in (443, None) and not u.username
            and u.hostname.endswith((".pscp.tv", ".twimg.com", ".periscope.tv")),
            "unrecognized X replay CDN")
    with urllib.request.build_opener(NoRedirect()).open(url, timeout=35) as r:
        require(r.status == 200, "no complete response from replay server")
        data = r.read(cap + 1)
        require(0 < len(data) <= cap, "replay response exceeds bound")
        if "Content-Length" in r.headers:
            require(len(data) == int(r.headers["Content-Length"]), "incomplete response")
        return data


def timeline(base, playlist, end):
    require("#EXT-X-ENDLIST" in playlist and playlist.startswith("#EXTM3U"),
            "X replay is not finalized")
    time = 0.
    suffix = []
    duration = None
    for line in playlist.splitlines():
        line = line.strip()
        if line.startswith(("#EXT-X-KEY:", "#EXT-X-DISCONTINUITY", "#EXT-X-BYTERANGE:",
                            "#EXT-X-MAP:", "#EXT-X-GAP", "#EXT-X-STREAM-INF:")):
            raise Review("replay requires manual playlist verification")
        if line.startswith("#EXTINF:"):
            duration = float(line.split(":")[1].split(",")[0])
            require(0 < duration <= 15, "unrecognized segment duration")
        if not line or line.startswith("#"):
            continue
        require(duration is not None, "missing segment duration")
        if time >= end - 18:
            suffix.append((time, urllib.parse.urljoin(base, line)))
        time += duration
        duration = None
    require(0 < len(suffix) <= 10000 and suffix[0][0] > 0 and end - suffix[0][0] >= 6,
            "cannot locate bounded overlap")
    return time, suffix


def fetch_tail(work, suffix, path):
    # Reuse completed fragments across interruptions. Key by stable media paths,
    # excluding expiring query credentials, for this source fingerprint only.
    lock = threading.Lock()
    total = 0

    def fetch(item):
        nonlocal total
        ts, url = item
        key = hashlib.sha256(f"{ts}:{urllib.parse.urlsplit(url).path}".encode()).hexdigest()
        segment = work / (key + ".ts")
        if not segment.exists():
            data = download(url, SEGMENT_LIMIT)
            require(len(data) % 188 == 0 and data[0] == 0x47, "unexpected replay transport")
            temp = segment.with_suffix(".partial")
            temp.write_bytes(data)
            temp.replace(segment)
        size = segment.stat().st_size
        with lock:
            total += size
            require(0 < size <= SEGMENT_LIMIT and size % 188 == 0 and total <= LIMIT,
                    "replay tail exceeds automatic repair budget")
        return segment

    # Fetch short batches and remux through stdin so no duplicate TS is staged.
    with subprocess.Popen(["ffmpeg", "-v", "error", "-xerror", "-y", "-f", "mpegts", "-i",
                           "pipe:0", "-map", "0:v:0", "-map", "0:a:0", "-c", "copy",
                           "-bsf:a", "aac_adtstoasc", path], stdin=subprocess.PIPE,
                          stderr=subprocess.DEVNULL) as ff:
        with concurrent.futures.ThreadPoolExecutor(4) as pool:
            for i in range(0, len(suffix), 8):
                for seg in pool.map(fetch, suffix[i:i+8]):
                    with seg.open("rb") as src:
                        shutil.copyfileobj(src, ff.stdin)
        ff.stdin.close()
        require(ff.wait(timeout=100) == 0, "could not demux replay fragments")
    return total


def overlap(source, tail, expected):
    a = packets(source, expected - 6, 40, True)
    b = packets(tail, 0, 6, True)
    left = [p for p in a if p["stream_index"] == 1]
    right = [p for p in b if p["stream_index"] == 1][:96]
    pattern = [p["data_hash"] for p in right]
    require(len(pattern) == 96 and len(set(pattern)) >= 16, "insufficient distinct AAC overlap")
    hits = [i for i in range(len(left)-95)
            if [p["data_hash"] for p in left[i:i+96]] == pattern]
    require(len(hits) == 1, "ambiguous or mismatched AAC overlap")
    offset = float(left[hits[0]]["pts_time"]) - float(right[0]["pts_time"])
    first = next(p for p in b if p["stream_index"] == 0)
    pts = offset + float(first["pts_time"])
    keys = [p for p in a if p["stream_index"] == 0 and "K" in p["flags"]
            and abs(float(p["pts_time"]) - pts) < .002]
    require(abs(offset - expected) < 3 and "K" in first["flags"] and len(keys) == 1,
            "no shared video keyframe at verified audio boundary")
    # Compare a decoded frame across variants before committing to the suffix.
    def frame(path, at):
        return run("ffmpeg", "-v", "error", "-ss", f"{max(0,at):.6f}", "-i", path,
                   "-frames:v", "1", "-vf", "scale=96:54", "-pix_fmt", "gray", "-f", "rawvideo", "-")
    x = frame(source, pts + .1)
    y = frame(tail, float(first["pts_time"]) + .1)
    require(len(x) == len(y) == 96*54 and sum(abs(i-j) for i,j in zip(x,y)) < 96*54*4,
            "decoded overlap frame differs")
    return offset, float(keys[0]["dts_time"])


def decode(path, at, seconds=6):
    run("ffmpeg", "-v", "error", "-xerror", "-ss", str(max(0, at)), "-i", path,
        "-t", str(seconds), "-map", "0:v:0", "-map", "0:a:0", "-f", "null", "-")


def compatible_tracks(original, replay):
    # X can change encoder reference-frame settings at a keyframe within
    # one rendition. Compare profile, level, pixel format, dimensions, clock
    # and audio. The new SPS/PPS must also survive real seeks after remux.
    a, b = original[0], replay[0]
    return (original[1:] == replay[1:] and a[0] == b[0] and a[2:] == b[2:] and
            a[1][0] == b[1][0] and a[1][-1] == b[1][-1])


def join(source, tail, candidate, expected, duration):
    tail_duration, tracks = streams(tail)
    original_tracks = streams(source)[1]
    require(compatible_tracks(original_tracks, tracks), "replay codec or time base differs")
    offset, cut = overlap(source, tail, expected)
    # Cut before the original video keyframe and the first repeated audio
    # packet separately. With B-frames these can differ by several packets.
    listing = candidate.with_suffix(".ffconcat")
    sound = candidate.with_suffix(".audio.ffconcat")
    for path, boundary in ((listing, cut), (sound, offset)):
        path.write_text(f"ffconcat version 1.0\nfile '{source}'\noutpoint {boundary-.001:.6f}\n"
                        f"duration {offset:.6f}\nfile '{tail}'\n", encoding="utf8")
    run("ffmpeg", "-v", "error", "-y", "-f", "concat", "-safe", "0", "-i", listing,
        "-f", "concat", "-safe", "0", "-i", sound, "-map", "0:v:0", "-map", "1:a:0",
        "-c", "copy", "-movflags", "+faststart", candidate, timeout=2400)
    result = streams(candidate)[0]
    # Summed EXTINF rounding can drift by a fraction of a second over hours.
    # Check the precise local packet clock independently of the manifest.
    require(abs(result-duration) <= 1 and abs(result-offset-tail_duration) <= .1
            and abs(playable_end(candidate, result)-result) <= .25,
            "repaired file does not reach replay end")
    rows = packets(candidate, offset - 3, 15, True)
    for track in (0, 1):
        actual = [p for p in rows if p["stream_index"] == track]
        require(len(actual) > 24 and float(actual[0]["dts_time"]) < cut < float(actual[-1]["dts_time"]),
                "missing packets across join")
        for prev, cur in zip(actual, actual[1:]):
            gap = float(cur["dts_time"]) - float(prev["dts_time"])
            require(0 < gap <= (0.08 if track == 0 else 0.032), "non-contiguous join")
    # Verify against local samples around the join. Reject timestamp slips and
    # duplicate or lost packets, even where the resulting MP4 still decodes.
    original = packets(source, offset - 3, 15, True)
    def video_pts(seq):
        return sorted(float(p["pts_time"]) for p in seq
                      if p["stream_index"] == 0 and offset-.75 < float(p["pts_time"]) < offset+.75)
    before, after = video_pts(original), video_pts(rows)
    require(len(before) >= 12 and len(before) == len(after)
            and all(abs(a-b) < .002 for a, b in zip(before, after)), "video clock changed at splice")
    def audio(seq):
        return [(p["data_hash"], float(p["pts_time"])) for p in seq
                if p["stream_index"] == 1 and offset-1 < float(p["pts_time"]) < offset+3]
    left, right = audio(original), audio(rows)
    require(len(left) > 100 and len(left) == len(right)
            and all(a == b and abs(t-u) < .002 for (a,t),(b,u) in zip(left,right)),
            "repaired audio differs at splice")
    decode(candidate, 0, 2)
    decode(candidate, offset-3)
    if original_tracks != tracks:
        for fraction in (.1, .5, .9):
            decode(candidate, offset+tail_duration*fraction, 2)
    decode(candidate, result-5)
    return result


def matching_end(source, tail, offset):
    # A rounded EXTINF sum can exceed both complete packet clocks.
    # Prove the retained master already has the same final audio and video
    # before paying for a full remux or replacing a playable file.
    src_end = streams(source)[0]
    end = streams(tail)[0]
    if abs(src_end - (offset+end)) > .075:
        return False
    for p, duration in ((source, src_end),(tail, end)):
        if abs(playable_end(p, duration) - duration) > .15:
            return False
    def last(path, duration):
        rows = packets(path, duration-4, 12, True)
        return ([p["data_hash"] for p in rows if p["stream_index"] == 1][-48:],
                sorted(float(p["pts_time"]) for p in rows if p["stream_index"] == 0)[-24:])
    (a, x), (b, y) = last(source, src_end), last(tail, end)
    if len(a) != 48 or a != b or len(x) != 24 or len(y) != 24 or any(abs(i-j-offset) > .002 for i, j in zip(x, y)):
        return False
    def frame(path, at):
        return run("ffmpeg", "-v", "error","-xerror", "-ss", f"{at:.6f}", "-i", path,
                   "-frames:v", "1", "-vf", "scale=96:54", "-pix_fmt", "gray", "-f", "rawvideo", "-")
    for index in (-22,-12,-1):
        f, g = frame(source, x[index]-.005), frame(tail, y[index]-.005)
        if len(f) != 96*54 or len(g) != len(f) or sum(abs(i-j) for i, j in zip(f, g)) >= len(f)*4:
            return False
    return True


def stage(source, work, url, rendition, expected):
    require(re.fullmatch(r"https://(?:www\.)?(?:x|twitter)\.com/i/broadcasts/[a-zA-Z0-9]+", url),
            "unrecognized broadcast")
    claimed, tracks = streams(source)
    end = playable_end(source, claimed)
    require(end > 60, "refusing to redownload a full broadcast")
    require(re.fullmatch(r"replay-\d+", rendition), "missing replay rendition")
    base = run("yt-dlp", "--ignore-config", "--no-cache-dir", "--simulate", "-f", rendition,
               "-g", url).decode().strip()
    duration, suffix = timeline(base, download(base, 8 << 20).decode(), end)
    # A clean, early end may agree with stale duration metadata. Compare the
    # final media playlist once even if ffprobe sees a healthy last packet.
    if end >= max(duration, claimed, float(expected or 0)) - 1:
        return {"state": "complete", "duration": end}
    require(duration > end + 1 and duration >= max(claimed, float(expected or 0)) - 1,
            "replay is shorter than expected")
    budget = int((duration - suffix[0][0]) * int(rendition.split("-")[1]) * 125)
    # Advertised peak bitrate is an estimate. Enforce the hard 8 GiB limit
    # on the actual fragment bytes even when the estimate is slightly high.
    require(0 < budget <= LIMIT*1.05 and shutil.disk_usage(work).free > 2*source.stat().st_size + 4*budget + (1<<30),
            "insufficient staging space or tail exceeds budget")
    tail = work / "tail.mp4"
    sample = work / "overlap.mp4"
    fetch_tail(work, [item for item in suffix if item[0] < suffix[0][0] + 8], sample)
    require(compatible_tracks(tracks, streams(sample)[1]), "replay codec or time base differs")
    offset, _ = overlap(source, sample, suffix[0][0])
    size = fetch_tail(work, suffix, tail)
    if abs(claimed-end) <= .15 and matching_end(source, tail, offset):
        return {"state": "complete", "duration": claimed, "fragments": len(suffix), "bytes": size}
    result = join(source, tail, work / "candidate.mp4", suffix[0][0], duration)
    return {"state": "verified", "duration": result, "prefix": end,
            "fragments": len(suffix), "bytes": size}


if __name__ == "__main__":
    try:
        print(json.dumps(stage(Path(sys.argv[1]), Path(sys.argv[2]), *sys.argv[3:])))
    except Review as exc:
        print(json.dumps({"state": "review", "reason": str(exc)}))
    except Exception as exc:
        print(json.dumps({"state": "retry", "reason": "X tail staging: " + type(exc).__name__}))
