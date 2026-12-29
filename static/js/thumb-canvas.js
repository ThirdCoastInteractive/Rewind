(() => {
  const root = document.querySelector('[data-thumb-editor]');
  if (!root || !root.querySelector('[data-thumb-canvas]')) return;
  const bootedRoots = globalThis[Symbol.for('rewind.thumbnail.canvas.booted')] || new WeakSet();
  if (bootedRoots.has(root)) return;
  bootedRoots.add(root);
  globalThis[Symbol.for('rewind.thumbnail.canvas.booted')] = bootedRoots;
  let gesture = null;
  let pinch = null;
  let settleTimer = 0;
  let moveFrame = 0;
  let pendingMove = null;
  const pointers = new Map();
  const canvasNow = () => root.querySelector('[data-thumb-canvas]');
  const readOnly = () => root.dataset.readonly === 'true';
  const size = () => ({ w: Number(canvasNow()?.dataset.outputWidth) || 1280, h: Number(canvasNow()?.dataset.outputHeight) || 720 });
  const boxOf = (el) => {
    const a = (el.dataset.thumbBox || '0,0,0,0').split(',').map(Number);
    return { x: a[0] || 0, y: a[1] || 0, w: a[2] || 0, h: a[3] || 0 };
  };
  const textXYForBox = (el, box) => {
    const xy = (el.dataset.thumbXy || '0,0').split(',').map(Number);
    const anchor = el.dataset.thumbAnchor;
    const x = anchor === 'right' ? box.x + box.w : anchor === 'center' ? box.x + box.w / 2 : box.x;
    return [x, box.y, xy[0], xy[1]];
  };
  // Spec crops use [x0,y0,x1,y1] in the 1920x1080 source frame.
  const cropOf = (el) => {
    const a = (el.dataset.thumbCrop || '').split(',').map(Number);
    return a.length === 4 && a[2] > a[0] && a[3] > a[1] ? a : [0, 0, 1920, 1080];
  };
  const layerAt = (index) => canvasNow()?.querySelector(`[data-thumb-index="${Number(index)}"]`);
  const setBox = (el, box) => {
    const { w, h } = size();
    el.dataset.thumbBox = [box.x, box.y, box.w, box.h].map((n) => Number(n.toFixed(2))).join(',');
    el.style.left = `${box.x / w * 100}%`; el.style.top = `${box.y / h * 100}%`;
    el.style.width = `${box.w / w * 100}%`; el.style.height = `${box.h / h * 100}%`;
  };
  const setCrop = (el, crop) => {
    el.dataset.thumbCrop = crop.map((n) => Number(n.toFixed(2))).join(',');
    const img = el.querySelector('img');
    if (!img) return;
    const cw = Math.max(1, crop[2] - crop[0]), ch = Math.max(1, crop[3] - crop[1]);
    img.style.width = `${1920 / cw * 100}%`;
    img.style.height = `${1080 / ch * 100}%`;
    img.style.left = `${-crop[0] / cw * 100}%`;
    img.style.top = `${-crop[1] / ch * 100}%`;
  };
  const showGuides = (x, y, label = '') => {
    const guide = root.querySelector('[data-thumb-guides]'); if (!guide) return;
    const [vertical, horizontal] = guide.querySelectorAll('i'); const { w, h } = size();
    vertical.style.left = `${x / w * 100}%`; vertical.classList.toggle('is-visible', Number.isFinite(x));
    horizontal.style.top = `${y / h * 100}%`; horizontal.classList.toggle('is-visible', Number.isFinite(y));
    const labelEl = guide.querySelector('[data-snap-label]');
    if (labelEl.textContent !== label) labelEl.textContent = label;
    labelEl.classList.toggle('is-visible', !!label);
  };
  const clearGuides = () => showGuides(NaN, NaN);
  const snapBox = (box, el, disabled) => {
    if (disabled) { clearGuides(); return { box, x: NaN, y: NaN }; }
    const { w, h } = size();
    const tx = 8 * gesture.sx, ty = 8 * gesture.sy;
    const xs = [[w / 2, 'canvas centre'], [0, 'canvas edge'], [w, 'canvas edge']];
    const ys = [[h / 2, 'canvas centre'], [0, 'canvas edge'], [h, 'canvas edge']];
    if (root.dataset.thumbSize === 'short') { xs.push([950, 'safe-zone edge']); ys.push([154, 'safe-zone top'], [1440, 'safe-zone bottom']); }
    const fx = Number(el.dataset.faceX), fy = Number(el.dataset.faceY), fw = Number(el.dataset.faceWidth), fh = Number(el.dataset.faceHeight);
    if (fw > 0 && fh > 0) { xs.push([fx, 'face edge'], [fx + fw / 2, 'face centre'], [fx + fw, 'face edge']); ys.push([fy, 'face edge'], [fy + fh / 2, 'face centre'], [fy + fh, 'face edge']); }
    for (const other of canvasNow().querySelectorAll('[data-thumb-layer]')) {
      if (other === el) continue; const b = boxOf(other);
      xs.push([b.x, 'layer edge'], [b.x + b.w / 2, 'layer centre'], [b.x + b.w, 'layer edge']);
      ys.push([b.y, 'layer edge'], [b.y + b.h / 2, 'layer centre'], [b.y + b.h, 'layer edge']);
    }
    let snapX = NaN, snapY = NaN, label = '';
    for (const x of [box.x, box.x + box.w / 2, box.x + box.w]) { const hit = xs.find(([target]) => Math.abs(x - target) <= tx); if (hit) { box.x += hit[0] - x; snapX = hit[0]; label = `snap: ${hit[1]}`; break; } }
    for (const y of [box.y, box.y + box.h / 2, box.y + box.h]) { const hit = ys.find(([target]) => Math.abs(y - target) <= ty); if (hit) { box.y += hit[0] - y; snapY = hit[0]; label ||= `snap: ${hit[1]}`; break; } }
    showGuides(snapX, snapY, label); return { box, x: snapX, y: snapY };
  };
  const commit = (el, patch, expectedRev) => {
    if (readOnly() || !el?.isConnected) return;
    patch.rev = expectedRev ?? (Number(canvasNow()?.dataset.rev) || Number(root.dataset.rev) || 1);
    patch.index = Number(el.dataset.thumbIndex);
    el.dispatchEvent(new CustomEvent('thumb-patch', { bubbles: true, detail: patch }));
  };
  const debounce = (el, patch) => {
    clearTimeout(settleTimer);
    const rev = Number(canvasNow()?.dataset.rev) || Number(root.dataset.rev) || 1;
    settleTimer = setTimeout(() => {
      // A server morph means this transient geometry was based on an older spec.
      // Never stamp that stale edit with the newly morphed revision.
      const currentRev = Number(canvasNow()?.dataset.rev) || Number(root.dataset.rev) || 1;
      if (currentRev === rev) commit(el, patch, rev);
    }, 300);
  };
  const select = (el) => {
    if (el.classList.contains('is-selected')) return;
    root.querySelectorAll('[data-thumb-layer]').forEach((node) => node.classList.toggle('is-selected', node === el));
    root.querySelectorAll('[data-thumb-select-layer]').forEach((node) => node.classList.toggle('is-selected', Number(node.dataset.thumbSelectLayer) === Number(el.dataset.thumbIndex)));
    root.dataset.selectedLayer = el.dataset.thumbIndex; el.focus({ preventScroll: true });
    root.dispatchEvent(new CustomEvent('thumb-select', { detail: { index: Number(el.dataset.thumbIndex) } }));
  };
  const point = (event) => ({ x: event.clientX, y: event.clientY });
  const finishText = (text, cancel) => {
    if (!text?.classList.contains('is-editing')) return;
    const el = text.closest('[data-thumb-layer]');
    if (text.__thumbKeyHandler) text.removeEventListener('keydown', text.__thumbKeyHandler);
    // Remove the editing marker before disabling contenteditable; Chromium may
    // synchronously dispatch focusout when the editable host is disabled.
    text.classList.remove('is-editing'); text.contentEditable = 'false';
    if (cancel) { text.textContent = text.dataset.thumbWords || ''; return; }
    text.dataset.thumbWords = text.textContent;
    if (!readOnly()) commit(el, { words: [[text.textContent, null]], maxw: Math.round(boxOf(el).w) });
  };

  // Events are delegated from the persistent editor root because Datastar morphs #thumb-canvas.
  root.addEventListener('pointerdown', (event) => {
    if (readOnly()) return;
    const el = event.target.closest('[data-thumb-layer]'); if (!el || !canvasNow()?.contains(el)) return;
    pointers.set(event.pointerId, point(event));
    if (gesture?.el === el && gesture.cropMode && event.pointerType === 'touch' && pointers.size >= 2) {
      const pts = [...pointers.values()]; pinch = { el, crop: cropOf(el), distance: Math.hypot(pts[1].x - pts[0].x, pts[1].y - pts[0].y) || 1 };
      el.setPointerCapture?.(event.pointerId); event.preventDefault(); return;
    }
    const { w, h } = size(), rect = canvasNow().getBoundingClientRect(); select(el); el.setPointerCapture?.(event.pointerId);
    const handle = event.target.closest('[data-thumb-handle]')?.dataset.thumbHandle || '';
    const cropMode = !!event.target.closest('[data-thumb-crop-handle]');
    const originalBox = boxOf(el), text = el.querySelector('[data-thumb-text]');
    const fontSize = Number(text?.dataset.fontSize) || parseFloat(text?.style.fontSize) || 1;
    gesture = { el, pointerId: event.pointerId, start: point(event), box: originalBox, crop: cropOf(el), handle, cropMode, sx: w / rect.width, sy: h / rect.height, fontSize, moved: false };
    if (cropMode) el.classList.add('is-cropping');
    if (!event.target.closest('[data-thumb-text]')) event.preventDefault();
  });
  const drawMove = (event) => {
    if (pinch && pointers.size >= 2) {
      const pts = [...pointers.values()], distance = Math.hypot(pts[1].x - pts[0].x, pts[1].y - pts[0].y) || 1;
      const c = pinch.crop, cx = (c[0] + c[2]) / 2, cy = (c[1] + c[3]) / 2, factor = pinch.distance / distance;
      const cw = Math.max(120, Math.min(1920, (c[2] - c[0]) * factor)), ch = Math.max(68, Math.min(1080, (c[3] - c[1]) * factor));
      const next = [Math.max(0, Math.min(1920 - cw, cx - cw / 2)), Math.max(0, Math.min(1080 - ch, cy - ch / 2)), 0, 0]; next[2] = next[0] + cw; next[3] = next[1] + ch;
      setCrop(pinch.el, next); pinch.nextCrop = next; return;
    }
    if (!gesture || gesture.pointerId !== event.pointerId) return;
    const dx = (event.clientX - gesture.start.x) * gesture.sx, dy = (event.clientY - gesture.start.y) * gesture.sy;
    if (Math.abs(dx) + Math.abs(dy) > 1) gesture.moved = true;
    if (gesture.cropMode) {
      const c = [...gesture.crop], cw = c[2] - c[0], ch = c[3] - c[1];
      c[0] -= dx * cw / Math.max(1, gesture.box.w); c[2] -= dx * cw / Math.max(1, gesture.box.w);
      c[1] -= dy * ch / Math.max(1, gesture.box.h); c[3] -= dy * ch / Math.max(1, gesture.box.h);
      if (c[0] < 0) { c[2] -= c[0]; c[0] = 0; } if (c[2] > 1920) { c[0] -= c[2] - 1920; c[2] = 1920; }
      if (c[1] < 0) { c[3] -= c[1]; c[1] = 0; } if (c[3] > 1080) { c[1] -= c[3] - 1080; c[3] = 1080; }
      setCrop(gesture.el, c); gesture.nextCrop = c; return;
    }
    const b = { ...gesture.box };
    if (gesture.handle.includes('w')) { b.x += dx; b.w -= dx; } if (gesture.handle.includes('e')) b.w += dx;
    if (gesture.handle.includes('n')) { b.y += dy; b.h -= dy; } if (gesture.handle.includes('s')) b.h += dy;
    if (gesture.handle && event.shiftKey && gesture.box.w > 0 && gesture.box.h > 0) {
      const ratio = gesture.box.w / gesture.box.h; if (Math.abs(dx) > Math.abs(dy)) b.h = b.w / ratio; else b.w = b.h * ratio;
    } else if (!gesture.handle) { b.x += dx; b.y += dy; }
    const snapped = snapBox(b, gesture.el, event.altKey); setBox(gesture.el, snapped.box); gesture.nextBox = snapped.box;
  };
  const flushMove = () => {
    if (moveFrame) cancelAnimationFrame(moveFrame);
    moveFrame = 0;
    const event = pendingMove;
    pendingMove = null;
    if (event) drawMove(event);
  };
  root.addEventListener('pointermove', (event) => {
    if (!pointers.has(event.pointerId)) return;
    pointers.set(event.pointerId, point(event));
    if (!pinch && gesture?.pointerId !== event.pointerId) return;
    pendingMove = event;
    if (!moveFrame) moveFrame = requestAnimationFrame(flushMove);
  });
  const finish = (event) => {
    flushMove();
    if (event) pointers.delete(event.pointerId);
    if (pinch && pointers.size < 2) { const p = pinch; pinch = null; if (p.nextCrop) debounce(p.el, { crop: p.nextCrop }); gesture = null; return; }
    if (!gesture || (event && gesture.pointerId !== event.pointerId)) return;
    const g = gesture; gesture = null; g.el.classList.remove('is-cropping'); clearGuides(); if (!g.moved) return;
    if (g.cropMode) debounce(g.el, { crop: g.nextCrop || cropOf(g.el) });
    else if (g.el.dataset.thumbType === 'text' && g.handle) { const [x,y] = textXYForBox(g.el,g.nextBox); debounce(g.el, { xy:[x,y], size: Math.max(1, Math.round(g.fontSize * Math.sqrt((g.nextBox.w * g.nextBox.h) / Math.max(1, g.box.w * g.box.h)))), maxw: Math.round(g.nextBox.w) }); }
    else if (g.el.dataset.thumbType === 'text') { const [x,y] = textXYForBox(g.el,g.nextBox); debounce(g.el, { xy: [x,y] }); }
    else debounce(g.el, { box: [g.nextBox.x, g.nextBox.y, g.nextBox.w, g.nextBox.h] });
  };
  const cancel = (event) => {
    if (moveFrame) cancelAnimationFrame(moveFrame);
    moveFrame = 0;
    pendingMove = null;
    if (event) pointers.delete(event.pointerId);
    if (pinch) {
      setCrop(pinch.el, pinch.crop); pinch = null;
      if (gesture?.el) { setBox(gesture.el, gesture.box); setCrop(gesture.el, gesture.crop); gesture.el.classList.remove('is-cropping'); }
      gesture = null; clearGuides(); clearTimeout(settleTimer); return;
    }
    if (!gesture || (event && gesture.pointerId !== event.pointerId)) return;
    const g = gesture; gesture = null;
    setBox(g.el, g.box); setCrop(g.el, g.crop); g.el.classList.remove('is-cropping');
    clearGuides(); clearTimeout(settleTimer);
  };
  root.addEventListener('pointerup', finish); root.addEventListener('pointercancel', cancel);
  root.addEventListener('wheel', (event) => {
    if (readOnly()) return; const el = event.target.closest('[data-thumb-layer]'); if (!el || !el.classList.contains('is-selected')) return;
    const c = cropOf(el), factor = event.deltaY < 0 ? .92 : 1.08, cx = (c[0] + c[2]) / 2, cy = (c[1] + c[3]) / 2;
    const cw = Math.max(120, Math.min(1920, (c[2] - c[0]) * factor)), ch = Math.max(68, Math.min(1080, (c[3] - c[1]) * factor));
    const next = [Math.max(0, Math.min(1920 - cw, cx - cw / 2)), Math.max(0, Math.min(1080 - ch, cy - ch / 2)), 0, 0]; next[2] = next[0] + cw; next[3] = next[1] + ch;
    setCrop(el, next); debounce(el, { crop: next }); event.preventDefault();
  }, { passive: false });
  root.addEventListener('dblclick', (event) => {
    if (readOnly()) return; const text = event.target.closest('[data-thumb-text]'); if (!text) return;
    text.contentEditable = 'true'; text.classList.add('is-editing'); text.focus();
    text.__thumbKeyHandler = (keyEvent) => {
      if (keyEvent.key === 'Escape') { keyEvent.preventDefault(); keyEvent.stopPropagation(); finishText(text, true); }
      if (keyEvent.key === 'Enter') { keyEvent.preventDefault(); keyEvent.stopPropagation(); finishText(text, false); }
    };
    text.addEventListener('keydown', text.__thumbKeyHandler);
    const range = document.createRange(); range.selectNodeContents(text); const selection = window.getSelection(); selection.removeAllRanges(); selection.addRange(range);
  });
  root.addEventListener('keydown', (event) => {
    const text = event.target.closest('[data-thumb-text]');
    if (text?.isContentEditable) {
      if (event.key === 'Enter') { event.preventDefault(); finishText(text, false); }
      if (event.key === 'Escape') { event.preventDefault(); finishText(text, true); }
      return;
    }
    if (readOnly()) return; const el = event.target.closest('[data-thumb-layer]') || canvasNow()?.querySelector('[data-thumb-layer].is-selected'); if (!el) return;
    const delta = event.shiftKey ? 10 : 1, b = boxOf(el); let handled = true;
    if (event.key === 'ArrowLeft') b.x -= delta; else if (event.key === 'ArrowRight') b.x += delta; else if (event.key === 'ArrowUp') b.y -= delta; else if (event.key === 'ArrowDown') b.y += delta;
    else if (event.key === 'Delete' || event.key === 'Backspace') root.querySelector(`[data-thumb-select-layer="${el.dataset.thumbIndex}"] [data-thumb-delete]`)?.click();
    else if (event.key === '[') root.querySelector(`[data-thumb-select-layer="${el.dataset.thumbIndex}"] [data-thumb-move="up"]`)?.click(); else if (event.key === ']') root.querySelector(`[data-thumb-select-layer="${el.dataset.thumbIndex}"] [data-thumb-move="down"]`)?.click(); else handled = false;
    if (handled) { event.preventDefault(); if (event.key.startsWith('Arrow')) { setBox(el, b); debounce(el, { box: [b.x, b.y, b.w, b.h] }); } }
  });
  root.addEventListener('focusout', (event) => {
    const text = event.target.closest('[data-thumb-text]'); if (!text?.classList.contains('is-editing')) return;
    finishText(text, false);
  });
  root.addEventListener('input', (event) => {
    if (!event.target.matches('[data-thumb-scrub]')) return;
    const t = Number(event.target.value) || 0, out = root.querySelector('[data-thumb-time]'); if (out) out.textContent = `${String(Math.floor(t / 60)).padStart(2, '0')}:${String(Math.floor(t % 60)).padStart(2, '0')}`;
    const el = canvasNow()?.querySelector('[data-thumb-layer].is-selected'); if (el) debounce(el, { t });
  });
  root.addEventListener('change', (event) => {
    const input = event.target.closest('[data-thumb-precise]'); if (!input || readOnly()) return;
    const el = layerAt(input.closest('[data-precise-index]').dataset.preciseIndex); if (!el) return;
    const key = input.dataset.thumbPrecise, value = Number(input.value); let patch;
    if (['t', 'size', 'maxw', 'outline'].includes(key)) patch = { [key]: value };
    else if (key.startsWith('crop_')) { const crop = cropOf(el); const dim = key === 'crop_x' ? 0 : 1; crop[dim] = value; patch = { crop }; setCrop(el, crop); }
    else { const box = boxOf(el); box[{ x: 'x', y: 'y', w: 'w', h: 'h' }[key]] = value; patch = { box: [box.x, box.y, box.w, box.h] }; setBox(el, box); }
    commit(el, patch);
  });
  root.addEventListener('click', (event) => {
    const canvasLayer = event.target.closest('[data-thumb-layer]');
    if (canvasLayer && !event.target.closest('[data-thumb-handle],[data-thumb-crop-handle]')) {
      select(canvasLayer);
    }
    const row = event.target.closest('.thumb-layer-select')?.closest('[data-thumb-select-layer]'); if (row) {
      const el = layerAt(row.dataset.thumbSelectLayer); if (el) select(el);
    }
    const tile = event.target.closest('[data-thumb-suggest]'); if (tile && !readOnly()) {
      const el = canvasNow()?.querySelector('[data-thumb-layer].is-selected'); if (el) commit(el, { t: Number(tile.dataset.time), video: tile.dataset.video || '' });
    }
  });
  root.addEventListener('change', async (event) => {
    const input = event.target.closest('[data-thumb-library-file]');
    if (!input?.files?.[0] || readOnly()) return;
    const file = input.files[0];
    const note = root.querySelector('[data-thumb-library-note]');
    const kind = root.querySelector('[data-thumb-library-kind]')?.value || 'clipart';
    const fail = (text) => { if (note) note.textContent = text; };
    try {
      const created = await fetch('/api/library/uploads', { method: 'POST', credentials: 'same-origin' });
      const start = await created.json().catch(() => ({}));
      if (!created.ok || !start.put_url) { fail(start.message || 'library upload was refused'); return; }
      const put = new URL(start.put_url, window.location.origin);
      put.searchParams.set('kind', kind);
      put.searchParams.set('title', file.name.replace(/\.png$/i, ''));
      const saved = await fetch(put, { method: 'POST', credentials: 'same-origin', headers: { 'Content-Type': file.type || 'image/png' }, body: file });
      if (!saved.ok) {
        const body = await saved.json().catch(() => ({}));
        fail(body.message || 'library upload was refused');
        return;
      }
      window.location.reload();
    } catch {
      fail('library upload was refused');
    } finally {
      input.value = '';
    }
  });
})();
