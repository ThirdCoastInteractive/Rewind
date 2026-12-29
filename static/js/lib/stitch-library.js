export function stitchLibraryURL(href, results = false) {
  const url = new URL(href, 'http://localhost');
  url.searchParams.delete('datastar');
  url.searchParams.delete('results');
  if (results) url.searchParams.set('results', '1');
  url.searchParams.sort();
  return url.pathname + url.search + url.hash;
}

export function stitchProjectMoveRequest(projectId, folderId, next = '') {
  const body = new URLSearchParams();
  body.set('folder_id', folderId ?? '');
  if (next) body.set('next', next);
  return {
    method: 'POST',
    url: `/api/stitch/projects/${projectId}/folder`,
    headers: {
      'Content-Type': 'application/x-www-form-urlencoded',
      'X-Rewind-Stitch-Library': 'true',
    },
    body: body.toString(),
  };
}

if (typeof window !== 'undefined') {
  let requested = null;
  let savedDisclosureState = null;
  const captureDisclosureState = () => {
    const root = document.getElementById('stitch-library-results');
    if (!root) return null;
    return {
      drawerOpen: root.querySelector('.stitch-folder-drawer')?.open,
      filtersOpen: root.querySelector('#stitch-library-filters')?.open,
      folders: [...root.querySelectorAll('[data-stitch-folder-id]')].flatMap((folder) => {
        const details = folder.querySelector(':scope > details.stitch-folder-branch');
        return details ? [[folder.dataset.stitchFolderId || '', details.open, details.hasAttribute('data-stitch-current-path')]] : [];
      }),
      projects: [...root.querySelectorAll('[data-project-overview]')].map((details) => [details.dataset.projectOverview || '', details.open]),
    };
  };
  const restoreDisclosureState = () => {
    const root = document.getElementById('stitch-library-results');
    if (!root || !savedDisclosureState) return;
    const drawer = root.querySelector('.stitch-folder-drawer');
    if (drawer && savedDisclosureState.drawerOpen !== undefined) drawer.open = savedDisclosureState.drawerOpen;
    const filters = root.querySelector('#stitch-library-filters');
    if (filters) filters.open = !!savedDisclosureState.filtersOpen;
    for (const [id, open, wasCurrent] of savedDisclosureState.folders) {
      const detail = root.querySelector(`[data-stitch-folder-id="${CSS.escape(id)}"] > details.stitch-folder-branch`);
      if (detail) detail.open = open || (!wasCurrent && detail.hasAttribute('data-stitch-current-path'));
    }
    for (const [id, open] of savedDisclosureState.projects) {
      const detail = root.querySelector(`[data-project-overview="${CSS.escape(id)}"]`);
      if (detail) detail.open = open;
    }
    savedDisclosureState = null;
  };
  window.RewindStitchLibrary = {
    restore(href) {
      if (!document.getElementById('stitch-library-load') || new URL(href, location.href).pathname !== '/stitch') return false;
      this.load(href, 'replace');
      return true;
    },
    search(value) {
      const url = new URL(location.href);
      for (const key of ['folder', 'page', 'cursor']) url.searchParams.delete(key);
      const query = value.trim();
      if (query) url.searchParams.set('q', query);
      else url.searchParams.delete('q');
      const next = stitchLibraryURL(url.href);
      if (next !== stitchLibraryURL(location.href) && next !== requested?.href) this.load(next);
    },
    load(href, historyMode = 'push') {
      const root = document.getElementById('stitch-library-load');
      if (!root || !window.__dsAPI) return;
      savedDisclosureState = captureDisclosureState();
      requested = { href: stitchLibraryURL(href), historyMode };
      window.__dsAPI.mergePatch({ stitchLibraryURL: stitchLibraryURL(href, true), stitchLibraryLoading: true, stitchLibraryFailed: false, stitchSelected: [] });
      root.dispatchEvent(new CustomEvent('stitch-library-refresh'));
    },
    retry() {
      if (requested) this.load(requested.href, requested.historyMode);
    },
    applied(href) {
      const next = stitchLibraryURL(href);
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
    const link = event.target.closest?.('#stitch-library-load a[data-stitch-library-link]');
    if (!link || event.defaultPrevented || event.button !== 0 || event.ctrlKey || event.metaKey || event.shiftKey || event.altKey) return;
    event.preventDefault();
    window.RewindStitchLibrary.load(link.href);
  }, true);
  document.addEventListener('datastar-fetch', event => {
    const target = event.detail?.el;
    const isLibraryRequest = target?.id === 'stitch-library-load' || target?.closest?.('#stitch-library-load, #stitch-library-results');
    if (event.detail?.type === 'started' && isLibraryRequest && !savedDisclosureState) {
      savedDisclosureState = captureDisclosureState();
    }
    if (event.detail?.type === 'error' && event.detail?.el?.id === 'stitch-library-load') {
      window.__dsAPI?.mergePatch({ stitchLibraryLoading: false, stitchLibraryFailed: true });
    }
    if (event.detail?.type === 'finished' && isLibraryRequest && savedDisclosureState) {
      requestAnimationFrame(restoreDisclosureState);
    }
  });

  let draggingProjectId = '';

  function clearStitchDropMarks() {
    document.querySelectorAll('[data-stitch-folder-id]').forEach(el => {
      el.style.outline = '';
    });
  }

  document.addEventListener('dragstart', event => {
    const row = event.target.closest?.('tr[data-stitch-project-id]');
    const projectId = row?.dataset.stitchProjectId || '';
    if (!row || !projectId) return;
    if (event.target.closest('button, input, textarea, select, summary')) {
      event.preventDefault();
      return;
    }
    draggingProjectId = projectId;
    event.dataTransfer?.setData('text/plain', projectId);
    if (event.dataTransfer) event.dataTransfer.effectAllowed = 'move';
  }, true);

  document.addEventListener('dragover', event => {
    if (!draggingProjectId) return;
    const folder = event.target.closest?.('[data-stitch-folder-id]');
    if (!folder?.dataset.stitchFolderId) return;
    event.preventDefault();
    if (event.dataTransfer) event.dataTransfer.dropEffect = 'move';
    clearStitchDropMarks();
    folder.style.outline = '1px solid rgba(255,255,255,.7)';
  });

  document.addEventListener('dragleave', event => {
    const folder = event.target.closest?.('[data-stitch-folder-id]');
    if (!folder || folder.contains(event.relatedTarget)) return;
    folder.style.outline = '';
  });

  document.addEventListener('drop', event => {
    const folder = event.target.closest?.('[data-stitch-folder-id]');
    const projectId = draggingProjectId || event.dataTransfer?.getData('text/plain') || '';
    const folderId = folder?.dataset.stitchFolderId || '';
    draggingProjectId = '';
    clearStitchDropMarks();
    if (!folder || !projectId || !folderId) return;
    event.preventDefault();
    const next = location.pathname + location.search + location.hash;
    const req = stitchProjectMoveRequest(projectId, folderId, next);
    if (typeof fetch !== 'function') return;
    const feedback = document.querySelector('[data-stitch-library-feedback]');
    if (feedback) { feedback.hidden = true; feedback.textContent = ''; }
    fetch(req.url, { method: req.method, headers: req.headers, body: req.body, credentials: 'same-origin' })
      .then(res => {
        if (res.ok) window.RewindStitchLibrary?.load(next, 'replace');
        else throw new Error(`Project move failed (${res.status}). The folder and project were not changed.`);
      })
      .catch(error => {
        if (!feedback) return;
        feedback.textContent = error?.message || 'Project move failed. The folder and project were not changed.';
        feedback.hidden = false;
      });
  });

  document.addEventListener('dragend', () => {
    draggingProjectId = '';
    clearStitchDropMarks();
  });
}
