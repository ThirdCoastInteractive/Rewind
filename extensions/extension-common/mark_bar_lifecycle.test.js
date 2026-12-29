import test from 'node:test';
import assert from 'node:assert/strict';
import fs from 'node:fs';
import vm from 'node:vm';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

const here = path.dirname(fileURLToPath(import.meta.url));
const source = fs.readFileSync(path.join(here, 'rewind_common.js'), 'utf8');

class FakeElement {
  constructor(tag) {
    this.tagName = tag;
    this.children = [];
    this.parentNode = null;
    this.attrs = {};
    this.styles = {};
    this.style = { setProperty: (key, value) => { this.styles[key] = value; } };
    this.listeners = {};
    this.textContent = '';
    this.open = false;
  }
  setAttribute(k, v) { this.attrs[k] = String(v); }
  appendChild(child) { return this.insertBefore(child, null); }
  insertBefore(child, before) {
    if (child.parentNode) child.parentNode.removeChild(child);
    const at = before ? this.children.indexOf(before) : -1;
    if (at < 0) this.children.push(child); else this.children.splice(at, 0, child);
    child.parentNode = this;
    return child;
  }
  removeChild(child) {
    const at = this.children.indexOf(child);
    if (at >= 0) this.children.splice(at, 1);
    child.parentNode = null;
    return child;
  }
  get nextSibling() {
    if (!this.parentNode) return null;
    return this.parentNode.children[this.parentNode.children.indexOf(this) + 1] || null;
  }
  get firstChild() { return this.children[0] || null; }
  focus() { this.focused = true; }
  get parentElement() { return this.parentNode; }
  attachShadow() { this.shadowRoot = new FakeElement('shadow'); return this.shadowRoot; }
  addEventListener(name, fn) { this.listeners[name] = fn; }
  removeEventListener(name) { delete this.listeners[name]; }
  removeAttribute(k) { delete this.attrs[k]; }
  querySelector() { return null; }
}

function createPage(initialURL) {
  const root = new FakeElement('html');
  const body = new FakeElement('body');
  root.appendChild(body);
  const below = new FakeElement('div');
  const metadata = new FakeElement('metadata');
  below.appendChild(metadata);
  const player = new FakeElement('player');
  body.appendChild(player);
  const controls = new FakeElement('controls');
  player.appendChild(controls);
  const video = Object.assign(new FakeElement('video'), {
    currentTime: 5,
    duration: 90,
    readyState: 4,
    currentSrc: 'https://youtube.test/video.mp4',
    isConnected: true
  });
  player.appendChild(video);
  let currentURL = new URL(initialURL);
  const docListeners = {};
  let observerCount = 0;
  const observations = [];
  const nodes = { '#movie_player video': null, '#movie_player .ytp-right-controls': null, 'ytd-watch-metadata': null, '#below': null, video: null };
  const document = {
    documentElement: root,
    createElement: (tag) => new FakeElement(tag),
    querySelector: (selector) => nodes[selector] || null,
    addEventListener(name, fn) { docListeners[name] = fn; },
    removeEventListener(name) { delete docListeners[name]; }
  };
  const page = {
    document,
    window: null,
    self: null,
    location: { get href() { return currentURL.href; }, set href(value) { currentURL = new URL(value); } },
    URL,
    Date,
    Promise,
    JSON,
    Number,
    String,
    Math,
    Uint8Array,
    listeners: {},
    addEventListener(name, fn) { this.listeners[name] = fn; },
    removeEventListener(name) { delete this.listeners[name]; },
    setTimeout(fn) { return setTimeout(fn, 0); },
    clearTimeout(id) { clearTimeout(id); },
    MutationObserver: class {
      constructor(callback) { this.callback = callback; observerCount++; }
      observe(rootNode, options) {
        this.rootNode = rootNode;
        this.options = options;
        observations.push({ rootNode, options, observer: this });
      }
      disconnect() { this.rootNode = null; }
    },
    fetch() { throw new Error('unexpected fetch'); }
  };
  page.window = page;
  page.self = page;
  vm.runInNewContext(source, page);
  return {
    page,
    nodes,
    root,
    below,
    body,
    player,
    controls,
    metadata,
    video,
    tick() { docListeners['yt-navigate-finish']?.(); },
    observerCount: () => observerCount,
    observations,
    route(url, isWatch) {
      page.location.href = url;
      nodes['#movie_player video'] = isWatch ? video : null;
      nodes['#movie_player .ytp-right-controls'] = isWatch ? controls : null;
      nodes['ytd-watch-metadata'] = isWatch ? metadata : null;
      nodes['#below'] = isWatch ? below : null;
      video.isConnected = isWatch;
    },
    routeOther(url, hasVideo) {
      page.location.href = url;
      nodes.video = hasVideo ? video : null;
      video.isConnected = hasVideo;
    }
  };
}

test('mark controls mount in YouTube native controls on watch pages and tear down on SPA navigation', () => {
  const p = createPage('https://www.youtube.com/feed/subscriptions');
  p.page.RewindCommon.mountMarkBar();
  assert.equal(p.root.children.length, 1, 'subscriptions page has no controls');

  p.route('https://www.youtube.com/watch?v=abc', true);
  p.tick();
  const host = p.controls.children.find((node) => node.attrs['data-rewind-marks'] !== undefined);
  assert.ok(host, 'watch controls are mounted in the native control bar');
  assert.equal(host.parentNode, p.controls);
  assert.equal(host.nextSibling, null);
  assert.notEqual(host.styles.position, 'fixed', 'no fixed overlay positioning is applied');
  const details = host.shadowRoot.children[1].children[0];
  assert.equal(details.tagName, 'details', 'compact control opens collapsed actions');
  assert.equal(details.open, false, 'player menu stays closed until opened');
  const labels = details.children[1].children.map((node) => node.textContent);
  assert.deepEqual(labels.slice(0, 3), ['Clip last 30s', 'Mark start', 'Archive']);

  p.page.RewindCommon.mountMarkBar();
  assert.equal(p.controls.children.filter((node) => node.attrs['data-rewind-marks'] !== undefined).length, 1, 'mount is idempotent');

  p.route('https://www.youtube.com/feed/subscriptions', false);
  p.tick();
  assert.equal(p.controls.children.length, 0, 'feed navigation removes the controls');

  p.route('https://www.youtube.com/watch?v=next', true);
  p.tick();
  assert.equal(p.controls.children.filter((node) => node.attrs['data-rewind-marks'] !== undefined).length, 1, 'returning to watch does not duplicate controls');
  const scoped = p.observations.filter((row) => row.observer.rootNode);
  assert.equal(scoped.length, 1, 'watch route uses one shallow observer until the player exists');
  assert.equal(scoped[0].rootNode, p.root);
  assert.equal(scoped[0].options.childList, true);
  assert.equal(scoped[0].options.subtree, undefined);
  assert.equal(scoped[0].options.attributes, undefined);
  p.page.listeners.pagehide();
  assert.equal(p.controls.children.length, 0, 'pagehide tears down the mounted controls');
  p.tick();
  assert.equal(p.controls.children.length, 0, 'route events cannot remount while the page is suspended');
  p.page.listeners.pageshow();
  assert.equal(p.controls.children.filter((node) => node.attrs['data-rewind-marks'] !== undefined).length, 1, 'pageshow restores the watch controls');
  p.page.__rewindMarkBarController.destroy();
  assert.equal(Object.keys(p.page.listeners).length, 0, 'destroy removes page lifecycle listeners');
});

test('non-watch YouTube routes and unplayable watch templates never mount controls', () => {
  for (const url of ['https://www.youtube.com/results?search_query=clips', 'https://www.youtube.com/@channel']) {
    const p = createPage(url);
    p.route(url, false);
    p.page.RewindCommon.mountMarkBar();
    p.tick();
    assert.equal(p.root.children.length, 1, `${url} has no controls`);
  }
  const p = createPage('https://www.youtube.com/watch?v=abc');
  p.route('https://www.youtube.com/watch?v=abc', true);
  p.video.readyState = 0;
  p.page.RewindCommon.mountMarkBar();
  p.tick();
  assert.equal(p.controls.children.length, 0, 'unplayable video template has no controls');
});

test('Kick and Twitch keep mark controls on playable channel pages, never on directory pages', () => {
  const kick = createPage('https://kick.com/');
  kick.page.RewindCommon.mountMarkBar();
  kick.routeOther('https://kick.com/', true);
  kick.tick();
  assert.equal(kick.body.children.some((node) => node.attrs['data-rewind-marks'] !== undefined), false, 'Kick homepage has no overlay');
  kick.routeOther('https://kick.com/streamer', true);
  kick.tick();
  const panel = kick.body.children.find((node) => node.attrs['data-rewind-marks'] !== undefined);
  assert.ok(panel, 'Kick channel playback keeps the marking controls');
  assert.equal(panel.nextSibling, null, 'Kick controls stay in normal flow after the player');
  assert.equal(kick.observations.filter((row) => row.observer.rootNode).length, 0, 'Kick playback does not observe the document');

  const twitch = createPage('https://www.twitch.tv/directory');
  twitch.page.RewindCommon.mountMarkBar();
  twitch.routeOther('https://www.twitch.tv/directory', true);
  twitch.tick();
  assert.equal(twitch.body.children.some((node) => node.attrs['data-rewind-marks'] !== undefined), false, 'Twitch directory previews do not get controls');
  twitch.routeOther('https://www.twitch.tv/streamer', true);
  twitch.tick();
  assert.equal(twitch.body.children.some((node) => node.attrs['data-rewind-marks'] !== undefined), true, 'Twitch channel playback keeps the marking controls');
  assert.equal(twitch.observations.filter((row) => row.observer.rootNode).length, 0, 'Twitch playback does not observe the document');
});

test('youtube player observer stays on the player and does not watch subtree class changes', () => {
  const p = createPage('https://www.youtube.com/watch?v=abc');
  p.route('https://www.youtube.com/watch?v=abc', true);
  p.nodes['#movie_player'] = p.player;
  p.page.RewindCommon.mountMarkBar();
  const live = p.observations.filter((row) => row.observer.rootNode);
  assert.equal(live.length, 2);
  const child = live.find((row) => row.options.childList);
  const klass = live.find((row) => row.options.attributes);
  assert.equal(child.rootNode, p.player);
  assert.equal(child.options.subtree, true);
  assert.equal(child.options.attributes, undefined);
  assert.equal(klass.rootNode, p.player);
  assert.equal(klass.options.subtree, undefined);
  assert.equal(klass.options.attributeFilter[0], 'class');
  assert.equal(klass.options.attributeFilter.length, 1);
});
