export const censorDefaults = {
  enabled: false,
  mode: 'silence',
  mask: 'asterisks',
  moderate: false,
  mild: false,
  extra: '',
  allow: '',
  pad_ms: 50,
  tone_hz: 1000,
  clip: '',
};

export function readEmbeddedCensor(root = globalThis.document) {
  const form = root?.querySelector?.('[data-censor-panel][data-censor-config]');
  if (!form) return null;
  try {
    return { ...censorDefaults, ...JSON.parse(form.dataset.censorConfig || '') };
  } catch {
    return null;
  }
}

export async function loadCensorConfig() {
  const embedded = readEmbeddedCensor();
  if (embedded) return embedded;
  if (globalThis.document?.body?.dataset.adminSettings !== 'true') return { ...censorDefaults };
  try {
    const res = await fetch('/api/settings/live', { headers: { Accept: 'application/json' } });
    if (!res.ok) return { ...censorDefaults };
    const data = await res.json();
    const e = data.effective || {};
    return {
      ...censorDefaults,
      enabled: !!e['censor.enabled'],
      mode: e['censor.mode'] || 'silence',
      mask: e['censor.mask'] || 'asterisks',
      moderate: !!e['censor.moderate'],
      mild: !!e['censor.mild'],
      extra: e['censor.extra'] || '',
      allow: e['censor.allow'] || '',
      pad_ms: Number(e['censor.pad_ms'] ?? 50),
      tone_hz: Number(e['censor.tone_hz'] ?? 1000),
      clip: e['censor.clip'] || '',
    };
  } catch {
    return { ...censorDefaults };
  }
}

export async function fetchCensorSpans(videoId, cfg) {
  if (!videoId || !cfg?.enabled) return { spans: [], transcript: true };
  const q = new URLSearchParams({
    enabled: '1',
    moderate: cfg.moderate ? 'true' : 'false',
    mild: cfg.mild ? 'true' : 'false',
    extra: cfg.extra || '',
    allow: cfg.allow || '',
    pad_ms: String(cfg.pad_ms ?? 50),
  });
  const res = await fetch(`/api/videos/${encodeURIComponent(videoId)}/censor-spans?${q}`, { headers: { Accept: 'application/json' } });
  if (!res.ok) throw new Error('Could not load timeline matches');
  const data = await res.json();
  return {
    spans: Array.isArray(data.spans) ? data.spans : [],
    transcript: !!data.transcript,
  };
}

// This panel changes Cut markers only. The export worker uses the saved
// server configuration, independent of this page.
export function bindCensorPanel(root, onChange) {
  const form = root.querySelector('[data-censor-panel]');
  if (!form) return;
  const enabled = form.querySelector('[data-censor-enabled]');
  const options = form.querySelector('[data-censor-options]');
  const moderate = form.querySelector('[data-censor-include-moderate]');
  const mild = form.querySelector('[data-censor-mild]');
  const extra = form.querySelector('[data-censor-extra]');
  const allow = form.querySelector('[data-censor-allow]');
  const pad = form.querySelector('[data-censor-pad]');
  const saved = readEmbeddedCensor(root) || censorDefaults;
  let timer;
  const emit = () => {
    clearTimeout(timer);
    options.hidden = !enabled.checked;
    onChange({
      enabled: enabled.checked, moderate: moderate.checked, mild: mild.checked, extra: extra.value,
      allow: allow.value, pad_ms: pad.value === '' ? saved.pad_ms : Number(pad.value),
    });
  };
  const reset = () => {
    moderate.checked = !!saved.moderate;
    mild.checked = !!saved.mild;
    extra.value = saved.extra || '';
    allow.value = saved.allow || '';
    pad.value = String(saved.pad_ms ?? 50);
    emit();
  };
  form.addEventListener('submit', event => event.preventDefault());
  form.addEventListener('input', event => {
    clearTimeout(timer);
    if (event.target.type === 'checkbox') emit();
    else timer = setTimeout(emit, 300);
  });
  form.querySelector('[data-censor-reset]').addEventListener('click', reset);
  enabled.checked = !!saved.enabled;
  reset();

  const upload = root.querySelector('[data-cut-sound-form]');
  upload?.addEventListener('submit', async event => {
    event.preventDefault();
    const button = upload.querySelector('button');
    if (button.disabled) return;
    const status = upload.querySelector('[role="status"]');
    button.disabled = true;
    status.textContent = 'Uploading…';
    try {
      const res = await fetch('/api/audio', { method: 'POST', body: new FormData(upload) });
      if (!res.ok) throw new Error('Upload failed');
      status.textContent = 'Sound uploaded. Choose it in Stitch settings.';
      upload.reset();
    } catch {
      status.textContent = 'Could not upload this sound. Check the audio file and try again.';
    } finally {
      button.disabled = false;
    }
  });
}
