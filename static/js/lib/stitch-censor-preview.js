// Compile a path once per revision. Seeking and playback use the same interpolation.
function compilePath(rest, keyframes) {
  const x0 = Number(rest?.x);
  const y0 = Number(rest?.y);
  const start = Number(rest?.at_us);
  if (!Number.isFinite(x0) || !Number.isFinite(y0) || !Number.isFinite(start)) return null;
  const frames = [];
  if (Array.isArray(keyframes)) {
    for (const frame of keyframes) {
      const at = Number(frame?.at_us);
      const x = Number(frame?.x);
      const y = Number(frame?.y);
      if (!Number.isFinite(at) || !Number.isFinite(x) || !Number.isFinite(y) || at < start) continue;
      frames.push({ at_us: at, x, y });
    }
  }
  if (!frames.length) return null;
  frames.sort((a, b) => a.at_us - b.at_us);
  const points = [{ at_us: start, x: x0, y: y0 }];
  for (const frame of frames) {
    const prev = points[points.length - 1];
    if (frame.at_us === prev.at_us) points[points.length - 1] = frame;
    else points.push(frame);
  }
  return { points, start, x0, y0 };
}

function interpolate({ points, start, x0, y0 }, time) {
  if (time < start) return { x: x0, y: y0 };
  const last = points[points.length - 1];
  if (time >= last.at_us) return { x: last.x, y: last.y };
  for (let i = 1; i < points.length; i++) {
    const b = points[i];
    if (time > b.at_us) continue;
    const a = points[i - 1];
    const span = b.at_us - a.at_us;
    if (!(span > 0)) return { x: b.x, y: b.y };
    const t = (time - a.at_us) / span;
    return { x: a.x + (b.x - a.x) * t, y: a.y + (b.y - a.y) * t };
  }
  return { x: last.x, y: last.y };
}

export function censorRegionPosition(rest, keyframes, timeUS) {
  const path = compilePath(rest, keyframes);
  const time = Number(timeUS);
  return path && Number.isFinite(time) ? interpolate(path, time) : null;
}

function overlayPath({ el, start }) {
  const { keyframes, restX, restY } = el.dataset;
  if (!keyframes) return null;
  try {
    return compilePath({ x: restX, y: restY, at_us: start }, JSON.parse(keyframes));
  } catch (_) {
    return null;
  }
}

// Mirror the CSS wipe on the incoming panes when sampling a mosaic.
function clipTransition(ctx, mask, width, height) {
  if (!mask) return;
  const { kind, progress } = mask;
  ctx.beginPath();
  if (kind === 'circleopen') {
    const radius = Math.hypot(width, height) / Math.SQRT2 * progress * 0.72;
    ctx.arc(width / 2, height / 2, radius, 0, Math.PI * 2);
  } else {
    ctx.rect(kind === 'wipeleft' ? width * (1 - progress) : 0, 0, width * progress, height);
  }
  ctx.clip();
}

export class CensorPreview {
  constructor(root, overlays) {
    this.root = root;
    this.canvasWidth = Number(root?.dataset.canvasWidth);
    this.canvasHeight = Number(root?.dataset.canvasHeight);
    this.regions = overlays.filter(({ el }) => el.dataset.effect).map(item => ({
      el: item.el, effect: item.el.dataset.effect, path: overlayPath(item),
    }));
    // A paused seek usually paints before the requested frame is decoded.
    // Listen in capture phase because media events do not bubble.
    this.redraw = () => this.paintCensorRegions();
    if (this.regions.some(({ effect }) => effect === 'pixelate' || effect === 'mosaic')) {
      root.addEventListener?.('loadeddata', this.redraw, true);
      root.addEventListener?.('seeked', this.redraw, true);
    }
  }

  destroy() {
    this.root?.removeEventListener?.('loadeddata', this.redraw, true);
    this.root?.removeEventListener?.('seeked', this.redraw, true);
  }

  paint(us) {
    if (!this.regions.length) return;
    if (this.canvasWidth > 0 && this.canvasHeight > 0) {
      for (const { el, path } of this.regions) {
        if (!path || el.hidden) continue;
        const pos = interpolate(path, us);
        el.style.left = `${pos.x / this.canvasWidth * 100}%`;
        el.style.top = `${pos.y / this.canvasHeight * 100}%`;
      }
    }
    this.paintCensorRegions();
  }

  paintCensorRegions() {
    const regions = this.regions.filter(({ el, effect }) => !el.hidden && (effect === 'pixelate' || effect === 'mosaic'));
    if (!regions.length) return;
    try {
      const stage = this.root?.querySelector?.('.stitch-live-canvas');
      if (!stage || typeof stage.getBoundingClientRect !== 'function' || typeof document === 'undefined') {
        this.clearCensorCanvases(regions);
        return;
      }
      const stageRect = stage.getBoundingClientRect();
      if (!(stageRect.width > 0) || !(stageRect.height > 0)) {
        this.clearCensorCanvases(regions);
        return;
      }
      const frame = this.censorFrame || (this.censorFrame = document.createElement('canvas'));
      const frameW = Math.max(1, Math.round(stageRect.width));
      const frameH = Math.max(1, Math.round(stageRect.height));
      if (frame.width !== frameW || frame.height !== frameH) {
        frame.width = frameW;
        frame.height = frameH;
      }
      const ctx = frame.getContext('2d');
      if (!ctx) {
        this.clearCensorCanvases(regions);
        return;
      }
      ctx.setTransform(1, 0, 0, 1, 0, 0);
      ctx.globalAlpha = 1;
      // The stage behind the panes is black. An opaque sample keeps the censor from showing the sharp picture through it.
      ctx.fillStyle = '#000';
      ctx.fillRect(0, 0, frameW, frameH);
      const panes = [...stage.querySelectorAll('[data-live-pane]')];
      // A transition stacks the incoming layer above the outgoing one.
      panes.sort((a, b) => (Number(a.closest?.('[data-live-layer]')?.style?.zIndex) || 0) - (Number(b.closest?.('[data-live-layer]')?.style?.zIndex) || 0));
      let drew = false;
      for (const pane of panes) {
        if (pane.hidden) continue;
        const layer = pane.closest?.('[data-live-layer]');
        if (layer?.hidden) continue;
        const video = pane.querySelector?.('[data-live-video]');
        if (!video || video.seeking || video.readyState < 2 || !(video.videoWidth > 0)) continue;
        if (typeof pane.getBoundingClientRect !== 'function' || typeof video.getBoundingClientRect !== 'function') continue;
        const paneRect = pane.getBoundingClientRect();
        const videoRect = video.getBoundingClientRect();
        if (!(paneRect.width > 0) || !(paneRect.height > 0) || !(videoRect.width > 0) || !(videoRect.height > 0)) continue;
        const rawOpacity = layer?.style?.opacity;
        const opacity = rawOpacity === undefined || rawOpacity === '' ? 1 : Number(rawOpacity);
        ctx.save();
        try {
          if (layer === this.mask?.layer) clipTransition(ctx, this.mask, frameW, frameH);
          ctx.beginPath();
          ctx.rect(paneRect.left - stageRect.left, paneRect.top - stageRect.top, paneRect.width, paneRect.height);
          ctx.clip();
          ctx.globalAlpha = Number.isFinite(opacity) ? Math.max(0, Math.min(1, opacity)) : 1;
          if (video.style?.filter) ctx.filter = video.style.filter;
          ctx.drawImage(video, videoRect.left - stageRect.left, videoRect.top - stageRect.top, videoRect.width, videoRect.height);
          drew = true;
        } catch (_) { /* This pane is not paintable yet. */ }
        finally { ctx.restore(); }
      }
      if (!drew) {
        this.clearCensorCanvases(regions);
        return;
      }
      for (const region of regions) {
        try {
          this.paintCensorRegion(region, frame, stageRect);
        } catch (_) {
          this.clearCensorCanvases([region]);
        }
      }
    } catch (_) {
      this.clearCensorCanvases(regions);
    }
  }

  paintCensorRegion(region, frame, stageRect) {
    const { el, effect } = region;
    const canvas = el.querySelector?.('canvas.stitch-live-region-effect');
    if (!canvas || typeof canvas.getContext !== 'function' || typeof el.getBoundingClientRect !== 'function') return;
    const overlayRect = el.getBoundingClientRect();
    const cssW = Math.max(1, Math.round(overlayRect.width) || 1);
    const cssH = Math.max(1, Math.round(overlayRect.height) || 1);
    if (canvas.width !== cssW) canvas.width = cssW;
    if (canvas.height !== cssH) canvas.height = cssH;
    const out = canvas.getContext('2d');
    if (!out) return;
    out.setTransform(1, 0, 0, 1, 0, 0);
    out.imageSmoothingEnabled = false;
    out.clearRect(0, 0, cssW, cssH);
    const block = Number(el.dataset.effectAmount) * stageRect.width / this.canvasWidth;
    if (!(block > 0)) return;
    const sw = overlayRect.width;
    const sh = overlayRect.height;
    if (!(sw > 0) || !(sh > 0)) return;
    const round = effect === 'mosaic' ? Math.floor : Math.ceil;
    const blocksX = Math.max(1, Math.min(cssW, round(sw / block)));
    const blocksY = Math.max(1, Math.min(cssH, round(sh / block)));
    // The stage sample stays intact. This scratch is the only other bitmap, reused across regions.
    const sample = this.censorSample || (this.censorSample = document.createElement('canvas'));
    if (sample.width !== blocksX) sample.width = blocksX;
    if (sample.height !== blocksY) sample.height = blocksY;
    const sampleCtx = sample.getContext('2d');
    if (!sampleCtx) return;
    sampleCtx.setTransform(1, 0, 0, 1, 0, 0);
    // pixelate averages the block. mosaic keeps the nearest source pixel.
    sampleCtx.imageSmoothingEnabled = effect === 'pixelate';
    sampleCtx.clearRect(0, 0, blocksX, blocksY);
    sampleCtx.drawImage(frame, overlayRect.left - stageRect.left, overlayRect.top - stageRect.top, sw, sh, 0, 0, blocksX, blocksY);
    out.imageSmoothingEnabled = false;
    out.drawImage(sample, 0, 0, blocksX, blocksY, 0, 0, cssW, cssH);
  }

  clearCensorCanvases(regions) {
    for (const { el } of regions || []) {
      const canvas = el?.querySelector?.('canvas.stitch-live-region-effect');
      if (!canvas || typeof canvas.getContext !== 'function') continue;
      try {
        if (!(canvas.width > 0) || !(canvas.height > 0)) continue;
        const ctx = canvas.getContext('2d');
        ctx?.setTransform?.(1, 0, 0, 1, 0, 0);
        ctx?.clearRect(0, 0, canvas.width, canvas.height);
      } catch (_) { /* Detaching the preview can drop the canvas. */ }
    }
  }
}
