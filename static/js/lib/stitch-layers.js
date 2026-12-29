import { prepareOverlay } from './stitch-overlay-preview.js';

const SVG_NS = 'http://www.w3.org/2000/svg';
const HANDLES = ['nw', 'ne', 'sw', 'se'];

// Run before the form's change bindings so they see a valid effect and amount.
export function normalizeLayerEffect({ kind, effect, amount }) {
  if (!kind || !effect || !amount) return;
  if (kind.value === 'polygon' && !effect.value) effect.value = 'blur';
  if (['ellipse', 'polygon'].includes(kind.value) && effect.value === 'delogo') effect.value = 'blur';
  const n = Number(amount.value);
  if (effect.value === 'blur' && !(n >= 0.1 && n <= 40)) amount.value = '12';
  if (['pixelate', 'mosaic'].includes(effect.value) && !(Number.isInteger(n) && n >= 2 && n <= 128)) amount.value = '16';
}

// Polygon vertices are absolute. A drag must update the points that define
// the saved box, and translate motion paths alongside the new origin.
export function transformLayerPath(raw, start, next, keyframes = false) {
  const scaleX = keyframes || !start.width ? 1 : next.width / start.width;
  const scaleY = keyframes || !start.height ? 1 : next.height / start.height;
  return raw.split('\n').map(line => {
    const fields = line.trim().split(keyframes ? /\s+/ : /\s*,\s*|\s+/);
    if (fields.length !== (keyframes ? 3 : 2) || !fields.every(v => v && Number.isFinite(Number(v)))) return line;
    const [x, y] = fields.slice(-2).map(Number);
    const px = +(next.x + (x - start.x) * scaleX).toFixed(5);
    const py = +(next.y + (y - start.y) * scaleY).toFixed(5);
    return keyframes ? `${fields[0]} ${px} ${py}` : `${px},${py}`;
  }).join('\n');
}

export function overlayCanvasSize(width, height) {
  const canvasWidth = Number(width);
  const canvasHeight = Number(height);
  if (canvasWidth > 0 && canvasHeight > 0) return { width: canvasWidth, height: canvasHeight };
  return { width: 1920, height: 1080 };
}

/** Percent of one canvas axis. Six decimals match the layer form. Values are not clamped. */
export function formatAxisPercent(pixels, canvas) {
  const axis = Number(canvas) > 0 ? Number(canvas) : 1920;
  return (Number(pixels) / axis * 100).toFixed(6);
}

export function pixelsFromAxisPercent(percent, canvas) {
  const axis = Number(canvas) > 0 ? Number(canvas) : 1920;
  return Number(percent) / 100 * axis;
}

/** Opacity percent is 0–1 divided by 100. The canvas size is not part of the conversion. */
export function opacityFromPercent(percent) {
  const value = Number(percent);
  return Number.isFinite(value) ? value / 100 : 0;
}

export function geometryFieldValues(geometry, canvas) {
  const size = overlayCanvasSize(canvas?.width, canvas?.height);
  return {
    x_percent: formatAxisPercent(geometry.x, size.width),
    y_percent: formatAxisPercent(geometry.y, size.height),
    width_percent: formatAxisPercent(geometry.width, size.width),
    height_percent: formatAxisPercent(geometry.height, size.height),
  };
}

export function geometryFieldPatch(current, geometry, canvas) {
  const next = geometryFieldValues(geometry, canvas);
  const patch = {};
  for (const [key, value] of Object.entries(next)) {
    if (String(current?.[key] ?? '') !== value) patch[key] = value;
  }
  return patch;
}

export function geometryFromDrag(start, delta, handle) {
  const dx = Number(delta?.x) || 0;
  const dy = Number(delta?.y) || 0;
  if (handle === 'move' || !handle) {
    return { x: start.x + dx, y: start.y + dy, width: start.width, height: start.height };
  }
  let x = start.x;
  let y = start.y;
  let right = start.x + start.width;
  let bottom = start.y + start.height;
  if (handle.includes('w')) x += dx;
  if (handle.includes('e')) right += dx;
  if (handle.includes('n')) y += dy;
  if (handle.includes('s')) bottom += dy;
  if (right < x) [x, right] = [right, x];
  if (bottom < y) [y, bottom] = [bottom, y];
  return { x, y, width: right - x, height: bottom - y };
}

export function textPreviewStyle({ font, fontSize, color } = {}) {
  const size = Number(fontSize);
  const hex = typeof color === 'string' && /^#[0-9a-fA-F]{6}$/.test(color) ? color : '#ffffff';
  return {
    fontFamily: font || 'Tomorrow',
    fontSize: Number.isFinite(size) ? size : 48,
    fill: hex,
  };
}

export function isOutsideCanvas(geometry, canvas) {
  const size = overlayCanvasSize(canvas?.width, canvas?.height);
  const right = geometry.x + geometry.width;
  const bottom = geometry.y + geometry.height;
  return right <= 0 || bottom <= 0 || geometry.x >= size.width || geometry.y >= size.height;
}

/** Matches the live player: a layer is outside when the playhead is before the start or at/after the end. */
export function isOutsidePlayhead(startUS, endUS, playheadUS) {
  if (!Number.isFinite(Number(playheadUS))) return false;
  return Number(playheadUS) < Number(startUS) || Number(playheadUS) >= Number(endUS);
}

export function linkedSelectionPlan(origin, { layerPressed = false, timelineSelected = false } = {}) {
  return {
    clickLayer: origin !== 'list' && !layerPressed,
    clickTimeline: origin !== 'timeline' && !timelineSelected,
  };
}

function cssEscape(value) {
  if (globalThis.CSS?.escape) return CSS.escape(value);
  return String(value).replace(/["\\]/g, '\\$&');
}

function fieldValue(form, name) {
  return form?.querySelector?.(`[name="${name}"]`)?.value;
}

function readCanvas(workspace) {
  const editor = workspace.querySelector('#stitch-overlay-editor');
  const fromEditor = overlayCanvasSize(editor?.dataset.canvasWidth, editor?.dataset.canvasHeight);
  if (editor?.dataset.canvasWidth && editor?.dataset.canvasHeight) return fromEditor;
  const svg = workspace.querySelector('[data-overlay-svg]');
  const box = svg?.viewBox?.baseVal;
  if (box?.width > 0 && box?.height > 0) return { width: box.width, height: box.height };
  return fromEditor;
}

function readLayer(workspace, button, canvas) {
  const id = button.dataset.layerId || '';
  const form = id ? document.getElementById(`stitch-overlay-${id}`) : null;
  const percent = form?.querySelector?.('[name="x_percent"]');
  if (percent) {
    const font = fieldValue(form, 'font');
    return {
      id,
      kind: fieldValue(form, 'kind') || button.dataset.layerKind || 'text',
      text: fieldValue(form, 'text') ?? button.dataset.layerText ?? '',
      // Keep the saved face until Stitch returns the resolved random choice.
      font: font && font !== 'random' ? font : button.dataset.layerFont || '',
      fontSize: fieldValue(form, 'font_size') || button.dataset.layerFontSize || '48',
      color: fieldValue(form, 'color') || button.dataset.layerColor || '#ffffff',
      background: fieldValue(form, 'background') || button.dataset.layerBackground || '',
      opacity: opacityFromPercent(fieldValue(form, 'opacity_percent') ?? '100'),
      rotation: Number(fieldValue(form, 'rotation') || 0),
      visible: (fieldValue(form, 'visible') || button.dataset.layerVisible || 'true') !== 'false',
      x: pixelsFromAxisPercent(fieldValue(form, 'x_percent'), canvas.width),
      y: pixelsFromAxisPercent(fieldValue(form, 'y_percent'), canvas.height),
      width: pixelsFromAxisPercent(fieldValue(form, 'width_percent'), canvas.width),
      height: pixelsFromAxisPercent(fieldValue(form, 'height_percent'), canvas.height),
      startUS: Number(button.dataset.startUs || 0),
      endUS: Number(button.dataset.endUs || 0),
      z: Number(button.dataset.layerZ || 0),
    };
  }
  return {
    id,
    kind: button.dataset.layerKind || 'text',
    text: button.dataset.layerText || '',
    font: button.dataset.layerFont || '',
    fontSize: button.dataset.layerFontSize || '48',
    color: button.dataset.layerColor || '#ffffff',
    background: button.dataset.layerBackground || '',
    opacity: Number(button.dataset.layerOpacity || 1),
    rotation: Number(button.dataset.layerRotation || 0),
    visible: button.dataset.layerVisible !== 'false',
    x: Number(button.dataset.layerX || 0),
    y: Number(button.dataset.layerY || 0),
    width: Number(button.dataset.layerWidth || 0),
    height: Number(button.dataset.layerHeight || 0),
    startUS: Number(button.dataset.startUs || 0),
    endUS: Number(button.dataset.endUs || 0),
    z: Number(button.dataset.layerZ || 0),
  };
}

function showFlag(button, name, show) {
  const flag = button.querySelector(`[data-layer-flag="${name}"]`);
  if (!flag || flag.hidden === !show) return;
  flag.hidden = !show;
}

function svgPoint(svg, clientX, clientY) {
  const point = svg.createSVGPoint();
  point.x = clientX;
  point.y = clientY;
  const matrix = svg.getScreenCTM();
  if (!matrix) return { x: 0, y: 0 };
  const local = point.matrixTransform(matrix.inverse());
  return { x: local.x, y: local.y };
}

function applyLiveBox(live, geometry, canvas) {
  if (!live || canvas.width <= 0 || canvas.height <= 0) return;
  live.style.left = `${geometry.x / canvas.width * 100}%`;
  live.style.top = `${geometry.y / canvas.height * 100}%`;
  live.style.width = `${geometry.width / canvas.width * 100}%`;
  live.style.height = `${geometry.height / canvas.height * 100}%`;
}

function applyLiveText(live, layer, canvas) {
  if (!live) return;
  const node = live.querySelector('.stitch-live-overlay-text, .stitch-live-overlay-callout');
  if (!node || node.hasAttribute('data-clock-spans')) return;
  if (node.textContent !== layer.text) node.textContent = layer.text;
  if (live.dataset.overlayFont !== layer.font) {
    live.dataset.overlayFont = layer.font;
    for (const prop of ['--overlay-face', '--overlay-font-scale', '--overlay-line-height']) live.style.removeProperty(prop);
    prepareOverlay(live);
  }
  const style = textPreviewStyle(layer);
  live.style.color = style.fill;
  live.style.fontFamily = `"${style.fontFamily.replace(/["\\]/g, '')}"`;
  if (canvas.height > 0) live.style.fontSize = `${style.fontSize / canvas.height * 100}cqh`;
}

export function initStitchLayers(workspace) {
  if (!workspace || typeof workspace.querySelector !== 'function') return () => {};
  let cleaned = false;
  let linking = false;
  let drag = null;
  let frame = 0;
  const readOnly = () => workspace.dataset.readonly === 'true';
  const svg = () => workspace.querySelector('[data-overlay-svg]');
  const buttons = () => [...workspace.querySelectorAll('#stitch-overlay-editor [data-layer-id]')];
  const selectedId = () => buttons().find((button) => button.getAttribute('aria-pressed') === 'true' || button.classList.contains('is-selected'))?.dataset.layerId || '';
  // Follow moving masks without rebuilding the entire SVG every frame.
  const motionHandles = new Map();
  const syncMotionHandle = (live) => {
    const handle = motionHandles.get(live);
    if (!handle || drag?.id === handle.group.dataset.canvasLayer) return;
    const x = parseFloat(live.style.left) / 100 * handle.canvas.width;
    const y = parseFloat(live.style.top) / 100 * handle.canvas.height;
    if (Number.isFinite(x) && Number.isFinite(y)) handle.group.setAttribute('transform', `translate(${x} ${y})`);
  };
  const motionObserver = typeof MutationObserver === 'undefined' ? null : new MutationObserver(records => {
    for (const live of new Set(records.map(record => record.target))) syncMotionHandle(live);
  });

  const geometrySnapshot = (form) => {
    const values = {};
    for (const name of ['x_percent', 'y_percent', 'width_percent', 'height_percent', 'x', 'y', 'width', 'height']) {
      const input = form?.querySelector?.(`[name="${name}"]`);
      if (input) values[name] = input.value;
    }
    return values;
  };
  const restoreGeometry = (form, values) => {
    for (const [name, value] of Object.entries(values || {})) {
      const input = form.querySelector(`[name="${name}"]`);
      if (input) input.value = value;
    }
  };
  const writeGeometry = (form, geometry, canvas) => {
    if (!form) return;
    const patch = geometryFieldValues(geometry, canvas);
    for (const [name, value] of Object.entries(patch)) {
      const input = form.querySelector(`[name="${name}"]`);
      if (input) input.value = value;
    }
    for (const name of ['x', 'y', 'width', 'height']) {
      const input = form.querySelector(`[name="${name}"]`);
      if (!input) continue;
      const next = String(Math.round(geometry[name] * 1e6) / 1e6);
      if (input.value !== next) input.value = next;
    }
  };

  const render = () => {
    if (cleaned || drag) return;
    observer?.disconnect();
    motionObserver?.disconnect();
    motionHandles.clear();
    try {
    const surface = svg();
    if (!surface) return;
    const canvas = readCanvas(workspace);
    const selected = selectedId();
    const rows = buttons();
    const layers = rows.map((button) => ({ button, layer: readLayer(workspace, button, canvas) })).sort((a, b) => a.layer.z - b.layer.z);
    surface.replaceChildren();
    for (const { button, layer } of layers) {
      const live = workspace.querySelector(`[data-live-overlay][data-overlay-id="${cssEscape(layer.id)}"]`);
      const outsideCanvas = isOutsideCanvas(layer, canvas);
      showFlag(button, 'canvas', outsideCanvas);
      showFlag(button, 'playhead', Boolean(live?.hidden));
      button.classList.toggle('is-outside-canvas', outsideCanvas);
      button.classList.toggle('is-outside-playhead', Boolean(live?.hidden));
      if (!live || live.hidden) continue;
      const group = document.createElementNS(SVG_NS, 'g');
      group.classList.add('stitch-canvas-layer');
      group.dataset.canvasLayer = layer.id;
      group.setAttribute('transform', `translate(${layer.x} ${layer.y}) rotate(${layer.rotation || 0} ${layer.width / 2} ${layer.height / 2})`);
      if (layer.id === selected) group.classList.add('is-selected');
      const rect = document.createElementNS(SVG_NS, 'rect');
      rect.setAttribute('width', String(Math.max(layer.width, 0)));
      rect.setAttribute('height', String(Math.max(layer.height, 0)));
      rect.setAttribute('fill', 'transparent');
      group.append(rect);
      if (layer.id === selected && !readOnly()) {
        for (const handle of HANDLES) {
          const knob = document.createElementNS(SVG_NS, 'rect');
          knob.classList.add('stitch-canvas-handle');
          knob.dataset.resizeHandle = handle;
          const x = handle.includes('w') ? -8 : layer.width - 8;
          const y = handle.includes('n') ? -8 : layer.height - 8;
          knob.setAttribute('x', String(x));
          knob.setAttribute('y', String(y));
          knob.setAttribute('width', '16');
          knob.setAttribute('height', '16');
          group.append(knob);
        }
      }
      surface.append(group);
      if (live.dataset.keyframes) {
        motionHandles.set(live, { group, canvas });
        syncMotionHandle(live);
        motionObserver?.observe(live, { attributes: true, attributeFilter: ['style'] });
      }
      if (!live.dataset.effect) applyLiveText(live, layer, canvas);
    }
    } finally {
      if (!cleaned) observer?.observe(workspace, { childList: true, subtree: true, attributeFilter: ['aria-pressed', 'hidden', 'class'], attributes: true });
    }
  };

  const schedule = () => {
    if (cleaned || frame) return;
    frame = window.requestAnimationFrame(() => {
      frame = 0;
      render();
    });
  };

  const linkSelection = (id, origin) => {
    if (!id || linking) return;
    const button = buttons().find((item) => item.dataset.layerId === id);
    const timeline = workspace.querySelector(`[data-timeline-overlay][data-overlay-id="${cssEscape(id)}"]`);
    const plan = linkedSelectionPlan(origin, {
      layerPressed: button?.getAttribute('aria-pressed') === 'true',
      timelineSelected: timeline?.classList.contains('is-selected') === true,
    });
    linking = true;
    try {
      if (plan.clickLayer) button?.click();
      if (plan.clickTimeline) timeline?.click();
    } finally {
      linking = false;
    }
    schedule();
  };

  const onClick = (event) => {
    if (event.shiftKey || event.metaKey || event.ctrlKey || (event.button != null && event.button !== 0)) return;
    const choice = event.target?.closest?.('[data-layer-id]');
    if (choice && workspace.contains(choice)) {
      linkSelection(choice.dataset.layerId, 'list');
      return;
    }
    const canvasHit = event.target?.closest?.('[data-canvas-layer]');
    if (canvasHit && workspace.contains(canvasHit)) {
      linkSelection(canvasHit.dataset.canvasLayer, 'canvas');
      return;
    }
    const timeline = event.target?.closest?.('[data-timeline-overlay]');
    if (timeline && workspace.contains(timeline) && !event.target.closest?.('[data-trim-edge]')) {
      linkSelection(timeline.dataset.overlayId, 'timeline');
    }
  };

  const onPointerDown = (event) => {
    const handle = event.target?.closest?.('[data-resize-handle]');
    const group = event.target?.closest?.('[data-canvas-layer]');
    const surface = svg();
    if (!group || !surface || !workspace.contains(group) || readOnly() || event.button !== 0) return;
    const id = group.dataset.canvasLayer;
    const button = buttons().find((item) => item.dataset.layerId === id);
    const form = document.getElementById(`stitch-overlay-${id}`);
    if (!form || !button) return;
    linkSelection(id, 'canvas');
    const canvas = readCanvas(workspace);
    const layer = readLayer(workspace, button, canvas);
    const live = workspace.querySelector(`[data-live-overlay][data-overlay-id="${cssEscape(id)}"]`);
    drag = {
      id,
      form,
      offsetX: live?.dataset.keyframes ? parseFloat(live.style.left) / 100 * canvas.width - layer.x : 0,
      offsetY: live?.dataset.keyframes ? parseFloat(live.style.top) / 100 * canvas.height - layer.y : 0,
      handle: handle?.dataset.resizeHandle || 'move',
      start: { x: layer.x, y: layer.y, width: layer.width, height: layer.height },
      before: geometrySnapshot(form),
      rotation: layer.rotation || 0,
      origin: svgPoint(surface, event.clientX, event.clientY),
      canvas,
    };
    surface.setPointerCapture?.(event.pointerId);
    event.preventDefault();
  };

  const onPointerMove = (event) => {
    if (!drag) return;
    const surface = svg();
    if (!surface) return;
    const point = svgPoint(surface, event.clientX, event.clientY);
    const geometry = geometryFromDrag(drag.start, { x: point.x - drag.origin.x, y: point.y - drag.origin.y }, drag.handle);
    writeGeometry(drag.form, geometry, drag.canvas);
    geometry.x += drag.offsetX;
    geometry.y += drag.offsetY;
    const live = workspace.querySelector(`[data-live-overlay][data-overlay-id="${cssEscape(drag.id)}"]`);
    applyLiveBox(live, geometry, drag.canvas);
    const group = surface.querySelector(`[data-canvas-layer="${cssEscape(drag.id)}"]`);
    if (!group) return;
    group.setAttribute('transform', `translate(${geometry.x} ${geometry.y}) rotate(${drag.rotation} ${geometry.width / 2} ${geometry.height / 2})`);
    const rect = group.querySelector('rect:not([data-resize-handle])');
    rect?.setAttribute('width', String(Math.max(geometry.width, 0)));
    rect?.setAttribute('height', String(Math.max(geometry.height, 0)));
    group.querySelectorAll('[data-resize-handle]').forEach((knob) => {
      const handle = knob.dataset.resizeHandle;
      knob.setAttribute('x', String(handle.includes('w') ? -8 : geometry.width - 8));
      knob.setAttribute('y', String(handle.includes('n') ? -8 : geometry.height - 8));
    });
  };

  const onPointerUp = () => {
    if (!drag) return;
    const current = drag;
    drag = null;
    const button = buttons().find((item) => item.dataset.layerId === current.id);
    if (button) {
      const geometry = readLayer(workspace, button, current.canvas);
      const patch = geometryFieldPatch(current.before, geometry, current.canvas);
      if (Object.keys(patch).length) {
        const { points, keyframes, effect } = current.form.elements;
        if (geometry.kind === 'polygon' && points) points.value = transformLayerPath(points.value, current.start, geometry);
        if (effect?.value && keyframes?.value) keyframes.value = transformLayerPath(keyframes.value, current.start, geometry, true);
        current.form.querySelector('[name="x_percent"]')?.dispatchEvent(new Event('input', { bubbles: true }));
      } else restoreGeometry(current.form, current.before);
    }
    render();
  };

  const onInput = (event) => {
    const form = event.target?.closest?.('[data-overlay-form]');
    if (!form || !workspace.contains(form)) return;
    const name = event.target?.name || '';
    if (!['text', 'font', 'font_size', 'color', 'background', 'x_percent', 'y_percent', 'width_percent', 'height_percent', 'opacity_percent', 'rotation', 'kind'].includes(name)) return;
    if (drag) return;
    const id = fieldValue(form, 'target_id');
    const button = buttons().find((item) => item.dataset.layerId === id);
    const canvas = readCanvas(workspace);
    if (button && ['text', 'font', 'font_size', 'color', 'background'].includes(name)) {
      const layer = readLayer(workspace, button, canvas);
      const live = workspace.querySelector(`[data-live-overlay][data-overlay-id="${cssEscape(id)}"]`);
      applyLiveText(live, layer, canvas);
      const label = button.querySelector('.stitch-layer-choice-main small');
      if (label) label.textContent = layer.text || label.textContent;
      return;
    }
    schedule();
  };

  const onLayerChange = ({ target }) => {
    if (!['kind', 'effect'].includes(target?.name) || !target.form?.matches('[data-overlay-form]')) return;
    normalizeLayerEffect(target.form.elements);
  };
  workspace.addEventListener('change', onLayerChange, true);
  workspace.addEventListener('click', onClick);
  workspace.addEventListener('pointerdown', onPointerDown);
  workspace.addEventListener('pointermove', onPointerMove);
  workspace.addEventListener('pointerup', onPointerUp);
  workspace.addEventListener('pointercancel', onPointerUp);
  workspace.addEventListener('input', onInput);
  const overlayNodes = '#stitch-overlay-editor, [data-live-overlays], [data-overlay-svg]';
  const observer = typeof MutationObserver === 'undefined' ? null : new MutationObserver((records) => {
    if (drag) return;
    if (records.some(({ target, addedNodes, removedNodes }) => target.closest?.(overlayNodes) ||
      [...addedNodes, ...removedNodes].some((node) => node.matches?.(overlayNodes) || node.querySelector?.(overlayNodes)))) schedule();
  });
  observer?.observe(workspace, { childList: true, subtree: true, attributeFilter: ['aria-pressed', 'hidden', 'class'], attributes: true });
  schedule();
  return () => {
    if (cleaned) return;
    cleaned = true;
    if (frame) window.cancelAnimationFrame(frame);
    observer?.disconnect();
    motionObserver?.disconnect();
    motionHandles.clear();
    workspace.removeEventListener('change', onLayerChange, true);
    workspace.removeEventListener('click', onClick);
    workspace.removeEventListener('pointerdown', onPointerDown);
    workspace.removeEventListener('pointermove', onPointerMove);
    workspace.removeEventListener('pointerup', onPointerUp);
    workspace.removeEventListener('pointercancel', onPointerUp);
    workspace.removeEventListener('input', onInput);
  };
}
