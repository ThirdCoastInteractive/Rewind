import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import test from 'node:test';
import vm from 'node:vm';

const script = readFileSync(new URL('../static/js/lib/exports-queue.js', import.meta.url), 'utf8');

function queue() {
  const events = [];
  const listeners = {};
  const signals = { exportsSelected: ['selected'] };
  const drawer = { matches: () => false, getClientRects: () => [] };
  const page = {
    querySelector(selector) {
      if (selector === '#exports-actions') return { dispatchEvent: event => events.push(event.type) };
      if (selector === '#exports-drawer') return drawer;
      if (selector.startsWith('#exports-bulk ')) return { value: 'bulk note' };
      return null;
    },
    querySelectorAll: () => [{ value: 'selected', checked: true }],
  };
  const document = {
    getElementById: id => id === 'exports-page' ? page : { click: () => events.push(id) },
    addEventListener: (name, handle) => { listeners[name] = handle; },
  };
  const window = { location: { hash: '' }, __dsAPI: { mergePatch: patch => Object.assign(signals, patch) } };
  vm.runInNewContext(script, {
    document, window, MutationObserver: class { observe() {} },
    CustomEvent: class { constructor(type) { this.type = type; } },
    setInterval() {}, clearInterval() {}, setTimeout() {},
  });
  return { api: window.RewindExports, signals, events, keydown: listeners.keydown, document };
}

test('opening export details preserves checked rows', () => {
  const { api, signals, events } = queue();
  api.open('other');
  assert.deepEqual(signals.exportsSelected, ['selected']);
  assert.deepEqual(events, ['exports-open']);
});

test('retry notes stay scoped to the row, drawer or bulk selection', () => {
  const { api, signals } = queue();
  const button = { closest: () => ({ querySelector: () => ({ value: '  corrected audio  ' }) }) };
  api.action('/exports/retry', 'one', button);
  assert.equal(signals.exportsRetryReason, 'corrected audio');
  api.action('/exports/retry', 'two');
  assert.equal(signals.exportsRetryReason, '');
  api.bulkRetry();
  assert.equal(signals.exportsRetryReason, 'bulk note');
  assert.equal(signals.exportsSelected[0], 'selected');
});

test('browser shortcuts and native button keys do not trigger export actions', () => {
  const { document, keydown, events } = queue();
  const target = { closest: selector => selector.startsWith('button') ? {} : null };
  document.activeElement = { closest: () => ({ dataset: { jobId: 'one' } }) };
  for (const key of ['r', 'x', 'l', 'p', 'Enter', ' ']) {
    keydown({ key, target, ctrlKey: key.length === 1 && key !== ' ', preventDefault: () => assert.fail(key) });
  }
  assert.deepEqual(events, []);
  keydown({ key: 'p', target });
  assert.deepEqual(events, ['exports-worker-toggle']);
});
