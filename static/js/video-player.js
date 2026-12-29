import { attachDVR, detachDVR, dvrStartPosition, targetDVR } from './lib/live-dvr.js';
import { listen as pageListen, pageInterval, pageTimeout, clearPageTimeout, pageFrame, cancelPageFrame, pageFetch, PageMutationObserver, onPageCleanup } from './lib/page-scope.js';
/**
 * Custom Video Player with YouTube-like controls and keyboard shortcuts
 */
import { DEFAULT_KEYBINDINGS, getKeybindingsFromDOM, buildKeyMap, formatTime } from './lib/utils.js';
import { AudioPreviewGraph } from './lib/audio-preview-graph.js';
import { AudioToolsEngine } from './lib/audio-tools-engine.js';
import { mediaPlayback } from './lib/media-playback.js';
import { isSkipSegment } from './lib/sponsorblock.js';
import { installMomentFlag } from './lib/moment-flag.js';
import { whenVisible } from './lib/page-scope.js';
import { clampSeek, adjacentEntry, entryAtTime, tightestEntryAtTime } from './lib/playback-timeline.js';
import { keyboardSeekTarget, syncPlayButton } from './lib/playback-controls.js';
import { filterTranscriptCues, cueIndexAtTime, transcriptOffset, transcriptRowHeight, transcriptTotalHeight, transcriptVisibleRange, TRANSCRIPT_ROW_ESTIMATE, TRANSCRIPT_OVERSCAN } from './lib/transcript-view.js';

const PLAYBACK_HIGHLIGHT_CLASSES = ['bg-white/10', 'border-l-2', 'border-white/40', 'pl-2'];
const PLAYABLE_NEAR_END_SECONDS = 2;

/** Highlight the range under playhead in a scrollable list, matching transcript cues. */
class RangeListHighlight {
  constructor(player, listEl, itemSelector) {
    this.player = player;
    this.listEl = listEl;
    this.itemSelector = itemSelector;
    this.items = [];
    this.activeEl = null;
    this.userScrolling = false;
    this.scrollTimeout = null;
    if (!listEl || !player?.video) return;
    const observer = new PageMutationObserver(() => this.discover());
    observer.observe(listEl, { childList: true, subtree: true });
    listEl.addEventListener('scroll', () => {
      this.userScrolling = true;
      clearPageTimeout(this.scrollTimeout);
      this.scrollTimeout = pageTimeout(() => {
        this.userScrolling = false;
      }, 3000);
    }, { passive: true });
    player.video.addEventListener('timeupdate', () => this.sync());
    this.discover();
  }

  discover() {
    if (!this.listEl) return;
    this.items = [...this.listEl.querySelectorAll(this.itemSelector)].map((el) => ({
      el,
      start: parseFloat(el.dataset.rangeStart),
      end: parseFloat(el.dataset.rangeEnd),
    })).filter((item) => Number.isFinite(item.start) && Number.isFinite(item.end) && item.end > item.start);
    this.activeEl = null;
    this.sync();
  }

  sync() {
    const t = this.player.video?.currentTime;
    if (!Number.isFinite(t) || !this.items.length) return;
    const nextEl = tightestEntryAtTime(this.items, t)?.el || null;
    if (nextEl === this.activeEl) return;
    this.activeEl?.classList.remove(...PLAYBACK_HIGHLIGHT_CLASSES);
    this.activeEl = nextEl;
    if (!nextEl) return;
    nextEl.classList.add(...PLAYBACK_HIGHLIGHT_CLASSES);
    if (this.userScrolling) return;
    const elTop = nextEl.offsetTop - this.listEl.offsetTop;
    const target = elTop - (this.listEl.clientHeight / 2) + (nextEl.offsetHeight / 2);
    this.listEl.scrollTo({ top: target, behavior: 'smooth' });
  }
}

class VideoPlayer {
  constructor(container) {
    this.container = container;
    this.video = container.querySelector('video');
    this.videoID = container.dataset.videoId || null;
    this.controlsContainer = null;
    this.progressBar = null;
    this.volumeSlider = null;
    this.playbackRateSelect = null;

    // Seek thumbnails (spritesheets + VTT)
    this.seek = {
      manifest: null,
      vttByLevel: new Map(),
      loadingVttByLevel: new Map(),
    };
    this.seekTooltip = null;
    this.seekTooltipThumb = null;
    this.seekTooltipTime = null;
    this.progressContainer = null;
    this._seekTooltipRAF = null;
    
    // State
    this.isFullscreen = false;
    this.isTheaterMode = false;
    this.userActive = true;
    this.controlsVisible = true;
    this.hideControlsTimeout = null;
    
    // Settings (restored from localStorage)
    this.settings = {
      volume: parseFloat(localStorage.getItem('videoPlayer.volume') || '1'),
      playbackRate: parseFloat(localStorage.getItem('videoPlayer.playbackRate') || '1'),
      muted: localStorage.getItem('videoPlayer.muted') === 'true'
    };
    
    // Position tracking
    this.positionSaveInterval = null;
    this.lastSavedPosition = 0;
    this.positionSaveThreshold = 2; // Save every 2 seconds of playback change
    
    // Quality switching
    this.qualities = []; // [{label, src, height}]
    this.qualitySelect = null;
    this._switchingQuality = false;

    // Only initialize if there's a video element
    if (this.video) {
      this.init();
    }
  }
  
  init() {
    if (!this.video) {
      console.warn('VideoPlayer: No video element found, skipping initialization');
      return;
    }

    this.container._rewindPlayer = this;
    this.buildControls();
    this.watchLoadState();
    this.attachEventListeners();
    this.restoreSettings();
    if (this.container.closest('[data-watch-page]')) {
      this.theaterBtn?.classList.remove('hidden');
      try { this.setTheaterMode(localStorage.getItem('videoPlayer.theaterMode') === 'true'); } catch (_) {}
    }
    this.keyboardShortcuts = new KeyboardShortcutHandler(this);
    this.initMobilePlayback();
    this.initMediaSession();
    this.initQualityPicker();
    this.paintProgress(this.clockTime(), this.playbackDuration());
    this.startPlayableWatch();

    if (this.videoID) {
      this.markerManager = new MarkerManager(this);
      this.clipManager = new ClipManager(this);
      this.transcriptManager = new TranscriptManager(this);
      void this.initSeekThumbnails();
      this.initPositionTracking();
      this.contextWindowManager = new ContextWindowManager(this.videoID, this);
      whenVisible(this.container, () => this.contextWindowManager.load());
    }
  }

  buildControls() {
    // Controls are now server-rendered by the VideoPlayerControls templ
    // component. We just bind to the existing DOM elements by class name.
    this.controlsContainer = this.container.querySelector('.video-controls');
    
    this.progressContainer = this.container.querySelector('.progress-container');
    this.progressBar = this.container.querySelector('.progress-bar');
    this.progressFill = this.container.querySelector('.progress-fill');
    this.seekSlider = this.container.querySelector('.seek-slider');
    this.progressBuffer = this.container.querySelector('.progress-buffer');
    this.timelineLane = this.container.querySelector('.timeline-detail-lane');
    this.timelineTitle = this.container.querySelector('.timeline-current-title');
    this.timelinePrevious = this.container.querySelector('.timeline-previous');
    this.timelineNext = this.container.querySelector('.timeline-next');
    this.timelineEntries = [];
    
    this.seekTooltip = this.container.querySelector('.seek-tooltip');
    this.seekTooltipThumb = this.container.querySelector('.seek-tooltip-thumb');
    this.seekTooltipTime = this.container.querySelector('.seek-tooltip-time');
    
    this.playBtn = this.container.querySelector('.play-btn');
    this.timeDisplay = this.container.querySelector('.time-display');
    this.volumeBtn = this.container.querySelector('.volume-btn');
    this.volumeSlider = this.container.querySelector('.volume-slider');
    this.playbackRateSelect = this.container.querySelector('.playback-rate-select');
    this.captionBtn = this.container.querySelector('.caption-btn');
    this.fullscreenBtn = this.container.querySelector('.fullscreen-btn');
    this.theaterBtn = this.container.querySelector('.theater-btn');
    this.pipBtn = this.container.querySelector('.pip-btn');
    this.flagButton = this.container.querySelector('[data-moment-flag]');
    if (this.flagButton) this.momentFlag = installMomentFlag(this, this.flagButton);
    
    // Add container classes
    this.container.classList.add('custom-video-player');
  }
  
  setLoadState(state) {
    const panel = this.loadPanel;
    if (!panel) return;
    if (state === 'ready') {
      panel.hidden = true;
      panel.dataset.playerLoad = state;
      return;
    }
    const at = this.formatTime(this.clockTime());
    const label = {
      opening: 'Opening video…',
      timeline: this._pendingSeek ? 'Loading timeline · ' + at : 'Loading timeline…',
      frame: 'Loading ' + at + '…',
      extending: 'Waiting for the recording to reach ' + at + '…',
      buffering: 'Buffering at ' + at + '…',
      error: 'Video unavailable',
      recording: 'Waiting for the first segment…',
    }[state];
    const text = panel.querySelector('.player-load-label');
    if (panel.dataset.playerLoad === state && !panel.hidden && text.textContent === label) return;
    const progress = panel.querySelector('progress');
    progress.removeAttribute('value');
    progress.hidden = state === 'error';
    panel.querySelector('.player-retry').hidden = state !== 'error';
    text.textContent = label;
    panel.dataset.playerLoad = state;
    panel.hidden = false;
    this.showControls();
  }

  watchLoadState() {
    this.loadPanel = this.container.querySelector('[data-player-load]');
    const video = this.video;
    const waitingForCapture = () => this.container.dataset.ingestOpen === 'true' && !this.playbackDuration();
    const ready = () => {
      if (video.seeking || video.readyState < 2) return;
      if (this._pendingSeek != null && Math.abs(this._pendingSeek - video.currentTime) > .5) return;
      this._pendingSeek = undefined;
      this.setLoadState('ready');
      this.updateProgress();
      this.updateBuffered();
    };
    this.loadPanel?.querySelector('.player-retry').addEventListener('click', () => {
      if (this.container.querySelector('[data-playable-state]')?.dataset.dvr === 'true') {
        this.stopDVR();
        void this.startDVR();
      } else {
        this.setLoadState('opening');
        video.load();
      }
    });
    video.addEventListener('seeking', () => this.setLoadState('frame'));
    video.addEventListener('waiting', () => {
      if (!video.seeking && !video.paused && this._pendingSeek == null) this.setLoadState('buffering');
    });
    video.addEventListener('durationchange', () => {
      // The live event can announce a new segment before the browser has
      // refreshed its playlist. A seek into that segment must not be clamped
      // to the old end. Another seek supersedes the queued target.
      if (this._awaitingDuration && video.readyState >= 1 && this._pendingSeek <= video.duration) {
        this.seekMedia(this._pendingSeek);
      }
    });
    video.addEventListener('error', () => {
      this.setLoadState(waitingForCapture() ? 'recording' : 'error');
    });
    video.addEventListener('loadedmetadata', () => {
      if (!this._dvr && video.paused && this._pendingSeek == null) this.setLoadState('ready');
    });
    for (const event of ['loadeddata', 'canplay', 'playing', 'seeked']) video.addEventListener(event, ready);
    if (waitingForCapture()) this.setLoadState('recording');
    else if (video.readyState >= 1) this.setLoadState('ready');
  }

  attachEventListeners() {
    // Play/pause
    this.playBtn.addEventListener('click', () => this.togglePlayPause());
    this.video.addEventListener('click', () => this.togglePlayPause());
    this.video.addEventListener('contextmenu', event => {
      if (event.shiftKey || !this.videoID || !Number.isFinite(this.video.currentTime)) return;
      event.preventDefault();
      this.video.pause();
      const link = document.createElement('a');
      link.className = 'btn-primary';
      link.textContent = 'Save frame as a reference';
      link.href = '/creative?' + new URLSearchParams({tab: 'visual', source: this.videoID, at_us: String(Math.round(this.video.currentTime * 1e6))});
      link.target = '_blank';
      link.rel = 'noopener';
      Object.assign(link.style, {position:'fixed', left: Math.max(0, Math.min(innerWidth - 250, event.clientX)) + 'px', top: Math.max(0, Math.min(innerHeight - 52, event.clientY)) + 'px', zIndex: 9999});
      this.container.append(link);
      link.focus();
      link.addEventListener('blur', () => link.remove(), {once: true});
      link.addEventListener('keydown', e => { if (e.key === 'Escape') link.remove(); });
      link.addEventListener('click', () => pageTimeout(() => link.remove(), 0));
    });
    
    // A native slider handles touch, pointer capture, and accessible focus.
    // Preview while dragging; commit once on release rather than seeking each pixel.
    this.seekSlider.addEventListener('pointerdown', () => { this.seeking = true; this.showControls(); });
    this.seekSlider.addEventListener('input', () => {
      this.seeking = true;
      const time = Number(this.seekSlider.value);
      this.paintProgress(time, this.playbackDuration());
      this.updateTimelineDetails(time);
      const rect = this.container.querySelector('.progress-track').getBoundingClientRect();
      this.queueSeekTooltipUpdate({ clientX: rect.left + time / this.playbackDuration() * rect.width });
    });
    this.seekSlider.addEventListener('change', () => {
      this.seekToTime(Number(this.seekSlider.value));
      this.seeking = false;
      this.hideSeekTooltip();
    });
    pageListen(document, 'pointerup', () => {
      if (!this.seeking) return;
      this.seekToTime(Number(this.seekSlider.value));
      this.seeking = false;
      this.hideSeekTooltip();
    });
    const cancelScrub = () => { this.seeking = false; this.hideSeekTooltip(); this.updateProgress(); };
    this.seekSlider.addEventListener('pointercancel', cancelScrub);
    this.seekSlider.addEventListener('blur', cancelScrub);
    this.seekSlider.addEventListener('keydown', (event) => {
      if (event.key === 'Escape') { cancelScrub(); return; }
      const time = keyboardSeekTarget(event.key, event.shiftKey, this.clockTime(), this.playbackDuration());
      if (time === null) return;
      event.preventDefault();
      this.seekToTime(time);
    });
    this.progressBar.addEventListener('pointermove', (event) => this.queueSeekTooltipUpdate(event));
    this.progressBar.addEventListener('pointerleave', () => { if (!this.seeking) this.hideSeekTooltip(); });
    this.controlsContainer.addEventListener('focusin', () => {
      if (this._hidingControls) return;
      this.showControls();
    });
    for (const [button, direction] of [[this.timelinePrevious, -1], [this.timelineNext, 1]]) {
      button.addEventListener('click', () => {
        const entry = adjacentEntry(this.timelineEntries, this.video.currentTime, direction);
        if (entry) this.seekToTime(entry.start);
      });
    }
    
    // Volume
    this.volumeBtn.addEventListener('click', () => this.toggleMute());
    this.volumeSlider.addEventListener('input', (e) => {
      this.setVolume(e.target.value / 100);
    });
    
    // Playback rate
    this.playbackRateSelect.addEventListener('change', (e) => {
      this.setPlaybackRate(parseFloat(e.target.value));
    });
    
    // Captions
    this.captionBtn.addEventListener('click', () => this.toggleCaptions());
    
    // Fullscreen
    this.fullscreenBtn.addEventListener('click', () => this.toggleFullscreen());
    this.theaterBtn?.addEventListener('click', () => this.toggleTheaterMode());
    this.pipBtn?.addEventListener('click', () => this.togglePictureInPicture());
    pageListen(document, 'fullscreenchange', () => this.handleFullscreenChange());
    pageListen(document, 'webkitfullscreenchange', () => this.handleFullscreenChange());
    this.video.addEventListener('webkitbeginfullscreen', () => {
      this.isFullscreen = true;
      this.syncFullscreenChrome();
    });
    this.video.addEventListener('webkitendfullscreen', () => {
      this.isFullscreen = false;
      this.syncFullscreenChrome();
      this.showControls();
    });
    
    this.video.addEventListener('play', () => this.onPlaybackChange());
    this.video.addEventListener('pause', () => {
      this.saveCurrentPosition();
      this.onPlaybackChange();
    });
    this.video.addEventListener('timeupdate', () => {
      this.updateProgress();
      // Check for auto-skip (SponsorBlock)
      if (this.markerManager) {
        this.markerManager.checkAutoSkip();
      }
    });
    this.video.addEventListener('loadedmetadata', () => {
      this.restoreSavedPosition();
      this.updateProgress();
    });
    // Cached media can finish metadata before this listener exists.
    if (this.video.readyState >= 1) {
      this.restoreSavedPosition();
    }
    this.video.addEventListener('progress', () => this.updateBuffered());
    this.video.addEventListener('volumechange', () => this.updateVolumeIcon());
    this.video.addEventListener('seeked', () => this.saveCurrentPosition());

    // Keys mean the viewer is using the controls. A tap does not.
    pageListen(document, 'keydown', (event) => {
      if (event.key === 'Shift' || event.key === 'Control' || event.key === 'Alt' || event.key === 'Meta') return;
      this._keyboardFocus = true;
    });
    // A touch often never emits mousemove. Show the controls on contact.
    this.container.addEventListener('pointerdown', () => {
      this._keyboardFocus = false;
      this.showControls();
    });
    // A control slide and touch jitter fire mousemove at almost the same point.
    this.container.addEventListener('mousemove', (event) => {
      const x = event.screenX;
      const y = event.screenY;
      if (Number.isFinite(this._pointerX)) {
        const dx = x - this._pointerX;
        const dy = y - this._pointerY;
        if (dx * dx + dy * dy < 64) return;
      }
      this._pointerX = x;
      this._pointerY = y;
      this.showControls();
    });
    this.container.addEventListener('mouseleave', () => this.hideControls());
  }

  initMobilePlayback() {
    const video = this.video;
    video.playsInline = true;
    video.setAttribute('playsinline', '');
    video.setAttribute('webkit-playsinline', '');
    video.setAttribute('x-webkit-airplay', 'allow');
    if ('disableRemotePlayback' in video) video.disableRemotePlayback = false;
    const coarse = window.matchMedia?.('(pointer: coarse)')?.matches;
    if (coarse && 'autoPictureInPicture' in video) video.autoPictureInPicture = true;
    const pipSupported = document.pictureInPictureEnabled || video.webkitSupportsPresentationMode?.('picture-in-picture');
    if (this.pipBtn && pipSupported) this.pipBtn.classList.remove('hidden');
    pageListen(document, 'visibilitychange', () => this.onVisibilityChange());
  }

  onPlaybackChange() {
    this.updatePlayButton();
    this.publishMediaSession();
    this.syncWakeLock();
    // pointerdown shows the bar before play() flips the paused flag, so the
    // play transition itself has to arm the hide timer.
    if (this.outputPaused()) this.showControls();
    else this.armHideTimer();
  }

  onVisibilityChange() {
    this.publishMediaSession();
    this.syncWakeLock();
  }

  armAudioSession(active) {
    const session = navigator.audioSession;
    if (!session) return;
    try { session.type = active ? 'playback' : 'auto'; } catch (_) {}
  }

  outputPaused() {
    return !this.video || (this.video.paused && !this._dvr?.playWhenAttached);
  }

  clockTime() {
    return this._pendingSeek ?? this.video?.currentTime;
  }

  syncWakeLock() {
    if (!('wakeLock' in navigator)) return;
    const want = !this.outputPaused() && document.visibilityState === 'visible';
    if (want) {
      if (this._wakeLock || this._wakeLockPending) return;
      this._wakeLockPending = true;
      navigator.wakeLock.request('screen').then(lock => {
        this._wakeLockPending = false;
        const still = !this.outputPaused() && document.visibilityState === 'visible';
        if (!still) {
          lock.release?.().catch(() => {});
          return;
        }
        this._wakeLock = lock;
        lock.addEventListener('release', () => {
          if (this._wakeLock === lock) this._wakeLock = null;
        });
      }).catch(() => { this._wakeLockPending = false; });
      return;
    }
    const lock = this._wakeLock;
    this._wakeLock = null;
    lock?.release?.().catch(() => {});
  }

  initMediaSession() {
    if (!this.video || !('mediaSession' in navigator)) return;
    const session = navigator.mediaSession;
    const handle = (action, fn) => {
      try { session.setActionHandler(action, fn); } catch (_) {}
    };
    handle('play', () => { this.startPlayback(); });
    handle('pause', () => { this.pausePlayback(); });
    handle('stop', () => { this.pausePlayback(); });
    handle('seekbackward', (details) => {
      this.seekRelative(-(details?.seekOffset || 10));
    });
    handle('seekforward', (details) => {
      this.seekRelative(details?.seekOffset || 10);
    });
    handle('seekto', (details) => {
      if (!Number.isFinite(details?.seekTime)) return;
      this.seekToTime(details.seekTime);
    });
    handle('previoustrack', () => this.jumpMediaTrack(-1));
    handle('nexttrack', () => this.jumpMediaTrack(1));
    this.video.addEventListener('seeked', () => this.publishPosition());
    this.video.addEventListener('ratechange', () => this.publishPosition());
    this.video.addEventListener('durationchange', () => this.publishPosition());
    this.video.addEventListener('timeupdate', () => {
      const now = performance.now();
      if (now - (this._sessionPositionAt || 0) < 1000) return;
      this._sessionPositionAt = now;
      this.publishPosition();
    });
  }

  jumpMediaTrack(direction) {
    const entry = adjacentEntry(this.timelineEntries, this.clockTime(), direction);
    if (entry) this.seekToTime(entry.start);
    else this.seekRelative(direction * 10);
  }

  mediaTitle() {
    const heading = this.container.closest('[data-watch-page]')?.querySelector('h1')?.textContent?.trim();
    if (heading) return heading;
    return document.title.replace(/^Watch:\s*/i, '').replace(/\s+-\s+Rewind\s*$/i, '').trim() || 'Rewind';
  }

  publishMediaSession() {
    if (!this.video || !('mediaSession' in navigator)) return;
    const paused = this.outputPaused();
    if (paused && !navigator.mediaSession.metadata) return;
    const session = navigator.mediaSession;
    try {
      if (!session.metadata) {
        const artwork = [];
        if (this.videoID) {
          const src = new URL(`/api/videos/${this.videoID}/thumbnail`, location.origin).href;
          for (const sizes of ['128x128', '256x256', '512x512']) {
            artwork.push({ src, sizes, type: 'image/jpeg' });
          }
        }
        const artist = this.container.closest('[data-watch-page]')?.querySelector('a[href*="/channels/"]')?.textContent?.trim() || 'Rewind';
        session.metadata = new MediaMetadata({ title: this.mediaTitle(), artist, album: 'Rewind', artwork });
      }
      session.playbackState = paused ? 'paused' : 'playing';
    } catch (_) {}
    this.publishPosition();
  }

  publishPosition() {
    const session = navigator.mediaSession;
    if (!session?.metadata || !session.setPositionState || !this.video) return;
    const duration = this.playbackDuration();
    if (!Number.isFinite(duration) || duration <= 0) return;
    const rate = this.video.playbackRate;
    const raw = this.clockTime();
    const position = Math.min(Math.max(Number.isFinite(raw) ? raw : 0, 0), duration);
    try {
      session.setPositionState({
        duration,
        playbackRate: Number.isFinite(rate) && rate > 0 ? rate : 1,
        position,
      });
    } catch (_) {}
  }

  releaseMediaSession() {
    if (!('mediaSession' in navigator)) return;
    const session = navigator.mediaSession;
    try {
      session.metadata = null;
      session.playbackState = 'none';
      session.setPositionState?.(null);
    } catch (_) {}
  }

  /**
   * Initialise the quality picker from data-qualities JSON attribute.
   * Parses available qualities and wires up the <select> created in buildControls.
   */
  initQualityPicker() {
    try {
      const raw = this.container.dataset.qualities;
      if (!raw) return;
      this.qualities = JSON.parse(raw); // [{label, src, height}]
    } catch (_) {
      return;
    }
    if (this.qualities.length === 0) return;

    // Build the <select> element (inserted during buildControls)
    this.qualitySelect = this.container.querySelector('.quality-select');
    if (!this.qualitySelect) return;

    // Determine current source – default entry
    const currentSrc = this.video.querySelector('source')?.getAttribute('src') || '';

    // Add "Original" option for the default source
    const origOpt = document.createElement('option');
    origOpt.value = currentSrc;
    origOpt.textContent = 'Original';
    origOpt.selected = true;
    this.qualitySelect.appendChild(origOpt);

    // Add each stream quality (sorted by height descending in the data already)
    for (const q of this.qualities) {
      const opt = document.createElement('option');
      opt.value = q.src;
      opt.textContent = q.label;
      this.qualitySelect.appendChild(opt);
    }

    // Show the select now that it has options
    this.qualitySelect.classList.remove('hidden');

    // Wire up change handler
    this.qualitySelect.addEventListener('change', () => {
      this._switchQuality(this.qualitySelect.value);
    });
  }

  /**
   * Switch video source while preserving playback position and state.
   */
  _switchQuality(newSrc) {
    if (this._switchingQuality) return;
    this._switchingQuality = true;

    const wasPlaying = !this.video.paused;
    const savedTime = this.video.currentTime;
    const savedRate = this.video.playbackRate;

    // Update the <source> element and reload
    const sourceEl = this.video.querySelector('source');
    if (sourceEl) {
      sourceEl.setAttribute('src', newSrc);
    }
    this.video.load();

    // Once enough data is loaded, restore position and play state
    const onCanPlay = () => {
      this.video.removeEventListener('canplay', onCanPlay);
      this.seekMedia(savedTime);
      this.video.playbackRate = savedRate;
      if (wasPlaying) {
        mediaPlayback(this.video).play().catch(() => {});
      }
      this._switchingQuality = false;
    };
    this.video.addEventListener('canplay', onCanPlay);
  }

  async initSeekThumbnails() {
    if (!this.videoID) return;
    try {
      const res = await pageFetch(`/api/videos/${encodeURIComponent(this.videoID)}/seek/seek.json`, {
        headers: { 'Accept': 'application/json' }
      });
      if (!res.ok) return;
      const manifest = await res.json();
      if (!manifest || !Array.isArray(manifest.levels) || manifest.levels.length === 0) return;
      this.seek.manifest = manifest;
    } catch (_) {
      // Best-effort.
    }
  }

  queueSeekTooltipUpdate(evt) {
    if (!this.seekTooltip || !this.seekTooltipThumb || !this.seekTooltipTime) return;
    if (!this.video || !Number.isFinite(this.playbackDuration()) || this.playbackDuration() <= 0) return;
    if (!this.progressBar) return;

    // Throttle to rAF to avoid excessive DOM work.
    if (this._seekTooltipRAF) return;
    this._seekTooltipRAF = pageFrame(() => {
      this._seekTooltipRAF = null;
      this.updateSeekTooltip(evt);
    });
  }

  hideSeekTooltip() {
    if (!this.seekTooltip) return;
    if (this._seekTooltipRAF) { cancelPageFrame(this._seekTooltipRAF); this._seekTooltipRAF = null; }
    this.seekTooltip.classList.add('hidden');
    this._tooltipRequest = (this._tooltipRequest || 0) + 1;
  }

  chooseSeekLevel() {
    const levels = this.seek?.manifest?.levels;
    if (!Array.isArray(levels) || levels.length === 0) return null;

    // Default to medium if present.
    const medium = levels.find((l) => (l?.name || '') === 'medium');
    if (!this.seeking && medium) return medium;

    // While scrubbing, prefer the finest available level (smallest interval).
    let best = null;
    for (const lvl of levels) {
      const iv = Number(lvl?.interval_seconds);
      if (!isFinite(iv) || iv <= 0) continue;
      if (!best || iv < Number(best.interval_seconds)) best = lvl;
    }
    return best || medium || levels[0];
  }

  async ensureSeekVttLoaded(levelName) {
    if (!levelName || typeof levelName !== 'string') return null;
    if (this.seek.vttByLevel.has(levelName)) return this.seek.vttByLevel.get(levelName);
    if (this.seek.loadingVttByLevel.has(levelName)) return this.seek.loadingVttByLevel.get(levelName);

    const p = (async () => {
      try {
        const res = await pageFetch(
          `/api/videos/${encodeURIComponent(this.videoID)}/seek/levels/${encodeURIComponent(levelName)}/seek.vtt`,
          { headers: { 'Accept': 'text/vtt' } }
        );
        if (!res.ok) return null;
        const text = await res.text();
        const parsed = this.parseSeekVTT(text);
        if (parsed) this.seek.vttByLevel.set(levelName, parsed);
        return parsed;
      } catch (_) {
        return null;
      } finally {
        this.seek.loadingVttByLevel.delete(levelName);
      }
    })();

    this.seek.loadingVttByLevel.set(levelName, p);
    return p;
  }

  parseSeekVTT(text) {
    if (typeof text !== 'string') return null;
    const lines = text.replace(/\r/g, '').split('\n');
    const cues = [];
    let i = 0;

    const parseTime = (t) => {
      const m = t.match(/^(\d+):(\d\d):(\d\d)\.(\d\d\d)$/);
      if (!m) return null;
      const hh = Number(m[1]);
      const mm = Number(m[2]);
      const ss = Number(m[3]);
      const ms = Number(m[4]);
      if (![hh, mm, ss, ms].every((v) => isFinite(v))) return null;
      return hh * 3600 + mm * 60 + ss + ms / 1000;
    };

    while (i < lines.length) {
      const line = lines[i].trim();
      i++;
      if (!line || line.startsWith('WEBVTT') || line.startsWith('NOTE')) continue;

      // Expect cue timing line.
      if (!line.includes('-->')) continue;
      const parts = line.split('-->').map((s) => s.trim());
      const start = parseTime(parts[0]);
      const end = parseTime(parts[1]);
      if (start == null || end == null) continue;

      // Next non-empty line should be the payload URL.
      while (i < lines.length && !lines[i].trim()) i++;
      if (i >= lines.length) break;
      const payload = lines[i].trim();
      i++;

      const m = payload.match(/^(seek-\d{3}\.jpg)#xywh=(\d+),(\d+),(\d+),(\d+)$/);
      if (!m) continue;
      cues.push({
        start,
        end,
        sheet: m[1],
        x: Number(m[2]),
        y: Number(m[3]),
        w: Number(m[4]),
        h: Number(m[5])
      });
    }

    return cues.length > 0 ? cues : null;
  }

  async updateSeekTooltip(evt) {
    if (!this.seekTooltip || !this.seekTooltipThumb || !this.seekTooltipTime) return;
    if (!this.progressBar || !this.video) return;
    const duration = this.playbackDuration();
    if (!Number.isFinite(duration) || duration <= 0) return;
    const request = this._tooltipRequest = (this._tooltipRequest || 0) + 1;

    const rect = this.container.querySelector('.progress-track').getBoundingClientRect();
    const x = Math.max(0, Math.min(rect.width, evt.clientX - rect.left));
    const pct = rect.width > 0 ? x / rect.width : 0;
    const t = pct * duration;
    const tooltip = this.seekTooltip;
    this.seekTooltipTime.textContent = this.formatTime(t);
    const entry = entryAtTime(this.timelineEntries, t);
    tooltip.querySelector('.seek-tooltip-title').textContent = entry?.title || '';
    this.seekTooltipThumb.classList.add('hidden');
    tooltip.classList.remove('hidden');
    const position = () => {
      const width = tooltip.offsetWidth;
      const offset = rect.left - this.progressContainer.getBoundingClientRect().left;
      tooltip.style.left = `${offset + Math.max(width / 2, Math.min(rect.width - width / 2, x))}px`;
    };
    position();
    if (!this.seek.manifest) return;

    const lvl = this.chooseSeekLevel();
    const levelName = (lvl?.name || '').toString();
    if (!levelName) {
      return;
    }

    const cues = await this.ensureSeekVttLoaded(levelName);
    if (request !== this._tooltipRequest) return;
    if (!cues || cues.length === 0) {
      return;
    }

    const interval = Number(lvl?.interval_seconds);
    let idx = isFinite(interval) && interval > 0 ? Math.floor(t / interval) : -1;
    if (!isFinite(idx) || idx < 0) idx = 0;
    if (idx >= cues.length) idx = cues.length - 1;
    const cue = cues[idx];
    if (!cue) {
      return;
    }

    const sheetURL = `/api/videos/${encodeURIComponent(this.videoID)}/seek/levels/${encodeURIComponent(levelName)}/${encodeURIComponent(cue.sheet)}`;
    const sheetW = Number(lvl?.cols) * Number(lvl?.thumb_width);
    const sheetH = Number(lvl?.rows) * Number(lvl?.thumb_height);

    const scale = Math.min(1, 192 / cue.w, rect.width * 0.6 / cue.w);
    this.seekTooltipThumb.style.width = `${cue.w * scale}px`;
    this.seekTooltipThumb.style.height = `${cue.h * scale}px`;
    this.seekTooltipThumb.style.backgroundImage = `url(${sheetURL})`;
    this.seekTooltipThumb.style.backgroundRepeat = 'no-repeat';
    if (isFinite(sheetW) && isFinite(sheetH) && sheetW > 0 && sheetH > 0) {
      this.seekTooltipThumb.style.backgroundSize = `${sheetW * scale}px ${sheetH * scale}px`;
    } else {
      this.seekTooltipThumb.style.backgroundSize = '';
    }
    this.seekTooltipThumb.style.backgroundPosition = `-${cue.x * scale}px -${cue.y * scale}px`;
    this.seekTooltipThumb.classList.remove('hidden');
    position();
  }
  
  restoreSettings() {
    this.video.volume = this.settings.volume;
    this.video.muted = this.settings.muted;
    this.video.playbackRate = this.settings.playbackRate;
    
    this.volumeSlider.value = this.settings.volume * 100;
    this.playbackRateSelect.value = this.settings.playbackRate;
    this.updateVolumeIcon();
    this.restoreCaptionSettings();
  }
  
  toggleCaptions() {
    const tracks = Array.from(this.video.textTracks);
    if (tracks.length === 0) return;
    
    // Find first subtitle/caption track
    const track = tracks.find(t => 
      t.kind === 'subtitles' || t.kind === 'captions'
    );
    
    if (!track) return;
    
    // Toggle visibility
    if (track.mode === 'showing') {
      track.mode = 'hidden';
      this.captionBtn.classList.add('text-white/60');
      this.captionBtn.classList.remove('text-white');
      localStorage.setItem('videoPlayer.captionsEnabled', 'false');
    } else {
      track.mode = 'showing';
      this.captionBtn.classList.remove('text-white/60');
      this.captionBtn.classList.add('text-white');
      localStorage.setItem('videoPlayer.captionsEnabled', 'true');
    }
  }
  
  restoreCaptionSettings() {
    const enabled = localStorage.getItem('videoPlayer.captionsEnabled');
    const tracks = Array.from(this.video.textTracks);
    
    if (tracks.length === 0) return;
    
    const track = tracks.find(t => 
      t.kind === 'subtitles' || t.kind === 'captions'
    );
    
    if (!track) return;
    
    if (enabled === 'true') {
      track.mode = 'showing';
      this.captionBtn.classList.remove('text-white/60');
      this.captionBtn.classList.add('text-white');
    } else if (enabled === 'false') {
      track.mode = 'hidden';
      this.captionBtn.classList.add('text-white/60');
    } else {
      // Default: respect the 'default' attribute from HTML
      if (track.mode !== 'showing') {
        this.captionBtn.classList.add('text-white/60');
      } else {
        this.captionBtn.classList.add('text-white');
      }
    }
  }
  
  togglePlayPause() {
    if (this.outputPaused()) this.startPlayback();
    else this.pausePlayback();
  }

  startPlayback() {
    this.armAudioSession(true);
    if (!this.video) return;
    if (this._dvr && !this._dvr.attached) {
      // Calling play before MediaSource is attached would start native HLS.
      this._dvr.playWhenAttached = true;
      this.updatePlayButton();
      return;
    }
    if (this.video.paused) mediaPlayback(this.video).play().catch(() => {});
    else this.onPlaybackChange();
  }

  pausePlayback() {
    if (this._dvr) this._dvr.playWhenAttached = false;
    this.armAudioSession(false);
    if (!this.video || this.video.paused) this.onPlaybackChange();
    else mediaPlayback(this.video).pause();
  }
  
  updatePlayButton() {
    syncPlayButton(this.playBtn, this.outputPaused());
  }
  
  seekToPosition(e) {
    const rect = this.container.querySelector('.progress-track').getBoundingClientRect();
    this.seekToTime(rect.width > 0 ? (e.clientX - rect.left) / rect.width * this.playbackDuration() : 0);
  }

  playbackDuration() {
    // Server duration remains authoritative until reloaded media metadata catches up.
    const authoritative = Number(this.container?.dataset?.duration);
    const finalDuration = Number(this.container?.dataset?.finalDuration);
    const media = this.video?.duration;
    if (Number.isFinite(finalDuration) && finalDuration > 0 && Number.isFinite(media) && media >= finalDuration - 0.25) return media;
    if (Number.isFinite(authoritative) && authoritative > 0) return authoritative;
    if (this.container?.dataset?.ingestOpen === 'true') return 0;
    if (Number.isFinite(media) && media > 0) return media;
    return media;
  }

  startPlayableWatch() {
    const state = this.container?.querySelector('[data-playable-state]');
    if (!state) return;
    this._playableState = state;
    this.applyPlayableState();
    const observer = new MutationObserver(() => {
      const currentState = this.container.querySelector('[data-playable-state]');
      if (currentState !== this._playableState) {
        this._playableState = currentState;
        if (currentState) observer.observe(currentState, { attributes: true, attributeFilter: ['data-dvr', 'data-ingest-open', 'data-playable-through', 'data-authoritative-duration', 'data-final-duration'] });
      }
      this.applyPlayableState();
    });
    observer.observe(this.container, { childList: true });
    observer.observe(state, { attributes: true, attributeFilter: ['data-dvr', 'data-ingest-open', 'data-playable-through', 'data-authoritative-duration', 'data-final-duration'] });
    this._playableObserver = observer;
    const recheck = () => this.refreshPlayableMediaIfNeeded();
    for (const event of ['play', 'seeked', 'timeupdate', 'ended']) this.video.addEventListener(event, recheck);
    this._playableRecheck = recheck;
  }

  async startDVR() {
    if (this._dvr) return;
    const video = this.video;
    const source = video.querySelector('source');
    if (!source) return;
    const token = this._dvr = {playWhenAttached: !video.paused};
    const at = video.currentTime || 0;
    const requested = Number.parseFloat(new URLSearchParams(location.search).get('t'));
    const saved = Number(this.container.dataset.savedPosition);
    const position = this._pendingSeek ?? (at || dvrStartPosition(requested, saved, this.playbackDuration()));
    this._pendingSeek = position;
    this.paintProgress(position, this.playbackDuration());
    this.setLoadState('timeline');
    token.onTimeline = () => this.setLoadState('frame');
    token.progress = (media, fraction) => {
      if (!this.loadPanel || this.loadPanel.hidden || this._dvr !== token) return;
      const phase = this.loadPanel.dataset.playerLoad;
      if (media ? phase === 'frame' || phase === 'buffering' : phase === 'timeline') {
        this.loadPanel.querySelector('progress').value = Math.round(100 * fraction);
      }
    };
    const fail = () => {
      if (this._dvr !== token) return;
      this._pendingSeek = this.clockTime();
      this.stopDVR();
      this.setLoadState('error');
    };
    try {
      await attachDVR(video, token, position, fail);
      if (this._dvr !== token) return;
      token.attached = true;
      if (token.playWhenAttached) {
        token.playWhenAttached = false;
        video.play().catch(() => this.updatePlayButton());
      }
    } catch (error) {
      fail();
      console.warn('Live playback unavailable', error);
    }
  }

  stopDVR() {
    const token = this._dvr;
    this._dvr = null;
    this._awaitingDuration = false;
    detachDVR(token);
  }

  stopPlayableWatch() {
    this.stopDVR();
    this._playableObserver?.disconnect();
    this._playableObserver = null;
    if (this._playableRecheck) {
      for (const event of ['play', 'seeked', 'timeupdate', 'ended']) this.video.removeEventListener(event, this._playableRecheck);
      this._playableRecheck = null;
    }
    this._refreshCleanup?.();
  }

  applyPlayableState() {
    const state = this.container?.querySelector('[data-playable-state]');
    if (!state?.isConnected) return;
    const open = state.dataset.ingestOpen === 'true';
    const next = Number(state.dataset.playableThrough);
    const authoritative = Number(state.dataset.authoritativeDuration);
    const previous = Number(this.container.dataset.duration);
    const nextDuration = Number.isFinite(authoritative) && authoritative > 0 ? authoritative : (open ? 0 : next);
    const hasNext = Number.isFinite(nextDuration) && nextDuration > 0;
    const changed = hasNext && (!Number.isFinite(previous) || Math.abs(nextDuration - previous) >= 0.001);
    const grew = changed && (!Number.isFinite(previous) || nextDuration > previous + 0.001);
    this.container.dataset.ingestOpen = String(open);
    if (changed) this.container.dataset.duration = String(nextDuration);
    if (open && !hasNext) this.container.dataset.duration = '0';
    if (!open) {
      const final = Number(state.dataset.finalDuration);
      if (Number.isFinite(final) && final > 0) this.container.dataset.finalDuration = String(final);
    }
    this.paintPlayableDuration();
    if (state.dataset.dvr === 'true') {
      void this.startDVR();
      return;
    }
    if (this._dvr) {
      const at = this.video.currentTime;
      const playing = !this.video.paused;
      this.stopDVR();
      this.video.removeAttribute('src');
      this.video.preload = 'metadata';
      this.video.querySelector('source')?.removeAttribute('type');
      this.refreshGrowingMedia(at);
      if (playing) this.video.play().catch(() => {});
      return;
    }
    if (grew && this.shouldExtendGrowingMedia(nextDuration)) this.refreshGrowingMedia();
  }

  refreshPlayableMediaIfNeeded(targetTime) {
    if (this._dvr) return;
    const duration = Number(this.container?.dataset?.duration);
    if (!Number.isFinite(duration) || duration <= 0) return;
    if (this.shouldExtendGrowingMedia(duration, targetTime)) this.refreshGrowingMedia(targetTime);
  }

  paintPlayableDuration() {
    if (this.seeking) return;
    const time = this.clockTime() ?? 0;
    this.paintProgress(Number.isFinite(time) ? time : 0, this.playbackDuration());
    if (this.timelineLane) this.renderTimelineDetails();
  }

  // Already-loaded media is the element duration, not the short lookahead buffer.
  loadedMediaEnd() {
    const video = this.video;
    if (!video) return NaN;
    if (Number.isFinite(video.duration) && video.duration > 0) return video.duration;
    let end = NaN;
    try {
      for (let i = 0; i < video.buffered.length; i++) {
        const value = video.buffered.end(i);
        if (Number.isFinite(value) && (!Number.isFinite(end) || value > end)) end = value;
      }
    } catch (_) {}
    return end;
  }

  shouldExtendGrowingMedia(next, targetTime) {
    const video = this.video;
    if (!video || !Number.isFinite(next) || next <= 0) return false;
    const time = Number.isFinite(targetTime) ? targetTime : video.currentTime;
    const loaded = this.loadedMediaEnd();
    if (!Number.isFinite(time) || !Number.isFinite(loaded) || loaded <= 0) return false;
    if (loaded + 0.25 >= next) return false;
    return video.ended || loaded - time <= PLAYABLE_NEAR_END_SECONDS;
  }

  // Reload the existing MP4 stream once so new bytes can play. Do not assign
  // video.src, and do not leave playback at 0.
  refreshGrowingMedia(targetTime) {
    const video = this.video;
    const source = video?.querySelector('source');
    if (!video || !source || this._refreshingMedia || this._switchingQuality) return;
    const savedTime = Number.isFinite(targetTime) ? targetTime : Number.isFinite(video.currentTime) ? video.currentTime : 0;
    const wasPlaying = !this.outputPaused() || (video.ended && !Number.isFinite(targetTime));
    const rate = video.playbackRate;
    const path = (source.getAttribute('src') || '').split('?')[0];
    if (!path) return;
    this._refreshingMedia = true;
    let settled = false;
    let giveUp = 0;
    const settle = () => {
      if (settled) return;
      settled = true;
      clearPageTimeout(giveUp);
      this._refreshGiveUp = 0;
      this._refreshCleanup = null;
      video.removeEventListener('loadedmetadata', restoreTime);
      video.removeEventListener('canplay', settle);
      video.removeEventListener('error', fail);
      const duration = this.playbackDuration();
      let target = savedTime;
      if (Number.isFinite(duration) && duration > 0) target = Math.min(savedTime, duration);
      if (target > 0) {
        try { video.currentTime = target; } catch (_) {}
      }
      if (Number.isFinite(rate) && rate > 0) video.playbackRate = rate;
      if (wasPlaying) video.play().catch(() => {});
      this._refreshingMedia = false;
      this.paintPlayableDuration();
    };
    const restoreTime = () => {
      if (savedTime <= 0) return;
      const duration = this.playbackDuration();
      const target = Number.isFinite(duration) && duration > 0 ? Math.min(savedTime, duration) : savedTime;
      try { video.currentTime = target; } catch (_) {}
    };
    const fail = () => {
      if (settled) return;
      settled = true;
      clearPageTimeout(giveUp);
      video.removeEventListener('loadedmetadata', restoreTime);
      video.removeEventListener('canplay', settle);
      video.removeEventListener('error', fail);
      this._refreshingMedia = false;
      this._refreshGiveUp = 0;
      this._refreshCleanup = null;
    };
    giveUp = pageTimeout(fail, 8000);
    this._refreshGiveUp = giveUp;
    this._refreshCleanup = () => {
      if (settled) return;
      settled = true;
      clearPageTimeout(giveUp);
      video.removeEventListener('loadedmetadata', restoreTime);
      video.removeEventListener('canplay', settle);
      video.removeEventListener('error', fail);
      this._refreshingMedia = false;
      this._refreshGiveUp = 0;
      this._refreshCleanup = null;
    };
    video.addEventListener('loadedmetadata', restoreTime);
    video.addEventListener('canplay', settle);
    video.addEventListener('error', fail);
    source.setAttribute('src', `${path}?grow=${Date.now()}`);
    video.load();
  }

  seekMedia(time) {
    if (!Number.isFinite(time)) return;
    this._restored = true;
    this._awaitingDuration = false;
    if (this.video.readyState < 1 && this._dvr) {
      this._pendingSeek = time;
      this.setLoadState(this._dvr.started ? 'frame' : 'timeline');
      targetDVR(this._dvr, time);
      return;
    }
    if (this._dvr && this.video.duration > 0 && time > this.video.duration + .25) {
      mediaPlayback(this.video).cancelSeek();
      this._pendingSeek = time;
      this._awaitingDuration = true;
      this.setLoadState('extending');
      return;
    }
    if (!this.video.readyState || this.video.seeking || Math.abs(this.video.currentTime - time) > .001) {
      this._pendingSeek = time;
      this.setLoadState('frame');
    } else if (this.video.readyState >= 2) {
      this._pendingSeek = undefined;
      this.setLoadState('ready');
    }
    mediaPlayback(this.video).seekTo(time);
  }

  seekToTime(time) {
    const duration = this.playbackDuration();
    if (!Number.isFinite(duration) || duration <= 0) return;
    const target = clampSeek(time, duration);
    this.seekMedia(target);
    this.refreshPlayableMediaIfNeeded(target);
    this.paintProgress(target, duration);
    this.updateTimelineDetails(target);
  }

  paintProgress(time, duration) {
    const ready = Number.isFinite(duration) && duration > 0;
    const target = clampSeek(time, duration);
    this.progressFill.style.width = (ready ? target / duration * 100 : 0) + '%';
    this.seekSlider.disabled = !ready;
    if (this.flagButton) this.flagButton.disabled = !ready || this.video.readyState < 1 || this._pendingSeek != null;
    this.seekSlider.max = ready ? String(duration) : '1';
    this.seekSlider.value = String(target);
    this.seekSlider.setAttribute('aria-valuetext', `${this.formatTime(target)} of ${this.formatTime(ready ? duration : 0)}`);
    this.timeDisplay.textContent = `${this.formatTime(target)} / ${this.formatTime(ready ? duration : 0)}`;
  }

  updateBuffered() {
    const duration = this.playbackDuration();
    const ranges = [];
    if (Number.isFinite(duration) && duration > 0) {
      for (let i = 0; i < this.video.buffered.length; i++) {
        const start = this.video.buffered.start(i) / duration * 100;
        const end = this.video.buffered.end(i) / duration * 100;
        ranges.push(`transparent ${start}%, rgba(255,255,255,.3) ${start}% ${end}%, transparent ${end}%`);
      }
    }
    this.progressBuffer.style.background = ranges.length ? `linear-gradient(to right, ${ranges.join(',')})` : 'none';
  }

  renderTimelineDetails() {
    const duration = this.playbackDuration();
    const matching = [...(this.markerManager?.markers || [])].sort((a, b) => a.timestamp - b.timestamp);
    const unique = new Map();
    for (const marker of matching) {
      const kind = isSkipSegment(marker) ? 'skips' : marker.marker_type === 'chapter' || marker.action_type === 'chapter' ? 'chapters' : 'markers';
      const key = `${kind}:${marker.timestamp}:${marker.title}`;
      if (!unique.has(key) || (marker.duration || 0) > (unique.get(key).duration || 0)) unique.set(key, {...marker, kind});
    }
    const markers = [...unique.values()];
    const entries = markers.map(m => ({start: m.timestamp, end: m.duration > 0 ? m.timestamp + m.duration : m.kind === 'chapters' ? (markers.find(next => next.kind === 'chapters' && next.timestamp > m.timestamp)?.timestamp ?? duration) : m.timestamp + .1, title: m.title || 'Marker', point: m.kind === 'markers' && !m.duration, skip: isSkipSegment(m), kind: m.kind}));
    entries.push(...(this.contextWindowManager?.windows || []).map(w => ({...w, kind: 'context'})));
    entries.push(...(this.clipManager?.clips || []).map(c => ({start: Number(c.StartTs ?? c.start_ts), end: Number(c.EndTs ?? c.end_ts), title: c.Title || c.title || 'Clip', kind: 'clips'})));
    this.timelineEntries = entries.filter(e => Number.isFinite(e.start) && Number.isFinite(e.end) && e.start >= 0 && e.start < duration && e.end > e.start).sort((a, b) => a.start - b.start);
    this.timelineLane.replaceChildren();
    this.timelineLane.hidden = !this.timelineEntries.length;
    this.container.querySelector('.timeline-heading').hidden = !this.timelineEntries.length && !this.flagButton;
    for (const entry of this.timelineEntries) {
      const segment = document.createElement('button');
      segment.type = 'button';
      segment.className = 'timeline-segment';
      segment.tabIndex = -1; // Previous/next controls provide keyboard navigation.
      segment.dataset.kind = entry.kind;
      segment.dataset.skip = String(!!entry.skip);
      segment.dataset.point = String(!!entry.point);
      segment.style.left = `${entry.start / duration * 100}%`;
      segment.style.width = `${(Math.min(entry.end, duration) - entry.start) / duration * 100}%`;
      segment.title = `${this.formatTime(entry.start)} · ${entry.title}${entry.skip ? ' · Auto-skip segment' : ''}`;
      segment.setAttribute('aria-label', segment.title);
      segment.addEventListener('click', () => this.seekToTime(entry.start));
      this.timelineLane.appendChild(segment);
    }
    this.updateTimelineDetails(this.video.currentTime);
  }

  updateTimelineDetails(time) {
    const active = entryAtTime(this.timelineEntries, time);
    this.timelineTitle.textContent = active?.title || (this.timelineEntries.length ? `${this.timelineEntries.length} timeline entries` : '');
    this.timelineTitle.title = active?.title || '';
    this.timelinePrevious.disabled = !this.timelineEntries.length || time <= (this.timelineEntries[0]?.start ?? 0);
    this.timelineNext.disabled = !adjacentEntry(this.timelineEntries, time, 1);
    for (const [i, element] of [...this.timelineLane.children].entries()) element.classList.toggle('is-current', this.timelineEntries[i] === active);
  }
  
  updateProgress() {
    if (this.seeking) return;
    this.paintProgress(this.clockTime(), this.playbackDuration());
    this.updateTimelineDetails(this.clockTime());

    if (this.markerManager) {
      this.markerManager.renderIfNeeded();
    }

    if (this.clipManager) {
      this.clipManager.renderIfNeeded();
    }
  }
  
  formatTime(seconds) {
    if (isNaN(seconds)) return '0:00';
    
    const h = Math.floor(seconds / 3600);
    const m = Math.floor((seconds % 3600) / 60);
    const s = Math.floor(seconds % 60);
    
    if (h > 0) {
      return `${h}:${m.toString().padStart(2, '0')}:${s.toString().padStart(2, '0')}`;
    }
    return `${m}:${s.toString().padStart(2, '0')}`;
  }
  
  toggleMute() {
    this.settings.muted = !this.settings.muted;
    localStorage.setItem('videoPlayer.muted', String(this.settings.muted));
    this.applyOutputVolume();
  }
  
  setVolume(volume) {
    this.settings.volume = volume;
    localStorage.setItem('videoPlayer.volume', volume);
    if (volume > 0 && this.settings.muted) {
      this.settings.muted = false;
      localStorage.setItem('videoPlayer.muted', 'false');
    }
    this.applyOutputVolume();
  }

  applyOutputVolume() {
    const volume = Math.max(0, Math.min(1, Number(this.settings.volume) || 0));
    const muted = !!this.settings.muted || volume === 0;
    if (this.video) {
      this.video.volume = volume;
      this.video.muted = muted;
    }
    this.updateVolumeIcon();
  }
  
  updateVolumeIcon() {
    const highIcon = this.volumeBtn?.querySelector('.volume-high-icon');
    const mutedIcon = this.volumeBtn?.querySelector('.volume-muted-icon');
    if (!highIcon || !mutedIcon) return;
    const silent = !this.video || this.video.muted || this.video.volume === 0;
    highIcon.classList.toggle('hidden', silent);
    mutedIcon.classList.toggle('hidden', !silent);
  }
  
  setPlaybackRate(rate) {
    this.video.playbackRate = rate;
    this.settings.playbackRate = rate;
    localStorage.setItem('videoPlayer.playbackRate', rate);
  }
  
  toggleFullscreen() {
    if (this.isFullscreen) this.exitFullscreen();
    else this.enterFullscreen();
  }

  enterFullscreen() {
    const el = this.container;
    if (el.requestFullscreen) {
      const pending = el.requestFullscreen();
      if (pending && typeof pending.catch === 'function') pending.catch(() => this.enterFallbackFullscreen());
      return;
    }
    if (el.webkitRequestFullscreen) {
      el.webkitRequestFullscreen();
      return;
    }
    this.enterFallbackFullscreen();
  }

  // The document Fullscreen API is missing on some phones. The video element's
  // own fullscreen replaces this chrome with system controls that stay open.
  enterFallbackFullscreen() {
    this._cssFullscreen = true;
    this.container.classList.add('fullscreen');
    document.documentElement.classList.add('player-fullscreen');
    this.isFullscreen = true;
    this.syncFullscreenChrome();
    this.showControls();
  }

  exitFullscreen() {
    if (document.fullscreenElement && document.exitFullscreen) document.exitFullscreen();
    else if (document.webkitFullscreenElement && document.webkitExitFullscreen) document.webkitExitFullscreen();
    if (this.video.webkitDisplayingFullscreen && typeof this.video.webkitExitFullscreen === 'function') {
      this.video.webkitExitFullscreen();
    }
    if (!this._cssFullscreen) return;
    this._cssFullscreen = false;
    this.isFullscreen = false;
    this.container.classList.remove('fullscreen');
    document.documentElement.classList.remove('player-fullscreen');
    this.syncFullscreenChrome();
    this.showControls();
  }
  
  handleFullscreenChange() {
    const native = document.fullscreenElement === this.container
      || document.webkitFullscreenElement === this.container
      || !!this.video.webkitDisplayingFullscreen;
    if (native) this._cssFullscreen = false;
    if (this.seeking && this.seekSlider && !this.seekSlider.matches(':active')) this.seeking = false;
    this.isFullscreen = native || !!this._cssFullscreen;
    if (!this.isFullscreen) {
      this.container.classList.remove('fullscreen');
      document.documentElement.classList.remove('player-fullscreen');
    }
    this.syncFullscreenChrome();
    this.showControls();
  }

  syncFullscreenChrome() {
    const enterIcon = this.fullscreenBtn?.querySelector('.fullscreen-enter-icon');
    const exitIcon = this.fullscreenBtn?.querySelector('.fullscreen-exit-icon');
    enterIcon?.classList.toggle('hidden', this.isFullscreen);
    exitIcon?.classList.toggle('hidden', !this.isFullscreen);
    this.container.classList.toggle('fullscreen', this.isFullscreen);
    document.documentElement.classList.toggle('player-fullscreen', this.isFullscreen && !document.fullscreenElement);
  }
  
  toggleTheaterMode() {
    this.setTheaterMode(!this.isTheaterMode);
  }

  setTheaterMode(enabled) {
    const page = this.container.closest('[data-watch-page]');
    if (!page) return;
    this.isTheaterMode = enabled;
    page.classList.toggle('is-theater', enabled);
    this.container.classList.toggle('theater-mode', this.isTheaterMode);
    this.theaterBtn?.setAttribute('aria-pressed', String(enabled));
    this.theaterBtn?.setAttribute('aria-label', enabled ? 'Exit theater mode' : 'Theater mode');
    if (this.theaterBtn) this.theaterBtn.title = enabled ? 'Exit theater mode (T)' : 'Theater mode (T)';
    try { localStorage.setItem('videoPlayer.theaterMode', String(enabled)); } catch (_) {}
    
    // Dispatch event for parent page to adjust layout
    this.container.dispatchEvent(new CustomEvent('theatermodechange', {
      detail: { enabled: this.isTheaterMode }
    }));
  }
  
  togglePictureInPicture() {
    const video = this.video;
    if (document.pictureInPictureElement) {
      document.exitPictureInPicture();
      return;
    }
    if (video.webkitPresentationMode === 'picture-in-picture' && typeof video.webkitSetPresentationMode === 'function') {
      video.webkitSetPresentationMode('inline');
      return;
    }
    if (document.pictureInPictureEnabled && typeof video.requestPictureInPicture === 'function') {
      video.requestPictureInPicture().catch(() => {});
      return;
    }
    if (video.webkitSupportsPresentationMode?.('picture-in-picture')) {
      video.webkitSetPresentationMode('picture-in-picture');
    }
  }
  
  showControls() {
    this.controlsVisible = true;
    this.container.classList.remove('is-idle');
    this.controlsContainer?.classList.remove('hidden');
    this.armHideTimer();
  }

  armHideTimer() {
    clearPageTimeout(this.hideControlsTimeout);
    if (!this.outputPaused()) {
      this.hideControlsTimeout = pageTimeout(() => this.hideControls(), 3000);
    }
  }

  // A tapped button stays :focus-visible on a phone, which used to pin the bar
  // open. Hold it for a keyboard user, or while a slider is being dragged.
  controlsHeldByFocus() {
    const active = document.activeElement;
    if (!active || !this.controlsContainer?.contains(active)) return false;
    if (active.matches('select')) return true;
    if (active.matches('input, textarea')) return active.matches(':active') || !!this._keyboardFocus;
    return !!this._keyboardFocus;
  }
  
  hideControls() {
    if (this.seeking && this.seekSlider && !this.seekSlider.matches(':active')) this.seeking = false;
    const playing = !this.outputPaused();
    if (!playing || this.seeking || this.momentFlag?.active || (this.loadPanel && !this.loadPanel.hidden) || this.controlsHeldByFocus()) {
      if (playing) this.armHideTimer();
      return;
    }
    const active = document.activeElement;
    if (active && this.controlsContainer?.contains(active)) {
      this._hidingControls = true;
      active.blur();
      this._hidingControls = false;
    }
    this.controlsVisible = false;
    this.controlsContainer?.classList.add('hidden');
    this.container.classList.add('is-idle');
  }
  
  seekRelative(seconds) {
    const now = this.clockTime();
    if (!Number.isFinite(now)) return;
    const duration = this.playbackDuration();
    const next = now + seconds;
    if (Number.isFinite(duration) && duration > 0) this.seekToTime(next);
    else {
      const target = Math.max(0, next);
      this.seekMedia(target);
    }
  }
  
  changeVolume(delta) {
    const newVolume = Math.max(0, Math.min(1, (Number(this.settings.volume) || 0) + delta));
    this.setVolume(newVolume);
    this.volumeSlider.value = newVolume * 100;
  }
  
  changePlaybackRate(delta) {
    const rates = [0.25, 0.5, 0.75, 1, 1.25, 1.5, 1.75, 2];
    const currentIndex = rates.indexOf(this.video.playbackRate);
    const newIndex = Math.max(0, Math.min(rates.length - 1, currentIndex + Math.sign(delta)));
    
    this.setPlaybackRate(rates[newIndex]);
    this.playbackRateSelect.value = rates[newIndex];
  }
  
  seekToPercent(percent) {
    const duration = this.playbackDuration();
    const base = Number.isFinite(duration) && duration > 0 ? duration : this.video.duration;
    if (!Number.isFinite(base) || base <= 0) return;
    this.seekToTime((percent / 100) * base);
  }

  // Position tracking methods
  initPositionTracking() {
    // Start interval to save position periodically (every 5 seconds during playback)
    this.positionSaveInterval = pageInterval(() => {
      if (!this.outputPaused() && !this.video.ended) {
        this.saveCurrentPosition();
      }
    }, 5000);

    // Save position when page unloads
    pageListen(window, 'beforeunload', () => {
      this.saveCurrentPosition();
    });
  }

  restoreSavedPosition() {
    if (this._pendingSeek != null) {
      this.seekMedia(this._pendingSeek);
      return;
    }
    if (this._restored) return;
    this._restored = true;
    const limit = this.playbackDuration();
    const bounded = Number.isFinite(limit) && limit > 0;
    const urlT = parseFloat(new URLSearchParams(window.location.search).get('t') || '');
    if (Number.isFinite(urlT) && urlT >= 0 && bounded && urlT < limit) {
      this.seekMedia(urlT);
      return;
    }

    const savedPosition = parseFloat(this.container.dataset.savedPosition || '0');

    // Only restore if we have a valid saved position and it's not at the very beginning or end
    if (savedPosition > 1 && bounded && savedPosition < limit - 5) {
      this.seekMedia(savedPosition);
      console.log(`Restored playback position: ${savedPosition.toFixed(2)}s`);
    }
  }

  saveCurrentPosition() {
    if (!this.videoID || !this.video || this._pendingSeek != null) return;

    const currentPos = this.clockTime();
    
    // Only save if position has changed significantly (threshold)
    if (Math.abs(currentPos - this.lastSavedPosition) < this.positionSaveThreshold) {
      return;
    }

    this.lastSavedPosition = currentPos;

    // Send position to server (fire and forget, no need to wait for response)
    pageFetch(`/api/videos/${encodeURIComponent(this.videoID)}/position`, {
      keepalive: true,
      method: 'POST',
      headers: {
        'Content-Type': 'application/json',
      },
      body: JSON.stringify({
        position: currentPos
      })
    }).catch(err => {
      // Silent fail - position tracking is not critical
      console.debug('Failed to save playback position:', err);
    });
  }
}

class ContextWindowManager {
  constructor(videoID, player = null) {
    this.videoID = videoID;
    this.player = player;
    this.windows = [];
    this.activeID = null;
    this.player?.video?.addEventListener('loadedmetadata', () => this.renderRail());
    const contextList = document.querySelector('[data-context-list]');
    if (player && contextList) {
      this.highlight = new RangeListHighlight(player, contextList, '[data-range-start]');
    }
  }

  async load() {
    if (this.loading) return;
    this.loading = true;
    try {
      const res = await pageFetch(`/api/videos/${encodeURIComponent(this.videoID)}/context-windows`, { headers: { Accept: 'application/json' } });
      if (!res.ok) return;
      this.windows = ((await res.json()) || []).map(raw => ({
        id: String(raw.ID ?? raw.id ?? ''),
        start: Number(raw.StartTs ?? raw.start_ts ?? 0),
        end: Number(raw.EndTs ?? raw.end_ts ?? 0),
        title: String(raw.Title ?? raw.title ?? 'Context'),
        summary: String(raw.Summary ?? raw.summary ?? ''),
        topics: asStringArray(raw.Topics ?? raw.topics),
        entities: asStringArray(raw.Entities ?? raw.entities),
        stale: Boolean(raw.EvidenceStale ?? raw.evidence_stale ?? false),
        kind: String(raw.Kind ?? raw.kind ?? 'window'),
        parentId: String(raw.ParentID ?? raw.parent_id ?? ''),
        hook: String(raw.Hook ?? raw.hook ?? ''),
      })).filter(w => w.id && w.end > w.start);

      this.loaded = true;
      this.renderRail();
    } catch (_) {
      // Context Windows are additive; playback remains available on failure.
    } finally {
      this.loading = false;
    }
  }

  renderRail() { this.player?.renderTimelineDetails(); }

  seek(w) { if (this.player?.video) { seekDisplayed(this.player.video, w.start); void this.player.video.play(); } else { window.RewindNavigation.navigate(`/videos/${encodeURIComponent(this.videoID)}?t=${w.start}`); } }
  updateActive() { this.player?.updateTimelineDetails(this.player.video.currentTime); }

}

function formatContextTime(seconds) {
  const s = Math.max(0, Math.floor(Number(seconds) || 0));
  const h = Math.floor(s / 3600), m = Math.floor((s % 3600) / 60), sec = s % 60;
  return h ? `${h}:${String(m).padStart(2, '0')}:${String(sec).padStart(2, '0')}` : `${m}:${String(sec).padStart(2, '0')}`;
}

function asStringArray(value) {
  if (!Array.isArray(value)) return [];
  return value.map((item) => String(item ?? '').trim()).filter(Boolean);
}

function contextWindowTooltip(w) {
  const lines = [w?.title || 'Context'];
  if (Array.isArray(w?.topics) && w.topics.length) lines.push(`Topics: ${w.topics.join(', ')}`);
  if (Array.isArray(w?.entities) && w.entities.length) lines.push(`Entities: ${w.entities.join(', ')}`);
  return lines.join('\n');
}

class MarkerManager {
  constructor(player) {
    this.player = player;
    this.markers = [];
    this.skipSegments = [];
    this.lastSkipCheck = 0;
    this.renderedForDuration = null;
    this.loadVersion = 0;
    pageListen(document, 'rewind-markers-changed', event => {
      if (event.detail === player.videoID) this.load();
    });

    this.load();
  }

  async load() {
    if (!this.player.videoID) return;
    const version = ++this.loadVersion;
    try {
      const res = await pageFetch(`/api/videos/${encodeURIComponent(this.player.videoID)}/markers`, {
        headers: { 'Accept': 'application/json' }
      });
      if (!res.ok) return;
      const markers = await res.json();
      if (this.loadVersion !== version) return;
      this.markers = markers;
      
      this.skipSegments = this.markers.filter(isSkipSegment);
      
      this.renderedForDuration = null;
      this.renderIfNeeded();
    } catch (_) {
      // Best-effort; no UI error surface yet.
    }
  }

  formatTime(seconds) {
    if (!isFinite(seconds) || seconds < 0) return '0:00';
    const h = Math.floor(seconds / 3600);
    const m = Math.floor((seconds % 3600) / 60);
    const s = Math.floor(seconds % 60);
    if (h > 0) {
      return `${h}:${m.toString().padStart(2, '0')}:${s.toString().padStart(2, '0')}`;
    }
    return `${m}:${s.toString().padStart(2, '0')}`;
  }

  deleteMarker(id) {
    if (!id || typeof id !== 'string') return;
    if (id.startsWith('sb:')) return;
    document.querySelector(`[data-marker-delete="${CSS.escape(id)}"]`)?.click();
  }
  
  checkAutoSkip() {
    const currentTime = this.player.video.currentTime;
    
    // Avoid rapid re-checks (debounce to 0.5s)
    if (Math.abs(currentTime - this.lastSkipCheck) < 0.5) {
      return;
    }
    this.lastSkipCheck = currentTime;
    
    // Check if we're inside a skip segment
    for (const seg of this.skipSegments) {
      const start = seg.timestamp;
      const end = start + seg.duration;
      
      // If we're in the segment and haven't passed the end
      if (currentTime >= start && currentTime < end) {
        // Check user preference
        const autoSkip = localStorage.getItem('videoPlayer.autoSkipSponsors');
        if (autoSkip !== 'false') { // Default enabled
          this.skipSegment(seg, end);
        } else {
          this.showSkipButton(seg, end);
        }
        break; // Only handle one segment at a time
      }
    }
  }
  
  skipSegment(segment, endTime) {
    console.log(`[SponsorBlock] Auto-skipping: ${segment.title}`);
    seekDisplayed(this.player.video, endTime + 0.1);
    this.showSkipNotification(segment);
  }
  
  showSkipNotification(segment) {
    // Use the pre-rendered toast element from the VideoPlayerControls templ
    const toast = this.player.container.querySelector('[data-skip-notification]');
    if (!toast) return;
    const textEl = toast.querySelector('[data-skip-notification-text]');
    if (textEl) textEl.textContent = `Skipped: ${segment.title}`;
    toast.classList.remove('hidden', 'fade-out');

    // Auto-hide after 2 seconds
    clearPageTimeout(this._skipNotifTimeout);
    this._skipNotifTimeout = pageTimeout(() => {
      toast.classList.add('fade-out');
      pageTimeout(() => toast.classList.add('hidden'), 300);
    }, 2000);
  }
  
  showSkipButton(segment, endTime) {
    // Show skip button overlay (if auto-skip disabled)
    // For now, just log - can be enhanced later
    console.log(`[SponsorBlock] Segment available to skip: ${segment.title}`);
  }

  renderIfNeeded() {
    const duration = this.player.playbackDuration();
    if (!duration || !isFinite(duration) || duration <= 0) return;
    if (this.renderedForDuration === duration) return;
    this.renderedForDuration = duration;
    this.render();
  }

  clearTicks() { this.player.timelineLane?.replaceChildren(); }

  render() { this.player.renderTimelineDetails(); }

}

class TranscriptManager {
  constructor(player) {
    this.player = player;
    this.panel = this.findPanel();
    this.listEl = this.panel?.querySelector('[data-transcript-list]') || null;
    this.searchEl = this.panel?.querySelector('[data-transcript-search]') || null;
    this.statusEl = this.panel?.querySelector('[data-transcript-status]') || null;
    this.cues = [];
    this.view = [];
    this.heights = [];
    this.query = '';
    this.notice = '';
    this.indexReady = false;
    this.loading = null;
    this.loadGen = 0;
    this.activeIndex = -1;
    this.userScrolling = false;
    this.autoScrolling = false;
    this.lastFollow = null;
    this.windowEl = null;
    this.paintedStart = -1;
    this.paintedEnd = -1;
    this.renderFrame = 0;
    this.seenRev = this.listEl?.querySelector('#transcript-index-rev')?.dataset.transcriptRev || '0';

    if (this.panel && this.listEl) {
      // A default VTT track holds up canplay while the browser downloads and
      // parses the entire recording. Share the live index with the player.
      if (player.video.hasAttribute('data-live-captions') && typeof VTTCue === 'function') {
        this.liveTrack = player.video.addTextTrack('subtitles', 'English', 'en');
        this.liveTrack.mode = localStorage.getItem('videoPlayer.captionsEnabled') === 'false' ? 'hidden' : 'showing';
        player.restoreCaptionSettings();
        player.video.addEventListener('seeking', () => this.syncLiveCaptions());
      }
      this.attach();
      const listObserver = new PageMutationObserver(() => this.onTranscriptMutation());
      listObserver.observe(this.listEl, { childList: true, subtree: true, attributes: true, attributeFilter: ['data-transcript-rev'] });
      const reveal = new PageMutationObserver(() => this.onTimeUpdate());
      reveal.observe(this.panel, { attributes: true, attributeFilter: ['style'] });
      if (typeof ResizeObserver === 'function') {
        const resize = new ResizeObserver(() => this.scheduleRender());
        resize.observe(this.listEl);
        onPageCleanup(() => resize.disconnect());
      }
      if (this.liveTrack || this.panel.style.display !== 'none') this.loadIndex();
    }
  }

  findPanel() {
    if (!this.player.videoID) return null;
    return document.querySelector(`[data-transcript-panel][data-video-id="${CSS.escape(this.player.videoID)}"]`);
  }

  attach() {
    if (this.searchEl) {
      this.searchEl.addEventListener('input', () => this.applyFilter());
    }
    if (this.player.video) {
      this.player.video.addEventListener('timeupdate', () => this.onTimeUpdate());
    }
    if (this.listEl) {
      this.listEl.addEventListener('scroll', () => {
        if (this.autoScrolling) return;
        this.userScrolling = true;
        this.scheduleRender();
      }, { passive: true });
    }
  }

  indexURL() {
    const hinted = this.panel?.dataset.transcriptIndex;
    if (hinted) return hinted;
    return `/api/videos/${encodeURIComponent(this.player.videoID)}/transcript/index`;
  }

  onTranscriptMutation() {
    const change = this.listEl?.querySelector('#transcript-index-rev')?.dataset;
    const rev = change?.transcriptRev || '';
    if (!rev || rev === this.seenRev) return;
    const since = this.indexReady && !this.loading && this.seenRev === change.previousRev
      ? Number(change.tailStart) || 0 : 0;
    this.seenRev = rev;
    if (!this.liveTrack && this.panel.style.display === 'none') {
      this.indexReady = false;
      return;
    }
    this.loadIndex({ force: true, since });
  }

  loadIndex({ force = false, since = 0 } = {}) {
    if (!this.panel || !this.player.videoID) return;
    if (!this.liveTrack && !force && this.panel.style.display === 'none') return;
    if (!force && this.loading) return;
    const gen = ++this.loadGen;
    const preserve = this.indexReady;
    const scrollTop = this.listEl?.scrollTop || 0;
    this.loading = (async () => {
      try {
        const url = new URL(this.indexURL(), location.href);
        if (since > 0) url.searchParams.set('since', String(since));
        const res = await pageFetch(url, { headers: { Accept: 'application/json' } });
        if (gen !== this.loadGen) return;
        if (!res.ok) throw new Error(String(res.status));
        const data = await res.json();
        if (gen !== this.loadGen) return;
        if (since > 0 && data.replace_from === since && Array.isArray(data.cues)) {
          data.cues = this.cues.filter(cue => cue.start < since).concat(data.cues);
        }
        this.applyIndex(data, preserve && (this.userScrolling || this.query) ? scrollTop : null);
      } catch (_) {
        if (gen !== this.loadGen) return;
        this.seenRev = '';
        if (preserve) return;
        this.indexReady = false;
        this.showMessage('Could not load the transcript.');
      } finally {
        if (gen === this.loadGen) this.loading = null;
      }
    })();
  }

  applyIndex(data, scrollTop) {
    this.cues = Array.isArray(data?.cues) ? data.cues : [];
    this.syncLiveCaptions(true);
    this.notice = String(data?.notice || '');
    this.indexReady = true;
    this.heights = [];
    this.paintedStart = -1;
    this.paintedEnd = -1;
    this.query = (this.searchEl?.value || '').trim();
    this.view = filterTranscriptCues(this.cues, this.query);
    this.activeIndex = -1;
    this.setStatus();
    if (scrollTop != null && this.listEl) {
      this.autoScrolling = true;
      this.listEl.scrollTop = scrollTop;
      this.autoScrolling = false;
      this.render();
      return;
    }
    this.render();
    const time = this.player?.video?.currentTime;
    if (!this.query && Number.isFinite(time)) {
      this.activeIndex = cueIndexAtTime(this.view, time);
      this.lastFollow = time;
      this.revealIndex(this.activeIndex);
    }
  }

  applyFilter() {
    this.query = (this.searchEl?.value || '').trim();
    this.view = filterTranscriptCues(this.cues, this.query);
    this.heights = [];
    this.paintedStart = -1;
    this.paintedEnd = -1;
    this.activeIndex = -1;
    this.setStatus();
    if (this.listEl && this.query) {
      this.autoScrolling = true;
      this.listEl.scrollTop = 0;
      this.autoScrolling = false;
    }
    this.render();
    if (!this.query) this.onTimeUpdate();
  }

  setStatus() {
    if (!this.statusEl) return;
    if (this.query) {
      const count = this.view.length;
      this.statusEl.hidden = false;
      this.statusEl.textContent = count === 1 ? '1 match' : `${count} matches`;
      return;
    }
    if (this.notice) {
      this.statusEl.hidden = false;
      this.statusEl.textContent = this.notice;
      return;
    }
    this.statusEl.textContent = '';
    this.statusEl.hidden = true;
  }

  transcriptInner() {
    return this.listEl?.querySelector('#transcript-list-inner');
  }

  showMessage(text) {
    const inner = this.transcriptInner();
    if (!inner) return;
    inner.style.height = '';
    inner.replaceChildren();
    this.windowEl = null;
    const note = document.createElement('div');
    note.className = 'text-xs text-muted font-sans';
    note.textContent = text;
    inner.append(note);
  }

  // pinScrollport keeps the cue list as the scrollport when the side column
  // does not give it a height. A list that grows with every cue cannot scroll.
  pinScrollport(total) {
    const list = this.listEl;
    if (!list || !(total > 0)) return;
    const room = window.innerHeight - Math.max(list.getBoundingClientRect().top, 0) - 16;
    if (!(room >= 240)) return;
    const cap = Math.min(room, 900);
    if (list.clientHeight <= cap + 1 && list.scrollHeight > list.clientHeight + 1) return;
    if (total > cap) list.style.maxHeight = `${cap}px`;
  }

  scheduleRender() {
    if (this.renderFrame) return;
    this.renderFrame = pageFrame(() => {
      this.renderFrame = 0;
      this.render();
    });
  }

  render(pass = 0) {
    if (!this.listEl || !this.indexReady) return;
    if (!this.view.length) {
      this.showMessage(this.query ? 'No matches.' : 'No captions.');
      return;
    }
    const inner = this.transcriptInner();
    if (!inner) return;
    const estimate = TRANSCRIPT_ROW_ESTIMATE;
    const total = transcriptTotalHeight(this.view.length, this.heights, estimate);
    inner.style.position = 'relative';
    inner.style.height = `${total}px`;
    this.pinScrollport(total);
    const range = transcriptVisibleRange(this.heights, this.view.length, this.listEl.scrollTop, this.listEl.clientHeight, estimate, TRANSCRIPT_OVERSCAN);
    const offset = transcriptOffset(this.heights, range.start, estimate);
    if (!this.windowEl?.isConnected) {
      inner.replaceChildren();
      const win = document.createElement('div');
      win.dataset.transcriptWindow = '';
      win.style.position = 'absolute';
      win.style.left = '0';
      win.style.right = '0';
      win.style.top = '0';
      inner.append(win);
      this.windowEl = win;
    }
    this.windowEl.style.transform = `translateY(${offset}px)`;
    if (range.start === this.paintedStart && range.end === this.paintedEnd && this.windowEl.childElementCount === range.end - range.start) {
      this.paintActive();
      return;
    }
    const fragment = document.createDocumentFragment();
    for (let i = range.start; i < range.end; i++) fragment.append(this.cueRow(this.view[i], i));
    this.windowEl.replaceChildren(fragment);
    this.paintedStart = range.start;
    this.paintedEnd = range.end;
    this.paintActive();
    this.measure(pass);
  }

  cueRow(cue, index) {
    const row = document.createElement('div');
    row.className = 'flex items-start gap-2 text-xs font-mono py-1';
    row.dataset.viewIndex = String(index);
    row.dataset.cueStart = String(cue?.start ?? '');
    row.dataset.cueEnd = String(cue?.end ?? '');
    row.dataset.cueText = cue?.text || '';
    const color = /^#[0-9a-fA-F]{6}$/.test(cue?.color || '') ? cue.color : '';
    if (color) row.style.borderLeft = `4px solid ${color}`;
    const button = document.createElement('button');
    button.type = 'button';
    button.className = 'px-2 py-1 text-xs uppercase tracking-wider transition-all border-2 bg-black text-white border-white/20 hover:border-white/40 active:scale-95 flex-shrink-0';
    button.textContent = formatTime(Number(cue?.start) || 0);
    button.addEventListener('click', () => {
      const start = Number(cue?.start);
      if (Number.isFinite(start) && typeof window.seekToTime === 'function') window.seekToTime(start);
    });
    row.append(button);
    if (cue?.speaker) {
      const key = String(cue?.key || '').trim();
      const speaker = document.createElement(key ? 'button' : 'span');
      speaker.className = key
        ? 'shrink-0 border-0 bg-transparent p-0 font-mono text-left cursor-pointer hover:underline'
        : 'shrink-0';
      if (key) {
        speaker.type = 'button';
        speaker.title = 'Assign person';
        speaker.setAttribute('aria-label', `Assign ${cue.speaker}`);
        speaker.addEventListener('click', (event) => {
          event.preventDefault();
          event.stopPropagation();
          if (typeof window.rewindOpenSpeakerIdentity === 'function') window.rewindOpenSpeakerIdentity(key);
        });
      }
      if (color) speaker.style.color = color;
      speaker.textContent = cue.speaker;
      row.append(speaker);
    }
    if (cue?.also) {
      const also = document.createElement('span');
      also.className = 'shrink-0 text-white/40';
      also.textContent = cue.also;
      row.append(also);
    }
    const text = document.createElement('div');
    text.className = 'text-white/80 min-w-0';
    text.textContent = cue?.text || '';
    if (Array.isArray(cue?.concurrent_speech) && cue.concurrent_speech.length) {
      const block = document.createElement('div');
      block.className = 'mt-1 border-l-2 border-white/20 pl-2 text-white/60';
      block.setAttribute('aria-label', 'Separated voices');
      const heading = document.createElement('span');
      heading.textContent = 'Overlapping speech · automatic';
      block.append(heading);
      for (const line of cue.concurrent_speech) {
        const part = document.createElement('div');
        const name = document.createElement('strong');
        name.textContent = line.name;
        part.append(name, '  ', line.text);
        block.append(part);
      }
      text.append(block);
    }
    row.append(text);
    return row;
  }

  paintActive() {
    if (!this.windowEl) return;
    for (const row of this.windowEl.querySelectorAll('[data-view-index]')) {
      const on = Number(row.dataset.viewIndex) === this.activeIndex;
      for (const name of PLAYBACK_HIGHLIGHT_CLASSES) row.classList.toggle(name, on);
    }
  }

  measure(pass) {
    if (!this.windowEl || !this.listEl || pass > 2) return;
    const top = this.listEl.scrollTop;
    const samples = [];
    for (const row of this.windowEl.querySelectorAll('[data-view-index]')) {
      const index = Number(row.dataset.viewIndex);
      const height = row.getBoundingClientRect().height;
      const previous = transcriptRowHeight(this.heights, index, TRANSCRIPT_ROW_ESTIMATE);
      if (!(height > 0) || Math.abs(height - previous) <= 0.5) continue;
      samples.push({ index, height, previous, offset: transcriptOffset(this.heights, index, TRANSCRIPT_ROW_ESTIMATE) });
    }
    let deltaAbove = 0;
    for (const sample of samples) {
      this.heights[sample.index] = sample.height;
      if (sample.offset < top) deltaAbove += sample.height - sample.previous;
    }
    const changed = samples.length > 0;
    if (deltaAbove) {
      this.autoScrolling = true;
      this.listEl.scrollTop += deltaAbove;
      this.autoScrolling = false;
    }
    if (!changed) return;
    this.paintedStart = -1;
    this.paintedEnd = -1;
    this.render(pass + 1);
  }

  revealIndex(index) {
    if (!this.listEl || index < 0) return;
    const height = transcriptRowHeight(this.heights, index, TRANSCRIPT_ROW_ESTIMATE);
    const offset = transcriptOffset(this.heights, index, TRANSCRIPT_ROW_ESTIMATE);
    const top = this.listEl.scrollTop;
    const view = this.listEl.clientHeight;
    if (view > 0 && offset >= top + 4 && offset + height <= top + view - 4) {
      this.paintActive();
      return;
    }
    const target = Math.max(0, offset - (Math.max(view, TRANSCRIPT_ROW_ESTIMATE) / 2) + (height / 2));
    this.autoScrolling = true;
    this.listEl.scrollTop = target;
    this.autoScrolling = false;
    this.render();
  }

  // followPlayhead scrolls to the cue under the playhead when the panel is open.
  // A hidden panel does not fetch or scan rows.
  followPlayhead() {
    if (!this.panel || this.panel.style.display === 'none') return;
    const time = this.player?.video?.currentTime;
    if (!Number.isFinite(time) || !this.indexReady || this.query) return;
    this.userScrolling = false;
    this.activeIndex = cueIndexAtTime(this.view, time);
    this.revealIndex(this.activeIndex);
  }

  syncLiveCaptions(force = false) {
    const track = this.liveTrack;
    if (!track) return;
    const now = this.player.video.currentTime;
    if (!Number.isFinite(now) || (!force && Math.abs(now - this.captionTime) < 30)) return;
    this.captionTime = now;
    for (const cue of this.liveCues || []) track.removeCue(cue);
    this.liveCues = [];
    for (const cue of this.cues) {
      if (cue.start > now + 90) break;
      if (cue.end < now - 45 || !(cue.end > cue.start)) continue;
      const text = String(cue.text || '').replaceAll('&', '&amp;').replaceAll('<', '&lt;');
      const item = new VTTCue(cue.start, cue.end, text);
      track.addCue(item);
      this.liveCues.push(item);
    }
  }

  onTimeUpdate() {
    this.syncLiveCaptions();
    if (!this.panel || this.panel.style.display === 'none') return;
    if (!this.indexReady) {
      this.loadIndex();
      return;
    }
    const time = this.player?.video?.currentTime;
    if (!Number.isFinite(time)) return;
    const jump = this.lastFollow == null || Math.abs(time - this.lastFollow) > 1.5;
    this.lastFollow = time;
    if (jump) this.userScrolling = false;
    const next = cueIndexAtTime(this.view, time);
    if (this.query) {
      this.activeIndex = next;
      this.paintActive();
      return;
    }
    if (next === this.activeIndex && !jump) return;
    this.activeIndex = next;
    this.paintActive();
    if (!this.userScrolling) this.revealIndex(next);
  }
}

class ClipManager {
  constructor(player) {
    this.player = player;
    this.clips = [];
    this.inPoint = null;
    this.outPoint = null;

    this.renderedForDuration = null;

    this.panel = this.findPanel();
    this.listEl = this.panel?.querySelector('[data-clips-list]') || null;
    this.rangeEl = this.panel?.querySelector('[data-clip-range]') || null;
    this.btnSetIn = this.panel?.querySelector('[data-clip-set-in]') || null;
    this.btnSetOut = this.panel?.querySelector('[data-clip-set-out]') || null;
    this.btnCreate = this.panel?.querySelector('[data-clip-create]') || null;

    this.attachPanelListeners();
    if (this.listEl) {
      this.highlight = new RangeListHighlight(player, this.listEl, '[data-clip-row][data-range-start]');
    }

    // Timeline imperative API for backend SSE control
    this.timeline = {
      addClip: (clip) => this.timelineAddClip(clip),
      removeClip: (clipId) => this.timelineRemoveClip(clipId),
      updateClip: (clipId, updates) => this.timelineUpdateClip(clipId, updates),
      clear: () => this.timelineClear()
    };
    
    // Load clips data for timeline overlay
    this.loadClipsForTimeline();
  }

  findPanel() {
    if (!this.player.videoID) return null;
    return document.querySelector(`[data-video-panel][data-video-id="${CSS.escape(this.player.videoID)}"]`);
  }

  attachPanelListeners() {
    if (this.btnSetIn) {
      this.btnSetIn.addEventListener('click', () => this.setInPoint());
    }
    if (this.btnSetOut) {
      this.btnSetOut.addEventListener('click', () => this.setOutPoint());
    }
    if (this.btnCreate) {
      this.btnCreate.addEventListener('click', () => this.createClipFromRange());
    }
    this.renderRange();
  }

  renderRange() {
    if (!this.rangeEl) return;
    const fmt = (v) => (typeof v === 'number' && isFinite(v)) ? v.toFixed(2) : '--';
    this.rangeEl.textContent = `In: ${fmt(this.inPoint)}  Out: ${fmt(this.outPoint)}`;
  }

  clipTime(time) {
    if (!Number.isFinite(time) || time < 0) return null;
    const duration = this.player.playbackDuration();
    if (Number.isFinite(duration) && duration > 0) return Math.min(time, duration);
    return time;
  }

  setInPoint() {
    const t = this.clipTime(this.player.video.currentTime);
    if (t == null) return;
    this.inPoint = t;
    this.renderRange();
  }

  setOutPoint() {
    const t = this.clipTime(this.player.video.currentTime);
    if (t == null) return;
    this.outPoint = t;
    this.renderRange();
  }

  async loadClipsForTimeline() {
    if (!this.player.videoID) return;
    try {
      const res = await pageFetch(`/api/videos/${encodeURIComponent(this.player.videoID)}/clips`, {
        headers: { 'Accept': 'application/json' }
      });
      if (!res.ok) return;
      this.clips = await res.json();
      this.renderTimeline();
    } catch (_) {
      // Best-effort.
    }
  }

  // Timeline imperative API methods (called by backend SSE)
  timelineAddClip(clip) {
    // clip: {id, startTime, endTime, color, title}
    const existing = this.clips.find(c => c.ID === clip.id || c.id === clip.id);
    if (existing) {
      // Update existing
      Object.assign(existing, {
        ID: clip.id,
        StartTs: clip.startTime,
        EndTs: clip.endTime,
        Color: clip.color,
        Title: clip.title
      });
    } else {
      // Add new
      this.clips.push({
        ID: clip.id,
        StartTs: clip.startTime,
        EndTs: clip.endTime,
        Color: clip.color,
        Title: clip.title
      });
    }
    this.renderTimeline();
  }

  timelineRemoveClip(clipId) {
    this.clips = this.clips.filter(c => 
      (c.ID !== clipId && c.id !== clipId)
    );
    this.renderTimeline();
  }

  timelineUpdateClip(clipId, updates) {
    const clip = this.clips.find(c => c.ID === clipId || c.id === clipId);
    if (clip) {
      if (updates.startTime !== undefined) clip.StartTs = updates.startTime;
      if (updates.endTime !== undefined) clip.EndTs = updates.endTime;
      if (updates.color !== undefined) clip.Color = updates.color;
      if (updates.title !== undefined) clip.Title = updates.title;
      this.renderTimeline();
    }
  }

  timelineClear() {
    this.clips = [];
    this.clearTimeline();
  }

  clearTimeline() {
    this.player.renderTimelineDetails();
  }

  renderIfNeeded() {
    const duration = this.player.playbackDuration();
    if (!duration || !isFinite(duration) || duration <= 0) return;
    if (this.renderedForDuration === duration) return;
    this.renderedForDuration = duration;
    this.renderTimeline();
  }

  renderTimeline() { this.player.renderTimelineDetails(); }

  // Clips are now server-rendered via components.ClipListContainer
  // This class only handles timeline overlay
  // Exports are now handled by Datastar + encoder service (see handlers_api_clip_exports.go)

  // DEPRECATED: exportClip method removed - exports are now handled by Datastar actions
  // The encoder service processes exports asynchronously and UI is updated via SSE patching

  async createClipFromRange() {
    if (!this.player.videoID) return;
    if (typeof this.inPoint !== 'number' || typeof this.outPoint !== 'number') return;

    let start = Math.min(this.inPoint, this.outPoint);
    let end = Math.max(this.inPoint, this.outPoint);
    const duration = this.player.playbackDuration();
    if (Number.isFinite(duration) && duration > 0) {
      start = Math.max(0, Math.min(start, duration));
      end = Math.max(0, Math.min(end, duration));
    }
    if (!isFinite(start) || !isFinite(end) || end <= start) return;

    const startInput = this.panel?.querySelector('[data-clip-create-start]');
    const endInput = this.panel?.querySelector('[data-clip-create-end]');
    const submitBtn = this.panel?.querySelector('[data-clip-create-submit]');

    if (!startInput || !endInput || !submitBtn) return;

    startInput.value = start;
    endInput.value = end;
    startInput.dispatchEvent(new Event('input', { bubbles: true }));
    endInput.dispatchEvent(new Event('input', { bubbles: true }));
    submitBtn.click();
  }

  async deleteClip(id) {
    // Delete is now handled by DataStar @delete() action in template
    // This legacy method kept for backwards compatibility but unused
    if (!id || typeof id !== 'string') return;
    try {
      const res = await pageFetch(`/api/clips/${encodeURIComponent(id)}`, { method: 'DELETE' });
      // Backend returns SSE that updates DOM + timeline automatically via DataStar
    } catch (_) {
      // Best-effort.
    }
  }
}


/**
 * Keyboard Shortcut Handler with YouTube parity
 */
class KeyboardShortcutHandler {
  constructor(player) {
    this.player = player;
    this.enabled = true;
    this.keybindings = { ...DEFAULT_KEYBINDINGS, ...getKeybindingsFromDOM() };
    this.keyMap = buildKeyMap(this.keybindings);
    this.attachListeners();
  }
  
  attachListeners() {
    pageListen(document, 'keydown', (e) => {
      if (!this.enabled) return;
      if (e.key === 'Escape') this.player.momentFlag?.cancel();
      const binding = this.keyMap[e.key];
      const flagShortcut = binding === 'create_marker' || (!binding && (e.key.toLowerCase() === 'g' || (e.shiftKey && e.key.toLowerCase() === 'm')));
      if (this.player.momentFlag && flagShortcut && !e.defaultPrevented && !e.ctrlKey && !e.altKey && !e.metaKey &&
          !e.target?.isContentEditable && !e.target?.closest?.('input, textarea, select, [role="textbox"]')) {
        e.preventDefault();
        if (!e.repeat) this.player.momentFlag.begin(e.code || e.key);
        return;
      }
      
      // Don't trigger if user is typing in an input
      if (e.key === 'Escape' && this.player.isFullscreen) {
        e.preventDefault();
        this.player.exitFullscreen();
        return;
      }
      if (
        e.target?.isContentEditable ||
          e.target?.tagName === 'INPUT' ||
          e.target?.tagName === 'BUTTON' ||
          e.target?.tagName === 'A' ||
        e.target?.tagName === 'TEXTAREA' ||
        e.target?.tagName === 'SELECT'
      ) {
        return;
      }
      
      this.handleKeyPress(e);
    });
  }
  
  handleKeyPress(e) {
    const key = e.key;
    const lowerKey = key.toLowerCase();
    const hasModifier = e.ctrlKey || e.metaKey || e.altKey;

    // Media keys
    if (key === 'MediaPlayPause') {
      e.preventDefault();
      this.player.togglePlayPause();
      return;
    }
    if (key === 'MediaTrackPrevious') {
      e.preventDefault();
      this.player.seekRelative(-10);
      return;
    }
    if (key === 'MediaTrackNext') {
      e.preventDefault();
      this.player.seekRelative(10);
      return;
    }

    // User-configurable keybindings (no modifiers)
    if (!hasModifier) {
      const action = this.keyMap[key];
      if (action) {
        e.preventDefault();
        this.executeKeybindingAction(action);
        return;
      }
    }

    // Playback controls
    if ((lowerKey === 'k' || lowerKey === ' ') && !hasModifier) {
      e.preventDefault();
      this.player.togglePlayPause();
      return;
    }
    if (lowerKey === 'arrowleft' && !e.shiftKey && !hasModifier) {
      e.preventDefault();
      this.player.seekRelative(-5);
      return;
    }
    if (lowerKey === 'arrowright' && !e.shiftKey && !hasModifier) {
      e.preventDefault();
      this.player.seekRelative(5);
      return;
    }

    // Frame navigation (when paused)
    if (lowerKey === ',' && this.player.video.paused && !hasModifier) {
      e.preventDefault();
      this.previousFrame();
      return;
    }
    if (lowerKey === '.' && this.player.video.paused && !hasModifier) {
      e.preventDefault();
      this.nextFrame();
      return;
    }

    // Playback rate
    if (lowerKey === '<' || (lowerKey === ',' && e.shiftKey)) {
      e.preventDefault();
      this.player.changePlaybackRate(-1);
      return;
    }
    if (lowerKey === '>' || (lowerKey === '.' && e.shiftKey)) {
      e.preventDefault();
      this.player.changePlaybackRate(1);
      return;
    }

    // Percentage seeking (0-9)
    if (/^[0-9]$/.test(lowerKey) && !hasModifier) {
      e.preventDefault();
      this.player.seekToPercent(parseInt(lowerKey) * 10);
      return;
    }

    // View modes
    if (lowerKey === 'f' && !hasModifier) {
      e.preventDefault();
      this.player.toggleFullscreen();
      return;
    }
    if (lowerKey === 't' && !hasModifier) {
      e.preventDefault();
      this.player.toggleTheaterMode();
      return;
    }
    if (lowerKey === 'i' && !e.shiftKey && !hasModifier) {
      e.preventDefault();
      this.player.togglePictureInPicture();
      return;
    }
    if (lowerKey === 'escape') {
      if (this.player.isFullscreen) {
        this.player.toggleFullscreen();
      }
      return;
    }

    // Clips (Shift variants - check before non-shift)
    if (lowerKey === 'i' && e.shiftKey && !hasModifier) {
      e.preventDefault();
      this.player.clipManager?.setInPoint();
      return;
    }
    if (lowerKey === 'o' && e.shiftKey && !hasModifier) {
      e.preventDefault();
      this.player.clipManager?.setOutPoint();
      return;
    }
    if (lowerKey === 'c' && e.shiftKey && !hasModifier) {
      e.preventDefault();
      this.player.clipManager?.createClipFromRange();
      return;
    }

    // Audio
    if (lowerKey === 'm' && !e.shiftKey && !hasModifier) {
      e.preventDefault();
      this.player.toggleMute();
      return;
    }
    if (lowerKey === 'c' && !hasModifier) {
      e.preventDefault();
      this.player.toggleCaptions();
      return;
    }

    if (lowerKey === 'arrowup' && !hasModifier) {
      e.preventDefault();
      this.player.changeVolume(0.05);
      return;
    }
    if (lowerKey === 'arrowdown' && !hasModifier) {
      e.preventDefault();
      this.player.changeVolume(-0.05);
    }
  }

  executeKeybindingAction(action) {
    switch (action) {
      case 'set_in_point':
        this.player.clipManager?.setInPoint();
        break;
      case 'set_out_point':
        this.player.clipManager?.setOutPoint();
        break;
      case 'create_clip':
        this.player.clipManager?.createClipFromRange();
        break;
      case 'play_pause':
        this.player.togglePlayPause();
        break;
      case 'seek_back':
        this.player.seekRelative(-10);
        break;
      case 'seek_forward':
        this.player.seekRelative(10);
        break;
      case 'prev_frame':
        this.previousFrame();
        break;
      case 'next_frame':
        this.nextFrame();
        break;
      default:
        break;
    }
  }
  
  previousFrame() {
    if (!this.player.video.paused) return;
    
    // Estimate frame duration (assuming 30fps if unknown)
    const fps = 30;
    const frameDuration = 1 / fps;
    
    this.player.seekMedia(Math.max(0, this.player.clockTime() - frameDuration));
  }
  
  nextFrame() {
    if (!this.player.video.paused) return;
    
    const fps = 30;
    const frameDuration = 1 / fps;
    
    const duration = this.player.playbackDuration();
    const limit = Number.isFinite(duration) && duration > 0 ? duration : this.player.video.duration;
    const next = this.player.clockTime() + frameDuration;
    this.player.seekMedia(Number.isFinite(limit) ? Math.min(limit, next) : next);
  }
}

// Seek without offering a time past the displayed playback duration.
function seekDisplayed(video, seconds) {
  if (!video || !Number.isFinite(seconds)) return;
  const player = video.closest('[data-video-player]')?._rewindPlayer;
  if (!player) {
    if (seconds >= 0) mediaPlayback(video).seekTo(seconds);
    return;
  }
  const duration = player.playbackDuration();
  if (Number.isFinite(duration) && duration > 0) {
    player.seekToTime(seconds);
    return;
  }
  mediaPlayback(video).seekTo(Math.max(0, seconds));
}

// Global function for DataStar clip row buttons to call
window.seekToTime = function(seconds) {
  seekDisplayed(document.getElementById('videoPlayer'), seconds);
};

// The analysis lanes sit beside the player. The playhead follows currentTime
// and a click on a track seeks. Mark buttons keep their own seek target.
function analysisVideo() {
  return document.querySelector('[data-video-player] video');
}

function paintAnalysisPlayhead() {
  const video = analysisVideo();
  const timeline = document.querySelector('[data-analysis-timeline]');
  if (!video || !timeline) return;
  const stated = Number(timeline.dataset.duration);
  const total = Number.isFinite(stated) && stated > 0 ? stated : video.duration;
  if (!Number.isFinite(total) || total <= 0) return;
  const time = Number.isFinite(video.currentTime) ? video.currentTime : 0;
  const fraction = Math.min(1, Math.max(0, time / total));
  timeline.style.setProperty('--playhead', fraction.toFixed(6));
  const line = timeline.querySelector('[data-analysis-playhead]');
  line?.classList.toggle('is-near-end', fraction > 0.85);
  const label = timeline.querySelector('[data-analysis-playhead-time]');
  if (label) label.textContent = formatTime(time);
}

function seekAnalysisTrack(track, clientX) {
  const timeline = track.closest('[data-analysis-timeline]');
  const video = analysisVideo();
  const duration = Number(timeline?.dataset.duration);
  if (!timeline || !video || !Number.isFinite(duration) || duration <= 0) return;
  const rect = track.getBoundingClientRect();
  if (rect.width <= 0) return;
  const fraction = Math.min(1, Math.max(0, (clientX - rect.left) / rect.width));
  let target = fraction * duration;
  const player = video.closest('[data-video-player]')?._rewindPlayer;
  if (player?.container?.dataset?.ingestOpen === 'true') {
    const limit = player.playbackDuration();
    if (Number.isFinite(limit) && limit > 0) target = Math.min(target, limit);
  }
  timeline.style.setProperty('--playhead', fraction.toFixed(6));
  const line = timeline.querySelector('[data-analysis-playhead]');
  line?.classList.toggle('is-near-end', fraction > 0.85);
  const label = timeline.querySelector('[data-analysis-playhead-time]');
  if (label) label.textContent = formatTime(target);
  mediaPlayback(video).seekTo(target);
}

function initAnalysisPlayhead() {
  pageListen(document, 'timeupdate', paintAnalysisPlayhead, true);
  pageListen(document, 'seeked', paintAnalysisPlayhead, true);
  pageListen(document, 'loadedmetadata', paintAnalysisPlayhead, true);
  pageListen(document, 'play', paintAnalysisPlayhead, true);
  pageListen(document, 'pause', paintAnalysisPlayhead, true);
  pageListen(document, 'pointerdown', event => {
    if (event.button !== 0) return;
    if (event.target.closest('[data-context-seek]')) return;
    const track = event.target.closest('[data-analysis-track]');
    if (!track) return;
    seekAnalysisTrack(track, event.clientX);
    const move = (ev) => seekAnalysisTrack(track, ev.clientX);
    const up = () => {
      document.removeEventListener('pointermove', move);
      document.removeEventListener('pointerup', up);
      document.removeEventListener('pointercancel', up);
    };
    document.addEventListener('pointermove', move);
    document.addEventListener('pointerup', up);
    document.addEventListener('pointercancel', up);
  });
  // A mutation observer on the analysis tree re-enters while thousands of
  // lane marks are inserted and will hang the tab. Polling is enough.
  pageInterval(paintAnalysisPlayhead, 500);
  paintAnalysisPlayhead();
}

// Initialize both direct MPA loads and scripts mounted by DataStar navigation.
function initVideoPlayers() {
  pageListen(document, 'click', event => {
    const button = event.target.closest('[data-context-seek]');
    if (!button) return;
    const video = analysisVideo();
    if (video) seekDisplayed(video, Number(button.dataset.contextSeek));
  });
  initAnalysisPlayhead();

  const playerContainers = document.querySelectorAll('[data-video-player]');
  playerContainers.forEach(container => {
    if (container.dataset.playerInitialized) return;
    container.dataset.playerInitialized = 'true';
    const player = new VideoPlayer(container);
    onPageCleanup(() => {
      const keep = document.visibilityState === 'hidden' && (player.video && !player.video.paused);
      player.saveCurrentPosition();
      if (!keep) {
        player.video?.pause();
        player.releaseMediaSession();
      }
      player._wakeLock?.release?.().catch(() => {});
      player._wakeLock = null;
      player.stopPlayableWatch();
      clearInterval(player.positionSaveInterval);
    });
  });
  document.querySelectorAll('[data-context-window-list][data-video-id]').forEach(list => {
    if (!document.querySelector(`[data-video-player][data-video-id="${CSS.escape(list.dataset.videoId)}"]`)) {
      void new ContextWindowManager(list.dataset.videoId).load();
    }
  });
}
if (document.readyState === 'loading') pageListen(document, 'DOMContentLoaded', initVideoPlayers);
else initVideoPlayers();

let speakerIdentityTicket = 0;

function setSpeakerIdentitySignal(selector, value) {
  const el = document.querySelector(selector);
  if (!el) return;
  el.value = String(value);
  el.dispatchEvent(new Event('input', { bubbles: true }));
}

// rewindOpenSpeakerIdentity opens the person-association dialog for one diarization label.
function rewindOpenSpeakerIdentity(key) {
  const dialog = document.getElementById('speaker-identity-dialog');
  const load = document.getElementById('speaker-identity-load');
  const speaker = String(key || '').trim();
  if (!dialog || !load || !speaker) return;
  speakerIdentityTicket += 1;
  const body = document.getElementById('speaker-identity-dialog-body');
  if (body) body.replaceChildren();
  setSpeakerIdentitySignal('[data-speaker-identity-key]', speaker);
  setSpeakerIdentitySignal('[data-speaker-identity-ticket]', speakerIdentityTicket);
  if (typeof dialog.showModal === 'function' && !dialog.open) dialog.showModal();
  load.click();
}

window.rewindOpenSpeakerIdentity = rewindOpenSpeakerIdentity;
