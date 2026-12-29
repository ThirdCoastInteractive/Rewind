"""Convert YAMNet's overlapping frame scores into stable event intervals."""

FRAME_HOP = 0.48
PATCH_SECONDS = 0.96
THRESHOLDS = {"laughter": (0.35, 0.22), "applause": (0.42, 0.27), "speech": (0.25, 0.15), "music": (0.75, 0.65)}
MAX_GAP = 0.72
MIN_DURATION = 0.48
MIN_FRAMES = 2


def intervals(kind, scores, frame_centers, coverage_end):
    """Apply per-kind hysteresis and merge short gaps between frame detections."""
    if kind not in THRESHOLDS:
        raise ValueError(f"unsupported event kind: {kind}")
    if len(scores) != len(frame_centers):
        raise ValueError("scores and frame centers must have the same length")
    onset, offset = THRESHOLDS[kind]
    raw = []
    current = []
    last_above = None
    for score, center in zip(scores, frame_centers):
        score = float(score)
        center = float(center)
        if score >= onset or (current and score >= offset):
            current.append((score, center))
            last_above = center
        elif current and last_above is not None and center - last_above > MAX_GAP:
            if len(current) >= MIN_FRAMES:
                raw.append(_finish(kind, current, coverage_end))
            current = []
            last_above = None
    if current:
        if len(current) >= MIN_FRAMES:
            raw.append(_finish(kind, current, coverage_end))
    merged = []
    for item in raw:
        if merged and item["start_ts"] - merged[-1]["end_ts"] <= MAX_GAP:
            previous = merged[-1]
            previous["end_ts"] = item["end_ts"]
            previous["score_peak"] = max(previous["score_peak"], item["score_peak"])
            previous["_score_sum"] += item["_score_sum"]
            previous["_score_count"] += item["_score_count"]
            previous["score_mean"] = min(previous["score_peak"], round(previous["_score_sum"] / previous["_score_count"], 6))
        else:
            merged.append(item)
    for item in merged:
        item.pop("_score_sum")
        item.pop("_score_count")
    return [item for item in merged if item["end_ts"] - item["start_ts"] >= MIN_DURATION]


def _finish(kind, frames, coverage_end):
    first, last = frames[0][1], frames[-1][1]
    start = max(0.0, first - PATCH_SECONDS / 2)
    end = min(float(coverage_end), last + PATCH_SECONDS / 2)
    values = [value for value, _ in frames]
    return {
        "kind": kind,
        "start_ts": round(start, 3), "end_ts": round(end, 3),
        "score_peak": round(max(values), 6), "score_mean": round(sum(values) / len(values), 6),
        "_score_sum": sum(values), "_score_count": len(values),
    }
