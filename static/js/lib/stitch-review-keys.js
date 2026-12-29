import { keyboardSeekTarget } from './playback-controls.js';
import { clampSeek } from './playback-timeline.js';

const FIELD = new Set(['INPUT', 'TEXTAREA', 'SELECT']);

function inField(target) {
  for (let node = target; node; node = node.parentElement) {
    const tag = String(node.tagName || '').toUpperCase();
    if (FIELD.has(tag)) return true;
    if (node.isContentEditable) return true;
    const marked = typeof node.getAttribute === 'function' ? node.getAttribute('contenteditable') : node.contentEditable;
    if (marked === '' || marked === 'true' || marked === 'plaintext-only') return true;
  }
  return false;
}

function issueToken(token) {
  if (typeof token !== 'string') return '';
  if (token.length === 1 && token >= '1' && token <= '9') return `issue:${token}`;
  if (token === '0' || token === 'Digit0') return 'issue:10';
  if (/^Digit[1-9]$/.test(token)) return `issue:${token.slice(5)}`;
  return '';
}

function actionFor(event) {
  const key = event.key;
  const code = event.code || '';
  if (key === 'n' || key === 'N') return 'next';
  if (key === 'p' || key === 'P') return 'prev';
  if (key === 'a' || key === 'A') return 'approve';
  if (key === 'd' || key === 'D') return 'drop';
  if (key === 'f' || key === 'F') return 'filter';
  if (key === 's' || key === 'S') return 'list';
  const issue = issueToken(key) || issueToken(code);
  if (issue) return issue;
  if (key === '-' || key === 'Minus' || code === 'Minus') return 'issue:11';
  return '';
}

export function reviewShortcut(event) {
  if (!event || inField(event.target) || event.metaKey || event.ctrlKey || event.altKey) return '';
  const action = actionFor(event);
  if (!action) return '';
  event.preventDefault();
  return action;
}

// Use the mounted player's clock for both source previews and rendered files.
// The scrubber handles its own arrows first and keeps focus after a drag.
export function handleReviewPlaybackKey(event, stage) {
  const player = stage?.__stitchLivePlayer;
  if (!player || event.defaultPrevented || event.metaKey || event.ctrlKey || event.altKey) return;
  if (inField(event.target) && !event.target.hasAttribute?.('data-transport-scrub')) return;
  const key = event.key;
  const lower = key.toLowerCase();
  const click = selector => stage.querySelector(selector)?.click();
  if (key === ' ' || lower === 'k' || key === 'MediaPlayPause') {
    if (key === ' ' && event.target.closest?.('button, a')) return;
    if (!event.repeat) click('[data-transport="play"]');
  } else if (lower === 'm') {
    if (!event.repeat) click('[data-transport-mute]');
  } else if (lower === 'c') {
    if (!event.repeat) click('[data-transport-captions]:not([hidden])');
  } else if (key === 'ArrowUp' || key === 'ArrowDown') {
    player.setVolume(Math.max(0, Math.min(1, player.volume + (key === 'ArrowUp' ? .05 : -.05))));
  } else if (key === '<' || key === '>') {
    const rate = stage.querySelector('[data-transport-rate]');
    if (!rate) return;
    const next = rate.options[rate.selectedIndex + (key === '>' ? 1 : -1)];
    if (next) player.setPlaybackRate(Number(next.value));
  } else if ((key === ',' || key === '.') && player.paused) {
    click(key === ',' ? '[data-transport="prev"]' : '[data-transport="next"]');
  } else {
    if (!Number.isFinite(player.duration) || player.duration <= 0) return;
    const back = lower === 'j' || key === 'MediaTrackPrevious';
    const forward = lower === 'l' || key === 'MediaTrackNext';
    const target = back || forward
      ? clampSeek(player.currentTime + (back ? -10 : 10), player.duration)
      : keyboardSeekTarget(key, event.shiftKey, player.currentTime, player.duration);
    if (target === null) return;
    player.seekTo(target);
  }
  event.preventDefault();
}
