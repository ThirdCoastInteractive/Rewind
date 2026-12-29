import test from 'node:test';
import assert from 'node:assert/strict';
import { attachRenderedFrame, prepareOverlay } from './stitch-overlay-preview.js';

test('image layers use their own project asset without reloading on each refresh', () => {
  const loads = [];
  const img = {
    dataset: { overlayAsset: 'asset-a' },
    getAttribute: () => loads.at(-1),
    setAttribute: (name, value) => { assert.equal(name, 'src'); loads.push(value); },
  };
  const node = { dataset: {}, querySelector: () => img };
  prepareOverlay(node, 'first');
  prepareOverlay(node, 'first');
  prepareOverlay(node, 'second');
  assert.deepEqual(loads, ['/api/stitch/projects/first/assets/asset-a', '/api/stitch/projects/second/assets/asset-a']);
});

test('review frames are bound to the playhead, revision and active stage', async t => {
  const events = {};
  const button = {
    addEventListener: (name, callback) => { events[name] = callback; },
    removeEventListener: name => { delete events[name]; },
    setAttribute() {}, removeAttribute() {},
  };
  const image = { removeAttribute() { delete this.src; } };
  const result = { hidden: true, querySelector: () => image };
  const root = { dataset: { timelineRevision: '12', durationUs: '4000000' } };
  const stage = {
    dataset: { projectId: 'clip-a' }, isConnected: true,
    querySelector: selector => ({ '[data-live-preview]': root, '[data-frame-preview-result]': result, '[data-review-frame]': button })[selector],
  };
  const player = { currentTime: 2.5, pause() {}, on(name, cb) { events[name] = cb; return this; } };
  const response = () => new Response('image', {headers: {'Content-Type': 'image/png'}});
  const fetch = t.mock.method(globalThis, 'fetch', async () => response());
  const release = attachRenderedFrame(stage, player);
  await events.click();
  const [url, opts] = fetch.mock.calls[0].arguments;
  assert.equal(url, '/api/stitch/projects/clip-a/frames');
  assert.deepEqual(JSON.parse(opts.body), { revision: 12, frame_time_us: 2500000, quality: 'high', format: 'png' });
  assert.equal(result.hidden, false);
  assert.match(image.src, /^blob:/);
  events.play();
  assert.equal(result.hidden, true);
  assert.equal(image.src, undefined);
  let finish;
  fetch.mock.mockImplementation(() => new Promise(resolve => { finish = resolve; }));
  const pending = events.click();
  player.currentTime = 3;
  events.timeupdate();
  finish(response());
  await pending;
  assert.equal(result.hidden, true);
  const switched = events.click();
  release();
  finish(response());
  await switched;
  assert.equal(result.hidden, true);
  assert.equal(events.click, undefined);
});
