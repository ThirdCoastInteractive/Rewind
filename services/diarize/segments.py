"""Turn per-frame speaker probabilities into arrival-order segments.

Overlap stays as two segments. A column past MAX_SPEAKERS is ignored.
"""

from collections import Counter, defaultdict
from itertools import combinations

FRAME_SEC = 0.01
THRESHOLD = 0.5
MAX_SPEAKERS = 20


def segments_from_probs(probs, frame_sec=FRAME_SEC, threshold=THRESHOLD):
    """probs is a sequence of frames, each a sequence of speaker probabilities."""
    if not probs:
        return []
    width = min(MAX_SPEAKERS, len(probs[0]))
    segments = []
    for channel in range(width):
        start = None
        for index, row in enumerate(probs):
            active = float(row[channel]) >= threshold
            if active and start is None:
                start = index
            elif not active and start is not None:
                segments.append(_segment(channel, start, index, frame_sec))
                start = None
        if start is not None:
            segments.append(_segment(channel, start, len(probs), frame_sec))
    segments.sort(key=lambda item: (item["start"], item["speaker"]))
    return segments


def normalize_segments(raw):
    """Accept processor dicts (Start/End/Speaker) and drop anything past MAX_SPEAKERS."""
    segments = []
    for item in raw or []:
        speaker = item.get("Speaker", item.get("speaker"))
        start = float(item.get("Start", item.get("start")))
        end = float(item.get("End", item.get("end")))
        index = _speaker_index(speaker)
        if index is None or index < 0 or index >= MAX_SPEAKERS or end <= start:
            continue
        segments.append(
            {
                "start": round(start, 3),
                "end": round(end, 3),
                "speaker": f"speaker_{index}",
            }
        )
    segments.sort(key=lambda item: (item["start"], item["speaker"]))
    return segments


def _speaker_index(speaker):
    if isinstance(speaker, str):
        if not speaker.startswith("speaker_"):
            return None
        speaker = speaker.split("_", 1)[1]
    try:
        return int(speaker)
    except (TypeError, ValueError):
        return None


def _shift_turns(local_turns, window_start):
    shifted = []
    for turn in local_turns or []:
        start = float(turn["start"]) + window_start
        end = float(turn["end"]) + window_start
        if end <= start:
            continue
        shifted.append({"start": start, "end": end, "speaker": turn["speaker"]})
    return shifted


def exclusive_segments(turns, start=0.0, end=float("inf")):
    """Yield the intervals where exactly one distinct speaker was active."""
    events = defaultdict(Counter)
    for turn in turns:
        left = max(start, turn["start"])
        right = min(end, turn["end"])
        if right <= left:
            continue
        speaker = turn["speaker"]
        events[left][speaker] += 1
        events[right][speaker] -= 1
    active = Counter()
    previous = start
    pending = None
    for time, changes in sorted(events.items()):
        if time > previous and len(active) == 1:
            speaker = next(iter(active))
            if pending is not None and pending[1] == previous and pending[2] == speaker:
                pending = (pending[0], time, speaker)
            else:
                if pending is not None:
                    yield pending
                pending = (previous, time, speaker)
        for speaker, change in changes.items():
            active[speaker] += change
            if active[speaker] == 0:
                del active[speaker]
        previous = time
    if pending is not None:
        yield pending


def clean_diarization(turns):
    """Join split runs and remove brief secondary flashes inside sustained speech."""
    by_speaker = defaultdict(list)
    for turn in turns:
        by_speaker[turn["speaker"]].append(turn)
    merged = []
    for spans in by_speaker.values():
        current = None
        for turn in sorted(spans, key=lambda span: span["start"]):
            if current is not None and turn["start"] <= current["end"] + 0.001:
                current["end"] = max(turn["end"], current["end"])
            else:
                if current is not None:
                    merged.append(current)
                current = dict(turn)
        if current is not None:
            merged.append(current)
    sustained_end = {}
    cleaned = []
    for turn in sorted(merged, key=lambda span: (span["start"], -span["end"], span["speaker"])):
        speaker = turn["speaker"]
        duration = turn["end"] - turn["start"]
        # A one- or two-frame secondary flash enclosed by sustained speech
        # usually comes from the 80 ms frame classifier changing its mind.
        if duration <= 0.161 and any(
            end >= turn["end"] for other, end in sustained_end.items() if other != speaker
        ):
            continue
        if duration >= 0.48:
            sustained_end[speaker] = turn["end"]
        cleaned.append(turn)
    return sorted(cleaned, key=lambda turn: (turn["start"], turn["speaker"]))


def compact_speakers(turns, windows, limit):
    """Apply the publication cap only after observing the whole recording.

    A guest first heard an hour into the file can earn a dedicated label.
    When several tracks must share one output label, confine that reuse to
    the least supported tracks and keep voices in the same window apart.
    Never feed the pooled labels back to the voice encoder.
    """
    turns = clean_diarization(turns)
    duration = Counter()
    for turn in turns:
        duration[turn["speaker"]] += turn["end"] - turn["start"]
    if not duration:
        return []
    solo = Counter()
    for start, end, speaker in exclusive_segments(turns):
        solo[speaker] += end - start
    ranked = sorted(duration, key=lambda s: (-solo[s], -duration[s], _speaker_index(s)))
    keep = ranked[:limit]
    # Preserve arrival order on output, even when a temporary id belonged
    # entirely to discarded overlap and left a gap in the numbering.
    labels = {s: f"speaker_{i}" for i, s in enumerate(sorted(keep, key=_speaker_index))}
    if len(ranked) > limit:
        adjacent = defaultdict(set)
        for window in windows:
            for a, b in combinations(window, 2):
                adjacent[a].add(b)
                adjacent[b].add(a)
        weakest_first = [labels[s] for s in reversed(keep)]
        for speaker in ranked[limit:]:
            taken = {labels[s] for s in adjacent[speaker] if s in labels}
            labels[speaker] = next((s for s in weakest_first if s not in taken), weakest_first[0])
    uses = Counter(labels.values())
    for turn in turns:
        turn["speaker"] = labels[turn["speaker"]]
        if uses[turn["speaker"]] > 1:
            # Keep every boundary. A repeated overflow id is an activity
            # mask, never evidence that two utterances are the same voice.
            turn["pooled"] = True
    return sorted(turns, key=lambda t: (t["start"], t["speaker"]))


def _overlap_map(global_turns, shifted, window_start, overlap):
    zone_end = window_start + max(0.0, overlap)
    globals_ = sorted({turn["speaker"] for turn in global_turns})
    locals_ = sorted({turn["speaker"] for turn in shifted})
    # When either window has multiple voices, timing alone cannot tell us
    # which labels correspond.
    old = iter(exclusive_segments(global_turns, window_start, zone_end))
    new = iter(exclusive_segments(shifted, window_start, zone_end))
    left, right = next(old, None), next(new, None)
    timing = defaultdict(float)
    while left is not None and right is not None:
        common = min(left[1], right[1]) - max(left[0], right[0])
        if common > 0:
            timing[(right[2], left[2])] += common
        left_end, right_end = left[1], right[1]
        if left_end <= right_end:
            left = next(old, None)
        if right_end <= left_end:
            right = next(new, None)
    scores = [(seconds, local, glob) for (local, glob), seconds in timing.items()]
    scores.sort(key=lambda item: (-item[0], item[1], item[2]))
    mapping = {}
    used_global = set()
    for seconds, local, glob in scores:
        if seconds < 0.3 or local in mapping or glob in used_global:
            continue
        # Disagreement over a handoff can yield two equally plausible
        # matches. Leave either side free for acoustic matching in that case.
        if any((other == local) != (candidate == glob) and value >= seconds - .1
               for value, other, candidate in scores):
            continue
        mapping[local] = glob
        used_global.add(glob)
    return mapping, scores, globals_, locals_, used_global


def overlap_matches(global_turns, local_turns, window_start, overlap):
    """Local to global speaker pairs with at least 0.3s of solo agreement."""
    shifted = _shift_turns(local_turns, window_start)
    mapping, _scores, _globals, _locals, _used = _overlap_map(
        global_turns, shifted, window_start, overlap
    )
    return mapping


def window_speaker_map(global_turns, local_turns, window_start, overlap, max_speakers=20, pinned=None, first_unused=0):
    """Local speaker -> output speaker, the same map stitch_window applies."""
    if max_speakers < 1:
        max_speakers = 1
    shifted = _shift_turns(local_turns, window_start)
    return _assign_speakers(global_turns, shifted, window_start, overlap, max_speakers, pinned, first_unused)


def _assign_speakers(global_turns, shifted, window_start, overlap, max_speakers, pinned, first_unused=0):
    mapping, scores, globals_, locals_, used_global = _overlap_map(
        global_turns, shifted, window_start, overlap
    )
    for local in sorted(pinned or {}, key=str):
        glob = pinned[local]
        if local in mapping or local not in locals_ or glob in used_global:
            continue
        index = _speaker_index(glob)
        if index is not None and index >= max_speakers:
            continue
        mapping[local] = glob
        used_global.add(glob)
    next_index = first_unused
    for glob in globals_:
        index = _speaker_index(glob)
        if index is not None and index + 1 > next_index:
            next_index = index + 1
    for local in locals_:
        if local in mapping:
            continue
        if next_index < max_speakers:
            while next_index < max_speakers and f"speaker_{next_index}" in used_global:
                next_index += 1
        if next_index < max_speakers:
            mapping[local] = f"speaker_{next_index}"
            used_global.add(mapping[local])
            next_index += 1
            continue
        # The model already separated this voice from the others in the window.
        # Fold it onto a voice that is not speaking here. Sharing an id with
        # someone in the same window is what glued two hosts onto one track.
        used_here = set(mapping.values())
        fallback = _fold_target(local, scores, globals_, used_here)
        mapping[local] = fallback
        used_global.add(fallback)
    return mapping


def _fold_target(local, scores, globals_, used_here):
    """Pick an existing speaker id for one local voice once the cap is full.

    Prefer a voice this local actually overlapped, then any voice that nobody
    else in this window is already using. Two locals share an id only when
    every existing id is already taken inside the window.
    """
    for _seconds, loc, glob in scores:
        if loc == local and glob not in used_here:
            return glob
    for glob in globals_:
        if glob not in used_here:
            return glob
    for _seconds, loc, glob in scores:
        if loc == local:
            return glob
    if globals_:
        return globals_[0]
    return "speaker_0"


def stitch_window(global_turns, local_turns, window_start, overlap, max_speakers=20, pinned=None, mapping=None):
    """Append one window onto the running timeline.

    local_turns are timed from the start of the window. Speakers that talk in
    the overlap keep the global id they already have. A voice with no overlap
    gets the next id until max_speakers, then folds into an existing voice
    that is not already speaking in this window.
    The overlap itself is not stored twice. pinned is an optional
    local -> global map for speakers the overlap did not match.
    """
    if max_speakers < 1:
        max_speakers = 1
    shifted = _shift_turns(local_turns, window_start)
    if mapping is None:
        mapping = _assign_speakers(global_turns, shifted, window_start, overlap, max_speakers, pinned)
    out = list(global_turns)
    zone_end = window_start + max(0.0, overlap)
    for turn in shifted:
        start = turn["start"]
        end = turn["end"]
        if window_start > 0 and overlap > 0:
            if end <= zone_end:
                continue
            if start < zone_end:
                start = zone_end
        if end <= start:
            continue
        out.append(
            {
                "start": round(start, 3),
                "end": round(end, 3),
                "speaker": mapping[turn["speaker"]],
            }
        )
    out.sort(key=lambda item: (item["start"], item["speaker"]))
    return out


def _segment(channel, start_frame, end_frame, frame_sec):
    return {
        "start": round(start_frame * frame_sec, 3),
        "end": round(end_frame * frame_sec, 3),
        "speaker": f"speaker_{channel}",
    }
