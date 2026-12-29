export function wikiSearchURL(href, results = false) {
  const url = new URL(href, 'http://localhost');
  const q = (url.searchParams.get('q') || '').trim();
  const params = url.pathname === '/wiki/topic' ? url.searchParams : new URLSearchParams();
  params.delete('results');
  params.delete('datastar');
  if (q) params.set('q', q);
  else params.delete('q');
  if (results) params.set('results', '1');
  params.sort();
  return (url.pathname === '/wiki/topic' ? url.pathname : '/wiki') + (params.size ? '?' + params.toString() : '');
}
if (typeof window !== 'undefined') {
  let requested = null;
  const ownerID = pathname => pathname === '/wiki/topic' ? 'wiki-topic-filter' : 'wiki-search-owner';
  window.RewindWiki = {
    load(href, mode = 'push') {
      const url = new URL(href, location.href);
      if (url.pathname !== '/wiki' && url.pathname !== '/wiki/topic') return false;
      const root = document.getElementById(ownerID(url.pathname));
      if (!root || !window.__dsAPI) return false;
      requested = { href: wikiSearchURL(href), mode };
      window.__dsAPI.mergePatch({ wikiURL: wikiSearchURL(href, true), wikiLoading: true, wikiFailed: false });
      root.dispatchEvent(new CustomEvent('wiki-refresh'));
      return true;
    },
    restore(href) {
      const url = new URL(href, location.href);
      if (url.pathname !== '/wiki' && url.pathname !== '/wiki/topic') return false;
      const owner = document.getElementById(ownerID(url.pathname));
      if (!owner) return false;
      owner.elements.q.value = url.searchParams.get('q') || '';
      return this.load(href, 'replace');
    },
    submitTopics(form) {
      const href = wikiSearchURL('/wiki/topic?' + new URLSearchParams(new FormData(form)));
      if (requested) {
        if (href !== requested.href || requested.failed) this.load(href);
      } else if (href !== location.pathname + location.search) this.load(href);
    },
    retry() { if (requested) this.load(requested.href, requested.mode); },
    applied(href) {
      href = wikiSearchURL(href);
      if (!requested || requested.href !== href) return;
      if (location.pathname + location.search !== href) history[requested.mode === 'replace' ? 'replaceState' : 'pushState']({ ...history.state, rewindScroll: [scrollX, scrollY] }, '', href);
      requested = null;
      if (location.pathname === '/wiki/topic') document.getElementById('wiki-topic-results')?.dispatchEvent(new Event('wiki-topics-updated'));
    },
  };
  document.addEventListener('datastar-fetch', event => {
    if (event.detail?.type === 'error' && ['wiki-search-owner', 'wiki-topic-filter'].includes(event.detail?.el?.id)) {
      if (requested) requested.failed = true;
      window.__dsAPI?.mergePatch({ wikiLoading: false, wikiFailed: true });
    }
  });
}
