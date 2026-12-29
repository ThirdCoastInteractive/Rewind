import test from 'node:test';
import assert from 'node:assert/strict';
globalThis.window = {};
const { loadCensorConfig, censorDefaults, bindCensorPanel, fetchCensorSpans } = await import('./censor-client.js');

test('ordinary users load browser censor defaults without an admin request', async () => {
  globalThis.localStorage = { getItem: () => null };
  globalThis.document = { body: { dataset: { adminSettings: 'false' } } };
  globalThis.fetch = async () => { throw new Error('Admin endpoint must not be requested'); };
  assert.deepEqual(await loadCensorConfig(), censorDefaults);
  assert.equal(censorDefaults.pad_ms, 50);
});

test('a page embeds the saved censor settings and ignores browser storage', async () => {
  globalThis.localStorage = { getItem: () => JSON.stringify({ enabled: true, pad_ms: 9, mode: 'clip' }) };
  const form = { dataset: { censorConfig: JSON.stringify({ enabled: true, mode: 'tone', pad_ms: 120 }) } };
  globalThis.document = {
    body: { dataset: { adminSettings: 'true' } },
    querySelector: (sel) => (String(sel).includes('data-censor-config') ? form : null),
  };
  globalThis.fetch = async () => { throw new Error('embedded config must not fetch settings'); };
  const config = await loadCensorConfig();
  assert.equal(config.enabled, true);
  assert.equal(config.mode, 'tone');
  assert.equal(config.pad_ms, 120);
  assert.equal(config.mask, censorDefaults.mask);
});

test('administrators may load effective censor defaults', async () => {
  globalThis.localStorage = { getItem: () => null };
  globalThis.document = { body: { dataset: { adminSettings: 'true' } } };
  let requested = '';
  globalThis.fetch = async (url) => { requested = url; return { ok: true, json: async () => ({ effective: { 'censor.enabled': true, 'censor.pad_ms': 75 } }) }; };
  const config = await loadCensorConfig();
  assert.equal(requested, '/api/settings/live');
  assert.equal(config.enabled, true);
  assert.equal(config.pad_ms, 75);
});


test('Cut marker filters stay local, reset to saved defaults and never post settings', async () => {
  const calls = [];
  const inputs = Object.fromEntries(['enabled', 'options', 'include-moderate', 'mild', 'extra', 'allow', 'pad', 'reset'].map(name => [`[data-censor-${name}]`, {}]));
  let reset;
  let input;
  inputs['[data-censor-reset]'].addEventListener = (_, handler) => { reset = handler; };
  const form = {
    querySelector: selector => inputs[selector],
    dataset: { censorConfig: JSON.stringify({ enabled: false, extra: 'saved', pad_ms: 60 }) },
    addEventListener: (name, handler) => { if (name === 'input') input = handler; },
  };
  const root = { querySelector: selector => selector.startsWith('[data-censor-panel]') ? form : null };
  bindCensorPanel(root, cfg => calls.push(cfg));
  assert.equal(inputs['[data-censor-options]'].hidden, true);
  inputs['[data-censor-enabled]'].checked = true;
  inputs['[data-censor-extra]'].value = 'draft';
  inputs['[data-censor-include-moderate]'].checked = true;
  input({ target: { type: 'checkbox' } });
  assert.equal(inputs['[data-censor-options]'].hidden, false);
  assert.deepEqual(calls.at(-1), { enabled: true, moderate: true, mild: false, extra: 'draft', allow: '', pad_ms: 60 });
  reset();
  assert.equal(calls.at(-1).extra, 'saved');
  assert.equal(calls.at(-1).moderate, false);
  assert.equal(calls.at(-1).enabled, true);
  assert.equal(JSON.parse(form.dataset.censorConfig).enabled, false);
});

test('Cut requests the selected language groups for timed markers', async () => {
  globalThis.fetch = async url => {
    const params = new URL(url, 'https://rewind.test').searchParams;
    assert.equal(params.get('moderate'), 'true');
    assert.equal(params.get('mild'), 'false');
    return { ok: true, json: async () => ({ transcript: true }) };
  };
  await fetchCensorSpans('video', { enabled: true, moderate: true });
});

test('Cut distinguishes a failed match lookup from missing transcript data', async () => {
  globalThis.fetch = async () => ({ ok: false });
  await assert.rejects(fetchCensorSpans('video', { enabled: true }), /load timeline matches/);
  globalThis.fetch = async () => ({ ok: true, json: async () => ({ transcript: false }) });
  assert.deepEqual(await fetchCensorSpans('video', { enabled: true }), { spans: [], transcript: false });
});
