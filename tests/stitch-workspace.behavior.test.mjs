import test from 'node:test';
import assert from 'node:assert/strict';
import { readFile } from 'node:fs/promises';

const [client, workspace, preview] = await Promise.all([
  readFile(new URL('../static/js/stitch-workspace.js', import.meta.url), 'utf8'),
  readFile(new URL('../cmd/web/templates/stitch_workspace.templ', import.meta.url), 'utf8'),
  readFile(new URL('../cmd/web/templates/stitch_live_preview.templ', import.meta.url), 'utf8'),
]);

test('visible workspace tools and inspector use server rendered DataStar state', () => {
  assert.match(workspace, /active_tab:\(\['edit','sources','captions','layers','assist','youtube','settings'\]\.includes\(location\.hash\.slice\(1\)\) \? location\.hash\.slice\(1\) : 'edit'\)/);
  assert.match(workspace, /href="#settings"[^>]*data-tab="settings"[^>]*\$active_tab = 'settings'/);
  assert.match(workspace, /<details open id="stitch-settings-panel"[^>]*data-panel="settings"[^>]*\$active_tab !== 'settings'/);
  assert.match(workspace, /data-on:hashchange__window=.*location\.hash\.slice\(1\).*: 'edit'/);
  assert.match(workspace, /@stitchWorkspaceTool\("captions", "Captions"/);
  assert.match(workspace, /\$active_tab = '%s'; \$tools_open = true/);
  assert.match(workspace, /data-attr:hidden="\$active_tab !== 'captions'/);
  assert.match(workspace, /data-on:click="\$tools_open = !\$tools_open"/);
  assert.match(workspace, /data-class:tools-open="\$tools_open"/);
  assert.doesNotMatch(client, /data-tab.*addEventListener|data-tools-(?:toggle|close).*addEventListener/);
});

test('live panes are stable SSR media reused by the playback synchronizer', () => {
  assert.match(preview, /for pane := 0; pane < 3; pane\+\+/);
  assert.match(preview, /data-live-video data-preview-video/);
  assert.match(preview, /data-live-panes data-ignore-morph/);
  assert.match(preview, /data-live-pane-state/);
  assert.match(client, /new StitchLivePlayback\(workspace\)/);
  assert.doesNotMatch(client, /createElement\(['"]video/);
  assert.doesNotMatch(preview, /data-proxy-video|data-frame-preview\s/);
});

test('editor teardown aborts outstanding previews during DataStar navigation', () => {
  assert.match(client, /pageFetch\(url/);
  assert.match(client, /controller\.signal\.aborted/);
  assert.match(client, /onPageCleanup\(cleanup\)/);
  assert.match(client, /!workspace\.isConnected/);
  assert.match(client, /renderController\?\.abort\(\)/);
});

test('project title revision field participates in local revision updates', () => {
  assert.match(workspace, /id="stitch-project-title"[\s\S]*@StitchEditorRevisionField\(revision\)/);
});
