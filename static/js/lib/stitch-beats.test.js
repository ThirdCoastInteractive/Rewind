import assert from 'node:assert/strict';
import test from 'node:test';
import { readBeats, snapBeatUS, paintBeats } from './stitch-beats.js';

test('ruler caches sorted beats and notices a replaced tempo region', () => {
  const timeline = { dataset: { beats: '[[500000,0,120],[0,1,120]]' } };
  assert.equal(readBeats(timeline)[0][0], 0);
  timeline.dataset.beats = '[[413793,0,145]]';
  assert.equal(readBeats(timeline)[0][2], 145);
  timeline.dataset.beats = 'bad';
  assert.deepEqual(readBeats(timeline), []);
});

test('beat snap respects frame mode, exact audio, Alt and zoom', () => {
  const beat = [[0, 1, 145], [413793, 0, 145]];
  const opts = [beat, 420000, 1000000, 1000, 30];
  assert.equal(snapBeatUS(...opts, true), 400000);
  assert.equal(snapBeatUS(...opts, false), 413793);
  assert.equal(snapBeatUS(...opts, true, true), null);
  assert.equal(snapBeatUS(beat, 420000, 1000000, 2000, 30, true), null);
  assert.equal(snapBeatUS(beat, 900000, 257000000, 1000, 30, true), null);
  assert.equal(snapBeatUS(beat, 0, 1000000, 1000, 30, true), 0);
});

test('only visible beats render, with distinct downbeats', () => {
  const ticks = [];
  const content = {
    ownerDocument: {
      createDocumentFragment: () => ({ append: tick => ticks.push(tick) }),
      createElement: () => ({ style: {}, dataset: {} }),
    },
    append: () => {},
  };
  paintBeats(content, { dataset: { beats: '[[0,1,120],[500000,0,120],[1000000,1,120],[1500000,0,120]]' } },
    { scrollLeft: 40, viewportWidth: 75, scale: 100, durationUS: 2000000 });
  assert.deepEqual(ticks.map(t => t.style.left), ['25%', '50%']);
  assert.notEqual(ticks[0].style.height, ticks[1].style.height);
});
