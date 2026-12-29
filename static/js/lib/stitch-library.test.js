import test from 'node:test';
import assert from 'node:assert/strict';
import { stitchLibraryURL, stitchProjectMoveRequest } from './stitch-library.js';

test('Stitch result URLs retain filters and never publish transport parameters', () => {
  assert.equal(stitchLibraryURL('/stitch?user=all&page=2&q=a%20b&results=1&datastar=%7B%7D'), '/stitch?page=2&q=a+b&user=all');
  assert.equal(stitchLibraryURL('/stitch?folder=unfiled', true), '/stitch?folder=unfiled&results=1');
});

test('Dropping a project on a folder posts the owner move', () => {
  const req = stitchProjectMoveRequest('11111111-1111-1111-1111-111111111111', '22222222-2222-2222-2222-222222222222', '/stitch?folder=unfiled');
  assert.equal(req.method, 'POST');
  assert.equal(req.url, '/api/stitch/projects/11111111-1111-1111-1111-111111111111/folder');
  assert.equal(req.headers['X-Rewind-Stitch-Library'], 'true');
  assert.equal(req.headers['Content-Type'], 'application/x-www-form-urlencoded');
  assert.equal(req.body, 'folder_id=22222222-2222-2222-2222-222222222222&next=%2Fstitch%3Ffolder%3Dunfiled');
});

test('Stitch scopes requests to one owner and only publishes the latest completed URL', async () => {
  const state = {}, events = [], historyCalls = [], listeners = new Map();
  const libraryRoot = { dispatchEvent: event => events.push(event.type), querySelector: () => null, querySelectorAll: () => [] };
  globalThis.window = { __dsAPI: { mergePatch: patch => Object.assign(state, patch) } };
  globalThis.document = { getElementById: () => libraryRoot, addEventListener: (type, fn, capture) => listeners.set(type, { fn, capture }) };
  globalThis.location = { href: 'http://localhost/stitch', pathname: '/stitch', search: '', hash: '' };
  globalThis.history = { state: {}, pushState: (_state, _title, href) => historyCalls.push(['push', href]), replaceState: (_state, _title, href) => historyCalls.push(['replace', href]) };
  globalThis.scrollX = globalThis.scrollY = 0;
  globalThis.CustomEvent = class { constructor(type) { this.type = type; } };
  try {
    await import('./stitch-library.js?browser-test');
    assert.equal(listeners.get('click').capture, true, 'library must intercept before the generic navigation listener');
    let prevented = false;
    listeners.get('click').fn({ target: { closest: () => ({ href: '/stitch?page=2' }) }, button: 0, ctrlKey: true, preventDefault: () => { prevented = true; } });
    assert.equal(prevented, false, 'modified clicks remain native');
    assert.deepEqual(events, []);
    window.RewindStitchLibrary.load('/stitch?page=2', 'replace');
    window.RewindStitchLibrary.search(' latest ');
    window.RewindStitchLibrary.search('latest');
    window.RewindStitchLibrary.applied('/stitch?page=2');
    assert.deepEqual(historyCalls, []);
    window.RewindStitchLibrary.applied('/stitch?q=latest');
    assert.deepEqual(historyCalls, [['push', '/stitch?q=latest']]);
    assert.deepEqual(events, ['stitch-library-refresh', 'stitch-library-refresh']);
    listeners.get('datastar-fetch').fn({ detail: { type: 'error', el: { id: 'stitch-library-load' } } });
    assert.equal(state.stitchLibraryFailed, true);
    assert.equal(state.stitchLibraryLoading, false);
  } finally {
    for (const key of ['window', 'document', 'location', 'history', 'scrollX', 'scrollY', 'CustomEvent']) delete globalThis[key];
  }
});
