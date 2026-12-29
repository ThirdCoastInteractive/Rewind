import test from 'node:test';
import assert from 'node:assert/strict';

globalThis.window = {};
globalThis.MutationObserver = class MutationObserver {};
globalThis.ResizeObserver = class ResizeObserver {};
const { nearestQuietValley, WaveformRenderer } = await import('./waveform-renderer.js');

function filled(n, v) {
  const out = new Array(n);
  out.fill(v);
  return out;
}

test('nearest valley beats a longer quieter gap farther away', () => {
  const peaks = filled(100, 20000);
  peaks[39] = 80;
  peaks[40] = 80;
  for (let i = 62; i <= 80; i++) peaks[i] = 20;
  const near = Math.round(3.95 * 30) / 30;
  const got = nearestQuietValley(peaks, 0.1, 4, 4, 30, 0.1);
  assert.equal(got, near);

  const renderer = new WaveformRenderer({ videoFps: 30 });
  renderer.peaks = peaks;
  renderer.manifest = { bucket_ms: 100 };
  const ranked = renderer.suggestBoundaryTime(4, 4);
  assert.ok(ranked > 6, `scorer should still prefer the long gap, got ${ranked}`);
});

test('tight reach accepts one bucket and a wider reach does not', () => {
  const peaks = filled(100, 20000);
  peaks[40] = 0;
  const renderer = new WaveformRenderer({ videoFps: 30 });
  renderer.peaks = peaks;
  renderer.manifest = { bucket_ms: 100 };
  assert.equal(renderer.nearestQuietTime(4, 0.2), 4);
  assert.equal(renderer.nearestQuietTime(4, 0.6), null);
  assert.equal(renderer.nearestQuietTime(4, 0), null);
});

test('snap grid lists lasting quiet gaps and the edge grabs the nearest', () => {
  const peaks = filled(100, 20000);
  peaks[39] = 80;
  peaks[40] = 80;
  for (let i = 62; i <= 80; i++) peaks[i] = 20;
  const renderer = new WaveformRenderer({ videoFps: 30 });
  renderer.peaks = peaks;
  renderer.manifest = { bucket_ms: 100 };
  const times = renderer.snapCandidateTimes();
  assert.ok(times.every((t) => t > 6), `short blip should not be a grid line, got ${times}`);
  assert.equal(times.length, 1);
  assert.equal(renderer.nearestSnapCandidate(4, 1), null);
  assert.equal(renderer.nearestSnapCandidate(7, 1), times[0]);
  assert.equal(renderer.snapCandidateTimes(), times);
});
