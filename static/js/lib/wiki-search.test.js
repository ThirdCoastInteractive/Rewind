import test from 'node:test';
import assert from 'node:assert/strict';
import { wikiSearchURL } from './wiki-search.js';
test('Wiki query normalization preserves text and excludes accumulated global signals', () => {
  assert.equal(wikiSearchURL('/wiki?q=%20a%20b%20&results=1&datastar=secret'), '/wiki?q=a+b');
  assert.equal(wikiSearchURL('/wiki?q= ', true), '/wiki?results=1');
});
test('Topic search retains the active filters and treats the results flag as request-only', () => {
  const href = '/wiki/topic?q=%20a%20b%20&view=cards&status=thin&status=real&cursor=25&results=1&datastar=secret';
  assert.equal(wikiSearchURL(href), '/wiki/topic?cursor=25&q=a+b&status=thin&status=real&view=cards');
  assert.equal(wikiSearchURL(href, true), '/wiki/topic?cursor=25&q=a+b&results=1&status=thin&status=real&view=cards');
  assert.equal(wikiSearchURL('/wiki/topic?q= ', true), '/wiki/topic?results=1');
});
test('Wiki uses one cancellable request owner and only publishes the latest query', async () => {
  const state = {}, events = [], calls = [], listeners = new Map();
  globalThis.window = { __dsAPI: { mergePatch: value => Object.assign(state, value) } };
  globalThis.document = { getElementById: () => ({ dispatchEvent: e => events.push(e.type), elements: {q:{value:''}} }), addEventListener: (type, fn) => listeners.set(type, fn) };
  globalThis.location = {href:'http://localhost/wiki',pathname:'/wiki',search:''};
  globalThis.history = {state:{}, pushState: (_s,_t,url)=>calls.push(url),replaceState:()=>{}};
  globalThis.scrollX = globalThis.scrollY = 0;
  globalThis.CustomEvent = class {constructor(type){this.type=type;}};
  try {
    await import('./wiki-search.js?test');
    window.RewindWiki.load('/wiki?q=old'); window.RewindWiki.load('/wiki?q=new');
    window.RewindWiki.applied('/wiki?q=old'); assert.deepEqual(calls,[]);
    window.RewindWiki.applied('/wiki?q=new'); assert.deepEqual(calls,['/wiki?q=new']);
    assert.deepEqual(events,['wiki-refresh','wiki-refresh']);
    window.RewindWiki.load('/wiki?q=*');
    window.RewindWiki.applied('/wiki?q=%2A');
    assert.deepEqual(calls,['/wiki?q=new','/wiki?q=*']);
    assert.equal(window.RewindWiki.restore('/videos'),false);
    listeners.get('datastar-fetch')({detail:{type:'error',el:{id:'wiki-search-owner'}}});
    assert.equal(state.wikiFailed,true); assert.equal(state.wikiLoading,false);
  } finally {for(const key of ['window','document','location','history','scrollX','scrollY','CustomEvent'])delete globalThis[key];}
});
