// Silence snap is the Snap button. Shift inverts it while held.
// The edge then grabs the nearest quiet-gap candidate within SILENCE_SNAP_RADIUS.

export const SILENCE_SNAP_RADIUS = 1;

/** Shift state after this keyboard or mouse event. */
export function shiftHeld(state) {
  if (!state) return false;
  const key = state.key || state.code || '';
  const isShift = key === 'Shift' || key === 'ShiftLeft' || key === 'ShiftRight';
  if (state.type === 'keyup' && isShift) return false;
  if (state.type === 'keydown' && isShift) return true;
  return !!(state.shift || state.shiftKey);
}

/** Sticky toggle XOR a held Shift. Does not persist. */
export function silenceSnapActive(toggleOn, state) {
  return !!toggleOn !== shiftHeld(state);
}

/**
 * Fractions (0–1) of candidate times that fall inside [windowStart, windowEnd].
 * @param {number[]|null|undefined} times
 */
export function snapCandidateOffsets(times, windowStart, windowEnd) {
  const span = windowEnd - windowStart;
  if (!(span > 0) || !Array.isArray(times)) return [];
  const out = [];
  for (const t of times) {
    if (typeof t !== 'number' || !Number.isFinite(t)) continue;
    if (t < windowStart || t > windowEnd) continue;
    out.push((t - windowStart) / span);
  }
  return out;
}

/**
 * Dashed range under the pointer while silence snap holds the solid selection.
 * Null when snap is off, the range is empty, or the pointer already matches.
 */
export function dragGhostRange(enabled, rawStart, rawEnd, snappedStart, snappedEnd, epsilon = 1 / 30) {
  if (!enabled) return null;
  const nums = [rawStart, rawEnd, snappedStart, snappedEnd];
  if (!nums.every((n) => typeof n === 'number' && Number.isFinite(n))) return null;
  const start = Math.min(rawStart, rawEnd);
  const end = Math.max(rawStart, rawEnd);
  if (!(end > start)) return null;
  const snappedA = Math.min(snappedStart, snappedEnd);
  const snappedB = Math.max(snappedStart, snappedEnd);
  if (Math.abs(start - snappedA) < epsilon && Math.abs(end - snappedB) < epsilon) return null;
  return { start, end };
}
