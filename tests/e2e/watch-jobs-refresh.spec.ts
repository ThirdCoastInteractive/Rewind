import { test, expect } from '@playwright/test';
import { createServer } from 'node:http';
import { readFile } from 'node:fs/promises';
import { fileURLToPath } from 'node:url';
import path from 'node:path';

const root = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '../..');
const datastar = await readFile(path.join(root, 'static/dist/datastar.js'), 'utf8');
let server: ReturnType<typeof createServer>;
let baseURL = '';
let jobsRequests = 0;

test.beforeAll(async () => {
  server = createServer((request, response) => {
    const url = new URL(request.url || '/', 'http://localhost');
    if (url.pathname === '/static/dist/datastar.js') {
      response.writeHead(200, { 'content-type': 'text/javascript' });
      response.end(datastar);
      return;
    }
    if (url.pathname === '/api/unrelated') {
      response.writeHead(200, { 'content-type': 'text/event-stream', 'cache-control': 'no-cache' });
      response.end('event: datastar-patch-signals\ndata: signals {"unrelated":1}\n\n');
      return;
    }
    if (url.pathname === '/api/tick') {
      response.writeHead(200, { 'content-type': 'text/event-stream', 'cache-control': 'no-cache' });
      response.end('event: datastar-patch-signals\ndata: signals {"videoJobsTick":1}\n\n');
      return;
    }
    if (url.pathname === '/api/videos/fixture/jobs') {
      jobsRequests++;
      response.writeHead(204);
      response.end();
      return;
    }

    response.writeHead(200, { 'content-type': 'text/html' });
    response.end(`<!doctype html>
      <html><body>
        <script type="module" src="/static/dist/datastar.js"></script>
        <div id="watch-panel-processing"></div>
        <div id="video-jobs-list"
          data-signals__ifmissing="{videoJobsVersion: '', videoJobsRefreshing: false, videoJobsTick: 0, unrelated: 0}"
          data-indicator:video-jobs-refreshing
          data-on-signal-patch-filter="{include: /^videoJobsTick$/}"
          data-on-signal-patch="(!document.hidden && $videoJobsTick && !document.getElementById('watch-panel-processing').hidden) ? @get('/api/videos/fixture/jobs?version=' + encodeURIComponent($videoJobsVersion), {filterSignals:{exclude:/.*/}}) : null">
          <button id="unrelated" data-on:click="@get('/api/unrelated')">Unrelated patch</button>
          <button id="tick" data-on:click="@get('/api/tick')">Job tick</button>
        </div>
      </body></html>`);
  });
  await new Promise<void>((resolve) => server.listen(0, '127.0.0.1', resolve));
  const address = server.address();
  if (!address || typeof address === 'string') throw new Error('test server did not bind a TCP port');
  baseURL = `http://127.0.0.1:${address.port}`;
});

test.afterAll(async () => {
  await new Promise<void>((resolve, reject) => server.close((error) => error ? reject(error) : resolve()));
});

test('job refresh ignores unrelated signal patches and stops after an unchanged 204', async ({ page }) => {
  test.setTimeout(8_000);
  jobsRequests = 0;
  await page.goto(baseURL);
  await page.locator('#unrelated').click();
  await page.waitForTimeout(100);
  expect(jobsRequests).toBe(0);

  const jobResponse = page.waitForResponse((response) => new URL(response.url()).pathname === '/api/videos/fixture/jobs');
  await page.locator('#tick').click();
  expect((await jobResponse).status()).toBe(204);
  await page.waitForTimeout(500);
  expect(jobsRequests).toBe(1);
});
