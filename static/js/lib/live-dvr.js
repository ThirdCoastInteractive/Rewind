// A browser that recognizes HLS may expose only a live clock starting at
// zero. Prefer MediaSource so the EVENT playlist is one seekable recording.
export function dvrStartPosition(requested, saved, duration) {
  if (!(duration > 0)) return 0;
  if (Number.isFinite(requested) && requested >= 0 && requested < duration) return requested;
  return saved > 1 && saved < duration - 5 ? saved : 0;
}

function observePlayback(video, url, target, engine, signal) {
  const bytes = crypto.getRandomValues(new Uint8Array(16));
  const id = Array.from(bytes, b => b.toString(16).padStart(2, '0')).join('');
  const began = performance.now();
  const endpoint = new URL(url, location.href);
  endpoint.pathname = endpoint.pathname.replace(/\/stream$/, '/playback-events');
  endpoint.search = '';
  let waiting, seeking, playRequested, lastSeek = -Infinity, lastError = -Infinity;
  const ms = seconds => Number.isFinite(seconds) ? Math.max(0, Math.round(seconds * 1000)) : 0;
  function emit(event, since = began) {
    if (signal.aborted || endpoint.origin !== location.origin) return;
    const now = performance.now();
    let ahead = 0;
    for (let i = 0; i < video.buffered.length; i++) {
      if (video.buffered.start(i) <= video.currentTime && video.buffered.end(i) >= video.currentTime) {
        ahead = video.buffered.end(i) - video.currentTime;
        break;
      }
    }
    // Only fixed event names and timings. Never include a URL, headers or error text.
    fetch(endpoint, {
      method: 'POST', headers: {'Content-Type': 'application/json'},
      body: JSON.stringify({id, engine, event, elapsed_ms: Math.round(now - since),
        position_ms: ms(video.currentTime), target_ms: ms(target),
        duration_ms: ms(video.duration), buffered_ms: ms(ahead)}),
      keepalive: true,
    }).catch(() => {});
  }
  function on(name, fn, once = false) {
    video.addEventListener(name, fn, {signal, once});
  }
  emit('start');
  on('canplay', () => emit('ready'), true);
  on('waiting', () => {
    if (waiting != null || seeking != null) return;
    waiting = performance.now();
    emit('waiting');
  });
  on('play', () => { playRequested = performance.now(); });
  on('playing', () => {
    emit('playing', waiting ?? playRequested ?? performance.now());
    waiting = playRequested = undefined;
  });
  on('seeking', () => {
    target = video.currentTime;
    seeking = performance.now();
    playRequested = seeking;
    if (seeking - lastSeek > 250) { emit('seeking'); lastSeek = seeking; }
  });
  on('seeked', () => {
    if (seeking != null) emit('seeked', seeking);
    seeking = undefined;
  });
  function error(event) {
    if (performance.now() - lastError < 1000) return;
    lastError = performance.now();
    emit(event);
  }
  on('error', () => error('media_error'));
  return {id, error, targetMS: () => ms(target), setTarget: time => { target = time; }};
}

// An absolute seek can arrive before the dynamic import, while the playlist
// loads, or while the first byte range is in flight. Never wait for a range
// at the previous position before requesting the newly chosen one.
export function targetDVR(token, time) {
  if (!token || token.disposed || !Number.isFinite(time)) return;
  token.target = time;
  token.monitor?.setTarget(time);
  if (token.started) token.hls.startLoad(time);
}

export async function attachDVR(video, token, position, failed) {
  const source = video.querySelector('source');
  const url = source.src;
  token.target = position;
  const {default: Hls} = await import('/static/dist/live-hls.js');
  if (token.disposed) return;
  const mse = Hls.isSupported();
  const controller = new AbortController();
  token.stopEvents = () => controller.abort();
  // After a mid-recording start, the first PTS can be slightly positive.
  // hls.js treats an earlier seek as outside the window and jumps to live.
  // Clamp before its own seeking listener runs.
  video.addEventListener('seeking', () => {
    const first = token.hls?.latestLevelDetails?.fragmentStart;
    if (first > video.currentTime) video.currentTime = first + 0.001;
  }, {signal: controller.signal});
  const monitor = token.monitor = observePlayback(video, url, token.target, mse ? 'mse' : 'native', controller.signal);
  if (!mse) {
    if (!video.canPlayType('application/vnd.apple.mpegurl')) throw new Error('No supported HLS player');
    const nativeURL = new URL(url);
    nativeURL.searchParams.set('playback', monitor.id);
    video.src = nativeURL.href;
    video.preload = 'metadata';
    video.load();
    return;
  }
  const hls = token.hls = new Hls({
    autoStartLoad: false, startPosition: token.target, backBufferLength: 60, maxBufferLength: 24,
    maxMaxBufferLength: 32, lowLatencyMode: false,
    xhrSetup(xhr, resource) {
      if (new URL(resource, location.href).origin !== location.origin) return;
      if (!xhr.readyState) xhr.open('GET', resource, true);
      xhr.setRequestHeader('X-Rewind-Playback', monitor.id);
      const target = monitor.targetMS();
      xhr.setRequestHeader('X-Rewind-Target-Ms', String(target));
      if (token.progress) {
        const media = new URL(resource, location.href).searchParams.has('dvr');
        xhr.addEventListener('progress', e => {
          if (e.lengthComputable && e.total > 0 && (!media || target === monitor.targetMS())) {
            token.progress(media, e.loaded / e.total);
          }
        }, {signal: controller.signal});
      }
    },
  });
  hls.once(Hls.Events.MANIFEST_PARSED, () => {
    if (token.disposed) return;
    token.started = true;
    token.onTimeline?.();
    hls.startLoad(token.target);
  });
  hls.on(Hls.Events.ERROR, (_, data) => {
    if (token.disposed) return;
    if (data.fatal || data.type === Hls.ErrorTypes.NETWORK_ERROR) {
      monitor.error(data.type === Hls.ErrorTypes.NETWORK_ERROR ? 'network_error' : 'media_error');
    }
    if (!data.fatal) return;
    if (data.type === Hls.ErrorTypes.MEDIA_ERROR && !token.recovered) {
      token.recovered = true;
      hls.recoverMediaError();
      return;
    }
    failed();
  });
  hls.loadSource(url);
  hls.attachMedia(video);
}

export function detachDVR(token) {
  if (!token || token.disposed) return;
  token.disposed = true;
  token.stopEvents?.();
  token.hls?.destroy();
}
