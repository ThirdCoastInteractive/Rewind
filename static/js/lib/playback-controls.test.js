import assert from 'node:assert/strict';
import { test } from 'node:test';
import { keyboardSeekTarget, syncPlayButton } from './playback-controls.js';

test('the seek keys use shared steps and respect both ends of the media', () => {
  assert.equal(keyboardSeekTarget('ArrowRight', false, 35, 55), 40);
  assert.equal(keyboardSeekTarget('ArrowUp', true, 35, 55), 55);
  assert.equal(keyboardSeekTarget('ArrowLeft', true, 35, 55), 5);
  assert.equal(keyboardSeekTarget('ArrowDown', false, 3, 55), 0);
  assert.equal(keyboardSeekTarget('Home', false, 35, 55), 0);
  assert.equal(keyboardSeekTarget('End', false, 35, 55), 55);
  assert.equal(keyboardSeekTarget('End', false, 35, Infinity), 0);
  assert.equal(keyboardSeekTarget('Escape', false, 35, 55), null);
});

test('the play button changes its accessible name, tooltip, and icon together', () => {
  const attributes = new Map([['aria-label', 'Play']]);
  const classes = new Set(['fa-play', 'fa-solid']);
  const icon = { classList: { toggle(name, on) { return on ? classes.add(name) : classes.delete(name); } } };
  const button = {
    title: 'Play',
    getAttribute: name => attributes.get(name),
    setAttribute: (name, value) => attributes.set(name, value),
    querySelector: () => icon,
  };

  syncPlayButton(button, false);
  assert.equal(button.getAttribute('aria-label'), 'Pause');
  assert.equal(button.title, 'Pause');
  assert.deepEqual(classes, new Set(['fa-pause', 'fa-solid']));

  syncPlayButton(button, true);
  assert.equal(button.getAttribute('aria-label'), 'Play');
  assert.equal(button.title, 'Play');
  assert.deepEqual(classes, new Set(['fa-play', 'fa-solid']));
});
