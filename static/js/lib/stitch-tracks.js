import { settleMediaTime } from './stitch-live-playback.js';

const DEFAULT_BANDS = [
  { type: 'lowshelf', freq: 80, q: 0.707 },
  { type: 'peaking', freq: 160, q: 1 },
  { type: 'peaking', freq: 320, q: 1 },
  { type: 'peaking', freq: 640, q: 1 },
  { type: 'peaking', freq: 1280, q: 1 },
  { type: 'peaking', freq: 2560, q: 1 },
  { type: 'peaking', freq: 5120, q: 1 },
  { type: 'highshelf', freq: 10240, q: 0.707 },
];

function readJSON(raw, fallback) {
  if (!raw) return fallback;
  try {
    const value = JSON.parse(raw);
    return value ?? fallback;
  } catch (_) {
    return fallback;
  }
}

function bend(t, curve) {
  if (t <= 0) return 0;
  if (t >= 1) return 1;
  if (Math.abs(curve) < 1e-4) return t;
  if (curve > 0) return 1 - (1 - t) ** (1 + curve * 3);
  return t ** (1 + (-curve) * 3);
}

function envelopeDB(points, atUS, fallback) {
  if (!points?.length) return fallback;
  if (atUS <= points[0].time_us) return points[0].value;
  const last = points[points.length - 1];
  if (atUS >= last.time_us) return last.value;
  for (let i = 0; i < points.length - 1; i += 1) {
    const a = points[i];
    const b = points[i + 1];
    if (atUS < a.time_us || atUS > b.time_us) continue;
    const span = b.time_us - a.time_us;
    if (span <= 0) return b.value;
    const u = bend((atUS - a.time_us) / span, a.curve || 0);
    return a.value + (b.value - a.value) * u;
  }
  return fallback;
}

function rangeFor(parameter) {
  return String(parameter || '').startsWith('eq:') ? { min: -24, max: 24 } : { min: -60, max: 24 };
}

function valueToY(value, min, max) {
  if (max <= min) return 50;
  return Math.max(0, Math.min(100, ((max - value) / (max - min)) * 100));
}

function yToValue(y, min, max) {
  return max - (y / 100) * (max - min);
}

function pointsFor(clip, parameter) {
  if (!String(parameter).startsWith('eq:')) return readJSON(clip.dataset.volume, []);
  const eq = readJSON(clip.dataset.eq, null);
  const band = eq?.bands?.[Number(parameter.slice(3))];
  return band?.gain || [];
}

function svgPath(points, duration, fallback, min, max) {
  const samples = [];
  const push = (at, value) => samples.push({ at, value });
  if (!points.length) {
    push(0, fallback);
    push(duration, fallback);
  } else {
    push(0, envelopeDB(points, 0, fallback));
    for (let i = 0; i < points.length - 1; i += 1) {
      const a = points[i];
      const b = points[i + 1];
      const steps = Math.abs(a.curve || 0) < 1e-4 ? 1 : 8;
      push(a.time_us, a.value);
      const span = b.time_us - a.time_us;
      for (let n = 1; n < steps; n += 1) push(a.time_us + (span * n) / steps, envelopeDB(points, a.time_us + (span * n) / steps, fallback));
    }
    const last = points[points.length - 1];
    push(last.time_us, last.value);
    push(duration, envelopeDB(points, duration, fallback));
  }
  return samples.map((sample, index) => {
    const x = (sample.at * 1000) / Math.max(1, duration);
    const y = valueToY(sample.value, min, max);
    return `${index === 0 ? 'M' : 'L'}${x.toFixed(2)} ${y.toFixed(2)}`;
  }).join('');
}

function redrawClip(clip, parameter) {
  const duration = Number(clip.dataset.durationUs || 1);
  const { min, max } = rangeFor(parameter);
  const path = clip.querySelector('[data-envelope-path]');
  const unity = clip.querySelector('[data-envelope-unity]');
  if (path) path.setAttribute('d', svgPath(pointsFor(clip, parameter), duration, 0, min, max));
  if (unity) {
    const y = valueToY(0, min, max).toFixed(2);
    unity.setAttribute('y1', y);
    unity.setAttribute('y2', y);
  }
}

function inverseBend(t, target) {
  let lo = -1;
  let hi = 1;
  for (let i = 0; i < 12; i += 1) {
    const mid = (lo + hi) / 2;
    if (bend(t, mid) < target) lo = mid;
    else hi = mid;
  }
  return Math.max(-1, Math.min(1, (lo + hi) / 2));
}

function viewPoint(svg, event) {
  const rect = svg.getBoundingClientRect();
  return {
    x: ((event.clientX - rect.left) / Math.max(1, rect.width)) * 1000,
    y: ((event.clientY - rect.top) / Math.max(1, rect.height)) * 100,
  };
}

function nearestPoint(points, duration, x, y, min, max) {
  let best = -1;
  let bestDistance = 18;
  points.forEach((point, index) => {
    const px = (point.time_us / Math.max(1, duration)) * 1000;
    const py = valueToY(point.value, min, max);
    const distance = Math.hypot(px - x, (py - y) * 1.4);
    if (distance < bestDistance) {
      best = index;
      bestDistance = distance;
    }
  });
  return best;
}

function nudgeTime(points, index, time, duration) {
  let next = Math.max(0, Math.min(duration, Math.round(time)));
  const taken = new Set(points.filter((_, i) => i !== index).map((point) => point.time_us));
  while (taken.has(next) && next < duration) next += 1;
  while (taken.has(next) && next > 0) next -= 1;
  return next;
}

export function initStitchTracks(workspace, player, submitCommand) {
  if (!workspace || typeof submitCommand !== 'function') return () => {};
  const selected = new Map();
  let drag = null;
  let audioContext = null;
  let master = null;
  let media = [];
  let mediaKey = '';

  const parameterOf = (track) => selected.get(track?.dataset.trackId) || track?.querySelector('[data-mix-parameter]')?.value || 'volume';

  const redraw = () => workspace.querySelectorAll('[data-track-clip]').forEach((clip) => {
    redrawClip(clip, parameterOf(clip.closest('[data-mix-track]')));
  });

  const placeTrack = (event) => {
    const button = event.target.closest?.('[data-place-track]');
    if (!button || !workspace.contains(button)) return;
    const kind = button.dataset.placeTrack || 'audio';
    const track = workspace.querySelector(`[data-mix-track].is-selected[data-kind="${kind}"]`) || workspace.querySelector(`[data-mix-track][data-kind="${kind}"]`);
    const field = button.form?.querySelector('[name="track_id"]');
    if (field) field.value = track?.dataset.trackId || '';
  };

  const onClick = (event) => {
    placeTrack(event);
    const add = event.target.closest?.('[data-add-track]');
    if (add && workspace.contains(add)) {
      event.preventDefault();
      submitCommand({ action: 'add_track', extra: { kind: add.dataset.addTrack || 'audio' } });
      return;
    }
    const mute = event.target.closest?.('[data-mix-mute]');
    const solo = event.target.closest?.('[data-mix-solo]');
    const remove = event.target.closest?.('[data-mix-remove]');
    const track = event.target.closest?.('[data-mix-track]');
    if (!track || !workspace.contains(track)) return;
    if (mute || solo || remove) {
      event.preventDefault();
      event.stopPropagation();
      if (remove) submitCommand({ action: 'remove_track', target: track.dataset.trackId });
      else if (mute) submitCommand({ action: 'set_track', target: track.dataset.trackId, extra: { mute: mute.getAttribute('aria-pressed') === 'true' ? 'false' : 'true' } });
      else submitCommand({ action: 'set_track', target: track.dataset.trackId, extra: { solo: solo.getAttribute('aria-pressed') === 'true' ? 'false' : 'true' } });
      return;
    }
    if (event.target.closest('select, option, button')) return;
    workspace.querySelectorAll('[data-mix-track].is-selected').forEach((node) => node.classList.remove('is-selected'));
    track.classList.add('is-selected');
  };

  const onChange = (event) => {
    const select = event.target.closest?.('[data-mix-parameter]');
    const track = select?.closest('[data-mix-track]');
    if (!track) return;
    selected.set(track.dataset.trackId, select.value);
    track.querySelectorAll('[data-track-clip]').forEach((clip) => redrawClip(clip, select.value));
  };

  const onPointerDown = (event) => {
    const svg = event.target.closest?.('.timeline-envelope');
    const clip = svg?.closest('[data-track-clip]');
    if (!clip || event.button !== 0 || event.detail > 1 || workspace.dataset.readonly === 'true') return;
    event.preventDefault();
    event.stopPropagation();
    const track = clip.closest('[data-mix-track]');
    const parameter = parameterOf(track);
    const duration = Number(clip.dataset.durationUs || 1);
    const { min, max } = rangeFor(parameter);
    const points = pointsFor(clip, parameter).map((point) => ({ ...point }));
    const { x, y } = viewPoint(svg, event);
    const index = nearestPoint(points, duration, x, y, min, max);
    if (event.altKey && index >= 0) {
      points.splice(index, 1);
      commit(clip, parameter, points);
      return;
    }
    drag = { clip, parameter, points, duration, min, max, index, mode: index >= 0 ? 'point' : 'bend', pointerId: event.pointerId };
    svg.setPointerCapture?.(event.pointerId);
  };

  const onPointerMove = (event) => {
    if (!drag || event.pointerId !== drag.pointerId) return;
    const svg = drag.clip.querySelector('.timeline-envelope');
    const { x, y } = viewPoint(svg, event);
    const time = (x / 1000) * drag.duration;
    const value = Math.max(drag.min, Math.min(drag.max, yToValue(y, drag.min, drag.max)));
    if (drag.mode === 'point' && drag.index >= 0) {
      drag.points[drag.index].time_us = nudgeTime(drag.points, drag.index, time, drag.duration);
      drag.points[drag.index].value = value;
      drag.points.sort((a, b) => a.time_us - b.time_us);
    } else {
      const span = drag.points.findIndex((point, index) => index < drag.points.length - 1 && time >= point.time_us && time <= drag.points[index + 1].time_us);
      if (span >= 0) {
        const a = drag.points[span];
        const b = drag.points[span + 1];
        const fraction = (time - a.time_us) / Math.max(1, b.time_us - a.time_us);
        if (Math.abs(b.value - a.value) > 0.01 && fraction > 0.02 && fraction < 0.98) {
          const target = Math.max(0, Math.min(1, (value - a.value) / (b.value - a.value)));
          a.curve = inverseBend(fraction, target);
        }
      }
    }
    const path = drag.clip.querySelector('[data-envelope-path]');
    if (path) path.setAttribute('d', svgPath(drag.points, drag.duration, 0, drag.min, drag.max));
  };

  const commit = (clip, parameter, points) => {
    if (!points.length && !pointsFor(clip, parameter).length) return;
    const encoded = JSON.stringify(points.map((point) => ({ time_us: Math.round(point.time_us), value: Number(point.value.toFixed(3)), curve: Number((point.curve || 0).toFixed(3)) })));
    if (parameter === 'volume' || !parameter) clip.dataset.volume = encoded;
    submitCommand({ action: 'set_automation', target: clip.dataset.clipId, extra: { parameter: parameter || 'volume', automation: encoded } });
  };

  const onDoubleClick = (event) => {
    const svg = event.target.closest?.('.timeline-envelope');
    const clip = svg?.closest('[data-track-clip]');
    if (!clip || workspace.dataset.readonly === 'true') return;
    event.preventDefault();
    event.stopPropagation();
    const parameter = parameterOf(clip.closest('[data-mix-track]'));
    const duration = Number(clip.dataset.durationUs || 1);
    const { min, max } = rangeFor(parameter);
    const points = pointsFor(clip, parameter).map((point) => ({ ...point }));
    if (points.length >= 64) return;
    const { x, y } = viewPoint(svg, event);
    const time = nudgeTime(points, -1, (x / 1000) * duration, duration);
    points.push({ time_us: time, value: Math.max(min, Math.min(max, yToValue(y, min, max))), curve: 0 });
    points.sort((a, b) => a.time_us - b.time_us);
    commit(clip, parameter, points);
  };

  const finishDrag = (event) => {
    if (!drag || (event && event.pointerId !== drag.pointerId)) return;
    const { clip, parameter, points } = drag;
    drag = null;
    commit(clip, parameter, points);
  };

  const ensureContext = async () => {
    const AudioCtx = window.AudioContext || window.webkitAudioContext;
    if (!AudioCtx) return null;
    if (!audioContext) {
      audioContext = new AudioCtx();
      master = audioContext.createGain();
      master.connect(audioContext.destination);
    }
    if (audioContext.state === 'suspended') {
      try { await audioContext.resume(); } catch (_) { /* A later gesture can resume the graph. */ }
    }
    return audioContext;
  };

  const clipKey = () => [...workspace.querySelectorAll('[data-track-clip]')].map((clip) => [
    clip.dataset.clipId, clip.dataset.sourceUrl, clip.dataset.startUs, clip.dataset.durationUs, clip.dataset.sourceInUs,
    clip.dataset.volume, clip.dataset.eq, clip.dataset.audible, clip.dataset.shown, clip.dataset.gainDb,
    clip.dataset.opacity, clip.dataset.x, clip.dataset.y, clip.dataset.width, clip.dataset.height,
    clip.closest('[data-mix-track]')?.dataset.gainDb,
  ].join('|')).join('\n');

  const clearMedia = () => {
    media.forEach((item) => {
      item.media.pause();
      item.source?.disconnect();
      item.filters.forEach(filter => filter.disconnect());
      item.gain.disconnect();
      if (item.media.hasAttribute('src')) {
        item.media.removeAttribute('src');
        item.media.load();
      }
      item.media.remove();
    });
    media = [];
  };

  let bindToken = 0;
  const pictureDetached = () => media.some((item) => item.clip?.dataset?.shown === 'true' && !item.media.isConnected);
  const bindMedia = async () => {
    const key = clipKey();
    if (key === mediaKey && !pictureDetached()) return;
    const token = ++bindToken;
    mediaKey = key;
    clearMedia();
    await ensureContext();
    if (token !== bindToken) return;
    if (!audioContext) {
      mediaKey = '';
      return;
    }
    // The command stream replaces the preview after the timeline. Read the
    // canvas after that yield so the picture is not left on a detached node.
    const canvas = workspace.querySelector('[data-live-preview] .stitch-live-canvas');
    if (!canvas) {
      mediaKey = '';
      return;
    }
    workspace.querySelectorAll('[data-track-clip]').forEach((clip) => {
      const track = clip.closest('[data-mix-track]');
      const shown = clip.dataset.shown === 'true';
      const audible = clip.dataset.audible === 'true';
      if (!clip.dataset.sourceUrl || (!shown && !audible)) return;
      const element = document.createElement(shown ? 'video' : 'audio');
      element.crossOrigin = 'anonymous';
      element.preload = 'none';
      element.playsInline = true;
      if (shown) {
        element.hidden = true;
        element.className = 'stitch-live-track-video';
        element.muted = false;
        canvas.append(element);
      }
      let source;
      try { source = audioContext.createMediaElementSource(element); } catch (_) { return; }
      const filters = DEFAULT_BANDS.map(() => audioContext.createBiquadFilter());
      const gain = audioContext.createGain();
      gain.gain.value = 0;
      let node = source;
      filters.forEach((filter) => { node.connect(filter); node = filter; });
      node.connect(gain);
      gain.connect(master);
      media.push({ clip, media: element, source, filters, gain, track });
    });
  };

  const placeVideo = (item) => {
    const root = workspace.querySelector('[data-live-preview]');
    const width = Number(root?.dataset.canvasWidth || 0);
    const height = Number(root?.dataset.canvasHeight || 0);
    const boxW = Number(item.clip.dataset.width || 0);
    const boxH = Number(item.clip.dataset.height || 0);
    const element = item.media;
    if (!(boxW > 0 && boxH > 0 && width > 0 && height > 0)) {
      element.style.left = '0';
      element.style.top = '0';
      element.style.width = '100%';
      element.style.height = '100%';
      element.style.objectFit = 'cover';
    } else {
      element.style.left = `${(Number(item.clip.dataset.x || 0) / width) * 100}%`;
      element.style.top = `${(Number(item.clip.dataset.y || 0) / height) * 100}%`;
      element.style.width = `${(boxW / width) * 100}%`;
      element.style.height = `${(boxH / height) * 100}%`;
      element.style.objectFit = 'contain';
    }
    element.style.opacity = item.clip.dataset.opacity || '1';
  };

  const sync = (time = player?.currentTime || 0) => {
    const playing = Boolean(player?.playing && !player.buffering);
    const audibleVolume = !player || player.muted ? 0 : Number(player.volume ?? 1);
    const tUs = Math.round(time * 1e6);
    const projectGain = Number(workspace.querySelector('[data-timeline]')?.dataset.projectGainDb || 0);
    media.forEach((item) => {
      const start = Number(item.clip.dataset.startUs || 0);
      const end = Number(item.clip.dataset.endUs || 0);
      const inside = tUs >= start && tUs < end;
      const local = Math.max(0, tUs - start);
      const expected = Number(item.clip.dataset.sourceInUs || 0) / 1e6 + local / 1e6;
      const shown = item.clip.dataset.shown === 'true' && inside;
      // A long source can occupy an HTTP range connection for each inset. Only
      // attach a source near its cut and release it when the playhead moves away.
      const near = tUs < end && (inside || (player?.playing && tUs >= start - 1500000));
      if (near && !item.media.hasAttribute('src')) {
        item.media.preload = 'auto';
        item.media.src = item.clip.dataset.sourceUrl;
        item.media.currentTime = expected;
      } else if (!near && item.media.hasAttribute('src')) {
        item.media.pause();
        item.media.removeAttribute('src');
        item.media.load();
      }
      if (item.media.tagName === 'VIDEO') {
        item.media.hidden = !shown;
        if (shown) placeVideo(item);
      }
      if (!inside) {
        item.gain.gain.value = 0;
        if (!item.media.paused) item.media.pause();
        return;
      }
      settleMediaTime(item.media, expected, player?.playbackRate || 1);
      const rate = player?.playbackRate || 1;
      if (item.media.playbackRate !== rate) item.media.playbackRate = rate;
      const eq = readJSON(item.clip.dataset.eq, null);
      item.filters.forEach((filter, index) => {
        const band = eq?.bands?.[index] || {};
        const fallback = DEFAULT_BANDS[index];
        filter.type = band.type || fallback.type;
        filter.frequency.value = band.freq || fallback.freq;
        filter.Q.value = band.q || fallback.q;
        filter.gain.value = envelopeDB(band.gain || [], local, band.gain_db || 0);
      });
      const trackGain = Number(item.track?.dataset.gainDb || 0);
      const clipGain = Number(item.clip.dataset.gainDb || 0);
      const db = envelopeDB(readJSON(item.clip.dataset.volume, []), local, 0) + clipGain + trackGain + projectGain;
      const linear = (10 ** (db / 20)) * audibleVolume;
      item.gain.gain.value = item.clip.dataset.audible === 'true' && playing ? linear : 0;
      if (playing && item.media.paused) item.media.play().catch(() => {});
      if (!playing && !item.media.paused) item.media.pause();
    });
  };

  const queueBind = () => {
    if (pictureDetached()) mediaKey = '';
    if (clipKey() !== mediaKey || pictureDetached()) return bindMedia().then(() => sync(player?.currentTime || 0));
    return Promise.resolve();
  };

  const schedule = () => {
    queueBind();
    redraw();
  };

  workspace.addEventListener('click', onClick);
  workspace.addEventListener('change', onChange);
  workspace.addEventListener('pointerdown', onPointerDown);
  workspace.addEventListener('pointermove', onPointerMove);
  workspace.addEventListener('pointerup', finishDrag);
  workspace.addEventListener('pointercancel', finishDrag);
  workspace.addEventListener('dblclick', onDoubleClick);
  const stops = ['timeupdate', 'play', 'pause', 'buffering', 'volumechange', 'load'].map((name) => {
    const handler = (payload) => {
      if (name === 'play') {
        ensureContext();
        if (pictureDetached() || clipKey() !== mediaKey) {
          queueBind();
          return;
        }
      }
      sync(typeof payload === 'number' ? payload : player?.currentTime || 0);
    };
    player?.on(name, handler);
    return () => {};
  });
  // Saves replace #stitch-timeline and then #stitch-live-preview. Watch both
  // from the workspace so the preview graph follows the new nodes.
  const regionTouched = (record, selector) => {
    const root = workspace.querySelector(selector);
    if (!root) return false;
    if (record.target === root || root.contains(record.target)) return true;
    return [...record.addedNodes, ...record.removedNodes].some((node) => node === root || (node.nodeType === 1 && node.contains(root)));
  };
  const observer = typeof MutationObserver === 'undefined' ? null : new MutationObserver((records) => {
    if (records.some((record) => regionTouched(record, '[data-timeline]') || regionTouched(record, '[data-live-preview]'))) schedule();
  });
  if (observer) observer.observe(workspace, { childList: true, subtree: true });
  schedule();

  return () => {
    workspace.removeEventListener('click', onClick);
    workspace.removeEventListener('change', onChange);
    workspace.removeEventListener('pointerdown', onPointerDown);
    workspace.removeEventListener('pointermove', onPointerMove);
    workspace.removeEventListener('pointerup', finishDrag);
    workspace.removeEventListener('pointercancel', finishDrag);
    workspace.removeEventListener('dblclick', onDoubleClick);
    observer?.disconnect();
    clearMedia();
    audioContext?.close().catch(() => {});
    stops.forEach((stop) => stop());
  };
}
