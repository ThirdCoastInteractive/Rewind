// Full-transcript scroll math. The watch page keeps every cue in memory and
// paints only the rows inside the scrollport.

export const TRANSCRIPT_ROW_ESTIMATE = 32;
export const TRANSCRIPT_OVERSCAN = 6;

export function filterTranscriptCues(cues, query) {
  const list = Array.isArray(cues) ? cues : [];
  const q = String(query || '').trim().toLowerCase();
  if (!q) return list;
  return list.filter((cue) => {
    const text = String(cue?.text || '').toLowerCase();
    const speaker = String(cue?.speaker || '').toLowerCase();
    const also = String(cue?.also || '').toLowerCase();
    return text.includes(q) || speaker.includes(q) || also.includes(q) ||
      (Array.isArray(cue?.concurrent_speech) && cue.concurrent_speech.some(line =>
        String(line.name || '').toLowerCase().includes(q) || String(line.text || '').toLowerCase().includes(q)));
  });
}

export function transcriptRowHeight(heights, index, estimate) {
  const height = heights?.[index];
  return height > 0 ? height : estimate;
}

export function transcriptOffset(heights, index, estimate) {
  let y = 0;
  for (let i = 0; i < index; i++) y += transcriptRowHeight(heights, i, estimate);
  return y;
}

export function transcriptTotalHeight(count, heights, estimate) {
  return transcriptOffset(heights, count, estimate);
}

// transcriptVisibleRange is the half-open slice to paint for a scrollport.
// scrollTop is anywhere in the full list, not a cue page.
export function transcriptVisibleRange(heights, count, scrollTop, viewport, estimate, overscan) {
  if (count <= 0) return { start: 0, end: 0 };
  const extra = overscan > 0 ? overscan : 0;
  const top = Math.max(0, scrollTop);
  let start = 0;
  let y = 0;
  for (; start < count; start++) {
    const height = transcriptRowHeight(heights, start, estimate);
    if (y + height > top) break;
    y += height;
  }
  start = Math.max(0, start - extra);
  let end = start;
  let painted = transcriptOffset(heights, end, estimate);
  const limit = top + Math.max(0, viewport, estimate);
  while (end < count && painted < limit) {
    painted += transcriptRowHeight(heights, end, estimate);
    end += 1;
  }
  return { start, end: Math.min(count, end + extra) };
}

// cueIndexAtTime returns the last cue that has already started, or -1.
export function cueIndexAtTime(cues, time) {
  if (!Array.isArray(cues) || !cues.length || !Number.isFinite(time)) return -1;
  let lo = 0;
  let hi = cues.length - 1;
  let found = -1;
  while (lo <= hi) {
    const mid = (lo + hi) >> 1;
    if (Number(cues[mid]?.start) <= time) {
      found = mid;
      lo = mid + 1;
    } else {
      hi = mid - 1;
    }
  }
  return found;
}
