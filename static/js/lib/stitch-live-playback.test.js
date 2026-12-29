import test from 'node:test';
import assert from 'node:assert/strict';
import { attachStitchLiveControls, censorRegionPosition, StitchLivePlayback } from './stitch-live-playback.js';
import { effectSourceFrame } from './stitch-effect-preview.js';
import { CensorPreview } from './stitch-censor-preview.js';

test('a paused mosaic repaints when the sought frame arrives and detaches on cleanup', (t) => {
  const previous = globalThis.document;
  t.after(() => { globalThis.document = previous; });
  const draws = [];
  const ctx = {
    setTransform() {}, save() {}, restore() {}, fillRect() {}, clearRect() {},
    beginPath() {}, rect() {}, clip() {}, drawImage(...args) { draws.push(args); },
  };
  const createElement = () => ({ width: 100, height: 100, getContext: () => ctx });
  globalThis.document = { createElement };
  const getBoundingClientRect = () => ({ left: 0, top: 0, width: 100, height: 100 });
  const video = { readyState: 2, videoWidth: 200, seeking: true, getBoundingClientRect };
  const pane = { querySelector: () => video, getBoundingClientRect };
  const stage = { querySelectorAll: () => [pane], getBoundingClientRect };
  const listeners = new Map();
  const root = {
    dataset: { canvasWidth: '200', canvasHeight: '200' }, querySelector: () => stage,
    addEventListener(name, cb, capture) { assert.equal(capture, true); listeners.set(name, cb); },
    removeEventListener(name, cb, capture) {
      assert.equal(capture, true);
      assert.equal(listeners.get(name), cb);
      listeners.delete(name);
    },
  };
  const el = {
    dataset: { effect: 'mosaic', effectAmount: '16', restX: '0', restY: '0', keyframes: '[{"at_us":100,"x":80,"y":40}]' },
    style: {}, querySelector: createElement, getBoundingClientRect,
  };
  const preview = new CensorPreview(root, [{ el, start: 0 }]);
  preview.paint(50);
  assert.equal(el.style.left, '20%');
  assert.equal(el.style.top, '10%');
  assert.equal(draws.length, 0);
  video.seeking = false;
  listeners.get('seeked')();
  assert.equal(draws.length, 3);
  assert.equal(draws[0][0], video);
  assert.deepEqual(draws[1].slice(-2), [12, 12]);
  preview.destroy();
  assert.equal(listeners.size, 0);
});

test('picture effects map the project clock to the intended source frames', () => {
  const frames = kind => Array.from({length: 6}, (_, i) => effectSourceFrame(kind, i, 6));
  assert.deepEqual(frames('freeze'), [0,0,0,0,0,0]);
  assert.deepEqual(frames('reverse'), [5,4,3,2,1,0]);
  assert.deepEqual(frames('rewind_stutter'), [1,0,1,0,1,0]);
  assert.deepEqual(frames('slow_mo'), [0,0,1,1,2,2]);
  const ramp = frames('speed_ramp');
  assert.equal(ramp[0], 0);
  assert.equal(ramp.at(-1), 5);
  assert.deepEqual(ramp, [...ramp].sort((a,b) => a-b));
});

test('censor regions move from rest through keyframes and then hold', () => {
  const rest = { x: 10, y: 20, at_us: 1_000_000 };
  const keyframes = [
    { at_us: 5_000_000, x: 110, y: 220 },
    { at_us: 3_000_000, x: 110, y: 20 },
  ];
  assert.deepEqual(censorRegionPosition(rest, keyframes, 0), { x: 10, y: 20 });
  assert.deepEqual(censorRegionPosition(rest, keyframes, 1_000_000), { x: 10, y: 20 });
  assert.deepEqual(censorRegionPosition(rest, keyframes, 2_000_000), { x: 60, y: 20 });
  assert.deepEqual(censorRegionPosition(rest, keyframes, 4_000_000), { x: 110, y: 120 });
  assert.deepEqual(censorRegionPosition(rest, keyframes, 9_000_000), { x: 110, y: 220 });
  assert.deepEqual(
    censorRegionPosition({ x: 0, y: 0, at_us: 0 }, [{ at_us: 0, x: 4, y: 6 }, { at_us: 10, x: 14, y: 6 }], 5),
    { x: 9, y: 6 },
  );
  assert.deepEqual(
    censorRegionPosition({ x: 5, y: 5, at_us: 100 }, [{ at_us: 0, x: 0, y: 0 }, { at_us: 200, x: 15, y: 5 }], 150),
    { x: 10, y: 5 },
  );
  assert.equal(censorRegionPosition({ x: 0, y: 0 }, [], 0), null);
  assert.equal(censorRegionPosition({ x: 0, y: 0, at_us: 0 }, [{ at_us: 'nope', x: 1, y: 1 }], 0), null);
});

test('a live smart clock jumps between source times, holds during speech and follows backward seeks', () => {
  const { player } = fixture([segment('s', 0, 3, 0, [state(0, 3)])]);
  const clock = { dataset: { clockLabel: 'Dead air' }, textContent: '' };
  player.overlayElements = [{ el: { hidden: false }, start: 0, end: 3e6, clock, spans: [
    { start_us: 0, end_us: 1e6, value_us: 0, rate: 2 },
    { start_us: 1e6, end_us: 2e6, value_us: 2e6, rate: 0 },
    { start_us: 2e6, end_us: 3e6, value_us: 2e6, rate: 2 },
  ] }];
  player.paint(1.75);
  assert.equal(clock.textContent, 'Dead air 00:00:02');
  player.paint(2.5);
  assert.equal(clock.textContent, 'Dead air 00:00:03');
  player.paint(.5);
  assert.equal(clock.textContent, 'Dead air 00:00:01');
});

class FakeVideo {
  constructor() {
    this.dataset = {};
    this.style = {};
    this.readyState = 1;
    this._time = 0;
    this.currentSrc = '';
    this.paused = true;
    this._muted = false;
    this._volume = 1;
    this.volumeWrites = 0;
    this.muteWrites = 0;
    this.attrs = new Map();
    this.listeners = new Map();
    this.playResult = Promise.resolve();
  }
  get currentTime() { return this._time; }
  set currentTime(value) { this._time = value; this.dispatch("seeked"); }
  get src() { return this.attrs.get('src') || ''; }
  set src(value) { this.setAttribute('src', value); }
  get muted() { return this._muted; }
  set muted(value) { this._muted = Boolean(value); this.muteWrites++; }
  get volume() { return this._volume; }
  set volume(value) { this._volume = value; this.volumeWrites++; }
  getAttribute(name) { return this.attrs.get(name) || null; }
  setAttribute(name, value) { this.attrs.set(name, String(value)); if (name === 'src') this.currentSrc = String(value); }
  removeAttribute(name) { this.attrs.delete(name); if (name === 'src') this.currentSrc = ''; }
  closest(selector) { return selector === '[data-live-pane]' ? this.slot : selector === '[data-live-layer]' ? this.slot?.layer : null; }
  load() {}
  pause() { this.paused = true; }
  play() { this.paused = false; return this.playResult; }
  addEventListener(name, callback) { const items = this.listeners.get(name) || new Set(); items.add(callback); this.listeners.set(name, items); }
  removeEventListener(name, callback) { this.listeners.get(name)?.delete(callback); }
  dispatch(name) { for (const callback of this.listeners.get(name) || []) callback(); }
}

class FakeSlot {
  constructor(video) { this.video = video; this.hidden = true; this.style = {}; }
  querySelector(selector) { return selector === 'video' ? this.video : null; }
  closest(selector) { return selector === '[data-live-pane]' ? this : selector === '[data-live-layer]' ? this.layer : null; }
}

class FakeLayer {
  constructor(name) { this.dataset = { liveLayer: name }; this.hidden = name === 'secondary'; this.style = {}; this.slots = []; }
  querySelectorAll(selector) {
    if (selector === '[data-pane-slot]') return this.slots;
    if (selector === '[data-live-video]') return this.slots.map((slot) => slot.video);
    return [];
  }
}

function state(start, end, count = 1) {
  const panes = Array.from({ length: count }, (_, index) => ({
    dataset: { paneStyle: `left:${index}`, videoStyle: 'crop' },
  }));
  return {
    dataset: { startUs: String(start), endUs: String(end) },
    hidden: true,
    querySelectorAll(selector) { return selector === '[data-live-pane-state]' ? panes : []; },
  };
}

function segment(id, start, end, sourceIn, states, videoId = id, transitionKind = '', transitionDuration = 0) {
  return {
    dataset: { startUs: String(start), endUs: String(end), sourceInUs: String(sourceIn), videoId, sourceUrl: `/api/videos/${videoId}/stream`, transitionKind, transitionDurationUs: String(transitionDuration) },
    hidden: true,
    querySelectorAll(selector) { return selector === '[data-live-state]' ? states : []; },
  };
}

function fixture(parts, options = {}) {
  const transition = parts.some((part) => part.dataset.transitionKind);
  const layers = [new FakeLayer('primary')];
  if (transition || options.secondary) layers.push(new FakeLayer('secondary'));
  const videos = Array.from({ length: layers.length * 3 }, () => new FakeVideo());
  videos.forEach((video) => { video.readyState = options.readyState ?? 2; });
  const slots = videos.map((video, index) => {
    const slot = new FakeSlot(video);
    slot.dataset = { paneSlot: String(index) };
    video.slot = slot;
    slot.layer = layers[Math.floor(index / 3)];
    slot.layer.slots.push(slot);
    return slot;
  });
  const bleeps = options.bleeps || [];
  const overlays = options.overlays || [];
  const captions = options.captions || [];
  let captionQueries = 0;
  const status = { textContent: '' };
  const root = {
    dataset: { durationUs: String(options.duration ?? 3_000_000), censorMode: options.mode || 'silence', censorToneHz: '750', censorClipId: options.clipId || '', previewUnavailable: 'false' },
    querySelectorAll(selector) {
      if (selector === '[data-live-segment]') return parts;
      if (selector === '[data-pane-slot]') return slots;
      if (selector === '[data-live-video]') return videos;
      if (selector === '[data-live-layer]') return layers;
      if (selector === '[data-live-caption]') { captionQueries++; return captions; }
      if (selector === '[data-live-bleep]') return bleeps;
      if (selector === '[data-live-overlay]') return overlays;
      return [];
    },
    querySelector(selector) { return selector === '[data-live-preview-error]' ? status : null; },
  };
  const container = { querySelector: (selector) => selector === '[data-live-preview]' ? root : null };
  globalThis.document = { hidden: false, addEventListener() {}, removeEventListener() {} };
  globalThis.window = { AudioContext: null };
  globalThis.requestAnimationFrame = () => 1;
  globalThis.cancelAnimationFrame = () => {};
  globalThis.performance = { now: () => 1000 };
  return { player: new StitchLivePlayback(container), root, videos, slots, layers, status, captionQueryCount: () => captionQueries };
}

test('saved and draft looks follow the correct side of a crossfade', () => {
  const grayscale = segment('a', 0, 1_500_000, 0, [state(0, 1_500_000, 2)]);
  grayscale.dataset.previewFilter = 'grayscale(1)';
  const inherited = segment('b', 1_000_000, 3_000_000, 0, [state(1_000_000, 3_000_000)], 'b', 'fade', 500_000);
  inherited.dataset.inheritPictureLook = 'true';
  const { player, videos } = fixture([grayscale, inherited]);
  assert.equal(videos[0].style.filter, 'grayscale(1)');
  assert.equal(videos[1].style.filter, 'grayscale(1)');
  player.seekTo(1.25);
  assert.equal(videos[0].style.filter, 'grayscale(1)');
  assert.equal(videos[3].style.filter, '');
  player.setProjectLookFilter('invert(1)');
  assert.equal(videos[0].style.filter, 'grayscale(1)');
  assert.equal(videos[3].style.filter, 'invert(1)');
  player.seekTo(2);
  assert.equal(videos[0].style.filter, 'invert(1)');
  player.setProjectLookFilter(undefined);
  assert.equal(videos[0].style.filter, '');
  player.destroy();
});

test('gap transitions pause and hide the shared video pool', () => {
  const { player, videos, slots } = fixture([
    segment('a', 0, 1_000_000, 2_000_000, [state(0, 1_000_000)]),
    segment('gap', 1_000_000, 2_000_000, 0, []),
  ], { duration: 2_000_000 });
  player.seekTo(0.5);
  videos[0].paused = false;
  player.seekTo(1.25);
  assert.equal(videos[0].paused, true);
  assert.equal(slots[0].hidden, true);
  player.destroy();
});

test('pane videos use one source and stay frame-synchronized with one audible pane', () => {
  const { player, videos, slots } = fixture([segment('a', 0, 2_000_000, 3_000_000, [state(0, 2_000_000, 2)])]);
  player.seekTo(0.5);
  assert.equal(videos[0].src, '/api/videos/a/stream');
  assert.equal(videos[1].src, '/api/videos/a/stream');
  assert.equal(videos[0].currentTime, 3.5);
  assert.equal(videos[1].currentTime, 3.5);
  assert.equal(videos[0].muted, false);
  assert.equal(videos[1].muted, true);
  assert.equal(slots[1].hidden, false);
  player.destroy();
});

test('playback rate follows the shared preview transport speeds', () => {
  const { player, videos } = fixture([segment('a', 0, 2_000_000, 0, [state(0, 2_000_000)])]);
  const rates = [];
  player.on('ratechange', (rate) => rates.push(rate));
  player.setPlaybackRate(2);
  assert.equal(player.playbackRate, 2);
  assert.equal(videos[0].playbackRate, 2);
  player.setPlaybackRate('nope');
  assert.equal(player.playbackRate, 1);
  assert.deepEqual(rates, [2, 1]);
  player.destroy();
});

test('source dialogue keeps its saved trim while the transport volume changes', () => {
  const cut = segment('speech', 0, 2_000_000, 15, [state(0, 2_000_000)]);
  cut.dataset.gainDb = '-30';
  const { player, videos } = fixture([cut]);
  player.seekTo(0.25);
  player.setVolume(0.5);
  assert.ok(Math.abs(videos[0].volume - 0.5 * 10 ** (-30 / 20)) < 1e-8);
  player.destroy();
});

test('public volume, mute, and captions controls update live preview state and emit changes', () => {
  const caption = { dataset: { startUs: '0', endUs: '1000000' }, hidden: true, querySelectorAll: () => [] };
  const { player, videos } = fixture([segment('a', 0, 2_000_000, 0, [state(0, 2_000_000)])], { captions: [caption] });
  const volumeEvents = [];
  const captionEvents = [];
  player.on('volumechange', (value) => volumeEvents.push(value));
  player.on('captionschange', (value) => captionEvents.push(value));
  player.seekTo(0.5);
  player.setVolume(0.35);
  assert.equal(player.volume, 0.35);
  assert.equal(videos[0].volume, 0.35);
  player.setMuted(true);
  assert.equal(player.muted, true);
  assert.equal(videos[0].muted, true);
  player.setMuted(false);
  assert.equal(videos[0].muted, false);
  player.setCaptionsEnabled(false);
  assert.equal(player.captionsEnabled, false);
  assert.equal(caption.hidden, true);
  player.setVolume(4);
  assert.equal(player.volume, 1, 'volume is clamped to the supported range');
  player.setMuted(true);
  player.setCaptionsEnabled(false);
  player.root.dataset.timelineRevision = '2';
  player.load();
  assert.equal(player.volume, 1);
  assert.equal(player.muted, true);
  assert.equal(player.captionsEnabled, false);
  assert.equal(caption.hidden, true, 'captions preference survives a timeline refresh');
  player.setMuted(false);
  player.setCaptionsEnabled(true);
  assert.equal(caption.hidden, false);
  assert.deepEqual(volumeEvents, [{ volume: 0.35, muted: false }, { volume: 0.35, muted: true }, { volume: 0.35, muted: false }, { volume: 1, muted: false }, { volume: 1, muted: true }, { volume: 1, muted: false }]);
  assert.deepEqual(captionEvents, [false, true]);
  player.destroy();
});

test('live fades follow the project clock and keep each source on its own time', () => {
  const { player, videos, layers } = fixture([
    segment('out', 0, 2_000_000, 0, [state(0, 2_000_000, 2)]),
    segment('in', 1_000_000, 3_000_000, 5_000_000, [state(1_000_000, 3_000_000, 2)], 'in', 'fade', 1_000_000),
  ], { duration: 3_000_000 });
  player.seekTo(1.5);
  assert.equal(layers[0].style.opacity, '1');
  assert.equal(layers[1].style.opacity, '0.5');
  assert.equal(videos[0].volume, 0.5);
  assert.equal(videos[3].volume, 0.5);
  assert.equal(videos[0].muted, false);
  assert.equal(videos[3].muted, false);
  assert.equal(videos[1].muted, true);
  assert.equal(videos[4].muted, true);

  videos[0].readyState = 2;
  videos[0].paused = false;
  videos[0].currentTime = 1.75;
  videos[3].readyState = 2;
  videos[3].paused = false;
  videos[3].currentTime = 5.75;
  player.playing = true;
  player.lastTickMs = 1000;
  globalThis.performance.now = () => 1250;
  player.tick();

  assert.equal(player.currentTime, 1.75);
  assert.equal(videos[0].currentTime, 1.75, 'the clock source is never reseeked');
  assert.equal(layers[0].style.opacity, '1');
  assert.equal(layers[1].style.opacity, '0.75');
  assert.equal(videos[3].currentTime, 5.75, 'incoming source time is not synchronized to the outgoing source clock');
  assert.equal(videos[0].volume, 0.25);
  assert.equal(videos[3].volume, 0.75);
  player.destroy();
});

test('fade-through-black preview reaches black at its midpoint', () => {
  const { player, layers } = fixture([
    segment('out', 0, 2_000_000, 0, [state(0, 2_000_000)]),
    segment('in', 1_000_000, 3_000_000, 5_000_000, [state(1_000_000, 3_000_000)], 'in', 'fade_black', 1_000_000),
  ], { duration: 3_000_000 });
  player.seekTo(1.25);
  assert.equal(layers[0].style.opacity, '0.5');
  assert.equal(layers[1].style.opacity, '0');
  player.seekTo(1.5);
  assert.equal(layers[0].style.opacity, '0');
  assert.equal(layers[1].style.opacity, '0');
  player.seekTo(1.75);
  assert.equal(layers[0].style.opacity, '0');
  assert.equal(layers[1].style.opacity, '0.5');
  player.destroy();
});

test('fade playback pauses cleanly and seeking across its boundary returns to one layer', async () => {
  const { player, videos, layers } = fixture([
    segment('out', 0, 2_000_000, 0, [state(0, 2_000_000)]),
    segment('in', 1_000_000, 3_000_000, 5_000_000, [state(1_000_000, 3_000_000)], 'in', 'fade', 1_000_000),
  ], { duration: 3_000_000 });
  player.seekTo(1.5);
  await player.play();
  assert.equal(player.playing, true);
  assert.equal(videos[0].paused, false);
  assert.equal(videos[3].paused, false);
  player.pause();
  assert.ok(videos.every((video) => video.paused), 'pause stops both sides of the fade');
  player.seekTo(2);
  assert.equal(player.index, 1);
  assert.equal(layers[0].hidden, false);
  assert.equal(layers[1].hidden, true);
  assert.equal(layers[0].style.opacity, '1');
  assert.equal(layers[1].style.opacity, '0');
  player.destroy();
});

test('playback crosses the fade into the incoming source and ends at the shortened timeline duration', async () => {
  const { player, videos, layers } = fixture([
    segment('out', 0, 1_500_000, 0, [state(0, 1_500_000)]),
    segment('in', 1_000_000, 2_000_000, 5_000_000, [state(1_000_000, 2_000_000)], 'in', 'fade', 500_000),
  ], { duration: 2_000_000 });
  let ended = 0;
  player.on('ended', () => { ended++; });
  player.seekTo(1.25);
  await player.play();
  videos[0].readyState = 2;
  videos[0].paused = false;
  videos[0].currentTime = 1.5;
  globalThis.performance.now = () => 1250;
  player.tick();
  assert.equal(player.index, 1);
  assert.equal(layers[1].hidden, true, 'the incoming segment returns to the primary pool after transition');
  assert.equal(videos[0].currentTime, 5.5);
  videos[0].readyState = 2;
  videos[0].paused = false;
  videos[0].currentTime = 6;
  globalThis.performance.now = () => 1750;
  player.tick();
  assert.equal(player.currentTime, 2);
  assert.equal(player.playing, false);
  assert.equal(ended, 1);
  player.destroy();
});

test('painting keeps the active video mute state stable between censor changes', () => {
  const bleep = { dataset: { startUs: '1000000', endUs: '2000000' } };
  const { player, videos } = fixture([segment('a', 0, 3_000_000, 0, [state(0, 3_000_000)])], { bleeps: [bleep] });
  player.paint(0.25);
  const beforeInterval = videos.map((video) => video.muteWrites);
  const beforeVolume = videos.map((video) => video.volumeWrites);
  for (let frame = 0; frame < 60; frame++) player.paint(0.25 + frame / 120);
  assert.deepEqual(videos.map((video) => video.muteWrites), beforeInterval, 'paint does not toggle mute on each animation frame');
  assert.deepEqual(videos.map((video) => video.volumeWrites), beforeVolume, 'paint does not rewrite volume outside a transition');
  player.paint(1.25);
  assert.equal(videos[0].muted, true, 'the audible pane is muted during a censor interval');
  const duringInterval = videos.map((video) => video.muteWrites);
  for (let frame = 0; frame < 60; frame++) player.paint(1.25 + frame / 120);
  assert.deepEqual(videos.map((video) => video.muteWrites), duringInterval, 'mute state remains stable during the censor interval');
  player.paint(2.25);
  assert.equal(videos[0].muted, false, 'the audible pane unmutes after the censor interval');
  player.destroy();
});

test('an SSE timeline refresh preserves a paused playhead and stable media elements', () => {
  const { player, videos } = fixture([segment('a', 0, 2_000_000, 0, [state(0, 2_000_000)])]);
  player.seekTo(0.75);
  videos[0].pause();
  const stableVideo = videos[0];
  player.root.dataset.timelineRevision = '2';
  player.load();
  assert.equal(player.currentTime, 0.75);
  assert.equal(player.paused, true);
  assert.equal(videos[0], stableVideo);
  assert.equal(videos[0].paused, true);
  player.destroy();
});

test('attribute-only timeline revision patches refresh preview state', async () => {
  let observer;
  globalThis.MutationObserver = class {
    constructor(callback) { this.callback = callback; observer = this; }
    observe(target, options) { this.target = target; this.options = options; }
    disconnect() {}
  };
  const { player, root } = fixture([segment('a', 0, 1_000_000, 0, [state(0, 1_000_000)])]);
  let calls = 0;
  const load = player.load.bind(player);
  player.load = () => { calls++; load(); };
  assert.equal(observer.options.attributes, true);
  assert.deepEqual(observer.options.attributeFilter, ['data-timeline-revision']);
  assert.equal(observer.options.childList, undefined, 'status text changes do not trigger recursive loads');
  root.dataset.timelineRevision = '2';
  observer.callback([{ type: 'attributes', attributeName: 'data-timeline-revision' }]);
  await new Promise((resolve) => setTimeout(resolve, 0));
  assert.equal(calls, 1);

  observer.callback([{ type: 'attributes', attributeName: 'data-timeline-revision' }]);
  await new Promise((resolve) => setTimeout(resolve, 0));
  assert.equal(calls, 1, 'same revision should not trigger a redundant load');
  player.destroy();
  delete globalThis.MutationObserver;
});

test('play startup is single-flight and a canceled startup cannot race a later play', async () => {
  const { player, videos } = fixture([segment('a', 0, 1_000_000, 0, [state(0, 1_000_000)])], { readyState: 0 });
  const states = [];
  player.on('playstatechange', (value) => states.push(value));
  const pending = player.play();
  await player.play();
  assert.equal(player.starting, true);
  assert.equal(player.paused, false, 'the public paused state includes pending startup');
  assert.equal(states[0].starting, true, 'pending startup is observable immediately');
  player.pause();
  const resumed = player.play();
  assert.equal(player.starting, true, 'resume starts a new play generation');
  videos[0].readyState = 1;
  videos[0].dispatch('loadedmetadata');
  await Promise.all([pending, resumed]);
  assert.equal(player.playing, true);
  player.pause();
  player.destroy();
});

test('repeated seeks during one metadata wait apply the latest requested timestamp', async () => {
  const { player, videos } = fixture([segment('a', 0, 2_000_000, 3_000_000, [state(0, 2_000_000)])], { readyState: 0 });
  player.seekTo(0.25);
  const pending = player.ensureMediaReady(videos[0], 3.25);
  player.seekTo(0.75);
  videos[0].readyState = 1;
  videos[0].dispatch('loadedmetadata');
  await assert.rejects(pending, { name: 'AbortError' });
  assert.equal(videos[0].currentTime, 3.75);
  player.destroy();
});

test('play startup follows a seek to a different source while metadata is pending', async () => {
  const { player, videos } = fixture([
    segment('a', 0, 1_000_000, 0, [state(0, 1_000_000)]),
    segment('b', 1_000_000, 2_000_000, 5_000_000, [state(1_000_000, 2_000_000)]),
  ], { duration: 2_000_000, readyState: 0 });
  const pendingPlay = player.play();
  player.seekTo(1.5);
  videos[0].readyState = 1;
  videos[0].dispatch('loadedmetadata');
  await pendingPlay;
  assert.equal(player.playing, true);
  assert.equal(videos[0].src, '/api/videos/b/stream');
  assert.equal(videos[0].currentTime, 5.5);
  player.pause();
  player.destroy();
});

test('animation frames do not rescan thousands of caption nodes', () => {
  const captions = Array.from({ length: 5000 }, (_, index) => ({
    dataset: { startUs: String(index * 1_000_000), endUs: String((index + 1) * 1_000_000) },
    hidden: true,
    querySelectorAll: () => [],
  }));
  const { player, captionQueryCount } = fixture([segment('a', 0, 2_000_000, 0, [state(0, 2_000_000)])], { captions });
  const initialQueries = captionQueryCount();
  for (let frame = 0; frame < 60; frame++) player.paint(frame / 60);
  assert.equal(captionQueryCount(), initialQueries, 'caption DOM is cached until the server revision changes');
  assert.equal(captions[0].hidden, false);
  assert.equal(captions[1].hidden, true);
  player.destroy();
});

test('source changes wait for metadata before seeking and play errors are reported', async () => {
  const first = segment('first', 0, 1_000_000, 0, [state(0, 1_000_000)]);
  const second = segment('second', 1_000_000, 2_000_000, 5_000_000, [state(1_000_000, 2_000_000)]);
  const { player, videos, status } = fixture([first, second], { duration: 2_000_000 });
  videos[0].readyState = 0;
  player.seekTo(1.5);
  const ready = player.ensureMediaReady(videos[0], 5.5);
  videos[0].readyState = 1;
  videos[0].dispatch('loadedmetadata');
  await ready;
  assert.equal(videos[0].currentTime, 5.5);
  videos[0].playResult = Promise.reject(new Error('decoder denied playback'));
  await player.play();
  assert.equal(player.paused, true);
  assert.match(status.textContent, /decoder denied playback/);
  player.destroy();
});

test('an abort from video.play stops cleanly instead of retrying playback', async () => {
  const { player, videos } = fixture([segment('a', 0, 1_000_000, 0, [state(0, 1_000_000)])]);
  videos[0].playResult = Promise.reject(new DOMException('Playback aborted', 'AbortError'));
  await player.play();
  assert.equal(player.playing, false);
  assert.equal(player.starting, false);
  assert.equal(player.paused, true);
  assert.equal(videos[0].paused, true);
  player.destroy();
});

test('mute mode does not create a tone; tone mode uses the configured frequency', () => {
  const bleep = { dataset: { startUs: '0', endUs: '1000000' } };
  let oscillators = 0;
  const gainNodes = [];
  const makeContext = () => ({
    resume: async () => {}, close: () => {}, destination: {},
    createOscillator() { oscillators++; return { frequency: {}, connect() { return this; }, start() {}, stop() {}, disconnect() {} }; },
    createGain() { const node = { gain: {}, connect() { return this; } }; gainNodes.push(node); return node; },
  });
  const silent = fixture([segment('a', 0, 1_000_000, 0, [state(0, 1_000_000)])], { mode: 'silence', bleeps: [bleep] });
  silent.player.context = makeContext();
  silent.player.playing = true;
  silent.player.paint(0.5);
  assert.equal(oscillators, 0);
  silent.player.destroy();
  const toned = fixture([segment('b', 0, 1_000_000, 0, [state(0, 1_000_000)])], { mode: 'tone', bleeps: [bleep] });
  toned.player.context = makeContext();
  toned.player.playing = true;
  toned.player.paint(0.5);
  assert.equal(oscillators, 1);
  toned.player.setVolume(0.4);
  assert.equal(gainNodes.at(-1).gain.value, 0.4, 'master volume applies to censor tone');
  toned.player.setMuted(true);
  assert.equal(gainNodes.at(-1).gain.value, 0, 'mute suppresses censor tone as well as source video');
  toned.player.destroy();
});

test('tone context starts before the first interval and sounds on later bleep', async () => {
  const bleep = { dataset: { startUs: '500000', endUs: '1000000' } };
  let oscillators = 0;
  class FakeAudioContext {
    resume() { return Promise.resolve(); }
    close() {}
    get destination() { return {}; }
    createOscillator() { oscillators++; return { frequency: {}, connect() { return this; }, start() {}, stop() {}, disconnect() {} }; }
    createGain() { return { gain: {}, connect() { return this; } }; }
  }
  const { player } = fixture([segment('a', 0, 2_000_000, 0, [state(0, 2_000_000)])], { mode: 'tone', bleeps: [bleep] });
  globalThis.AudioContext = FakeAudioContext;
  globalThis.window.AudioContext = FakeAudioContext;
  await player.play();
  assert.ok(player.context, 'context is created during the user play gesture');
  assert.equal(oscillators, 0, 'no tone plays before the interval');
  player.paint(0.75);
  assert.equal(oscillators, 1, 'the later interval can create a tone');
  player.destroy();
  delete globalThis.AudioContext;
});

test('uploaded censor sound uses the authorized sample and interval-relative offset', async () => {
  const bleep = { dataset: { startUs: '500000', endUs: '1500000' } };
  const starts = [];
  const destinations = [];
  let masterGain;
  const context = {
    resume: async () => {}, close: () => {}, destination: {},
    decodeAudioData: async () => ({ duration: 3 }),
    createGain() { masterGain = { gain: {}, connect: (target) => destinations.push(target) }; return masterGain; },
    createBufferSource() { return { connect(target) { destinations.push(target); }, start(...args) { starts.push(args); }, stop() {}, disconnect() {} }; },
  };
  const originalFetch = globalThis.fetch;
  globalThis.fetch = async (url, options) => {
    assert.equal(url, '/api/audio/safe-sample/file');
    assert.equal(options.credentials, 'same-origin');
    return { ok: true, arrayBuffer: async () => new ArrayBuffer(8) };
  };
  const { player, videos } = fixture([segment('a', 0, 2_000_000, 0, [state(0, 2_000_000)])], { mode: 'clip', clipId: 'safe-sample', bleeps: [bleep] });
  player.context = context;
  player.setVolume(0.25);
  await player.play();
  player.paint(0.75);
  assert.deepEqual(starts, [[0, 0.25, 0.75]]);
  assert.equal(masterGain.gain.value, 0.25);
  assert.equal(destinations.at(-1), masterGain, 'censor clip passes through the master gain');
  assert.equal(videos[0].muted, true);
  player.setMuted(true);
  assert.equal(masterGain.gain.value, 0, 'master mute suppresses censor clip');
  player.destroy();
  globalThis.fetch = originalFetch;
});

test('overlapping and nested censor intervals retain full union coverage', () => {
  const { player } = fixture([segment('a', 0, 4_000_000, 0, [state(0, 4_000_000)])], {
    bleeps: [
      { dataset: { startUs: '1000000', endUs: '3000000' } },
      { dataset: { startUs: '2000000', endUs: '2500000' } },
    ],
  });
  assert.ok(player.isBleeping(2.6));
  assert.equal(player.isBleeping(3.0), null);
  player.destroy();
});

test('server-rendered overlays are visible only during their project intervals', () => {
  const overlay = { dataset: { startUs: '10000000', endUs: '15000000' }, hidden: false };
  const { player } = fixture([segment('a', 0, 20_000_000, 0, [state(0, 20_000_000)])], {
    duration: 20_000_000,
    overlays: [overlay],
  });
  assert.equal(overlay.hidden, true);
  player.seekTo(12);
  assert.equal(overlay.hidden, false);
  player.seekTo(15);
  assert.equal(overlay.hidden, true);
  player.destroy();
});

test('clip changes invalidate loaded and pending censor audio', async () => {
  const { player, root } = fixture([segment('a', 0, 2_000_000, 0, [state(0, 2_000_000)])], { mode: 'clip', clipId: 'first' });
  player.context = { decodeAudioData: async (bytes) => ({ id: bytes.byteLength, duration: 2 }), close() {} };
  const originalFetch = globalThis.fetch;
  let finishFetch;
  globalThis.fetch = () => new Promise((resolve) => { finishFetch = resolve; });
  const pending = player.loadCensorClip();
  root.dataset.censorClipId = 'second';
  player.load();
  finishFetch({ ok: true, arrayBuffer: async () => new ArrayBuffer(5) });
  await assert.rejects(pending, { name: 'AbortError' });
  assert.equal(player.clipBuffer, null, 'stale completion must not install the previous sound');
  globalThis.fetch = async (url) => {
    assert.match(url, /second/);
    return { ok: true, arrayBuffer: async () => new ArrayBuffer(7) };
  };
  const loaded = await player.loadCensorClip();
  assert.equal(loaded.id, 7);
  root.dataset.censorClipId = 'third';
  player.load();
  assert.equal(player.clipBuffer, null, 'a loaded sample is cleared when settings change');
  globalThis.fetch = originalFetch;
  player.destroy();
});

test('destroy removes media sources and clears pending metadata listeners', () => {
  const { player, videos } = fixture([segment('a', 0, 1_000_000, 0, [state(0, 1_000_000)])], { readyState: 0 });
  assert.ok(videos[0].listeners.get('loadedmetadata')?.size);
  player.destroy();
  assert.equal(videos[0].getAttribute('src'), null);
  assert.equal(videos[0].listeners.get('loadedmetadata')?.size || 0, 0);
});

test('rapid source changes cancel the old metadata wait before it can seek the new source', async () => {
  const { player, videos } = fixture([
    segment('a', 0, 1_000_000, 100_000_000, [state(0, 1_000_000)]),
    segment('b', 1_000_000, 2_000_000, 500_000_000, [state(1_000_000, 2_000_000)]),
  ], { duration: 2_000_000, readyState: 0 });
  player.seekTo(0.5);
  const oldWait = player.ensureMediaReady(videos[0], 100.5);
  player.seekTo(1.5);
  await assert.rejects(oldWait, { name: 'AbortError' });
  videos[0].readyState = 1;
  videos[0].dispatch('loadedmetadata');
  assert.equal(videos[0].currentTime, 500.5);
  player.destroy();
});

test('pause and destroy during metadata wait never resume playback', async () => {
  const { player, videos } = fixture([segment('a', 0, 1_000_000, 12_000_000, [state(0, 1_000_000)])], { readyState: 0 });
  const pendingPlay = player.play();
  player.pause();
  videos[0].readyState = 1;
  videos[0].dispatch('loadedmetadata');
  await pendingPlay;
  assert.equal(videos[0].paused, true);
  assert.equal(player.paused, true);
  player.destroy();
});

test('cut boundary seeks with the new cut source-in time', () => {
  const { player, videos } = fixture([
    segment('a', 0, 1_000_000, 100_000_000, [state(0, 1_000_000)]),
    segment('b', 1_000_000, 2_000_000, 500_000_000, [state(1_000_000, 2_000_000)]),
  ], { duration: 2_000_000 });
  player.seekTo(0.99);
  player.playing = true;
  videos[0].readyState = 2;
  videos[0].paused = false;
  videos[0].currentTime = 101;
  globalThis.performance.now = () => 1010;
  player.lastTickMs = 1000;
  player.tick();
  assert.equal(player.index, 1);
  assert.equal(videos[0].currentTime, 500);
  player.destroy();
});

test('a small playback drift leaves the element rate alone', () => {
  const { player, videos } = fixture([segment('a', 0, 3_000_000, 0, [state(0, 3_000_000)])]);
  player.playing = true;
  player.seekTo(1);
  player.lastTickMs = 1000;
  const master = videos[0];
  master.readyState = 2;
  master.paused = false;
  master.playbackRate = 1;
  master.currentTime = 1.1;
  globalThis.performance.now = () => 1016;
  player.tick();
  assert.equal(master.currentTime, 1.1);
  assert.equal(master.playbackRate, 1);
  assert.equal(player.currentTime, 1.1);
  master.currentTime = 3;
  globalThis.performance.now = () => 1032;
  player.tick();
  assert.equal(master.currentTime, 3);
  assert.equal(master.playbackRate, 1);
  assert.equal(player.currentTime, 3);
  player.destroy();
});

test('a hard cut keeps an in-flight seek and reuses the recording for the following cut', () => {
  const parts = [0, 1, 2].map(i => segment(String(i), i * 1e6, (i + 1) * 1e6, 30e6 * (i + 1), [state(i * 1e6, (i + 1) * 1e6)], 'archive'));
  const { player, videos } = fixture(parts, { duration: 3e6, secondary: true });
  player.playing = true;
  videos[3].readyState = 0;
  player.warmNext(.5);
  assert.equal(player.promoteWarm(1), true);
  assert.equal(player.stage, 'secondary');
  assert.equal(videos[0].getAttribute('src'), '/api/videos/archive/stream');
  videos[3].readyState = 3;
  videos[3].dispatch('loadedmetadata');
  videos[3].dispatch('seeked');
  player.destroy();
});

test('a warmed next clip takes over at the cut without seeking the clip that was playing', async () => {
  const { player, videos, layers } = fixture([
    segment('a', 0, 4_000_000, 10_000_000, [state(0, 4_000_000)]),
    segment('b', 4_000_000, 8_000_000, 50_000_000, [state(4_000_000, 8_000_000)]),
  ], { duration: 8_000_000, secondary: true });
  player.seekTo(0.5);
  player.playing = true;
  const outgoing = videos[0];
  const warm = videos[3];
  outgoing.readyState = 3;
  outgoing.paused = false;
  outgoing.playbackRate = 1;
  outgoing.currentTime = 10.5;
  player.lastTickMs = 1000;
  globalThis.performance.now = () => 1016;
  player.tick();
  assert.equal(warm.getAttribute('src'), null, 'the next clip stays unloaded until the lead window');

  player.time = 1.2;
  outgoing.currentTime = 11.3;
  player.lastTickMs = 1000;
  globalThis.performance.now = () => 1016;
  player.tick();
  await new Promise((resolve) => setTimeout(resolve, 0));
  assert.equal(warm.getAttribute('src'), '/api/videos/b/stream');
  assert.equal(warm.getAttribute('preload'), 'auto');
  assert.equal(warm.muted, true);
  assert.equal(warm.paused, true);
  assert.equal(warm.currentTime, 50);
  assert.equal(outgoing.currentTime, 11.3);
  assert.equal(outgoing.playbackRate, 1);
  assert.equal(layers[1].hidden, true);

  player.time = 0.2;
  outgoing.currentTime = 10.216;
  player.lastTickMs = 1000;
  globalThis.performance.now = () => 1016;
  player.tick();
  assert.equal(warm.getAttribute('src'), null, 'leaving the lead drops the idle stream');
  assert.equal(warm.getAttribute('preload'), 'none');

  player.time = 1.2;
  outgoing.currentTime = 11.216;
  player.lastTickMs = 1000;
  globalThis.performance.now = () => 1016;
  player.tick();
  await new Promise((resolve) => setTimeout(resolve, 0));
  warm.readyState = 3;
  warm.seeking = false;
  outgoing.currentTime = 14;
  player.time = 3.99;
  player.lastTickMs = 1000;
  globalThis.performance.now = () => 1020;
  player.tick();
  assert.equal(player.index, 1);
  assert.ok(Math.abs(player.currentTime - 4) < 1e-9);
  assert.equal(outgoing.currentTime, 14, 'the outgoing element is not seeked');
  assert.equal(outgoing.getAttribute('src'), null);
  assert.equal(layers[0].hidden, true);
  assert.equal(layers[1].hidden, false);
  assert.equal(warm.paused, false);
  assert.equal(warm.muted, false);
  assert.equal(warm.currentTime, 50);
  player.destroy();
});

test('frame stepping seeks the source even when the change is less than the playback sync tolerance', () => {
  const { player, videos } = fixture([segment('a', 0, 2_000_000, 0, [state(0, 2_000_000)])]);
  player.seekTo(1);
  player.seekTo(1 + 1 / 30);
  assert.equal(videos[0].currentTime, 1 + 1 / 30);
  player.destroy();
});

test('cut playback holds word timing until the new source seek lands', () => {
  const { player, videos } = fixture([
    segment('a', 0, 1_000_000, 100_000_000, [state(0, 1_000_000)]),
    segment('b', 1_000_000, 2_000_000, 5_000_000, [state(1_000_000, 2_000_000)]),
    segment('c', 2_000_000, 3_000_000, 12_000_000, [state(2_000_000, 3_000_000)]),
  ], { duration: 3_000_000 });
  player.playing = true;
  player.seekTo(1);
  player.lastTickMs = 1000;
  const master = videos[0];
  master.readyState = 2;
  master.paused = false;
  master.currentTime = 101;
  master.seeking = true;
  globalThis.performance.now = () => 1016;
  player.tick();
  assert.equal(player.currentTime, 1);
  assert.equal(player.index, 1);
  assert.equal(master.currentTime, 101, 'a seek in flight is not corrected again');
  master.seeking = false;
  master.currentTime = 5.032;
  globalThis.performance.now = () => 1032;
  player.tick();
  assert.ok(Math.abs(master.currentTime - 5.032) < 1e-9);
  assert.ok(Math.abs(player.currentTime - 1.032) < 1e-9);
  master.paused = true;
  master.ended = true;
  master.currentTime = 6;
  globalThis.performance.now = () => 1048;
  player.tick();
  assert.equal(player.currentTime, 2);
  assert.equal(player.index, 2);
  player.destroy();
});

test('a stalled active source holds word timing and native muting works without Web Audio', async () => {
  const bleep = { dataset: { startUs: '0', endUs: '1000000' } };
  const { player, videos, status } = fixture([segment('a', 0, 1_000_000, 0, [state(0, 1_000_000)])], { readyState: 2, mode: 'tone', bleeps: [bleep] });
  globalThis.window.AudioContext = null;
  await player.play();
  assert.equal(player.paused, false);
  assert.equal(videos[0].muted, true);
  player.playing = true;
  player.time = 0.4;
  videos[0].readyState = 2;
  videos[0].paused = true;
  videos[0].currentTime = 0.4;
  globalThis.performance.now = () => 1200;
  player.lastTickMs = 1000;
  player.tick();
  assert.equal(player.currentTime, 0.4);
  assert.equal(videos[0].currentTime, 0.4, 'a small stall leaves the element where it is');
  assert.equal(videos[0].playbackRate, 1);
  assert.equal(videos[0].paused, false);
  player.destroy();
});

test('review timeline previews a drag and seeks once on release', () => {
  const listeners = new Map();
  const listen = (node, name, callback) => {
    const list = listeners.get(node) || new Map();
    const items = list.get(name) || [];
    items.push(callback);
    list.set(name, items);
    listeners.set(node, list);
  };
  const fire = (node, name, event) => {
    for (const callback of listeners.get(node)?.get(name) || []) callback(event);
  };
  const el = () => ({
    value: '0',
    disabled: true,
    style: {},
    attrs: new Map(),
    classList: { toggle() {} },
    setAttribute(name, value) { this.attrs.set(name, String(value)); },
    getAttribute(name) { return this.attrs.get(name) ?? null; },
    addEventListener(name, callback) { listen(this, name, callback); },
    removeEventListener() {},
    querySelector() { return null; },
  });
  const scrub = el();
  const fill = el();
  const playhead = el();
  const time = { textContent: '' };
  const play = el();
  const nodes = new Map([
    ['[data-transport-scrub]', scrub],
    ['.progress-fill', fill],
    ['[data-transport-playhead]', playhead],
    ['[data-transport-time]', time],
    ['[data-transport="play"]', play],
  ]);
  const container = {
    querySelector: (selector) => nodes.get(selector) || null,
    addEventListener(name, callback) { listen(this, name, callback); },
    removeEventListener() {},
    contains: () => true,
  };
  globalThis.document = {
    hidden: false,
    activeElement: null,
    addEventListener(name, callback) { listen(document, name, callback); },
    removeEventListener() {},
  };
  const seeks = [];
  const player = {
    volume: 1,
    muted: false,
    captionsEnabled: true,
    playbackRate: 1,
    currentTime: 10,
    duration: 100,
    paused: true,
    setVolume() {},
    setMuted() {},
    setCaptionsEnabled() {},
    setPlaybackRate() {},
    seekTo(value) { seeks.push(value); this.currentTime = value; },
    pause() {},
    play() {},
    on() { return this; },
  };
  const detach = attachStitchLiveControls(container, player);
  assert.equal(scrub.tabIndex, 0);
  assert.equal(scrub.getAttribute('aria-valuemax'), '100');
  assert.equal(seeks.length, 0);

  scrub.focus = () => {};
  scrub.setPointerCapture = () => {};
  scrub.getBoundingClientRect = () => ({ left: 10, width: 100 });
  const pointer = { button: 0, pointerId: 2, clientX: 30, preventDefault() {} };
  fire(scrub, 'pointerdown', pointer);
  fire(scrub, 'pointermove', { ...pointer, clientX: 50 });
  assert.equal(scrub.getAttribute('aria-valuenow'), '40');
  assert.deepEqual(seeks, []);
  assert.equal(fill.style.width, '40%');
  assert.equal(playhead.style.left, '40%');
  assert.match(time.textContent, /^00:00:40:00 /);

  fire(scrub, 'pointerup', { ...pointer, clientX: 50 });
  assert.deepEqual(seeks, [40]);

  const key = (name, extra = {}) => {
    const event = { target: scrub, key: name, shiftKey: false, preventDefault() { event.prevented = true; }, ...extra };
    fire(scrub, 'keydown', event);
    return event;
  };
  assert.equal(key('ArrowRight').prevented, true);
  assert.deepEqual(seeks, [40, 45]);
  key('ArrowLeft', { shiftKey: true });
  assert.deepEqual(seeks, [40, 45, 15]);
  detach();
});
