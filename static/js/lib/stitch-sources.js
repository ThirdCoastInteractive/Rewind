const boundSearches = new WeakSet();
const boundThumbs = new WeakSet();

export const SOURCE_LOADING = 'Loading sources…';
export const SOURCE_EMPTY = 'No matching sources.';
export const SOURCE_ERROR = 'Sources could not be loaded.';

/** Clock label for a duration in seconds. Never returns the raw integer. */
export function formatSourceDuration(seconds) {
  const value = Number(seconds);
  if (!Number.isFinite(value) || value < 0) return '0:00';
  return formatClockSeconds(Math.round(value));
}

export function formatClockSeconds(totalSeconds) {
  let total = Math.trunc(Number(totalSeconds) || 0);
  if (total < 0) total = 0;
  const hours = Math.floor(total / 3600);
  const minutes = Math.floor((total % 3600) / 60);
  const secs = total % 60;
  if (hours > 0) return `${hours}:${String(minutes).padStart(2, '0')}:${String(secs).padStart(2, '0')}`;
  return `${minutes}:${String(secs).padStart(2, '0')}`;
}

/** The source browser has no startup work unless its tab is open. */
export function initialSourceRequestNeeded(hash) {
  return hash === '#sources';
}

/**
 * Indexes of duplicate source lists to drop. A nested list replaces its parent.
 * Sibling lists keep the last node, which is the SSE patch.
 */
export function sourceListRemovalIndexes(nodes) {
  const remove = new Set();
  nodes.forEach((node, index) => {
    if (node?.parentIndex != null) remove.add(node.parentIndex);
  });
  const survivors = nodes.map((_, index) => index).filter((index) => !remove.has(index));
  if (survivors.length > 1) survivors.slice(0, -1).forEach((index) => remove.add(index));
  return [...remove].sort((a, b) => a - b);
}

export function dedupeSourceLists(root) {
  if (!root?.querySelectorAll) return null;
  const lists = [...root.querySelectorAll('#stitch-source-list')];
  if (lists.length <= 1) return lists[0] || null;
  const indexes = new Map(lists.map((node, index) => [node, index]));
  const plan = lists.map((node) => {
    const parent = node.parentElement?.closest?.('#stitch-source-list');
    return { parentIndex: parent && indexes.has(parent) ? indexes.get(parent) : null };
  });
  const remove = new Set(sourceListRemovalIndexes(plan));
  lists.forEach((node, index) => {
    if (!remove.has(index)) return;
    const nested = lists.find((other, otherIndex) => !remove.has(otherIndex) && other.parentElement?.closest?.('#stitch-source-list') === node);
    if (nested && node.replaceWith) node.replaceWith(nested);
    else node.remove?.();
  });
  return root.querySelector('#stitch-source-list');
}

export function isSourcesFetchElement(element) {
  if (!element) return false;
  const label = element.getAttribute?.('aria-label') || '';
  if (label === 'Refresh sources' || label === 'Search sources') return true;
  if (element.classList?.contains?.('stitch-source-search')) return true;
  return element.id === 'sources' && element.dataset?.panel === 'sources';
}

export function hasDatastarSearch(input) {
  const attributes = input?.attributes ? [...input.attributes] : [];
  return attributes.some((attribute) => String(attribute.name || '').startsWith('data-on:input'));
}

/** Attach one search listener. A replaced input binds again; the same node does not. */
export function bindSourceSearch(input, onInput) {
  if (!input || typeof input.addEventListener !== 'function' || boundSearches.has(input)) return false;
  boundSearches.add(input);
  input.addEventListener('input', () => {
    onInput(input.value, { native: !hasDatastarSearch(input) });
  });
  return true;
}

export function restoreSourceQuery(input, query) {
  if (!input || query == null || input.value === query) return false;
  input.value = query;
  return true;
}

export function listIsPlaceholder(list) {
  if (!list) return false;
  if (list.querySelector?.('[data-source-card]')) return false;
  const state = list.dataset?.sourceState || '';
  return state !== 'ready' && state !== 'empty' && state !== 'error';
}

export function showSourceStatus(list, state, message, documentRef = globalThis.document) {
  if (!list) return null;
  if (list.dataset) list.dataset.sourceState = state;
  const create = documentRef?.createElement ? (name) => documentRef.createElement(name) : (name) => ({
    tag: name,
    className: '',
    dataset: {},
    hidden: false,
    children: [],
    textContent: '',
    setAttribute(key, value) { this[key] = value; },
    append(...nodes) { this.children.push(...nodes); },
    addEventListener() {},
  });
  const status = create('p');
  status.className = 'stitch-source-status';
  if (status.dataset) status.dataset.sourceState = state;
  status.setAttribute?.('role', state === 'error' ? 'alert' : 'status');
  if (state === 'error') {
    status.textContent = '';
    const label = create('span');
    label.textContent = message;
    const retry = create('button');
    retry.type = 'button';
    retry.className = 'stitch-button';
    retry.dataset.sourceRetry = 'true';
    retry.textContent = 'Try again';
    status.append?.(label, retry);
    if (!status.append) status.children = [label, retry];
  } else {
    status.textContent = message;
  }
  if (typeof list.replaceChildren === 'function') list.replaceChildren(status);
  else list.children = [status];
  return status;
}

export function initStitchSources(workspace) {
  if (!workspace || typeof workspace.querySelector !== 'function') return () => {};
  let rememberedQuery = '';
  let sawFetch = false;
  let attempts = 0;
  let retryTimer = 0;
  let cleaned = false;
  const refreshButton = () => workspace.querySelector('#sources [aria-label="Refresh sources"]');
  const sourceList = () => dedupeSourceLists(workspace);
  const onSearch = (value, detail) => {
    rememberedQuery = value ?? '';
    if (detail?.native) requestSources();
  };
  const bindSearch = () => {
    const input = workspace.querySelector('.stitch-source-search');
    if (!input) return;
    const bound = bindSourceSearch(input, onSearch);
    if (bound && rememberedQuery && input.value === '') restoreSourceQuery(input, rememberedQuery);
    else if (!bound && input.value) rememberedQuery = input.value;
  };
  const bindThumbs = () => {
    sourceList()?.querySelectorAll?.('[data-source-thumb]')?.forEach((img) => {
      if (boundThumbs.has(img)) return;
      boundThumbs.add(img);
      img.addEventListener('error', () => {
        const fallback = document.createElement('span');
        fallback.className = 'stitch-source-thumb stitch-source-thumb-missing';
        fallback.dataset.sourceThumbMissing = 'true';
        fallback.setAttribute('aria-hidden', 'true');
        fallback.textContent = img.closest('[data-source-card]')?.dataset.sourceType || 'Source';
        img.replaceWith(fallback);
      });
    });
  };
  const settle = () => {
    if (cleaned) return;
    bindSearch();
    bindThumbs();
    dedupeSourceLists(workspace);
  };
  function requestSources() {
    if (cleaned || sawFetch) return;
    if (attempts >= 8) {
      const list = sourceList();
      if (list && listIsPlaceholder(list)) showSourceStatus(list, 'error', SOURCE_ERROR);
      return;
    }
    attempts += 1;
    refreshButton()?.click();
    retryTimer = window.setTimeout(() => {
      if (!sawFetch && listIsPlaceholder(sourceList())) requestSources();
    }, 50);
  }
  const onFetch = (event) => {
    const detail = event.detail || {};
    if (!isSourcesFetchElement(detail.el) || !workspace.contains?.(detail.el)) return;
    const list = sourceList();
    if (detail.type === 'start' || detail.type === 'started') {
      sawFetch = true;
      if (list && !list.querySelector('[data-source-card]')) showSourceStatus(list, 'loading', SOURCE_LOADING);
    } else if (detail.type === 'error') {
      sawFetch = true;
      if (list) showSourceStatus(list, 'error', SOURCE_ERROR);
    } else if (detail.type === 'finished') {
      sawFetch = true;
      settle();
    }
  };
  const onClick = (event) => {
    const retry = event.target?.closest?.('[data-source-retry]');
    if (!retry || !workspace.contains(retry)) return;
    event.preventDefault();
    sawFetch = false;
    attempts = 0;
    const list = sourceList();
    if (list) showSourceStatus(list, 'loading', SOURCE_LOADING);
    requestSources();
  };
  const onHash = () => {
    if (location.hash !== '#sources') return;
    if (listIsPlaceholder(sourceList())) {
      sawFetch = false;
      attempts = 0;
      requestSources();
    }
  };
  const observer = typeof MutationObserver === 'undefined' ? null : new MutationObserver(() => settle());
  const sources = workspace.querySelector('#sources');
  if (sources) observer?.observe(sources, { childList: true, subtree: true });
  document.addEventListener('datastar-fetch', onFetch);
  workspace.addEventListener('click', onClick);
  window.addEventListener('hashchange', onHash);
  const kickoff = () => {
    if (cleaned) return;
    bindSearch();
    if (initialSourceRequestNeeded(location.hash) && listIsPlaceholder(sourceList())) requestSources();
  };
  if (document.readyState === 'loading') document.addEventListener('DOMContentLoaded', kickoff, { once: true });
  else kickoff();
  return () => {
    if (cleaned) return;
    cleaned = true;
    window.clearTimeout(retryTimer);
    observer?.disconnect();
    document.removeEventListener('datastar-fetch', onFetch);
    workspace.removeEventListener('click', onClick);
    window.removeEventListener('hashchange', onHash);
    document.removeEventListener('DOMContentLoaded', kickoff);
  };
}
