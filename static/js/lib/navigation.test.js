import test from 'node:test';
import assert from 'node:assert/strict';
import { readFile } from 'node:fs/promises';
import vm from 'node:vm';

function node(properties) {
  return {...properties,attributes:{},setAttribute(key,value){this.attributes[key]=value},removeAttribute(key){delete this.attributes[key]}};
}
async function shell(path) {
  const summaries=['library','research','studio','activity','admin','account'].map(navArea=>node({dataset:{navArea}}));
  const links=['/videos','/review','/creators','/visual','/clips','/stitch','/show-notes','/jobs','/exports','/admin','/admin/processing','/admin/exports','/settings'].map(path=>node({dataset:{},href:'http://localhost'+path}));
  const document=new EventTarget();
  document.querySelectorAll=selector=>selector.includes('[data-nav-area]')?summaries:links;
  const root={dataset:{pageTitle:'Fixture',pageFullscreen:'false'}};
  document.getElementById=id=>id==='page-content'?root:null;
  document.body={classList:{toggle(){}}};
  const window=new EventTarget();
  const location=new URL('http://localhost'+path);
  vm.runInContext(await readFile(new URL('./navigation.js',import.meta.url),'utf8'),vm.createContext({window,document,location,URL,AbortController,CustomEvent,console}));
  document.dispatchEvent(new Event('DOMContentLoaded'));
  return {summaries,links,window,location};
}

function selectedAreas(summaries) {
  return summaries.filter(summary=>summary.attributes['aria-current']==='true').map(summary=>summary.dataset.navArea);
}
test('Clipping is selected in Studio after a partial navigation',async()=>{
  const state=await shell('/videos');
  state.location.pathname='/clipping';
  state.window.RewindNavigation.afterSwap();
  assert.deepEqual(selectedAreas(state.summaries),['studio']);
});
test('single-header area disclosures distinguish research, studio and nested library routes',async()=>{
 for(const [path,area] of [['/channels/analyze','research'],['/channels/analyze/123','research'],['/channels/123','library'],['/creators/123','library'],['/videos/123/cut','studio'],['/clips','studio'],['/show-notes/123','studio'],['/exports','activity'],['/jobs/123','activity'],['/agents','activity'],['/calendar','studio'],['/timeline','research'],['/settings','account']]){
  const state=await shell(path);
  assert.deepEqual(selectedAreas(state.summaries),[area]);
 }
});

test('Videos and Review select direct destinations after partial swaps', async () => {
  const state = await shell('/videos/123');
  assert.deepEqual(selectedAreas(state.summaries), []);
  const videos = state.links.find(link => link.href.endsWith('/videos'));
  const review = state.links.find(link => link.href.endsWith('/review'));
  assert.equal(videos.attributes['aria-current'], 'page');
  state.location.pathname = '/review/approved';
  state.window.RewindNavigation.afterSwap();
  assert.deepEqual(selectedAreas(state.summaries), []);
  assert.equal(review.attributes['aria-current'], 'page');
  assert.equal(videos.attributes['aria-current'], undefined);
});

test('processing and export maintenance select Admin',async()=>{
 let state=await shell('/admin/processing');
 assert.deepEqual(selectedAreas(state.summaries),['admin']);
 assert.equal(state.links.find(link=>link.href==='http://localhost/admin').attributes['aria-current'],undefined);
 assert.equal(state.links.find(link=>link.href==='http://localhost/admin/processing').attributes['aria-current'],'page');
 state=await shell('/admin/exports');
 assert.deepEqual(selectedAreas(state.summaries),['admin']);
});

test('submit uses the clicked button formaction', async () => {
  class HTMLFormElement extends EventTarget {
    constructor() {
      super();
      this.action = 'http://localhost/settings/cookies?section=connections';
      this.id = '';
      this.attributes = { method: 'post' };
    }
    getAttribute(name) { return Object.hasOwn(this.attributes, name) ? this.attributes[name] : null; }
    hasAttribute(name) { return Object.hasOwn(this.attributes, name); }
    setAttribute(name, value) { this.attributes[name] = String(value); }
    getElementById() { return null; }
  }
  const document = new HTMLFormElement();
  const window = new EventTarget();
  window.__dsAPI = {};
  const location = new URL('http://localhost/settings');
  vm.runInContext(await readFile(new URL('./navigation.js', import.meta.url), 'utf8'), vm.createContext({
    window, document, location, URL, AbortController, CustomEvent, console, HTMLFormElement, CSS: { escape: value => value },
  }));
  let posted = '';
  window.addEventListener('rewind-submit', event => { posted = event.detail.url; });
  const submitter = { getAttribute(name) { return name === 'formaction' ? '/settings/cookies/delete?section=connections' : ''; } };
  const event = new Event('submit', { cancelable: true });
  Object.defineProperty(event, 'submitter', { value: submitter });
  document.dispatchEvent(event);
  assert.equal(event.defaultPrevented, true);
  assert.equal(posted, '/settings/cookies/delete?section=connections');
});

test('partial swaps update the persistent disclosure and destination selections',async()=>{
 const state=await shell('/creators/123');
 const header=state.summaries;
 state.location.pathname='/stitch';
 state.window.RewindNavigation.afterSwap();
 assert.equal(state.summaries,header);
 assert.deepEqual(selectedAreas(state.summaries),['studio']);
 assert.equal(state.links.find(link=>link.href==='http://localhost/stitch').attributes['aria-current'],'page');
 assert.equal(state.links.find(link=>link.href==='http://localhost/creators').attributes['aria-current'],undefined);
 state.location.pathname='/settings';
 state.window.RewindNavigation.afterSwap();
 assert.deepEqual(selectedAreas(state.summaries),['account']);
});
