// Video library filters live in the address bar so Back returns to the search.

const assetNames = ['context', 'transcript', 'thumbnail', 'preview', 'waveform', 'seek'];

function text(value) {
  return value == null ? '' : String(value).trim();
}

export function videoLibraryPath(signals, { live = false, pathname = '/videos' } = {}) {
  const params = new URLSearchParams();
  const set = (key, value, fallback = '') => {
    const current = text(value);
    if (!current || current === fallback) return;
    params.set(key, current);
  };
  set('scope', signals.scope, live ? 'all' : 'mine');
  set('q', signals.q);
  set('search_in', signals.searchIn, 'library');
  set('sort', signals.sort, text(signals.q) ? 'relevance' : 'newest');
  set('creator_id', signals.creatorId);
  set('channel_id', signals.channelId);
  set('duration', signals.duration);
  set('uploader', signals.uploader);
  if (signals.uploaderExcluded) params.set('uploaderExcluded', 'true');
  const tags = typeof signals.tagsText === 'string'
    ? signals.tagsText.split(',').map(tag => text(tag)).filter(Boolean).join(',')
    : (Array.isArray(signals.tags) ? signals.tags.map(tag => text(tag)).filter(Boolean).join(',') : '');
  set('tags', tags);
  const tagIds = Array.isArray(signals.tagIds) ? signals.tagIds.map(id => text(id)).filter(Boolean).join(',') : '';
  set('tagIds', tagIds);
  set('dateType', signals.dateType, 'archived');
  set('dateFrom', signals.dateFrom);
  set('dateTo', signals.dateTo);
  if (signals.hasClips) params.set('hasClips', 'true');
  if (signals.hasMarkers) params.set('hasMarkers', 'true');
  if (signals.readyToClip) params.set('readyToClip', 'true');
  const assets = assetNames.filter(name => signals.assetFilters?.[name]);
  set('requiredAssets', assets.join(','));
  const page = Number(signals.page) || 1;
  if (page > 1) params.set('page', String(page));
  const pageSize = Number(signals.pageSize) || 48;
  if (pageSize !== 48) params.set('pageSize', String(pageSize));
  const query = params.toString();
  return query ? `${pathname}?${query}` : pathname;
}

export function videoLibrarySignals(getPath) {
  return {
    scope: getPath('scope'),
    q: getPath('q'),
    searchIn: getPath('searchIn'),
    sort: getPath('sort'),
    creatorId: getPath('creatorId'),
    channelId: getPath('channelId'),
    duration: getPath('duration'),
    uploader: getPath('uploader'),
    uploaderExcluded: !!getPath('uploaderExcluded'),
    tags: getPath('tags'),
    tagsText: getPath('tagsText'),
    tagIds: getPath('tagIds'),
    dateType: getPath('dateType'),
    dateFrom: getPath('dateFrom'),
    dateTo: getPath('dateTo'),
    hasClips: !!getPath('hasClips'),
    hasMarkers: !!getPath('hasMarkers'),
    readyToClip: !!getPath('readyToClip'),
    assetFilters: getPath('assetFilters') || {},
    page: getPath('page'),
    pageSize: getPath('pageSize'),
  };
}

export function installVideoLibrary(target = window) {
  const sync = () => {
    if (target.location?.pathname !== '/videos') return;
    const api = target.__dsAPI;
    if (!api?.getPath) return;
    const next = videoLibraryPath(videoLibrarySignals(key => api.getPath(key)), {
      live: !!target.rewindLive,
      pathname: '/videos',
    });
    const here = target.location.pathname + target.location.search;
    if (next !== here) target.history.replaceState({ ...(target.history.state || {}) }, '', next);
  };
  target.syncVideoListUrl = sync;
  target.updateVideoListUrl = sync;
  target.saveVideoListPrefs = sync;
  if (target.document) installPagination(target);
}

// Only send library signals with speculative requests. No preference writes
// and no HTML held on the client across changes of user or workspace.
export function videoPageRequest(get, page) {
  return {
    ...videoLibrarySignals(get),
    requiredAssets: get('requiredAssets') || [],
    scopeChosen: false,
    page,
  };
}

function installPagination(win) {
  const doc = win.document;
  const nav = () => doc.querySelector('#videos-page #videos-pagination[data-current-page]');
  const get = key => win.__dsAPI?.getPath(key);
  let timer, pending;
  let restore, moving = false;
  function cancel() {
    clearTimeout(timer);
    pending?.abort();
    pending = null;
  }
  function go(page) {
    const bar = nav();
    if (!bar || !Number.isInteger(page) || page < 1 || page > Number(bar.dataset.totalPages) ||
        page === Number(bar.dataset.currentPage) || get('searching')) return;
    cancel();
    restore = null;
    moving = true;
    win.__dsAPI.mergePatch({ page, selectedVideoIds: [] });
    win.refreshVideoIndex();
    doc.getElementById('videos-page')?.scrollIntoView({ block: 'start' });
  }
  doc.addEventListener('click', event => {
    const button = event.target.closest?.('#videos-pagination button[data-library-page]');
    if (button && !button.disabled) go(Number(button.dataset.libraryPage));
  });
  doc.addEventListener('submit', event => {
    if (!event.target.matches('#videos-pagination .library-page-jump')) return;
    event.preventDefault();
    go(event.target.querySelector('input').valueAsNumber);
  }, true);
  doc.addEventListener('keydown', event => {
    const bar = nav();
    if (!bar || event.defaultPrevented || event.repeat || event.isComposing ||
        event.ctrlKey || event.altKey || event.metaKey || event.shiftKey ||
        event.target.closest?.('input, textarea, select, [contenteditable], [role="slider"], [role="tablist"], video, audio, [role="dialog"]') ||
        doc.querySelector('dialog[open], [aria-modal="true"]:not([hidden])') ||
        !['ArrowLeft', 'ArrowRight'].includes(event.key)) return;
    event.preventDefault();
    go(Number(bar.dataset.currentPage) + (event.key === 'ArrowLeft' ? -1 : 1));
  });
  function scheduleNext() {
    cancel();
    const bar = nav();
    if (!bar || doc.hidden || win.navigator.connection?.saveData || get('searchError') || get('videoSearchHint')) return;
    const page = Number(bar.dataset.currentPage);
    if (page >= Number(bar.dataset.totalPages)) return;
    const request = () => JSON.stringify(videoPageRequest(get, page + 1));
    const payload = request();
    timer = setTimeout(async () => {
      if (doc.hidden || nav() !== bar || get('searching') || Number(get('page')) !== page ||
          text(get('q')) !== text(get('_submittedVideoSearch')) || payload !== request()) return;
      const controller = new AbortController();
      pending = controller;
      try {
        const params = new URLSearchParams({ prefetch: '1', datastar: payload });
        const response = await win.fetch('/api/videos/index?' + params, {
          headers: { 'Datastar-Request': 'true', Accept: 'text/event-stream' },
          signal: controller.signal, priority: 'low', cache: 'no-store',
        });
        await response.text();
      } catch {
        // Prefetch is optional. A foreground page always makes its own request.
      } finally {
        if (pending === controller) pending = null;
      }
    }, 350);
  }
  doc.addEventListener('input', event => {
    if (event.target.closest?.('#videos-page') && event.target.id !== 'library-jump') cancel();
  });
  doc.addEventListener('visibilitychange', () => { if (doc.hidden) cancel(); });
  win.addEventListener('rewind-navigate', () => { cancel(); restore = null; moving = false; });
  win.addEventListener('pagehide', cancel);
  // The shell initially restores against a short skeleton. Repeat the scroll
  // once the real page, including any transcript patches, has its final height.
  win.restoreVideoLibraryScroll = position => { restore = position; };
  doc.addEventListener('datastar-fetch', event => {
    if (event.detail?.el?.id !== 'videos-index-refresh') return;
    if (event.detail.type === 'started') cancel();
    if (event.detail.type !== 'finished') return;
    win.requestAnimationFrame(() => {
      const bar = nav();
      if (!bar || get('searching') || get('searchError')) return;
      if (restore) {
        win.scrollTo(...restore);
        restore = null;
      } else if (moving) {
        const grid = doc.getElementById('videos-grid');
        grid.tabIndex = -1;
        grid.focus({ preventScroll: true });
        moving = false;
      }
      win.syncVideoListUrl();
      scheduleNext();
    });
  });
}
