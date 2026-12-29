import test from 'node:test';
import assert from 'node:assert/strict';
import fs from 'node:fs';
import vm from 'node:vm';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

const here = path.dirname(fileURLToPath(import.meta.url));
const code = fs.readFileSync(path.join(here, 'rewind_common.js'), 'utf8');

function element(tag, opts = {}) {
  const children = opts.children || [];
  return {
    tag,
    className: opts.className || '',
    attrs: opts.attrs || {},
    src: opts.src || '',
    duration: opts.duration,
    currentTime: opts.currentTime,
    seekable: opts.seekable,
    display: opts.display || '',
    offsetWidth: opts.offsetWidth || 0,
    offsetHeight: opts.offsetHeight || 0,
    children,
    childElementCount: children.length,
    textContent: opts.text != null ? opts.text : children.map((child) => child.textContent || '').join(''),
    getAttribute(name) {
      return Object.prototype.hasOwnProperty.call(this.attrs, name) ? this.attrs[name] : null;
    },
    querySelectorAll(sel) {
      if (sel === 'source') return children.filter((child) => child.tag === 'source');
      return [];
    }
  };
}

function flatten(nodes, out = []) {
  for (const node of nodes) {
    out.push(node);
    if (node.children) flatten(node.children, out);
  }
  return out;
}

function hasClass(node, name) {
  return String(node.className || '').split(/\s+/).includes(name);
}

function documentFor(nodes, title) {
  const all = flatten(nodes);
  return {
    title,
    querySelector(sel) {
      const found = this.querySelectorAll(sel);
      return found[0] || null;
    },
    querySelectorAll(sel) {
      if (sel === 'video') return all.filter((node) => node.tag === 'video');
      if (sel === 'span, div, p') {
        return all.filter((node) => node.tag === 'span' || node.tag === 'div' || node.tag === 'p');
      }
      if (sel === '[aria-label], [data-testid]') {
        return all.filter((node) => node.attrs && (node.attrs['aria-label'] || node.attrs['data-testid']));
      }
      if (sel === '.ytp-offline-slate') return all.filter((node) => hasClass(node, 'ytp-offline-slate'));
      if (sel === '.ytp-live') return all.filter((node) => hasClass(node, 'ytp-live'));
      if (sel === '.ytp-live-badge') return all.filter((node) => hasClass(node, 'ytp-live-badge'));
      if (sel === '.ytwPlayerTimeDisplayLiveDot') {
        return all.filter((node) => hasClass(node, 'ytwPlayerTimeDisplayLiveDot'));
      }
      return [];
    }
  };
}

function inspect(href, nodes, { title = '', entries = [] } = {}) {
  const context = {
    document: documentFor(nodes, title),
    location: new URL(href),
    performance: { getEntriesByType: () => entries },
    getComputedStyle(el) {
      return {
        display: el && el.display ? el.display : 'block',
        visibility: 'visible'
      };
    },
    crypto: { getRandomValues(buf) { return buf; } },
    URL,
    fetch() {
      throw new Error('unexpected fetch');
    }
  };
  context.window = context;
  vm.runInNewContext(code, context);
  return JSON.parse(JSON.stringify(context.RewindCommon.inspectPageLive()));
}

const playlist = 'https://video.pscp.tv/live/playlist.m3u8';

test('X broadcast with a LIVE chip is a live archive and keeps the page URL', () => {
  const result = inspect('https://x.com/i/broadcasts/1qxvvenMPMQxB', [
    element('video', { duration: 7200, currentTime: 40 }),
    element('span', { attrs: { 'data-testid': 'liveBadge' }, text: 'LIVE' }),
    element('span', { text: 'Started 2 hours ago' }),
    element('div', { text: 'Limited by Broadcaster' })
  ], {
    title: 'Starship Flight 14 / X',
    entries: [{ name: playlist }]
  });

  assert.deepEqual(result, {
    live: true,
    title: 'Starship Flight 14 / X',
    mediaUrl: '',
    currentTime: 40,
    duration: 7200,
    durationInfinite: false,
    behindLiveSeconds: 0
  });
});

test('an X broadcast needs a live badge or an open-ended player', () => {
  const fromChip = inspect('https://mobile.twitter.com/i/broadcasts/1ZkKzeyrPbaxv', [
    element('div', { attrs: { 'aria-label': 'Live' }, children: [element('span', { text: 'ignored' })] })
  ]);
  const fromTextOnly = inspect('https://www.x.com/i/events/starship', [
    element('p', { text: 'Started 5 minutes ago' }),
    element('span', { text: 'LIVE' })
  ]);
  const fromOpenVideo = inspect('https://twitter.com/i/broadcasts/1yNGaQLWpejGj', [
    element('video', { duration: Infinity })
  ]);

  assert.equal(fromChip.live, true);
  assert.equal(fromTextOnly.live, false);
  assert.equal(fromOpenVideo.live, true);
});

test('an ended X broadcast stays a normal archive', () => {
  const result = inspect('https://x.com/i/broadcasts/1qxvvenMPMQxB', [
    element('video', { duration: 5400, src: playlist }),
    element('span', { text: 'Replay' })
  ], { title: 'Starship Flight 14 / X' });

  assert.equal(result.live, false);
  assert.equal(result.mediaUrl, '');
});

test('an X post is not a broadcast', () => {
  const result = inspect('https://x.com/SpaceX/status/123', [
    element('span', { text: 'LIVE' }),
    element('video', { duration: Infinity })
  ]);
  assert.equal(result.live, false);
});

test('Kick and YouTube live detection still finds an on-air player', () => {
  const kick = inspect('https://kick.com/someuser', [
    element('video', { children: [element('source', { src: playlist })] })
  ]);
  const youtube = inspect('https://www.youtube.com/watch?v=abc', [
    element('div', { className: 'ytp-time-display ytp-live', display: 'none' }),
    element('button', { className: 'ytp-live-badge ytp-button ytp-live-badge-is-livehead', display: 'inline-block' })
  ], { title: 'Live now' });
  const offline = inspect('https://www.youtube.com/@Handle/live', [
    element('div', { className: 'ytp-offline-slate', display: 'block' }),
    element('button', { className: 'ytp-live-badge ytp-button', display: 'none' }),
    element('video')
  ]);

  assert.equal(kick.live, true);
  assert.equal(kick.mediaUrl, playlist);
  assert.equal(youtube.live, true);
  assert.equal(offline.live, false);
});

test('a normal YouTube watch page is not a livestream', () => {
  const result = inspect('https://www.youtube.com/watch?v=8dOLT0VPaBs', [
    element('div', {
      className: 'html5-video-player ytp-livebadge-color paused-mode',
      children: [
        element('button', { className: 'ytp-live-badge ytp-button', display: 'none' }),
        element('span', { className: 'ytp-time-duration', text: '7:51' })
      ]
    })
  ], { title: 'We Have Over $500,000 Worth of Problems - YouTube' });

  assert.equal(result.live, false);
});

test('a hidden YouTube offline slate does not hide an on-air stream', () => {
  const result = inspect('https://www.youtube.com/watch?v=nI725iVsyoQ', [
    element('div', { className: 'ytp-offline-slate', display: 'none' }),
    element('div', { className: 'ytp-time-display notranslate ytp-live', display: 'none' }),
    element('button', {
      className: 'ytp-live-badge ytp-button ytp-live-badge-is-livehead',
      display: 'inline-block',
      offsetWidth: 0
    })
  ]);

  assert.equal(result.live, true);
});

test('distance behind the live edge comes from the player seekable range', () => {
  const video = element('video', {
    duration: Infinity,
    currentTime: 100,
    seekable: { length: 1, end: () => 112.5 }
  });
  const result = inspect('https://www.youtube.com/watch?v=abc', [
    video,
    element('div', { className: 'ytp-time-display ytp-live', display: 'none' })
  ]);

  assert.equal(result.live, true);
  assert.equal(result.durationInfinite, true);
  assert.equal(result.currentTime, 100);
  assert.equal(result.behindLiveSeconds, 12.5);
});

test('VOD and live mark bodies use different clocks', () => {
  const common = loadCommon();
  const body = (input) => JSON.parse(JSON.stringify(common.markRequestBody(input)));
  assert.deepEqual(body({
    url: 'https://www.youtube.com/watch?v=abc',
    live: false,
    startSeconds: 15.126,
    endSeconds: 45.2,
    markedAtUnix: 99,
    behindLiveSeconds: 4,
    windowSeconds: 30
  }), {
    url: 'https://www.youtube.com/watch?v=abc',
    live: false,
    start_seconds: 15.126,
    end_seconds: 45.2,
    marked_at_unix: 0,
    behind_live_seconds: 0
  });

  assert.deepEqual(body({
    url: 'https://kick.com/someuser',
    live: true,
    startSeconds: 4000,
    endSeconds: 4030,
    markedAtUnix: 1729260000.9,
    behindLiveSeconds: 8.44,
    windowSeconds: 30
  }), {
    url: 'https://kick.com/someuser',
    live: true,
    start_seconds: 0,
    end_seconds: 30,
    marked_at_unix: 1729260000,
    behind_live_seconds: 8.44
  });
});

function loadCommon() {
  const context = {
    document: documentFor([], ''),
    location: new URL('https://example.invalid/'),
    performance: { getEntriesByType: () => [] },
    getComputedStyle() { return { display: 'block' }; },
    crypto: { getRandomValues(buf) { return buf; } },
    URL,
    fetch() { throw new Error('unexpected fetch'); }
  };
  context.window = context;
  vm.runInNewContext(code, context);
  return context.RewindCommon;
}
