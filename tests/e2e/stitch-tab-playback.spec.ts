import { test, expect } from '@playwright/test';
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
let html = '';

test.beforeAll(async () => {
  fixtureDir = await mkdtemp(path.join(tmpdir(), 'stitch-tab-playback-'));
  const fixturePath = path.join(fixtureDir, 'workspace.html');
  execFileSync('go', ['test', './cmd/web/templates', '-run', '^TestStitchWorkspaceRendersPreviewTransportControls$', '-count=1'], {
    cwd: root,
    env: { ...process.env, STITCH_UI_PREVIEW_PATH: fixturePath },
    stdio: 'inherit',
    timeout: 120_000,
  });
  html = (await readFile(fixturePath, 'utf8'))
    .replace(/<script[^>]+src="[^"]*\/static\/dist\/main\.js[^\"]*"[^>]*><\/script>/g, '')
    .replace(/<link[^>]+href="[^"]*\/static\/dist\/stitch-workspace\.css[^\"]*"[^>]*\/?\s*>/g, '<link rel="stylesheet" href="/static/css/stitch-workspace.css">')
    .replace(/<script[^>]+src="[^"]*\/static\/dist\/stitch-workspace\.js[^\"]*"[^>]*><\/script>/g, '<script type="module">import "/static/js/stitch-workspace.js"</script>')
    .replace(/\sdata-init="[^"]*events[^"]*"/g, '');

  server = createServer(async (request, response) => {
    const url = new URL(request.url || '/', 'http://localhost');
    if (url.pathname.startsWith('/static/')) {
      const file = path.resolve(root, `.${decodeURIComponent(url.pathname)}`);
      if (!file.startsWith(path.join(root, 'static') + path.sep)) { response.writeHead(403).end(); return; }
      try {
        const body = await readFile(file);
        response.writeHead(200, { 'content-type': file.endsWith('.css') ? 'text/css' : 'text/javascript' });
        response.end(body);
      } catch { response.writeHead(404).end(); }
      return;
    }
    if (url.pathname === '/api/videos/source-1/thumbnail' || url.pathname.includes('/waveform/')) {
      response.writeHead(204).end();
      return;
    }
    if (url.pathname.endsWith('/events') || url.pathname.endsWith('/render-jobs/html')) {
      response.writeHead(204).end();
      return;
    }
    response.writeHead(200, { 'content-type': 'text/html' });
    response.end(html);
  });
  await new Promise<void>((resolve) => server.listen(0, '127.0.0.1', resolve));
  const address = server.address();
  if (!address || typeof address === 'string') throw new Error('fixture server failed to bind a TCP port');
  baseURL = `http://127.0.0.1:${address.port}`;
}, 120_000);

test.afterAll(async () => {
  if (server) await new Promise<void>((resolve, reject) => server.close(error => error ? reject(error) : resolve()));
  if (fixtureDir) await rm(fixtureDir, { recursive: true, force: true });
});

async function setupTabHistoryFixture(page: import('@playwright/test').Page) {
  await page.goto(baseURL);
  const navigationURL = '/static/js/lib/navigation.js';
  await page.addScriptTag({ type: 'module', content: `import "${navigationURL}";` });
  await page.waitForFunction(() => Boolean((window as any).RewindNavigation));
  await page.evaluate(() => {
    const w = window as any;
    w.__dsAPI ??= { mergePatch() {} };
    w.__fragmentShellNavigations = 0;
    w.__tabMediaLoads = 0;
    window.addEventListener('rewind-navigate', () => {
      w.__fragmentShellNavigations++;
      w.RewindNavigation.beforeSwap();
      const root = document.getElementById('page-content');
      if (root) root.innerHTML = '<p>Simulated page replacement</p>';
      else document.querySelector('[data-stitch-workspace]')?.remove();
    });
    const video = document.querySelector('[data-live-video]') as HTMLVideoElement;
    Object.defineProperty(video, 'currentTime', { configurable: true, value: 1.25, writable: true });
    w.__tabPlaybackPaused = false;
    Object.defineProperty(video, 'paused', { configurable: true, get: () => w.__tabPlaybackPaused });
    Object.defineProperty(video, 'pause', { configurable: true, value: () => {} });
    Object.defineProperty(video, 'load', { configurable: true, value: () => { w.__tabMediaLoads++; } });
    w.__tabPlayerVideo = video;
  });
  return async (paused = false) => {
    const state = await page.evaluate(() => {
      const video = document.querySelector('[data-live-video]') as HTMLVideoElement | null;
      return {
        sameElement: video === (window as any).__tabPlayerVideo,
        currentTime: video?.currentTime,
        paused: video?.paused,
        shellNavigations: (window as any).__fragmentShellNavigations,
        mediaLoads: (window as any).__tabMediaLoads,
      };
    });
    expect(state).toEqual({ sameElement: true, currentTime: 1.25, paused, shellNavigations: 0, mediaLoads: 0 });
  };
}

test('Stitch tools and browser history preserve the mounted live player', async ({ page }) => {
  test.setTimeout(120_000);
  const assertPlaybackPreserved = await setupTabHistoryFixture(page);
  const sources = page.getByRole('link', { name: 'Sources', exact: true });
  const captions = page.getByRole('link', { name: 'Captions', exact: true });
  await sources.click();
  await expect(page).toHaveURL(/#sources$/);
  await expect(sources).toHaveAttribute('aria-current', 'true');
  await assertPlaybackPreserved();
  await captions.click();
  await expect(page).toHaveURL(/#captions$/);
  await expect(captions).toHaveAttribute('aria-current', 'true');
  await assertPlaybackPreserved();
  await page.goBack();
  await expect(page).toHaveURL(/#sources$/);
  await expect(sources).toHaveAttribute('aria-current', 'true');
  await assertPlaybackPreserved();
  await page.goBack();
  await expect(page).toHaveURL(/\/$/);
  await expect(page.getByRole('link', { name: 'Edit', exact: true })).toHaveAttribute('aria-current', 'true');
  await assertPlaybackPreserved();
  await page.goForward();
  await expect(page).toHaveURL(/#sources$/);
  await expect(sources).toHaveAttribute('aria-current', 'true');
  await assertPlaybackPreserved();
  await page.goForward();
  await expect(page).toHaveURL(/#captions$/);
  await expect(captions).toHaveAttribute('aria-current', 'true');
  await assertPlaybackPreserved();
  await page.evaluate(() => { (window as any).__tabPlaybackPaused = true; });
  await page.goBack();
  await expect(page).toHaveURL(/#sources$/);
  await assertPlaybackPreserved(true);
});
