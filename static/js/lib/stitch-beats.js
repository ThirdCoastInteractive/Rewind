import { visibleRangeUS } from './stitch-timeline.js';

const cache = new WeakMap();

export function readBeats(timeline) {
  const raw = timeline?.dataset?.beats;
  if (!raw) return [];
  const entry = cache.get(timeline);
  if (entry?.raw === raw) return entry.points;
  let points;
  try {
    points = JSON.parse(raw).filter(p => Array.isArray(p) && Number.isSafeInteger(p[0]) && p[0] >= 0)
      .sort((a, b) => a[0] - b[0]);
  } catch {
    points = [];
  }
  cache.set(timeline, { raw, points });
  return points;
}

export function snapBeatUS(points, atUS, durationUS, width, fps, frames, bypass = false) {
  if (bypass || !points.length || !(durationUS > 0 && width > 0)) return null;
  // Choose by the audio timestamp, then quantize only the final picture edge.
  const radius = Math.min(200000, 8 * durationUS / width);
  let best = null;
  for (const [time] of points) {
    if (time > durationUS || time > atUS + radius) break;
    const distance = Math.abs(time - atUS);
    if (distance <= radius && (best == null || distance < Math.abs(best - atUS))) best = time;
  }
  if (best == null || !frames) return best;
  return Math.min(durationUS, Math.round(Math.round(best * fps / 1e6) * 1e6 / fps));
}

export function paintBeats(content, timeline, options) {
  const points = readBeats(timeline);
  if (!points.length || !options.durationUS) return;
  const { startUS, endUS } = visibleRangeUS(options);
  let last = -Infinity;
  const fragment = content.ownerDocument.createDocumentFragment();
  for (const [time, down, bpm] of points) {
    if (time < startUS) continue;
    if (time > endUS) break;
    if (!down && (time - last) * options.scale < 4e6) continue;
    last = time;
    const tick = content.ownerDocument.createElement('i');
    tick.dataset.beatUs = String(time);
    tick.title = (down ? 'Downbeat' : 'Beat') + ' · ' + (time / 1e6).toFixed(3) + 's' +
      (bpm ? ' · ' + Number(bpm).toFixed(2) + ' BPM' : '');
    Object.assign(tick.style, {
      position: 'absolute', left: time / options.durationUS * 100 + '%', bottom: '0',
      background: down ? '#67e8f9' : '#94a3b8', height: down ? '9px' : '4px', width: down ? '2px' : '1px',
    });
    fragment.append(tick);
  }
  content.append(fragment);
}

export function initBeatGrid(workspace, snapInput, atUS, submitCommand) {
  const label = snapInput?.closest('label');
  if (!label) return () => false;
  const doc = workspace.ownerDocument;
  const toggle = doc.createElement('input');
  toggle.type = 'checkbox';
  toggle.dataset.snapBeats = '';
  const snapLabel = doc.createElement('label');
  snapLabel.title = 'Snap ruler clicks, trim handles and text moves to nearby beats. Hold Alt to bypass.';
  snapLabel.append(toggle, ' Snap to beats');
  label.after(snapLabel);
  const dialog = workspace.querySelector('[data-beat-dialog]');
  if (!dialog) return () => toggle.checked;
  const open = doc.createElement('button');
  open.type = 'button';
  open.textContent = 'Edit beat grid…';
  open.setAttribute('aria-haspopup', 'dialog');
  snapLabel.after(open);
  const form = dialog.querySelector('form');
  const field = name => form.elements.namedItem(name);
  const info = form.querySelector('[data-beat-info]');
  const update = () => {
    const s = field('start').valueAsNumber;
    const e = field('end').valueAsNumber;
    const from = field('bpm').valueAsNumber;
    const to = field('end_bpm').valueAsNumber || from;
    field('end').setCustomValidity(e > s ? '' : 'End must be after the first downbeat.');
    const count = Math.ceil((e - s) * (from + to) / 120 - 1e-9);
    const current = readBeats(workspace.querySelector('[data-timeline]'))
      .filter(([time]) => time >= Math.round(s * 1e6) && time < Math.round(e * 1e6));
    const tempos = current.map(p => p[2]).filter(n => n > 0);
    const tempo = tempos.length ? ' (' + Math.min(...tempos).toFixed(2) + '–' + Math.max(...tempos).toFixed(2) + ' BPM)' : '';
    info.textContent = count > 0
      ? current.length + ' saved beats' + tempo + ' → ' + count + ' new beats. Cyan marks each bar.'
      : 'Check the range and tempo.';
  };
  let revision;
  open.addEventListener('click', () => {
    const timeline = workspace.querySelector('[data-timeline]');
    const duration = Number(timeline?.dataset.durationUs || 0) / 1e6;
    revision = workspace.querySelector('#stitch-doc-state [data-revision]')?.textContent?.trim();
    field('start').max = field('end').max = String(duration);
    field('end').value = String(duration);
    const first = readBeats(timeline).find(p => p[1]);
    field('start').value = String((first?.[0] || 0) / 1e6);
    if (first?.[2]) field('bpm').value = String(first[2]);
    field('end_bpm').value = '';
    update();
    open.closest('details').open = false;
    dialog.showModal();
  });
  dialog.addEventListener('input', update);
  dialog.querySelectorAll('[data-beat-anchor]').forEach(button => button.addEventListener('click', () => {
    field(button.dataset.beatAnchor).value = String(atUS() / 1e6);
    update();
  }));
  form.addEventListener('submit', event => {
    event.preventDefault();
    const action = event.submitter?.value;
    if (action === 'cancel') return dialog.close();
    update();
    const clear = action === 'clear';
    if (!field('start').reportValidity() || !field('end').reportValidity() || (!clear && !form.reportValidity())) return;
    if (workspace.dataset.commandPending === 'true') {
      info.textContent = 'Wait for the previous save to finish.';
      return;
    }
    submitCommand({ action: 'set_beat_grid', start: field('start').value, end: field('end').value,
      expectedRevision: revision, extra: clear ? { kind: 'clear' } : {
        bpm: field('bpm').value, end_bpm: field('end_bpm').value, beats_per_bar: field('beats_per_bar').value,
      } });
    if (!clear) toggle.checked = true;
    dialog.close();
  });
  return () => toggle.checked;
}
