import { installLiveTransport } from './lib/live-transport.js';
installLiveTransport();
import './lib/navigation.js';
import { installVideoLibrary } from './lib/video-library.js';

installVideoLibrary();
import './lib/settings-sections.js';
import './lib/clipping.js';
import './lib/models.js';
import './lib/scenes-workspace.js';
import './lib/creator-directory.js';
import './lib/creator-desk.js';
import './lib/stitch-library.js';
import './lib/studio-library.js';
import './lib/exports-queue.js';
import './lib/wiki-search.js';
import './lib/fragment-forms.js';
import './lib/agent-drawer.js';
import './lib/creative-gallery.js';

function bindWikiPlayers(root) {
  const scope = root || document;
  scope.querySelectorAll('.wiki-player video').forEach((video) => {
    if (video.dataset.wikiBound) return;
    video.dataset.wikiBound = '1';
    const start = parseFloat(video.dataset.start);
    const end = parseFloat(video.dataset.end);
    const hasStart = Number.isFinite(start);
    const hasEnd = Number.isFinite(end) && end > (hasStart ? start : 0);
    const seekStart = () => {
      if (hasStart && Math.abs(video.currentTime - start) > 0.3) {
        video.currentTime = start;
      }
    };
    video.addEventListener('loadedmetadata', seekStart);
    video.addEventListener('play', () => {
      if (hasStart && video.currentTime < start - 0.25) video.currentTime = start;
    });
    if (hasEnd) {
      video.addEventListener('timeupdate', () => {
        if (video.currentTime >= end) {
          video.pause();
          video.currentTime = hasStart ? start : 0;
        }
      });
    }
  });
}

document.addEventListener('DOMContentLoaded', () => bindWikiPlayers(document));
function bootStitchLivePreview() {
  const review = document.getElementById('stitch-review-board');
  if (!review && !document.querySelector('[data-stitch-live-stage]')) return;
  if (typeof window.installStitchReviewDesk === 'function') {
    window.installStitchReviewDesk();
    return;
  }
  if (!review && typeof window.mountStitchLiveStages === 'function') {
    window.mountStitchLiveStages();
    return;
  }
  const existing = document.querySelector('script[src*="stitch-review.js"]');
  const src = existing?.getAttribute('src') || '/static/dist/stitch-review.js';
  if (document.querySelector(`script[data-stitch-live-boot="${src}"]`)) return;
  const script = document.createElement('script');
  script.src = src;
  script.dataset.stitchLiveBoot = src;
  document.head.appendChild(script);
}

function bootStitchWorkspace() {
  if (!document.querySelector('[data-stitch-workspace]')) return;
  if (typeof window.mountStitchWorkspaces === 'function') {
    window.mountStitchWorkspaces();
    return;
  }
  const existing = document.querySelector('script[src*="stitch-workspace.js"]');
  const src = existing?.getAttribute('src') || '/static/dist/stitch-workspace.js';
  if (document.querySelector(`script[data-stitch-boot="${src}"]`)) return;
  const script = document.createElement('script');
  script.src = src;
  script.dataset.stitchBoot = src;
  script.onload = () => window.mountStitchWorkspaces?.();
  document.head.appendChild(script);
}

window.addEventListener('rewind:page-ready', () => {
  bindWikiPlayers(document.getElementById('page-content') || document);
  bootStitchWorkspace();
  bootStitchLivePreview();
});
// ============================================================================
// REWIND - Main Application JavaScript
// Black & White Design System - Physical Interaction Model
// ============================================================================

// ============================================================================
// VIEW TRANSITIONS
// ============================================================================

// Enable view transitions for navigation links
document.addEventListener('DOMContentLoaded', () => {
  // Table row click handlers
  document.addEventListener('click', (e) => {
    const row = e.target.closest('tr[data-href]');
    if (row && !e.target.closest('a, button')) {
      const href = row.getAttribute('data-href');
      if (href) {
        window.RewindNavigation.navigate(href);
      }
    }
  });
});

// ============================================================================
// VIDEO LIST HOVER PREVIEWS
// ============================================================================

document.addEventListener('DOMContentLoaded', () => {
  const activeCard = new WeakMap();

  function getPreviewVideo(card) {
    return card.querySelector('video[data-preview-src]');
  }

  function startPreview(card) {
    const video = getPreviewVideo(card);
    if (!video || document.body.dataset.reducedMotion === 'true' ||
        window.matchMedia('(prefers-reduced-motion: reduce)').matches) return;

    if (!video.getAttribute('src')) {
      const src = video.dataset.previewSrc;
      if (src) video.setAttribute('src', src);
    }

    try {
      video.currentTime = 0;
    } catch {
      // ignore
    }

    // Keep the poster visible until the browser actually has a playing frame.
    video.play()?.then(() => {
      if (activeCard.get(card) && !video.paused) video.classList.add('preview-playing');
    }).catch(() => video.classList.remove('preview-playing'));
  }

  function stopPreview(card) {
    const video = getPreviewVideo(card);
    if (!video) return;

    video.classList.remove('preview-playing');
    video.pause();
    try {
      video.currentTime = 0;
    } catch {
      // ignore
    }
  }

  // Use bubbling events so we don't need per-card listeners (and it survives DOM morphs)
  document.addEventListener('mouseover', (e) => {
    const card = e.target.closest('[data-video-hover-preview]');
    if (!card) return;
    if (activeCard.get(card)) return;

    activeCard.set(card, true);
    startPreview(card);
  });

  document.addEventListener('mouseout', (e) => {
    const card = e.target.closest('[data-video-hover-preview]');
    if (!card) return;

    const related = e.relatedTarget;
    if (related && card.contains(related)) return;

    activeCard.set(card, false);
    stopPreview(card);
  });
});

// ============================================================================
// AUDIO SERVICE (Sound Design)
// ============================================================================

class AudioService {
  constructor() {
    this.sounds = {};
    this.enabled = document.body?.dataset.soundsEnabled !== 'false';
  }
  
  load(name, path) {
    this.sounds[name] = new Audio(path);
    this.sounds[name].preload = 'auto';
  }
  
  play(name) {
    if (!this.enabled || !this.sounds[name]) return;
    
    const sound = this.sounds[name].cloneNode();
    sound.volume = 0.3; // Subtle volume
    sound.play().catch(() => {}); // Ignore autoplay policy errors
  }
  
  toggle() {
    this.enabled = !this.enabled;
    localStorage.setItem('soundsEnabled', this.enabled);
    return this.enabled;
  }
}

// Global audio service instance
window.audio = new AudioService();

// Preload sound effects (when implemented)
// audio.load('drawer-open', '/static/audio/drawer-open.wav');
// audio.load('job-submit', '/static/audio/job-submit.wav');
// etc.

// ============================================================================
// UTILITY FUNCTIONS
// ============================================================================

// Preferences and bookmarklets belong to the persistent shell and each new page.
document.addEventListener('DOMContentLoaded', () => {
  window.audio.enabled = document.body.dataset.soundsEnabled !== 'false';
});
function preparePageLinks() {
  const bookmarklet = 'javascript:(function(){window.open(' + JSON.stringify(location.origin + '/bookmarklet?url=') + '+encodeURIComponent(location.href),"rewind","width=500,height=600")})()';
  document.querySelectorAll('.bookmarklet-link').forEach(link => link.href = bookmarklet);
  document.querySelectorAll('.bookmarklet-code').forEach(code => code.textContent = bookmarklet);
}
document.addEventListener('DOMContentLoaded', preparePageLinks);
window.addEventListener('rewind:page-ready', preparePageLinks);
document.addEventListener('submit', event => {
  if (event.target.id === 'jobForm' && window.innerWidth < 1024) navigator.vibrate?.(20);
});

function bootCreative() {
  const root = document.getElementById('creative');
  if (!root) return;
  if (window.mountCreative) return window.mountCreative(root);
  if (document.querySelector('script[data-creative-boot]')) return;
  const script = document.createElement('script');
  script.dataset.creativeBoot = '1';
  script.src = root.dataset.src;
  script.onload = () => window.mountCreative?.(document.getElementById('creative'));
  script.onerror = () => { root.textContent = 'Could not load Creative. Reload to retry.'; script.remove(); };
  document.head.appendChild(script);
}
document.addEventListener('DOMContentLoaded', bootCreative);
window.addEventListener('rewind:page-ready', bootCreative);
