import { mediaPlayback } from './lib/media-playback.js';
import { installStitchLiveStages, releaseStitchLiveStages } from './lib/stitch-live-playback.js';
import { handleReviewPlaybackKey, reviewShortcut } from './lib/stitch-review-keys.js';

let sectionInUS = null;

function reviewClock(us) {
  const total = Math.max(0, Math.floor(Number(us) / 1e6));
  const hours = Math.floor(total / 3600);
  const minutes = Math.floor((total % 3600) / 60);
  const secs = total % 60;
  const pad = (value) => String(value).padStart(2, '0');
  if (hours > 0) return `${hours}:${pad(minutes)}:${pad(secs)}`;
  return `${minutes}:${pad(secs)}`;
}

function reviewStage() {
  return document.querySelector('#stitch-review-board [data-stitch-live-stage]');
}

function reviewFile() {
  return document.querySelector('#stitch-review-board video.stitch-review-player');
}

function currentReviewTimeUS() {
  const file = reviewFile();
  if (file && Number.isFinite(file.currentTime)) return Math.round(file.currentTime * 1e6);
  const time = reviewStage()?.__stitchLivePlayer?.currentTime;
  if (Number.isFinite(time)) return Math.round(time * 1e6);
  return 0;
}

function seekReview(us) {
  const seconds = Math.max(0, Number(us) / 1e6);
  const file = reviewFile();
  if (file) {
    mediaPlayback(file).seekTo(seconds);
    return;
  }
  reviewStage()?.__stitchLivePlayer?.seekTo(seconds);
}

function paintSectionIn() {
  const clock = document.querySelector('[data-review-in-clock]');
  if (clock) clock.textContent = sectionInUS == null ? 'In not set' : reviewClock(sectionInUS);
}

function onReviewClick(event) {
  if (event.target.matches?.('video.stitch-review-player:not([controls])')) {
    event.target.closest('[data-stitch-live-stage]')?.querySelector('[data-transport="play"]')?.click();
    return;
  }
  const seek = event.target.closest?.('[data-review-seek]');
  if (seek && document.getElementById('stitch-review-board')?.contains(seek)) {
    seekReview(seek.getAttribute('data-review-seek'));
    return;
  }
  const markIn = event.target.closest?.('[data-review-in]');
  if (markIn && document.getElementById('stitch-review-board')?.contains(markIn)) {
    sectionInUS = currentReviewTimeUS();
    paintSectionIn();
  }
}

function onReviewActionSubmit(event) {
  const form = event.target;
  if (!(form instanceof HTMLFormElement)) return;
  const drop = form.id.startsWith('stitch-review-drop-');
  if (!drop && !form.id.startsWith('stitch-review-upload-')) return;
  if (drop && !window.confirm('Drop and archive this project?')) {
    event.preventDefault();
    event.stopPropagation();
    return;
  }
  releaseStitchLiveStages();
}

function onReviewMarkSubmit(event) {
  const form = event.target;
  if (!(form instanceof HTMLFormElement) || !form.hasAttribute('data-review-mark-add')) return;
  const kind = event.submitter?.value === 'section' ? 'section' : 'marker';
  const kindInput = form.querySelector('[name="kind"]');
  const start = form.querySelector('[name="start_us"]');
  const end = form.querySelector('[name="end_us"]');
  const status = form.querySelector('[data-review-mark-status]');
  if (kind === 'section' && sectionInUS == null) {
    event.preventDefault();
    event.stopPropagation();
    if (status) status.textContent = 'Set the in point first.';
    return;
  }
  if (kindInput) kindInput.value = kind;
  if (kind === 'section') {
    if (start) start.value = String(sectionInUS);
    if (end) end.value = String(currentReviewTimeUS());
  } else {
    if (start) start.value = String(currentReviewTimeUS());
    if (end) end.value = '0';
  }
  if (status) status.textContent = 'A marker is the current frame. Set in, then add a section through the current frame.';
}

function clickBoardLink(board, label) {
  const link = [...board.querySelectorAll('.stitch-review-nav a')].find((node) => (node.textContent || '').trim() === label);
  if (link) link.click();
}

function revealCurrentJump() {
  const current = document.querySelector('#stitch-review-jump a.is-current');
  const tools = current?.closest('.stitch-review-tools');
  if (!tools || tools.clientHeight >= tools.scrollHeight) return;
  const queue = tools.getBoundingClientRect();
  const item = current.getBoundingClientRect();
  if (item.top < queue.top) tools.scrollTop += item.top - queue.top;
  else if (item.bottom > queue.bottom) tools.scrollTop += item.bottom - queue.bottom;
}

function onReviewKeydown(event) {
  if (event.defaultPrevented) return;
  const dialog = document.querySelector('dialog[open]');
  if (dialog) {
    if (dialog.id === 'approved-player') handleReviewPlaybackKey(event, dialog);
    return;
  }
  const board = document.getElementById('stitch-review-board');
  if (!board) return;
  handleReviewPlaybackKey(event, reviewStage());
  if (event.defaultPrevented) return;
  const action = reviewShortcut(event);
  if (action === 'next') {
    clickBoardLink(board, 'Next');
  } else if (action === 'prev') {
    clickBoardLink(board, 'Previous');
  } else if (action === 'approve') {
    document.querySelector('form[id^="stitch-review-upload-"]')?.requestSubmit();
  } else if (action === 'drop') {
    document.querySelector('form[id^="stitch-review-drop-"]')?.requestSubmit();
  } else if (action === 'filter') {
    document.getElementById('stitch-review-show')?.focus();
  } else if (action === 'list') {
    const nav = document.getElementById('stitch-review-jump');
    const link = nav?.querySelector('a');
    (link || nav)?.focus();
  } else if (action.startsWith('issue:')) {
    const box = board.querySelectorAll('.stitch-review-issue')[Number(action.slice(6)) - 1];
    if (box) box.click();
  }
}

export function installStitchReviewDesk() {
  installStitchLiveStages();
  paintSectionIn();
  if (window.__stitchReviewDesk) return;
  window.__stitchReviewDesk = true;
  const board = document.getElementById('stitch-review-board');
  const parent = board?.parentElement;
  revealCurrentJump();
  const observer = parent && new MutationObserver((changes) => {
    if (changes.some(change => [...change.addedNodes].some(node => node.id === 'stitch-review-board'))) revealCurrentJump();
  });
  observer?.observe(parent, { childList: true });
  document.addEventListener('click', onReviewClick);
  document.addEventListener('keydown', onReviewKeydown);
  document.addEventListener('submit', onReviewActionSubmit, true);
  document.addEventListener('submit', onReviewMarkSubmit, true);
  window.RewindPage?.scope?.cleanup(() => {
    observer?.disconnect();
    document.removeEventListener('click', onReviewClick);
    document.removeEventListener('keydown', onReviewKeydown);
    document.removeEventListener('submit', onReviewActionSubmit, true);
    document.removeEventListener('submit', onReviewMarkSubmit, true);
    window.__stitchReviewDesk = false;
  });
}

window.installStitchReviewDesk = installStitchReviewDesk;
installStitchReviewDesk();
