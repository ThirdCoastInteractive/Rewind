// Keep directory requests on one DataStar element so newer requests cancel older ones.
export function directoryState(signals, resetPage = false) {
  return {
    q: String(signals.creatorQuery || ''),
    kind: String(signals.creatorKind || 'all'),
    sort: String(signals.creatorSort || 'videos'),
    page: resetPage ? 1 : Math.max(1, Number(signals.creatorPage) || 1),
  };
}

export function directoryURL(href, state) {
  const url = new URL(href);
  for (const [key, value] of Object.entries(state)) {
    if (key === 'q' && !value) url.searchParams.delete(key);
    else url.searchParams.set(key, String(value));
  }
  // Other query parameters, including tab=directory|suggestions, remain intact.
  return url.pathname + url.search + url.hash;
}

if (typeof window !== 'undefined') {
  let requested = null;
  const signals = () => Object.fromEntries(['creatorQuery', 'creatorKind', 'creatorSort', 'creatorPage'].map(key => [key, window.__dsAPI.getPath(key)]));
  window.RewindCreatorDirectory = {
    toggleManagement() {
      const ds = window.__dsAPI;
      if (!ds) return;
      const managing = !ds.getPath('creatorManaging');
      if (!managing && ds.getPath('creatorTab') === 'suggestions') {
        this.tab('directory', false);
        return;
      }
      ds.mergePatch({ creatorManaging: managing });
      history.replaceState({ ...history.state, rewindCreatorManaging: managing }, '');
    },
    tab(value, managing = true) {
      const tab = value === 'suggestions' ? 'suggestions' : 'directory';
      window.__dsAPI?.mergePatch({ creatorTab: tab, creatorManaging: managing });
      const url = new URL(location.href);
      url.searchParams.set('tab', tab);
      if (url.href !== location.href) {
        history.pushState({
          ...history.state, rewindCreatorManaging: managing, rewindScroll: [scrollX, scrollY],
        }, '', url.pathname + url.search + url.hash);
      }
      if (tab === 'suggestions') this.refresh(false, 'replace');
    },
    restore(href, state) {
      const ds = window.__dsAPI;
      const url = new URL(href, location.href);
      if (!ds || url.pathname !== '/creators' || !document.getElementById('creator-management')) return false;
      const tab = url.searchParams.get('tab') === 'suggestions' ? 'suggestions' : 'directory';
      ds.mergePatch({
        creatorTab: tab,
        creatorManaging: tab === 'suggestions' || state?.rewindCreatorManaging === true,
        creatorQuery: url.searchParams.get('q') || '',
        creatorKind: url.searchParams.get('kind') || 'all',
        creatorSort: url.searchParams.get('sort') || 'videos',
        creatorPage: Math.max(1, Number(url.searchParams.get('page')) || 1),
      });
      this.refresh(false, 'pop');
      return true;
    },
    refresh(resetPage, historyMode = 'push') {
      const root = document.getElementById('creator-management');
      if (!root || !window.__dsAPI) return;
      window.__dsAPI.mergePatch({ creatorLoadFailed: false, creatorSuggestionFailed: false });
      if (resetPage) window.__dsAPI.mergePatch({ creatorPage: 1 });
      requested = { state: directoryState(signals()), historyMode };
      root.dispatchEvent(new CustomEvent('creator-directory-refresh'));
    },
    applied(state, page) {
      if (!requested || Object.keys(requested.state).some(key => state[key] !== requested.state[key])) return;
      const next = directoryURL(location.href, { ...state, page });
      if (requested.historyMode !== 'pop' && next !== location.pathname + location.search + location.hash) {
        const update = requested.historyMode === 'replace' ? 'replaceState' : 'pushState';
        history[update]({ ...history.state, rewindScroll: [scrollX, scrollY] }, '', next);
      }
      requested = null;
    },
  };
  document.addEventListener('datastar-fetch', event => {
    if (event.detail?.type === 'error' && event.detail?.el?.id === 'creator-management') {
      window.__dsAPI?.mergePatch({ creatorLoadFailed: true, creatorSuggestionFailed: true });
    }
  });
}
