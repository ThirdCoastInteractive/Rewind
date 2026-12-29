import { clampSeek } from './playback-timeline.js';

// Returns null for keys that do not move the playhead. Each player applies the
// result to its own clock and keeps its own handling for cancelling a scrub.
export function keyboardSeekTarget(key, shiftKey, currentTime, duration) {
  const step = shiftKey ? 30 : 5;
  switch (key) {
    case 'Home': return 0;
    case 'End': return clampSeek(duration, duration);
    case 'ArrowLeft':
    case 'ArrowDown': return clampSeek(currentTime - step, duration);
    case 'ArrowRight':
    case 'ArrowUp': return clampSeek(currentTime + step, duration);
    default: return null;
  }
}

export function syncPlayButton(button, paused) {
  if (!button) return;
  const label = paused ? 'Play' : 'Pause';
  if (button.getAttribute('aria-label') === label && button.title === label) return;
  button.setAttribute('aria-label', label);
  button.title = label;
  const icon = button.querySelector('i');
  icon?.classList.toggle('fa-play', paused);
  icon?.classList.toggle('fa-pause', !paused);
}
