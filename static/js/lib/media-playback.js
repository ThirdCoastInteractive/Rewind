// Each media element has one transport, shared by the page controls and the
// Stitch compositor. An absolute seek supersedes any earlier target, including
// one requested before the browser knew the duration.
const transports = new WeakMap();

export function mediaPlayback(media) {
  if (!transports.has(media)) transports.set(media, new MediaPlayback(media));
  return transports.get(media);
}

class MediaPlayback {
  constructor(media) {
    this.media = media;
    this.pending = null;
  }

  get currentTime() { return this.media.currentTime; }
  get duration() { return this.media.duration; }
  get paused() { return this.media.paused; }
  get volume() { return this.media.volume; }
  get muted() { return this.media.muted; }
  get playbackRate() { return this.media.playbackRate; }
  get captionsEnabled() { return Array.from(this.media.textTracks).some(track => track.mode === 'showing'); }
  setVolume(value) { this.media.volume = value; }
  setMuted(value) { this.media.muted = value; }
  setPlaybackRate(value) { this.media.playbackRate = value; }
  setCaptionsEnabled(enabled) {
    const tracks = Array.from(this.media.textTracks);
    tracks.forEach((track, i) => { track.mode = enabled && i === 0 ? 'showing' : 'disabled'; });
    this.media.dispatchEvent(new Event('captionschange'));
  }

  on(name, handler) {
    if (!this.events) this.events = new AbortController();
    this.media.addEventListener(name === 'load' ? 'durationchange' : name, handler, { signal: this.events.signal });
    return this;
  }

  seekTo(time) {
    this.seek(time).catch(error => {
      if (error.name !== 'AbortError') console.warn('Playback seek failed', error);
    });
  }

  destroy() {
    this.events?.abort();
    this.events = null;
    this.cancelSeek();
    this.pause();
  }

  play() { return this.media.play(); }
  pause() { this.media.pause(); }

  cancelSeek() {
    this.pending?.abort();
  }

  seek(time, tolerance = 0.0005) {
    if (!Number.isFinite(time)) return Promise.reject(new RangeError('Invalid playback time'));
    const media = this.media;
    const target = Math.max(0, Number.isFinite(media.duration) && media.readyState >= 1 ? Math.min(time, media.duration) : time);
    if (this.pending?.target === target) return this.pending.promise;
    this.cancelSeek();
    const atTarget = () => Math.abs(media.currentTime - target) <= tolerance;
    if (media.readyState >= 1 && !media.seeking && atTarget()) return Promise.resolve(media);
    let resolve, reject;
    const promise = new Promise((ok, fail) => { resolve = ok; reject = fail; });
    const finish = (error) => {
      clearTimeout(timer);
      media.removeEventListener('loadedmetadata', apply);
      media.removeEventListener('seeked', landed);
      media.removeEventListener('error', failed);
      this.pending = null;
      if (error) reject(error);
      else resolve(media);
    };
    let retries = 0;
    let seekTarget = target;
    const landed = () => {
      if (media.seeking || media.readyState < 1) return;
      // WebKit can fire seeked at the old keyframe immediately after a
      // source change. Reissue the latest target on the loaded source.
      const allowance = Math.max(tolerance, media.paused ? .025 : .15);
      if (Math.abs(media.currentTime - target) <= allowance) finish();
      else if (retries++ < 3) {
        // Some paused decoders consistently land a frame beyond the requested
        // timestamp. Correct a small landing error on the next attempt.
        const drift = media.currentTime - target;
        seekTarget = media.paused && Math.abs(drift) < .12 ? Math.max(0, seekTarget - drift) : target;
        apply();
      }
      else finish(new Error('Source video could not reach the requested position'));
    };
    const failed = () => finish(new Error(media.error?.message || 'Unable to seek source video'));
    const apply = () => {
      media.removeEventListener('loadedmetadata', apply);
      try {
        if (!atTarget()) media.currentTime = seekTarget;
        else if (!media.seeking) finish();
      } catch (error) { finish(error); }
    };
    const timer = setTimeout(() => finish(new Error('Timed out seeking source video')), 30000);
    this.pending = { target, promise, abort: () => finish(new DOMException('Seek superseded', 'AbortError')) };
    media.addEventListener('error', failed);
    media.addEventListener('seeked', landed);
    if (media.readyState >= 1) apply();
    else media.addEventListener('loadedmetadata', apply);
    return promise;
  }
}
