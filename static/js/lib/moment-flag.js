import { listen, onPageCleanup, pageFetch, pageTimeout, clearPageTimeout } from './page-scope.js';
import { formatTime } from './utils.js';

// The press clock picks the moment. A deliberate hold also records the release clock.
export function installMomentFlag(player, button) {
  const status = player.container.querySelector('[data-moment-flag-status]');
  let press = null;
  let messageTimer;
  let latestSave = 0;

  function message(text, clearAfter = 0) {
    clearPageTimeout(messageTimer);
    status.textContent = text;
    if (clearAfter) messageTimer = pageTimeout(() => { status.textContent = ''; }, clearAfter);
  }

  function begin(input) {
    const time = player.clockTime();
    if (press || button.disabled || !Number.isFinite(time) || time < 0) return;
    press = { input, time, began: performance.now() };
    player.showControls();
    button.classList.add('is-marking');
    message('Release to flag this moment or keep holding through the passage.');
  }

  function cancel() {
    if (!press) return;
    press = null;
    button.classList.remove('is-marking');
    message('');
  }

  async function finish(input) {
    if (!press || press.input !== input) return;
    const { time, began } = press;
    const end = player.clockTime();
    const duration = performance.now() - began >= 400 && end > time ? end - time : null;
    cancel();
    const clock = duration ? `${formatTime(time)}–${formatTime(end)}` : formatTime(time);
    const ticket = ++latestSave;
    message(`Saving flag at ${clock}…`);
    try {
      const response = await pageFetch(`/api/videos/${encodeURIComponent(player.videoID)}/markers`, {
        method: 'POST',
        headers: { 'Content-Type': 'application/json', Accept: 'application/json' },
        body: JSON.stringify({ timestamp: time, duration, flag_for_review: true }),
        keepalive: true,
        redirect: 'error',
      });
      if (!response.ok) throw new Error('Flag was not saved');
      if (!button.isConnected) return;
      document.dispatchEvent(new CustomEvent('rewind-markers-changed', { detail: player.videoID }));
      if (ticket === latestSave && !press) message(`Flagged ${clock} for review`, 3000);
    } catch {
      if (button.isConnected) message(`Could not save the flag at ${clock}. Try again.`, 7000);
    }
  }

  listen(button, 'pointerdown', event => {
    if (!event.isPrimary || event.button !== 0) return;
    begin(event.pointerId);
    button.setPointerCapture(event.pointerId);
  });
  listen(button, 'pointerup', event => {
    if (press?.input !== event.pointerId) return;
    const rect = button.getBoundingClientRect();
    if (event.clientX < rect.left || event.clientX > rect.right || event.clientY < rect.top || event.clientY > rect.bottom) cancel();
    else void finish(event.pointerId);
  });
  listen(button, 'lostpointercapture', event => { if (press?.input === event.pointerId) cancel(); });
  listen(button, 'pointercancel', cancel);
  listen(button, 'contextmenu', event => event.preventDefault());
  // Native keyboard and assistive activations can issue a click without pointer events.
  listen(button, 'click', event => {
    if (event.detail !== 0) return;
    begin('click');
    void finish('click');
  });
  listen(document, 'keyup', event => { void finish(event.code || event.key); });
  listen(document, 'visibilitychange', () => { if (document.hidden) cancel(); });
  listen(window, 'blur', cancel);
  listen(player.video, 'seeking', cancel);
  listen(player.video, 'emptied', cancel);
  onPageCleanup(cancel);
  return { begin, cancel, get active() { return press !== null; } };
}
