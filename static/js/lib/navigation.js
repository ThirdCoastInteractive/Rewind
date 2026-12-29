// The document shell owns navigation. DataStar owns fetching and applying SSE.
// Keep this aligned with navigationPath in cmd/web/internal/web/navigation.go.
const pageRoutes = /^\/(?:$|(?:videos|channels|creators|follows|visual|people|network|investigate|wiki|clips|clipping|models|stitch|review|calendar|timeline|show-notes|jobs|agents|exports|upload|settings|admin|producer)(?:\/|$))/;
let pending = null;
let scope = makeScope();
const leaveGuards = new Set();
let preparing = false;
let renderedPageURL = new URL(location.href);
// popstate runs after the history entry changes, while the outgoing page is
// still visible. Remember its position separately for Forward and repeat visits.
const scrollPositions = new Map();
const entryKey = () => window.navigation?.currentEntry?.key ?? window.history?.state?.rewindEntry;
let renderedEntry = entryKey();

function makeScope() {
  const cleanups = new Set();
  const controller = new AbortController();
  return {
    signal: controller.signal,
    cleanup(fn) {
      if (controller.signal.aborted) { fn(); return () => {}; }
      cleanups.add(fn);
      return () => cleanups.delete(fn);
    },
    dispose() {
      for (const fn of [...cleanups].reverse()) { try { fn(); } catch (error) { console.error('Page cleanup failed', error); } }
      cleanups.clear();
      controller.abort();
    },
  };
}

window.RewindPage = {
  get scope() { return scope; },
  ready(fn) {
    if (document.readyState === 'loading') this.listen(document, 'DOMContentLoaded', fn, { once: true });
    else fn();
  },
  listen(target, type, fn, options) {
    target.addEventListener(type, fn, options);
    scope.cleanup(() => target.removeEventListener(type, fn, options));
  },
  eventSource(url) {
    const source = new EventSource(url);
    scope.cleanup(() => source.close());
    return source;
  },
};

function eligible(url) {
  if (/^\/exports\/(stream$|list$|job\/)/.test(url.pathname) || /^\/agents\/(events|stream)$/.test(url.pathname)) return false;
  return url.origin === location.origin && pageRoutes.test(url.pathname);
}

// Keep the persistent header aligned after full loads and SSE swaps.
function navigationArea(path) {
  if (/^\/videos\/[^/]+\/cut\/?$/.test(path)) return 'studio';
  if (/^\/(jobs|exports|agents)(\/|$)/.test(path)) return 'activity';
  if (/^\/admin(\/|$)/.test(path)) return 'admin';
  if (/^\/(settings|billing|staff)(\/|$)/.test(path)) return 'account';
  if (/^\/(visual|people|network|investigate|wiki|timeline)(\/|$)/.test(path) || /^\/channels\/analyze(\/|$)/.test(path)) return 'research';
  if (/^\/(clips|clipping|stitch|calendar|show-notes|producer|live)(\/|$)/.test(path)) return 'studio';
  if (/^\/(channels|creators|follows)(\/|$)/.test(path)) return 'library';
  return '';
}

function navigationDestination(path, href) {
  if (/^\/videos\/[^/]+\/cut\/?$/.test(path)) return href === '/clips';
  if (/^\/producer(\/|$)/.test(path)) return href === '/show-notes';
  if (/^\/channels\//.test(path) && !/^\/channels\/analyze(\/|$)/.test(path)) return href === '/creators';
  return path === href || (href !== '/' && href !== '/admin' && path.startsWith(href + '/'));
}
const navMedia = window.matchMedia?.('(max-width:63.99rem)');
function mobileNavigation() { return navMedia?.matches === true; }
function filterNavigation(input) {
  const menu = input.closest('.site-nav-menu');
  const query = input.value.trim().toLowerCase();
  const matches = (link, group = '') =>
    [group, link.textContent, link.dataset.navAliases, link.getAttribute('href')]
      .join(' ').toLowerCase().includes(query);
  let hits = 0;
  for (const link of menu.querySelectorAll('a, [data-agent-toggle]')) {
    const group = link.closest('details')?.querySelector('summary')?.textContent || '';
    link.hidden = !matches(link, group);
    if (!link.hidden) hits++;
  }
  for (const group of menu.querySelectorAll('details, .site-nav-links, .site-nav-utilities')) {
    group.hidden = !group.querySelector('a:not([hidden]), [data-agent-toggle]:not([hidden])');
  }
  for (const heading of menu.querySelectorAll('.site-nav-label,.site-nav-description,.site-nav-divider')) {
    heading.hidden = !!query;
  }
  // Pinned pages stay visible above the mobile menu, even when filtering.
  const pinned = query ? [...menu.closest('nav').querySelectorAll('.site-nav-primary a, .site-nav-upload')]
    .filter(link => matches(link)).map(link => link.getAttribute('aria-label') || link.textContent.trim()) : [];
  const status = menu.querySelector('.site-nav-no-results');
  status.hidden = !query || (!pinned.length && hits > 0);
  status.textContent = pinned.length ? 'In the top bar: ' + pinned.join(', ') : 'No matching pages';
}

function resetNavigationFilter(nav) {
  const input = nav.querySelector('[data-nav-search]');
  if (input?.value) {
    input.value = '';
    filterNavigation(input);
  }
  const menu = nav.querySelector('.site-nav-menu');
  if (menu) menu.scrollTop = 0;
}

document.addEventListener('input', event => {
  if (event.target.matches?.('[data-nav-search]')) filterNavigation(event.target);
});

function syncNavigationMode() {
  const nav = document.getElementById('main-nav');
  if (!nav) return;
  const mode = mobileNavigation() ? 'mobile' : 'desktop';
  if (nav.dataset.navMode === mode) return;
  if (nav.dataset.navMode === 'mobile') {
    resetNavigationFilter(nav);
    window.__dsAPI?.mergePatch({_navOpen:false});
  }
  nav.dataset.navMode = mode;
  nav.querySelectorAll('details.site-nav-group').forEach(group => {
    if (mode === 'mobile') group.removeAttribute('name');
    else group.setAttribute('name', 'site-navigation');
    group.open = mode === 'mobile';
    group.querySelector('summary').tabIndex = mode === 'mobile' ? -1 : 0;
  });
}
function closeNavigation(restoreFocus = false) {
  const nav = document.getElementById('main-nav');
  if (!nav) return;
  if (mobileNavigation()) {
    if (!nav.querySelector('.site-nav-menu.is-open')) return;
    resetNavigationFilter(nav);
    window.__dsAPI?.mergePatch({_navOpen:false});
    if (restoreFocus) nav.querySelector('[data-nav-toggle]')?.focus({ preventScroll: true });
  } else {
    nav.querySelectorAll('details[open]').forEach(group => {
      const focused = group.contains(document.activeElement);
      group.open = false;
      if (restoreFocus && focused) group.querySelector('summary')?.focus();
    });
  }
}
function syncNavigation() {
  const area = navigationArea(location.pathname);
  document.querySelectorAll('#main-nav [data-nav-area]').forEach(summary => {
    if (summary.dataset.navArea === area) summary.setAttribute('aria-current','true');
    else summary.removeAttribute('aria-current');
  });
  document.querySelectorAll('#main-nav a[href]').forEach(link => {
    const path = new URL(link.href).pathname;
    if (navigationDestination(location.pathname,path)) link.setAttribute('aria-current','page');
    else link.removeAttribute('aria-current');
  });
  syncNavigationMode();
}
navMedia?.addEventListener('change', syncNavigationMode);

document.addEventListener('click',event => {
  const nav = document.getElementById('main-nav');
  if (!nav) return;
  if (mobileNavigation() && event.target.closest?.('[data-nav-toggle]')) resetNavigationFilter(nav);
  if (mobileNavigation() && event.target.closest?.('#main-nav details > summary')) event.preventDefault();
  if (!nav.contains(event.target)) closeNavigation();
  else if (!mobileNavigation()) nav.querySelectorAll('details[open]').forEach(group => {
    if (!group.contains(event.target)) group.open = false;
  });
});
document.addEventListener('keydown',event => {
  if (event.key !== 'Escape') return;
  const nav = document.getElementById('main-nav');
  if (!nav) return;
  const summary = nav.querySelector('details[open] > summary');
  const isOpen = mobileNavigation() ? nav.querySelector('.site-nav-menu.is-open') : summary;
  if (!isOpen) return;
  closeNavigation(true);
  if (!mobileNavigation()) summary?.focus();
  event.preventDefault();
});

function status(text) {
  const el = document.getElementById('navigation-status');
  if (el) { el.textContent = text; el.hidden = !text; }
}

function navigate(href, { history: historyMode = 'push', scroll = [0, 0] } = {}) {
  if (preparing || pending) return;
  const url = new URL(href, location.href);
  if (leaveGuards.size) {
    preparing = true;
    const root = document.getElementById('page-content');
    if (root) root.inert = true;
    status('Saving changes…');
    Promise.resolve().then(async () => {
      for (const guard of leaveGuards) await guard();
      preparing = false;
      startNavigation(url, historyMode, scroll);
    }).catch(() => {
      preparing = false;
      if (root) root.inert = false;
      status('Changes could not be saved. Stay on this page and try again.');
    });
    return;
  }
  startNavigation(url, historyMode, scroll);
}

function startNavigation(url, historyMode, scroll) {
  if (!eligible(url) || !window.__dsAPI) { location.assign(url.href); return; }
  if (!pending && historyMode === 'push') {
    scrollPositions.delete(renderedEntry);
    history.replaceState({ ...history.state, rewindScroll: [scrollX, scrollY] }, '');
  }
  pending = { url, historyMode, scroll };
  status('Loading page…');
  window.dispatchEvent(new CustomEvent('rewind-navigate', { detail: { url: url.pathname + url.search } }));
}

window.RewindNavigation = {
  navigate,
  beforeLeave(fn) { leaveGuards.add(fn); return () => leaveGuards.delete(fn); },
  beforeSwap() {
    scope.dispose();
    document.querySelectorAll('#page-content video, #page-content audio').forEach(media => { media.pause(); media.removeAttribute('src'); media.querySelectorAll('source').forEach(s => s.removeAttribute('src')); media.load(); });
    scope = makeScope();
    const url = pending?.url || location;
    const historyMode = pending?.historyMode;
    if (pending && (historyMode === 'push' || historyMode === 'replace')) {
      const state = { rewindScroll: [0, 0] };
      if (!window.navigation?.currentEntry) state.rewindEntry = Date.now();
      history[historyMode === 'push' ? 'pushState' : 'replaceState'](state, '', url);
    }
    window.__dsAPI?.mergePatch({ agentPage: url.pathname, _navOpen: false });
    closeNavigation();
  },
  afterSwap() {
    const root = document.getElementById('page-content');
    if (!root) return;
    renderedPageURL = new URL(location.href);
    document.title = root.dataset.pageTitle;
    document.body.classList.toggle('page-fullscreen', root.dataset.pageFullscreen === 'true');
    syncNavigation();
    if (pending) {
      const { scroll, url } = pending;
      if (pending.historyMode === 'pop' && url.pathname === '/videos' && !url.hash) {
        window.restoreVideoLibraryScroll?.(scroll);
      }
      renderedEntry = entryKey();
      const { signal } = scope;
      requestAnimationFrame(() => {
        if (signal.aborted) return;
        if (url.hash) document.getElementById(decodeURIComponent(url.hash.slice(1)))?.scrollIntoView();
        else window.scrollTo(...scroll);
        if (!document.getElementById('rewind-agent')?.contains(document.activeElement)) root.focus({ preventScroll: true });
      });
    }
    pending = null;
    status('');
    window.dispatchEvent(new CustomEvent('rewind:page-ready'));
  },
  fail(message) { pending = null; const root = document.getElementById('page-content'); if (root) root.inert = false; status(message); },
  redirect(href) { pending = null; navigate(href, { history: 'replace' }); },
  hardLoad() { if (pending) location.assign(pending.url.href); },
};

let formSeq = 0;

function submitterAttr(submitter, name) {
  if (!submitter || typeof submitter.getAttribute !== 'function') return '';
  return submitter.getAttribute(name) || '';
}

function formMethod(form, submitter) {
  return (submitterAttr(submitter, 'formmethod') || form.getAttribute('method') || 'get').toLowerCase();
}

function pageForm(form, submitter) {
  if (!(form instanceof HTMLFormElement) || form.hasAttribute('data-native-navigation')) return null;
  const target = submitterAttr(submitter, 'formtarget') || form.target;
  if (target) return null;
  const enctype = (submitterAttr(submitter, 'formenctype') || form.getAttribute('enctype') || '').toLowerCase();
  if (enctype === 'multipart/form-data') return null;
  const action = submitterAttr(submitter, 'formaction') || form.action || location.href;
  const url = new URL(action, location.href);
  if (url.origin !== location.origin) return null;
  if (url.pathname.startsWith('/api/') || url.pathname === '/login' || url.pathname === '/logout' || url.pathname === '/register' || url.pathname === '/mcp') return null;
  return url;
}

document.addEventListener('submit', event => {
  const form = event.target;
  const url = pageForm(form, event.submitter);
  if (event.defaultPrevented || !url || !window.__dsAPI || preparing || pending) return;
  const method = formMethod(form, event.submitter);
  if (method === 'get') {
    const params = new URLSearchParams();
    const data = new FormData(form);
    if (event.submitter?.name) data.append(event.submitter.name, event.submitter.value);
    for (const [key, value] of data) {
      if (typeof value === 'string') params.append(key, value);
    }
    url.search = params.toString();
    if (!eligible(url)) return;
    event.preventDefault();
    navigate(url.href);
    return;
  }
  if (method !== 'post') return;
  event.preventDefault();
  if (!form.id) form.id = 'rewind-nav-form-' + (++formSeq);
  status('Working…');
  window.dispatchEvent(new CustomEvent('rewind-submit', { detail: { url: url.pathname + url.search, selector: '#' + CSS.escape(form.id) } }));
});

document.addEventListener('click', event => {
  if (event.defaultPrevented || event.button !== 0 || event.ctrlKey || event.metaKey || event.shiftKey || event.altKey) return;
  const link = event.target.closest('a[href]');
  if (!link || link.target || link.hasAttribute('download') || link.closest('[data-native-navigation]') || [...link.attributes].some(a => a.name.startsWith('data-on:click')) || link.hasAttribute('onclick')) return;
  const url = new URL(link.href, location.href);
  if (!eligible(url) || !window.__dsAPI || (url.pathname === location.pathname && url.search === location.search && url.hash)) return;
  event.preventDefault();
  navigate(url.href);
});

window.addEventListener('popstate', event => {
  if (window.RewindCreatorDirectory?.restore(location.href, event.state)) return;
  if (window.RewindCreatorDesk?.restore(location.href)) return;
  if (window.RewindStudioLibrary?.restore(location.href)) return;
  if (window.RewindStitchLibrary?.restore?.(location.href)) return;
  if (window.RewindNetwork?.restore?.(location.href)) return;
  if (window.RewindWiki?.restore?.(location.href)) return;
  if (window.RewindFragmentForms?.restore(location.href)) return;
  if (window.RewindSections?.restore(location.href)) return;
  // Hash navigation stays inside the current page. Let the browser emit
  // hashchange so page-local tabs can react without replacing mounted media.
  const currentURL = new URL(location.href);
  if (currentURL.pathname === renderedPageURL.pathname &&
      currentURL.search === renderedPageURL.search) return;
  scrollPositions.set(renderedEntry, [scrollX, scrollY]);
  if (scrollPositions.size > 100) scrollPositions.delete(scrollPositions.keys().next().value);
  const scroll = scrollPositions.get(entryKey()) || event.state?.rewindScroll || [0, 0];
  navigate(location.href, { history: 'pop', scroll });
});
window.addEventListener('pagehide', () => scope.dispose());
window.addEventListener('pageshow', event => { if (event.persisted) location.reload(); });
document.addEventListener('datastar-fetch', event => {
  // Background streams dispatch this same event. Only an in-flight shell navigation may raise the banner.
  const detail = event.detail;
  if (!pending || detail?.type !== 'error' || detail.el?.id !== 'navigation-bridge') return;
  window.RewindNavigation.fail('Navigation failed. Try the link again.');
});

document.addEventListener('DOMContentLoaded', syncNavigation, { once: true });

