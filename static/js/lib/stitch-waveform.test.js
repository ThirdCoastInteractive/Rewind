import test from 'node:test';
import assert from 'node:assert/strict';

const windowListeners = new Map();
globalThis.window = {
  addEventListener(type, callback) { const callbacks = windowListeners.get(type) || new Set(); callbacks.add(callback); windowListeners.set(type, callbacks); },
  removeEventListener(type, callback) { windowListeners.get(type)?.delete(callback); },
  dispatchEvent(event) { for (const callback of windowListeners.get(event.type) || []) callback(event); },
};
globalThis.innerWidth = 1000;
globalThis.innerHeight = 800;
globalThis.MutationObserver ||= class MutationObserverStub {};
globalThis.ResizeObserver ||= class ResizeObserverStub {};
globalThis.getComputedStyle ||= () => ({ getPropertyValue: () => 'white' });
const { initStitchWaveforms, parseWaveformManifest, readPeakRangeResponse, visibleSourceRange } = await import('./stitch-waveform.js');

function responseWithBytes(bytes, status, headers = {}) {
  return new Response(bytes, { status, headers });
}

function makeHarness(fetchImpl, clipCount = 1, clipEndUS = '4000000', intersection) {
  const draw = { lines: 0 };
  const context = {
    clearRect() {}, beginPath() {}, stroke() {}, moveTo() { draw.lines++; }, lineTo() { draw.lines++; },
  };
  const clipCanvases = [];
  const clips = Array.from({ length: clipCount }, (_, index) => {
    const canvas = { style: {}, width: 0, height: 0, getContext: () => context, setAttribute() {} };
    clipCanvases.push(canvas);
    return {
    dataset: { videoId: `video-${index + 1}`, startUs: '0', endUs: clipEndUS, sourceInUs: '10000000' },
    isConnected: true,
    clientHeight: 40,
    ownerDocument: { defaultView: window, createElement: () => canvas },
    style: {},
    matches: selector => selector.includes('data-stitch-waveform') && selector.includes('data-video-id'),
    querySelector: () => canvas,
    getBoundingClientRect: () => ({ left: clipLeft, right: clipLeft + 200, top: 20, bottom: 60, width: 200, height: 40 }),
    prepend() {},
  };
  });
  const clip = clips[0];
  let clipLeft = 100;
  let timelineLeft = 150;
  const timeline = {
    clientLeft: 0,
    clientTop: 0,
    getBoundingClientRect: () => ({ left: timelineLeft, right: timelineLeft + 50, top: 0, bottom: 100, width: 50, height: 100 }),
    addEventListener() {},
    removeEventListener() {},
  };
  const root = {
    ownerDocument: { defaultView: window },
    matches: () => false,
    querySelector: () => timeline,
    querySelectorAll: () => clips,
    contains: element => clips.includes(element),
  };
  class MutationObserverStub {
    constructor(callback) { this.callback = callback; MutationObserverStub.instance = this; }
    observe() {}
    disconnect() { this.disconnected = true; }
  }
  class ResizeObserverStub {
    constructor(callback) { this.callback = callback; }
    observe() {}
    unobserve() {}
    disconnect() { this.disconnected = true; }
  }
  const cleanup = initStitchWaveforms(root, { fetchImpl, MutationObserverImpl: MutationObserverStub, ResizeObserverImpl: ResizeObserverStub, IntersectionObserverImpl: intersection });
  return { cleanup, clip, clips, canvas: clipCanvases[0], draw, root, timeline, mutation: MutationObserverStub.instance, moveTimeline(left) { timelineLeft = left; clipLeft = left - 50; } };
}

async function settle() { await new Promise(resolve => setTimeout(resolve, 20)); }

test('511 cuts check geometry only for visible clips and share one source manifest', async () => {
  let intersect;
  class Intersection {
    constructor(callback) { intersect = callback; }
    observe() {}
    unobserve() {}
    disconnect() {}
  }
  let manifests = 0;
  const harness = makeHarness(async url => {
    if (url.endsWith('waveform.json')) {
      manifests++;
      return responseWithBytes(JSON.stringify({ bucket_ms: 100, duration_seconds: 20, peaks_path: 'peaks.i16' }), 200);
    }
    return responseWithBytes(new Uint8Array(20), 206, { 'content-range': 'bytes 220-239/400' });
  }, 511, '4000000', Intersection);
  try {
    for (const clip of harness.clips) clip.dataset.videoId = 'shared-source';
    for (const clip of harness.clips.slice(3)) {
      clip.getBoundingClientRect = () => assert.fail('read geometry outside viewport');
      clip.querySelector().getContext = () => assert.fail('allocated an offscreen canvas');
    }
    intersect(harness.clips.map((target, i) => ({ target, isIntersecting: i < 3 })));
    await new Promise(resolve => setTimeout(resolve, 65));
    assert.equal(manifests, 1);
    assert.ok(harness.draw.lines > 0);
  } finally { harness.cleanup(); }
});

test('waveform manifest and visible source range require usable metadata and preserve source-in offset', () => {
  assert.deepEqual(parseWaveformManifest({ bucket_ms: 100, duration_seconds: 20, peaks_path: 'peaks.i16' }), { bucketMS: 100, durationSeconds: 20 });
  assert.equal(parseWaveformManifest({ bucket_ms: 0, duration_seconds: 20, peaks_path: 'peaks.i16' }), null);
  assert.deepEqual(visibleSourceRange({ clipStartUS: 0, clipEndUS: 4_000_000, sourceInUS: 10_000_000, clipLeft: 100, clipWidth: 200, visibleLeft: 150, visibleRight: 200 }), {
    startSeconds: 11, endSeconds: 12, leftRatio: 0.25, rightRatio: 0.5,
  });
});

test('visible clip fetches only the intersecting source samples with an exact Range 206', async () => {
  const calls = [];
  const harness = makeHarness(async (url, options = {}) => {
    calls.push({ url, headers: options.headers });
    if (url.endsWith('waveform.json')) return responseWithBytes(JSON.stringify({ bucket_ms: 100, duration_seconds: 20, peaks_path: 'peaks.i16' }), 200, { 'content-type': 'application/json' });
    const range = options.headers.Range;
    assert.equal(range, 'bytes=220-239');
    const bytes = new Uint8Array(10 * 2);
    const view = new DataView(bytes.buffer);
    for (let i = 0; i < 10; i++) view.setInt16(i * 2, (i + 1) * 1000, true);
    return responseWithBytes(bytes, 206, { 'content-range': 'bytes 220-239/400', 'content-type': 'application/octet-stream' });
  });
  await settle();
  assert.equal(calls.length, 2);
  assert.match(calls[0].url, /video-1\/waveform\/waveform\.json$/);
  assert.match(calls[1].url, /video-1\/waveform\/peaks\.i16$/);
  assert.ok(harness.draw.lines > 0, 'visible peaks should be rendered into the clip canvas');
  assert.equal(harness.canvas.style.left, '50px');
  assert.equal(harness.canvas.style.width, '50px');
  harness.cleanup();
});

test('scroll redraws an unchanged sample window from cache without another range request', async () => {
  let rangeRequests = 0;
  const harness = makeHarness(async (url, options = {}) => {
    if (url.endsWith('waveform.json')) return responseWithBytes(JSON.stringify({ bucket_ms: 100, duration_seconds: 20, peaks_path: 'peaks.i16' }), 200);
    rangeRequests++;
    assert.equal(options.headers.Range, 'bytes=220-239');
    return responseWithBytes(new Uint8Array(20), 206, { 'content-range': 'bytes 220-239/400' });
  });
  await settle();
  assert.equal(rangeRequests, 1);
  const before = harness.draw.lines;
  harness.moveTimeline(152);
  window.dispatchEvent(new Event('scroll'));
  await new Promise(resolve => setTimeout(resolve, 60));
  assert.equal(rangeRequests, 1);
  assert.ok(harness.draw.lines > before, 'canvas should be redrawn for the updated visible geometry');
  harness.cleanup();
});

test('a server that ignores Range is cancelled unread and is not retried on scroll', async () => {
  let cancelled = 0;
  let peakRequests = 0;
  const harness = makeHarness(async url => {
    if (url.endsWith('waveform.json')) return responseWithBytes(JSON.stringify({ bucket_ms: 100, duration_seconds: 20, peaks_path: 'peaks.i16' }), 200);
    peakRequests++;
    const body = new ReadableStream({ cancel() { cancelled++; } });
    return new Response(body, { status: 200 });
  });
  await settle();
  assert.equal(peakRequests, 1);
  assert.equal(cancelled, 1);
  window.dispatchEvent?.(new Event('scroll'));
  await settle();
  assert.equal(peakRequests, 1);
  harness.cleanup();
});

test('a missing manifest is silent and cached for this page lifetime', async () => {
  let requests = 0;
  const harness = makeHarness(async () => { requests++; return responseWithBytes('missing', 404); });
  await settle();
  window.dispatchEvent?.(new Event('scroll'));
  await settle();
  assert.equal(requests, 1);
  assert.equal(harness.draw.lines, 0);
  harness.cleanup();
});

test('malformed range metadata is rejected before indexing sample bytes', async () => {
  const bytes = new Uint8Array(4);
  assert.equal(await readPeakRangeResponse(responseWithBytes(bytes, 206, { 'content-range': 'bytes 1-4/8' }), 0, 3), null);
  const valid = await readPeakRangeResponse(responseWithBytes(bytes, 206, { 'content-range': 'bytes 0-3/8' }), 0, 3);
  assert.equal(valid.bytes.byteLength, 4);
});

test('cleanup disconnects observers and aborts work for removed clips', async () => {
  let rangeSignal;
  const harness = makeHarness(async (url, options = {}) => {
    if (url.endsWith('waveform.json')) return responseWithBytes(JSON.stringify({ bucket_ms: 100, duration_seconds: 20, peaks_path: 'peaks.i16' }), 200);
    rangeSignal = options.signal;
    return new Promise((_, reject) => options.signal.addEventListener('abort', () => reject(new DOMException('Aborted', 'AbortError')), { once: true }));
  });
  await settle();
  assert.equal(rangeSignal?.aborted, false);
  harness.root.contains = () => false;
  harness.root.querySelectorAll = () => [];
  harness.mutation.callback([]);
  assert.equal(rangeSignal.aborted, true);
  harness.cleanup();
  assert.equal(harness.mutation.disconnected, true);
});

test('visible-range requests stay within the total byte budget when zoomed far out', async () => {
  const calls = [];
  const harness = makeHarness(async url => {
    calls.push(url);
    return responseWithBytes(JSON.stringify({ bucket_ms: 100, duration_seconds: 2_000_000, peaks_path: 'peaks.i16' }), 200);
  }, 1, '1000000000000');
  await settle();
  assert.equal(calls.length, 1, 'oversized visible windows should not request a peak body');
  harness.cleanup();
});

test('fetch and body reads share a two-request concurrency limit', async () => {
  let active = 0;
  let maximum = 0;
  const slowResponse = (bytes, status, headers) => new Response(new ReadableStream({
    async pull(controller) {
      await new Promise(resolve => setTimeout(resolve, 15));
      controller.enqueue(bytes);
      controller.close();
      active--;
    },
    cancel() { active--; },
  }), { status, headers });
  const harness = makeHarness(async (url, options = {}) => {
    active++;
    maximum = Math.max(maximum, active);
    if (url.endsWith('waveform.json')) {
      return slowResponse(new TextEncoder().encode(JSON.stringify({ bucket_ms: 100, duration_seconds: 20, peaks_path: 'peaks.i16' })), 200, { 'content-type': 'application/json' });
    }
    assert.ok(options.headers.Range);
    return slowResponse(new Uint8Array(20), 206, { 'content-range': 'bytes 220-239/400', 'content-type': 'application/octet-stream' });
  }, 3);
  await new Promise(resolve => setTimeout(resolve, 250));
  assert.equal(maximum, 2);
  harness.cleanup();
});
