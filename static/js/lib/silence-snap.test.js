import test from 'node:test';
import assert from 'node:assert/strict';
import { dragGhostRange, shiftHeld, silenceSnapActive, snapCandidateOffsets } from './silence-snap.js';

test('shift inverts the snap toggle and does not stick', () => {
  assert.equal(silenceSnapActive(false, null), false);
  assert.equal(silenceSnapActive(true, null), true);
  assert.equal(silenceSnapActive(false, { shiftKey: true }), true);
  assert.equal(silenceSnapActive(true, { shiftKey: true }), false);
  assert.equal(silenceSnapActive(false, { shift: true }), true);
  assert.equal(shiftHeld({ type: 'keydown', key: 'Shift', shiftKey: true }), true);
  assert.equal(shiftHeld({ type: 'keyup', key: 'Shift', shiftKey: true }), false);
  assert.equal(silenceSnapActive(true, { type: 'keyup', key: 'Shift', shiftKey: true }), true);
});

test('snap candidate offsets stay inside the visible window', () => {
  assert.deepEqual(snapCandidateOffsets([10, 50, 90, 150], 0, 100), [0.1, 0.5, 0.9]);
  assert.deepEqual(snapCandidateOffsets([10], 10, 10), []);
  assert.deepEqual(snapCandidateOffsets(null, 0, 10), []);
  assert.deepEqual(snapCandidateOffsets([Number.NaN, 4], 0, 8), [0.5]);
});

test('drag ghost is the pointer range only while it differs from the snap', () => {
  assert.equal(dragGhostRange(false, 1, 4, 1.8, 4), null);
  assert.equal(dragGhostRange(true, 1, 4, 1, 4), null);
  assert.deepEqual(dragGhostRange(true, 4, 1, 1.8, 4), { start: 1, end: 4 });
  assert.equal(dragGhostRange(true, 1, 1, 1.5, 1.5), null);
});
