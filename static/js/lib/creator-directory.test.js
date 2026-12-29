import test from 'node:test';
import assert from 'node:assert/strict';
import { directoryState, directoryURL } from './creator-directory.js';

test('filter changes return to page one while pagination preserves filters', () => {
  const signals = { creatorQuery: 'Quartering', creatorKind: 'grouped', creatorSort: 'videos', creatorPage: 7 };
  assert.deepEqual(directoryState(signals, true), { q: 'Quartering', kind: 'grouped', sort: 'videos', page: 1 });
  assert.equal(directoryState(signals).page, 7);
});

test('directory URL preserves tabs and encodes queries for back and forward', () => {
  assert.equal(directoryURL('http://localhost/creators?tab=suggestions&candidate=exact#results', { q: 'a & b', kind: 'all', sort: 'storage', page: 2 }), '/creators?tab=suggestions&candidate=exact&q=a+%26+b&kind=all&sort=storage&page=2#results');
  assert.equal(directoryURL('http://localhost/creators?q=old', directoryState({})), '/creators?kind=all&sort=videos&page=1');
});

test('only the latest completed directory request changes browser history', async () => {
  const state = { creatorQuery: 'first', creatorKind: 'all', creatorSort: 'videos', creatorPage: 4 };
  const requests = [];
  const urls = [];
	const replacements = [];
	const listeners = new Map();
  globalThis.window = { __dsAPI: { getPath: key => state[key], mergePatch: patch => Object.assign(state, patch) } };
  globalThis.document = { getElementById: () => ({ dispatchEvent: event => requests.push(event.type) }), addEventListener: (name, listener) => listeners.set(name, listener) };
  globalThis.location = { href: 'http://localhost/creators?tab=directory', pathname: '/creators', search: '?tab=directory', hash: '' };
  globalThis.history = { state: {}, pushState: (_state, _title, url) => urls.push(url), replaceState: (_state, _title, url) => replacements.push(url) };
  globalThis.scrollX = 0;
  globalThis.scrollY = 0;
  globalThis.CustomEvent = class { constructor(type) { this.type = type; } };
  try {
    await import('./creator-directory.js?browser-test');
    window.RewindCreatorDirectory.refresh(true);
    state.creatorQuery = 'latest';
    window.RewindCreatorDirectory.refresh(true);
    window.RewindCreatorDirectory.applied({ q: 'first', kind: 'all', sort: 'videos', page: 1 }, 1);
    assert.deepEqual(urls, []);
    window.RewindCreatorDirectory.applied({ q: 'latest', kind: 'all', sort: 'videos', page: 1 }, 1);
    assert.deepEqual(urls, ['/creators?tab=directory&q=latest&kind=all&sort=videos&page=1']);
    assert.deepEqual(requests, ['creator-directory-refresh', 'creator-directory-refresh']);
    window.RewindCreatorDirectory.tab('suggestions');
    assert.equal(state.creatorTab, 'suggestions');
    assert.equal(urls.at(-1), '/creators?tab=suggestions');
    const pushed = urls.length;
    window.RewindCreatorDirectory.applied({ q: 'latest', kind: 'all', sort: 'videos', page: 1 }, 1);
    assert.equal(urls.length, pushed, 'tab data loading must not push another entry');
    window.RewindCreatorDirectory.refresh(false, 'replace');
    window.RewindCreatorDirectory.applied({ q: 'latest', kind: 'all', sort: 'videos', page: 1 }, 1);
    assert.equal(urls.length, pushed, 'initial normalization must replace');
    assert.equal(replacements.length, 2);
	listeners.get('datastar-fetch')({ detail: { type: 'error', el: { id: 'creator-management' } } });
	assert.equal(state.creatorLoadFailed, true);
	assert.equal(state.creatorSuggestionFailed, true);
	window.RewindCreatorDirectory.refresh(false);
	assert.equal(state.creatorLoadFailed, false);
  } finally {
    for (const key of ['window', 'document', 'location', 'history', 'scrollX', 'scrollY', 'CustomEvent']) delete globalThis[key];
  }
});


test('Creator default ranks archived video counts while explicit sorts remain selected',()=>{
 assert.equal(directoryState({}).sort,'videos');
 assert.equal(directoryState({creatorSort:'name'}).sort,'name');
 assert.equal(directoryState({creatorSort:'storage'}).sort,'storage');
});
