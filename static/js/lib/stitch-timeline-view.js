import { paintBeats } from './stitch-beats.js';
import {
  chooseZoomAnchor,
  fitSelectionView,
  rulerModel,
  selectionRangeUS,
  zoomAnchorScroll,
} from './stitch-timeline.js';

const MIN_SLIVER_REM = 0.875;
const CLIP_SELECTOR = '[data-timeline-segment],[data-timeline-caption],[data-timeline-overlay]';

export function kindLabel(type = '') {
  switch (String(type || '').trim().toLowerCase()) {
    case 'gap': return 'Gap';
    case 'title': return 'Title';
    case 'video': return 'Video';
    case 'clip': return 'Clip';
    case 'image': return 'Image';
    case 'stitch': return 'Stitch';
    default: {
      const trimmed = String(type || '').trim();
      if (!trimmed) return 'Clip';
      return trimmed.charAt(0).toUpperCase() + trimmed.slice(1);
    }
  }
}

export function sourceHint(id = '') {
  let hint = String(id || '').trim();
  if (!hint) return '';
  const dash = hint.indexOf('-');
  if (dash > 0) hint = hint.slice(0, dash);
  return hint.length > 8 ? hint.slice(0, 8) : hint;
}

/** Prefer segment text or a legacy title. Otherwise a short type plus a source id hint. */
export function clipLabel({ text = '', legacyText = '', legacyTitle = '', type = '', videoID = '', clipID = '' } = {}) {
  const primary = String(text || legacyText || legacyTitle || '').trim();
  if (primary) return primary;
  const kind = kindLabel(type);
  const hint = sourceHint(clipID || videoID);
  return hint ? `${kind} · ${hint}` : kind;
}

export function thumbnailState({ videoID = '', loaded = false, failed = false } = {}) {
  if (!String(videoID || '').trim() || failed) return 'unavailable';
  return loaded ? 'ready' : 'loading';
}

export function waveformAvailability({ videoID = '', ready = false, failed = false } = {}) {
  if (!String(videoID || '').trim() || failed) return 'unavailable';
  return ready ? 'ready' : 'loading';
}

export function mediaStatusText(kind, state, hasVideo) {
  if (kind === 'thumbnail') {
    if (!hasVideo) return 'No video';
    if (state === 'unavailable') return 'Thumbnail unavailable';
    if (state === 'ready') return '';
    return 'Loading thumbnail';
  }
  if (!hasVideo) return 'No audio';
  if (state === 'unavailable') return 'Waveform unavailable';
  if (state === 'ready') return '';
  return 'Loading waveform';
}

/** A short clip can grow a hit target. The flag does not change its percent box. */
export function compactPlacement({ clipLeftPx = 0, clipWidthPx = 0, laneWidthPx = 0, minPx = 14 } = {}) {
  if (!(clipWidthPx > 0) || !(laneWidthPx > 0) || clipWidthPx >= minPx) return { compact: false, growLeft: false };
  const roomRight = laneWidthPx - (clipLeftPx + clipWidthPx);
  return { compact: true, growLeft: roomRight < minPx - clipWidthPx };
}

export function sliverHitBox({ clipLeftPx = 0, clipWidthPx = 0, laneWidthPx = 0, minPx = 14 } = {}) {
  const place = compactPlacement({ clipLeftPx, clipWidthPx, laneWidthPx, minPx });
  if (!place.compact) return { left: clipLeftPx, right: clipLeftPx + clipWidthPx, compact: false };
  if (place.growLeft) {
    const right = Math.min(laneWidthPx, clipLeftPx + clipWidthPx);
    return { left: Math.max(0, right - minPx), right, compact: true };
  }
  const left = Math.max(0, clipLeftPx);
  return { left, right: Math.min(laneWidthPx, left + minPx), compact: true };
}

export function placeClip({ startUS = 0, spanUS = 0, durationUS = 1, laneWidthPx = 0, minPx = 14 } = {}) {
  const duration = Math.max(1, Number(durationUS) || 1);
  const start = Math.max(0, Number(startUS) || 0);
  const span = Math.max(0, Number(spanUS) || 0);
  const leftPercent = start / duration * 100;
  const widthPercent = span / duration * 100;
  const leftPx = start / duration * laneWidthPx;
  const widthPx = span / duration * laneWidthPx;
  return {
    leftPercent,
    widthPercent,
    leftPx,
    widthPx,
    ...compactPlacement({ clipLeftPx: leftPx, clipWidthPx: widthPx, laneWidthPx, minPx }),
    hit: sliverHitBox({ clipLeftPx: leftPx, clipWidthPx: widthPx, laneWidthPx, minPx }),
  };
}

/** Toggle the sliver hit target without rewriting the clip's percent position. */
export function syncClipSliver(clip, { laneLeft = 0, laneWidth = 0, minPx = 14 } = {}) {
  // Server-rendered clip boxes use lane percentages. Reading those avoids a
  // synchronous layout between consecutive sliver class changes.
  const rect = clip.style?.left?.endsWith('%') && clip.style.width.endsWith('%')
    ? { left: laneLeft + Number.parseFloat(clip.style.left) * laneWidth / 100, width: Number.parseFloat(clip.style.width) * laneWidth / 100 }
    : clip.getBoundingClientRect?.() || { left: 0, width: 0 };
  const place = compactPlacement({
    clipLeftPx: rect.left - laneLeft,
    clipWidthPx: rect.width,
    laneWidthPx: laneWidth,
    minPx,
  });
  clip.classList?.toggle('is-time-sliver', place.compact);
  clip.classList?.toggle('is-time-sliver-end', Boolean(place.compact && place.growLeft));
  return place;
}

export function paintRuler(content, ticks) {
  if (!content?.ownerDocument) return false;
  const signature = ticks.map((tick) => `${tick.timeUS}@${tick.leftPercent}:${tick.label}`).join('|');
  if (content.dataset?.tickSignature === signature) return false;
  if (content.dataset) content.dataset.tickSignature = signature;
  const nodes = ticks.map((tick) => {
    const span = content.ownerDocument.createElement('span');
    span.setAttribute('data-ruler-tick', '');
    span.setAttribute('data-time-us', String(tick.timeUS));
    const left = Number.isInteger(tick.leftPercent) ? String(tick.leftPercent) : Number(tick.leftPercent).toFixed(4);
    span.style.left = `${left}%`;
    span.textContent = tick.label;
    return span;
  });
  content.replaceChildren?.(...nodes);
  return true;
}

function clampScale(value) {
  return Math.max(0.001, Math.min(2000, Number(value) || 0.001));
}

/**
 * Keep the timeline readable: names, media fallbacks, visible-range ticks,
 * pointer or playhead zoom anchors, and stable clip hit targets.
 * Waveform samples stay in stitch-waveform.js. This view does not fetch per pixel.
 */
export function initStitchTimelineView(workspace) {
  if (!workspace?.querySelector || !workspace.addEventListener) return () => {};
  let lastScale = 1;
  let pendingAnchor = null;
  let lastPointer = null;
  let suppressAnchor = false;
  let frame = 0;
  let resizeObserver = null;
  const boundImages = new WeakSet();
  const view = workspace.ownerDocument?.defaultView || globalThis;
  const timelineEl = () => workspace.querySelector('[data-timeline]');
  const durationUS = () => Math.max(0, Number(timelineEl()?.dataset.durationUs || workspace.querySelector('[data-live-preview]')?.dataset.durationUs || 0));
  const fps = () => Math.max(1, Number(timelineEl()?.dataset.fps || workspace.querySelector('[data-live-preview]')?.dataset.fps || 30));
  const gutterPx = () => {
    const timeline = timelineEl();
    if (!timeline || typeof view.getComputedStyle !== 'function') return 0;
    const raw = view.getComputedStyle(timeline).getPropertyValue('--timeline-gutter').trim();
    const value = Number.parseFloat(raw) || 0;
    return raw.endsWith('rem') ? value * (Number.parseFloat(view.getComputedStyle(view.document.documentElement).fontSize) || 16) : value;
  };
  const readScale = () => {
    const value = Number(workspace.querySelector('[data-zoom]')?.value);
    return Number.isFinite(value) && value > 0 ? clampScale(value) : lastScale;
  };
  const readPlayhead = (scale) => {
    const timeline = timelineEl();
    const playhead = workspace.querySelector('[data-playhead]');
    const gutter = gutterPx();
    let docX = Number.parseFloat(playhead?.style?.left || '');
    if (!Number.isFinite(docX) && playhead && typeof view.getComputedStyle === 'function') docX = Number.parseFloat(view.getComputedStyle(playhead).left);
    if (!Number.isFinite(docX)) docX = gutter;
    const viewportX = docX - (timeline?.scrollLeft || 0);
    const seconds = (timeline?.scrollLeft || 0) + viewportX - gutter;
    const timeUS = Math.max(0, Math.min(durationUS(), seconds / Math.max(0.001, scale) * 1_000_000));
    return { viewportX, timeUS };
  };
  const rememberPointer = (event) => {
    const timeline = event.target?.closest?.('[data-timeline]');
    if (timeline) lastPointer = { timeline, x: event.clientX, y: event.clientY };
  };
  const captureAnchor = (scale) => {
    const timeline = timelineEl();
    const playhead = readPlayhead(scale);
    // Moving from the timeline to a toolbar button leaves the last timeline
    // coordinate intact. A replaced timeline starts with its own playhead.
    if (!timeline || workspace.querySelector('[data-playhead]') || lastPointer?.timeline !== timeline) return playhead;
    const rect = timeline.getBoundingClientRect();
    return chooseZoomAnchor({
      pointerX: lastPointer.x, pointerY: lastPointer.y,
      timelineLeft: rect.left, timelineTop: rect.top, timelineRight: rect.right, timelineBottom: rect.bottom,
      scrollLeft: timeline.scrollLeft, gutterPx: gutterPx(), scale, durationUS: durationUS(),
      playheadViewportX: playhead.viewportX, playheadUS: playhead.timeUS,
    });
  };
  const retarget = (anchor, oldScale, newScale) => {
    const timeline = timelineEl();
    if (!timeline || !anchor || !(newScale > 0) || oldScale === newScale) return;
    const gutter = gutterPx();
    const width = timeline.clientWidth || 1;
    const viewportX = anchor.viewportX >= gutter && anchor.viewportX <= width
      ? anchor.viewportX : gutter + (width - gutter) / 2;
    const maxScroll = Math.max(0, gutter + durationUS() / 1e6 * newScale - width);
    timeline.scrollLeft = Math.max(0, Math.min(maxScroll, gutter + anchor.timeUS / 1e6 * newScale - viewportX));
  };
  const selectedItems = () => [...workspace.querySelectorAll(`:is(${CLIP_SELECTOR}):is(.is-selected,[aria-pressed="true"])`)]
    .map((node) => ({ startUS: Number(node.dataset.startUs), endUS: Number(node.dataset.endUs) }));
  const syncFitButton = () => {
    const button = workspace.querySelector('[data-action="fit-selection"]');
    if (!button) return;
    const has = Boolean(selectionRangeUS(selectedItems()));
    button.disabled = !has;
    button.title = has ? 'Fit selected clips' : 'Select a clip, caption, or overlay to fit';
  };
  const ensureStatus = (clip, kind) => {
    let node = clip.querySelector?.(`[data-media-status="${kind}"]`);
    if (node) return node;
    node = clip.ownerDocument.createElement('span');
    node.className = 'timeline-media-status';
    node.dataset.mediaStatus = kind;
    clip.append(node);
    return node;
  };
  const syncThumbnail = (clip) => {
    const image = clip.querySelector?.('[data-timeline-thumbnail]');
    const hasVideo = Boolean(clip.dataset?.videoId);
    const state = thumbnailState({
      videoID: hasVideo ? clip.dataset.videoId : '',
      loaded: Boolean(image?.getAttribute?.('src') && image.complete && image.naturalWidth > 0),
      failed: !hasVideo || !image || image.dataset?.thumbFailed === 'true' || image.hidden,
    });
    clip.dataset.thumbnailState = state;
    if (state === 'loading') clip.setAttribute?.('aria-busy', 'true');
    else clip.removeAttribute?.('aria-busy');
    const status = ensureStatus(clip, 'thumbnail');
    const text = mediaStatusText('thumbnail', state, hasVideo);
    if (status.textContent !== text) status.textContent = text;
    status.classList?.toggle('is-unavailable', state === 'unavailable');
    if (image && !boundImages.has(image)) {
      boundImages.add(image);
      image.addEventListener('load', () => { delete image.dataset.thumbFailed; syncThumbnail(clip); });
      image.addEventListener('error', () => { image.dataset.thumbFailed = 'true'; syncThumbnail(clip); });
    }
  };
  const syncWaveformLabel = (clip) => {
    const hasVideo = Boolean(clip.dataset?.videoId);
    const state = waveformAvailability({
      videoID: hasVideo ? clip.dataset.videoId : '',
      ready: clip.dataset?.waveformState === 'ready',
      failed: !hasVideo || clip.dataset?.waveformState === 'unavailable',
    });
    if (!hasVideo && clip.dataset.waveformState !== 'unavailable') clip.dataset.waveformState = 'unavailable';
    const status = ensureStatus(clip, 'waveform');
    const text = mediaStatusText('waveform', state, hasVideo);
    if (status.textContent !== text) status.textContent = text;
    status.classList?.toggle('is-unavailable', state === 'unavailable');
  };
  const ensureLabels = (timeline) => {
    for (const clip of timeline.querySelectorAll('[data-timeline-segment]')) {
      const label = clip.querySelector('.timeline-clip-label');
      if (!label || label.textContent.trim()) continue;
      const text = clipLabel({
        type: clip.dataset.segmentType || '',
        videoID: clip.dataset.videoId || '',
        clipID: clip.dataset.clipId || '',
      });
      label.textContent = text;
    }
  };
  const refreshRuler = () => {
    const timeline = timelineEl();
    if (!timeline?.clientWidth) return;
    const content = timeline.querySelector('.timeline-ruler-content');
    const scale = readScale();
    const options = {
      durationUS: durationUS(),
      scrollLeft: timeline.scrollLeft,
      viewportWidth: timeline.clientWidth,
      gutterPx: gutterPx(),
      scale,
      fps: fps(),
    };
    if (content) {
      paintRuler(content, rulerModel(options).ticks);
      paintBeats(content, timeline, options);
    }
  };
  const refresh = () => {
    const timeline = timelineEl();
    syncFitButton();
    if (!timeline?.clientWidth) return;
    refreshRuler();
    ensureLabels(timeline);
    const minPx = MIN_SLIVER_REM * (Number.parseFloat(view.getComputedStyle?.(view.document.documentElement).fontSize) || 16);
    for (const lane of timeline.querySelectorAll('[data-track-lane]')) {
      const laneRect = lane.getBoundingClientRect?.();
      if (!laneRect || laneRect.width <= 0) continue;
      for (const clip of lane.querySelectorAll('.timeline-clip')) syncClipSliver(clip, { laneLeft: laneRect.left, laneWidth: laneRect.width, minPx });
    }
    for (const clip of timeline.querySelectorAll('[data-timeline-segment]')) {
      syncThumbnail(clip);
      syncWaveformLabel(clip);
    }
  };
  let fullRefresh = false;
  const schedule = (full = true) => {
    fullRefresh ||= full;
    if (frame) return;
    const raf = view.requestAnimationFrame || ((callback) => view.setTimeout(callback, 16));
    frame = raf.call(view, () => { frame = 0; const full = fullRefresh; fullRefresh = false; if (full) refresh(); else refreshRuler(); });
  };
  const watchSize = () => {
    if (!resizeObserver) return;
    const timeline = timelineEl();
    if (timeline) resizeObserver.observe(timeline);
    timeline?.querySelectorAll('[data-track-lane]').forEach((lane) => resizeObserver.observe(lane));
  };
  const captureBeforeZoom = (event) => {
    const action = event.target?.closest?.('[data-action]')?.dataset?.action;
    if (suppressAnchor) return;
    if (action === 'zoom-in' || action === 'zoom-out' || event.target?.matches?.('[data-zoom]')) {
      const width = Number.parseFloat(timelineEl()?.style.getPropertyValue('--timeline-content'));
      const duration = durationUS() / 1_000_000;
      const scale = width > 0 && duration > 0 ? width / duration : lastScale;
      pendingAnchor = { ...captureAnchor(scale), scale };
    }
  };
  const onClick = (event) => {
    const action = event.target?.closest?.('[data-action]')?.dataset?.action;
    if (action === 'zoom-in' || action === 'zoom-out') {
      const anchor = pendingAnchor;
      const oldScale = anchor?.scale ?? lastScale;
      pendingAnchor = null;
      const newScale = readScale();
      lastScale = newScale;
      retarget(anchor, oldScale, newScale);
      refresh();
    } else if (action === 'fit') {
      lastScale = readScale();
      const timeline = timelineEl();
      if (timeline) timeline.scrollLeft = 0;
      refresh();
    }
  };
  const onInput = (event) => {
    const zoom = workspace.querySelector('[data-zoom]');
    if (!zoom || event.target !== zoom) return;
    const newScale = readScale();
    const oldScale = pendingAnchor?.scale ?? lastScale;
    lastScale = newScale;
    if (!suppressAnchor) retarget(pendingAnchor, oldScale, newScale);
    pendingAnchor = null;
    refresh();
  };
  const onFitSelection = (event) => {
    const button = event.target?.closest?.('[data-action="fit-selection"]');
    if (!button || !workspace.contains(button)) return;
    event.preventDefault();
    event.stopPropagation();
    const timeline = timelineEl();
    const range = selectionRangeUS(selectedItems());
    if (!range || !timeline) {
      button.disabled = true;
      button.title = 'Select a clip, caption, or overlay to fit';
      return;
    }
    const fitted = fitSelectionView({
      viewportWidth: timeline.clientWidth || 1,
      gutterPx: gutterPx(),
      fromUS: range.fromUS,
      toUS: range.toUS,
    });
    const zoom = workspace.querySelector('[data-zoom]');
    suppressAnchor = true;
    if (zoom) {
      zoom.value = String(fitted.scale);
      zoom.dispatchEvent(new view.Event('input', { bubbles: true }));
      zoom.dispatchEvent(new view.Event('change', { bubbles: true }));
    }
    lastScale = fitted.scale;
    timeline.scrollLeft = fitted.scrollLeft;
    suppressAnchor = false;
    refresh();
  };
  const onWheel = (event) => {
    const timeline = timelineEl();
    if (!timeline?.contains?.(event.target)) return;
    if (event.shiftKey || Math.abs(event.deltaX) > Math.abs(event.deltaY) || !event.deltaY) return;
    event.preventDefault();
    const oldScale = readScale();
    const rect = timeline.getBoundingClientRect();
    const viewportX = event.clientX - rect.left;
    // Changing the content width can clamp scrollLeft immediately. Capture the
    // old position before resizing so the anchor still refers to the same time.
    const oldScrollLeft = timeline.scrollLeft;
    const next = clampScale(oldScale * Math.exp(-event.deltaY * 0.0012));
    const zoom = workspace.querySelector('[data-zoom]');
    suppressAnchor = true;
    if (zoom) {
      zoom.value = String(next);
      zoom.dispatchEvent(new view.Event('input', { bubbles: true }));
    }
    const actualScale = readScale();
    lastScale = actualScale;
    timeline.scrollLeft = zoomAnchorScroll({
      scrollLeft: oldScrollLeft,
      viewportX,
      gutterPx: gutterPx(),
      oldScale,
      newScale: actualScale,
      durationUS: durationUS(),
      viewportWidth: timeline.clientWidth || 1,
    });
    suppressAnchor = false;
    refresh();
  };
  const onScroll = (event) => { if (event.target === timelineEl()) schedule(false); };
  lastScale = readScale();
  workspace.addEventListener('pointermove', rememberPointer);
  workspace.addEventListener('click', captureBeforeZoom, true);
  workspace.addEventListener('input', captureBeforeZoom, true);
  workspace.addEventListener('click', onClick);
  workspace.addEventListener('input', onInput);
  workspace.addEventListener('click', onFitSelection, true);
  workspace.addEventListener('wheel', onWheel, { capture: true, passive: false });
  workspace.addEventListener('scroll', onScroll, true);
  if (typeof view.ResizeObserver === 'function') {
    resizeObserver = new view.ResizeObserver(() => schedule());
    watchSize();
  }
  const mutation = typeof view.MutationObserver === 'function'
    ? new view.MutationObserver((records) => {
      const timeline = timelineEl();
      if (!timeline) return;
      let selectionChanged = false;
      for (const record of records) {
        const target = record.target;
        if (record.type === 'childList') {
          // Ruler ticks, media status text and waveform canvases are view
          // output. Only new or removed timeline items change clip layout.
          if (![...record.addedNodes, ...record.removedNodes].some(node =>
            node.matches?.(CLIP_SELECTOR) || node.querySelector?.(CLIP_SELECTOR))) continue;
          watchSize();
          schedule();
        } else if (timeline.contains(target)) {
          if (record.attributeName === 'aria-pressed') selectionChanged = true;
          else if (record.attributeName === 'data-waveform-state') syncWaveformLabel(target);
          else if (target.matches('[data-timeline-thumbnail]')) {
            const clip = target.closest('[data-timeline-segment]');
            if (clip) syncThumbnail(clip);
          } else schedule();
        }
      }
      if (selectionChanged) syncFitButton();
    })
    : null;
  mutation?.observe(workspace, {
    subtree: true,
    childList: true,
    attributes: true,
    attributeFilter: ['data-beats', 'aria-pressed', 'data-waveform-state', 'src', 'hidden', 'data-video-id', 'data-start-us', 'data-end-us'],
  });
  const kick = () => { lastScale = readScale(); watchSize(); refresh(); };
  if (typeof view.queueMicrotask === 'function') view.queueMicrotask(kick);
  else view.setTimeout(kick, 0);
  return () => {
    if (frame && view.cancelAnimationFrame) view.cancelAnimationFrame(frame);
    frame = 0;
    mutation?.disconnect();
    resizeObserver?.disconnect();
    workspace.removeEventListener('pointermove', rememberPointer);
    workspace.removeEventListener('click', captureBeforeZoom, true);
    workspace.removeEventListener('input', captureBeforeZoom, true);
    workspace.removeEventListener('click', onClick);
    workspace.removeEventListener('input', onInput);
    workspace.removeEventListener('click', onFitSelection, true);
    workspace.removeEventListener('wheel', onWheel, { capture: true });
    workspace.removeEventListener('scroll', onScroll, true);
  };
}
