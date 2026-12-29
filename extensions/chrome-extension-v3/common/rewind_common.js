(function (root) {
  'use strict';

  const STORAGE_KEYS = {
    serverUrl: 'serverUrl',
    authToken: 'authToken',
    cookiesEnabledBySite: 'cookiesEnabledBySite'
  };

  const MARKS_STORAGE_KEY = 'rewindMarksByUrl';
  const MARKS_TOMBSTONES_KEY = 'rewindMarkTombstonesByUrl';

  const ALARM_NAME = 'rewindStatusPoll';
  const DEFAULT_POLL_MINUTES = 1;

  function normalizeServerUrl(raw) {
    const value = String(raw || '').trim();
    if (!value) throw new Error('Server URL is required');
    let u;
    try { u = new URL(value); } catch {}
    if (!u || !['http:', 'https:'].includes(u.protocol) || !u.hostname || u.username || u.password) {
      throw new Error('Enter an http:// or https:// address without a username or password.');
    }
    return u.origin;
  }

  function randomHex(bytesLen) {
    const bytes = new Uint8Array(bytesLen);
    crypto.getRandomValues(bytes);
    let out = '';
    for (const b of bytes) out += b.toString(16).padStart(2, '0');
    return out;
  }

  function buildAuthStartUrl({ serverUrl, clientId, redirectUrl, state }) {
    const authUrl = new URL(`${serverUrl}/api/extension/auth/start`);
    authUrl.searchParams.set('client_id', String(clientId || ''));
    authUrl.searchParams.set('redirect_uri', String(redirectUrl || ''));
    authUrl.searchParams.set('state', String(state || ''));
    return authUrl.toString();
  }

  function parseAuthResponseUrl({ responseUrl, expectedState }) {
    const u = new URL(String(responseUrl || ''));
    const rawHash = u.hash && u.hash.startsWith('#') ? u.hash.slice(1) : u.hash;
    const params = new URLSearchParams(rawHash);

    const token = params.get('token');
    const returnedState = params.get('state');

    if (!token) throw new Error('Login failed: missing token');
    if (String(returnedState || '') !== String(expectedState || '')) throw new Error('Login failed: state mismatch');

    return token;
  }

  async function fetchJson(url, { method = 'GET', headers = {}, body } = {}) {
    const res = await fetch(url, {
      method,
      signal: AbortSignal.timeout(method === 'GET' ? 10000 : 30000),
      headers: {
        Accept: 'application/json',
        ...headers
      },
      body
    });

    const text = await res.text();
    if (!res.ok) {
      let reason = text.trim();
      try {
        const data = JSON.parse(text);
        reason = data?.message || data?.error || '';
      } catch {}
      if (typeof reason !== 'string' || reason.startsWith('<')) reason = '';
      throw new Error(`HTTP ${res.status} ${reason.slice(0, 240)}`.trim());
    }

    try {
      return JSON.parse(text);
    } catch {
      throw new Error('Invalid JSON response');
    }
  }

  async function getStatus({ serverUrl, authToken, siteKey }) {
    const u = new URL(`${serverUrl}/api/extension/status`);
    if (siteKey) u.searchParams.set('site', siteKey);

    return fetchJson(u.toString(), {
      method: 'GET',
      headers: {
        Authorization: `Bearer ${authToken}`
      }
    });
  }

  async function archiveUrl({ serverUrl, authToken, url, live_from_start, wait_for_video, media_url }) {
    const body = { url: String(url || '') };
    if (live_from_start != null) body.live_from_start = Boolean(live_from_start);
    if (wait_for_video != null) {
      const secs = Number(wait_for_video);
      body.wait_for_video = Number.isFinite(secs) && secs > 0 ? Math.floor(secs) : 0;
    }
    if (media_url != null && media_url !== '') body.media_url = String(media_url);

    return fetchJson(`${serverUrl}/api/extension/archive`, {
      method: 'POST',
      headers: {
        Authorization: `Bearer ${authToken}`,
        'Content-Type': 'application/json'
      },
      body: JSON.stringify(body)
    });
  }

  // Injected into the page via adapter.executeScript — must be self-contained (no closures).
  function inspectPageLive(videoOverride) {
    // x.com/twitter.com broadcasts and events keep the same URL after they end.
    function isXHost(host) {
      return host === 'x.com' || host.endsWith('.x.com') || host === 'twitter.com' || host.endsWith('.twitter.com');
    }

    function isXBroadcast(host, segs) {
      if (!isXHost(host) || segs.length < 3 || segs[0].toLowerCase() !== 'i') return false;
      const kind = segs[1].toLowerCase();
      return kind === 'broadcasts' || kind === 'events';
    }

    // On air: the X live badge, or a player with no end. Do not walk every span.
    function xBroadcastOnAir() {
      const marked = document.querySelectorAll('[aria-label], [data-testid]');
      for (let i = 0; i < marked.length; i++) {
        const el = marked[i];
        const label = String(el.getAttribute('aria-label') || '').trim();
        if (/^live\b/i.test(label)) return true;
        const id = String(el.getAttribute('data-testid') || '');
        if (/^live(?:badge|indicator|-badge)?$/i.test(id)) return true;
      }

      const videos = document.querySelectorAll('video');
      for (let i = 0; i < videos.length; i++) {
        if (videos[i].duration === Infinity) return true;
      }
      return false;
    }

    try {
      const href = String(location.href || '');
      const title = String(document.title || '').trim();
      let live = false;
      let xBroadcast = false;
      let isKick = false;
      let isTwitch = false;
      let isYouTube = false;

      try {
        const u = new URL(href);
        const host = String(u.hostname || '').toLowerCase();
        const path = String(u.pathname || '');
        const segs = path.split('/').filter(Boolean);

        const hasVideo = Boolean(document.querySelector('video'));
        isKick = host === 'kick.com' || host.endsWith('.kick.com');
        isTwitch = host === 'twitch.tv' || host.endsWith('.twitch.tv');
        isYouTube = host === 'youtube.com' || host.endsWith('.youtube.com');
        xBroadcast = isXBroadcast(host, segs);

        if (isKick && segs.length === 1 && segs[0].toLowerCase() !== 'video' && hasVideo) {
          live = true;
        }
        if (isTwitch && segs.length === 1 && segs[0].toLowerCase() !== 'videos' && hasVideo) {
          live = true;
        }
        if (xBroadcast && xBroadcastOnAir()) {
          live = true;
        }
        if (path.toLowerCase().includes('/live') || href.toLowerCase().includes('/live')) {
          live = true;
        }
      } catch {
        // ignore URL parse errors
      }

      // YouTube keeps a Live button in every player, hidden on VODs, and the
      // player root always carries ytp-livebadge-color. Neither means on-air.
      // .ytp-live is added only for a livestream, often on a display:none time
      // display. The offline slate can sit in the DOM hidden during that stream.
      function hasClassToken(el, name) {
        const raw = el && el.className;
        const text = typeof raw === 'string' ? raw : (raw && raw.baseVal) || '';
        return String(text).split(/\s+/).indexOf(name) !== -1;
      }

      function cssDisplay(el) {
        if (!el || typeof getComputedStyle !== 'function') return '';
        try {
          const style = getComputedStyle(el);
          return style && style.display ? String(style.display) : '';
        } catch {
          return '';
        }
      }

      function isShown(el) {
        if (!el) return false;
        const display = cssDisplay(el);
        if (display === 'none') return false;
        if (display) return true;
        return el.offsetWidth > 0 || el.offsetHeight > 0;
      }

      function youtubeIsLive() {
        if (document.querySelector('.ytp-live')) return true;

        const badges = document.querySelectorAll('.ytp-live-badge');
        for (let i = 0; i < badges.length; i++) {
          const badge = badges[i];
          if (hasClassToken(badge, 'ytp-live-badge-is-livehead')) return true;
          if (isShown(badge)) return true;
        }

        const dots = document.querySelectorAll('.ytwPlayerTimeDisplayLiveDot');
        for (let i = 0; i < dots.length; i++) {
          if (isShown(dots[i])) return true;
        }
        return false;
      }

      if (youtubeIsLive()) {
        live = true;
      }

      function playerVideo() {
        if (videoOverride && videoOverride.isConnected !== false) return videoOverride;
        const videos = document.querySelectorAll('video');
        let best = null;
        let bestArea = -1;
        for (let i = 0; i < videos.length; i++) {
          const video = videos[i];
          const area = (Number(video.offsetWidth) || 0) * (Number(video.offsetHeight) || 0);
          if (!best || area > bestArea) {
            best = video;
            bestArea = area;
          }
        }
        return best;
      }

      function behindLiveSeconds(video) {
        try {
          const seekable = video && video.seekable;
          if (!seekable || typeof seekable.length !== 'number' || seekable.length < 1 || typeof seekable.end !== 'function') return 0;
          const edge = Number(seekable.end(seekable.length - 1));
          const now = Number(video.currentTime);
          if (!Number.isFinite(edge) || !Number.isFinite(now)) return 0;
          const behind = edge - now;
          if (!Number.isFinite(behind) || behind <= 0) return 0;
          return Math.round(behind * 1000) / 1000;
        } catch {
          return 0;
        }
      }

      const player = playerVideo();
      // A finite DVR window can still be a livestream. Infinite duration is its own signal.
      if (player && player.duration === Infinity && (xBroadcast || isKick || isTwitch || isYouTube)) {
        live = true;
      }
      // A hidden slate is the player template. Only a visible one means offline.
      if (isShown(document.querySelector('.ytp-offline-slate'))) {
        live = false;
      }

      function looksLikeMedia(raw) {
        if (!raw || typeof raw !== 'string') return false;
        if (!/^https:\/\//i.test(raw)) return false;
        const lower = raw.toLowerCase();
        return lower.includes('.m3u8') || lower.includes('.mpd');
      }

      let mediaUrl = '';
      const videos = document.querySelectorAll('video');
      for (let i = 0; i < videos.length && !mediaUrl; i++) {
        const v = videos[i];
        if (looksLikeMedia(v.src)) {
          mediaUrl = v.src;
          break;
        }
        const sources = v.querySelectorAll('source');
        for (let j = 0; j < sources.length; j++) {
          if (looksLikeMedia(sources[j].src)) {
            mediaUrl = sources[j].src;
            break;
          }
        }
      }

      if (!mediaUrl && typeof performance !== 'undefined' && performance.getEntriesByType) {
        const entries = performance.getEntriesByType('resource') || [];
        for (let i = 0; i < entries.length; i++) {
          const name = entries[i] && entries[i].name;
          if (looksLikeMedia(name)) {
            mediaUrl = name;
            break;
          }
        }
      }

      // Signed X playlists expire. Archive the page URL and let yt-dlp refresh it.
      if (xBroadcast) mediaUrl = '';

      const current = player ? Number(player.currentTime) : NaN;
      const duration = player ? Number(player.duration) : NaN;
      return {
        live: Boolean(live),
        title,
        mediaUrl: mediaUrl || '',
        currentTime: Number.isFinite(current) ? current : null,
        duration: Number.isFinite(duration) ? duration : null,
        durationInfinite: Boolean(player && player.duration === Infinity),
        behindLiveSeconds: player ? behindLiveSeconds(player) : 0
      };
    } catch {
      return {
        live: false,
        title: '',
        mediaUrl: '',
        currentTime: null,
        duration: null,
        durationInfinite: false,
        behindLiveSeconds: 0
      };
    }
  }

  function roundSeconds(value) {
    const n = Number(value);
    if (!Number.isFinite(n)) return 0;
    return Math.round(n * 1000) / 1000;
  }

  function formatClockSeconds(value) {
    const total = Math.max(0, Math.floor(Number(value) || 0));
    const h = Math.floor(total / 3600);
    const m = Math.floor((total % 3600) / 60);
    const s = total % 60;
    const ss = String(s).padStart(2, '0');
    if (h > 0) return `${h}:${String(m).padStart(2, '0')}:${ss}`;
    return `${m}:${ss}`;
  }

  // Live windows are anchored on the wall clock. end_seconds is the length of
  // that window, not video.currentTime. VOD start/end are the player clock.
  function markRequestBody(input) {
    const src = input && typeof input === 'object' ? input : {};
    const url = String(src.url || '');
    if (src.live) {
      const marked = Math.floor(Number(src.markedAtUnix));
      return {
        url,
        live: true,
        start_seconds: 0,
        end_seconds: Math.max(0, roundSeconds(src.windowSeconds)),
        marked_at_unix: Number.isFinite(marked) && marked > 0 ? marked : 0,
        behind_live_seconds: Math.max(0, roundSeconds(src.behindLiveSeconds))
      };
    }
    return {
      url,
      live: false,
      start_seconds: Math.max(0, roundSeconds(src.startSeconds)),
      end_seconds: Math.max(0, roundSeconds(src.endSeconds)),
      marked_at_unix: 0,
      behind_live_seconds: 0
    };
  }

  async function postMark({ serverUrl, authToken, body }) {
    return fetchJson(`${serverUrl}/api/extension/marks`, {
      method: 'POST',
      headers: {
        Authorization: `Bearer ${authToken}`,
        'Content-Type': 'application/json'
      },
      body: JSON.stringify(body)
    });
  }

  async function watchStatusStream({ serverUrl, authToken, signal, onStatus }) {
    const res = await fetch(`${serverUrl}/api/extension/status/stream`, {
      method: 'GET',
      headers: {
        Authorization: `Bearer ${authToken}`,
        Accept: 'text/event-stream'
      },
      signal
    });
    if (!res.ok) {
      const text = await res.text();
      throw new Error(`HTTP ${res.status} ${text}`.trim());
    }
    if (!res.body || typeof res.body.getReader !== 'function') return;

    const reader = res.body.getReader();
    const decoder = new TextDecoder();
    let buffer = '';
    while (true) {
      const { value, done } = await reader.read();
      if (done) break;
      buffer += decoder.decode(value, { stream: true });
      let splitAt = buffer.indexOf('\n\n');
      while (splitAt !== -1) {
        const raw = buffer.slice(0, splitAt);
        buffer = buffer.slice(splitAt + 2);
        let data = '';
        const lines = raw.split('\n');
        for (let i = 0; i < lines.length; i++) {
          if (lines[i].startsWith('data:')) data += lines[i].slice(5).trim();
        }
        if (data && typeof onStatus === 'function') {
          try {
            onStatus(JSON.parse(data));
          } catch {
            // ignore a malformed event
          }
        }
        splitAt = buffer.indexOf('\n\n');
      }
    }
  }

  function extensionStorage() {
    const api = typeof browser !== 'undefined' && browser.storage
      ? browser
      : (typeof chrome !== 'undefined' ? chrome : null);
    return api && api.storage ? api : null;
  }

  function storageCall(method, arg) {
    const api = extensionStorage();
    const local = api && api.storage.local;
    if (!local || typeof local[method] !== 'function') return Promise.resolve(method === 'get' ? {} : undefined);
    return Promise.resolve(local[method](arg));
  }

  // Chrome MV3 and Firefox both return a Promise. Sending a second message
  // to install a callback can queue a duplicate archive or mark.
  async function contentRequest(message, failure) {
    const api = extensionStorage();
    if (!api?.runtime?.sendMessage) throw new Error('Log in from Rewind extension settings.');
    const response = await api.runtime.sendMessage(message);
    if (!response?.ok) throw new Error(response?.error || failure);
    return response.data;
  }

  function mountMarkBar() {
    if (typeof document === 'undefined' || !document.documentElement) return;
    const page = typeof window !== 'undefined' ? window : self;
    if (page.__rewindMarkBarController) return;

    const host = document.createElement('div');
    host.setAttribute('data-rewind-marks', '');
    host.style.setProperty('all', 'initial', 'important');
    host.style.setProperty('display', 'block', 'important');
    host.style.setProperty('position', 'relative', 'important');
    host.style.setProperty('z-index', 'auto', 'important');
    host.style.setProperty('max-width', '100%', 'important');
    host.style.setProperty('margin', '12px 0', 'important');
    const shadow = host.attachShadow({ mode: 'open' });
    const style = document.createElement('style');
    style.textContent = [
      ':host{all:initial}',
      '.panel{max-width:100%;color:#fff;font:13px/1.4 system-ui,sans-serif;text-align:left}',
      'details{display:inline-block;max-width:100%;background:#151515;border:1px solid #555}',
      'summary{padding:8px 12px;cursor:pointer;color:#fff;font-weight:650;list-style-position:inside}',
      'summary::-webkit-details-marker{display:none}',
      '.bar{display:grid;grid-template-columns:repeat(2,minmax(0,1fr));gap:6px;padding:12px;width:288px;max-width:100%;box-sizing:border-box;background:#151515;color:#fff}',
      '.bar::before{grid-column:1/-1;content:"Rewind";font-size:15px;font-weight:700;margin-bottom:4px}',
      'button{appearance:none;border:1px solid #666;border-radius:0;background:transparent;color:#fff;font:inherit;font-weight:600;min-height:34px;padding:5px;cursor:pointer}',
      'button:first-of-type{grid-column:1/-1;background:#fff;color:#111;border-color:#fff}',
      'button:hover:not(:disabled){border-color:#fff;background:#333;color:#fff}',
      'button:focus-visible,summary:focus-visible{outline:2px solid #fff;outline-offset:1px}',
      'button:disabled{opacity:.55;cursor:default}',
      '.note{grid-column:1/-1;white-space:normal;overflow-wrap:anywhere;color:#ddd;font-size:12px;max-height:70px;overflow:auto}',
      '.note:empty::after{content:"Mark a start time to choose your own clip."}',
      ':host([data-rewind-player-controls]){display:inline-flex!important;align-items:stretch!important;height:100%!important;margin:0!important;vertical-align:middle!important}',
      ':host([data-rewind-player-controls]) details{position:relative;display:flex;height:100%;align-items:center;background:transparent;border:0}',
      ':host([data-rewind-player-controls]) summary{display:flex;align-items:center;justify-content:center;width:44px;height:100%;min-height:40px;padding:0;font-size:0;list-style:none}',
      ':host([data-rewind-player-controls]) summary::after{content:"";width:22px;height:15px;background:#fff;clip-path:polygon(50% 0,50% 50%,100% 0,100% 100%,50% 50%,50% 100%,0 50%)}',
      ':host([data-rewind-player-controls]) summary:hover,:host([data-rewind-player-controls]) details[open] summary{background:rgba(255,255,255,.14)}',
      ':host([data-rewind-player-controls]) .bar{position:absolute;right:0;bottom:calc(100% + 8px);z-index:1000;max-width:min(80vw,288px);border:1px solid #555;box-shadow:0 8px 24px #0005}'
    ].join('');
    const panel = document.createElement('div');
    panel.className = 'panel';
    const details = document.createElement('details');
    const summary = document.createElement('summary');
    summary.textContent = 'Rewind clips and archive';
    summary.setAttribute('aria-label', 'Rewind clips and archive');
    summary.setAttribute('title', 'Rewind clips and archive');
    const bar = document.createElement('div');
    bar.className = 'bar';
    bar.setAttribute('role', 'region');
    bar.setAttribute('aria-label', 'Rewind clips and archive');
    const note = document.createElement('span');
    note.className = 'note';
    note.setAttribute('role', 'status');
    const markButtons = [];

    function addButton(label, onClick, opts) {
      const button = document.createElement('button');
      button.type = 'button';
      button.textContent = label;
      button.addEventListener('click', onClick);
      bar.appendChild(button);
      if (!opts || !opts.keepDuringAds) markButtons.push(button);
      return button;
    }

    function menuKeydown(event) {
      event.stopPropagation();
      if (event.key === 'Escape' && details.open) {
        event.preventDefault();
        details.open = false;
        summary.focus();
      }
    }
    function closeMenuOutside(event) {
      if (details.open && !event.composedPath?.().includes(host)) details.open = false;
    }
    host.addEventListener('click', (event) => event.stopPropagation());

    function updateButtonAvailability() {
      const player = document.querySelector('#movie_player');
      const className = String(player && player.className || '');
      const adShowing = className.split(/\s+/).includes('ad-showing') || Boolean(document.querySelector('.ytp-ad-player-overlay, .ytp-ad-preview-container'));
      for (const button of markButtons) {
        button.disabled = adShowing || state.busy > 0;
        if (adShowing) button.setAttribute('aria-label', `${button.textContent} unavailable during ads`);
        else button.removeAttribute('aria-label');
      }
    }

    const state = { in: null, out: null, requestGen: 0, retrying: false, busy: 0, pageUrl: '', video: null, mounted: false, retryCount: 0 };

    function setNote(text) {
      note.textContent = text || '';
      if (text) note.title = text;
      else note.removeAttribute('title');
    }

    function behindText(behind) {
      const n = Number(behind) || 0;
      if (n <= 0) return '';
      const shown = n >= 10 ? String(Math.round(n)) : String(Math.round(n * 10) / 10);
      return ` · ${shown}s behind`;
    }

    function wallClock(unix) {
      try {
        return new Date(unix * 1000).toLocaleTimeString([], { hour: 'numeric', minute: '2-digit', second: '2-digit' });
      } catch {
        return String(unix);
      }
    }

    function snap() {
      return inspectPageLive(state.video);
    }

    function isLive(reading) {
      return Boolean(reading && (reading.live || reading.durationInfinite));
    }

    function vodReady(reading) {
      return Boolean(reading) && !isLive(reading) && Number.isFinite(reading.duration) && reading.duration > 0 && Number.isFinite(reading.currentTime);
    }

    async function readMap() {
      const stored = await storageCall('get', MARKS_STORAGE_KEY);
      const map = stored && stored[MARKS_STORAGE_KEY];
      return map && typeof map === 'object' ? map : {};
    }

    async function writeMap(map) {
      await storageCall('set', { [MARKS_STORAGE_KEY]: map });
    }

    function waitingText(label, data) {
      const through = Number(data?.playable_through ?? NaN);
      const tail = Number.isFinite(through) ? ` · available through ${formatClockSeconds(through)}` : '';
      const reason = data && data.reason ? String(data.reason) : '';
      const text = `${label} · Waiting for the video${tail}`;
      return reason ? `${text} · ${reason}` : text;
    }

    async function remember(url, record, expectedBody, revision) {
      const api = extensionStorage();
      if (api?.runtime?.sendMessage) {
        const result = await api.runtime.sendMessage({ type: 'marks:update', url, record, expectedBody, revision });
        if (!result?.ok) throw new Error(result?.error || 'Could not update pending mark');
        return result.record;
      }
      const stored = await storageCall('get', [MARKS_STORAGE_KEY, MARKS_TOMBSTONES_KEY]);
      const map = stored?.[MARKS_STORAGE_KEY] && typeof stored[MARKS_STORAGE_KEY] === 'object' ? stored[MARKS_STORAGE_KEY] : {};
      const tombstones = stored?.[MARKS_TOMBSTONES_KEY] && typeof stored[MARKS_TOMBSTONES_KEY] === 'object' ? stored[MARKS_TOMBSTONES_KEY] : {};
      if (record) {
        const incomingRevision = Number(record.revision || 0);
        if (incomingRevision > Number(tombstones[url] || 0) && incomingRevision >= Number(map[url]?.revision || 0)) map[url] = record;
      } else {
        const current = map[url];
        const sameBody = !expectedBody || JSON.stringify(current?.body) === JSON.stringify(expectedBody);
        if ((!current || sameBody) && Number(revision || 0) >= Number(current?.revision || 0)) delete map[url];
        tombstones[url] = Math.max(Number(tombstones[url] || 0), Number(revision || 0));
      }
      await storageCall('set', { [MARKS_STORAGE_KEY]: map, [MARKS_TOMBSTONES_KEY]: tombstones });
      return map[url] || null;
    }

    function postBody(body) {
      return contentRequest({type: 'marks:post', body}, 'Could not save this mark');
    }

    async function handleResponse(gen, url, body, label, data, revision) {
      const current = gen === state.requestGen;
      if (data && data.status === 'clip') {
        await remember(url, null, body, revision);
        if (gen === state.requestGen) {
          const start = Number(data.start_seconds);
          const end = Number(data.end_seconds);
          const range = Number.isFinite(start) && Number.isFinite(end)
            ? ` ${formatClockSeconds(start)}–${formatClockSeconds(end)}`
            : '';
          setNote(`Clip saved${range}`);
        }
        return;
      }
      if (!current) return;
      const waiting = data && data.status === 'waiting';
      const saved = await remember(url, {
        status: 'waiting',
        body,
        label,
        revision,
        playable_through: waiting ? data.playable_through : null,
        reason: waiting ? (data.reason || '') : 'Could not save this mark'
      });
      if (!saved || Number(saved.revision || 0) !== Number(revision || 0) || JSON.stringify(saved.body) !== JSON.stringify(body)) return;
      if (waiting) setNote(waitingText(label, data));
      else setNote(`${label} · Could not save this mark`);
    }

    async function submit(body, label) {
      const gen = ++state.requestGen;
      const revision = Date.now() * 1000 + (gen % 1000);
      state.busy += 1;
      updateButtonAvailability();
      setNote('Saving clip…');
      const url = String(body.url || location.href);
      try {
        const data = await postBody(body);
        await handleResponse(gen, url, body, label, data, revision);
        if (gen === state.requestGen && (data?.status === 'clip' || data?.status === 'waiting')) {
          clearMark();
        }
      } catch (e) {
        if (gen !== state.requestGen) return;
        const saved = await remember(url, {
          status: 'waiting',
          body,
          label,
          revision,
          playable_through: null,
          reason: String(e?.message ?? e)
        });
        if (!saved || Number(saved.revision || 0) !== Number(revision || 0) || JSON.stringify(saved.body) !== JSON.stringify(body)) return;
        setNote(`${label} · ${String(e?.message ?? e)}`);
      } finally {
        state.busy -= 1;
        updateButtonAvailability();
      }
    }

    function livePoint(reading) {
      return {
        markedAtUnix: Math.floor(Date.now() / 1000),
        behind: Math.max(0, Number(reading && reading.behindLiveSeconds) || 0)
      };
    }

    function contentAt(point) {
      return point.markedAtUnix - point.behind;
    }

    function submitLiveRange(start, end, label) {
      let from = start;
      let to = end;
      let span = contentAt(to) - contentAt(from);
      if (span < 0) {
        const swap = from;
        from = to;
        to = swap;
        span = -span;
      }
      if (span <= 0) {
        setNote('Move to a different time, then save the clip.');
        return;
      }
      submit(markRequestBody({
        url: location.href,
        live: true,
        windowSeconds: span,
        markedAtUnix: to.markedAtUnix,
        behindLiveSeconds: to.behind
      }), label);
    }

    function submitVodRange(start, end, label) {
      let from = start;
      let to = end;
      if (to < from) {
        const swap = from;
        from = to;
        to = swap;
      }
      if (to <= from) {
        setNote('Move to a different time, then save the clip.');
        return;
      }
      submit(markRequestBody({
        url: location.href,
        live: false,
        startSeconds: from,
        endSeconds: to
      }), label);
    }

    function onMarkIn() {
      state.requestGen++;
      const reading = snap();
      if (isLive(reading)) {
        state.in = livePoint(reading);
        state.out = null;
        setNote(`Start marked at ${wallClock(state.in.markedAtUnix)}${behindText(state.in.behind)}`);
        return;
      }
      if (!vodReady(reading)) {
        setNote('No video time yet');
        return;
      }
      state.in = reading.currentTime;
      state.out = null;
      setNote(`Start marked at ${formatClockSeconds(state.in)}`);
    }

    function onMarkOut() {
      const reading = snap();
      if (isLive(reading)) {
        if (!state.in || typeof state.in !== 'object') {
          setNote('Mark a start time first');
          return;
        }
        state.out = livePoint(reading);
        const label = `${wallClock(state.in.markedAtUnix)}–${wallClock(state.out.markedAtUnix)}${behindText(state.out.behind)}`;
        setNote(label);
        submitLiveRange(state.in, state.out, label);
        return;
      }
      if (!vodReady(reading)) {
        setNote('No video time yet');
        return;
      }
      if (!Number.isFinite(state.in)) {
        setNote('Mark a start time first');
        return;
      }
      state.out = reading.currentTime;
      const label = `${formatClockSeconds(state.in)}–${formatClockSeconds(state.out)}`;
      setNote(label);
      submitVodRange(state.in, state.out, label);
    }

    function onSaveLast() {
      const reading = snap();
      if (isLive(reading)) {
        const point = livePoint(reading);
        const label = `Last 30s${behindText(point.behind)}`;
        setNote(label);
        submit(markRequestBody({
          url: location.href,
          live: true,
          windowSeconds: 30,
          markedAtUnix: point.markedAtUnix,
          behindLiveSeconds: point.behind
        }), label);
        return;
      }
      if (!vodReady(reading)) {
        setNote('No video time yet');
        return;
      }
      const end = reading.currentTime;
      const start = Math.max(0, end - 30);
      if (end <= 0) {
        setNote('No video time yet');
        return;
      }
      const label = `Last 30s · ${formatClockSeconds(start)}–${formatClockSeconds(end)}`;
      setNote(label);
      submit(markRequestBody({
        url: location.href,
        live: false,
        startSeconds: start,
        endSeconds: end
      }), label);
    }

    async function onArchive() {
      if (archiveButton.disabled) return;
      const pageUrl = String(location.href || '');
      const url = canonicalVideoUrl(pageUrl, pageUrl) || pageUrl;
      if (!url) {
        setNote('No video to archive');
        return;
      }
      archiveButton.disabled = true;
      const video = state.video;
      setNote('Archiving…');
      try {
        const data = await sendArchive(url);
        if (location.href !== pageUrl || state.video !== video) return;
        archiveButton.textContent = 'Queued';
        setNote(data?.reused ? 'Already queued in Rewind.' : 'View progress in Rewind Downloads.');
      } catch (error) {
        if (location.href !== pageUrl || state.video !== video) return;
        archiveButton.disabled = false;
        setNote(String(error && error.message || error));
      }
    }

    // A clip can start at zero. Only null means there is no mark.
    const clipButton = addButton('Clip last 30s', () => {
      if (state.in === null) onSaveLast();
      else onMarkOut();
    });
    const markButton = addButton('Mark start', () => {
      if (state.in !== null) {
        clearMark();
        setNote('');
        return;
      }
      onMarkIn();
      if (state.in !== null) {
        clipButton.textContent = 'Save clip';
        markButton.textContent = 'Clear mark';
        clipButton.focus();
      }
    });
    function clearMark() {
      state.in = state.out = null;
      clipButton.textContent = 'Clip last 30s';
      markButton.textContent = 'Mark start';
    }

    const archiveButton = addButton('Archive', onArchive, { keepDuringAds: true });
    bar.appendChild(note);
    shadow.appendChild(style);
    details.appendChild(summary);
    details.appendChild(bar);
    panel.appendChild(details);
    shadow.appendChild(panel);

    async function retryWaiting() {
      if (state.retrying || state.busy > 0) return;
      state.retrying = true;
      let hadPending = false;
      try {
        const url = location.href;
        const map = await readMap();
        const mark = map[url];
        if (!mark || mark.status !== 'waiting' || !mark.body) return;
        hadPending = true;
        const gen = state.requestGen;
        const revision = Number(mark.revision || (Date.now() * 1000 + (gen % 1000)));
        const data = await postBody(mark.body);
        await handleResponse(gen, url, mark.body, mark.label || 'Marked', data, revision);
      } catch {
        // The bar stays on the last note. The next pass tries again.
      } finally {
        state.retrying = false;
        if (hadPending) scheduleRetry();
      }
    }

    const api = extensionStorage();
    function onStorageChange(changes, area) {
      if (!state.mounted || area !== 'local' || !changes || !changes[MARKS_STORAGE_KEY]) return;
      const change = changes[MARKS_STORAGE_KEY];
      const prev = (change.oldValue && change.oldValue[location.href]) || null;
      const next = (change.newValue && change.newValue[location.href]) || null;
      if (prev && prev.status === 'waiting' && !next) {
        if (!/Clip saved/.test(note.textContent || '')) setNote('Clip saved');
        return;
      }
      if (next && next.status === 'waiting') setNote(waitingText(next.label || 'Marked', next));
      if (next && next.status === 'waiting') scheduleRetry();
    }

    function supportedRoute() {
      let url;
      try { url = new URL(location.href); } catch { return ''; }
      const hostName = String(url.hostname || '').toLowerCase();
      const segments = url.pathname.split('/').filter(Boolean).map((segment) => segment.toLowerCase());
      const youtube = hostName === 'youtube.com' || hostName.endsWith('.youtube.com');
      const kick = hostName === 'kick.com' || hostName.endsWith('.kick.com');
      const twitch = hostName === 'twitch.tv' || hostName.endsWith('.twitch.tv');
      const xBroadcast = (hostName === 'x.com' || hostName === 'twitter.com') && /^\/i\/broadcasts\//.test(url.pathname);
      if (youtube) return url.pathname === '/watch' && Boolean(url.searchParams.get('v')) ? 'youtube' : '';
      const directories = new Set(['directory', 'categories', 'category', 'clips', 'search', 'settings', 'videos', 'video', 'discover', 'feed']);
      if (kick && ((segments.length === 1 && !directories.has(segments[0])) || (segments[0] === 'video' && segments.length >= 2))) return 'kick';
      if (twitch && ((segments.length === 1 && !directories.has(segments[0])) || (segments[0] === 'videos' && segments.length === 2 && /^\d+$/.test(segments[1])))) return 'twitch';
      if (xBroadcast) return 'x';
      return '';
    }

    function watchPageTarget() {
      const route = supportedRoute();
      if (!route) return null;
      const isYouTube = route === 'youtube';
      const video = isYouTube
        ? (document.querySelector('#movie_player video') || document.querySelector('ytd-player video') || document.querySelector('#player video'))
        : (document.querySelector('.video-player video, .video-player__container video, .player-video video, .player-container video, #player video') || document.querySelector('video'));
      if (!video || video.isConnected === false || !Number.isFinite(Number(video.currentTime))) return null;
      const ready = Number(video.readyState) >= 1;
      const hasSource = Boolean(video.currentSrc || video.src || video.querySelector?.('source[src]'));
      if (!ready || !hasSource) return null;
      if (isYouTube) {
        const controls = document.querySelector('#movie_player .ytp-right-controls');
      if (controls) return { video, parent: controls, before: controls.firstChild === host ? host.nextSibling : controls.firstChild, playerControls: true };
        return null;
      }
      // Preserve live marking on the other supported hosts, but keep the
      // controls in normal flow after the player instead of over its chrome.
      const player = video.closest?.('.video-player, .video-player__container, .player-video, .player-container, #player') || video.parentElement;
      if (!player || !player.parentNode) return null;
      return { video, parent: player.parentNode, before: player.nextSibling === host ? host.nextSibling : player.nextSibling };
    }

    function resetPageState() {
      archiveButton.disabled = false;
      archiveButton.textContent = 'Archive';
      clearMark();
      state.requestGen++;
      setNote('');
    }

    function unmount() {
      if (host.parentNode) host.parentNode.removeChild(host);
      host.removeEventListener('keydown', menuKeydown);
      document.removeEventListener('click', closeMenuOutside);
      if (state.mounted && api?.storage?.onChanged?.removeListener) api.storage.onChanged.removeListener(onStorageChange);
      if (state.video) {
        state.video.removeEventListener?.('loadedmetadata', scheduleSync);
        state.video.removeEventListener?.('canplay', scheduleSync);
        state.video.removeEventListener?.('emptied', scheduleSync);
      }
      if (retryTimer) page.clearTimeout(retryTimer);
      retryTimer = 0;
      state.mounted = false;
      state.video = null;
      state.retryCount = 0;
      details.open = false;
      resetPageState();
    }

    function syncPage() {
      const nextURL = String(location.href);
      if (nextURL !== state.pageUrl) {
        state.pageUrl = nextURL;
        unmount();
      }
      const target = watchPageTarget();
      if (!target) {
        if (state.mounted) unmount();
        return;
      }
      if (state.video !== target.video) {
        if (state.video) {
          state.video.removeEventListener?.('loadedmetadata', scheduleSync);
          state.video.removeEventListener?.('canplay', scheduleSync);
          state.video.removeEventListener?.('emptied', scheduleSync);
          resetPageState();
        }
        state.video = target.video;
        state.video.addEventListener?.('loadedmetadata', scheduleSync);
        state.video.addEventListener?.('canplay', scheduleSync);
        state.video.addEventListener?.('emptied', scheduleSync);
      }
      if (host.parentNode !== target.parent || host.nextSibling !== target.before) {
        target.parent.insertBefore(host, target.before);
      }
      if (target.playerControls) host.setAttribute('data-rewind-player-controls', '');
      else host.removeAttribute('data-rewind-player-controls');
      if (!state.mounted) {
        state.mounted = true;
        host.addEventListener('keydown', menuKeydown);
        document.addEventListener('click', closeMenuOutside);
        state.retryCount = 0;
        if (api?.storage?.onChanged?.addListener) api.storage.onChanged.addListener(onStorageChange);
        retryWaiting();
      }
      updateButtonAvailability();
    }

    let retryTimer = 0;
    let observer = null;
    let classObserver = null;
    let observedRoot = null;
    let syncTimer = 0;
    let shellTimer = 0;
    let shellAttempts = 0;
    let mediaListening = false;
    function scheduleRetry() {
      if (!state.mounted || suspended || retryTimer || document.visibilityState === 'hidden') return;
      const delay = Math.min(60000, 4000 * (2 ** Math.min(state.retryCount, 4)));
      state.retryCount++;
      retryTimer = page.setTimeout(() => {
        retryTimer = 0;
        if (state.mounted && !suspended && document.visibilityState !== 'hidden') retryWaiting();
      }, delay);
    }

    function routeNeedsObserver() {
      return Boolean(supportedRoute());
    }

    function disconnectObservers() {
      observer?.disconnect();
      observer = null;
      classObserver?.disconnect();
      classObserver = null;
      observedRoot = null;
    }

    function nodeMayHoldPlayer(node) {
      if (!node || node.nodeType !== 1) return false;
      if (node.matches?.('video, .ytp-right-controls, #movie_player, .video-player, .video-player__container, .player-video, .player-container, #player')) return true;
      const className = typeof node.className === 'string' ? node.className : '';
      if (/video|player|ytp-right-controls/i.test(`${node.localName || ''} ${node.id || ''} ${className}`)) return true;
      return (node.childElementCount || 0) > 8;
    }

    function listHoldsPlayer(nodes) {
      for (const node of nodes || []) {
        if (!nodeMayHoldPlayer(node)) continue;
        if (node.matches?.('video, .ytp-right-controls, #movie_player, .video-player, .video-player__container, .player-video, .player-container, #player')) return true;
        if (node.querySelector?.('video, .ytp-right-controls, .video-player, .video-player__container, .player-video, .player-container, #player')) return true;
      }
      return false;
    }

    function playerRecordsMatter(records) {
      if (!records || !records.length) return false;
      for (const record of records) {
        if (record.type === 'attributes') return record.target?.id === 'movie_player';
        if (record.type !== 'childList') continue;
        if (listHoldsPlayer(record.addedNodes) || listHoldsPlayer(record.removedNodes)) return true;
      }
      return false;
    }

    function clearShellTimer() {
      if (shellTimer) page.clearTimeout(shellTimer);
      shellTimer = 0;
    }

    // Kick and Twitch rewrite chat constantly. A document observer would run
    // on every message. A few delayed checks cover a player that appears late.
    function scheduleShellCheck() {
      if (shellTimer || suspended || state.mounted || shellAttempts >= 4) return;
      if (document.visibilityState === 'hidden' || supportedRoute() === 'youtube' || !routeNeedsObserver()) return;
      const delay = Math.min(8000, 1000 * (2 ** shellAttempts));
      shellAttempts += 1;
      shellTimer = page.setTimeout(() => {
        shellTimer = 0;
        if (suspended || document.visibilityState === 'hidden' || !routeNeedsObserver() || state.mounted) return;
        syncPage();
        if (!state.mounted) scheduleShellCheck();
      }, delay);
    }

    function setMediaListening(on) {
      if (on === mediaListening) return;
      mediaListening = on;
      const method = on ? 'addEventListener' : 'removeEventListener';
      document[method]?.('loadedmetadata', mediaReady, true);
      document[method]?.('canplay', mediaReady, true);
    }

    function observeCurrentRoute() {
      if (!routeNeedsObserver()) {
        disconnectObservers();
        setMediaListening(false);
        clearShellTimer();
        return;
      }
      setMediaListening(true);
      if (supportedRoute() !== 'youtube') {
        disconnectObservers();
        if (!state.mounted) scheduleShellCheck();
        return;
      }
      if (typeof page.MutationObserver !== 'function') return;
      const player = document.querySelector('#movie_player');
      const playerShell = document.querySelector('ytd-player');
      const rootNode = player || playerShell || document.querySelector('ytd-watch-flexy') || document.querySelector('ytd-page-manager') || document.documentElement;
      if (rootNode === observedRoot && observer) return;
      observer?.disconnect();
      classObserver?.disconnect();
      classObserver = null;
      observer = new page.MutationObserver((records) => {
        if (playerRecordsMatter(records)) scheduleSync();
      });
      if (player) {
        // A second observe() on the same node replaces the first options.
        // Keep child changes here. Watch ad class only on the player element.
        observer.observe(player, { childList: true, subtree: true });
        classObserver = new page.MutationObserver(() => scheduleSync());
        classObserver.observe(player, { attributes: true, attributeFilter: ['class'] });
      } else if (playerShell) {
        observer.observe(playerShell, { childList: true, subtree: true });
      } else {
        observer.observe(rootNode, { childList: true });
      }
      observedRoot = rootNode;
    }

    function scheduleSync() {
      if (suspended || syncTimer) return;
      syncTimer = page.setTimeout(() => {
        syncTimer = 0;
        syncPage();
        observeCurrentRoute();
      }, 100);
    }

    function routeChanged() {
      if (suspended) return;
      shellAttempts = 0;
      clearShellTimer();
      syncPage();
      observeCurrentRoute();
    }

    function pageHide() {
      suspended = true;
      if (syncTimer) page.clearTimeout(syncTimer);
      syncTimer = 0;
      if (retryTimer) page.clearTimeout(retryTimer);
      retryTimer = 0;
      clearShellTimer();
      disconnectObservers();
      setMediaListening(false);
      unmount();
    }

    function pageShow() {
      suspended = false;
      routeChanged();
    }

    function destroy() {
      pageHide();
      if (syncTimer) page.clearTimeout(syncTimer);
      syncTimer = 0;
      document.removeEventListener?.('yt-navigate-finish', routeChanged);
      document.removeEventListener?.('yt-page-data-updated', routeChanged);
      page.removeEventListener?.('popstate', routeChanged);
      page.removeEventListener?.('hashchange', routeChanged);
      page.removeEventListener?.('yt-navigate-finish', routeChanged);
      page.removeEventListener?.('pagehide', pageHide);
      page.removeEventListener?.('pageshow', pageShow);
      document.removeEventListener?.('loadedmetadata', mediaReady, true);
      document.removeEventListener?.('canplay', mediaReady, true);
      document.removeEventListener?.('visibilitychange', visibilityChanged);
      page.navigation?.removeEventListener?.('currententrychange', routeChanged);
      if (page.__rewindMarkBarController?.destroy === destroy) delete page.__rewindMarkBarController;
    }

    function mediaReady(event) {
      if (!routeNeedsObserver()) return;
      const video = event && event.target;
      if (supportedRoute() === 'youtube' && video && String(video.tagName || '').toUpperCase() === 'VIDEO' && !video.closest?.('#movie_player, ytd-player')) return;
      scheduleSync();
    }

    function visibilityChanged() {
      if (document.visibilityState === 'hidden') {
        if (retryTimer) page.clearTimeout(retryTimer);
        retryTimer = 0;
        clearShellTimer();
      } else if (state.mounted) {
        retryWaiting();
      } else {
        shellAttempts = 0;
        scheduleShellCheck();
      }
    }

    state.pageUrl = String(location.href);
    let suspended = false;
    syncPage();
    observeCurrentRoute();
    document.addEventListener?.('yt-navigate-finish', routeChanged);
    document.addEventListener?.('yt-page-data-updated', routeChanged);
    document.addEventListener?.('visibilitychange', visibilityChanged);
    page.addEventListener?.('popstate', routeChanged);
    page.addEventListener?.('hashchange', routeChanged);
    page.addEventListener?.('yt-navigate-finish', routeChanged);
    page.addEventListener?.('pagehide', pageHide);
    page.addEventListener?.('pageshow', pageShow);
    // Navigation API covers same-document SPA history updates where available.
    // YouTube also watches the player element. Other hosts use media events.
    page.navigation?.addEventListener?.('currententrychange', routeChanged);
    page.__rewindMarkBarController = { host, destroy };
  }

  async function uploadCookiesContent({ serverUrl, authToken, cookiesContent }) {
    return fetchJson(`${serverUrl}/api/extension/cookies`, {
      method: 'POST',
      headers: {
        Authorization: `Bearer ${authToken}`,
        'Content-Type': 'application/json'
      },
      body: JSON.stringify({ cookies_content: cookiesContent })
    });
  }

  async function logout({ serverUrl, authToken }) {
    try {
      await fetchJson(`${serverUrl}/api/extension/logout`, {
        method: 'POST',
        headers: {
          Authorization: `Bearer ${authToken}`
        }
      });
    } catch {
      // best-effort
    }
  }

  function siteKeyFromUrl(raw) {
    if (!raw) return '';
    let u;
    try {
      u = new URL(raw);
    } catch {
      return '';
    }
    if (u.protocol !== 'http:' && u.protocol !== 'https:') return '';
    const host = String(u.hostname || '').toLowerCase();
    if (!host) return '';
    if (host === 'localhost') return host;

    // IPs
    if (/^\d{1,3}(?:\.\d{1,3}){3}$/.test(host) || host.includes(':')) {
      return host;
    }

    const parts = host.split('.').filter(Boolean);
    if (parts.length <= 2) return host;

    const last2 = parts.slice(-2).join('.');
    const multipart = new Set([
      'co.uk', 'org.uk', 'gov.uk', 'ac.uk',
      'com.au', 'net.au', 'org.au',
      'co.jp', 'ne.jp',
      'co.kr', 'ne.kr',
      'com.br', 'com.mx',
      'com.cn', 'com.tw'
    ]);

    if (multipart.has(last2) && parts.length >= 3) {
      return parts.slice(-3).join('.');
    }

    return last2;
  }

  function originsForSiteKey(siteKey) {
    if (
      siteKey === 'localhost' ||
      /^\d{1,3}(?:\.\d{1,3}){3}$/.test(siteKey) ||
      siteKey.includes(':')
    ) {
      return [`http://${siteKey}/*`, `https://${siteKey}/*`];
    }

    return [
      `http://${siteKey}/*`,
      `https://${siteKey}/*`,
      `http://*.${siteKey}/*`,
      `https://*.${siteKey}/*`
    ];
  }

  function cookiesToNetscape(cookies) {
    if (!Array.isArray(cookies) || cookies.length === 0) return '';

    const header = ['# Netscape HTTP Cookie File', '# This file was generated by Rewind extension', ''];

    const lines = [];
    for (const c of cookies) {
      const domain = sanitizeNetscapeField(String(c.domain ?? ''));
      if (!domain) continue;
      const flag = domain.startsWith('.') ? 'TRUE' : 'FALSE';
      const path = sanitizeNetscapeField(String(c.path ?? '/'));
      const secure = c.secure ? 'TRUE' : 'FALSE';
      const exp = Number.isFinite(c.expirationDate) ? Math.floor(c.expirationDate) : 0;
      const name = sanitizeNetscapeField(String(c.name ?? ''));
      const value = sanitizeNetscapeField(String(c.value ?? ''));
      if (!name) continue;
      lines.push([domain, flag, path, secure, String(exp), name, value].join('\t'));
    }

    if (lines.length === 0) return '';
    return header.concat(lines).join('\n');
  }

  function sanitizeNetscapeField(value) {
    return String(value).replace(/[\t\r\n]/g, ' ');
  }

  async function ensureStatusAlarm(adapter) {
    await adapter.alarmsEnsure({ name: ALARM_NAME, periodMinutes: DEFAULT_POLL_MINUTES });
  }

  async function updateBadge(adapter) {
    try {
      const { serverUrl, authToken } = await adapter.storageGet([STORAGE_KEYS.serverUrl, STORAGE_KEYS.authToken]);

      if (!serverUrl) {
        await adapter.badgeSet({ color: '#6B7280', text: '' });
        return;
      }

      if (!authToken) {
        await adapter.badgeSet({ color: '#DC2626', text: '' });
        return;
      }

      const data = await getStatus({ serverUrl, authToken });
      const running = Number(data?.running_jobs ?? 0);

      if (data?.authenticated) {
        await adapter.badgeSet({ color: '#171717', text: running > 0 ? String(running) : '✓' });
        return;
      }

      await adapter.badgeSet({ color: '#DC2626', text: '' });
    } catch {
      await adapter.badgeSet({ color: '#DC2626', text: '!' });
    }
  }

  function canonicalVideoUrl(href, pageUrl) {
    let base = 'https://www.youtube.com/';
    try {
      const page = new URL(String(pageUrl || ''));
      if (page.protocol === 'http:' || page.protocol === 'https:') base = page.href;
    } catch {
      // Relative video links still resolve against YouTube.
    }
    let video;
    try {
      video = new URL(String(href || ''), base);
    } catch {
      return '';
    }
    const host = video.hostname.toLowerCase().replace(/^www\./, '');
    const youtube = host === 'youtube.com' || host.endsWith('.youtube.com') || host === 'youtube-nocookie.com';
    const idPattern = /^[A-Za-z0-9_-]{11}$/;
    if (host === 'youtu.be') {
      const id = video.pathname.split('/').filter(Boolean)[0] || '';
      return idPattern.test(id) ? `https://www.youtube.com/watch?v=${id}` : '';
    }
    if (!youtube) return '';
    if (video.pathname === '/watch') {
      const id = video.searchParams.get('v') || '';
      return idPattern.test(id) ? `https://www.youtube.com/watch?v=${id}` : '';
    }
    const shorts = video.pathname.match(/^\/shorts\/([A-Za-z0-9_-]{11})\/?$/);
    return shorts ? `https://www.youtube.com/shorts/${shorts[1]}` : '';
  }

  function sendArchive(url) {
    return contentRequest({type: 'archive:url', url}, 'Could not archive this video');
  }

  const HOVER_CARD_SELECTOR = [
    'ytd-rich-item-renderer',
    'ytd-video-renderer',
    'ytd-grid-video-renderer',
    'ytd-compact-video-renderer',
    'ytd-playlist-video-renderer',
    'yt-lockup-view-model',
    'ytd-reel-item-renderer'
  ].join(',');
  const HOVER_AD_SELECTOR = 'ytd-ad-slot-renderer, ytd-display-ad-renderer, ytd-promoted-sparkles-web-renderer, ytd-in-feed-ad-layout-renderer, ytd-banner-promo-renderer';
  const HOVER_PREVIEW_SELECTOR = 'ytd-video-preview, #video-preview, #inline-preview-player, yt-inline-player-view-model, yt-thumbnail-hover-overlay-view-model';
  const HOVER_CONTROL_SELECTOR = [
    'button.ytp-mute-button',
    'button.ytp-subtitles-button',
    'button[aria-label*="Mute" i]',
    'button[aria-label*="Unmute" i]',
    'button[aria-label*="caption" i]',
    'button[aria-label*="Subtitle" i]',
    '[role="button"][aria-label*="Mute" i]',
    '[role="button"][aria-label*="Unmute" i]',
    '[role="button"][aria-label*="caption" i]',
    '[role="button"][aria-label*="Subtitle" i]'
  ].join(',');
  const HOVER_ARCHIVE_ICON = '<svg viewBox="0 0 24 24" width="20" height="20" aria-hidden="true"><path fill="currentColor" d="M4 4h16v4H4V4zm1 6h14v10H5V10zm2 2v6h10v-6H7z"/></svg>';
  const HOVER_QUEUED_ICON = '<svg viewBox="0 0 24 24" width="20" height="20" aria-hidden="true"><path fill="currentColor" d="M9 16.2 4.8 12l-1.4 1.4L9 19 21 7l-1.4-1.4z"/></svg>';

  function mountThumbnailArchive() {
    const page = typeof window !== 'undefined' ? window : self;
    if (!page || page.__rewindThumbnailArchive || typeof document === 'undefined') return;
    if (!onYouTubePage()) return;

    let activeCard = null;
    let hoverButton = null;
    let hoverObserver = null;
    const retries = [];

    function overlaps(a, b) {
      const ra = a.getBoundingClientRect();
      const rb = b.getBoundingClientRect();
      return ra.width > 0 && rb.width > 0 && ra.left < rb.right && ra.right > rb.left && ra.top < rb.bottom && ra.bottom > rb.top;
    }

    function controlsIn(root) {
      if (!root?.querySelectorAll) return [];
      const found = [...root.querySelectorAll(HOVER_CONTROL_SELECTOR)];
      for (const host of root.querySelectorAll('yt-thumbnail-hover-overlay-view-model, yt-thumbnail-hover-overlay-toggle-actions-view-model, yt-inline-player-view-model, ytd-video-preview')) {
        if (host.shadowRoot) found.push(...host.shadowRoot.querySelectorAll(HOVER_CONTROL_SELECTOR));
      }
      return found.filter((el) => {
        if (el.closest('#movie_player') || el.hasAttribute('data-rewind-hover-archive')) return false;
        const rect = el.getBoundingClientRect();
        return rect.width > 0 && rect.height > 0;
      });
    }

    function stackParent(controls) {
      if (!controls.length) return null;
      const parent = controls[controls.length - 1].parentElement;
      if (!parent || parent.closest?.('#movie_player')) return null;
      for (const el of controls) {
        if (el.parentElement !== parent) return null;
      }
      let buttons = 0;
      const children = parent.children || [];
      for (let i = 0; i < children.length; i++) {
        const child = children[i];
        if (child.matches?.('button, [role="button"]')) buttons += 1;
        if (buttons > 6) return null;
      }
      return parent;
    }

    function findStack(card) {
      const local = stackParent(controlsIn(card));
      if (local) return local;
      const previews = document.querySelectorAll(HOVER_PREVIEW_SELECTOR);
      for (let i = 0; i < previews.length; i++) {
        const preview = previews[i];
        if (preview === card || card.contains(preview) || preview.closest?.('#movie_player')) continue;
        if (!overlaps(card, preview)) continue;
        const stack = stackParent(controlsIn(preview));
        if (stack) return stack;
      }
      return null;
    }

    function urlFrom(root) {
      if (!root?.querySelectorAll) return '';
      for (const link of root.querySelectorAll('a[href]')) {
        const url = canonicalVideoUrl(link.getAttribute('href') || '', location.href);
        if (url) return url;
      }
      return '';
    }

    function copyControlBox(button, sample) {
      const style = getComputedStyle(sample);
      button.style.boxSizing = 'border-box';
      button.style.width = style.width;
      button.style.height = style.height;
      button.style.borderRadius = style.borderRadius && style.borderRadius !== '0px' ? style.borderRadius : '50%';
      button.style.background = style.backgroundColor && style.backgroundColor !== 'rgba(0, 0, 0, 0)' ? style.backgroundColor : 'rgba(0, 0, 0, .65)';
      button.style.color = '#fff';
      button.style.border = '0';
      button.style.padding = '0';
      button.style.margin = '0';
      button.style.display = 'inline-flex';
      button.style.alignItems = 'center';
      button.style.justifyContent = 'center';
      button.style.cursor = 'pointer';
      button.style.flex = '0 0 auto';
      button.style.pointerEvents = 'auto';
    }

    function placeButton(parent, card) {
      const existing = [...parent.children].find((el) => el.hasAttribute?.('data-rewind-hover-archive'));
      if (existing) {
        hoverButton = existing;
        return existing;
      }
      const buttonEl = document.createElement('button');
      buttonEl.type = 'button';
      buttonEl.setAttribute('data-rewind-hover-archive', '');
      buttonEl.setAttribute('aria-label', 'Archive with Rewind');
      buttonEl.title = 'Archive with Rewind';
      buttonEl.innerHTML = HOVER_ARCHIVE_ICON;
      const sample = [...parent.children].reverse().find((el) => el.matches?.('button, [role="button"]') && !el.hasAttribute('data-rewind-hover-archive'));
      if (sample) copyControlBox(buttonEl, sample);
      const swallow = (event) => {
        event.preventDefault();
        event.stopPropagation();
      };
      for (const name of ['pointerdown', 'mousedown', 'auxclick']) buttonEl.addEventListener(name, swallow);
      buttonEl.addEventListener('click', (event) => {
        swallow(event);
        const url = urlFrom(card) || urlFrom(buttonEl.closest(HOVER_PREVIEW_SELECTOR));
        if (!url || buttonEl.disabled) return;
        buttonEl.disabled = true;
        buttonEl.setAttribute('aria-label', 'Archiving');
        sendArchive(url).then(() => {
          buttonEl.innerHTML = HOVER_QUEUED_ICON;
          buttonEl.setAttribute('aria-label', 'Queued');
          buttonEl.title = 'Added to the archive queue';
        }).catch((error) => {
          buttonEl.disabled = false;
          buttonEl.setAttribute('aria-label', 'Archive with Rewind');
          buttonEl.title = String(error && error.message || error);
        });
      });
      const parentStyle = getComputedStyle(parent);
      const sampleStyle = sample ? getComputedStyle(sample) : null;
      const column = parentStyle.flexDirection === 'column' || parentStyle.flexDirection === 'column-reverse';
      if (!column && sample && sampleStyle.position === 'absolute') {
        buttonEl.style.position = 'absolute';
        buttonEl.style.right = sampleStyle.right;
        buttonEl.style.top = `${sample.offsetTop + sample.offsetHeight + 8}px`;
      }
      parent.appendChild(buttonEl);
      hoverButton = buttonEl;
      return buttonEl;
    }

    function place(card) {
      if (hoverButton && hoverButton.isConnected) return true;
      const parent = findStack(card);
      if (!parent) return false;
      placeButton(parent, card);
      return Boolean(hoverButton && hoverButton.isConnected);
    }

    function clearTimers() {
      while (retries.length) page.clearTimeout(retries.pop());
    }

    function stopWatch() {
      hoverObserver?.disconnect();
      hoverObserver = null;
      clearTimers();
    }

    function removeButton() {
      hoverButton?.remove();
      hoverButton = null;
    }

    function activate(card) {
      if (activeCard === card) return;
      stopWatch();
      removeButton();
      activeCard = card;
      if (place(card)) return;
      for (const delay of [200, 500, 1000]) {
        retries.push(page.setTimeout(() => {
          if (activeCard !== card) return;
          if (place(card)) stopWatch();
        }, delay));
      }
      // One card, and only until the button attaches. Preview playback must
      // not keep a document or card observer alive.
      if (typeof page.MutationObserver === 'function') {
        hoverObserver = new page.MutationObserver(() => {
          if (activeCard === card && place(card)) stopWatch();
        });
        hoverObserver.observe(card, { childList: true, subtree: true });
      }
    }

    function pointingAtHover(node) {
      if (!(node instanceof Element)) return false;
      if (activeCard && (node === activeCard || activeCard.contains(node))) return true;
      if (node.closest('[data-rewind-hover-archive]')) return true;
      const preview = node.closest(HOVER_PREVIEW_SELECTOR);
      return Boolean(preview && activeCard && (activeCard.contains(preview) || overlaps(activeCard, preview)));
    }

    function onOver(event) {
      const target = event.target;
      if (!target || target.nodeType !== 1) return;
      if (activeCard && activeCard.contains(target)) return;
      if (target.closest('[data-rewind-hover-archive]')) return;
      const player = document.getElementById('movie_player');
      if (player && player.contains(target)) return;
      const card = target.closest(HOVER_CARD_SELECTOR);
      if (!card || card.closest(HOVER_AD_SELECTOR)) return;
      activate(card);
    }

    function onOut(event) {
      if (!activeCard) return;
      if (pointingAtHover(event.relatedTarget)) return;
      if (pointingAtHover(event.target) && pointingAtHover(event.relatedTarget)) return;
      stopWatch();
      removeButton();
      activeCard = null;
    }

    document.addEventListener('pointerover', onOver, true);
    document.addEventListener('pointerout', onOut, true);
    document.addEventListener('focusin', onOver, true);
    document.addEventListener('focusout', onOut, true);
    page.__rewindThumbnailArchive = {
      destroy() {
        document.removeEventListener('pointerover', onOver, true);
        document.removeEventListener('pointerout', onOut, true);
        document.removeEventListener('focusin', onOver, true);
        document.removeEventListener('focusout', onOut, true);
        stopWatch();
        removeButton();
        activeCard = null;
        if (page.__rewindThumbnailArchive?.destroy === this.destroy) delete page.__rewindThumbnailArchive;
      }
    };
  }

  function onYouTubePage() {
    try {
      const host = new URL(String(location.href || '')).hostname.toLowerCase().replace(/^www\./, '');
      return host === 'youtube.com' || host.endsWith('.youtube.com') || host === 'youtu.be';
    } catch {
      return false;
    }
  }

  root.RewindCommon = {
    STORAGE_KEYS,
    MARKS_STORAGE_KEY,
    MARKS_TOMBSTONES_KEY,
    ALARM_NAME,
    DEFAULT_POLL_MINUTES,
    normalizeServerUrl,
    randomHex,
    buildAuthStartUrl,
    parseAuthResponseUrl,
    getStatus,
    archiveUrl,
    canonicalVideoUrl,
    inspectPageLive,
    roundSeconds,
    formatClockSeconds,
    markRequestBody,
    postMark,
    watchStatusStream,
    mountMarkBar,
    mountThumbnailArchive,
    uploadCookiesContent,
    logout,
    siteKeyFromUrl,
    originsForSiteKey,
    cookiesToNetscape,
    ensureStatusAlarm,
    updateBadge
  };
})(typeof window !== 'undefined' ? window : self);
