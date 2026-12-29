import test from 'node:test';
import assert from 'node:assert/strict';
import { studioLibraryURL } from './studio-library.js';

test('Studio result URLs retain filters and never publish transport parameters', () => {
  assert.equal(studioLibraryURL('/clips?user=all&page=2&q=a%20b&results=1&datastar=%7B%7D'), '/clips?page=2&q=a+b&user=all');
  assert.equal(studioLibraryURL('/clips?folder=unfiled', true), '/clips?folder=unfiled&results=1');
});

test('Studio scopes requests to one owner and only publishes the latest completed URL', async () => {
  const state = {}, events = [], historyCalls = [], listeners = new Map();
  globalThis.window = { __dsAPI: { mergePatch: patch => Object.assign(state, patch) } };
  globalThis.document = { getElementById: () => ({ dispatchEvent: event => events.push(event.type) }), querySelectorAll: () => [], addEventListener: (type, fn, capture) => listeners.set(type, { fn, capture }) };
  globalThis.location = { pathname: '/clips', search: '', hash: '', origin:'http://localhost' };
  globalThis.history = { state: {}, pushState: (_state, _title, href) => historyCalls.push(['push', href]), replaceState: (_state, _title, href) => historyCalls.push(['replace', href]) };
  globalThis.scrollX = globalThis.scrollY = 0;
  globalThis.CustomEvent = class { constructor(type) { this.type = type; } };
  try {
    await import('./studio-library.js?browser-test');
    assert.equal(listeners.get('click').capture, true, 'library must intercept before the generic navigation listener');
    let prevented = false;
    listeners.get('click').fn({ target: { closest: () => ({ href: '/clips?page=2' }) }, button: 0, ctrlKey: true, preventDefault: () => { prevented = true; } });
    assert.equal(prevented, false, 'modified clicks remain native');
    assert.deepEqual(events, []);
    window.RewindStudioLibrary.load('/clips?page=2', 'replace');
    window.RewindStudioLibrary.load('/clips?q=latest');
    window.RewindStudioLibrary.applied('/clips?page=2');
    assert.deepEqual(historyCalls, []);
    window.RewindStudioLibrary.applied('/clips?q=latest');
    assert.deepEqual(historyCalls, [['push', '/clips?q=latest']]);
    assert.deepEqual(events, ['studio-library-refresh', 'studio-library-refresh']);
    listeners.get('datastar-fetch').fn({ detail: { type: 'error', el: { id: 'studio-library-load' } } });
    assert.equal(state.studioLibraryFailed, true);
    assert.equal(state.studioLibraryLoading, false);
  } finally {
    for (const key of ['window', 'document', 'location', 'history', 'scrollX', 'scrollY', 'CustomEvent']) delete globalThis[key];
  }
});
