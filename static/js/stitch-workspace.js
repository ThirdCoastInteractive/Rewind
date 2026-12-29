import { attachStitchLiveControls, StitchLivePlayback } from './lib/stitch-live-playback.js';
import { initBeatGrid, readBeats, snapBeatUS } from './lib/stitch-beats.js';
import { snapTimelinePointUS, timelineScaleForRange, trimSegmentRange } from './lib/stitch-timeline.js';
import { onPageCleanup, pageFetch } from './lib/page-scope.js';
import { initStitchWaveforms } from './lib/stitch-waveform.js';
import { initStitchLookPreview } from './lib/stitch-look-preview.js';
import { initStitchSources } from './lib/stitch-sources.js';
import { initStitchLayers } from './lib/stitch-layers.js';
import { initStitchTimelineView } from './lib/stitch-timeline-view.js';
import { initStitchTracks } from './lib/stitch-tracks.js';
import { mountBranding } from './lib/branding-library.js';

const workspace = document.querySelector('[data-stitch-workspace]');
if (workspace) {
  const projectID = workspace.dataset.projectId || '';
  const liveRoot = workspace.querySelector('[data-live-preview]');
  const player = liveRoot ? new StitchLivePlayback(workspace) : null;
  if (workspace.querySelector('[data-brand-picker]')) mountBranding(workspace, {projectID, player});
  const detachLiveControls = player ? attachStitchLiveControls(workspace, player) : () => {};
  const cleanupWaveforms = initStitchWaveforms(workspace);
  const cleanupLookPreview = initStitchLookPreview(workspace, player);
  const cleanupSources = initStitchSources(workspace);
  const cleanupLayers = initStitchLayers(workspace);
  const cleanupTimelineView = initStitchTimelineView(workspace);
  const durationEl = workspace.querySelector('[data-duration]');
  const timecodeEl = workspace.querySelector('[data-timecode]');
  const transportTimeEl = workspace.querySelector('[data-transport-time]');
  const snapInput = workspace.querySelector('[data-snap]');
  const errorEl = workspace.querySelector('[data-error]');
  const zoom = workspace.querySelector('[data-zoom]');
  const commandForm = workspace.querySelector('[data-timeline-command-form]');
  let commandPending = false;
  let pendingForm = null;
  let observedRevision = workspace.querySelector('#stitch-doc-state [data-revision]')?.textContent?.trim() || '';
  const selectedSegments = new Set();
  const selectedCaptions = new Set();
  const selectedOverlays = new Set();
  const selectionCounts = [...workspace.querySelectorAll('[data-selection-count]')];
  const splitSelectedButton = workspace.querySelector('[data-action="split-selected"]');
  const duplicateSelectedButton = workspace.querySelector('[data-action="duplicate-selected"]');
  const removeSelectedButton = workspace.querySelector('[data-action="remove-selected"]');
  const removeGapSelectedButton = workspace.querySelector('[data-action="remove-gap-selected"]');
  const divider = workspace.querySelector('[data-timeline-divider]');
  const exportDialog = workspace.querySelector('[data-export-dialog]');
  const dismissToolMenus = (event) => {
    if (event.type === 'keydown' && event.key !== 'Escape') return;
    workspace.querySelectorAll('.stitch-tool-menu[open]').forEach(menu => {
      if (event.type === 'pointerdown' && menu.contains(event.target)) return;
      menu.open = false;
      if (event.type === 'keydown' && menu.contains(event.target)) menu.querySelector('summary')?.focus();
    });
  };
  document.addEventListener('pointerdown', dismissToolMenus, true);
  document.addEventListener('keydown', dismissToolMenus, true);
  onPageCleanup(() => {
    document.removeEventListener('pointerdown', dismissToolMenus, true);
    document.removeEventListener('keydown', dismissToolMenus, true);
  });
  const uploadAsset = async (event) => {
    const form = event.target.closest?.('[data-overlay-asset-upload]');
    if (!form || !workspace.contains(form)) return;
    event.preventDefault();
    const file = form.querySelector('[data-overlay-asset-file]')?.files?.[0];
    const status = form.querySelector('[data-overlay-asset-status]');
    const submit = form.querySelector('button[type="submit"]');
    if (!file) return;
    const target = form.querySelector('[data-overlay-asset-target]')?.value || '';
    if (!target || target === '__new__') {
      if (status) status.textContent = 'Create an image layer before uploading its image.';
      return;
    }
    if (status) status.textContent = 'Uploading image…';
    if (submit) submit.disabled = true;
    try {
      const response = await pageFetch(`/api/stitch/projects/${encodeURIComponent(projectID)}/assets`, {
        method: 'POST',
        body: new FormData(form),
        credentials: 'same-origin',
      });
      if (!response.ok) throw new Error('Image upload failed. Try another image.');
      const asset = await response.json();
      if (!asset?.id) throw new Error('Image upload did not return an asset.');
      const overlayForm = document.getElementById(`stitch-overlay-${target}`);
      const assetField = overlayForm?.querySelector('input[name="asset_id"]');
      if (!assetField) throw new Error('Choose an image layer before uploading.');
      assetField.value = asset.id;
      if (status) status.textContent = `Image uploaded (${asset.width} × ${asset.height}). Saving layer…`;
      overlayForm.requestSubmit();
    } catch (error) {
      if (status) status.textContent = error.name === 'AbortError' ? '' : error.message;
    } finally {
      if (submit) submit.disabled = false;
    }
  };
  const captureExportOperationRevision = (event) => {
    const form = event.target.closest?.('[data-export-form]');
    if (!form || !workspace.contains(form)) return;
    const operationRevision = form.querySelector('[data-export-operation-revision]');
    const expectedRevision = form.querySelector('[data-editor-revision-field]');
    if (!operationRevision || !expectedRevision || operationRevision.dataset.operationStarted === 'true') return;
    operationRevision.value = expectedRevision.value;
    operationRevision.dataset.operationStarted = 'true';
  };
  workspace.addEventListener('submit', captureExportOperationRevision, true);
  onPageCleanup(() => workspace.removeEventListener('submit', captureExportOperationRevision, true));
  workspace.addEventListener('submit', uploadAsset);
  onPageCleanup(() => workspace.removeEventListener('submit', uploadAsset));
  let timelineScale = Number(zoom?.value || 565);
  const workspacePrefsKey = 'rewind.stitch.workspace.v1';
  const readWorkspacePrefs = () => {
    try { const value = JSON.parse(localStorage.getItem(workspacePrefsKey) || 'null'); return value && typeof value === 'object' ? value : {}; }
    catch (_) { return {}; }
  };
  const workspacePrefs = readWorkspacePrefs();
  if (typeof workspacePrefs.zoom === 'number' && Number.isFinite(workspacePrefs.zoom)) timelineScale = workspacePrefs.zoom;
  if (typeof workspacePrefs.timelineHeight === 'number' && Number.isFinite(workspacePrefs.timelineHeight)) workspace.style.setProperty('--stitch-timeline-height', `${Math.max(112, Math.min(window.innerHeight * 0.58, workspacePrefs.timelineHeight))}px`);
  const saveWorkspacePrefs = () => {
    try {
      const height = Number.parseFloat(getComputedStyle(workspace).getPropertyValue('--stitch-timeline-height'));
      localStorage.setItem(workspacePrefsKey, JSON.stringify({ zoom: timelineScale, timelineHeight: Number.isFinite(height) ? height : null, lanes: lanePrefs }));
    } catch (_) { /* Local preferences are optional. */ }
  };
  const lanePrefs = workspacePrefs.lanes && typeof workspacePrefs.lanes === 'object' ? workspacePrefs.lanes : {};
  const applyLaneState = (track, expanded) => {
    const row = workspace.querySelector(`[data-track="${CSS.escape(track)}"]`);
    const button = workspace.querySelector(`[data-lane-toggle="${CSS.escape(track)}"]`);
    if (!row || !button) return;
    row.classList.toggle('is-expanded', expanded);
    button.setAttribute('aria-expanded', String(expanded));
  };
  const applyLanePreferences = () => workspace.querySelectorAll('[data-lane-toggle]').forEach((button) => {
    const track = button.dataset.laneToggle;
    applyLaneState(track, lanePrefs[track] === true);
  });
  const toggleLane = (event) => {
    const button = event.target.closest?.('[data-lane-toggle]');
    if (!button || !workspace.contains(button)) return;
    const track = button.dataset.laneToggle;
    const expanded = button.getAttribute('aria-expanded') !== 'true';
    lanePrefs[track] = expanded;
    applyLaneState(track, expanded);
    saveWorkspacePrefs();
  };
  workspace.addEventListener('click', toggleLane);
  onPageCleanup(() => workspace.removeEventListener('click', toggleLane));
  applyLanePreferences();
  if (typeof MutationObserver !== 'undefined') {
    const laneObserver = new MutationObserver(applyLanePreferences);
    laneObserver.observe(workspace, { childList: true, subtree: true });
    onPageCleanup(() => laneObserver.disconnect());
  }
  const thumbnailObserver = typeof IntersectionObserver === 'undefined' ? null : new IntersectionObserver((entries) => {
    const loaded = thumbnailObserver.loaded;
    for (const entry of entries) {
      const image = entry.target;
      if (entry.isIntersecting) {
        const url = image.dataset.thumbnailUrl;
        if (!url || image.src) continue;
        if (loaded.size >= 24) continue;
        image.src = url;
        loaded.add(image);
      } else if (loaded.has(image)) {
        image.removeAttribute('src');
        loaded.delete(image);
      }
    }
  }, { root: workspace.querySelector('[data-timeline]'), rootMargin: '120px 160px', threshold: 0 });
  if (thumbnailObserver) {
    thumbnailObserver.loaded = new Set();
    const observedThumbnails = new Set();
    const observeThumbnails = () => {
      for (const image of observedThumbnails) {
        if (!image.isConnected) {
          thumbnailObserver.unobserve(image);
          image.removeEventListener('error', hideUnavailableThumbnail);
          image.removeAttribute('src');
          thumbnailObserver.loaded.delete(image);
          observedThumbnails.delete(image);
        }
      }
      workspace.querySelectorAll('[data-timeline-thumbnail]').forEach((image) => {
        if (observedThumbnails.has(image)) return;
        observedThumbnails.add(image);
        image.addEventListener('error', hideUnavailableThumbnail);
        thumbnailObserver.observe(image);
      });
    };
    function hideUnavailableThumbnail(event) { event.currentTarget.hidden = true; }
    observeThumbnails();
    const thumbnailMutationObserver = new MutationObserver(observeThumbnails);
    const timelineRoot = workspace.querySelector('[data-timeline]');
    if (timelineRoot) thumbnailMutationObserver.observe(timelineRoot, { childList: true, subtree: true });
    onPageCleanup(() => { thumbnailObserver.disconnect(); thumbnailMutationObserver.disconnect(); });
  }
  const projectFont = workspace.querySelector('[name="caption_font"]')?.value?.trim();
  if (projectFont) {
    const safeFont = projectFont.replace(/[\"\\{};\n\r]/g, '').trim();
    if (safeFont) workspace.style.setProperty('--stitch-project-caption-font', `"${safeFont}"`);
  }
  let proxyURL = '';
  let lastProxy = null;
  let frameURL = '';
  let renderController = null;

  const formatTime = (seconds, fps) => {
    const frameCount = Math.max(0, Math.round(seconds * fps));
    const frames = frameCount % Math.max(1, Math.round(fps));
    const totalSeconds = Math.floor(frameCount / Math.max(1, Math.round(fps)));
    const hours = Math.floor(totalSeconds / 3600);
    const minutes = Math.floor((totalSeconds % 3600) / 60);
    const secs = totalSeconds % 60;
    return [hours, minutes, secs, frames].map((value) => String(value).padStart(2, '0')).join(':');
  };
  const currentLiveRoot = () => workspace.querySelector('[data-live-preview]');
  const currentTimeline = () => workspace.querySelector('[data-timeline]');
  const currentTrackList = () => workspace.querySelector('[data-track-list]');
  const currentDuration = () => (Number(currentLiveRoot()?.dataset.durationUs || currentTimeline()?.dataset.durationUs || 0) / 1e6);
  const currentFPS = () => Math.max(1, Number(currentLiveRoot()?.dataset.fps || 30));
  const timelineGutter = () => {
    const timeline = currentTimeline();
    if (!timeline) return 0;
    const raw = getComputedStyle(timeline).getPropertyValue('--timeline-gutter').trim();
    const value = Number.parseFloat(raw) || 0;
    return raw.endsWith('rem') ? value * (Number.parseFloat(getComputedStyle(document.documentElement).fontSize) || 16) : value;
  };
  const timelineContentWidth = () => {
    const lane = currentTrackList()?.querySelector('[data-track-lane]');
    const width = lane?.getBoundingClientRect().width || 0;
    return width || Math.max(0, (currentTimeline()?.scrollWidth || 0) - timelineGutter());
  };
  const updateReadout = (time = player?.currentTime || 0, duration = currentDuration()) => {
    if (typeof time !== 'number' || !Number.isFinite(time)) time = player?.currentTime || 0;
    if (typeof duration !== 'number' || !Number.isFinite(duration) || duration <= 0) duration = currentDuration();
    const fps = currentFPS();
    const now = formatTime(time, fps);
    const end = formatTime(duration, fps);
    if (timecodeEl && timecodeEl.textContent !== now) timecodeEl.textContent = now;
    const readout = `${now} / ${end}`;
    if (transportTimeEl && transportTimeEl.textContent !== readout) transportTimeEl.textContent = readout;
    const durationLabel = `Duration ${end}`;
    if (durationEl && durationEl.textContent !== durationLabel) durationEl.textContent = durationLabel;
    const playhead = workspace.querySelector('[data-playhead]');
    if (playhead) {
      const gutter = timelineGutter();
      const contentWidth = timelineContentWidth();
      playhead.style.left = `${gutter + (duration > 0 ? Math.min(1, time / duration) * contentWidth : 0)}px`;
    }
    const playButton = workspace.querySelector('[data-transport="play"]');
    if (playButton) {
      const isPlaying = typeof player?.paused === 'boolean' ? !player.paused : Boolean(player?.playing);
      playButton.setAttribute('aria-label', isPlaying ? 'Pause' : 'Play');
      playButton.title = isPlaying ? 'Pause' : 'Play';
      const icon = playButton.querySelector('i');
      icon?.classList.toggle('fa-play', !isPlaying);
      icon?.classList.toggle('fa-pause', isPlaying);
    }
  };
  const seek = (time) => {
    if (!player) return;
    player.seekTo(Math.max(0, Math.min(currentDuration(), time)));
    updateReadout();
  };
  const showError = (message) => {
    if (errorEl) errorEl.textContent = message || '';
  };
  const clearFrame = () => {
    const result = workspace.querySelector('[data-frame-preview-result]');
    if (result) result.hidden = true;
    const image = workspace.querySelector('[data-frame-preview-image]');
    if (image) image.removeAttribute('src');
    if (frameURL) URL.revokeObjectURL(frameURL);
    frameURL = '';
  };
  const showFrame = (blob) => {
    clearFrame();
    frameURL = URL.createObjectURL(blob);
    const image = workspace.querySelector('[data-frame-preview-image]');
    const result = workspace.querySelector('[data-frame-preview-result]');
    if (image) image.src = frameURL;
    if (result) result.hidden = false;
  };
  const showPreview = (url) => {
    const dialog = workspace.querySelector('[data-proxy-preview-dialog]');
    const video = dialog.querySelector('video');
    video.src = url;
    dialog.showModal();
    video.play().catch((error) => showError(error.message));
  };
  const showProxy = (blob) => {
    if (proxyURL) URL.revokeObjectURL(proxyURL);
    proxyURL = URL.createObjectURL(blob);
    showPreview(proxyURL);
  };
  const renderRequest = async (url, body, button) => {
    renderController?.abort();
    renderController = new AbortController();
    const controller = renderController;
    if (button) {
      button._renderRequest = controller;
      button.disabled = true;
      button.setAttribute('aria-busy', 'true');
      const label = button.querySelector('[data-render-label]');
      const loading = button.querySelector('[data-render-loading]');
      if (label) label.hidden = true;
      if (loading) loading.hidden = false;
    }
    showError('');
    try {
      const response = await pageFetch(url, { method: body ? 'POST' : 'GET', credentials: 'same-origin', headers: body ? { 'Content-Type': 'application/json' } : undefined, body: body ? JSON.stringify(body) : undefined, signal: controller.signal });
      if (controller !== renderController) throw new DOMException('Stale preview request', 'AbortError');
      if (!response.ok) {
        const text = await response.text();
        if (controller !== renderController || controller.signal.aborted) throw new DOMException('Stale preview request', 'AbortError');
        throw new Error(text || `Preview failed (${response.status})`);
      }
      const blob = await response.blob();
      if (controller !== renderController || controller.signal.aborted) throw new DOMException('Stale preview request', 'AbortError');
      return blob;
    } finally {
      if (button?._renderRequest === controller) {
        button._renderRequest = null;
        button.disabled = false;
        button.setAttribute('aria-busy', 'false');
        const label = button.querySelector('[data-render-label]');
        const loading = button.querySelector('[data-render-loading]');
        if (label) label.hidden = false;
        if (loading) loading.hidden = true;
      }
    }
  };
  const atUS = () => Math.max(0, Math.round((player?.currentTime || 0) * 1e6));
  const capturePlayhead = (event) => {
    const field = event.target.querySelector?.('[data-project-playhead]');
    if (field) field.value = String(atUS());
  };
  workspace.addEventListener('submit', capturePlayhead, true);
  const handleTransportClick = (event) => {
    const resetBackground = event.target.closest?.('[data-reset-background]');
    if (resetBackground && workspace.contains(resetBackground)) {
      const form = resetBackground.closest('form');
      const background = form?.querySelector('[name="background"]');
      if (background) background.value = '#000000';
      form?.requestSubmit();
      return;
    }
  };
  workspace.addEventListener('click', handleTransportClick);
  workspace.querySelector('[data-action="frame-preview"]')?.addEventListener('click', async (event) => {
    const button = event.currentTarget;
    player?.pause();
    try {
      const blob = await renderRequest(`/api/stitch/projects/${encodeURIComponent(projectID)}/frames`, { revision: Number(currentLiveRoot()?.dataset.timelineRevision || 0), frame_time_us: atUS(), quality: 'high', format: 'png' }, button);
      showFrame(blob);
    } catch (error) { if (error.name !== 'AbortError') showError(error.message); }
  });
  const previewMotion = async (event) => {
    const ready = event.target.closest?.('[data-watch-export]');
    if (ready && !event.ctrlKey && !event.metaKey && !event.shiftKey && !event.altKey) {
      event.preventDefault();
      renderController?.abort();
      player?.pause();
      showPreview(ready.href);
      return;
    }
    const button = event.target.closest?.('[data-action="proxy-preview"], [data-effect-preview]');
    if (!button) return;
    player?.pause();
    try {
      const row = button.closest('[data-timed-effect]');
      const from = Number(row?.dataset.effectStart), to = Number(row?.dataset.effectEnd);
      const center = row ? Math.round((from + to) / 2) : atUS();
      const duration = row ? Math.min(4000000, Math.max(1000000, to - from + 600000)) : 3000000;
      const query = new URLSearchParams({ revision: String(Number(currentLiveRoot()?.dataset.timelineRevision || 0)), frame_time_us: String(center), duration_us: String(duration) });
      const url = `/api/stitch/projects/${encodeURIComponent(projectID)}/proxy?${query}`;
      if (lastProxy?.url === url) {
        renderController?.abort();
        showProxy(lastProxy.blob);
      } else {
        const blob = await renderRequest(url, null, button);
        lastProxy = { url, blob };
        showProxy(blob);
      }
    } catch (error) { if (error.name !== 'AbortError') showError(error.message); }
  };
  workspace.addEventListener('click', previewMotion);
  workspace.querySelector('[data-frame-preview-close]')?.addEventListener('click', clearFrame);
  const proxyDialog = workspace.querySelector('[data-proxy-preview-dialog]');
  proxyDialog?.addEventListener('close', () => {
    const video = proxyDialog.querySelector('video');
    video.pause();
    video.removeAttribute('src');
    video.load();
    renderController?.abort();
    if (proxyURL) URL.revokeObjectURL(proxyURL);
    proxyURL = '';
  });
  const syncSelection = () => {
    const collections = [
      ['[data-timeline-segment]', selectedSegments, 'segmentId'],
      ['[data-timeline-caption]', selectedCaptions, 'captionId'],
      ['[data-timeline-overlay]', selectedOverlays, 'overlayId'],
    ];
    collections.forEach(([selector, set, key]) => workspace.querySelectorAll(selector).forEach((item) => {
      const selected = set.has(item.dataset[key]);
      item.classList.toggle('is-selected', selected);
      if (item.getAttribute('aria-pressed') !== String(selected)) item.setAttribute('aria-pressed', String(selected));
    }));
    const totalSelected = selectedSegments.size + selectedCaptions.size + selectedOverlays.size;
    selectionCounts.forEach((node) => {
      const hasCount = totalSelected > 0 || !node.closest('.timeline-tools');
      const label = hasCount ? `${totalSelected} selected` : '';
      if (node.textContent !== label) node.textContent = label;
    });
    if (splitSelectedButton) splitSelectedButton.disabled = selectedSegments.size !== 1 || workspace.dataset.readonly === 'true';
    if (duplicateSelectedButton) duplicateSelectedButton.disabled = selectedSegments.size !== 1 || workspace.dataset.readonly === 'true';
    if (removeSelectedButton) removeSelectedButton.disabled = selectedSegments.size === 0 || workspace.dataset.readonly === 'true';
    if (removeGapSelectedButton) removeGapSelectedButton.disabled = selectedSegments.size === 0 || workspace.dataset.readonly === 'true';
  };
  if (typeof MutationObserver !== 'undefined') {
    const selectionItem = '[data-timeline-segment],[data-timeline-caption],[data-timeline-overlay]';
    const timelineSelectionObserver = new MutationObserver((records) => {
      if (!records.some(record => [...record.addedNodes, ...record.removedNodes].some(node =>
        node.matches?.(selectionItem) || node.querySelector?.(selectionItem)))) return;
      const keepExisting = (set, selector, key) => {
        const current = new Set([...workspace.querySelectorAll(selector)].map((node) => node.dataset[key]));
        for (const id of set) if (!current.has(id)) set.delete(id);
      };
      keepExisting(selectedSegments, '[data-timeline-segment]', 'segmentId');
      keepExisting(selectedCaptions, '[data-timeline-caption]', 'captionId');
      keepExisting(selectedOverlays, '[data-timeline-overlay]', 'overlayId');
      syncSelection();
    });
    if (currentTimeline()) timelineSelectionObserver.observe(currentTimeline(), { childList: true, subtree: true });
    onPageCleanup(() => timelineSelectionObserver.disconnect());
  }
  const commandValue = (name) => commandForm?.querySelector(`[data-command-${name}]`);
  const submitCommand = ({ action, target = '', before = '', start = 0, end = 0, delta = 0, ids = [], ripple = true, expectedRevision = '', text = '', extra = null }) => {
    if (!commandForm || workspace.dataset.readonly === 'true') return;
    if (commandPending) { showError('A save is still in progress. Wait for it to finish before making another timeline change.'); return; }
    commandValue('action').value = action;
    commandValue('target').value = target;
    commandValue('before').value = before;
    commandValue('start').value = String(start);
    commandValue('end').value = String(end);
    commandValue('delta').value = String(delta);
    const textField = commandValue('text');
    if (textField) textField.value = text;
    for (const name of ['kind', 'track_id', 'parameter', 'automation', 'gain_db', 'mute', 'solo', 'bpm', 'end_bpm', 'beats_per_bar']) {
      const field = commandValue(name);
      if (field) field.value = extra && extra[name] != null ? String(extra[name]) : '';
    }
    let idsField = commandForm.querySelector('[name="ids"]');
    if (!idsField && ids.length) {
      idsField = document.createElement('input');
      idsField.type = 'hidden'; idsField.name = 'ids'; commandForm.append(idsField);
    }
    if (idsField) idsField.value = ids.join(',');
    let rippleField = commandForm.querySelector('[name="ripple"]');
    if (!rippleField) { rippleField = document.createElement('input'); rippleField.type = 'hidden'; rippleField.name = 'ripple'; commandForm.append(rippleField); }
    rippleField.value = String(Boolean(ripple));
    commandPending = true;
    pendingForm = commandForm;
    workspace.dataset.commandPending = 'true';
    const revision = expectedRevision || workspace.querySelector('#stitch-doc-state [data-revision]')?.textContent?.trim();
    if (revision) commandForm.querySelector('[data-editor-revision-field]').value = revision;
    commandForm.requestSubmit();
  };
  const snapBeats = initBeatGrid(workspace, snapInput, atUS, submitCommand);
  const beatAt = (us, width, event) => snapBeats()
    ? snapBeatUS(readBeats(currentTimeline()), us, Math.round(currentDuration() * 1e6), width,
        currentFPS(), Boolean(snapInput?.checked), event.altKey)
    : null;
  const onRowCommand = event => {
    const button = event.target.closest?.('[data-row-command]');
    if (!button) return;
    const row = button.closest('[data-editor-item]');
    const list = button.closest('[data-segment-list]');
    if (!row || !list) return;
    submitCommand({
      action: button.dataset.rowCommand,
      target: row.dataset.editorItem,
      before: button.dataset.before || '',
      delta: Number(button.dataset.delta || 0),
      expectedRevision: list.dataset.segmentRevision,
    });
  };
  workspace.addEventListener('click', onRowCommand);
  onPageCleanup(() => workspace.removeEventListener('click', onRowCommand));
  const releaseCommand = () => {
    commandPending = false;
    pendingForm = null;
    delete workspace.dataset.commandPending;
  };
  if (typeof MutationObserver !== 'undefined') {
    const revisionObserver = new MutationObserver(() => {
      const next = workspace.querySelector('#stitch-doc-state [data-revision]')?.textContent?.trim() || '';
      if (next) observedRevision = next;
    });
    revisionObserver.observe(workspace, { childList: true, characterData: true, subtree: true });
    onPageCleanup(() => revisionObserver.disconnect());
  }
  const commandFetchLifecycle = (event) => {
    const detail = event.detail || {};
    const requestElement = detail.el;
    if (requestElement !== pendingForm && requestElement?.id !== pendingForm?.id) return;
    if (detail.type === 'finished' || detail.type === 'error') {
      if (detail.type === 'error') showError('The timeline change was not saved. The latest project revision is still authoritative.');
      releaseCommand();
    }
  };
  document.addEventListener('datastar-fetch', commandFetchLifecycle);
  onPageCleanup(() => document.removeEventListener('datastar-fetch', commandFetchLifecycle));
  const formStatusLifecycle = (event) => {
    const detail = event.detail || {};
    const owner = detail.el;
    const status = owner?.querySelector?.('[data-request-status]');
    if (!status) return;
    if (detail.type === 'start') {
      delete status.dataset.requestFailed;
      if (errorEl) errorEl.textContent = '';
      status.textContent = 'Saving…';
    } else if (detail.type === 'finished') {
      if (status.dataset.requestFailed === 'true') return;
      const serverError = errorEl?.textContent?.trim() || '';
      status.textContent = serverError;
      if (serverError) status.dataset.requestFailed = 'true';
    } else if (detail.type === 'error') {
      status.dataset.requestFailed = 'true';
      status.textContent = 'Save failed. Your values remain in the form; try again when the connection is available.';
    }
  };
  document.addEventListener('datastar-fetch', formStatusLifecycle);
  onPageCleanup(() => document.removeEventListener('datastar-fetch', formStatusLifecycle));
  const selectTimelineItem = (item, event) => {
    const type = item?.hasAttribute('data-timeline-segment') ? 'segment' : item?.hasAttribute('data-timeline-caption') ? 'caption' : 'overlay';
    const id = item?.dataset[`${type}Id`];
    if (!id) return;
    if (event?.shiftKey || event?.ctrlKey || event?.metaKey) {
      const set = type === 'segment' ? selectedSegments : type === 'caption' ? selectedCaptions : selectedOverlays;
      if (set.has(id)) set.delete(id); else set.add(id);
    } else {
      selectedSegments.clear(); selectedCaptions.clear(); selectedOverlays.clear();
      (type === 'segment' ? selectedSegments : type === 'caption' ? selectedCaptions : selectedOverlays).add(id);
    }
    syncSelection();
    seek(Number(item.dataset.startUs || 0) / 1e6);
    const rowID = type === 'segment' ? `stitch-segment-${id}` : type === 'caption' ? `stitch-caption-${id}` : `stitch-layer-${id}`;
    const inspect = document.querySelector(`#${CSS.escape(rowID)} [data-on\\:click]`);
    if (inspect && !event?.shiftKey && !event?.ctrlKey && !event?.metaKey) inspect.click();
  };
  const handleTimelineClick = (event) => {
    const item = event.target.closest?.('[data-timeline-segment],[data-timeline-caption],[data-timeline-overlay]');
    if (!item || !workspace.contains(item) || event.target.closest?.('[data-trim-edge]')) return;
    selectTimelineItem(item, event);
  };
  workspace.addEventListener('click', handleTimelineClick);
  const selectedSegmentNode = () => {
    const id = [...selectedSegments][0];
    if (!id) return null;
    return [...workspace.querySelectorAll('[data-timeline-segment]')].find((node) => node.dataset.segmentId === id) || null;
  };
  const hardCutTarget = (segment) => {
    if (!segment) return null;
    return [...workspace.querySelectorAll('[data-timeline-segment]')].find((node) => Number(node.dataset.startUs) === Number(segment.dataset.endUs)) || null;
  };
  workspace.querySelector('[data-action="split-selected"]')?.addEventListener('click', () => {
    const segment = selectedSegmentNode();
    if (!segment) return;
    const splitAt = Math.round((player?.currentTime || 0) * 1e6) - Number(segment.dataset.startUs || 0);
    if (splitAt > 0 && splitAt < Number(segment.dataset.endUs || 0) - Number(segment.dataset.startUs || 0)) submitCommand({ action: 'split_segment', target: segment.dataset.segmentId, delta: splitAt });
  });
  const bindSplitCut = (actionName, editorAction) => {
    workspace.querySelector(`[data-action="${actionName}"]`)?.addEventListener('click', () => {
      const button = workspace.querySelector(`[data-action="${actionName}"]`);
      const segment = selectedSegmentNode();
      if (!segment) { showError('Select the outgoing clip first.'); return; }
      if (!hardCutTarget(segment)) { showError('This cut needs a hard cut into the next clip.'); return; }
      const ms = Number(button?.dataset.splitMs || 250);
      submitCommand({ action: editorAction, target: segment.dataset.segmentId, delta: Math.round(ms * 1000) });
    });
  };
  bindSplitCut('j-cut', 'split_edit_j');
  bindSplitCut('l-cut', 'split_edit_l');
  workspace.querySelector('[data-action="bleep-playhead"]')?.addEventListener('click', () => {
    const button = workspace.querySelector('[data-action="bleep-playhead"]');
    const start = player?.currentTime || 0;
    const ms = Number(button?.dataset.bleepMs || 400);
    submitCommand({ action: 'upsert_censor_mark', start, end: start + ms / 1000, text: button?.dataset.bleepLabel || 'bleep' });
  });
  workspace.addEventListener('click', (event) => {
    const mark = event.target.closest?.('[data-censor-mark]');
    if (!mark || !workspace.contains(mark) || !event.shiftKey) return;
    event.preventDefault();
    submitCommand({ action: 'delete_censor_mark', target: mark.dataset.markId || '' });
  });
  duplicateSelectedButton?.addEventListener('click', () => {
    const id = [...selectedSegments][0];
    if (id) submitCommand({ action: 'duplicate_segment', target: id });
  });
  removeSelectedButton?.addEventListener('click', () => submitCommand({ action: 'remove_segment', ids: [...selectedSegments], ripple: true }));
  removeGapSelectedButton?.addEventListener('click', () => submitCommand({ action: 'remove_segment', ids: [...selectedSegments], ripple: false }));
  workspace.addEventListener('click', (event) => {
    const ruler = event.target.closest?.('.timeline-ruler-content');
    if (!player || !currentDuration()) return;
    if (!ruler || !workspace.contains(ruler)) return;
    const rect = ruler.getBoundingClientRect();
    const x = event.clientX - rect.left;
    if (rect.width <= 0 || x < 0 || x > rect.width) return;
    const target = x / rect.width * currentDuration();
    const snapped = snapInput?.checked ? Math.round(target * currentFPS()) / currentFPS() : target;
    const beat = beatAt(target * 1e6, rect.width, event);
    seek(beat == null ? snapped : beat / 1e6);
  });
  const applyZoom = (value) => {
    timelineScale = Math.max(0.001, Math.min(2000, value));
    if (zoom) zoom.value = String(timelineScale);
    const contentWidth = Math.max(1, currentDuration() * timelineScale);
    currentTrackList()?.style.setProperty('--timeline-content', `${contentWidth}px`);
    currentTimeline()?.style.setProperty('--timeline-content', `${contentWidth}px`);
    updateReadout();
  };
  zoom?.addEventListener('input', () => applyZoom(Number(zoom.value)));
  workspace.querySelector('[data-action="zoom-in"]')?.addEventListener('click', () => { applyZoom(timelineScale * 1.2); saveWorkspacePrefs(); });
  workspace.querySelector('[data-action="zoom-out"]')?.addEventListener('click', () => { applyZoom(timelineScale / 1.2); saveWorkspacePrefs(); });
  workspace.querySelector('[data-action="fit"]')?.addEventListener('click', () => {
    // Keep the end marker and its time label inside the visible viewport.
    const width = Math.max(1, (currentTimeline()?.clientWidth || 1) - timelineGutter() - 64);
    applyZoom(timelineScaleForRange(width, 0, currentDuration() * 1e6));
    if (currentTimeline()) currentTimeline().scrollLeft = 0;
    saveWorkspacePrefs();
  });
  workspace.querySelector('[data-action="fit-selection"]')?.addEventListener('click', () => {
    const clips = [...workspace.querySelectorAll('[data-timeline-segment]')].filter((node) => selectedSegments.has(node.dataset.segmentId));
    if (!clips.length) return;
    const from = Math.min(...clips.map((node) => Number(node.dataset.startUs || 0)));
    const to = Math.max(...clips.map((node) => Number(node.dataset.endUs || 0)));
    const width = Math.max(1, (currentTimeline()?.clientWidth || 1) - timelineGutter());
    applyZoom(timelineScaleForRange(width, from, to));
    currentTimeline()?.scrollTo({ left: Math.max(0, from / 1e6 * timelineScale), behavior: 'smooth' });
    saveWorkspacePrefs();
  });
  zoom?.addEventListener('change', saveWorkspacePrefs);
  const setTimelineHeight = (height) => {
    const next = Math.max(112, Math.min(window.innerHeight * 0.58, height));
    workspace.style.setProperty('--stitch-timeline-height', `${next}px`);
    saveWorkspacePrefs();
  };
  let dividerDrag = null;
  divider?.addEventListener('pointerdown', (event) => {
    dividerDrag = { y: event.clientY, height: currentTimeline()?.getBoundingClientRect().height || 220 };
    divider.setPointerCapture(event.pointerId);
    event.preventDefault();
  });
  divider?.addEventListener('pointermove', (event) => {
    if (!dividerDrag) return;
    setTimelineHeight(dividerDrag.height - (event.clientY - dividerDrag.y));
  });
  divider?.addEventListener('pointerup', () => { dividerDrag = null; });
  divider?.addEventListener('pointercancel', () => { dividerDrag = null; });
  divider?.addEventListener('keydown', (event) => {
    if (!['ArrowUp', 'ArrowDown', 'Home', 'End'].includes(event.key)) return;
    event.preventDefault();
    const height = currentTimeline()?.getBoundingClientRect().height || 220;
    setTimelineHeight(event.key === 'Home' ? 112 : event.key === 'End' ? window.innerHeight * 0.58 : height + (event.key === 'ArrowUp' ? 24 : -24));
  });
  const timelinePointUS = (event, track = 'sequence') => {
    const lane = event.target.closest?.(`[data-track-lane="${track}"]`) || currentTrackList()?.querySelector(`[data-track-lane="${track}"]`);
    if (!lane) return 0;
    const rect = lane.getBoundingClientRect();
    const ratio = Math.max(0, Math.min(1, (event.clientX - rect.left) / Math.max(1, rect.width)));
    const beat = beatAt(ratio * currentDuration() * 1e6, rect.width, event);
    if (beat != null) return beat;
    const candidatesUS = [];
    workspace.querySelectorAll('[data-timeline-segment],[data-timeline-caption],[data-timeline-overlay]').forEach((item) => {
      if (item === event.target.closest?.('[data-timeline-segment],[data-timeline-caption],[data-timeline-overlay]')) return;
      candidatesUS.push(Number(item.dataset.startUs), Number(item.dataset.endUs));
    });
    return snapTimelinePointUS({ ratio, durationUS: currentDuration() * 1e6, candidatesUS,
      playheadUS: player?.currentTime != null ? player.currentTime * 1e6 : null,
      fps: currentFPS(), viewportWidth: rect.width, bypass: event.altKey, snapToFrames: Boolean(snapInput?.checked) || event.altKey });
  };
  let timelinePointer = null;
  workspace.addEventListener('pointerdown', (event) => {
    const clip = event.target.closest?.('[data-timeline-segment],[data-timeline-caption],[data-timeline-overlay]');
    if (!clip || event.button !== 0 || workspace.dataset.readonly === 'true') return;
    if (commandPending) { showError('A save is still in progress. Wait for it to finish before editing the timeline.'); return; }
    const edge = event.target.closest?.('[data-trim-edge]');
    const type = clip.hasAttribute('data-timeline-segment') ? 'segment' : clip.hasAttribute('data-timeline-caption') ? 'caption' : 'overlay';
    const id = clip.dataset[`${type}Id`];
    const track = type === 'segment' ? 'sequence' : type === 'caption' ? 'captions' : 'overlays';
    const start = Number(clip.dataset.startUs || 0);
    timelinePointer = { id, type, track, clip, revision: workspace.querySelector('#stitch-doc-state [data-revision]')?.textContent?.trim() || observedRevision, edge: edge?.dataset.trimEdge || '', x: event.clientX, y: event.clientY, pointerUS: timelinePointUS(event, track), start, end: Number(clip.dataset.endUs || 0), sourceInUS: type === 'segment' ? Number(clip.dataset.sourceInUs || 0) : start, originalLeft: clip.style.left, originalWidth: clip.style.width, moved: false };
    clip.setPointerCapture?.(event.pointerId);
    if (edge) event.preventDefault();
  });
  workspace.addEventListener('pointermove', (event) => {
    if (!timelinePointer) return;
    if (Math.abs(event.clientX - timelinePointer.x) > 5 || Math.abs(event.clientY - timelinePointer.y) > 5) timelinePointer.moved = true;
    if (!timelinePointer.moved) return;
    const targetUS = timelinePointUS(event, timelinePointer.track);
    const preview = timelinePointer.edge ? trimSegmentRange({ edge: timelinePointer.edge, originalStartUS: timelinePointer.start, originalEndUS: timelinePointer.end, pointerUS: targetUS, sourceInUS: timelinePointer.sourceInUS, maxEndUS: timelinePointer.type === 'segment' ? null : currentDuration() * 1e6, fps: currentFPS() }) : null;
    if (!timelinePointer.edge && timelinePointer.type !== 'segment') {
      let delta = targetUS - timelinePointer.pointerUS;
      // A move snaps the leading edge, regardless of where the pointer grabbed the item.
      if (snapBeats() && !event.altKey) {
        const width = timelinePointer.clip.closest('[data-track-lane]')?.getBoundingClientRect().width;
        if (width > 0) {
          delta = Math.round((event.clientX - timelinePointer.x) * currentDuration() * 1e6 / width);
          const startUS = timelinePointer.start + delta;
          const beat = beatAt(startUS, width, event);
          if (beat != null) delta = beat - timelinePointer.start;
          else if (snapInput?.checked) delta = Math.round(Math.round(startUS * currentFPS() / 1e6) * 1e6 / currentFPS()) - timelinePointer.start;
        }
      }
      const nextStart = Math.max(0, Math.min(Math.max(0, Math.round(currentDuration() * 1e6) - (timelinePointer.end - timelinePointer.start)), timelinePointer.start + delta));
      timelinePointer.preview = { startUS: nextStart, endUS: nextStart + timelinePointer.end - timelinePointer.start };
      const clip = timelinePointer.clip;
      clip.style.left = `${nextStart / Math.max(1, currentDuration() * 1e6) * 100}%`;
      return;
    }
    if (!preview) return;
    timelinePointer.preview = preview;
    const clip = timelinePointer.clip;
    clip.style.left = `${Math.max(0, (timelinePointer.start / 1e6 + preview.startSeconds) / Math.max(0.001, currentDuration()) * 100)}%`;
    clip.style.width = `${Math.max(0.1, (preview.endSeconds - preview.startSeconds) / Math.max(0.001, currentDuration()) * 100)}%`;
  });
  workspace.addEventListener('pointerup', (event) => {
    if (!timelinePointer) return;
    const drag = timelinePointer;
    timelinePointer = null;
    if (drag.type !== 'segment' && drag.moved) {
      const form = document.getElementById(drag.type === 'caption' ? `stitch-caption-style-${drag.id}` : `stitch-overlay-${drag.id}`);
      if (form && drag.preview) {
        if (commandPending) { showError('A save is still in progress. Wait for it to finish before editing the timeline.'); drag.clip.style.left = drag.originalLeft; drag.clip.style.width = drag.originalWidth; return; }
        commandPending = true;
        pendingForm = form;
        workspace.dataset.commandPending = 'true';
        const revisionField = form.querySelector('[data-editor-revision-field]');
        if (drag.revision && revisionField) revisionField.value = drag.revision;
        if (drag.type === 'caption') {
          const start = drag.preview.startUS ?? Math.max(0, drag.start + Math.round(drag.preview.startSeconds * 1e6));
          const end = drag.preview.endUS ?? (drag.start + Math.round(drag.preview.endSeconds * 1e6));
          form.querySelector('[name="caption_start_seconds"]').value = (start / 1e6).toFixed(6);
          form.querySelector('[name="caption_end_seconds"]').value = (end / 1e6).toFixed(6);
        } else {
          const start = drag.preview.startUS ?? Math.max(0, drag.start + Math.round(drag.preview.startSeconds * 1e6));
          const end = drag.preview.endUS ?? (drag.start + Math.round(drag.preview.endSeconds * 1e6));
          form.querySelector('[name="start_seconds"]').value = String(start / 1e6);
          form.querySelector('[name="end_seconds"]').value = String(end / 1e6);
        }
        const previousNoValidate = form.noValidate;
        form.noValidate = true;
        try { form.requestSubmit(); } finally { form.noValidate = previousNoValidate; }
      } else {
        drag.clip.style.left = drag.originalLeft;
        drag.clip.style.width = drag.originalWidth;
        showError(`The ${drag.type} editor is unavailable. Its timeline change was canceled.`);
      }
      drag.clip.style.left = drag.originalLeft;
      drag.clip.style.width = drag.originalWidth;
      return;
    }
    if (drag.edge && drag.preview) {
      drag.clip.style.left = drag.originalLeft;
      drag.clip.style.width = drag.originalWidth;
      submitCommand({ action: 'trim_segment', target: drag.id, start: drag.preview.startSeconds, end: drag.preview.endSeconds, expectedRevision: drag.revision });
      return;
    }
    if (!drag.moved) return;
    if (selectedSegments.size > 1 && selectedSegments.has(drag.id)) {
      showError('Grouped reorder is not available yet. Select one clip to reorder it.');
      return;
    }
    const target = document.elementFromPoint(event.clientX, event.clientY)?.closest?.('[data-timeline-segment]');
    if (!target || target.dataset.segmentId === drag.id) return;
    const lane = target.closest('[data-track-lane="sequence"]');
    if (!lane) return;
    const rect = target.getBoundingClientRect();
    const before = event.clientX < rect.left + rect.width / 2 ? target.dataset.segmentId : (target.nextElementSibling?.dataset.segmentId || '');
    submitCommand({ action: 'reorder_segments', target: drag.id, before, expectedRevision: drag.revision });
  });
  workspace.addEventListener('pointercancel', () => {
    if (!timelinePointer) return;
    timelinePointer.clip.style.left = timelinePointer.originalLeft;
    timelinePointer.clip.style.width = timelinePointer.originalWidth;
    timelinePointer = null;
  });
  workspace.addEventListener('keydown', (event) => {
    if (event.target.closest?.('input,textarea,select,[contenteditable="true"]')) return;
    if (!event.ctrlKey && !event.metaKey && !event.altKey && ['+', '=', '-', '_'].includes(event.key)) {
      event.preventDefault();
      const action = event.key === '+' || event.key === '=' ? 'zoom-in' : 'zoom-out';
      workspace.querySelector(`[data-action="${action}"]`)?.click();
      return;
    }
    const focusedClip = event.target.closest?.('[data-timeline-segment],[data-timeline-caption],[data-timeline-overlay]');
    if (focusedClip && (event.key === 'Enter' || event.key === ' ')) {
      event.preventDefault();
      selectTimelineItem(focusedClip, event);
    } else if (event.key === 'Delete' && selectedSegments.size) {
      event.preventDefault();
      submitCommand({ action: 'remove_segment', ids: [...selectedSegments], ripple: true });
    } else if ((event.key === 's' || event.key === 'S') && selectedSegments.size === 1) {
      const id = [...selectedSegments][0];
      const segment = [...workspace.querySelectorAll('[data-timeline-segment]')].find((node) => node.dataset.segmentId === id);
      const delta = Math.round((player?.currentTime || 0) * 1e6) - Number(segment?.dataset.startUs || 0);
      if (segment && delta > 0 && delta < Number(segment.dataset.endUs || 0) - Number(segment.dataset.startUs || 0)) {
        event.preventDefault();
        submitCommand({ action: 'split_segment', target: id, delta });
      }
    } else if (event.key === 'Escape' && (selectedSegments.size || selectedCaptions.size || selectedOverlays.size || timelinePointer)) {
      if (timelinePointer) {
        timelinePointer.clip.style.left = timelinePointer.originalLeft;
        timelinePointer.clip.style.width = timelinePointer.originalWidth;
        timelinePointer = null;
      }
      selectedSegments.clear(); selectedCaptions.clear(); selectedOverlays.clear(); syncSelection();
    }
  });
  exportDialog?.addEventListener('click', (event) => { if (event.target.closest('[data-export-close]')) exportDialog.close(); });
  exportDialog?.addEventListener('click', (event) => {
    if (event.target.closest('a[href="#settings"]')) exportDialog.close();
  });
  workspace.querySelector('[data-action="export"]')?.addEventListener('click', () => { if (!exportDialog?.open) exportDialog?.showModal(); });
  workspace.querySelector('[data-export-close]')?.addEventListener('click', () => exportDialog?.close());
  if (location.hash === '#exports') exportDialog?.showModal();
  const cleanupTracks = initStitchTracks(workspace, player, submitCommand);
  syncSelection();
  player?.on('timeupdate', updateReadout).on('load', () => { applyZoom(timelineScale); updateReadout(); }).on('pause', updateReadout).on('play', updateReadout).on('playstatechange', () => updateReadout()).on('error', showError);
  applyZoom(timelineScale);
  updateReadout();
  let cleanedUp = false;
  let pageObserver = null;
  const cleanup = () => {
    if (cleanedUp) return;
    cleanedUp = true;
    lastProxy = null;
    renderController?.abort();
    detachLiveControls();
    player?.destroy();
    cleanupWaveforms?.();
    cleanupLookPreview?.();
    cleanupSources?.();
    cleanupLayers?.();
    cleanupTimelineView?.();
    cleanupTracks?.();
    clearFrame();
    if (proxyURL) URL.revokeObjectURL(proxyURL);
    const video = workspace.querySelector('[data-proxy-preview-video]');
    video?.pause();
    video?.removeAttribute('src');
    video?.load();
    pageObserver?.disconnect();
    workspace.removeEventListener('click', handleTransportClick);
    workspace.removeEventListener('submit', capturePlayhead, true);
    workspace.removeEventListener('click', previewMotion);
    workspace.removeEventListener('click', handleTimelineClick);
    window.removeEventListener('pagehide', cleanup);
  };
  pageObserver = typeof MutationObserver === 'undefined' ? null : new MutationObserver(() => {
    if (!workspace.isConnected) {
      cleanup();
      pageObserver.disconnect();
    }
  });
  pageObserver?.observe(document.documentElement, { childList: true, subtree: true });
  window.addEventListener('pagehide', cleanup, { once: true });
  onPageCleanup(cleanup);
}
