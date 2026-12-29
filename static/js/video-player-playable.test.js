import test from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { detachDVR, dvrStartPosition, targetDVR } from './lib/live-dvr.js';

const source = readFileSync(new URL('./video-player.js', import.meta.url), 'utf8');
const timer = { callback: null, clears: 0 };
const scheduleTimeout = callback => { timer.callback = callback; return 1; };
const cancelTimeout = id => { if (id) timer.clears += 1; };
function method(name, nextName) {
  const start = source.indexOf(`  ${name}(`);
  const end = source.indexOf(`  ${nextName}(`, start + 1);
  assert.ok(start >= 0 && end > start, `could not locate ${name}`);
  return source.slice(start, end);
}

const Harness = new Function('detachDVR', 'PLAYABLE_NEAR_END_SECONDS', 'pageTimeout', 'clearPageTimeout', `return class {\n${[
  method('outputPaused', 'clockTime'),
  method('playbackDuration', 'startPlayableWatch'),
  method('stopDVR', 'stopPlayableWatch'),
  method('stopPlayableWatch', 'applyPlayableState'),
  method('applyPlayableState', 'refreshPlayableMediaIfNeeded'),
  method('refreshPlayableMediaIfNeeded', 'paintPlayableDuration'),
  method('shouldExtendGrowingMedia', 'refreshGrowingMedia'),
  method('refreshGrowingMedia', 'seekMedia'),
].join('\n')}\n}`)(detachDVR, 2, scheduleTimeout, cancelTimeout);

test('DVR starts on the recording clock and honors explicit zero over a saved position', () => {
  assert.equal(dvrStartPosition(0, 900, 45000), 0);
  assert.equal(dvrStartPosition(NaN, 900, 45000), 900);
  assert.equal(dvrStartPosition(NaN, 44999, 45000), 0);
  assert.equal(dvrStartPosition(300, 900, 45000), 300);
});

function pendingPlayer() {
  const calls = [];
  const transport = {seekTo: t => calls.push(['seek', t]), cancelSeek: () => calls.push(['cancel'])};
  const Player = new Function('targetDVR', 'mediaPlayback', `return class {
    ${method('watchLoadState', 'attachEventListeners')}
    ${method('clockTime', 'syncWakeLock')}
    ${method('seekMedia', 'seekToTime')}
    ${method('restoreSavedPosition', 'saveCurrentPosition')}
  }`)(targetDVR, () => transport);
  const video = Object.assign(new EventTarget(), {currentTime: 0, paused: true, readyState: 0, duration: NaN});
  const player = Object.assign(new Player(), {
    _dvr: {hls: {startLoad: t => calls.push(['range', t])}},
    container: {dataset: {savedPosition:'120'}, querySelector() {return null;}},
    video, updateProgress() {}, updateBuffered() {},
    setLoadState(state) {this.state = state;},
  });
  player.watchLoadState();
  return {player, video, calls};
}

test('a seek made during startup supersedes saved time and an in-flight fragment', () => {
  const {player, video, calls} = pendingPlayer();
  player.seekMedia(1000);
  assert.equal(player._dvr.target, 1000);
  assert.equal(player.state, 'timeline');
  player._dvr.started = true;
  player.seekMedia(23456);
  assert.equal(player.clockTime(), 23456);
  assert.deepEqual(calls, [['range', 23456]]);
  video.readyState = 1;
  video.duration = 30000;
  player.restoreSavedPosition();
  assert.deepEqual(calls.at(-1), ['seek', 23456]);
  video.readyState = 3;
  video.dispatchEvent(new Event('canplay'));
  assert.equal(player.state, 'frame', 'early canplay must not erase the seek');
  video.currentTime = 23456;
  video.dispatchEvent(new Event('seeked'));
  assert.equal(player.state, 'ready');
  player.restoreSavedPosition();
  assert.equal(calls.length, 2, 'later metadata must not repeat the saved position');
});

test('DVR queues a just-published target until the playlist catches up', () => {
  const {player, video, calls} = pendingPlayer();
  Object.assign(video, {readyState: 3, duration: 900});
  player.seekMedia(908);
  assert.equal(player.state, 'extending');
  assert.deepEqual(calls, [['cancel']]);
  video.duration = 912;
  video.dispatchEvent(new Event('durationchange'));
  assert.deepEqual(calls.at(-1), ['seek', 908]);
  video.currentTime = 908;
  video.dispatchEvent(new Event('seeked'));
  assert.equal(player.state, 'ready');
  video.paused = false;
  video.dispatchEvent(new Event('waiting'));
  assert.equal(player.state, 'buffering');
  video.dispatchEvent(new Event('playing'));
  assert.equal(player.state, 'ready');
});

function player({ open, prefix, duration = 0, mediaDuration = 120 }) {
  const state = { isConnected: true, dataset: { ingestOpen: String(open), playableThrough: String(prefix), authoritativeDuration: String(duration || (open ? prefix : 0)), finalDuration: String(duration) } };
  const metadata = { dataset: { finalDuration: String(duration) } };
  const container = {
    dataset: { ingestOpen: String(open), duration: String(open ? prefix : duration || prefix) },
    querySelector(selector) { return selector === '[data-playable-state]' ? state : selector === '[data-metadata-duration]' ? metadata : null; },
  };
  const video = { duration: mediaDuration, currentTime: 89, paused: true, ended: false };
  const subject = Object.assign(new Harness(), {
    container, video, _playableState: state,
    paintPlayableDuration() {},
    loadedMediaEnd() { return this.loadedEnd ?? video.duration; },
    refreshGrowingMedia() { this.refreshes = (this.refreshes || 0) + 1; },
  });
  return subject;
}

test('DVR updates do not reload the media, cleanup releases the demuxer', () => {
  const subject = player({open:true, prefix:240, mediaDuration:90});
  subject._playableState.dataset.dvr = 'true';
  let destroyed = 0;
  subject.startDVR = () => { subject._dvr ??= { hls: { destroy() { destroyed++; } } }; };
  subject.applyPlayableState();
  subject.refreshPlayableMediaIfNeeded(219);
  assert.equal(subject.refreshes, undefined);
  subject.stopPlayableWatch();
  assert.equal(destroyed, 1);
});

function lifecyclePlayer({ paused, ended, currentTime, targetTime }) {
  timer.callback = null;
  timer.clears = 0;
  const handlers = new Map();
  const source = {
    src: '/api/videos/fixture/stream',
    getAttribute() { return this.src; },
    setAttribute(_name, value) { this.src = value; },
  };
  const video = {
    currentTime, paused, ended, playbackRate: 1.75, duration: 90, loadCount: 0, playCount: 0,
    querySelector() { return source; },
    addEventListener(type, callback) { handlers.set(type, callback); },
    removeEventListener(type) { handlers.delete(type); },
    load() { this.loadCount += 1; },
    play() { this.playCount += 1; this.paused = false; return Promise.resolve(); },
  };
  const subject = Object.assign(new Harness(), {
    video,
    container: { dataset: { duration: '120' } },
    playbackDuration() { return 120; },
    paintPlayableDuration() {},
  });
  subject.refreshGrowingMedia(targetTime);
  return {
    subject, video, source, handlers,
    emit(type) { handlers.get(type)?.(); },
  };
}

test('open ingest with no published prefix does not trust media duration', () => {
  const subject = player({ open: true, prefix: 0, mediaDuration: 600 });
  assert.equal(subject.playbackDuration(), 0);
});

test('closed state retains the server duration until loaded metadata reaches it', () => {
  const subject = player({ open: false, prefix: 90, duration: 240, mediaDuration: 90 });
  subject.applyPlayableState();
  assert.equal(subject.container.dataset.finalDuration, '240');
  assert.equal(subject.playbackDuration(), 240);
  subject.video.duration = 240;
  assert.equal(subject.playbackDuration(), 240);
});

test('same-prefix EOF rechecks refresh stale media and closed media can catch up', () => {
  const open = player({ open: true, prefix: 90, mediaDuration: 90 });
  open.loadedEnd = 60;
  open.video.ended = true;
  open.refreshPlayableMediaIfNeeded();
  assert.equal(open.refreshes, 1);

  const closed = player({ open: false, prefix: 90, duration: 240, mediaDuration: 90 });
  closed.loadedEnd = 90;
  closed.video.currentTime = 90;
  closed.video.ended = true;
  closed.refreshPlayableMediaIfNeeded();
  assert.equal(closed.refreshes, 1);
});

test('paused seek into a newly published prefix also refreshes the stale stream', () => {
  const subject = player({ open: true, prefix: 90, mediaDuration: 90 });
  subject.loadedEnd = 60;
  subject.video.currentTime = 10;
  subject.refreshPlayableMediaIfNeeded(80);
  assert.equal(subject.refreshes, 1);
});

test('refresh preserves time and rate and resumes after natural EOF', () => {
  const player = lifecyclePlayer({ paused: true, ended: true, currentTime: 90 });
  assert.equal(player.video.loadCount, 1);
  player.emit('loadedmetadata');
  assert.equal(player.video.currentTime, 90);
  player.emit('canplay');
  assert.equal(player.video.currentTime, 90);
  assert.equal(player.video.playbackRate, 1.75);
  assert.equal(player.video.playCount, 1, 'natural EOF should continue into newly available media');
  assert.equal(player.subject._refreshingMedia, false);
  assert.equal(player.handlers.size, 0, 'settled refresh listeners should be removed');
});

test('paused seek stays paused; cleanup aborts listeners and media errors allow retry', () => {
  const player = lifecyclePlayer({ paused: true, ended: true, currentTime: 20, targetTime: 80 });
  player.emit('loadedmetadata');
  assert.equal(player.video.currentTime, 80, 'requested seek target should survive stream reload');
  player.emit('canplay');
  assert.equal(player.video.paused, true, 'paused seek should not resume playback');
  assert.equal(player.video.playCount, 0);

  player.subject.refreshGrowingMedia();
  player.emit('error');
  assert.equal(player.subject._refreshingMedia, false, 'media error should release refresh lock');
  assert.equal(player.handlers.size, 0, 'error should remove temporary listeners');
  player.subject.refreshGrowingMedia();
  assert.equal(player.video.loadCount, 3, 'a later retry should reload the stream');

  let disconnected = false;
  player.subject._playableObserver = { disconnect() { disconnected = true; } };
  player.subject.stopPlayableWatch();
  assert.equal(disconnected, true);
  assert.equal(player.subject._refreshingMedia, false);
  assert.equal(player.handlers.size, 0, 'cleanup should abort pending refresh listeners');
  assert.ok(timer.clears > 0, 'cleanup should cancel the refresh timeout');
});
