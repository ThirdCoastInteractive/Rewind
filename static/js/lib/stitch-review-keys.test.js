import test from 'node:test';
import assert from 'node:assert/strict';
import { handleReviewPlaybackKey, reviewShortcut } from './stitch-review-keys.js';

function press(key, extra = {}) {
  let prevented = false;
  const event = {
    key,
    code: '',
    metaKey: false,
    ctrlKey: false,
    altKey: false,
    target: null,
    preventDefault() { prevented = true; },
    ...extra,
  };
  return { action: reviewShortcut(event), prevented };
}

test('review queue shortcuts', () => {
  assert.equal(press('n').action, 'next');
  assert.equal(press('N').action, 'next');
  assert.equal(press('p').action, 'prev');
  assert.equal(press('P').action, 'prev');
  assert.equal(press('a').action, 'approve');
  assert.equal(press('A').action, 'approve');
  assert.equal(press('d').action, 'drop');
  assert.equal(press('D').action, 'drop');
  assert.equal(press('d', { target: { tagName: 'TEXTAREA' } }).action, '');
  assert.equal(press('f').action, 'filter');
  assert.equal(press('F').action, 'filter');
  assert.equal(press('s').action, 'list');
  assert.equal(press('S').action, 'list');
  assert.equal(press('1').action, 'issue:1');
  assert.equal(press('9').action, 'issue:9');
  assert.equal(press('0').action, 'issue:10');
  assert.equal(press('-').action, 'issue:11');
  assert.equal(press('Digit1').action, 'issue:1');
  assert.equal(press('Digit9').action, 'issue:9');
  assert.equal(press('Digit0').action, 'issue:10');
  assert.equal(press('Minus').action, 'issue:11');
  assert.equal(press('', { code: 'Digit1' }).action, 'issue:1');
  assert.equal(press('', { code: 'Digit0' }).action, 'issue:10');
  assert.equal(press('', { code: 'Minus' }).action, 'issue:11');
  assert.equal(press('n').prevented, true);
  assert.equal(press('1').prevented, true);
  assert.equal(press('0').prevented, true);
  assert.equal(press('-').prevented, true);
  const arrow = press('ArrowRight');
  assert.equal(arrow.action, '');
  assert.equal(arrow.prevented, false);
  const typed = press('n', { target: { tagName: 'SPAN', parentElement: { tagName: 'TEXTAREA' } } });
  assert.equal(typed.action, '');
  assert.equal(typed.prevented, false);
  assert.equal(press('a', { target: { tagName: 'TEXTAREA' } }).action, '');
  const modified = press('n', { ctrlKey: true });
  assert.equal(modified.action, '');
  assert.equal(modified.prevented, false);
  assert.equal(press('n', { metaKey: true }).action, '');
  assert.equal(press('n', { altKey: true }).action, '');
});

test('review playback keys use the player clock without stealing review or typing keys', () => {
  const calls = [];
  const player = {
    paused: true, duration: 60, currentTime: 8, volume: .99,
    seekTo: time => calls.push(time),
    setVolume: value => calls.push(value),
  };
  const stage = {
    __stitchLivePlayer: player,
    querySelector: selector => ({ click: () => calls.push(selector) }),
  };
  const key = (key, options = {}) => {
    let handled = false;
    handleReviewPlaybackKey({ key, target: {}, preventDefault() { handled = true; }, ...options }, stage);
    return handled;
  };
  for (const name of [' ', 'K', 'MediaPlayPause', ',', '.', 'M']) assert.ok(key(name));
  assert.deepEqual(calls.splice(0), [
    ...Array(3).fill('[data-transport="play"]'), '[data-transport="prev"]',
    '[data-transport="next"]', '[data-transport-mute]',
  ]);
  for (const name of ['j', 'l', 'Home', 'End', 'ArrowLeft', 'ArrowUp']) assert.ok(key(name));
  assert.ok(key('ArrowRight', { shiftKey: true }));
  assert.deepEqual(calls.splice(0), [0, 18, 0, 60, 3, 1, 38]);
  player.paused = false;
  for (const name of [',', '.', 'n', 'd', 'a', '1', 'f']) assert.equal(key(name), false);
  for (const options of [{ctrlKey: true}, {altKey: true}, {metaKey: true}, {defaultPrevented: true},
    {target: {tagName: 'TEXTAREA'}}, {target: {isContentEditable: true}}]) {
    assert.equal(key('k', options), false);
  }
  assert.deepEqual(calls, []);
});
