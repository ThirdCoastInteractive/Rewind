export function trimSegmentRange({ edge, originalStartUS, originalEndUS, pointerUS, sourceInUS = 0, maxEndUS = null, fps }) {
  const durationUS = Math.max(0, Number(originalEndUS) - Number(originalStartUS));
  const frameUS = Math.max(1, Math.round(1_000_000 / Math.max(1, Number(fps) || 30)));
  if (durationUS <= frameUS || (edge !== 'start' && edge !== 'end')) return null;

  const localUS = Number(pointerUS) - Number(originalStartUS);
  if (edge === 'start') {
    const earliestUS = -Math.max(0, Math.min(Number(sourceInUS) || 0, Number(originalStartUS) || 0));
    const startUS = Math.max(earliestUS, Math.min(durationUS - frameUS, localUS));
    return { startSeconds: startUS / 1_000_000, endSeconds: durationUS / 1_000_000 };
  }

  const knownEndUS = Number.isFinite(Number(maxEndUS)) ? Math.max(durationUS, Number(maxEndUS) - Number(originalStartUS)) : durationUS;
  const endUS = Math.max(frameUS, Math.min(knownEndUS, localUS));
  return { startSeconds: 0, endSeconds: endUS / 1_000_000 };
}

export function timelineScaleForRange(viewportWidth, fromUS, toUS, minScale = 0.001, maxScale = 2000) {
  const width = Math.max(1, Number(viewportWidth) || 1);
  const durationSeconds = Math.max(0.001, (Number(toUS) - Number(fromUS)) / 1_000_000);
  return Math.max(minScale, Math.min(maxScale, width / durationSeconds));
}

export function snapTimelinePointUS({ ratio, durationUS, candidatesUS = [], playheadUS = null, fps = 30, viewportWidth = 1, thresholdPX = 8, bypass = false, snapToFrames = true }) {
  const duration = Math.max(0, Number(durationUS) || 0);
  const rawUS = Math.max(0, Math.min(duration, (Number(ratio) || 0) * duration));
  if (duration === 0) return Math.round(rawUS);
  const frameRate = Math.max(1, Number(fps) || 30);
  const frameAlign = (value) => Math.max(0, Math.min(duration, Math.round(Math.round(value * frameRate / 1_000_000) * 1_000_000 / frameRate)));
  if (!snapToFrames && !bypass) return Math.round(rawUS);
  if (bypass) return frameAlign(rawUS);
  const thresholdUS = thresholdPX * duration / Math.max(1, Number(viewportWidth) || 1);
  const candidates = [0, ...candidatesUS.map(Number), Number(playheadUS)].filter(Number.isFinite).map(frameAlign);
  let nearest = null;
  for (const candidate of candidates) {
    if (candidate < 0 || candidate > duration) continue;
    if (nearest === null || Math.abs(candidate - rawUS) < Math.abs(nearest - rawUS)) nearest = candidate;
  }
  if (nearest !== null && Math.abs(nearest - rawUS) <= thresholdUS) return nearest;
  return frameAlign(rawUS);
}

export function visibleRangeUS({ scrollLeft = 0, viewportWidth = 1, gutterPx = 0, scale = 1, durationUS = 0 } = {}) {
  const px = Math.max(0.001, Number(scale) || 0.001);
  const start = (Number(scrollLeft) - Number(gutterPx)) / px;
  const end = (Number(scrollLeft) + Math.max(1, Number(viewportWidth) || 1) - Number(gutterPx)) / px;
  const duration = Math.max(0, Number(durationUS) || 0);
  const startUS = start * 1_000_000;
  const endUS = Math.max(start, end) * 1_000_000;
  return {
    startUS: Math.max(0, Math.min(duration, startUS)),
    endUS: Math.max(0, Math.min(duration, endUS)),
  };
}

export function formatRulerLabel(timeUS, stepUS, fps = 30) {
  const time = Math.max(0, Number(timeUS) || 0);
  const step = Math.max(1, Number(stepUS) || 1);
  const rate = Math.max(1, Number(fps) || 30);
  const frameUS = Math.max(1, Math.round(1_000_000 / rate));
  if (step <= frameUS) {
    const frameIndex = Math.max(0, Math.round(time * rate / 1_000_000));
    const fpsRounded = Math.max(1, Math.round(rate));
    const frames = frameIndex % fpsRounded;
    const totalSeconds = Math.floor(frameIndex / fpsRounded);
    const seconds = totalSeconds % 60;
    const minutes = Math.floor(totalSeconds / 60);
    return `${minutes}:${String(seconds).padStart(2, '0')}:${String(frames).padStart(2, '0')}`;
  }
  const seconds = time / 1_000_000;
  if (step >= 3_600_000_000) return `${Math.floor(seconds / 3600)}:00:00`;
  if (step >= 60_000_000 || seconds >= 60) {
    const total = Math.round(seconds);
    const minutes = Math.floor(total / 60);
    const secs = total % 60;
    if (minutes >= 60) {
      const hours = Math.floor(minutes / 60);
      return `${hours}:${String(minutes % 60).padStart(2, '0')}:${String(secs).padStart(2, '0')}`;
    }
    return `${minutes}:${String(secs).padStart(2, '0')}`;
  }
  return `${(Math.round(seconds * 10) / 10).toFixed(1)}s`;
}

export function chooseRulerStepUS(spanUS, viewportPx, frameUS, maxTicks = 18) {
  const frame = Math.max(1, Number(frameUS) || 1);
  const budget = Math.max(2, Math.min(maxTicks, Math.floor(Math.max(1, Number(viewportPx) || 1) / 64) || 2));
  const minStep = Math.max(1, Number(spanUS) || 1) / budget;
  const steps = [1, 2, 5, 10, 15, 30].map((count) => frame * count);
  for (const seconds of [1, 2, 5, 10, 15, 30, 60, 120, 300, 600, 1800, 3600, 7200, 14400]) steps.push(seconds * 1_000_000);
  for (const step of steps) if (step >= minStep - 0.001) return step;
  return steps[steps.length - 1];
}

/** Ticks for the visible window only. Overview stays on ten coarse marks; close zoom uses frames. */
export function rulerModel({ durationUS = 0, scrollLeft = 0, viewportWidth = 1, gutterPx = 0, scale = 1, fps = 30, maxTicks = 18 } = {}) {
  const duration = Math.max(0, Number(durationUS) || 0);
  const rate = Math.max(1, Number(fps) || 30);
  const frameUS = Math.max(1, Math.round(1_000_000 / rate));
  const visible = visibleRangeUS({ scrollLeft, viewportWidth, gutterPx, scale, durationUS: duration });
  if (duration <= 0) return { ticks: [], frameLevel: false, overview: true, stepUS: frameUS };
  const span = Math.max(0, visible.endUS - visible.startUS);
  const decilePx = (duration / 1_000_000) * Math.max(0, Number(scale) || 0) / 10;
  const viewport = Math.max(1, Number(viewportWidth) || 1);
  const overview = span >= duration - frameUS || (decilePx >= 48 && decilePx <= viewport * 0.2);
  if (overview) {
    const stepUS = duration / 10;
    const ticks = [];
    for (let i = 0; i <= 10; i++) {
      const timeUS = Math.round(duration * i / 10);
      ticks.push({ timeUS, leftPercent: i * 10, label: formatRulerLabel(timeUS, stepUS, rate) });
    }
    return { ticks, frameLevel: false, overview: true, stepUS };
  }
  const stepUS = chooseRulerStepUS(Math.max(span, frameUS), viewport, frameUS, maxTicks);
  const ticks = [];
  const first = Math.max(0, Math.floor(visible.startUS / stepUS) * stepUS);
  const last = Math.min(duration, visible.endUS);
  for (let time = first, guard = 0; time <= last + 0.5 && guard < maxTicks + 2; time += stepUS, guard++) {
    const timeUS = Math.min(duration, Math.round(time));
    ticks.push({
      timeUS,
      leftPercent: (timeUS / duration) * 100,
      label: formatRulerLabel(timeUS, stepUS, rate),
    });
  }
  return { ticks, frameLevel: stepUS <= frameUS, overview: false, stepUS };
}

export function timeAtViewportX({ scrollLeft = 0, viewportX = 0, gutterPx = 0, scale = 1, durationUS = 0 } = {}) {
  const px = Math.max(0.001, Number(scale) || 0.001);
  const seconds = (Number(scrollLeft) + Number(viewportX) - Number(gutterPx)) / px;
  const duration = Math.max(0, Number(durationUS) || 0);
  return Math.max(0, Math.min(duration, seconds * 1_000_000));
}

export function zoomAnchorScroll({ scrollLeft = 0, viewportX = 0, gutterPx = 0, oldScale = 1, newScale = 1, durationUS = 0, viewportWidth = 1 } = {}) {
  const timeUS = timeAtViewportX({ scrollLeft, viewportX, gutterPx, scale: oldScale, durationUS });
  const next = Number(gutterPx) + (timeUS / 1_000_000) * Number(newScale) - Number(viewportX);
  const maxScroll = Math.max(0, Number(gutterPx) + Math.max(0, Number(durationUS) || 0) / 1_000_000 * Number(newScale) - Math.max(1, Number(viewportWidth) || 1));
  return Math.max(0, Math.min(maxScroll, next));
}

export function chooseZoomAnchor({ pointerX = null, pointerY = null, timelineLeft = 0, timelineTop = 0, timelineRight = 0, timelineBottom = 0, scrollLeft = 0, gutterPx = 0, scale = 1, durationUS = 0, playheadViewportX = 0, playheadUS = null } = {}) {
  const over = [pointerX, pointerY, timelineLeft, timelineTop, timelineRight, timelineBottom].every(Number.isFinite)
    && pointerX >= timelineLeft && pointerX <= timelineRight
    && pointerY >= timelineTop && pointerY <= timelineBottom;
  if (over) {
    const viewportX = pointerX - timelineLeft;
    return { source: 'pointer', viewportX, timeUS: timeAtViewportX({ scrollLeft, viewportX, gutterPx, scale, durationUS }) };
  }
  const viewportX = Number.isFinite(Number(playheadViewportX)) ? Number(playheadViewportX) : 0;
  const timeUS = Number.isFinite(Number(playheadUS))
    ? Math.max(0, Math.min(Math.max(0, Number(durationUS) || 0), Number(playheadUS)))
    : timeAtViewportX({ scrollLeft, viewportX, gutterPx, scale, durationUS });
  return { source: 'playhead', viewportX, timeUS };
}

export function selectionRangeUS(items = []) {
  const usable = items.filter((item) => Number.isFinite(item?.startUS) && Number.isFinite(item?.endUS) && item.endUS > item.startUS);
  if (!usable.length) return null;
  return {
    fromUS: Math.min(...usable.map((item) => item.startUS)),
    toUS: Math.max(...usable.map((item) => item.endUS)),
  };
}

export function fitSelectionView({ viewportWidth = 1, gutterPx = 0, fromUS = 0, toUS = 0 } = {}) {
  const width = Math.max(1, Number(viewportWidth) - Math.max(0, Number(gutterPx) || 0));
  const scale = timelineScaleForRange(width, fromUS, toUS);
  return { scale, scrollLeft: Math.max(0, (Number(fromUS) / 1_000_000) * scale) };
}
