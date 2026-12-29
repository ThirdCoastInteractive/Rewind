function root() { return document.getElementById('exports-page'); }
function signal(values) { window.__dsAPI?.mergePatch(values); }
function dispatch(name) { root()?.querySelector('#exports-actions')?.dispatchEvent(new CustomEvent(name)); }
function selectedIDs() { return [...(root()?.querySelectorAll('[data-exports-select]:checked') || [])].map(el => el.value); }
let detailTimer = null;
let opener = null;

if (window.location.hash === '#youtube') {
  const activateYouTubeTab = () => {
    const tab = document.querySelector('[data-tab="youtube"]');
    if (!tab) return false;
    tab.click();
    return true;
  };
  if (!activateYouTubeTab()) {
    const observer = new MutationObserver(() => { if (activateYouTubeTab()) observer.disconnect(); });
    observer.observe(document.documentElement, { childList: true, subtree: true });
    window.setTimeout(() => observer.disconnect(), 10000);
  }
}

document.addEventListener('change', event => {
  if (event.target?.matches?.('[data-exports-select]')) signal({ exportsSelected: selectedIDs() });
});

function sendAction(name, id) {
  signal({ exportsActionID: id || '', exportsSelected: id ? [id] : selectedIDs() });
  dispatch(`exports-${name}`);
}

window.RewindExports = {
  open(id) {
    if (!root()?.querySelector('#exports-drawer')?.matches(':focus-within')) opener = document.activeElement;
    signal({ exportsActionID: id });
    dispatch('exports-open');
    clearInterval(detailTimer);
    detailTimer=setInterval(()=>{ if(root()) dispatch('exports-detail-refresh'); },1000);
    let tries=0; const focus=()=>{const drawer=root()?.querySelector('#exports-drawer');if(drawer&&drawer.getClientRects().length){(drawer.querySelector('[aria-label="Close details"]')||drawer).focus();return;}if(++tries<20)setTimeout(focus,50);};
    setTimeout(focus,0);
  },
  close() {
    clearInterval(detailTimer); detailTimer=null; signal({exportsOpenJob:''});
    const restore=opener; opener=null; if(restore?.isConnected)setTimeout(()=>restore.focus(),0);
  },
  refreshStream() { root()?.querySelector('#exports-stream')?.dispatchEvent(new CustomEvent('exports-stream-reconnect')); },
  clearSelection() {
    root()?.querySelectorAll('[data-exports-select]').forEach(el => { el.checked=false; });
    rangeAnchor=-1; signal({exportsSelected:[],exportsActionID:'',exportsActionKind:'',exportsMove:'',exportsPrecise:null});
  },
  action(path, id, button) {
    if (path.endsWith('/retry')) {
      const container = button?.closest?.('[data-exports-job], #exports-drawer-content');
      signal({ exportsRetryReason: container?.querySelector('[data-exports-retry-reason]')?.value.trim() || '' });
    }
    const name = path.endsWith('/retry') ? 'retry' : path.endsWith('/delete') ? 'delete' : 'cancel';
    sendAction(name, id);
  },
  bulkRetry() {
    const ids = selectedIDs();
    if (!ids.length) return;
    const reason = root()?.querySelector('#exports-bulk [data-exports-retry-reason]')?.value.trim() || '';
    signal({ exportsSelected: ids, exportsActionID: '', exportsActionKind: '', exportsRetryReason: reason });
    dispatch('exports-retry');
  },
  bulkCancel() {
    const ids = selectedIDs();
    if (!ids.length || (ids.length > 3 && !window.confirm(`Cancel ${ids.length} exports?`))) return;
    signal({ exportsSelected: ids, exportsActionID: '', exportsActionKind: '' });
    dispatch('exports-cancel');
  },
  move(id, where) { signal({ exportsActionID: id, exportsActionKind: where }); dispatch(where === 'top' ? 'exports-move-top' : 'exports-move-bottom'); },
  priority(id, tier) { signal({ exportsActionID: id, exportsMove: tier, exportsActionKind: 'priority' }); dispatch('exports-priority'); },
  precise(id) {
    const input = document.querySelector('[data-exports-precise]');
    const value = input?.valueAsNumber;
    if (!Number.isInteger(value) || value < 0 || value > 1000) { input?.focus(); return; }
    signal({ exportsActionID: id, exportsSelected: [id], exportsPrecise: value, exportsActionKind: 'precise' });
    document.getElementById('exports-actions')?.dispatchEvent(new CustomEvent('exports-precise'));
  },
};

new MutationObserver(() => { if (!root()) { clearInterval(detailTimer); detailTimer=null; } }).observe(document.documentElement, { childList: true, subtree: true });

function allRows() { return [...document.querySelectorAll('#exports-processing [data-exports-job], #exports-queued [data-exports-job], #exports-done [data-exports-job], #exports-failed [data-exports-job], #exports-cancelled [data-exports-job]')]; }
let focusedIndex = -1;
let rangeAnchor = -1;
let helpOpen = false;
let gPrefix = false;
function focusRow(delta, extend) {
  const rows = allRows(); if (!rows.length) return;
  const current = document.activeElement?.closest?.('[data-exports-job]');
  const at = current ? rows.indexOf(current) : (focusedIndex < 0 ? (delta > 0 ? -1 : rows.length) : focusedIndex);
  focusedIndex = Math.max(0, Math.min(rows.length - 1, at + delta));
  rows[focusedIndex].focus();
  if (extend) {
    if (rangeAnchor < 0) rangeAnchor = at < 0 ? focusedIndex : at;
    const low=Math.min(rangeAnchor,focusedIndex), high=Math.max(rangeAnchor,focusedIndex);
    const ids=new Set(selectedIDs());
    rows.slice(low,high+1).forEach(row=>{if(row.querySelector('[data-exports-select]'))ids.add(row.dataset.jobId);});
    const selected=[...ids];
    signal({exportsSelected:selected});
    root()?.querySelectorAll('[data-exports-select]').forEach(cb=>{cb.checked=ids.has(cb.value);});
  } else if (current && current !== rows[focusedIndex]) {
    rangeAnchor = at;
  }
}
function moveFocused(delta) {
  const row = document.activeElement?.closest?.('#exports-queued [data-exports-job]');
  if (!row) return;
  const rows = [...document.querySelectorAll('#exports-queued [data-exports-job]')];
  const i = rows.indexOf(row); const target = rows[i + delta];
  if (!target) return;
  signal({ exportsActionID: row.dataset.jobId, exportsActionKind: 'position', exportsMove: '', exportsBeforeID: delta < 0 ? target.dataset.jobId : '', exportsAfterID: delta > 0 ? target.dataset.jobId : '', exportsSelected: [row.dataset.jobId] });
  dispatch('exports-reorder');
}

document.addEventListener('keydown', event => {
  if (!root() || event.defaultPrevented || event.isComposing) return;
  const target = event.target;
  const drawer=root()?.querySelector('#exports-drawer');
  if(event.key==='Tab'&&drawer&&drawer.getClientRects().length){
    const focusable=[...drawer.querySelectorAll('a[href],button:not([disabled]),input:not([disabled]),summary,select:not([disabled]),[tabindex]:not([tabindex="-1"])')].filter(el=>el.getClientRects().length);
    if(!focusable.length){event.preventDefault();drawer.focus();return;}
    const first=focusable[0],last=focusable[focusable.length-1];
    if(event.shiftKey&&document.activeElement===first){event.preventDefault();last.focus();}
    else if(!event.shiftKey&&document.activeElement===last){event.preventDefault();first.focus();}
    return;
  }
  if (event.key === 'Escape') {
    gPrefix = false;
    if (drawer?.getClientRects().length) { window.RewindExports.close(); event.preventDefault(); return; }
    if (helpOpen || root()?.querySelector('#exports-help')?.getClientRects().length) {
      helpOpen = false;
      signal({exportsHelp:false});
      event.preventDefault();
      return;
    }
    window.RewindExports.clearSelection();
    return;
  }
  if (drawer?.getClientRects().length || target?.closest?.('input, textarea, select, [contenteditable="true"]')) return;
  const k = event.key.toLowerCase();
  if (event.ctrlKey || event.metaKey) {
    if (k === 'a' && !event.altKey) {
      const cbs = [...root().querySelectorAll('#exports-queued [data-exports-select]')];
      if (cbs.length) {
        signal({exportsSelected:cbs.map(cb=>cb.value)});
        cbs.forEach(cb=>cb.checked=true);
        event.preventDefault();
      }
    }
    return;
  }
  if (event.altKey) {
    if (['ArrowUp', 'ArrowDown'].includes(event.key) && target?.matches?.('[data-exports-job]')) {
      moveFocused(event.key === 'ArrowUp' ? -1 : 1);
      event.preventDefault();
    }
    return;
  }
  if (target?.closest?.('button, a, summary') && ['Enter', ' '].includes(event.key)) return;
  if (event.repeat && k !== 'j' && k !== 'k') return;
  if (gPrefix) {
    gPrefix=false;
    if (k==='e'||k==='f') { document.querySelector(`#exports-lane a:nth-child(${k==='e'?1:2})`)?.click(); event.preventDefault(); return; }
    if (['q','p','d','x'].includes(k)) { const status={q:'queued',p:'processing',d:'ready',x:'error'}[k]; [...document.querySelectorAll('#exports-tabs a')].find(a=>new URL(a.href).searchParams.get('status')===status)?.click(); event.preventDefault(); return; }
  }
  if (k==='g') {gPrefix=true;return;}
  if (k === '?') { helpOpen=!helpOpen; signal({ exportsHelp: helpOpen }); event.preventDefault(); return; }
  if (k === '/') { const input = document.querySelector('#exports-filters input[type=search]'); if (input) { input.focus(); event.preventDefault(); } return; }
  if (k === 'j' || k === 'k') { focusRow(k === 'j' ? 1 : -1,event.shiftKey); event.preventDefault(); }
  if (event.key === 'Enter') { const row = document.activeElement?.closest?.('[data-exports-job]'); if (row) { window.RewindExports.open(row.dataset.jobId); event.preventDefault(); } }
  if (event.key === ' ' && document.activeElement?.closest?.('[data-exports-job]')) { const cb = document.activeElement.closest('[data-exports-job]').querySelector('[data-exports-select]'); if (cb) { cb.checked = !cb.checked; cb.dispatchEvent(new Event('change', { bubbles: true })); event.preventDefault(); } }
  if (k === 't') { const ids = selectedIDs(); if (ids.length) { signal({ exportsSelected: ids, exportsMove: '', exportsActionID:'', exportsActionKind:'top' }); dispatch('exports-move-top'); } }
  if (k === 'x' && selectedIDs().length) { window.RewindExports.bulkCancel(); }
  if (k === 'r') window.RewindExports.bulkRetry();
  if (['h','n','l'].includes(k) && selectedIDs().length) { signal({ exportsSelected: selectedIDs(), exportsMove: ({h:'high',n:'normal',l:'low'})[k], exportsActionID:'', exportsActionKind:'priority' }); dispatch('exports-priority'); }
  if (k === 'p') document.getElementById('exports-worker-toggle')?.click();
  if (k==='['||k===']') document.querySelector(`#exports-worker button[aria-label="${k==='['?'Decrease':'Increase'} concurrency"]`)?.click();
});

let dragged = null;
document.addEventListener('dragstart', event => {
  if (!root()) return;
  const handle=event.target.closest?.('#exports-queued [data-exports-handle]');
  if (!handle) { if(event.target.closest?.('#exports-queued [data-exports-job]'))event.preventDefault(); return; }
  const row = handle.closest('#exports-queued [data-exports-job]');
  if (!row) return;
  dragged = row; event.dataTransfer.effectAllowed = 'move'; event.dataTransfer.setData('text/plain', row.dataset.jobId);
});
document.addEventListener('dragover', event => { if (dragged && event.target.closest('#exports-queued [data-exports-job]')) event.preventDefault(); });
document.addEventListener('drop', event => {
  const target = event.target.closest?.('#exports-queued [data-exports-job]');
  if (!dragged || !target || dragged === target) return;
  event.preventDefault();
  signal({ exportsActionID: dragged.dataset.jobId, exportsActionKind: 'position', exportsMove:'', exportsBeforeID: target.dataset.jobId, exportsAfterID: '', exportsSelected: [dragged.dataset.jobId] });
  dispatch('exports-reorder'); dragged = null;
});
document.addEventListener('dragend', () => { dragged = null; });
