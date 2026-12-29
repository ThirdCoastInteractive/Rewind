import { mediaPlayback } from './media-playback.js';
import { TimedPicturePreview } from './stitch-effect-preview.js';
import { CensorPreview } from './stitch-censor-preview.js';
import { prepareOverlay, attachRenderedFrame } from './stitch-overlay-preview.js';
export { censorRegionPosition } from './stitch-censor-preview.js';
import { applyPreviewFilter } from './filter-preview-engine.js';
import { keyboardSeekTarget, syncPlayButton } from './playback-controls.js';

const mediaCatchup = new WeakMap();

// settleMediaTime keeps one element near a project time. Small drift is left
// alone: changing playbackRate resamples the audio and clicks. A drift past
// three quarters of a second seeks once, then waits for that seek.
export function settleMediaTime(media, expected, _nominalRate = 1, now = performance.now()) {
  if (!media || media.seeking || media.readyState < 1 || !Number.isFinite(expected)) return;
  const actual = Number(media.currentTime);
  if (!Number.isFinite(actual)) return;
  if (Math.abs(actual - expected) <= 0.75) return;
  const pending = mediaCatchup.get(media);
  // The project clock keeps moving while the seek lands. Treat that seek as
  // still in flight until it is half a second old, so a slow seek is not issued again.
  if (pending && Math.abs(pending.target - expected) < 0.5 && now - pending.at < 500) return;
  mediaCatchup.set(media, { target: expected, at: now });
  try { media.currentTime = expected; } catch (_) { /* The element may not be seekable yet. */ }
}

// StitchLivePlayback synchronizes the source videos, picture looks, captions,
// and bleeps against the server-rendered timeline. While playback is running,
// the audible source sets project time for captions, cuts and bleeps.
// The idle layer preloads only the next clip, and only near the cut.
export class StitchLivePlayback {
  constructor(container) {
    this.container = container;
    this.root = container.querySelector('[data-live-preview]');
    this.callbacks = new Map();
    this.playing = false;
    this.buffering = false;
    this.starting = false;
    this.time = 0;
    this.volume = 1;
    this.muted = false;
    this.captionsEnabled = true;
    this.index = -1;
    this.frame = 0;
    this.context = null;
    this.masterGain = null;
    this.oscillator = null;
    this.activeBleep = '';
    this.clipSource = null;
    this.clipBuffer = null;
    this.clipBufferPromise = null;
    this.clipBufferID = '';
    this.clipLoadGeneration = 0;
    this.censorConfig = '';
    this.activeClip = '';
    this.sourceVersions = new WeakMap();
    this.playToken = 0;
    this.destroyed = false;
    this.lastTickMs = 0;
    this.duration = Number(this.root?.dataset.durationUs || 0) / 1e6;
    this.playbackRate = 1;
    this.activeState = null;
    this.stage = 'primary';
    this.warmedIndex = -1;
    this.warmToken = 0;
    this.visibleParts = new Map();
    this.splitTracks = new Map();
    this.onVisibility = () => { if (document.hidden) this.pause(); };
    document.addEventListener('visibilitychange', this.onVisibility);
    this.loadedRevision = this.root?.dataset.timelineRevision || '';
    this.refreshQueued = false;
    if (typeof MutationObserver !== 'undefined' && this.root) {
      this.observer = new MutationObserver(() => {
        const revision = this.root?.dataset.timelineRevision || '';
        if (this.refreshQueued || this.destroyed || revision === this.loadedRevision) return;
        this.refreshQueued = true;
        queueMicrotask(() => {
          this.refreshQueued = false;
          if (!this.destroyed) this.load();
        });
      });
      this.observer.observe(this.root, { attributes: true, attributeFilter: ['data-timeline-revision'] });
    }
    this.load();
  }

  on(name, callback) {
    const list = this.callbacks.get(name) || [];
    list.push(callback);
    this.callbacks.set(name, list);
    return this;
  }

  emit(name, ...args) {
    (this.callbacks.get(name) || []).forEach((callback) => callback(...args));
  }

  get paused() { return !this.playing && !this.starting; }
  get currentTime() { return this.time; }
  get active() { return this.activeVideos()[0] || null; }

  setVolume(value) {
    const numeric = Number(value);
    const volume = Number.isFinite(numeric) ? Math.max(0, Math.min(1, numeric)) : this.volume;
    if (volume === this.volume) return this;
    this.volume = volume;
    this.syncAudio(this.time);
    this.syncMasterGain();
    this.emit('volumechange', { volume: this.volume, muted: this.muted });
    return this;
  }

  setMuted(value) {
    const muted = Boolean(value);
    if (muted === this.muted) return this;
    this.muted = muted;
    this.syncAudio(this.time);
    this.syncMasterGain();
    this.emit('volumechange', { volume: this.volume, muted: this.muted });
    return this;
  }

  setCaptionsEnabled(value) {
    const enabled = Boolean(value);
    if (enabled === this.captionsEnabled) return this;
    this.captionsEnabled = enabled;
    this.paint(this.time);
    this.emit('captionschange', this.captionsEnabled);
    return this;
  }

  segments() {
    return [...(this.root?.querySelectorAll('[data-live-segment]') || [])].map((el) => ({
      el,
      start: Number(el.dataset.startUs || 0) / 1e6,
      end: Number(el.dataset.endUs || 0) / 1e6,
      sourceIn: Number(el.dataset.sourceInUs || 0) / 1e6,
      rate: Number(el.dataset.sourceRate) || 1,
      gain: 10 ** (Number(el.dataset.gainDb || 0) / 20),
      sourceUrl: el.dataset.sourceUrl || '',
      split: el.dataset.audioSplit === 'true',
      soundIn: Number(el.dataset.audioInUs || 0) / 1e6,
      soundStart: Number(el.dataset.audioStartUs || 0) / 1e6,
      soundEnd: Number(el.dataset.audioEndUs || 0) / 1e6,
      filter: el.dataset.previewFilter || '',
      inheritPictureLook: el.dataset.inheritPictureLook === 'true',
      transitionKind: el.dataset.transitionKind || '',
      transitionDuration: Number(el.dataset.transitionDurationUs || 0) / 1e6,
      states: [...el.querySelectorAll('[data-live-state]')],
    }));
  }

  refreshElements() {
    const config = `${this.root?.dataset.censorMode || ''}:${this.root?.dataset.censorClipId || ''}`;
    if (this.censorConfig && config !== this.censorConfig) {
      this.clipLoadGeneration++;
      this.clipBuffer = null;
      this.clipBufferPromise = null;
      this.clipBufferID = '';
      this.activeClip = '';
      this.cancelTone();
      this.pause();
    }
    this.censorConfig = config;
    this.videoElements = [...(this.root?.querySelectorAll('[data-live-video]') || [])];
    this.layers = new Map([...(this.root?.querySelectorAll('[data-live-layer]') || [])].map((layer) => [layer.dataset.liveLayer, layer]));
    this.videoSourceTimes = new WeakMap();
    this.overlayElements = [...(this.root?.querySelectorAll('[data-live-overlay]') || [])]
      .map((el) => {
        prepareOverlay(el, this.container?.dataset?.projectId);
        const clock = el.querySelector?.('[data-clock-spans]');
        const spans = clock ? (JSON.parse(clock.dataset.clockSpans) || []) : [];
        return { el, start: Number(el.dataset.startUs || 0), end: Number(el.dataset.endUs || 0), clock, spans };
      });
    this.censorPreview?.destroy();
    this.censorPreview = new CensorPreview(this.root, this.overlayElements);
    this.refreshTimings();
  }

  refreshTimings() {
    this.captionCues = [...(this.root?.querySelectorAll('[data-live-caption]') || [])]
      .map((el) => ({ el, start: Number(el.dataset.startUs || 0), end: Number(el.dataset.endUs || 0), words: [...el.querySelectorAll('[data-live-word]')].map((word) => ({ el: word, start: Number(word.dataset.startUs || 0), end: Number(word.dataset.endUs || 0) })), active: false }))
      .sort((a, b) => a.start - b.start);
    const rawBleeps = [...(this.root?.querySelectorAll('[data-live-bleep]') || [])]
      .map((el) => ({ el, start: Number(el.dataset.startUs || 0), end: Number(el.dataset.endUs || 0) }))
      .sort((a, b) => a.start - b.start);
    this.bleepIntervals = [];
    for (const interval of rawBleeps) {
      const previous = this.bleepIntervals[this.bleepIntervals.length - 1];
      if (previous && interval.start <= previous.end) {
        previous.end = Math.max(previous.end, interval.end);
        previous.el.dataset.endUs = String(previous.end);
      } else {
        this.bleepIntervals.push({ ...interval, el: { dataset: { startUs: String(interval.start), endUs: String(interval.end) } } });
      }
    }
    this.captionCursor = 0;
    this.activeCaptions = [];
    this.bleepCursor = 0;
    this.lastBleedTime = -1;
    this.lastPaintTime = -1;
  }

  updateMeasuredTimings(result) {
    const holder = this.root.querySelector('[data-live-bleeps]');
    const track = this.container.querySelector('.stitch-review-timeline-track');
    const intervals = result.intervals || [];
    const markers = document.createDocumentFragment();
    holder.replaceChildren(...intervals.map(interval => {
      const node = document.createElement('span');
      node.dataset.liveBleep = '';
      node.dataset.startUs = interval.start_us;
      node.dataset.endUs = interval.end_us;
      const mark = document.createElement('span');
      mark.className = 'stitch-live-bleep';
      const duration = this.duration * 1e6;
      mark.style.left = (100 * interval.start_us / duration) + '%';
      mark.style.width = 'max(1px,' + (100 * (interval.end_us - interval.start_us) / duration) + '%)';
      markers.append(mark);
      return node;
    }));
    track?.querySelectorAll('.stitch-live-bleep').forEach(mark => mark.remove());
    track?.insertBefore(markers, track.querySelector('[data-transport-playhead]'));
    const captions = new Map((result.captions || []).map(c => [c.id, c]));
    this.root.querySelectorAll('[data-live-caption]').forEach(el => {
      const cue = captions.get(el.dataset.captionId);
      if (!cue) return;
      el.hidden = true;
      el.dataset.startUs = cue.start_us;
      el.dataset.endUs = cue.end_us;
      if (cue.style?.word_highlight && cue.words?.length) {
        el.replaceChildren(...cue.words.map(w => {
          const span = document.createElement('span');
          span.dataset.liveWord = '';
          span.dataset.startUs = w.start_us;
          span.dataset.endUs = w.end_us;
          span.textContent = w.text;
          return span;
        }));
      } else {
        el.textContent = cue.text;
      }
    });
    const note = this.root.querySelector('[data-word-timing-note]');
    if (note) note.textContent = result.note || '';
    this.cancelTone();
    this.refreshTimings();
    this.paint(this.currentTime);
  }

  load() {
    this.effectPreview?.clear();
    const effects = [...(this.root?.querySelectorAll('[data-live-effect]') || [])];
    this.effectPreview = effects.length ? new TimedPicturePreview(this, effects) : null;
    this.duration = Number(this.root?.dataset.durationUs || 0) / 1e6;
    this.loadedRevision = this.root?.dataset.timelineRevision || '';
    this.refreshElements();
    this.clearSplitTracks();
    this.parts = this.segments();
    this.shownParts = this.parts.filter(part => !part.el.hidden);
    this.transitions = [];
    this.parts.forEach((part, index) => {
      if (index && part.transitionKind && part.transitionDuration > 0) {
        this.transitions.push({ index, incoming: part, outgoing: this.parts[index - 1] });
      }
    });
    this.splitParts = this.parts.filter(part => part.split && part.sourceUrl);
    // A DataStar morph can change state attributes in place while preserving
    // the same DOM node, so force the current pane variant to be reapplied.
    this.activeState = null;
    this.index = -1;
    this.seekTo(Math.min(this.time, this.duration));
    this.applyPlaybackRate();
    this.emit('load', this.duration);
  }

  setPlaybackRate(value) {
    const numeric = Number(value);
    const allowed = [1, 1.25, 1.5, 2, 3];
    const rate = allowed.includes(numeric) ? numeric : 1;
    if (rate === this.playbackRate) return this;
    this.playbackRate = rate;
    this.applyPlaybackRate();
    this.emit('ratechange', rate);
    return this;
  }

  applyPlaybackRate() {
    const rate = this.playbackRate || 1;
    (this.videoElements || []).forEach((video) => {
      const actualRate = rate * (this.visibleParts.get(video.closest('[data-live-layer]')?.dataset.liveLayer)?.rate || 1);
      if (video.playbackRate !== actualRate) video.playbackRate = actualRate;
    });
    if (this.clipSource?.playbackRate) this.clipSource.playbackRate.value = rate;
  }

  find(time) {
    if (!this.parts?.length) return -1;
    let index = this.parts.findIndex((part) => time >= part.start && time < part.end);
    if (index < 0 && time >= this.duration) index = this.parts.length - 1;
    return index;
  }

  activeVideos() {
    return (this.videoElements || []).filter((video) => !video.closest('[data-live-pane]')?.hidden && !video.closest('[data-live-layer]')?.hidden);
  }

  clearSplitTracks() {
    for (const audio of this.splitTracks.values()) {
      mediaPlayback(audio).destroy();
      audio.removeAttribute('src');
      audio.load();
    }
    this.splitTracks.clear();
  }

  syncSplitTracks(time, bleeping) {
    for (const part of this.splitParts || []) {
      let audio = this.splitTracks.get(part);
      if (time < part.soundStart - 2 || time >= part.soundEnd) {
        if (audio && !audio.paused) mediaPlayback(audio).pause();
        continue;
      }
      if (!audio) {
        audio = new Audio();
        audio.preload = 'auto';
        audio.src = part.sourceUrl;
        this.splitTracks.set(part, audio);
      }
      const transport = mediaPlayback(audio);
      const target = part.soundIn + Math.max(0, time - part.soundStart);
      audio.playbackRate = this.playbackRate;
      audio.volume = Math.min(1, this.volume * (part.gain ?? 1));
      audio.muted = this.muted || bleeping;
      if (!transport.pending && Math.abs(audio.currentTime - target) > .08) {
        transport.seek(target).catch(error => { if (error.name !== 'AbortError') this.reportError(error); });
      }
      if (time < part.soundStart || (!this.playing && !this.starting)) {
        if (!audio.paused) transport.pause();
      } else if (audio.paused && !audio.ended) {
        transport.play().catch(error => { if (error.name !== 'AbortError') this.reportError(error); });
      }
    }
  }

  syncAudio(time, bleeping = Boolean(this.isBleeping(time))) {
    const transition = this.transitionAt(time);
    const audioByLayer = new Map();
    if (transition) {
      const progress = Math.max(0, Math.min(1, (time - transition.incoming.start) / transition.incoming.transitionDuration));
      // FFmpeg's acrossfade default curve is triangular (linear gains).
      // The visible stage is the outgoing side. The other layer is incoming.
      const { front, back } = this.layerPair();
      audioByLayer.set(front, 1 - progress);
      audioByLayer.set(back, progress);
    } else {
      const activeLayer = this.activeVideos()[0]?.closest('[data-live-layer]')?.dataset.liveLayer;
      audioByLayer.set(activeLayer || 'primary', 1);
    }
    const audibleByLayer = new Map();
    this.activeVideos().forEach((video) => {
      const layer = video.closest('[data-live-layer]')?.dataset.liveLayer || 'primary';
      if (!audibleByLayer.has(layer)) audibleByLayer.set(layer, video);
    });
    (this.videoElements || []).forEach((video) => {
      const layer = video.closest('[data-live-layer]')?.dataset.liveLayer || 'primary';
      const audible = audibleByLayer.get(layer) === video && audioByLayer.has(layer);
      const muted = !audible || this.visibleParts.get(layer)?.split || this.muted || bleeping;
      if (video.muted !== muted) video.muted = muted;
      const volume = Math.min(1, this.volume * (audioByLayer.get(layer) || 0) * (this.visibleParts.get(layer)?.gain ?? 1));
      if (typeof video.volume === 'number' && video.volume !== volume) video.volume = volume;
    });
    this.syncSplitTracks(time, bleeping);
  }

  updateVariant(time) {
    const part = this.parts?.[this.index];
    if (!part) return;
    const layouts = part.states;
    if (!layouts.length) {
      this.applyState(part, null, time, this.stage || 'primary');
      this.activeState = null;
      return;
    }
    const us = time * 1e6;
    let active = layouts.find((layout) => us >= Number(layout.dataset.startUs || 0) && us < Number(layout.dataset.endUs || 0));
    if (!active && us >= Number(layouts[layouts.length - 1].dataset.endUs || 0)) active = layouts[layouts.length - 1];
    const changed = layouts.some((layout) => layout.hidden !== (layout !== active));
    if (changed) layouts.forEach((layout) => { layout.hidden = layout !== active; });
    if (changed || active !== this.activeState) this.applyState(part, active, time, this.stage || 'primary');
    this.activeState = active;
  }

  applyState(part, state, time, layerName = 'primary', mode = 'follow') {
    const layer = this.layers?.get(layerName);
    const slots = [...(layer?.querySelectorAll('[data-pane-slot]') || this.root?.querySelectorAll('[data-pane-slot]') || [])];
    const panes = [...(state?.querySelectorAll('[data-live-pane-state]') || [])];
    const source = part.sourceUrl;
    const sourceTime = mode === 'warm' ? part.sourceIn : part.sourceIn + Math.max(0, time - part.start) * part.rate;
    this.visibleParts.set(layerName, part);
    slots.forEach((slot, index) => {
      let loadedNewSource = false;
      const video = slot.querySelector('video');
      const pane = panes[index];
      slot.hidden = !pane || !source;
      if (!video) return;
      this.videoSourceTimes.set(video, sourceTime);
      if (!pane || !source) {
        this.dropSource(video);
        return;
      }
      if (mode === 'warm') {
        video.muted = true;
        if (typeof video.volume === 'number') video.volume = 0;
        mediaPlayback(video).pause();
      }
      if (video.getAttribute('src') !== source) {
        loadedNewSource = true;
        mediaPlayback(video).pause();
        this.sourceVersions.set(video, (this.sourceVersions.get(video) || 0) + 1);
        mediaPlayback(video).cancelSeek();
        video.preload = 'auto';
        video.setAttribute('preload', 'auto');
        video.setAttribute('src', source);
        video.load();
      } else if (video.getAttribute('preload') !== 'auto') {
        video.preload = 'auto';
        video.setAttribute('preload', 'auto');
      }
      const rate = this.playbackRate * part.rate;
      if (video.playbackRate !== rate) video.playbackRate = rate;
      slot.style.cssText = pane.dataset.paneStyle || '';
      video.style.cssText = pane.dataset.videoStyle || '';
      if (mode === 'warm') {
        this.parkWarm(video, part.sourceIn);
        return;
      }
      if (this.playing && loadedNewSource) this.playVideo(video, sourceTime);
      else if (this.playing) {
        if (video !== this.clockVideo()) settleMediaTime(video, sourceTime, this.playbackRate);
      }
      else this.ensureMediaReady(video, sourceTime).catch((error) => {
        if (error?.name !== 'AbortError') this.reportError(error);
      });
    });
    this.applyLook(part, layerName);
  }

  dropSource(video) {
    if (!video) return;
    mediaPlayback(video).pause();
    if (!video.getAttribute('src')) return;
    this.sourceVersions.set(video, (this.sourceVersions.get(video) || 0) + 1);
    mediaPlayback(video).cancelSeek();
    video.preload = 'none';
    video.setAttribute('preload', 'none');
    video.removeAttribute('src');
    video.load();
  }

  applyLook(part, layerName) {
    const filter = part.inheritPictureLook && this.projectLookFilter != null
      ? this.projectLookFilter : part.filter;
    const layer = this.layers?.get(layerName) || this.root;
    layer?.querySelectorAll('[data-live-video]').forEach((video) => applyPreviewFilter(video, filter));
    applyPreviewFilter(part.el.querySelector?.('[data-live-title-card]'), filter);
  }

  setProjectLookFilter(filter) {
    if (filter === this.projectLookFilter) return;
    this.projectLookFilter = filter;
    this.visibleParts.forEach((part, layerName) => this.applyLook(part, layerName));
  }

  transitionAt(time) {
    return this.transitions?.find(({ incoming }) =>
      time >= incoming.start && time < incoming.start + incoming.transitionDuration) || null;
  }

  layerPair() {
    const front = this.stage === 'secondary' ? 'secondary' : 'primary';
    return { front, back: front === 'primary' ? 'secondary' : 'primary' };
  }

  layoutAt(part, time) {
    const states = part?.states || [];
    const us = time * 1e6;
    return states.find((state) => us >= Number(state.dataset.startUs || 0) && us < Number(state.dataset.endUs || 0)) || null;
  }

  // The idle layer stays hidden, so a short muted play is what fills its buffer.
  // The play pauses and parks back on the in-point before that layer is shown.
  parkWarm(video, sourceIn) {
    const token = this.warmToken;
    const finish = () => {
      if (token !== this.warmToken || !video.closest('[data-live-layer]')?.hidden) return;
      mediaPlayback(video).pause();
      try {
        if (Math.abs((Number(video.currentTime) || 0) - sourceIn) > 0.05) video.currentTime = sourceIn;
      } catch (_) { /* The element may not be seekable yet. */ }
    };
    this.ensureMediaReady(video, sourceIn).then(() => {
      if (token !== this.warmToken || !video.closest('[data-live-layer]')?.hidden) return;
      if (video.readyState >= 3) {
        mediaPlayback(video).pause();
        return;
      }
      try {
        const pending = mediaPlayback(video).play();
        if (pending?.then) pending.then(finish, finish);
        else finish();
      } catch (_) { finish(); }
    }).catch(() => {});
  }

  layerReady(layerName, part, time) {
    const layer = this.layers?.get(layerName);
    if (!layer || !part?.sourceUrl) return false;
    const expected = part.sourceIn + Math.max(0, time - part.start) * part.rate;
    const videos = [...layer.querySelectorAll('[data-pane-slot]')]
      .filter((slot) => !slot.hidden)
      .map((slot) => slot.querySelector('video'))
      .filter(Boolean);
    if (!videos.length) return false;
    return videos.every((video) => {
      const actual = Number(video.currentTime);
      if (video.getAttribute('src') !== part.sourceUrl) return false;
      // If the next in-point is still decoding, let that seek finish on the
      // prepared layer. Starting over on the outgoing layer doubles the wait.
      const pending = mediaPlayback(video).pending;
      const prepared = this.parts[this.warmedIndex] === part && this.visibleParts.get(layerName) === part;
      if (prepared && pending && Math.abs(pending.target - expected) < .06) return true;
      return video.readyState >= (prepared ? 2 : 3) && !video.seeking && Number.isFinite(actual) && Math.abs(actual - expected) < 0.5;
    });
  }

  releaseLayer(layerName) {
    const layer = this.layers?.get(layerName);
    if (!layer) return;
    this.warmToken++;
    [...layer.querySelectorAll('[data-pane-slot]')].forEach((slot) => {
      const video = slot.querySelector('video');
      if (video) this.dropSource(video);
    });
    this.visibleParts.delete(layerName);
  }

  releaseWarm() {
    if (this.warmedIndex < 0) return;
    const { back } = this.layerPair();
    this.warmedIndex = -1;
    this.releaseLayer(back);
  }

  // Buffer the next clip on the hidden layer during the lead, then drop it
  // again. One stream the rest of the time, two only while the cut approaches.
  warmNext(time = this.time) {
    if (!this.playing || this.transitionAt(time)) return;
    const part = this.parts?.[this.index];
    const next = this.parts?.[this.index + 1];
    const lead = Math.max(3, (this.playbackRate || 1) * 2);
    const { back } = this.layerPair();
    if (!part || !next?.sourceUrl || !this.layers?.get(back) || time < part.end - lead) {
      this.releaseWarm();
      return;
    }
    if (this.warmedIndex === this.index + 1) return;
    const layout = this.layoutAt(next, next.start);
    if (!layout) {
      this.releaseWarm();
      return;
    }
    this.warmToken++;
    this.applyState(next, layout, next.start, back, 'warm');
    this.warmedIndex = this.index + 1;
  }

  showStage() {
    const { front, back } = this.layerPair();
    const frontLayer = this.layers?.get(front);
    const backLayer = this.layers?.get(back);
    if (frontLayer) {
      this.censorPreview.mask = null;
      frontLayer.style.clipPath = '';
      frontLayer.style.transform = '';
      frontLayer.hidden = false;
      frontLayer.style.opacity = '1';
      frontLayer.style.zIndex = '';
    }
    if (backLayer) {
      backLayer.style.clipPath = '';
      backLayer.style.transform = '';
      backLayer.hidden = true;
      backLayer.style.opacity = '0';
      backLayer.style.zIndex = '';
      backLayer.querySelectorAll('[data-live-video]').forEach((video) => mediaPlayback(video).pause());
    }
    this.syncAudio(this.time);
  }

  clearTransition() {
    const { back } = this.layerPair();
    this.showStage();
    this.visibleParts.delete(back);
  }

  promoteWarm(nextTime) {
    const index = this.find(nextTime);
    const part = this.parts?.[index];
    if (!part?.sourceUrl || index < 0 || index === this.index) return false;
    const incomingName = this.layerPair().back;
    if (!this.layerReady(incomingName, part, nextTime)) return false;
    this.warmToken++;
    this.warmedIndex = -1;
    this.stage = incomingName;
    this.time = nextTime;
    const outgoingName = this.layerPair().back;
    this.showStage();
    this.select(index);
    this.activeVideos().forEach((video) => {
      if (!video.paused || video.seeking || mediaPlayback(video).pending) return;
      try {
        const pending = mediaPlayback(video).play();
        pending?.catch?.((error) => {
          if (error?.name !== 'AbortError' && error?.name !== 'NotAllowedError') this.reportError(error);
        });
      } catch (error) {
        if (error?.name !== 'AbortError') this.reportError(error);
      }
    });
    // In a rapid montage of one recording, keep the demuxer open on the
    // paused layer for the next in-point. Other sources can release it now.
    const following = this.parts[index + 1];
    const reuse = following?.sourceUrl && following.sourceUrl === this.visibleParts.get(outgoingName)?.sourceUrl &&
      following.start - nextTime <= 4;
    if (!reuse) this.releaseLayer(outgoingName);
    this.paint(nextTime);
    this.emit('timeupdate', nextTime, this.duration);
    return true;
  }

  renderTransition(time, transition = this.transitionAt(time)) {
    const { front, back } = this.layerPair();
    const outgoingLayer = this.layers?.get(front);
    const incomingLayer = this.layers?.get(back);
    if (!outgoingLayer || !incomingLayer || !transition) return false;
    const outgoingState = this.layoutAt(transition.outgoing, time);
    const incomingState = this.layoutAt(transition.incoming, time);
    if (!transition.outgoing.sourceUrl || !transition.incoming.sourceUrl || !outgoingState || !incomingState) return false;
    this.showParts(transition.outgoing, transition.incoming);
    outgoingLayer.hidden = false;
    incomingLayer.hidden = false;
    const progress = Math.max(0, Math.min(1, (time - transition.incoming.start) / transition.incoming.transitionDuration));
    outgoingLayer.style.zIndex = '1';
    incomingLayer.style.zIndex = '2';
    incomingLayer.style.clipPath = '';
    incomingLayer.style.transform = '';
    const kind = transition.incoming.transitionKind;
    this.censorPreview.mask = null;
    if (transition.incoming.transitionKind === 'fade_black') {
      outgoingLayer.style.opacity = String(Math.max(0, 1 - progress * 2));
      incomingLayer.style.opacity = String(Math.max(0, Math.min(1, (progress - 0.5) * 2)));
    } else {
      // Keep the outgoing layer opaque; the incoming layer overlays it with
      // alpha progress, producing a linear dissolve instead of double-fading
      // both layers against the black canvas.
      outgoingLayer.style.opacity = '1';
      incomingLayer.style.opacity = String(progress);
      if (kind.startsWith('wipe') || kind === 'circleopen') {
        this.censorPreview.mask = { layer: incomingLayer, kind, progress };
        incomingLayer.style.opacity = '1';
        const edge = 100 * (1 - progress);
        incomingLayer.style.clipPath = kind === 'circleopen' ? `circle(${progress * 72}%)`
          : kind === 'wipeleft' ? `inset(0 0 0 ${edge}%)` : `inset(0 ${edge}% 0 0)`;
      } else if (kind.startsWith('smooth')) {
        incomingLayer.style.opacity = '1';
        const ease = progress * progress * (3 - 2 * progress);
        incomingLayer.style.transform = `translateX(${(kind === 'smoothleft' ? 1 : -1) * (1 - ease) * 100}%)`;
      } else if (kind === 'zoomin') {
        incomingLayer.style.transform = `scale(${1.3 - .3 * progress})`;
      }
    }
    this.applyState(transition.outgoing, outgoingState, time, front);
    this.applyState(transition.incoming, incomingState, time, back);
    return true;
  }

  ensureMediaReady(video, sourceTime, tolerance = 0.06) {
    return mediaPlayback(video).seek(sourceTime, tolerance);
  }

  async playVideo(video, sourceTime = video.currentTime || 0) {
    const playToken = this.playToken;
    const sourceVersion = this.sourceVersions.get(video) || 0;
    try {
      await this.ensureMediaReady(video, sourceTime);
      if (this.destroyed || !this.playing || playToken !== this.playToken || sourceVersion !== (this.sourceVersions.get(video) || 0)) return;
      this.applyPlaybackRate();
      await mediaPlayback(video).play();
      this.applyPlaybackRate();
      if (!this.playing && !this.starting) mediaPlayback(video).pause();
    } catch (error) {
      if (error?.name === 'AbortError' || this.destroyed || playToken !== this.playToken || sourceVersion !== (this.sourceVersions.get(video) || 0)) return;
      this.reportError(error);
      this.pause();
    }
  }

  reportError(error) {
    const message = error?.message || String(error || 'Playback failed');
    const status = this.root?.querySelector('[data-live-preview-error]');
    if (status) status.textContent = `Live playback unavailable: ${message}`;
    this.emit('error', new Error(message));
  }

  select(index) {
    this.index = index;
    this.showParts(...(this.parts[index] ? [this.parts[index]] : []));
    this.updateVariant(this.time);
    this.emit('segmentchange', index);
  }

  showParts(...next) {
    for (const part of this.shownParts) {
      if (!next.includes(part)) part.el.hidden = true;
    }
    for (const part of next) {
      if (part.el.hidden) part.el.hidden = false;
    }
    this.shownParts = next;
  }

  seekTo(value) {
    this.seekRevision = (this.seekRevision || 0) + 1;
    // A scrub or a missed preload lands on the primary layer and seeks there.
    this.activeState = null;
    this.stage = 'primary';
    this.warmedIndex = -1;
    this.warmToken++;
    const next = Math.max(0, Math.min(Number(value) || 0, this.duration));
    const index = this.find(next);
    this.time = next;
    this.lastTickMs = performance.now();
    this.cancelTone();
    const transition = this.transitionAt(next);
    let renderedTransition = false;
    if (transition) {
      const transitionIndex = transition.index - 1;
      if (transitionIndex !== this.index) {
        this.index = transitionIndex;
        this.emit('segmentchange', transitionIndex);
      }
      this.activeState = null;
      renderedTransition = this.renderTransition(next, transition);
      if (!renderedTransition) {
        this.clearTransition();
        if (index !== this.index) this.select(index);
        else this.updateVariant(next);
      }
    } else {
      this.clearTransition();
      if (index !== this.index) this.select(index);
      else this.updateVariant(next);
    }
    const part = this.parts?.[this.index];
    if (part) {
      this.activeVideos().forEach((video) => {
        const sourceTime = renderedTransition ? this.videoSourceTimes.get(video) : part.sourceIn + Math.max(0, next - part.start) * part.rate;
        this.videoSourceTimes.set(video, sourceTime);
        if (Number.isFinite(sourceTime)) this.ensureMediaReady(video, sourceTime, 0.0005).catch((error) => {
          if (error?.name !== 'AbortError') this.reportError(error);
        });
        if (!this.playing) mediaPlayback(video).pause();
      });
    }
    if (!renderedTransition) this.releaseLayer('secondary');
    this.paint(next);
    this.emit('timeupdate', next, this.duration);
  }

  async play() {
    if (this.root?.dataset.previewUnavailable === 'true' || !this.parts?.length || this.duration <= 0 || this.playing || this.starting) return;
    this.starting = true;
    const playToken = ++this.playToken;
    let readinessSnapshot = null;
    this.emit('playstatechange', { playing: this.playing, starting: this.starting, paused: this.paused });
    try {
      if (this.time >= this.duration) this.seekTo(0);
      const mode = this.root?.dataset.censorMode;
      const hasCensorIntervals = (this.bleepIntervals?.length || 0) > 0;
      const Audio = window.AudioContext || window.webkitAudioContext;
      if ((mode === 'tone' || mode === 'clip') && Audio && !this.context) {
        this.context = new Audio();
        this.ensureMasterGain();
      }
      // Native audio still plays if the browser suspends its effects context.
      // Word muting is tied to the source element and needs no Web Audio.
      this.context?.resume?.()?.catch(error => this.reportError(error));
      const clipReady = mode === 'clip' && this.context && hasCensorIntervals ? this.loadCensorClip() : null;
      if (this.destroyed || playToken !== this.playToken) return;
      const index = this.find(this.time);
      if (index < 0) return;
      if (!this.renderTransition(this.time)) {
        this.clearTransition();
        this.select(index);
      }
      const videos = this.activeVideos();
      readinessSnapshot = {
        revision: this.root?.dataset.timelineRevision || '',
        videos,
        sources: videos.map((video) => video.getAttribute('src')),
      };
      readinessSnapshot.seekRevision = this.seekRevision;
      this.syncAudio(this.time);
      // Start the elements inside the play gesture. Buffering and Web Audio
      // initialization can then finish together.
      await Promise.all([clipReady, ...videos.flatMap(video => [
        this.ensureMediaReady(video, this.videoSourceTimes.get(video) ?? this.parts[index].sourceIn),
        mediaPlayback(video).play(),
      ])]);
      if (this.destroyed || playToken !== this.playToken) return;
      this.playing = true;
      this.emit('playstatechange', { playing: true, starting: this.starting, paused: false });
      if (this.destroyed || playToken !== this.playToken) {
        if (!this.playing && !this.starting) videos.forEach((video) => mediaPlayback(video).pause());
        return;
      }
      this.lastTickMs = performance.now();
      this.emit('play');
      this.tick();
    } catch (error) {
      const sourceChanged = readinessSnapshot?.videos.some((video, index) => video.getAttribute('src') !== readinessSnapshot.sources[index]);
      const revisionChanged = readinessSnapshot && (this.root?.dataset.timelineRevision || '') !== readinessSnapshot.revision;
      if (error?.name === 'AbortError' && readinessSnapshot && (sourceChanged || revisionChanged || readinessSnapshot.seekRevision !== this.seekRevision) && !this.destroyed && playToken === this.playToken) {
        this.starting = false;
        return this.play();
      }
      if (this.destroyed || playToken !== this.playToken) return;
      if (error?.name === 'AbortError') {
        this.pause();
        return;
      }
      this.playing = false;
      this.root?.querySelectorAll('[data-live-video]').forEach((video) => mediaPlayback(video).pause());
      this.reportError(error);
      this.emit('playstatechange', { playing: this.playing, starting: this.starting, paused: this.paused });
    } finally {
      if (playToken === this.playToken) {
        this.starting = false;
        this.emit('playstatechange', { playing: this.playing, starting: this.starting, paused: this.paused });
      }
    }
  }

  pause() {
    this.playToken++;
    this.playing = false;
    this.starting = false;
    this.buffering = false;
    this.cancelTone();
    this.root?.querySelectorAll('[data-live-video]').forEach((video) => mediaPlayback(video).pause());
    this.splitTracks?.forEach(audio => mediaPlayback(audio).pause());
    if (this.frame) cancelAnimationFrame(this.frame);
    this.frame = 0;
    this.emit('pause');
    this.emit('playstatechange', { playing: this.playing, starting: this.starting, paused: this.paused });
  }

  tick() {
    if (!this.playing) return;
    const part = this.parts?.[this.index];
    if (!part) { this.pause(); return; }
    const now = performance.now();
    // A tick before play() records a start time must not jump forward.
    const elapsed = this.lastTickMs > 0 ? Math.min(1, Math.max(0, (now - this.lastTickMs) / 1000)) : 0;
    this.lastTickMs = now;
    const master = this.clockVideo();
    let nextTime;
    const waiting = Boolean(master && !master.ended && (master.seeking || master.readyState < 2 || mediaPlayback(master).pending));
    if (waiting !== this.buffering) {
      this.buffering = waiting;
      this.emit('buffering', waiting);
    }
    if (master) {
      // While seeking, currentTime can report the target before the first
      // decoded sample is available. Keep word effects parked until it lands.
      if (waiting) {
        this.splitTracks?.forEach(audio => mediaPlayback(audio).pause());
        this.cancelTone();
        this.frame = requestAnimationFrame(() => this.tick());
        return;
      }
      nextTime = master.ended ? part.end : Math.min(part.end, part.start + Math.max(0, master.currentTime - part.sourceIn) / part.rate);
    } else {
      nextTime = Math.min(part.end, this.time + elapsed * (this.playbackRate || 1));
    }
    if (nextTime >= this.duration || (nextTime >= part.end - 1e-4 && part.end >= this.duration - 1e-4)) {
      this.time = this.duration;
      this.pause();
      this.paint(this.time);
      this.emit('timeupdate', this.time, this.duration);
      this.emit('ended');
      return;
    }
    // Cross a cut when the project clock reaches it. The element clock does not.
    // A buffered idle layer becomes the audible one. Otherwise seek the primary layer.
    if (nextTime >= part.end - 1e-4) {
      nextTime = part.end;
      if (!this.promoteWarm(nextTime)) {
        this.seekTo(nextTime);
        this.activeVideos().forEach((video) => {
          const target = this.videoSourceTimes.get(video);
          if (video.paused && Number.isFinite(target)) this.playVideo(video, target);
        });
      }
    } else {
      this.time = Math.max(0, nextTime);
      const transition = this.transitionAt(this.time);
      if (!transition || !this.renderTransition(this.time, transition)) this.updateVariant(this.time);
      this.syncClock();
      this.paint(this.time);
      this.emit('timeupdate', this.time, this.duration);
    }
    this.warmNext(this.time);
    this.frame = requestAnimationFrame(() => this.tick());
  }

  clockVideo() {
    return this.activeVideos().find(video =>
      video.closest('[data-live-layer]')?.dataset.liveLayer === this.stage);
  }

  syncClock() {
    const master = this.clockVideo();
    const transition = this.transitionAt(this.time);
    this.activeVideos().forEach((video) => {
      let expected = this.videoSourceTimes.get(video);
      if (!transition) {
        const part = this.parts?.[this.index];
        if (part) expected = part.sourceIn + Math.max(0, this.time - part.start) * part.rate;
      }
      if (video !== master) settleMediaTime(video, expected, this.playbackRate);
      if (!this.playing || !video.paused || video.seeking || video.readyState < 2) return;
      try {
        const pending = mediaPlayback(video).play();
        pending?.catch?.((error) => {
          if (error?.name !== 'AbortError' && error?.name !== 'NotAllowedError') this.reportError(error);
        });
      } catch (error) {
        if (error?.name !== 'AbortError') this.reportError(error);
      }
    });
  }

  isBleeping(time) {
    const us = time * 1e6;
    if (us < this.lastBleedTime) {
      let low = 0, high = this.bleepIntervals.length;
      while (low < high) { const mid = (low + high) >> 1; if (this.bleepIntervals[mid].start <= us) low = mid + 1; else high = mid; }
      this.bleepCursor = Math.max(0, low - 1);
    } else {
      while (this.bleepCursor < this.bleepIntervals.length && this.bleepIntervals[this.bleepCursor].end <= us) this.bleepCursor++;
      while (this.bleepCursor + 1 < this.bleepIntervals.length && this.bleepIntervals[this.bleepCursor + 1].start <= us) this.bleepCursor++;
    }
    this.lastBleedTime = us;
    const current = this.bleepIntervals[this.bleepCursor];
    return current && us >= current.start && us < current.end ? current.el : null;
  }

  paint(time) {
    this.effectPreview?.paint(time);
    const us = time * 1e6;
    (this.overlayElements || []).forEach(({ el, start, end, clock, spans }) => {
      const hidden = us < start || us >= end;
      if (el.hidden !== hidden) el.hidden = hidden;
      if (clock && !hidden) {
        let lo = 0, hi = spans.length;
        while (lo < hi) {
          const mid = (lo + hi) >>> 1;
          if (spans[mid].end_us <= us) lo = mid + 1;
          else hi = mid;
        }
        const span = spans[lo];
        let text = '';
        if (span && us >= span.start_us) {
          const seconds = Math.floor(Math.round(span.value_us + (us - span.start_us) * span.rate) / 1e6);
          const time = [Math.floor(seconds / 3600), Math.floor(seconds / 60) % 60, seconds % 60]
            .map((n) => String(n).padStart(2, '0')).join(':');
          text = clock.dataset.clockLabel + ' ' + time;
        }
        if (clock.textContent !== text) clock.textContent = text;
      }
    });
    this.censorPreview?.paint(us);
    if (us < this.lastPaintTime) { this.captionCursor = 0; this.activeCaptions = []; this.captionCues.forEach((cue) => { if (cue.active) { cue.active = false; cue.el.hidden = true; cue.words.forEach((word) => word.el.classList.remove('active-word')); } }); }
    while (this.captionCursor < this.captionCues.length && this.captionCues[this.captionCursor].start <= us) {
      const cue = this.captionCues[this.captionCursor++];
      if (cue.end > us) { cue.active = true; cue.el.hidden = !this.captionsEnabled; this.activeCaptions.push(cue); }
    }
    const stillActive = [];
    for (const cue of this.activeCaptions) {
      if (cue.end <= us) { cue.active = false; cue.el.hidden = true; cue.words.forEach((word) => word.el.classList.remove('active-word')); continue; }
      cue.el.hidden = !this.captionsEnabled;
      cue.words.forEach((word) => word.el.classList.toggle('active-word', us >= word.start && us < word.end));
      stillActive.push(cue);
    }
    this.activeCaptions = stillActive;
    this.lastPaintTime = us;
    const bleep = this.isBleeping(time);
    this.syncAudio(time, Boolean(bleep));
    const master = this.clockVideo();
    if (master && (master.seeking || master.readyState < 2 || mediaPlayback(master).pending)) {
      this.cancelTone();
      return;
    }
    if (bleep && this.playing && this.root?.dataset.censorMode === 'tone') this.startTone(bleep, time);
    else if (bleep && this.playing && this.root?.dataset.censorMode === 'clip') this.startCensorClip(bleep, time);
    else this.cancelTone();
  }

  loadCensorClip() {
    const id = this.root?.dataset.censorClipId;
    if (!id) return Promise.reject(new Error('Uploaded censor sound is not configured'));
    if (this.clipBuffer && this.clipBufferID === id) return Promise.resolve(this.clipBuffer);
    if (this.clipBufferPromise && this.clipBufferID === id) return this.clipBufferPromise;
    const generation = ++this.clipLoadGeneration;
    this.clipBuffer = null;
    this.clipBufferID = id;
    const pending = fetch(`/api/audio/${encodeURIComponent(id)}/file`, { credentials: 'same-origin' })
      .then((response) => {
        if (!response.ok) throw new Error(`Uploaded censor sound could not be loaded (${response.status})`);
        return response.arrayBuffer();
      })
      .then((data) => this.context.decodeAudioData(data))
      .then((buffer) => {
        if (generation !== this.clipLoadGeneration || id !== this.root?.dataset.censorClipId) {
          const error = new Error('Uploaded censor sound changed while loading');
          error.name = 'AbortError';
          throw error;
        }
        this.clipBuffer = buffer;
        return buffer;
      })
      .catch((error) => {
        if (generation === this.clipLoadGeneration) {
          this.clipBufferPromise = null;
          this.clipBufferID = '';
        }
        throw error;
      });
    this.clipBufferPromise = pending;
    return this.clipBufferPromise;
  }

  ensureMasterGain() {
    if (!this.context) return null;
    if (!this.masterGain) {
      this.masterGain = this.context.createGain();
      this.masterGain.connect(this.context.destination);
    }
    this.syncMasterGain();
    return this.masterGain;
  }

  syncMasterGain() {
    if (this.masterGain?.gain) this.masterGain.gain.value = this.muted ? 0 : this.volume;
  }

  startCensorClip(bleep, time) {
    const key = bleep.dataset.startUs;
    if (!this.context || !this.clipBuffer || this.activeClip === key) return;
    this.cancelTone();
    const start = Number(key || 0) / 1e6;
    const end = Number(bleep.dataset.endUs || 0) / 1e6;
    const offset = Math.max(0, time - start);
    const duration = Math.max(0, end - time);
    if (duration <= 0 || offset >= this.clipBuffer.duration) return;
    const source = this.context.createBufferSource();
    source.buffer = this.clipBuffer;
    if (source.playbackRate) source.playbackRate.value = this.playbackRate || 1;
    source.connect(this.ensureMasterGain() || this.context.destination);
    source.start(0, offset, Math.min(duration, this.clipBuffer.duration - offset));
    this.clipSource = source;
    this.activeClip = key;
  }

  startTone(bleep, time) {
    if (!this.context || this.context.state === 'suspended' || this.activeBleep === bleep.dataset.startUs) return;
    this.cancelTone();
    const oscillator = this.context.createOscillator();
    const gain = this.context.createGain();
    oscillator.frequency.value = Number(this.root?.dataset.censorToneHz || 1000);
    gain.gain.value = 0.075;
    oscillator.connect(gain).connect(this.ensureMasterGain() || this.context.destination);
    oscillator.start();
    const remaining = Number(bleep.dataset.endUs) / 1e6 - time;
    oscillator.stop(this.context.currentTime + Math.max(0, remaining) / this.playbackRate);
    this.oscillator = oscillator;
    this.activeBleep = bleep.dataset.startUs;
  }

  cancelTone() {
    if (this.oscillator) { try { this.oscillator.stop(); } catch (_) {} this.oscillator.disconnect(); this.oscillator = null; }
    if (this.clipSource) { try { this.clipSource.stop(); } catch (_) {} this.clipSource.disconnect(); this.clipSource = null; }
    this.activeBleep = '';
    this.activeClip = '';
  }

  destroy() {
    this.destroyed = true;
    this.censorPreview?.destroy();
    this.observer?.disconnect();
    this.playToken++;
    this.pause();
    this.cancelTone();
    this.context?.close?.();
    this.clearSplitTracks();
    this.root?.querySelectorAll('[data-live-video]').forEach((video) => this.dropSource(video));
    this.effectPreview?.clear();
    document.removeEventListener('visibilitychange', this.onVisibility);
  }
}

const stitchPreviewPreferenceKey = 'rewind.stitch.preview-playback.v1';

function stitchPreviewTimecode(seconds, fps) {
  const frameRate = Math.max(1, Math.round(fps) || 30);
  const frameCount = Math.max(0, Math.round((Number(seconds) || 0) * frameRate));
  const frames = frameCount % frameRate;
  const totalSeconds = Math.floor(frameCount / frameRate);
  const hours = Math.floor(totalSeconds / 3600);
  const minutes = Math.floor((totalSeconds % 3600) / 60);
  const secs = totalSeconds % 60;
  return [hours, minutes, secs, frames].map((value) => String(value).padStart(2, '0')).join(':');
}

function readStitchPreviewPreferences() {
  try {
    const saved = JSON.parse(localStorage.getItem(stitchPreviewPreferenceKey) || 'null');
    return saved && typeof saved === 'object' ? saved : {};
  } catch (_) {
    return {};
  }
}

// attachStitchLiveControls binds the existing preview transport to a player.
// The same buttons drive the editor and the review queue.
export function attachStitchLiveControls(container, player) {
  if (!container || !player) return () => {};
  const volumeInput = container.querySelector('[data-transport-volume]');
  const volumeOutput = container.querySelector('[data-transport-volume-value]');
  const muteButton = container.querySelector('[data-transport-mute]');
  const captionsButton = container.querySelector('[data-transport-captions]');
  const rateSelect = container.querySelector('[data-transport-rate]');
  const scrubInput = container.querySelector('[data-transport-scrub]');
  const progressFill = container.querySelector('.progress-fill');
  const playhead = container.querySelector('[data-transport-playhead]');
  const liveRoot = () => container.querySelector('[data-live-preview]');
  // Paint the timeline while dragging, then seek once on release.
  let seeking = false;
  let scrubPointer = null;
  let scrubTime = 0;
  const fps = () => Math.max(1, Number(liveRoot()?.dataset.fps || 30));
  const save = () => {
    try {
      localStorage.setItem(stitchPreviewPreferenceKey, JSON.stringify({
        volume: player.volume,
        muted: player.muted,
        captionsEnabled: player.captionsEnabled,
        playbackRate: player.playbackRate,
      }));
    } catch (_) { /* Storage can be disabled; the controls still work. */ }
  };
  const refresh = () => {
    const volume = Math.max(0, Math.min(1, Number(player.volume) || 0));
    if (volumeInput && document.activeElement !== volumeInput) volumeInput.value = String(volume);
    if (volumeOutput) volumeOutput.value = `${Math.round(volume * 100)}%`;
    if (muteButton) {
      const muted = Boolean(player.muted);
      muteButton.setAttribute('aria-pressed', String(muted));
      muteButton.setAttribute('aria-label', muted ? 'Unmute preview' : 'Mute preview');
      muteButton.title = muted ? 'Unmute preview' : 'Mute preview';
      const icon = muteButton.querySelector('i');
      icon?.classList.toggle('fa-volume-high', !muted);
      icon?.classList.toggle('fa-volume-xmark', muted);
    }
    if (captionsButton) {
      const enabled = Boolean(player.captionsEnabled);
      captionsButton.setAttribute('aria-pressed', String(enabled));
      captionsButton.setAttribute('aria-label', enabled ? 'Turn captions off' : 'Turn captions on');
      captionsButton.title = enabled ? 'Captions on in preview only' : 'Captions off in preview';
    }
    if (rateSelect && document.activeElement !== rateSelect) rateSelect.value = String(player.playbackRate || 1);
    if (scrubInput && !seeking) paintScrub(Number(player.currentTime) || 0, Number(player.duration) || 0);
    syncPlayButton(container.querySelector('[data-transport="play"]'), player.paused);
    const timeEl = container.querySelector('[data-transport-time]');
    if (timeEl) {
      const shown = seeking ? scrubTime : player.currentTime;
      const readout = `${stitchPreviewTimecode(shown, fps())} / ${stitchPreviewTimecode(player.duration, fps())}`;
      if (timeEl.textContent !== readout) timeEl.textContent = readout;
    }
  };
  const paintScrub = (time, duration) => {
    if (!scrubInput) return;
    const length = Math.max(0, Number(duration) || 0);
    const ready = length > 0;
    const clamped = ready ? Math.max(0, Math.min(length, Number(time) || 0)) : 0;
    const position = `${ready ? (clamped / length) * 100 : 0}%`;
    if (progressFill) progressFill.style.width = position;
    if (playhead) playhead.style.left = position;
    scrubTime = clamped;
    scrubInput.tabIndex = ready ? 0 : -1;
    scrubInput.setAttribute('aria-disabled', String(!ready));
    scrubInput.setAttribute('aria-valuemax', String(length));
    scrubInput.setAttribute('aria-valuenow', String(clamped));
    scrubInput.setAttribute('aria-valuetext', stitchPreviewTimecode(clamped, fps()));
  };
  const saved = readStitchPreviewPreferences();
  if (Number.isFinite(Number(saved.volume))) player.setVolume(Math.max(0, Math.min(1, Number(saved.volume))));
  if (typeof saved.muted === 'boolean') player.setMuted(saved.muted);
  if (typeof saved.captionsEnabled === 'boolean') player.setCaptionsEnabled(saved.captionsEnabled);
  if (saved.playbackRate != null) player.setPlaybackRate(saved.playbackRate);
  const onClick = (event) => {
    const button = event.target.closest?.('[data-transport],[data-transport-mute],[data-transport-captions]');
    if (!button || !container.contains(button)) return;
    if (button.hasAttribute('data-transport-mute')) {
      player.setMuted(!player.muted);
      return;
    }
    if (button.hasAttribute('data-transport-captions')) {
      player.setCaptionsEnabled(!player.captionsEnabled);
      return;
    }
    const frame = 1 / fps();
    switch (button.dataset.transport) {
      case 'start': player.seekTo(0); break;
      case 'prev': player.seekTo(player.currentTime - frame); break;
      case 'play':
        if (!player.paused) player.pause();
        else player.play().catch(error => {
          if (error.name !== 'AbortError') showPlaybackError(error);
        });
        break;
      case 'next': player.seekTo(player.currentTime + frame); break;
      case 'end': player.seekTo(player.duration); break;
      default: break;
    }
  };
  const commitScrub = () => {
    if (!scrubInput || !seeking) return;
    seeking = false;
    player.seekTo(scrubTime);
    refresh();
  };
  const cancelScrub = () => {
    scrubPointer = null;
    if (!seeking) return;
    seeking = false;
    refresh();
  };
  const onInput = (event) => {
    if (event.target === volumeInput) player.setVolume(Number(volumeInput.value));
    if (event.target === rateSelect) player.setPlaybackRate(rateSelect.value);
  };
  const paintPointerTime = (event) => {
    const { left, width } = scrubInput.getBoundingClientRect();
    if (width <= 0) return;
    paintScrub((event.clientX - left) / width * player.duration, player.duration);
    refresh();
  };
  const onScrubPointerDown = (event) => {
    if (scrubInput.tabIndex < 0 || event.button !== 0 || scrubPointer !== null) return;
    event.preventDefault();
    scrubInput.focus({ preventScroll: true });
    scrubInput.setPointerCapture(event.pointerId);
    scrubPointer = event.pointerId;
    seeking = true;
    paintPointerTime(event);
  };
  const onScrubPointerMove = (event) => {
    if (event.pointerId === scrubPointer) paintPointerTime(event);
  };
  const onScrubPointerUp = (event) => {
    if (event.pointerId !== scrubPointer) return;
    paintPointerTime(event);
    scrubPointer = null;
    commitScrub();
  };
  const onScrubKey = (event) => {
    if (event.target !== scrubInput || scrubInput.tabIndex < 0 || event.ctrlKey || event.metaKey || event.altKey) return;
    if (event.key === 'Escape') { cancelScrub(); return; }
    const time = keyboardSeekTarget(event.key, event.shiftKey, player.currentTime, player.duration);
    if (time === null) return;
    event.preventDefault();
    seeking = false;
    player.seekTo(time);
  };
  container.addEventListener('click', onClick);
  container.addEventListener('input', onInput);
  container.addEventListener('change', onInput);
  if (scrubInput) {
    scrubInput.addEventListener('pointerdown', onScrubPointerDown);
    scrubInput.addEventListener('pointermove', onScrubPointerMove);
    scrubInput.addEventListener('pointerup', onScrubPointerUp);
    scrubInput.addEventListener('pointercancel', cancelScrub);
    scrubInput.addEventListener('blur', cancelScrub);
    scrubInput.addEventListener('keydown', onScrubKey);
    scrubInput.addEventListener('lostpointercapture', cancelScrub);
  }
  const refreshAndSave = () => { refresh(); save(); };
  const playbackError = container.querySelector('[data-review-playback-error]');
  const showPlaybackError = (failure) => {
    if (!playbackError) return;
    const error = failure instanceof Event ? failure.target?.error : failure;
    playbackError.textContent = error?.message || 'Could not play this media. Reload the page and try again.';
  };
  const onPlay = () => {
    if (playbackError) playbackError.textContent = '';
    refresh();
  };
  player.on('timeupdate', refresh).on('load', refresh).on('play', onPlay).on('pause', refresh).on('playstatechange', refresh).on('volumechange', refreshAndSave).on('captionschange', refreshAndSave).on('ratechange', refreshAndSave);
  if (playbackError) player.on('error', showPlaybackError);
  refresh();
  return () => {
    container.removeEventListener('click', onClick);
    container.removeEventListener('input', onInput);
    container.removeEventListener('change', onInput);
    if (scrubInput) {
      scrubInput.removeEventListener('pointerdown', onScrubPointerDown);
      scrubInput.removeEventListener('pointermove', onScrubPointerMove);
      scrubInput.removeEventListener('pointerup', onScrubPointerUp);
      scrubInput.removeEventListener('pointercancel', cancelScrub);
      scrubInput.removeEventListener('blur', cancelScrub);
      scrubInput.removeEventListener('keydown', onScrubKey);
      scrubInput.removeEventListener('lostpointercapture', cancelScrub);
    }
  };
}

// installStitchLiveStages mounts the editor preview on every review stage.
// Approve replaces the board, so the watcher sits on the board's parent.
export function installStitchLiveStages() {
  if (typeof window.mountStitchLiveStages === 'function') {
    window.mountStitchLiveStages();
    return;
  }
  const seen = new Set();
  const mountStage = (stage) => {
    if (seen.has(stage)) return;
    const file = stage.querySelector('video.stitch-review-player');
    const player = file ? mediaPlayback(file) : new StitchLivePlayback(stage);
    if (file) file.controls = window.matchMedia('(pointer: coarse)').matches;
    const detach = attachStitchLiveControls(stage, player);
    const detachFrame = file ? null : attachRenderedFrame(stage, player);
    if (file && !file.textTracks.length) {
      const button = stage.querySelector('[data-transport-captions]');
      if (button) button.hidden = true;
    }
    let timer;
    const request = new AbortController();
    const refreshMeasurements = async () => {
      try {
        const response = await fetch(stage.dataset.timingUrl, { signal: request.signal });
        if (!response.ok) throw new Error('Source timing check unavailable');
        const result = await response.json();
        if (request.signal.aborted) return;
        player.updateMeasuredTimings(result);
        if (!result.pending) {
          stage.querySelector('[data-timing-progress]')?.remove();
          return;
        }
      } catch (error) {
        if (request.signal.aborted) return;
        const status = stage.querySelector('[data-timing-progress]');
        if (status) status.textContent = ' · Waiting for word times…';
      }
      timer = setTimeout(refreshMeasurements, 15000);
    };
    if (stage.dataset.timingPending === 'true') timer = setTimeout(refreshMeasurements, 5000);
    const cleanup = () => {
      if (!seen.delete(stage)) return;
      clearTimeout(timer);
      request.abort();
      delete stage.__stitchLivePlayer;
      if (file) file.controls = true;
      detachFrame?.();
      detach();
      player.destroy();
    };
    seen.add(stage);
    stage.__stitchLivePlayer = player;
    stage.__stitchLiveCleanup = cleanup;
    window.RewindPage?.scope?.cleanup(cleanup);
  };
  const sweepStages = () => {
    document.querySelectorAll('[data-stitch-live-stage]').forEach(mountStage);
    for (const stage of [...seen]) {
      if (!stage.isConnected) stage.__stitchLiveCleanup?.();
    }
  };
  const release = () => {
    for (const stage of [...seen]) stage.__stitchLiveCleanup?.();
  };
  let anchorObserver = null;
  let cleanupBound = false;
  const watch = () => {
    sweepStages();
    const anchor = document.getElementById('stitch-review-board')?.parentElement;
    if (anchor && anchorObserver?.anchor !== anchor) {
      anchorObserver?.disconnect();
      anchorObserver = new MutationObserver(sweepStages);
      anchorObserver.anchor = anchor;
      anchorObserver.observe(anchor, { childList: true });
    }
    if (!cleanupBound && window.RewindPage?.scope) {
      cleanupBound = true;
      window.RewindPage.scope.cleanup(() => {
        anchorObserver?.disconnect();
        anchorObserver = null;
        cleanupBound = false;
        release();
      });
    }
  };
  window.mountStitchLiveStages = watch;
  window.releaseStitchLiveStages = release;
  if (document.readyState === 'loading') document.addEventListener('DOMContentLoaded', watch, { once: true });
  else watch();
}

// releaseStitchLiveStages stops the review preview and clears its media
// elements before the next project replaces the board.
export function releaseStitchLiveStages() {
  window.releaseStitchLiveStages?.();
}
