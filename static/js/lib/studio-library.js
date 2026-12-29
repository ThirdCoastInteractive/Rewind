export function studioLibraryURL(href, results = false) {
  const url = new URL(href, 'http://localhost');
  url.searchParams.delete('datastar');
  url.searchParams.delete('results');
  if (results) url.searchParams.set('results', '1');
  url.searchParams.sort();
  return url.pathname + url.search + url.hash;
}

if (typeof window !== 'undefined') {
  window.RewindStudioAction = {
    clear(form) { const status = form.querySelector('[data-studio-action-error]'); if (status) { status.hidden = true; status.textContent = ''; } }
  };
  let requested = null;
  window.RewindStudioLibrary = {
    searchClips(value) {
      const url = new URL(location.href);
      url.searchParams.delete('page');
      const query = value.trim();
      if (query) url.searchParams.set('q', query);
      else url.searchParams.delete('q');
      const next = studioLibraryURL(url.href);
      if (next !== studioLibraryURL(location.href) && next !== requested?.href) this.load(next);
    },
    refreshClips() {
      if (document.getElementById('studio-library-load')?.dataset.studioPath === '/clips') this.load(location.href, 'replace');
    },
    load(href, historyMode = 'push') {
      const root = document.getElementById('studio-library-load');
      if (!root || !window.__dsAPI) return;
      requested = { href: studioLibraryURL(href), historyMode };
      window.__dsAPI.mergePatch({
        studioLibraryURL: studioLibraryURL(href, true), studioLibraryLoading: true, studioLibraryFailed: false,
        clipSelected: [],
      });
      root.dispatchEvent(new CustomEvent('studio-library-refresh'));
    },
    restore(href) {
      const root = document.getElementById('studio-library-load');
      if (!root || new URL(href, location.origin).pathname !== root.dataset.studioPath) return false;
      this.load(href, 'replace');
      return true;
    },
    retry() {
      if (requested) this.load(requested.href, requested.historyMode);
    },
    applied(href) {
      const next = studioLibraryURL(href);
      if (!requested || requested.href !== next) return;
      const current = location.pathname + location.search + location.hash;
      if (next !== current) {
        const method = requested.historyMode === 'replace' ? 'replaceState' : 'pushState';
        history[method]({ ...history.state, rewindScroll: [scrollX, scrollY] }, '', next);
      }
      requested = null;
    },
  };
  document.addEventListener('click', event => {
    const link = event.target.closest?.('#studio-library-load a[data-studio-library-link]');
    if (!link || !['/clips','/exports'].includes(new URL(link.href, location.origin).pathname) || event.defaultPrevented || event.button !== 0 || event.ctrlKey || event.metaKey || event.shiftKey || event.altKey) return;
    event.preventDefault();
    document.getElementById('studio-library-archive')?.replaceChildren();
    if (link.closest('.clip-library-scope')) window.__dsAPI?.mergePatch({ clipSelecting: false });
    window.RewindStudioLibrary.load(link.href);
  }, true);
  document.addEventListener('datastar-fetch', event => {
    const { el, type } = event.detail ?? {};
    if (!['error', 'retries-failed'].includes(type)) return;
    const form = el?.closest?.('[data-studio-action]');
    if (form) {
      const status = form.querySelector('[data-studio-action-error]');
      if (status) { status.textContent = 'Could not complete action. Please retry.'; status.hidden = false; }
    }
    const noticeID = el?.dataset?.actionFeedback;
    const notice = noticeID && document.getElementById(noticeID);
    if (notice) {
      const status = document.createElement('p');
      status.setAttribute('role', 'alert');
      status.textContent = 'Could not complete action. Please retry.';
      const previous = notice.querySelector('p');
      if (previous) previous.replaceWith(status);
      else notice.prepend(status);
    }
    if (el?.id === 'studio-library-load') {
      window.__dsAPI?.mergePatch({ studioLibraryLoading: false, studioLibraryFailed: true });
    }
  });
}
