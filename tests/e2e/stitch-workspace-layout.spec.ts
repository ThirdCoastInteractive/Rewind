import { test, expect } from '@playwright/test';
import type { Page, TestInfo } from '@playwright/test';
import { createServer } from 'node:http';
import { execFileSync } from 'node:child_process';
import { mkdtemp, readFile, rm } from 'node:fs/promises';
import { tmpdir } from 'node:os';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

const root = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '../..');
let server: ReturnType<typeof createServer>;
let baseURL = '';
let fixtureDir = '';
let landscapeHTML = '';
let libraryHTML = '';
let libraryResults = '';
let clipsHTML = '';
let clipResults = '';
let clipArchived = '';

test.beforeAll(async () => {
  test.setTimeout(120_000);
  fixtureDir = await mkdtemp(path.join(tmpdir(), 'stitch-workspace-'));
  const fixturePath = path.join(fixtureDir, 'workspace.html');
  const landscapePath = path.join(fixtureDir, 'workspace-landscape.html');
  const libraryPath = path.join(fixtureDir, 'library.html');
  const libraryResultsPath = path.join(fixtureDir, 'library-results.html');
  const clipsPath = path.join(fixtureDir, 'clips.html');
  execFileSync('go', ['test', './cmd/web/templates', '-run', '^(TestStitchWorkspaceRendersPreviewTransportControls|TestStitchLibraryBrowserFixture|TestClipLibraryBrowserFixture)$', '-count=1'], {
    cwd: root,
    env: { ...process.env, STITCH_UI_PREVIEW_PATH: fixturePath, STITCH_UI_LANDSCAPE_PREVIEW_PATH: landscapePath, STITCH_LIBRARY_PREVIEW_PATH: libraryPath, STITCH_LIBRARY_RESULTS_PATH: libraryResultsPath, CLIP_LIBRARY_PREVIEW_PATH: clipsPath },
    stdio: 'inherit',
  });
  let html = await readFile(fixturePath, 'utf8');
  html = html.replace(/<script[^>]+src="[^"]*\/static\/dist\/main\.js[^"]*"[^>]*><\/script>/g, '');
  html = html.replace(/<link[^>]+href="[^"]*\/static\/dist\/stitch-workspace\.css[^"]*"[^>]*\/?\s*>/g, '<link rel="stylesheet" href="/static/css/stitch-workspace.css">');
  html = html.replace(/<script[^>]+src="[^"]*\/static\/dist\/stitch-workspace\.js[^"]*"[^>]*><\/script>/g, '<script type="module">import "/static/js/stitch-workspace.js"</script>');
  html = html.replace('<div class="stitch-workspace"', '<div class="stitch-workspace" data-fixture-preview');
  html = html.replace('</head>', '<style>.stitch-workspace[data-fixture-preview] .stitch-live-canvas{background:linear-gradient(135deg,#17202a 0 28%,#314e52 28% 52%,#c79a62 52% 68%,#1c2429 68%);}.stitch-workspace[data-fixture-preview] .stitch-live-canvas:after{content:"STITCH PREVIEW";position:absolute;inset:45% 0 auto;text-align:center;color:#fff;font:700 1rem sans-serif;letter-spacing:.2em;text-shadow:0 1px 8px #000;pointer-events:none;}</style></head>');
  html = html.replace(/\sdata-init="[^"]*events[^"]*"/g, '');
  landscapeHTML = await readFile(landscapePath, 'utf8');
  landscapeHTML = landscapeHTML.replace(/<script[^>]+src="[^"]*\/static\/dist\/main\.js[^"]*"[^>]*><\/script>/g, '');
  landscapeHTML = landscapeHTML.replace(/<link[^>]+href="[^"]*\/static\/dist\/stitch-workspace\.css[^"]*"[^>]*\/?\s*>/g, '<link rel="stylesheet" href="/static/css/stitch-workspace.css">');
  landscapeHTML = landscapeHTML.replace(/<script[^>]+src="[^"]*\/static\/dist\/stitch-workspace\.js[^"]*"[^>]*><\/script>/g, '<script type="module">import "/static/js/stitch-workspace.js"</script>');
  landscapeHTML = landscapeHTML.replace(/\sdata-init="[^"]*events[^"]*"/g, '');
  libraryHTML = await readFile(libraryPath, 'utf8');
  libraryHTML = libraryHTML.replace(/<script[^>]+src="[^"]*\/static\/dist\/main\.js[^" ]*"[^>]*><\/script>/g, '<script type="module">import "/static/js/lib/stitch-library.js"; import "/static/js/lib/studio-library.js";</script>');
  libraryHTML = libraryHTML.replace('</head>', '<link rel="stylesheet" href="/static/css/studio-libraries.css"></head>');
  libraryResults = (await readFile(libraryResultsPath, 'utf8')).replace(/\s+/g, ' ');
  clipsHTML = (await readFile(clipsPath, 'utf8')).replace(/<script[^>]+src="[^"]*\/static\/dist\/main\.js[^" ]*"[^>]*><\/script>/g, '<script type="module">import "/static/js/lib/studio-library.js"; import "/static/js/lib/navigation.js";</script>');
  clipResults = (await readFile(`${clipsPath}.results`, 'utf8')).replace(/\s+/g, ' ');
  clipArchived = (await readFile(`${clipsPath}.archived`, 'utf8')).replace(/\s+/g, ' ');
  server = createServer(async (request, response) => {
    const url = new URL(request.url || '/', 'http://localhost');
    if (url.pathname.startsWith('/static/')) {
      const file = path.resolve(root, `.${decodeURIComponent(url.pathname)}`);
      if (!file.startsWith(path.join(root, 'static') + path.sep)) { response.writeHead(403).end(); return; }
      try {
        const body = await readFile(file);
        response.writeHead(200, { 'content-type': file.endsWith('.css') ? 'text/css' : file.endsWith('.js') ? 'text/javascript' : 'application/octet-stream' });
        response.end(body);
      } catch { response.writeHead(404).end(); }
      return;
    }
    if (url.pathname.endsWith('/events')) { response.writeHead(204).end(); return; }
    if (url.pathname.endsWith('/inspector')) { response.writeHead(204).end(); return; }
    if (url.pathname.endsWith('/render-jobs/html')) {
      (server as any).exportListRequests++;
      response.writeHead(200, { 'content-type': 'text/event-stream', 'cache-control': 'no-cache' });
      response.end(`event: datastar-patch-elements\ndata: selector #stitch-export-list\ndata: elements <div id="stitch-export-list" class="stitch-list" data-init="@get('/api/stitch/projects/preview/render-jobs/html', {filterSignals:{include:/^$/}})"><p>No exports yet.</p></div>\n\n`);
      return;
    }
    if (url.pathname.endsWith('/exports/html') && request.method === 'POST') {
      let body = '';
      for await (const chunk of request) body += chunk.toString();
      const payload = new URLSearchParams(body);
      (server as any).exportRequests.push(payload);
      if ((server as any).failNextExport) {
        (server as any).failNextExport = false;
        response.writeHead(500, { 'content-type': 'text/plain' });
        response.end('fixture response lost');
        return;
      }
      response.writeHead(200, { 'content-type': 'text/event-stream', 'cache-control': 'no-cache' });
      response.end(`event: datastar-patch-elements\ndata: selector #stitch-export-operation-token\ndata: elements <span id="stitch-export-operation-token" hidden><input type="hidden" name="operation_key" data-export-operation-key value="rotated-operation-key"><input type="hidden" name="operation_revision" data-export-operation-revision value="${payload.get('operation_revision')}"></span>\n\n`);
      return;
    }
    if (url.pathname === '/api/videos/source-1/thumbnail') {
      response.writeHead(200, { 'content-type': 'image/svg+xml', 'cache-control': 'private, max-age=86400' });
      response.end('<svg xmlns="http://www.w3.org/2000/svg" width="160" height="90" viewBox="0 0 160 90"><rect width="160" height="90" fill="#314e52"/><path d="M0 78 48 35l30 24 35-38 47 44v25H0" fill="#c79a62"/><circle cx="122" cy="24" r="12" fill="#e8c77a"/></svg>');
      return;
    }
    if (url.pathname === '/api/videos/source-1/waveform/waveform.json') {
      (server as any).waveformRequests++;
      const manifest = Buffer.from(JSON.stringify({ bucket_ms: 10, duration_seconds: 3, peaks_path: '/waveform/peaks.i16' }));
      response.writeHead(200, { 'content-type': 'application/json', 'content-length': String(manifest.byteLength) });
      response.end(manifest);
      return;
    }
    if (url.pathname === '/api/videos/source-1/waveform/peaks.i16') {
      (server as any).waveformRequests++;
      const range = /^bytes=(\d+)-(\d+)$/.exec(request.headers.range || '');
      if (!range) { response.writeHead(416).end(); return; }
      const start = Number(range[1]);
      const end = Number(range[2]);
      const bytes = Buffer.alloc(end - start + 1);
      const view = new DataView(bytes.buffer, bytes.byteOffset, bytes.byteLength);
      for (let offset = 0; offset + 1 < bytes.byteLength; offset += 2) view.setInt16(offset, 12_000, true);
      response.writeHead(206, { 'content-type': 'application/octet-stream', 'content-range': `bytes ${start}-${end}/600`, 'content-length': String(bytes.byteLength) });
      response.end(bytes);
      return;
    }
    if (url.pathname === '/stitch' && url.searchParams.get('results') === '1') {
      response.writeHead(200, { 'content-type': 'text/event-stream', 'cache-control': 'no-cache' });
      response.end(`event: datastar-patch-elements\ndata: selector #stitch-library-results\ndata: elements ${libraryResults}\n\nevent: datastar-patch-signals\ndata: signals {"stitchLibraryLoading":false,"stitchLibraryFailed":false}\n\n`);
      return;
    }
    if (url.pathname === '/clips' && url.searchParams.get('results') === '1') {
      const html = (server as any).clipArchived ? clipArchived : clipResults;
      response.writeHead(200, { 'content-type': 'text/event-stream', 'cache-control': 'no-cache' });
      response.end(`event: datastar-patch-elements\ndata: selector #studio-library-results\ndata: elements ${html}\n\nevent: datastar-patch-signals\ndata: signals {"studioLibraryLoading":false,"studioLibraryFailed":false}\n\nevent: datastar-patch-elements\ndata: mode append\ndata: selector body\ndata: elements <script>window.RewindStudioLibrary.applied('/clips?q=interview')</script>\n\n`);
      return;
    }
    if (request.method === 'POST' && ['/clips/archive', '/stitch/export-selected'].includes(url.pathname)) {
      if (!(server as any).failedLibraryActions.has(url.pathname)) {
        (server as any).failedLibraryActions.add(url.pathname);
        response.writeHead(500).end();
        return;
      }
      response.writeHead(200, { 'content-type': 'text/event-stream', 'cache-control': 'no-cache' });
      if (url.pathname === '/clips/archive') {
        (server as any).clipArchived = true;
        response.end('event: datastar-patch-elements\ndata: selector #studio-library-archive\ndata: elements <div id="studio-library-archive" class="ui-action-feedback"><p role="status">Archived 1 clip.</p></div>\n\nevent: datastar-patch-elements\ndata: mode append\ndata: selector body\ndata: elements <script>window.RewindStudioLibrary.refreshClips()</script>\n\n');
      } else {
        response.end('event: datastar-patch-elements\ndata: selector #stitch-export-selected-notice\ndata: elements <div id="stitch-export-selected-notice" class="ui-action-feedback"><p role="status">Requested 1 export.</p></div>\n\n');
      }
      return;
    }
    if (url.pathname === '/clips') {
      response.writeHead(200, { 'content-type': 'text/html' }).end(clipsHTML);
      return;
    }
    if (url.pathname === '/__defer') { (server as any).deferCommands = url.searchParams.get('value') === '1'; response.writeHead(204).end(); return; }
    if (url.pathname === '/__stale') { (server as any).staleNext = true; (server as any).currentRevision = 2; response.writeHead(204).end(); return; }
    if (url.pathname === '/__revision') { (server as any).currentRevision = 2; response.writeHead(204).end(); return; }
    if (url.pathname === '/__fail') { (server as any).failNext = true; response.writeHead(204).end(); return; }
    if (url.pathname === '/__finish') {
      (server as any).pendingCommandResponse?.();
      (server as any).pendingCommandResponse = null;
      (server as any).deferCommands = false;
      response.writeHead(204).end(); return;
    }
    if (url.pathname.endsWith('/commands') && request.method === 'POST') {
      let body = '';
      for await (const chunk of request) body += chunk.toString();
      (server as any).commands.push(new URLSearchParams(body));
      const form = new URLSearchParams(body);
      if ((server as any).failNext) {
        (server as any).failNext = false;
        response.writeHead(500, { 'content-type': 'text/plain' });
        response.end('fixture request failed');
        return;
      }
      if ((server as any).staleNext || form.get('expected_revision') !== String((server as any).currentRevision)) {
        (server as any).staleNext = false;
        const revision = (server as any).currentRevision;
        response.writeHead(200, { 'content-type': 'text/event-stream', 'cache-control': 'no-cache' });
        response.end(`event: datastar-patch-elements\ndata: selector #stitch-doc-state\ndata: elements <div id="stitch-doc-state" class="stitch-doc-state"><span data-sync-state>Saved</span><span data-revision>${revision}</span></div>\n\nevent: datastar-patch-elements\ndata: selector #stitch-editor-error\ndata: elements <p id="stitch-editor-error" class="stitch-error" role="alert">Revision conflict. The stale command was not applied. The editor has been refreshed to revision ${revision}; review the latest state before editing further.</p>\n\n`);
        return;
      }
      const finish = () => {
        (server as any).currentRevision++;
        response.writeHead(200, { 'content-type': 'text/event-stream', 'cache-control': 'no-cache' });
        response.end(`event: datastar-patch-elements\ndata: selector #stitch-doc-state\ndata: elements <div id="stitch-doc-state" class="stitch-doc-state"><span data-sync-state>Saved</span><span data-revision>${(server as any).currentRevision}</span></div>\n\n`);
      };
      if ((server as any).deferCommands) (server as any).pendingCommandResponse = finish;
      else finish();
      return;
    }
    if (url.pathname === '/landscape' || url.pathname === '/') {
      response.writeHead(200, { 'content-type': 'text/html' });
      response.end(url.pathname === '/landscape' ? landscapeHTML : html);
      return;
    }
    if (url.pathname === '/library') {
      response.writeHead(200, { 'content-type': 'text/html' });
      response.end(libraryHTML);
      return;
    }
    response.writeHead(204).end();
  });
  (server as any).commands = [];
  (server as any).deferCommands = false;
  (server as any).currentRevision = 1;
  (server as any).staleNext = false;
  (server as any).failNext = false;
  (server as any).exportListRequests = 0;
  (server as any).exportRequests = [];
  (server as any).failNextExport = false;
  (server as any).waveformRequests = 0;
  await new Promise<void>((resolve) => server.listen(0, '127.0.0.1', resolve));
  const address = server.address();
  if (!address || typeof address === 'string') throw new Error('fixture server failed to bind');
  baseURL = `http://127.0.0.1:${address.port}`;
}, 120_000);

test.beforeEach(() => {
  (server as any).commands = [];
  (server as any).deferCommands = false;
  (server as any).currentRevision = 1;
  (server as any).staleNext = false;
  (server as any).failNext = false;
  (server as any).exportListRequests = 0;
  (server as any).exportRequests = [];
  (server as any).failNextExport = false;
  (server as any).waveformRequests = 0;
  (server as any).pendingCommandResponse = null;
  (server as any).failedLibraryActions = new Set();
  (server as any).clipArchived = false;
});

test.afterAll(async () => {
  if (server) await new Promise<void>((resolve, reject) => server.close((error) => error ? reject(error) : resolve()));
  if (fixtureDir) await rm(fixtureDir, { recursive: true, force: true });
});

test('workspace fills viewport, keeps ruler and clips aligned at fit zoom, and uses compact lanes', async ({ page }, testInfo) => {
  await page.setViewportSize({ width: 1440, height: 900 });
  await page.emulateMedia({ colorScheme: 'dark' });
  await page.goto(baseURL);
  const workspace = page.locator('[data-stitch-workspace]');
  await expect(workspace).toBeVisible();
  const stage = page.locator('.stitch-stage');
  const inspectorBox = await page.locator('#stitch-workspace-tools').boundingBox();
  const stageBox = await stage.boundingBox();
  expect(inspectorBox?.x).toBeGreaterThan(stageBox?.x ?? Infinity);
  expect(inspectorBox?.width).toBeLessThanOrEqual(304);
  await page.getByRole('button', { name: 'Fit sequence' }).click();
  const geometry = await page.evaluate(() => {
    const root = document.querySelector('[data-stitch-workspace]')!;
    const timeline = document.querySelector('[data-timeline]')!;
    const clip = document.querySelector('[data-timeline-segment]')!;
    const ruler = document.querySelector('[data-ruler-tick][data-time-us="300000"]')!;
    const lane = document.querySelector('[data-track-lane="sequence"]')!;
    const rootRect = root.getBoundingClientRect();
    const clipRect = clip.getBoundingClientRect();
    const rulerRect = ruler.getBoundingClientRect();
    const laneRect = lane.getBoundingClientRect();
    return { rootHeight: rootRect.height, viewportHeight: innerHeight, clipLeft: clipRect.left, rulerLeft: rulerRect.left, clipWidth: clipRect.width, rulerWidth: timeline.getBoundingClientRect().width, laneLeft: laneRect.left, laneWidth: laneRect.width, laneHeight: laneRect.height };
  });
  expect(geometry.rootHeight).toBeGreaterThan(geometry.viewportHeight * 0.85);
  expect(Math.abs(geometry.clipLeft - geometry.laneLeft)).toBeLessThan(3);
  expect(Math.abs((geometry.rulerLeft - geometry.laneLeft) / geometry.laneWidth - 0.1)).toBeLessThan(0.03);
  expect(Math.abs(geometry.clipWidth - geometry.laneWidth)).toBeLessThan(3);
  expect(geometry.laneHeight).toBeLessThan(36);
  await expect(page.locator('[data-live-preview]')).toHaveAttribute('data-duration-us', '3000000');
  await expect(page.locator('[data-duration]')).toContainText('00:00:03:00');
  const waveform = page.locator('[data-stitch-waveform] canvas.timeline-waveform');
  await expect(waveform).toBeVisible();
  await expect.poll(() => (server as any).waveformRequests).toBeGreaterThan(0);
  await expect.poll(() => waveform.evaluate((canvas) => {
    const node = canvas as HTMLCanvasElement;
    if (!node.width || !node.height) return false;
    const pixels = node.getContext('2d')?.getImageData(0, 0, node.width, node.height).data;
    return Boolean(pixels && pixels.some((value, index) => index % 4 === 3 && value > 0));
  })).toBe(true);
  await captureResponsiveViews(page, testInfo);
  const landscapeResponse = await page.goto(`${baseURL}/landscape`);
  const landscapeBody = await landscapeResponse?.text() || '';
  const previewTag = landscapeBody.match(/<div id="stitch-live-preview"[^>]*>/)?.[0] || '';
  expect(previewTag).toContain('data-canvas-width="1920"');
  await expect(page.locator('[data-live-preview]')).toHaveAttribute('data-canvas-width', '1920');
  await expect(page.locator('[data-live-preview]')).toHaveAttribute('data-canvas-height', '1080');
  const aspect = await page.locator('.stitch-preview').evaluate((node) => {
    const rect = node.getBoundingClientRect();
    return rect.width / rect.height;
  });
  expect(Math.abs(aspect - 16 / 9)).toBeLessThan(0.03);
  await page.screenshot({ path: testInfo.outputPath('stitch-workspace-landscape-canvas.png'), fullPage: true });
  await page.emulateMedia({ colorScheme: 'light' });
  await page.goto(baseURL);
  await page.screenshot({ path: testInfo.outputPath('stitch-workspace-light.png'), fullPage: true });
  await page.emulateMedia({ colorScheme: 'dark' });
  await page.setViewportSize({ width: 1440, height: 900 });
  await page.goto(baseURL);
  await page.getByRole('link', { name: 'Captions', exact: true }).click();
  await expect(page.locator('.stitch-list-panel[data-panel="captions"]')).toBeVisible();
  await page.screenshot({ path: testInfo.outputPath('stitch-caption-fonts-desktop.png'), fullPage: true });
  await page.setViewportSize({ width: 430, height: 932 });
  await page.screenshot({ path: testInfo.outputPath('stitch-caption-fonts-narrow.png'), fullPage: true });
  await page.setViewportSize({ width: 1440, height: 900 });
  await page.getByRole('link', { name: 'Layers', exact: true }).click();
  await expect(page.locator('.stitch-layer-panel[data-panel="layers"]')).toBeVisible();
  await page.screenshot({ path: testInfo.outputPath('stitch-layers-desktop.png'), fullPage: true });
  await page.setViewportSize({ width: 430, height: 932 });
  await page.screenshot({ path: testInfo.outputPath('stitch-layers-narrow.png'), fullPage: true });
  await page.setViewportSize({ width: 1440, height: 900 });
  await page.getByRole('button', { name: 'Export' }).click();
  await expect(page.locator('[data-export-dialog]')).toBeVisible();
  await page.screenshot({ path: testInfo.outputPath('stitch-export-desktop.png'), fullPage: true });
  await page.setViewportSize({ width: 430, height: 932 });
  await page.screenshot({ path: testInfo.outputPath('stitch-export-narrow.png'), fullPage: true });
});

async function captureResponsiveViews(page: Page, testInfo: TestInfo) {
  for (const [name, width, height] of [['landscape', 1440, 900], ['portrait', 430, 932], ['tools-narrow', 1024, 768]] as const) {
    await page.setViewportSize({ width, height });
    await page.screenshot({ path: testInfo.outputPath(`stitch-workspace-${name}.png`), fullPage: true });
  }
}

test('editor keeps frequent actions visible and opens specialist tools in place', async ({ page }, testInfo) => {
  await page.setViewportSize({ width: 430, height: 932 });
  await page.goto(baseURL);
  await expect(page.getByRole('heading', { name: 'Workspace preview fixture' })).toBeVisible();
  await expect(page.getByRole('button', { name: 'Play', exact: true })).toBeVisible();
  await expect(page.getByRole('combobox', { name: 'Playback speed' })).toBeInViewport();
  await expect(page.getByRole('button', { name: 'Export', exact: true })).toBeVisible();
  await expect(page.getByRole('button', { name: 'Split at playhead' })).toBeVisible();
  await expect(page.getByRole('button', { name: 'Render frame' })).toBeHidden();
  await expect(page.getByRole('button', { name: 'J-cut' })).toBeHidden();
  await expect(page.getByRole('textbox', { name: 'Project title' })).toBeHidden();
  await page.locator('[data-live-preview]').evaluate(node => { (window as any).studioPreview = node; });
  const tools = page.getByRole('navigation', { name: 'Stitch tools' });
  for (const name of ['Edit', 'Sources', 'Captions', 'Layers', 'Thumbnail', 'Assist', 'YouTube']) {
    await expect(tools.getByRole('link', { name, exact: true })).toBeVisible();
  }
  const inspector = page.locator('#stitch-workspace-tools');
  await expect(inspector).toBeHidden();
  await page.screenshot({path: testInfo.outputPath('stitch-visible-toolbar-mobile.png')});
  const captions = tools.getByRole('link', { name: 'Captions', exact: true });
  await captions.click();
  await expect(captions).toHaveAttribute('aria-current', 'true');
  await expect(captions).toHaveAttribute('aria-expanded', 'true');
  await expect(inspector.getByRole('heading', { name: 'Captions', exact: true }).first()).toBeVisible();
  await page.getByRole('button', { name: 'Close inspector', exact: true }).click();
  await expect(inspector).toBeHidden();
  await expect(tools.getByRole('button', { name: 'Inspector', exact: true })).toBeFocused();
  await captions.click();
  await expect(inspector).toBeVisible();
  await page.getByRole('button', { name: 'Close inspector', exact: true }).click();
  await page.getByText('Preview options', { exact: true }).click();
  await expect(page.getByRole('button', { name: 'Render frame' })).toBeVisible();
  await page.getByText('Preview options', { exact: true }).click();
  await page.getByText('Timeline tools', { exact: true }).click();
  await expect(page.getByRole('button', { name: 'J-cut' })).toBeVisible();
  await page.getByText('Timeline tools', { exact: true }).click();
  await page.locator('.stitch-project-menu > summary').click();
  await expect(page.getByRole('textbox', { name: 'Project title' })).toBeVisible();
  await page.getByRole('button', { name: 'Export', exact: true }).click();
  await expect(page.locator('.stitch-project-menu')).not.toHaveAttribute('open', '');
  await expect(page.getByRole('dialog', { name: 'Export project' })).toBeVisible();
  await page.getByRole('button', { name: 'Close export dialog' }).click();
  expect(await page.evaluate(() => (window as any).studioPreview === document.querySelector('[data-live-preview]'))).toBe(true);
  expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(430);
});

test('trim cancellation restores DOM and pointerup submits exactly one revision-checked command', async ({ page }) => {
  await page.setViewportSize({ width: 1440, height: 900 });
  await page.goto(baseURL);
  await page.getByRole('button', { name: 'Fit sequence' }).click();
  const handle = page.locator('[data-timeline-segment] [data-trim-edge="end"]');
  await expect(handle).toBeVisible();
  const original = await page.locator('[data-timeline-segment]').evaluate((node) => ({ left: (node as HTMLElement).style.left, width: (node as HTMLElement).style.width }));
  const box = await handle.boundingBox();
  if (!box) throw new Error('trim handle has no visible bounds');
  await page.mouse.move(box.x + box.width / 2, box.y + box.height / 2);
  await page.mouse.down();
  await page.mouse.move(box.x + box.width / 2 - 30, box.y + box.height / 2, { steps: 3 });
  await page.keyboard.press('Escape');
  await expect.poll(() => page.locator('[data-timeline-segment]').evaluate((node) => ({ left: (node as HTMLElement).style.left, width: (node as HTMLElement).style.width }))).toEqual(original);
  await page.mouse.up();
  expect((server as any).commands).toHaveLength(0);

  const nextBox = await handle.boundingBox();
  if (!nextBox) throw new Error('trim handle disappeared after cancellation');
  await page.mouse.move(nextBox.x + nextBox.width / 2, nextBox.y + nextBox.height / 2);
  await page.mouse.down();
  await page.mouse.move(nextBox.x + nextBox.width / 2 - 30, nextBox.y + nextBox.height / 2, { steps: 3 });
  await page.mouse.up();
  await expect.poll(() => (server as any).commands.length).toBe(1);
  const command = (server as any).commands[0] as URLSearchParams;
  expect(command.get('action')).toBe('trim_segment');
  expect(command.get('expected_revision')).toBe('1');
  await expect(page.locator('#stitch-doc-state [data-revision]')).toHaveText('2');
  expect((server as any).commands).toHaveLength(1);
});

test('a clip row splits its own segment through the shared revision-checked form', async ({ page }) => {
  await page.goto(baseURL);
  const row = page.locator('#stitch-segment-segment-1');
  await row.getByRole('button', { name: 'Split', exact: true }).click();
  await expect.poll(() => (server as any).commands.length).toBe(1);
  const command = (server as any).commands[0] as URLSearchParams;
  expect(command.get('action')).toBe('split_segment');
  expect(command.get('target_id')).toBe('segment-1');
  expect(command.get('delta_us')).toBe('1500000');
  expect(command.get('expected_revision')).toBe('1');
});

test('pointercancel restores an in-progress trim without sending a command', async ({ page }) => {
  await page.goto(baseURL);
  await page.getByRole('button', { name: 'Fit sequence' }).click();
  const clip = page.locator('[data-timeline-segment]');
  const original = await clip.evaluate((node) => ({ left: (node as HTMLElement).style.left, width: (node as HTMLElement).style.width }));
  const handle = page.locator('[data-timeline-segment] [data-trim-edge="start"]');
  const box = await handle.boundingBox();
  if (!box) throw new Error('trim handle has no visible bounds');
  await page.mouse.move(box.x + box.width / 2, box.y + box.height / 2);
  await page.mouse.down();
  await page.mouse.move(box.x + box.width / 2 + 25, box.y + box.height / 2, { steps: 2 });
  await page.dispatchEvent('[data-timeline-segment]', 'pointercancel');
  await expect.poll(() => clip.evaluate((node) => ({ left: (node as HTMLElement).style.left, width: (node as HTMLElement).style.width }))).toEqual(original);
  expect((server as any).commands).toHaveLength(0);
});

test('pending command blocks duplicates until DataStar finishes, then accepts one fresh command', async ({ page }) => {
  await page.setViewportSize({ width: 1280, height: 800 });
  await page.goto(baseURL);
  await page.getByRole('button', { name: 'Fit sequence' }).click();
  await page.locator('[data-timeline-segment]').click({ position: { x: 30, y: 12 } });
  await expect(page.locator('[data-timeline-segment]')).toHaveAttribute('aria-pressed', 'true');
  await page.request.get(`${baseURL}/__defer?value=1`);
  const handle = page.locator('[data-timeline-segment] [data-trim-edge="end"]');
  const box = await handle.boundingBox();
  if (!box) throw new Error('trim handle has no visible bounds');
  const hitTarget = await page.evaluate(({ x, y }) => document.elementFromPoint(x, y)?.getAttribute('data-trim-edge'), { x: box.x + box.width / 2, y: box.y + box.height / 2 });
  expect(hitTarget).toBe('end');
  await page.mouse.move(box.x + box.width / 2, box.y + box.height / 2);
  await page.mouse.down();
  await page.mouse.move(box.x + box.width / 2 - 30, box.y + box.height / 2, { steps: 2 });
  await page.mouse.up();
  await expect.poll(() => (server as any).commands.length).toBe(1);
  await expect(page.locator('[data-stitch-workspace]')).toHaveAttribute('data-command-pending', 'true');
  await page.getByRole('button', { name: 'Duplicate selected' }).click();
  expect((server as any).commands).toHaveLength(1);
  await page.request.get(`${baseURL}/__finish`);
  await expect(page.locator('[data-stitch-workspace]')).not.toHaveAttribute('data-command-pending', 'true');
  await page.getByRole('button', { name: 'Duplicate selected' }).click();
  await expect.poll(() => (server as any).commands.length).toBe(2);
  expect((server as any).commands[1].get('action')).toBe('duplicate_segment');
  expect((server as any).commands[1].get('expected_revision')).toBe('2');
  await expect(page.locator('#stitch-doc-state [data-revision]')).toHaveText('3');
  await expect(page.locator('[data-stitch-workspace]')).not.toHaveAttribute('data-command-pending', 'true');
  await page.waitForTimeout(100);
  expect((server as any).commands).toHaveLength(2);
});

test('a stale revision reports conflict without replaying the edit', async ({ page }) => {
  await page.goto(baseURL);
  await page.getByRole('button', { name: 'Fit sequence' }).click();
  await page.locator('[data-timeline-segment]').click({ position: { x: 30, y: 12 } });
  await expect(page.locator('[data-timeline-segment]')).toHaveAttribute('aria-pressed', 'true');
  await page.request.get(`${baseURL}/__stale`);
  const handle = page.locator('[data-timeline-segment] [data-trim-edge="end"]');
  const box = await handle.boundingBox();
  if (!box) throw new Error('trim handle has no visible bounds');
  await page.mouse.move(box.x + box.width / 2, box.y + box.height / 2);
  await page.mouse.down();
  await page.mouse.move(box.x + box.width / 2 - 30, box.y + box.height / 2, { steps: 2 });
  await page.mouse.up();
  await expect.poll(() => (server as any).commands.length).toBe(1);
  await expect(page.locator('[data-stitch-workspace]')).not.toHaveAttribute('data-command-pending', 'true');
  await expect(page.locator('#stitch-editor-error')).toContainText('stale command was not applied');
  await page.waitForTimeout(150);
  expect((server as any).commands).toHaveLength(1);
  await expect(page.locator('#stitch-doc-state [data-revision]')).toHaveText('2');
});

test('title save keeps the draft and reports a network failure', async ({ page }) => {
  await page.goto(baseURL);
  await page.locator('.stitch-project-menu > summary').click();
  const title = page.locator('#stitch-title-input');
  await title.fill('Unsaved draft title');
  await page.request.get(`${baseURL}/__fail`);
  await page.getByRole('button', { name: 'Save title' }).click();
  await expect(page.locator('#stitch-project-title [data-request-status]')).toContainText(/failed|error/i);
  await expect(title).toHaveValue('Unsaved draft title');
  expect((server as any).commands).toHaveLength(1);
});

test('a revision change during a drag uses the captured revision and conflicts safely', async ({ page }) => {
  await page.goto(baseURL);
  await page.getByRole('button', { name: 'Fit sequence' }).click();
  const handle = page.locator('[data-timeline-segment] [data-trim-edge="end"]');
  const box = await handle.boundingBox();
  if (!box) throw new Error('trim handle has no visible bounds');
  await page.mouse.move(box.x + box.width / 2, box.y + box.height / 2);
  await page.mouse.down();
  await page.mouse.move(box.x + box.width / 2 - 30, box.y + box.height / 2, { steps: 2 });
  await page.request.get(`${baseURL}/__revision`);
  await page.locator('#stitch-doc-state [data-revision]').evaluate((node) => { node.textContent = '2'; });
  await page.mouse.up();
  await expect.poll(() => (server as any).commands.length).toBe(1);
  expect((server as any).commands[0].get('expected_revision')).toBe('1');
  await expect(page.locator('#stitch-editor-error')).toContainText('stale command was not applied');
  await page.waitForTimeout(150);
  expect((server as any).commands).toHaveLength(1);
  await expect(page.locator('#stitch-doc-state [data-revision]')).toHaveText('2');
});

test('lane expansion persists locally and timeline clips support keyboard selection', async ({ page }) => {
  await page.goto(baseURL);
  await page.getByRole('button', { name: 'Fit sequence' }).click();
  const ruler = page.locator('[data-ruler]');
  const rulerBox = (await ruler.boundingBox())!;
  await page.mouse.click(rulerBox.x + rulerBox.width * 0.7, rulerBox.y + rulerBox.height / 2);
  const beforeDisclosure = await page.locator('[data-timecode]').first().textContent();
  const captionLane = page.locator('[data-lane-toggle="captions"]');
  await captionLane.click();
  await expect(captionLane).toHaveAttribute('aria-expanded', 'true');
  await expect(page.locator('[data-timecode]').first()).toHaveText(beforeDisclosure || '');
  await expect.poll(() => page.evaluate(() => JSON.parse(localStorage.getItem('rewind.stitch.workspace.v1') || '{}').lanes?.captions)).toBe(true);
  const clip = page.locator('[data-timeline-segment]');
  await clip.focus();
  await page.keyboard.press('Enter');
  await expect(clip).toHaveAttribute('aria-pressed', 'true');
  await page.evaluate(() => {
    const button = document.querySelector('[data-lane-toggle="captions"]');
    button?.replaceWith(button.cloneNode(true));
  });
  await expect(page.locator('[data-lane-toggle="captions"]')).toHaveAttribute('aria-expanded', 'true');
  await page.locator('[data-lane-toggle="captions"]').click();
  await expect(page.locator('[data-lane-toggle="captions"]')).toHaveAttribute('aria-expanded', 'false');
  await page.locator('[data-lane-toggle="captions"]').click();
  await expect(page.locator('[data-lane-toggle="captions"]')).toHaveAttribute('aria-expanded', 'true');
  await expect.poll(() => page.evaluate(() => JSON.parse(localStorage.getItem('rewind.stitch.workspace.v1') || '{}').lanes?.captions)).toBe(true);
  await page.reload();
  await expect.poll(() => page.evaluate(() => JSON.parse(localStorage.getItem('rewind.stitch.workspace.v1') || '{}').lanes?.captions)).toBe(true);
  await expect(page.locator('[data-lane-toggle="captions"]')).toHaveAttribute('aria-expanded', 'true');
  expect((server as any).commands).toHaveLength(0);
});

test('fit sequence includes the end of a four hour timeline', async ({ page }) => {
  await page.setViewportSize({ width: 1280, height: 800 });
  await page.goto(baseURL);
  await page.evaluate(() => {
    for (const node of document.querySelectorAll<HTMLElement>('[data-timeline],[data-live-preview]')) node.dataset.durationUs = String(14478 * 1e6);
  });
  await page.getByRole('button', { name: 'Fit sequence' }).click();
  const geometry = await page.locator('[data-timeline]').evaluate((node) => {
    const lane = node.querySelector('[data-track-lane="sequence"]')!.getBoundingClientRect();
    return { left: node.scrollLeft, end: lane.right, viewportEnd: node.getBoundingClientRect().right, overflow: node.scrollWidth - node.clientWidth };
  });
  expect(geometry.left).toBe(0);
  expect(geometry.end).toBeLessThan(geometry.viewportEnd);
  expect(geometry.overflow).toBeLessThanOrEqual(1);
});

test('buttons and hotkeys zoom around the playhead after the pointer leaves the timeline', async ({ page }) => {
  await page.setViewportSize({ width: 1280, height: 800 });
  await page.goto(baseURL);
  await page.locator('[data-zoom]').fill('1000');
  await page.locator('.timeline-ruler-content').click({ position: { x: 600, y: 10 } });
  const playheadX = () => page.locator('[data-playhead]').evaluate(node => node.getBoundingClientRect().left);
  const initial = await playheadX();
  const timeline = (await page.locator('[data-timeline]').boundingBox())!;
  await page.mouse.move(timeline.x + 200, timeline.y + 40);
  await page.getByRole('button', { name: 'Zoom timeline in', exact: true }).click();
  expect(Math.abs(await playheadX() - initial)).toBeLessThan(2);
  await page.keyboard.press('=');
  expect(Math.abs(await playheadX() - initial)).toBeLessThan(2);
  await page.keyboard.press('-');
  expect(Math.abs(await playheadX() - initial)).toBeLessThan(2);
  await page.getByRole('button', { name: 'Zoom timeline out', exact: true }).click();
  expect(Math.abs(await playheadX() - initial)).toBeLessThan(2);
  await page.locator('[data-timeline]').evaluate(node => { node.scrollLeft = node.scrollWidth; });
  await page.getByRole('button', { name: 'Zoom timeline in', exact: true }).click();
  const visible = (await page.locator('[data-timeline]').boundingBox())!;
  expect(await playheadX()).toBeGreaterThan(visible.x + 96);
  expect(await playheadX()).toBeLessThan(visible.x + visible.width);
});

test('wheel zoom preserves the time under the pointer after content shrinks', async ({ page }) => {
  await page.setViewportSize({ width: 1280, height: 800 });
  await page.goto(baseURL);
  const zoom = page.locator('[data-zoom]');
  await zoom.fill('1000');
  const timeline = page.locator('[data-timeline]');
  await timeline.evaluate((node) => { node.scrollLeft = node.scrollWidth - node.clientWidth - 100; });
  const box = (await timeline.boundingBox())!;
  const x = box.x + box.width * 0.75;
  const y = box.y + Math.min(35, box.height / 2);
  const atPointer = () => timeline.evaluate((node, clientX) => {
    const gutter = parseFloat(getComputedStyle(node).getPropertyValue('--timeline-gutter')) * parseFloat(getComputedStyle(document.documentElement).fontSize);
    return (node.scrollLeft + clientX - node.getBoundingClientRect().left - gutter) / Number((document.querySelector('[data-zoom]') as HTMLInputElement).value);
  }, x);
  const before = await atPointer();
  await page.mouse.move(x, y);
  await page.mouse.wheel(0, 120);
  await expect.poll(atPointer).toBeCloseTo(before, 2);
});

test('timeline selection survives a list patch and clears when the selected clip is removed', async ({ page }) => {
  await page.goto(baseURL);
  const clip = page.locator('[data-timeline-segment]');
  await clip.click({ position: { x: 30, y: 12 } });
  await expect(clip).toHaveAttribute('aria-pressed', 'true');
  await page.evaluate(() => {
    const clip = document.querySelector('[data-timeline-segment]');
    if (clip?.parentNode) clip.parentNode.replaceChild(clip.cloneNode(true), clip);
  });
  const patchedClip = page.locator('[data-timeline-segment]');
  await expect(patchedClip).toHaveAttribute('aria-pressed', 'true');
  await patchedClip.evaluate((node) => node.remove());
  await expect(page.locator('[data-selection-count]').first()).toHaveText('0 selected');
  await expect(page.getByRole('button', { name: 'Duplicate selected' })).toBeDisabled();
});

test('playback preferences and stable media survive unrelated editor list and revision patches', async ({ page }) => {
  await page.goto(baseURL);
  const video = page.locator('[data-live-video]').first();
  await expect(video).toHaveCount(1);
  await video.evaluate((node) => { (window as any).__stitchMediaNode = node; });
  const speed = page.getByRole('combobox', { name: 'Playback speed' });
  await speed.selectOption('1.5');
  await expect(video).toHaveJSProperty('playbackRate', 1.5);
  const captions = page.locator('[data-transport-captions]');
  await expect(captions).toHaveAttribute('aria-pressed', 'true');
  await captions.click();
  await expect(captions).toHaveAttribute('aria-pressed', 'false');
  await page.getByText('Preview options', { exact: true }).click();
  await page.locator('[data-transport-volume]').fill('0.35');
  await page.getByText('Preview options', { exact: true }).click();
  await expect(page.locator('[data-transport-volume-value]')).toContainText('35');
  const clip = page.locator('[data-timeline-segment]');
  await clip.click({ position: { x: 30, y: 12 } });
  await page.evaluate(() => {
    const timelineClip = document.querySelector('[data-timeline-segment]');
    if (timelineClip?.parentNode) timelineClip.parentNode.replaceChild(timelineClip.cloneNode(true), timelineClip);
    const revision = document.querySelector('#stitch-doc-state [data-revision]');
    if (revision) revision.textContent = '2';
  });
  await expect(page.locator('[data-timeline-segment]')).toHaveAttribute('aria-pressed', 'true');
  await expect(page.locator('[data-transport-captions]')).toHaveAttribute('aria-pressed', 'false');
  await expect(page.locator('[data-transport-volume]')).toHaveValue('0.35');
  await expect(speed).toHaveValue('1.5');
  await expect(video).toHaveJSProperty('playbackRate', 1.5);
  expect(await video.evaluate((node) => (window as any).__stitchMediaNode === node)).toBe(true);
});

test('native export dialog closes before project settings opens', async ({ page }) => {
  await page.goto(baseURL);
  await expect.poll(() => (server as any).exportListRequests).toBe(1);
  await page.locator('#stitch-doc-state [data-revision]').evaluate((node) => { node.textContent = '3'; });
  await expect(page.locator('[data-export-operation-revision]')).toHaveValue('1');
  await page.getByRole('button', { name: 'Export' }).click();
  const dialog = page.locator('[data-export-dialog]');
  await expect(dialog).toBeVisible();
  await page.locator('#stitch-export-form [data-editor-revision-field]').evaluate((node) => { (node as HTMLInputElement).value = '3'; });
  (server as any).failNextExport = true;
  await page.getByRole('button', { name: 'Queue export' }).click();
  await expect.poll(() => (server as any).exportRequests.length).toBe(1);
  expect((server as any).exportRequests[0].get('expected_revision')).toBe('3');
  expect((server as any).exportRequests[0].get('operation_revision')).toBe('3');
  const failedKey = (server as any).exportRequests[0].get('operation_key');
  await expect(page.locator('#stitch-export-form [data-request-status]')).toContainText(/failed|error/i);
  await page.locator('#stitch-export-form [data-editor-revision-field]').evaluate((node) => { (node as HTMLInputElement).value = '4'; });
  await page.getByRole('button', { name: 'Queue export' }).click();
  await expect.poll(() => (server as any).exportRequests.length).toBe(2);
  expect((server as any).exportRequests[1].get('expected_revision')).toBe('4');
  expect((server as any).exportRequests[1].get('operation_revision')).toBe('3');
  expect((server as any).exportRequests[1].get('operation_key')).toBe(failedKey);
  await expect(page.locator('[data-export-operation-key]')).toHaveCount(1);
  await expect(page.locator('[data-export-operation-revision]')).toHaveCount(1);
  await expect(page.locator('[data-export-operation-key]')).toHaveValue('rotated-operation-key');
  await expect(page.locator('[data-export-operation-revision]')).toHaveValue('3');
  await page.waitForTimeout(150);
  expect((server as any).exportListRequests).toBe(1);
  await dialog.getByRole('link', { name: 'project settings' }).click();
  await expect(dialog).not.toBeVisible();
  await expect(page.locator('#stitch-settings-panel')).toHaveAttribute('open', '');
});

test('nested library keeps folder expansion and project tools across result patches', async ({ page }, testInfo) => {
  await page.setViewportSize({ width: 1024, height: 768 });
  await page.emulateMedia({ colorScheme: 'dark' });
  await page.goto(`${baseURL}/library`);
  await expect(page.getByRole('link', { name: 'Kino Casino edited interview' })).toBeVisible();
  await expect(page.locator('.stitch-library-title')).toContainText('1');
  await expect(page.getByRole('navigation', { name: 'Project pages' })).toHaveCount(0);
  const projectNameCell = page.locator('.stitch-project-table .stitch-col-name').first();
  const moveSelect = page.locator('.stitch-project-table .stitch-move-field select').first();
  expect((await projectNameCell.boundingBox())?.width ?? 0).toBeGreaterThanOrEqual(250);
  await expect(moveSelect).toBeHidden();
  expect(await page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth)).toBeLessThan(4);
  const rootFolder = page.getByRole('link', { name: /Production archive with a deliberately long folder name/ });
  await expect(rootFolder).toBeVisible();
  const rootFolderNode = rootFolder.locator('xpath=ancestor::div[@data-stitch-folder-id][1]');
  const rootDetails = rootFolderNode.locator(':scope > details.stitch-folder-branch');
  await expect(rootDetails).toHaveAttribute('open', '');
  await page.getByText('Details & actions', { exact: true }).click();
  const overview = page.locator('[data-project-overview]');
  await expect(overview).toHaveAttribute('open', '');
  await rootFolder.click();
  await expect(page.getByRole('link', { name: 'Kino Casino edited interview' })).toBeVisible();
  await expect(page.getByText('Loading projects…')).toBeHidden();
  await expect(rootDetails).toHaveAttribute('open', '');
  await expect(overview).toHaveAttribute('open', '');
  await page.waitForTimeout(50);
  await expect(moveSelect).toBeVisible();
  expect((await moveSelect.boundingBox())?.width ?? Infinity).toBeLessThanOrEqual(180);
  await rootDetails.locator(':scope > summary > .stitch-folder-expand').click();
  await expect(rootDetails).not.toHaveAttribute('open', '');
  await overview.evaluate((detail) => { (detail as HTMLDetailsElement).open = false; });
  await expect(overview).not.toHaveAttribute('open', '');
  await page.evaluate(() => window.RewindStitchLibrary.load('/stitch?folder=archive'));
  await expect(rootDetails).not.toHaveAttribute('open', '');
  await expect(overview).not.toHaveAttribute('open', '');
  await page.setViewportSize({ width: 1440, height: 900 });
  await expect(projectNameCell).toBeVisible();
  expect((await projectNameCell.boundingBox())?.width ?? 0).toBeGreaterThanOrEqual(250);
  expect(await page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth)).toBeLessThan(4);
  await page.screenshot({ path: testInfo.outputPath('stitch-library-nested-1440.png'), fullPage: true });
  const overflow = await page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth);
  expect(overflow).toBeLessThan(4);
  await page.screenshot({ path: testInfo.outputPath('stitch-library-nested.png'), fullPage: true });
});

test('shared library controls keep selection and feedback local to their pages', async ({ page }) => {
  for (const library of [
    { url: '/clips', root: '#studio-library-load', search: 'Search clips', select: 'Select clips', checkbox: '[data-clip-select]', action: 'Archive selected', done: 'Archived 1 clip.' },
    { url: '/library', root: '#stitch-library-load', search: 'Search projects', select: 'Select projects', checkbox: '[data-stitch-export]', action: 'Export selected', done: 'Requested 1 export.' },
  ]) {
    await page.goto(`${baseURL}${library.url}`);
    const root = page.locator(library.root);
    const search = page.getByRole('searchbox', { name: library.search });
    await search.focus();
    await search.evaluate(el => (window as any).__librarySearch = el);
    await root.evaluate(el => (window as any).__libraryRoot = el);
    if (library.url === '/clips') {
      await search.fill('interview');
      await search.press('Enter');
      await expect(page).toHaveURL(/q=interview/);
      await expect(search).toBeFocused();
    }
    await page.getByRole('button', { name: library.select, exact: true }).click();
    const selection = root.locator('.ui-bulk-selection');
    const checkbox = page.locator(library.checkbox);
    await checkbox.check();
    await expect(selection.getByRole('status')).toHaveText('1 selected');
    await selection.getByRole('button', { name: 'Clear selection' }).click();
    await expect(checkbox).not.toBeChecked();
    await expect(selection.getByRole('status')).toHaveText('0 selected');
    await checkbox.check();
    await selection.getByRole('button', { name: library.action }).click();
    await expect(root.locator('.ui-action-feedback [role=alert]')).toHaveText('Could not complete action. Please retry.');
    await expect(checkbox).toBeChecked();
    await selection.getByRole('button', { name: library.action }).click();
    await expect(root.locator('.ui-action-feedback [role=status]')).toHaveText(library.done);
    if (library.url === '/clips') await expect(checkbox).toHaveCount(0);
    expect(await search.evaluate(el => el === (window as any).__librarySearch)).toBe(true);
    expect(await root.evaluate(el => el === (window as any).__libraryRoot)).toBe(true);
  }
});

test('Library and Review stay visible on a narrow header and use a page fragment', async ({ page }) => {
  await page.setViewportSize({ width: 320, height: 720 });
  await page.goto(`${baseURL}/clips`);
  const nav = page.getByRole('navigation', { name: 'Main navigation' });
  await expect(nav.getByRole('link', { name: 'Library', exact: true })).toBeVisible();
  const review = nav.getByRole('link', { name: 'Review', exact: true });
  await expect(review).toBeVisible();
  await expect(nav.locator('#site-nav-menu')).toBeHidden();
  expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBe(320);
  await nav.evaluate(el => (window as any).__fixtureMainNav = el);
  await page.route(/\/review(?:\?.*)?$/, async route => {
    expect(route.request().headers()['x-rewind-navigation']).toBe('true');
    await route.fulfill({
      contentType: 'text/event-stream',
      body: 'event: datastar-patch-elements\ndata: mode append\ndata: selector body\ndata: elements <script>window.RewindNavigation.beforeSwap()</script>\n\nevent: datastar-patch-elements\ndata: mode replace\ndata: selector #page-content\ndata: elements <main id="page-content"><h1>Review fixture</h1></main>\n\nevent: datastar-patch-elements\ndata: mode append\ndata: selector body\ndata: elements <script>window.RewindNavigation.afterSwap()</script>\n\n',
    });
  });
  await review.click();
  await expect(page).toHaveURL(/\/review$/);
  await expect(page.getByRole('heading', { name: 'Review fixture' })).toBeVisible();
  await expect(review).toHaveAttribute('aria-current', 'page');
  expect(await nav.evaluate(el => el === (window as any).__fixtureMainNav)).toBe(true);
});
