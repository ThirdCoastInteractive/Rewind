// The player tints with the menu and the sliders. A line under the player names
// the clip look and its transition. Export-only controls are named when set.

export const LOOK_PRESETS = ['none', 'grayscale', 'sepia', 'noir', 'punch', 'warm', 'cool', 'negative', 'soft', 'vivid'];

const PRESET_LABELS = {
  '': 'None',
  none: 'None',
  grayscale: 'Grayscale',
  sepia: 'Sepia',
  noir: 'Noir',
  punch: 'Punch',
  warm: 'Warm',
  cool: 'Cool',
  negative: 'Negative',
  soft: 'Soft',
  vivid: 'Vivid',
};

export function lookLabel(preset) {
  const name = preset === 'none' ? '' : (preset || '');
  return PRESET_LABELS[name] || preset || 'None';
}

export function effectiveLook(look) {
  const out = { ...(look || {}) };
  if (out.preset === 'none') out.preset = '';
  if (out.contrast == null) {
    if (out.preset === 'noir') out.contrast = 1.2;
    if (out.preset === 'punch') out.contrast = 1.12;
  }
  if (out.saturation == null && out.preset === 'punch') out.saturation = 1.1;
  if (!Number(out.blur) && out.preset === 'soft') out.blur = 0.8;
  if (!Number(out.vibrance) && out.preset === 'vivid') out.vibrance = 0.45;
  return out;
}

function formatFixed(value, digits) {
  const number = Number(value);
  if (!Number.isFinite(number)) return (0).toFixed(digits);
  return number.toFixed(digits);
}

// CSS stand-in for PictureLook.PreviewCSS. Gamma, sharpen, vignette, and extra are export-only.
export function previewFilter(look) {
  const item = effectiveLook(look);
  const parts = [];
  if (Number(item.brightness)) parts.push(`brightness(${formatFixed(1 + Number(item.brightness), 3)})`);
  const contrast = item.contrast == null ? 1 : Number(item.contrast);
  if (contrast !== 1) parts.push(`contrast(${formatFixed(contrast, 3)})`);
  const saturation = item.saturation == null ? 1 : Number(item.saturation);
  if (saturation !== 1) parts.push(`saturate(${formatFixed(saturation, 3)})`);
  if (Number(item.hue)) parts.push(`hue-rotate(${formatFixed(item.hue, 1)}deg)`);
  if (Number(item.vibrance)) parts.push(`saturate(${formatFixed(1 + Number(item.vibrance) * 0.6, 3)})`);
  switch (item.preset) {
    case 'grayscale':
    case 'noir':
      parts.push('grayscale(1)');
      break;
    case 'sepia':
      parts.push('sepia(.8)');
      break;
    case 'negative':
      parts.push('invert(1)');
      break;
    case 'warm':
      parts.push('sepia(.35)');
      break;
    case 'cool':
      parts.push('hue-rotate(18deg)', 'saturate(.85)');
      break;
    default:
      break;
  }
  if (Number(item.blur) > 0) parts.push(`blur(${formatFixed(item.blur, 2)}px)`);
  return parts.join(' ');
}

export function approximationGaps(look) {
  const item = look || {};
  const gaps = [];
  if (item.gamma != null && Number(item.gamma) !== 1) gaps.push('gamma');
  if (Number(item.sharpen)) gaps.push('sharpen');
  if (Number(item.vignette)) gaps.push('vignette');
  if (String(item.extra || '').trim()) gaps.push('extra filters');
  return gaps;
}

function numeric(value, fallback = 0) {
  const number = Number(value);
  return Number.isFinite(number) ? number : fallback;
}

export function looksMatch(left, right) {
  const a = left || {};
  const b = right || {};
  if (previewFilter(a) !== previewFilter(b)) return false;
  if (String(a.extra || '') !== String(b.extra || '')) return false;
  if (numeric(a.sharpen) !== numeric(b.sharpen)) return false;
  if (numeric(a.vignette) !== numeric(b.vignette)) return false;
  if (numeric(a.gamma ?? 1, 1) !== numeric(b.gamma ?? 1, 1)) return false;
  return true;
}

export function parseLookDocument(text) {
  try {
    const data = JSON.parse(text || '');
    if (!data || typeof data !== 'object') return { project: null, segments: [] };
    return { project: data.project || null, segments: Array.isArray(data.segments) ? data.segments : [] };
  } catch {
    return { project: null, segments: [] };
  }
}

export function projectLookFromForm(form) {
  if (!form?.querySelector) return null;
  const read = (name) => {
    const field = form.querySelector(`[name="${name}"]`);
    if (!field) return undefined;
    const number = Number(field.value);
    return Number.isFinite(number) ? number : undefined;
  };
  const rawPreset = form.querySelector('[name="look_preset"]')?.value ?? '';
  const look = { preset: rawPreset === 'none' ? '' : rawPreset };
  const brightness = read('look_brightness');
  if (brightness) look.brightness = brightness;
  const contrast = read('look_contrast');
  if (contrast != null && contrast !== 1) look.contrast = contrast;
  const saturation = read('look_saturation');
  if (saturation != null && saturation !== 1) look.saturation = saturation;
  const gamma = read('look_gamma');
  if (gamma != null && gamma !== 1) look.gamma = gamma;
  const hue = read('look_hue');
  if (hue) look.hue = hue;
  const sharpen = read('look_sharpen');
  if (sharpen) look.sharpen = sharpen;
  const blur = read('look_blur');
  if (blur) look.blur = blur;
  const vignette = read('look_vignette');
  if (vignette) look.vignette = vignette;
  const vibrance = read('look_vibrance');
  if (vibrance) look.vibrance = vibrance;
  const extra = form.querySelector('[name="look_extra"]')?.value?.trim() || '';
  if (extra) look.extra = extra;
  return look;
}

export function segmentAt(segments, timeUs) {
  const time = Number(timeUs);
  if (!Array.isArray(segments) || !Number.isFinite(time)) return null;
  return segments.find((segment) => time >= numeric(segment.start_us) && time < numeric(segment.end_us)) || null;
}

// A missing segment look inherits. A present look, including an empty one, replaces the project look.
export function resolveLook(projectLook, segment) {
  if (!segment || segment.inherit !== false) return { inherited: true, look: projectLook || {} };
  return { inherited: false, look: segment.look || {} };
}

function lookHasTreatment(look) {
  const item = look || {};
  return Boolean(previewFilter(item) || approximationGaps(item).length || String(item.extra || '').trim());
}

export function scopeLabel(resolved, projectLook) {
  if (resolved?.inherited) {
    if (!lookHasTreatment(projectLook)) return 'No look';
    return lookLabel(projectLook?.preset);
  }
  if (!lookHasTreatment(resolved?.look)) return 'No look';
  return lookLabel(resolved?.look?.preset);
}

function formatSeconds(us) {
  const seconds = numeric(us) / 1e6;
  if (!Number.isFinite(seconds) || seconds <= 0) return '';
  return `${seconds.toFixed(2)}s`;
}

// Names the saved transition on this clip, including when the playhead is outside the fade.
export function transitionSummary(segment, segments) {
  if (!segment) return '';
  const kind = segment.transition_kind || '';
  const duration = numeric(segment.transition_duration_us);
  const outUs = numeric(segment.transition_out_us);
  const inUs = numeric(segment.transition_in_us);
  const index = Array.isArray(segments) ? segments.indexOf(segment) : -1;
  if (!kind) return 'Cut';
  if (index <= 0) {
    const fadeIn = inUs > 0 ? inUs : duration;
    if (fadeIn <= 0) return 'Cut';
    return `Fade in ${formatSeconds(fadeIn)}`;
  }
  if (kind !== 'fade_black') {
    if (duration <= 0) return 'Cut';
    const label = { fade: 'Crossfade', smoothleft: 'Whip left', smoothright: 'Whip right', zoomin: 'Zoom in', circleopen: 'Iris open', wipeleft: 'Wipe left', wiperight: 'Wipe right', pixelize: 'Pixelize', dissolve: 'Dissolve' }[kind];
    return label ? `${label} ${formatSeconds(duration)}` : 'Cut';
  }
  if (outUs > 0 || inUs > 0) {
    const outPart = outUs > 0 ? outUs : duration;
    const inPart = inUs > 0 ? inUs : duration;
    if (outPart <= 0 || inPart <= 0) return 'Cut';
    if (outPart === inPart) return `Dip ${formatSeconds(outPart)}`;
    return `Dip ${formatSeconds(outPart)} / ${formatSeconds(inPart)}`;
  }
  if (duration <= 0) return 'Cut';
  return `Dip ${formatSeconds(duration)}`;
}

function exportOnlySentence(gaps) {
  if (!gaps?.length) return '';
  return `Export: ${gaps.join(', ')}`;
}

// Fast stand-in for the player: fade keeps the outgoing picture up; fade_black dips both through black.
export function transitionOpacities(kind, progress) {
  const t = Math.max(0, Math.min(1, numeric(progress)));
  if (kind === 'fade') return { outgoing: 1, incoming: t, black: 0 };
  if (kind === 'fade_black') {
    const outgoing = Math.max(0, 1 - t * 2);
    const incoming = Math.max(0, Math.min(1, (t - 0.5) * 2));
    return { outgoing, incoming, black: Math.max(0, 1 - Math.max(outgoing, incoming)) };
  }
  return null;
}

export function transitionAt(segments, timeUs) {
  const incoming = segmentAt(segments, timeUs);
  if (!incoming) return null;
  const kind = incoming.transition_kind;
  if (!kind) return null;
  const duration = numeric(incoming.transition_duration_us);
  if (duration <= 0) return null;
  const start = numeric(incoming.start_us);
  const time = numeric(timeUs);
  if (time < start || time >= start + duration) return null;
  const index = (segments || []).indexOf(incoming);
  if (index <= 0) return null;
  return {
    kind,
    progress: (time - start) / duration,
    incoming,
    outgoing: segments[index - 1],
    durationUs: duration,
  };
}

export function previewIsStale({ savedRevision, previewRevision, frameRevision = null }) {
  const saved = Number(savedRevision);
  if (!Number.isFinite(saved)) return false;
  const previewBehind = Number.isFinite(Number(previewRevision)) && Number(previewRevision) < saved;
  const frameBehind = frameRevision != null && Number.isFinite(Number(frameRevision)) && Number(frameRevision) < saved;
  return previewBehind || frameBehind;
}

export function captionPreviewIsStale({ savedRevision, captionRevision }) {
  if (savedRevision == null || captionRevision == null || captionRevision === '') return false;
  const saved = Number(savedRevision);
  const caption = Number(captionRevision);
  if (!Number.isFinite(saved) || !Number.isFinite(caption)) return false;
  return caption < saved;
}

export function faithfulRequestPlan({ reason, dirty, inFlight, key, lastKey }) {
  if (reason !== 'settle') return { start: false, reason: 'local-only' };
  if (dirty) return { start: false, reason: 'unsaved-look' };
  if (inFlight && key === lastKey) return { start: false, reason: 'in-flight' };
  if (key && key === lastKey) return { start: false, reason: 'duplicate' };
  return { start: true, reason: 'settled' };
}

export function createSettleQueue(delay, schedule, cancel) {
  let timer = null;
  let queued = null;
  return {
    queue(value, run) {
      queued = value;
      if (timer != null) cancel(timer);
      timer = schedule(() => {
        timer = null;
        const current = queued;
        queued = null;
        run(current);
      }, delay);
    },
    cancel() {
      if (timer != null) cancel(timer);
      timer = null;
      queued = null;
    },
  };
}

export function parseTimecodeUS(text, fps) {
  const match = String(text || '').trim().match(/^(\d+):(\d+):(\d+):(\d+)$/);
  if (!match) return null;
  const rate = Math.max(1, Math.round(numeric(fps, 30)));
  const whole = numeric(match[1]) * 3600 + numeric(match[2]) * 60 + numeric(match[3]);
  return Math.round((whole + numeric(match[4]) / rate) * 1e6);
}

export function playheadUSFromTransport(text, fps, options = {}) {
  const parts = String(text || '').split('/').map((part) => part.trim());
  const parsed = parseTimecodeUS(parts[0], fps);
  if (parsed == null) return null;
  if (options.placeholder && parts[0] === parts[1]) return 0;
  return parsed;
}

export function captionSampleStyle(input) {
  const style = input || {};
  const animation = style.animation || 'none';
  const known = animation === 'fade' || animation === 'pop' || animation === 'scale' || animation === 'bounce';
  return {
    color: style.color || '#ffffff',
    background: style.background || 'transparent',
    fontFamily: style.font || 'Tomorrow',
    fontWeight: style.bold ? '700' : '400',
    fontStyle: style.italic ? 'italic' : 'normal',
    letterSpacing: `${numeric(style.letterSpacing)}px`,
    textTransform: style.uppercase ? 'uppercase' : 'none',
    animationClass: known ? `is-${animation}` : '',
    sampleText: style.text || 'Caption',
    note: 'Local caption style is an approximation. Captions burn after the picture look.',
  };
}

export function buildLookState({ documentLooks, formLook, timeUs, savedRevision, previewRevision, frameRevision = null, frameVisible = false }) {
  const doc = documentLooks || { segments: [] };
  const usingForm = formLook != null;
  const project = usingForm ? formLook : (doc.project || {});
  const segment = segmentAt(doc.segments, timeUs);
  const resolved = resolveLook(project, segment);
  const active = transitionAt(doc.segments, timeUs);
  const motionKind = segment?.transition_kind || '';
  const savedProject = doc.project || {};
  const dirty = usingForm && !looksMatch(formLook, savedProject);
  return {
    project,
    segment,
    resolved,
    filter: previewFilter(resolved.look),
    scope: scopeLabel(resolved, project),
    gaps: approximationGaps(resolved.look),
    motionKind,
    motionLabel: transitionSummary(segment, doc.segments),
    activeTransition: active,
    dirty,
    stale: previewIsStale({ savedRevision, previewRevision, frameRevision: frameVisible ? frameRevision : null }),
    savedRevision: Number.isFinite(Number(savedRevision)) ? Number(savedRevision) : null,
    preset: project.preset || '',
  };
}

function setHidden(node, hidden) {
  if (!node || node.hidden === hidden) return;
  node.hidden = hidden;
}

function setText(node, text) {
  if (!node || node.textContent === text) return;
  node.textContent = text;
}

export function renderLookPreview(root, state, extras = {}) {
  if (!root?.querySelector) return;
  setHidden(root.querySelector('[data-look-stale]'), !state.stale);
  setText(root.querySelector('[data-look-scope]'), state.scope || '');
  setText(root.querySelector('[data-look-transition]'), state.motionLabel || '');
  const gaps = root.querySelector('[data-look-gaps]');
  if (gaps) {
    const text = exportOnlySentence(state.gaps);
    setText(gaps, text);
    setHidden(gaps, !text);
  }
  const select = root.querySelector('#stitch-settings-form [name="look_preset"]');
  const editable = Boolean(select) && !select.disabled;
  const selected = state.preset || 'none';
  root.querySelectorAll?.('[data-look-swatch]')?.forEach((button) => {
    const preset = button.dataset?.lookPreset || 'none';
    const on = preset === selected;
    button.setAttribute?.('aria-pressed', on ? 'true' : 'false');
    button.classList?.toggle('is-selected', on);
    button.disabled = !editable;
  });
  const captionStale = root.querySelector('[data-caption-preview-stale]');
  if (captionStale && extras.captionStale != null) setHidden(captionStale, !extras.captionStale);
  if (extras.captionSample) applyCaptionSample(root, extras.captionSample);
}

export function applyCaptionSample(root, sample) {
  const el = root.querySelector?.('[data-caption-style-sample]');
  if (!el || !sample) return;
  if (el.style) {
    el.style.color = sample.color;
    el.style.background = sample.background;
    el.style.fontFamily = sample.fontFamily;
    el.style.fontWeight = sample.fontWeight;
    el.style.fontStyle = sample.fontStyle;
    el.style.letterSpacing = sample.letterSpacing;
    el.style.textTransform = sample.textTransform;
  }
  el.classList?.remove('is-fade', 'is-pop', 'is-scale', 'is-bounce');
  if (sample.animationClass) el.classList?.add(sample.animationClass);
  const text = root.querySelector('[data-caption-style-sample-text]');
  setText(text, sample.sampleText || 'Caption');
}

export function readCaptionFields(root) {
  if (!root?.querySelector) return null;
  const preview = root.closest?.('.stitch-caption-preview') || root.querySelector?.('.stitch-caption-preview') || root;
  if (!preview?.querySelector?.('[data-bind="caption.custom_style.color"]')) return null;
  const value = (bind) => preview.querySelector(`[data-bind="${bind}"]`)?.value || '';
  const checked = (bind) => Boolean(preview.querySelector(`[data-bind="${bind}"]`)?.checked);
  return captionSampleStyle({
    color: value('caption.custom_style.color'),
    font: preview.querySelector('.stitch-caption-font-list .is-selected span')?.textContent?.trim() || '',
    animation: value('caption.animation'),
    bold: checked('caption.custom_style.bold'),
    italic: false,
    uppercase: checked('caption.custom_style.uppercase'),
    letterSpacing: value('caption.custom_style.letter_spacing'),
  });
}

function revisionOf(workspace) {
  const text = workspace.querySelector('#stitch-doc-state [data-revision]')?.textContent;
  const number = Number(String(text || '').trim());
  return Number.isFinite(number) ? number : null;
}

function previewRevisionOf(workspace) {
  const number = Number(workspace.querySelector('[data-live-preview]')?.dataset?.timelineRevision);
  return Number.isFinite(number) ? number : null;
}

function captionRevisionOf(workspace) {
  const node = workspace.querySelector('[data-caption-revision]');
  const number = Number(node?.dataset?.captionRevision || node?.getAttribute?.('data-caption-revision'));
  return Number.isFinite(number) ? number : null;
}

export function initStitchLookPreview(workspace, player) {
  if (!workspace?.querySelector) return () => {};
  const observers = [];
  let playheadUs = null;
  let transportReady = false;
  let applying = false;
  let disposed = false;
  let documentText;
  let documentLooks;
  let renderedSegment;

  const readTime = () => {
    const live = workspace.querySelector('[data-live-preview]');
    const fps = Number(live?.dataset?.fps || 30);
    const text = workspace.querySelector('[data-transport-time]')?.textContent || '';
    const placeholder = !transportReady;
    transportReady = true;
    const fromTransport = playheadUSFromTransport(text, fps, { placeholder });
    if (fromTransport != null) return fromTransport;
    const scrub = workspace.querySelector('[data-transport-scrub]');
    if (scrub && scrub.value !== '') {
      const seconds = Number(scrub.value);
      if (Number.isFinite(seconds)) return Math.round(seconds * 1e6);
    }
    return playheadUs ?? 0;
  };

  const readDocument = () => {
    const text = workspace.querySelector('#stitch-look-document')?.textContent || '';
    if (text !== documentText) {
      documentText = text;
      documentLooks = parseLookDocument(text);
    }
    return documentLooks;
  };
  const currentState = () => {
    const form = workspace.querySelector('#stitch-settings-form');
    const formLook = form ? projectLookFromForm(form) : null;
    return buildLookState({
      documentLooks: readDocument(),
      formLook,
      timeUs: playheadUs ?? 0,
      savedRevision: revisionOf(workspace),
      previewRevision: previewRevisionOf(workspace),
    });
  };

  const apply = () => {
    if (applying) return currentState();
    applying = true;
    try {
      const state = currentState();
      renderedSegment = state.segment;
      player?.setProjectLookFilter(state.dirty ? previewFilter(state.project) : undefined);
      const captionSample = readCaptionFields(workspace.querySelector('.stitch-caption-preview') || workspace);
      renderLookPreview(workspace, state, {
        captionStale: captionPreviewIsStale({ savedRevision: revisionOf(workspace), captionRevision: captionRevisionOf(workspace) }),
        captionSample,
      });
      return state;
    } finally {
      applying = false;
    }
  };

  const notePlayhead = (us, force = false) => {
    if (!Number.isFinite(us)) return;
    playheadUs = us;
    if (force || segmentAt(readDocument().segments, us) !== renderedSegment) apply();
  };

  const onInput = (event) => {
    const name = event.target?.name || '';
    if (!name.startsWith('look_') && !event.target?.closest?.('.stitch-caption-preview')) return;
    apply();
  };

  const onClick = (event) => {
    const button = event.target?.closest?.('[data-look-swatch]');
    if (!button || !workspace.contains(button) || button.disabled) return;
    const select = workspace.querySelector('#stitch-settings-form [name="look_preset"]');
    if (!select) return;
    select.value = button.dataset.lookPreset || 'none';
    select.dispatchEvent(new Event('input', { bubbles: true }));
    select.dispatchEvent(new Event('change', { bubbles: true }));
    apply();
  };

  const onScrub = (event) => {
    if (event.target?.matches?.('[data-transport-scrub]')) {
      const seconds = Number(event.target.value);
      if (Number.isFinite(seconds)) notePlayhead(Math.round(seconds * 1e6));
    }
  };

  workspace.addEventListener('input', onInput);
  workspace.addEventListener('click', onClick);
  workspace.addEventListener('input', onScrub);
  const watch = (node, options, force = true) => {
    if (!node || typeof MutationObserver === 'undefined') return;
    const observer = new MutationObserver(() => {
      if (applying || disposed) return;
      notePlayhead(readTime(), force);
    });
    observer.observe(node, options);
    observers.push(observer);
  };
  watch(workspace.querySelector('[data-transport-time]'), { characterData: true, subtree: true, childList: true }, false);
  watch(workspace.querySelector('#stitch-doc-state'), { characterData: true, subtree: true, childList: true });
  watch(workspace.querySelector('#stitch-settings-content'), { childList: true, subtree: true, characterData: true });
  watch(workspace.querySelector('[data-live-preview]'), { attributes: true, attributeFilter: ['data-timeline-revision'] });
  watch(workspace.querySelector('.stitch-caption-preview'), { childList: true, subtree: true, characterData: true });

  notePlayhead(readTime(), true);

  return () => {
    disposed = true;
    observers.forEach((observer) => observer.disconnect());
    workspace.removeEventListener('input', onInput);
    workspace.removeEventListener('click', onClick);
    workspace.removeEventListener('input', onScrub);
  };
}
