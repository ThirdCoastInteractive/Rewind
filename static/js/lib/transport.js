import { mediaPlayback } from './media-playback.js';
import { isFiniteNumber, formatTimecode } from './utils.js';
import { syncPlayButton } from './playback-controls.js';

/**
 * TransportMixin - video transport controls (play, pause, seek, frame-step, loop).
 * Mixed into CutPageEditor via Object.assign(editor, TransportMixin).
 */
export const TransportMixin = {
  seekMedia(time) {
    mediaPlayback(this.video).seekTo(time);
  },

  seekRelative(seconds) {
    if (!this.video) return;
    if (!isFiniteNumber(this.duration)) return;
    const nextTime = Math.max(0, Math.min(this.duration, this.video.currentTime + seconds));
    this.seekMedia(nextTime);
    this.workHeadTime = nextTime;
    this.renderPlayheads();
    this.updateTransportTime();
  },

  transportGoToStart() {
    if (!this.video) return;
    this.seekMedia(0);
    this.workHeadTime = 0;
    this.renderPlayheads();
    this.updateTransportTime();
  },

  transportGoToEnd() {
    if (!this.video || !isFiniteNumber(this.duration)) return;
    this.seekMedia(this.duration);
    this.workHeadTime = this.duration;
    this.renderPlayheads();
    this.updateTransportTime();
  },

  transportPrevFrame() {
    if (!this.video) return;
    const fps = isFiniteNumber(this.videoFps) && this.videoFps > 0 ? this.videoFps : 30;
    const frameTime = 1 / fps;
    const newTime = Math.max(0, this.video.currentTime - frameTime);
    this.seekMedia(newTime);
    this.workHeadTime = newTime;
    this.renderPlayheads();
    this.updateTransportTime();
  },

  transportNextFrame() {
    if (!this.video) return;
    const fps = isFiniteNumber(this.videoFps) && this.videoFps > 0 ? this.videoFps : 30;
    const frameTime = 1 / fps;
    const maxTime = isFiniteNumber(this.duration) ? this.duration : this.video.duration || Infinity;
    const newTime = Math.min(maxTime, this.video.currentTime + frameTime);
    this.seekMedia(newTime);
    this.workHeadTime = newTime;
    this.renderPlayheads();
    this.updateTransportTime();
  },

  transportStop() {
    if (!this.video) return;
    mediaPlayback(this.video).pause();
    this.seekMedia(0);
    this.workHeadTime = 0;
    this.renderPlayheads();
    this.updateTransportTime();
    this.updateTransportPlayButton();
  },

  transportPlay() {
    if (!this.video) return;
    this.filterPreview?.audioGraph?.resume();
    mediaPlayback(this.video).play().catch(() => {});
    this.updateTransportPlayButton();
  },

  transportTogglePlay() {
    if (!this.video) return;
    if (this.video.paused) {
      this.transportPlay();
    } else {
      mediaPlayback(this.video).pause();
    }
    this.updateTransportPlayButton();
  },

  transportToggleLoop() {
    this.transportLoopEnabled = !this.transportLoopEnabled;
    this.updateTransportLoopButton();
  },

  updateTransportPlayButton() {
    syncPlayButton(this.btnTransportPlay, this.video?.paused ?? true);
  },

  updateTransportLoopButton() {
    if (!this.btnTransportLoop) return;
    this.btnTransportLoop.setAttribute('aria-pressed', String(this.transportLoopEnabled));
    if (this.transportLoopEnabled) {
      this.btnTransportLoop.classList.add('text-primary', 'border-primary');
    } else {
      this.btnTransportLoop.classList.remove('text-primary', 'border-primary');
    }
  },

  updateTransportTime() {
    if (!this.transportTimeEl) return;
    const current = this.video?.currentTime || 0;
    const total = isFiniteNumber(this.duration) ? this.duration : (this.video?.duration || 0);
    this.transportTimeEl.textContent = `${formatTimecode(current)} / ${formatTimecode(total)}`;
  },

  toggleFilmstrip() {
    this.showFilmstrip = !this.showFilmstrip;
    this.btnToggleFilmstrip?.setAttribute('aria-pressed', String(this.showFilmstrip));
    localStorage.setItem('cut-editor-show-filmstrip', this.showFilmstrip ? 'true' : 'false');
    this.render();
  },

  // --- Selection playback ---

  renderLoopButton() {
    if (!this.btnLoop) return;
    this.btnLoop.setAttribute('aria-pressed', String(this.loopEnabled));
  },

  renderPlaySelectionButton() {
    if (!this.btnPlaySelection) return;
    if (!this.video) {
      this.btnPlaySelection.textContent = 'Play range';
      return;
    }
    this.btnPlaySelection.textContent = this.video.paused ? 'Play range' : 'Pause';
  },

  toggleLoop() {
    this.loopEnabled = !this.loopEnabled;
    this.renderLoopButton();
    if (this.loopEnabled) {
      this.stopAtOut = false;
    }
  },

  togglePlaySelection() {
    if (!this.video) return;

    if (!this.video.paused) {
      this.stopAtOut = false;
      mediaPlayback(this.video).pause();
      this.renderPlaySelectionButton();
      return;
    }

    void this.playSelection();
    this.renderPlaySelectionButton();
  },

  async playSelection() {
    if (!this.video) return;
    const sel = this.getSelectionRange();
    if (!sel) return;

    this.seekMedia(sel.start);
    try {
      await mediaPlayback(this.video).play();
    } catch (_) {
      // Autoplay restrictions.
    }

    this.stopAtOut = !this.loopEnabled;
    this.renderPlaySelectionButton();
  },

  handleSelectionPlaybackTick() {
    if (!this.video) return;
    if (!isFiniteNumber(this.video.currentTime)) return;
    if (this.video.seeking) return;

    const sel = this.getSelectionRange();
    if (!sel) return;

    const epsilon = 0.02;
    const t = this.video.currentTime;

    if (this.loopEnabled) {
      if (t >= sel.end - epsilon) {
        this.seekMedia(Math.min(sel.start + epsilon, sel.end));
        if (this.video.paused) {
          void mediaPlayback(this.video).play().catch(() => {});
        }
      }
      return;
    }

    if (this.stopAtOut && t >= sel.end - epsilon) {
      this.stopAtOut = false;
      mediaPlayback(this.video).pause();
      this.seekMedia(sel.end);
      this.renderPlaySelectionButton();
    }
  },
};
