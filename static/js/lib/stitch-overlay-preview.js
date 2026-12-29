// Keep an overlay's font local to the player. A missing catalog font must
// never replace the application's own face of the same name.
const fonts = new Map();

async function loadFont(family) {
  const alias = 'RewindOverlay' + fonts.size;
  const endpoint = '/api/stitch/overlay-font?family=' + encodeURIComponent(family);
  const face = new FontFace(alias, 'url("' + endpoint + '")');
  await face.load();
  document.fonts.add(face);
  // libass sizes glyphs by ascent + descent, whereas CSS uses the em square.
  const ctx = document.createElement('canvas').getContext('2d');
  ctx.font = '100px ' + alias;
  const m = ctx.measureText('Hg');
  const height = m.fontBoundingBoxAscent + m.fontBoundingBoxDescent;
  const scale = height > 0 ? 100 / height : .84;
  return { alias, scale };
}

export function prepareOverlay(el, projectID) {
  const img = el.querySelector?.('img[data-overlay-asset]');
  if (img?.dataset?.overlayAsset && projectID) {
    const url = '/api/stitch/projects/' + encodeURIComponent(projectID) + '/assets/' + encodeURIComponent(img.dataset.overlayAsset);
    if (img.getAttribute('src') !== url) img.setAttribute('src', url);
  }
  const family = el.dataset.overlayFont?.trim();
  if (!family || typeof FontFace === 'undefined' || !document.fonts) return;
  if (!fonts.has(family)) {
    fonts.set(family, loadFont(family).catch(() => null));
  }
  fonts.get(family).then(font => {
    // A live edit may have replaced the text or selected a different face.
    if (!font || el.dataset.overlayFont?.trim() !== family) return;
    el.style.setProperty('--overlay-face', font.alias);
    el.style.setProperty('--overlay-font-scale', String(font.scale));
    el.style.setProperty('--overlay-line-height', String(1 / font.scale));
  });
}

// A reviewer can compare a paused frame with the actual export renderer.
// Never let a late response cover a new playhead position or a new project.
export function attachRenderedFrame(stage, player) {
  const button = stage.querySelector('[data-review-frame]');
  const result = stage.querySelector('[data-frame-preview-result]');
  const image = result?.querySelector('[data-frame-preview-image]');
  const root = stage.querySelector('[data-live-preview]');
  if (!button || !image || !root || !stage.dataset.projectId) return () => {};
  const message = stage.querySelector('[data-review-playback-error]');
  let pending, url, time;
  const clear = () => {
    pending?.abort();
    pending = null;
    time = null;
    result.hidden = true;
    image.removeAttribute('src');
    if (url) URL.revokeObjectURL(url);
    url = null;
    button.removeAttribute('aria-busy');
    button.textContent = 'Render frame';
  };
  const toggle = async () => {
    if (pending || url) return clear();
    player.pause();
    time = player.currentTime;
    const revision = Number(root.dataset.timelineRevision);
    const request = pending = new AbortController();
    button.setAttribute('aria-busy', 'true');
    button.textContent = 'Cancel render';
    if (message) message.textContent = '';
    try {
      const response = await fetch('/api/stitch/projects/' + encodeURIComponent(stage.dataset.projectId) + '/frames', {
        method: 'POST', credentials: 'same-origin', signal: request.signal,
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ revision, frame_time_us: Math.max(0, Math.min(Math.round(time * 1e6), Number(root.dataset.durationUs) - 1)), quality: 'high', format: 'png' }),
      });
      if (!response.ok || !response.headers.get('content-type')?.startsWith('image/')) throw new Error('Render failed');
      const blob = await response.blob();
      if (pending !== request) return;
      if (revision !== Number(root.dataset.timelineRevision) || time !== player.currentTime || !stage.isConnected) return clear();
      pending = null;
      url = URL.createObjectURL(blob);
      image.src = url;
      result.hidden = false;
      button.removeAttribute('aria-busy');
      button.textContent = 'Back to live preview';
    } catch {
      if (pending !== request) return;
      clear();
      if (message) message.textContent = 'Could not render this frame. Live preview is still available.';
    }
  };
  button.addEventListener('click', toggle);
  player.on('play', clear).on('timeupdate', () => {
    if (time !== null && time !== player.currentTime) clear();
  });
  return () => {
    button.removeEventListener('click', toggle);
    clear();
  };
}
