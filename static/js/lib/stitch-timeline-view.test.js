import test from 'node:test';
import assert from 'node:assert/strict';
import { rulerModel } from './stitch-timeline.js';
import {
  clipLabel, mediaStatusText, paintRuler, placeClip, syncClipSliver, thumbnailState, waveformAvailability,
} from './stitch-timeline-view.js';

test('clip names prefer text or a legacy title, then a short type and source hint', () => {
  assert.equal(clipLabel({ text: 'Handoff short beat', type: 'clip' }), 'Handoff short beat');
  assert.equal(clipLabel({ legacyTitle: 'Handoff long beat', type: 'clip' }), 'Handoff long beat');
  assert.equal(clipLabel({ text: 'Handoff short beat', legacyTitle: 'other' }), 'Handoff short beat');
  assert.equal(clipLabel({ type: 'video', videoID: 'bf7afb79-9d10-5076-8f35-077fdbf771cf' }), 'Video · bf7afb79');
  assert.equal(clipLabel({ type: 'clip', clipID: 'a7e66b62-ed43-4920-afe0-efe3097aaf27' }), 'Clip · a7e66b62');
  assert.equal(clipLabel({ type: 'gap' }), 'Gap');
  assert.equal(clipLabel({ legacyText: '  Title card  ', type: 'title' }), 'Title card');
});

test('thumbnails and waveforms expose loading and unavailable states', () => {
  assert.equal(thumbnailState({ videoID: '' }), 'unavailable');
  assert.equal(thumbnailState({ videoID: 'bf7afb79', failed: true }), 'unavailable');
  assert.equal(thumbnailState({ videoID: 'bf7afb79' }), 'loading');
  assert.equal(thumbnailState({ videoID: 'bf7afb79', loaded: true }), 'ready');
  assert.equal(waveformAvailability({ videoID: '' }), 'unavailable');
  assert.equal(waveformAvailability({ videoID: 'bf7afb79', failed: true }), 'unavailable');
  assert.equal(waveformAvailability({ videoID: 'bf7afb79' }), 'loading');
  assert.equal(waveformAvailability({ videoID: 'bf7afb79', ready: true }), 'ready');
  assert.equal(mediaStatusText('thumbnail', 'loading', true), 'Loading thumbnail');
  assert.equal(mediaStatusText('thumbnail', 'unavailable', false), 'No video');
  assert.equal(mediaStatusText('thumbnail', 'unavailable', true), 'Thumbnail unavailable');
  assert.equal(mediaStatusText('waveform', 'loading', true), 'Loading waveform');
  assert.equal(mediaStatusText('waveform', 'unavailable', false), 'No audio');
  assert.equal(mediaStatusText('waveform', 'unavailable', true), 'Waveform unavailable');
  assert.equal(mediaStatusText('waveform', 'ready', true), '');
});

test('a 2.5s clip in a 32s sequence stays clickable without moving later clips', () => {
  const durationUS = 32_000_000;
  const lane = 160;
  const short = placeClip({ startUS: 4_000_000, spanUS: 2_500_000, durationUS, laneWidthPx: lane, minPx: 14 });
  const long = placeClip({ startUS: 6_500_000, spanUS: 16_000_000, durationUS, laneWidthPx: lane, minPx: 14 });
  assert.ok(short.widthPx < 14);
  assert.equal(short.compact, true);
  assert.equal(short.leftPercent, 4_000_000 / durationUS * 100);
  assert.equal(short.widthPercent, 2_500_000 / durationUS * 100);
  assert.equal(long.compact, false);
  assert.equal(long.leftPercent, 6_500_000 / durationUS * 100);
  assert.equal(long.widthPercent, 16_000_000 / durationUS * 100);
  assert.ok(short.hit.right - short.hit.left >= 13.9);
  assert.ok(short.hit.left >= 0 && short.hit.right <= lane + 0.01);
  const wide = placeClip({ startUS: 4_000_000, spanUS: 2_500_000, durationUS, laneWidthPx: 900, minPx: 14 });
  assert.equal(wide.compact, false);
  assert.ok(wide.widthPx > 14);
  const end = placeClip({ startUS: 30_500_000, spanUS: 1_000_000, durationUS, laneWidthPx: lane, minPx: 14 });
  assert.equal(end.growLeft, true);
  assert.ok(end.hit.right <= lane + 0.01);
  const style = { left: '12.500000%', width: '7.812500%' };
  const classes = new Set();
  const clip = {
    style,
    classList: {
      toggle(name, on) { if (on) classes.add(name); else classes.delete(name); },
      contains: (name) => classes.has(name),
    },
    getBoundingClientRect: () => ({ left: short.leftPx, width: short.widthPx }),
  };
  syncClipSliver(clip, { laneLeft: 0, laneWidth: lane, minPx: 14 });
  assert.equal(style.left, '12.500000%');
  assert.equal(style.width, '7.812500%');
  assert.equal(classes.has('is-time-sliver'), true);
});

test('ruler paint keeps the fitted 10 percent tick and does not repeat unchanged ticks', () => {
  const ticks = rulerModel({ durationUS: 3_000_000, scrollLeft: 0, viewportWidth: 1200, gutterPx: 96, scale: (1200 - 96) / 3, fps: 30 }).ticks;
  const nodes = [];
  const content = {
    dataset: {},
    ownerDocument: {
      createElement() {
        return {
          attributes: {},
          style: {},
          textContent: '',
          setAttribute(name, value) { this.attributes[name] = value; },
        };
      },
    },
    replaceChildren(...created) { nodes.splice(0, nodes.length, ...created); },
  };
  assert.equal(paintRuler(content, ticks), true);
  assert.equal(nodes.length, 11);
  assert.equal(nodes.find((node) => node.attributes['data-time-us'] === '300000').style.left, '10%');
  assert.equal(paintRuler(content, ticks), false);
  assert.equal(nodes.length, 11);
});
