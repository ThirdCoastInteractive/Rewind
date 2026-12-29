// Map a project frame to a source picture. The regular player remains the
// audio clock, including while the preview seeks backwards or holds a frame.
export function effectSourceFrame(kind, frame, count) {
  switch (kind) {
    case 'freeze': return 0;
    case 'reverse': return count - 1 - frame;
    case 'rewind_stutter': {
      const chunk = Math.ceil(count / 3);
      return chunk - 1 - frame % chunk;
    }
    case 'slow_mo':
    case 'smooth_slow_mo': return Math.floor(frame / 2);
    case 'speed_ramp': {
      const end = Math.max(1, count - 1);
      return Math.round(end * (1.6 - Math.sqrt(2.56 - 2.4 * frame / end)) / 1.2);
    }
    default: return null;
  }
}

export class TimedPicturePreview {
  constructor(player, effects) {
    this.player = player;
    this.stage = player.root.querySelector('[data-live-panes]');
    this.effects = effects.map(el => ({ kind: el.dataset.liveEffect, start: Number(el.dataset.startUs) / 1e6, end: Number(el.dataset.endUs) / 1e6 }));
    this.fps = Number(player.root.dataset.fps) || 30;
  }

  paint(time) {
    const e = this.effects.find(effect => time >= effect.start && time < effect.end);
    if (!this.stage) return;
    if (!e) {
      if (this.active) this.clear();
      const next = this.effects.find(effect => effect.start > time);
      if (next && next.start - time < 1) {
        const count = Math.max(1, Math.round(next.end * this.fps) - Math.round(next.start * this.fps));
        const source = effectSourceFrame(next.kind, 0, count);
        if (source !== null) {
          this.showSource(next.start + source / this.fps, true);
          return;
        }
      }
      this.releasePicture();
      return;
    }
    this.active = e;
    const count = Math.max(1, Math.round(e.end * this.fps) - Math.round(e.start * this.fps));
    const frame = Math.max(0, Math.min(count - 1, Math.floor(time * this.fps + 1e-5) - Math.round(e.start * this.fps)));
    const source = effectSourceFrame(e.kind, frame, count);
    if (source !== null) {
      this.stage.style.transform = '';
      this.stage.style.filter = '';
      this.showSource(e.start + source / this.fps);
      return;
    }
    this.releasePicture();
    let transform = '', filter = '';
    switch (e.kind) {
      case 'punch_in': transform = 'scale(1.25)'; break;
      case 'push_in': transform = `scale(${1 + .25 * frame / Math.max(1, count - 1)})`; break;
      case 'shake': transform = `scale(1.08) translate(${3.5 * Math.sin(frame * 2.7)}%, ${3.5 * Math.sin(frame * 1.9 + 1)}%)`; break;
      case 'flash': filter = 'brightness(1.65)'; break;
      case 'negative': filter = 'invert(1)'; break;
      case 'color_pop': filter = 'hue-rotate(35deg) saturate(1.8)'; break;
      case 'glitch': filter = 'contrast(1.35) saturate(1.5)'; transform = `translateX(${Math.sin(frame * 2.7) * .6}%)`; break;
      case 'vhs': filter = 'contrast(.85) saturate(.75) blur(.6px)'; break;
    }
    this.stage.style.transform = transform;
    this.stage.style.filter = filter;
  }

  showSource(time, hidden = false) {
    const part = this.player.parts[this.player.find(time)];
    const state = this.player.layoutAt(part, time);
    if (this.state !== state || this.part !== part) {
      this.releasePicture();
      this.state = state;
      this.part = part;
      this.picture = document.createElement('div');
      this.picture.className = 'stitch-live-layer stitch-effect-picture';
      const title = part?.el.querySelector('[data-live-title-card]');
      if (title) this.picture.append(title.cloneNode(true));
      for (const pane of state?.querySelectorAll('[data-live-pane-state]') || []) {
        const slot = document.createElement('div');
        slot.className = 'stitch-live-pane';
        slot.style.cssText = pane.dataset.paneStyle || '';
        const video = document.createElement('video');
        video.muted = true;
        video.playsInline = true;
        video.preload = 'auto';
        video.style.cssText = pane.dataset.videoStyle || '';
        video.style.filter = part.inheritPictureLook ? this.player.projectLookFilter ?? part.filter : part.filter;
        video.addEventListener('loadedmetadata', () => { if (video.readyState >= 1) video.currentTime = video.effectTime || 0; });
        video.src = part.sourceUrl;
        slot.append(video);
        this.picture.append(slot);
      }
      this.stage.append(this.picture);
    }
    if (this.picture) this.picture.hidden = hidden;
    for (const video of this.picture?.querySelectorAll('video') || []) {
      video.effectTime = part.sourceIn + Math.max(0, time - part.start) * part.rate;
      if (!video.seeking && video.readyState >= 1 && Math.abs(video.currentTime - video.effectTime) > .4 / this.fps) {
        video.currentTime = video.effectTime;
      }
    }
  }

  releasePicture() {
    if (!this.picture) return;
    for (const video of this.picture.querySelectorAll('video')) {
      video.removeAttribute('src');
      video.load();
    }
    this.picture.remove();
    this.picture = this.part = this.state = null;
  }

  clear() {
    this.releasePicture();
    if (this.stage) {
      this.stage.style.transform = '';
      this.stage.style.filter = '';
    }
    this.active = null;
  }
}
