import { pageFetch } from './page-scope.js';

const CHUNK_SAMPLES = 16_384;
const CHUNK_BYTES = CHUNK_SAMPLES * 2;
const MAX_VISIBLE_BYTES = 128 * 1024;
const MAX_CHUNK_CACHE = 24;
const MAX_MANIFEST_CACHE = 32;
const MAX_QUEUED_REQUESTS = 24;
const MAX_MANIFEST_BYTES = 16 * 1024;
const SELECTOR = '[data-stitch-waveform][data-video-id]';

function finitePositive(value) {
  const number = Number(value);
  return Number.isFinite(number) && number > 0 ? number : 0;
}

export function parseWaveformManifest(value) {
  if (!value || typeof value !== 'object') return null;
  const bucketMS = finitePositive(value.bucket_ms);
  const durationSeconds = finitePositive(value.duration_seconds);
  if (!bucketMS || !durationSeconds || typeof value.peaks_path !== 'string' || !value.peaks_path) return null;
  return { bucketMS, durationSeconds };
}

/** Map the currently visible part of a timeline clip to source-audio seconds. */
export function visibleSourceRange({ clipStartUS, clipEndUS, sourceInUS, clipLeft, clipWidth, visibleLeft, visibleRight }) {
  const start = Number(clipStartUS);
  const end = Number(clipEndUS);
  const source = Number(sourceInUS);
  const width = Number(clipWidth);
  if (![start, end, source, width, clipLeft, visibleLeft, visibleRight].every(Number.isFinite) || end <= start || width <= 0 || visibleRight <= visibleLeft) return null;
  const leftRatio = Math.max(0, Math.min(1, (visibleLeft - clipLeft) / width));
  const rightRatio = Math.max(leftRatio, Math.min(1, (visibleRight - clipLeft) / width));
  if (rightRatio <= leftRatio) return null;
  const durationUS = end - start;
  return {
    startSeconds: Math.max(0, source + durationUS * leftRatio) / 1_000_000,
    endSeconds: Math.max(0, source + durationUS * rightRatio) / 1_000_000,
    leftRatio,
    rightRatio,
  };
}

async function cancelBody(response) {
  try { await response.body?.cancel(); } catch (_) { /* Rejected bodies are already closed. */ }
}

async function readBounded(response, limit) {
  const rawLength = response.headers?.get?.('content-length');
  const declared = rawLength === null || rawLength === undefined ? Number.NaN : Number(rawLength);
  if (Number.isFinite(declared) && declared > limit) {
    await cancelBody(response);
    return null;
  }
  const reader = response.body?.getReader?.();
  if (!reader) {
    await cancelBody(response);
    return null;
  }
  const parts = [];
  let size = 0;
  try {
    for (;;) {
      const { done, value } = await reader.read();
      if (done) break;
      size += value.byteLength;
      if (size > limit) {
        await reader.cancel();
        return null;
      }
      parts.push(value);
    }
  } catch (error) {
    try { await reader.cancel(); } catch (_) { /* Already closed. */ }
    throw error;
  }
  const bytes = new Uint8Array(size);
  let offset = 0;
  for (const part of parts) { bytes.set(part, offset); offset += part.byteLength; }
  return bytes;
}

export async function readManifestResponse(response) {
  if (!response?.ok || response.status !== 200) { await cancelBody(response); return null; }
  const bytes = await readBounded(response, MAX_MANIFEST_BYTES);
  if (!bytes) return null;
  try {
    const parsed = parseWaveformManifest(JSON.parse(new TextDecoder().decode(bytes)));
    return parsed;
  } catch (_) { return null; }
}

/** Accept only an exact 206 response; an ignored Range (200) is cancelled unread. */
export async function readPeakRangeResponse(response, startByte, endByte) {
  if (!response || response.status !== 206) { await cancelBody(response); return null; }
  const match = /^bytes (\d+)-(\d+)\/(\d+)$/.exec(response.headers?.get?.('content-range') || '');
  const expectedLength = endByte - startByte + 1;
  const rawLength = response.headers?.get?.('content-length');
  const declared = rawLength === null || rawLength === undefined ? Number.NaN : Number(rawLength);
  const totalBytes = Number(match?.[3]);
  if (!match || Number(match[1]) !== startByte || Number(match[2]) !== endByte || !Number.isSafeInteger(totalBytes) || totalBytes <= endByte || expectedLength <= 0 || expectedLength > CHUNK_BYTES || (Number.isFinite(declared) && declared !== expectedLength)) {
    await cancelBody(response);
    return null;
  }
  const bytes = await readBounded(response, expectedLength);
  if (!bytes || bytes.byteLength !== expectedLength) return null;
  return { bytes, totalBytes };
}

function createLimiter(maxActive = 2) {
  let active = 0;
  const queue = [];
  const drain = () => {
    while (active < maxActive && queue.length) {
      const task = queue.shift();
      task.signal?.removeEventListener('abort', task.onAbort);
      if (task.signal?.aborted) { task.reject(new DOMException('Aborted', 'AbortError')); continue; }
      active++;
      Promise.resolve().then(task.run).then(task.resolve, task.reject).finally(() => { active--; drain(); });
    }
  };
  return (run, signal) => new Promise((resolve, reject) => {
    if (signal?.aborted) { reject(new DOMException('Aborted', 'AbortError')); return; }
    if (queue.length >= MAX_QUEUED_REQUESTS) { reject(new Error('Waveform request queue is full')); return; }
    const task = { run, signal, resolve, reject, onAbort: null };
    task.onAbort = () => {
      const index = queue.indexOf(task);
      if (index >= 0) { queue.splice(index, 1); reject(new DOMException('Aborted', 'AbortError')); }
    };
    signal?.addEventListener('abort', task.onAbort, { once: true });
    queue.push(task);
    drain();
  });
}

function remember(map, key, value, limit) {
  map.delete(key);
  map.set(key, value);
  while (map.size > limit) map.delete(map.keys().next().value);
}

function rememberFailure(set, key) {
  set.delete(key);
  set.add(key);
  while (set.size > MAX_MANIFEST_CACHE) set.delete(set.values().next().value);
}

function readClipGeometry(element) {
  const videoID = element.dataset.videoId?.trim();
  const startUS = Number(element.dataset.startUs);
  const endUS = Number(element.dataset.endUs);
  const sourceInUS = Number(element.dataset.sourceInUs);
  const rect = element.getBoundingClientRect();
  if (!videoID || !Number.isFinite(startUS) || !Number.isFinite(endUS) || endUS <= startUS || !Number.isFinite(sourceInUS) || rect.width <= 0 || rect.height <= 0) return null;
  return { videoID, startUS, endUS, sourceInUS, rect };
}

function clipSignature(element) {
  return [element.dataset.videoId, element.dataset.startUs, element.dataset.endUs, element.dataset.sourceInUs].join('|');
}

function setWaveformState(element, state) {
  if (!element?.dataset || element.dataset.waveformState === state) return;
  element.dataset.waveformState = state;
}

function canvasFor(element) {
  let canvas = element.querySelector('canvas.timeline-waveform');
  if (!canvas) {
    canvas = element.ownerDocument.createElement('canvas');
    canvas.className = 'timeline-waveform';
    canvas.setAttribute('aria-hidden', 'true');
    element.prepend(canvas);
  }
  Object.assign(canvas.style, { position: 'absolute', top: '0', pointerEvents: 'none', zIndex: '0', height: '100%' });
  return canvas;
}

function drawPeaks(canvas, element, peaks, leftPixels, visibleWidth) {
  const dpr = Math.max(1, Math.min(2, Number(globalThis.devicePixelRatio) || 1));
  const cssWidth = Math.max(1, visibleWidth);
  const width = Math.max(1, Math.min(2048, Math.ceil(cssWidth * dpr)));
  const height = Math.max(1, Math.min(96, Math.ceil(element.clientHeight * dpr)));
  canvas.width = width;
  canvas.height = height;
  canvas.style.left = `${leftPixels}px`;
  canvas.style.width = `${cssWidth}px`;
  const ctx = canvas.getContext?.('2d');
  if (!ctx) return;
  ctx.clearRect(0, 0, width, height);
  ctx.strokeStyle = globalThis.getComputedStyle(element).getPropertyValue('--sw-ink').trim() || 'rgba(255,255,255,.8)';
  ctx.globalAlpha = 0.58;
  ctx.lineWidth = 1;
  const middle = height / 2;
  ctx.beginPath();
  for (let x = 0; x < width; x++) {
    const ratioA = x / width;
    const ratioB = (x + 1) / width;
    const first = Math.max(0, Math.floor(ratioA * peaks.length));
    const last = Math.min(peaks.length - 1, Math.max(first, Math.ceil(ratioB * peaks.length) - 1));
    let peak = 0;
    for (let index = first; index <= last; index++) peak = Math.max(peak, Math.abs(peaks[index] || 0));
    const amplitude = Math.min(1, peak / 32767) * height * 0.42;
    ctx.moveTo(x + 0.5, middle - amplitude);
    ctx.lineTo(x + 0.5, middle + amplitude);
  }
  ctx.stroke();
  ctx.globalAlpha = 1;
}

/** Attach visible-range waveform rendering to Stitch sequence clips. */
export function initStitchWaveforms(root, options = {}) {
  if (!root?.querySelectorAll) return () => {};
  const fetchImpl = options.fetchImpl || pageFetch;
  const Mutation = options.MutationObserverImpl || globalThis.MutationObserver;
  const Resize = options.ResizeObserverImpl || globalThis.ResizeObserver;
  let timeline = null;
  const limitRequest = createLimiter(2);
  const manifests = new Map();
  const manifestFailures = new Set();
  const chunks = new Map();
  const records = new Map();
  let stopped = false;
  const visible = new Set();
  const pendingManifests = new Map();
  const lifetime = new AbortController();
  const Intersection = options.IntersectionObserverImpl || globalThis.IntersectionObserver;
  let intersectionObserver = null;

  const fetchManifest = async (videoID, signal) => {
    if (manifests.has(videoID)) return manifests.get(videoID);
    if (manifestFailures.has(videoID)) return null;
    const result = await limitRequest(async () => {
      const response = await fetchImpl(`/api/videos/${encodeURIComponent(videoID)}/waveform/waveform.json`, { headers: { Accept: 'application/json' }, signal });
      if (response.status === 404 || response.status === 410) { await cancelBody(response); return { manifest: null, definitive: true }; }
      if (response.status !== 200 || !response.ok) { await cancelBody(response); throw new Error(`Waveform manifest request failed (${response.status})`); }
      const manifest = await readManifestResponse(response);
      return { manifest, definitive: !manifest };
    }, signal);
    if (!result.manifest) {
      if (result.definitive) rememberFailure(manifestFailures, videoID);
      return null;
    }
    remember(manifests, videoID, result.manifest, MAX_MANIFEST_CACHE);
    return result.manifest;
  };
  const getManifest = videoID => {
    // All cuts from a source share its metadata. A clip leaving the viewport
    // cancels its sample request, while other clips can finish this lookup.
    if (!pendingManifests.has(videoID)) {
      pendingManifests.set(videoID, fetchManifest(videoID, lifetime.signal).finally(() => pendingManifests.delete(videoID)));
    }
    return pendingManifests.get(videoID);
  };
  const getChunk = async (videoID, startSample, endSample, signal) => {
    const key = `${videoID}:${startSample}:${endSample}`;
    if (chunks.has(key)) { const value = chunks.get(key); remember(chunks, key, value, MAX_CHUNK_CACHE); return value; }
    if (startSample > endSample) return null;
    const startByte = startSample * 2;
    const endByte = endSample * 2 + 1;
    const value = await limitRequest(async () => {
      const response = await fetchImpl(`/api/videos/${encodeURIComponent(videoID)}/waveform/peaks.i16`, { headers: { Accept: 'application/octet-stream', Range: `bytes=${startByte}-${endByte}` }, signal });
      if (response.status !== 206 && response.status !== 200 && response.status !== 404 && response.status !== 410 && response.status !== 416) {
        await cancelBody(response);
        throw new Error(`Waveform range request failed (${response.status})`);
      }
      const result = await readPeakRangeResponse(response, startByte, endByte);
      if (!result) return null;
      const samples = new Int16Array(result.bytes.byteLength / 2);
      const view = new DataView(result.bytes.buffer, result.bytes.byteOffset, result.bytes.byteLength);
      for (let i = 0; i < samples.length; i++) samples[i] = view.getInt16(i * 2, true);
      return { startSample, samples, totalBytes: result.totalBytes };
    }, signal);
    if (!value) return null;
    remember(chunks, key, value, MAX_CHUNK_CACHE);
    return value;
  };
  const visibleIntersection = (element, rootRect) => {
    const rect = element.getBoundingClientRect();
    const left = Math.max(rect.left, rootRect.left + (timeline.clientLeft || 0), 0);
    const right = Math.min(rect.right, rootRect.right - (timeline.clientLeft || 0), globalThis.innerWidth || Number.POSITIVE_INFINITY);
    const top = Math.max(rect.top, rootRect.top + (timeline.clientTop || 0), 0);
    const bottom = Math.min(rect.bottom, rootRect.bottom - (timeline.clientTop || 0), globalThis.innerHeight || Number.POSITIVE_INFINITY);
    if (right <= left || bottom <= top) return null;
    return { left, right, top, bottom, width: right - left, height: bottom - top };
  };
  const renderEntry = async (entry, record) => {
    if (!entry.intersectionRect.width) { record.controller?.abort(); record.controller = null; record.drawKey = ''; return; }
    const geometry = readClipGeometry(entry.target);
    if (!geometry || record.failedVideoID === geometry.videoID) return;
    const range = visibleSourceRange({
      clipStartUS: geometry.startUS,
      clipEndUS: geometry.endUS,
      sourceInUS: geometry.sourceInUS,
      clipLeft: geometry.rect.left,
      clipWidth: geometry.rect.width,
      visibleLeft: entry.intersectionRect.left,
      visibleRight: entry.intersectionRect.right,
    });
    if (!range) return;
    let manifest = manifests.get(geometry.videoID);
    const sourceKey = manifest
      ? `${geometry.videoID}:${Math.floor(range.startSeconds / (manifest.bucketMS / 1000))}:${Math.max(0, Math.ceil(range.endSeconds / (manifest.bucketMS / 1000)) - 1)}`
      : `${geometry.videoID}:${Math.round(range.startSeconds * 1000)}:${Math.round(range.endSeconds * 1000)}`;
    if (record.pendingKey === sourceKey) return;
    if (record.oversizeKey === sourceKey) return;
    if (record.drawKey === sourceKey && manifest && record.samples) {
      const bucketSec = manifest.bucketMS / 1000;
      const firstSample = Math.max(0, Math.floor(range.startSeconds / bucketSec));
      const lastSample = Math.max(firstSample, Math.ceil(range.endSeconds / bucketSec) - 1);
      if (record.samples && firstSample >= record.samplesStart && lastSample < record.samplesStart + record.samples.length) {
        const visiblePeaks = record.samples.slice(firstSample - record.samplesStart, lastSample - record.samplesStart + 1);
        const hostRect = entry.target.getBoundingClientRect();
        drawPeaks(record.canvas, entry.target, visiblePeaks, entry.intersectionRect.left - hostRect.left, entry.intersectionRect.width);
        setWaveformState(entry.target, 'ready');
      }
      return;
    }
    record.controller?.abort();
    const controller = new AbortController();
    record.controller = controller;
    record.pendingKey = sourceKey;
    try {
      manifest = manifest || await getManifest(geometry.videoID);
      if (!manifest || controller.signal.aborted || !entry.target.isConnected) {
        if (!manifest && !controller.signal.aborted) {
          record.failedVideoID = geometry.videoID;
          setWaveformState(entry.target, 'unavailable');
        }
        return;
      }
      const bucketSec = manifest.bucketMS / 1000;
      const sampleCount = Math.ceil(manifest.durationSeconds / bucketSec);
      const firstSample = Math.max(0, Math.floor(range.startSeconds / bucketSec));
      const lastSample = Math.min(sampleCount - 1, Math.max(firstSample, Math.ceil(range.endSeconds / bucketSec) - 1));
      if (lastSample < firstSample) return;
      const effectiveKey = `${geometry.videoID}:${firstSample}:${lastSample}`;
      record.pendingKey = effectiveKey;
      if ((lastSample - firstSample + 1) * 2 > MAX_VISIBLE_BYTES) {
        record.oversizeKey = effectiveKey;
        setWaveformState(entry.target, 'unavailable');
        return;
      }
      if (record.samples && firstSample >= record.samplesStart && lastSample < record.samplesStart + record.samples.length) {
        const visiblePeaks = record.samples.slice(firstSample - record.samplesStart, lastSample - record.samplesStart + 1);
        const hostRect = entry.target.getBoundingClientRect();
        drawPeaks(record.canvas, entry.target, visiblePeaks, entry.intersectionRect.left - hostRect.left, entry.intersectionRect.width);
        setWaveformState(entry.target, 'ready');
        return;
      }
      if (entry.target.dataset?.waveformState === 'unavailable') setWaveformState(entry.target, 'loading');
      const chunkCount = Math.ceil((lastSample - firstSample + 1) / CHUNK_SAMPLES);
      const loaded = [];
      for (let index = 0; index < chunkCount; index++) {
        const chunkStart = firstSample + index * CHUNK_SAMPLES;
        const chunkEnd = Math.min(lastSample, chunkStart + CHUNK_SAMPLES - 1);
        const chunk = await getChunk(geometry.videoID, chunkStart, chunkEnd, controller.signal);
        if (!chunk) {
          record.failedVideoID = geometry.videoID;
          setWaveformState(entry.target, 'unavailable');
          return;
        }
        loaded.push(chunk);
      }
      if (controller.signal.aborted || !entry.target.isConnected) return;
      const peaks = new Int16Array(lastSample - firstSample + 1);
      for (let i = firstSample; i <= lastSample; i++) {
        const chunk = loaded.find(candidate => i >= candidate.startSample && i < candidate.startSample + candidate.samples.length);
        if (!chunk) {
          record.failedVideoID = geometry.videoID;
          setWaveformState(entry.target, 'unavailable');
          return;
        }
        peaks[i - firstSample] = chunk.samples[i - chunk.startSample];
      }
      record.samples = peaks;
      record.samplesStart = firstSample;
      record.drawKey = effectiveKey;
      const hostRect = entry.target.getBoundingClientRect();
      const canvas = record.canvas;
      drawPeaks(canvas, entry.target, peaks, entry.intersectionRect.left - hostRect.left, entry.intersectionRect.width);
      setWaveformState(entry.target, 'ready');
    } catch (error) {
      if (error?.name !== 'AbortError' && !controller.signal.aborted) record.drawKey = '';
    } finally {
      if (record.controller === controller) {
        record.controller = null;
        record.pendingKey = '';
      }
    }
  };
  const refreshVisible = () => {
    if (stopped) return;
    const nextTimeline = root.matches?.('[data-timeline]') ? root : root.querySelector('[data-timeline]');
    if (nextTimeline !== timeline) {
      timeline?.removeEventListener('scroll', scheduleRefresh);
      if (timeline) resizeObserver?.unobserve(timeline);
      intersectionObserver?.disconnect();
      visible.clear();
      timeline = nextTimeline;
      if (timeline) {
        if (Intersection) {
          intersectionObserver = new Intersection(entries => {
            for (const entry of entries) {
              if (!records.has(entry.target)) continue;
              if (entry.isIntersecting) visible.add(entry.target);
              else { visible.delete(entry.target); hide(records.get(entry.target)); }
            }
            scheduleRefresh();
          }, { root: timeline });
          for (const element of records.keys()) intersectionObserver.observe(element);
        }
        timeline.addEventListener('scroll', scheduleRefresh, { passive: true });
        resizeObserver?.observe(timeline);
      }
    }
    if (!timeline) return;
    const rootRect = timeline.getBoundingClientRect();
    for (const element of intersectionObserver ? visible : records.keys()) {
      const record = records.get(element);
      const intersectionRect = visibleIntersection(element, rootRect);
      if (intersectionRect) renderEntry({ target: element, intersectionRect }, record);
      else hide(record);
    }
  };
  const hide = record => {
    record.controller?.abort();
    record.controller = null;
    record.pendingKey = '';
    record.drawKey = '';
    // Clearing an untouched canvas creates a 2D backing store. Release only
    // canvases that have actually drawn source samples.
    if (record.samples) {
      record.samples = null;
      record.canvas.width = 0;
    }
  };
  const windowTarget = root.ownerDocument?.defaultView || globalThis.window;
  let scheduledFrame = 0;
  let scheduledTimeout = 0;
  const scheduleRefresh = () => {
    if (stopped || scheduledFrame || scheduledTimeout) return;
    const requestFrame = windowTarget?.requestAnimationFrame || globalThis.requestAnimationFrame;
    if (requestFrame) scheduledFrame = requestFrame.call(windowTarget, () => { scheduledFrame = 0; refreshVisible(); });
    else scheduledTimeout = setTimeout(() => { scheduledTimeout = 0; refreshVisible(); }, 24);
  };
  const resizeObserver = Resize ? new Resize(scheduleRefresh) : null;
  const observe = element => {
    if (!element.matches?.(SELECTOR)) return;
    const existing = records.get(element);
    const signature = clipSignature(element);
    if (existing?.signature === signature) return;
    if (existing) {
      existing.controller?.abort();
      existing.failedVideoID = '';
      existing.drawKey = '';
    }
    const record = { canvas: canvasFor(element), controller: null, failedVideoID: '', signature, drawKey: '' };
    records.set(element, record);
    if (!existing) intersectionObserver?.observe(element);
    setWaveformState(element, 'loading');
    resizeObserver?.observe(element);
  };
  const sweep = () => {
    for (const [element, record] of records) {
      if (!element.isConnected || !root.contains(element)) {
        resizeObserver?.unobserve(element);
        intersectionObserver?.unobserve(element);
        visible.delete(element);
        record.controller?.abort();
        records.delete(element);
      }
    }
    root.querySelectorAll(SELECTOR).forEach(observe);
  };
  sweep();
  const mutationObserver = Mutation ? new Mutation(records => {
    if (records.length && !records.some(record => record.type === 'attributes' ||
      [...record.addedNodes, ...record.removedNodes].some(node => node.matches?.(SELECTOR) || node.querySelector?.(SELECTOR)))) return;
    sweep();
    scheduleRefresh();
  }) : null;
  mutationObserver?.observe(root, { childList: true, subtree: true, attributes: true, attributeFilter: ['data-video-id', 'data-start-us', 'data-end-us', 'data-source-in-us'] });
  windowTarget?.addEventListener?.('scroll', scheduleRefresh, { passive: true });
  windowTarget?.addEventListener?.('resize', scheduleRefresh, { passive: true });
  refreshVisible();
  return () => {
    if (stopped) return;
    stopped = true;
    if (scheduledFrame) (windowTarget?.cancelAnimationFrame || globalThis.cancelAnimationFrame)?.call(windowTarget, scheduledFrame);
    if (scheduledTimeout) clearTimeout(scheduledTimeout);
    lifetime.abort();
    intersectionObserver?.disconnect();
    mutationObserver?.disconnect();
    resizeObserver?.disconnect();
    timeline?.removeEventListener('scroll', scheduleRefresh);
    windowTarget?.removeEventListener?.('scroll', scheduleRefresh);
    windowTarget?.removeEventListener?.('resize', scheduleRefresh);
    for (const record of records.values()) record.controller?.abort();
    records.clear();
    chunks.clear();
    manifests.clear();
    manifestFailures.clear();
  };
}
