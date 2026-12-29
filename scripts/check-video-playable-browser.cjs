// Verify the server's DataStar playable-state fragment morphs in place.
const assert = require('node:assert/strict');
const fs = require('node:fs');
const os = require('node:os');
const path = require('node:path');
const { spawnSync } = require('node:child_process');
const { chromium } = require('@playwright/test');

(async () => {
  const directory = fs.mkdtempSync(path.join(os.tmpdir(), 'rewind-video-playable-'));
  const fixturePath = path.join(directory, 'fixture.json');
  const generated = spawnSync('make', ['test', 'TEST_PACKAGES=./cmd/web/templates -run TestVideoPlayableBrowserFixture -count=1'], {
    env: { ...process.env, VIDEO_PLAYABLE_BROWSER_FIXTURE: fixturePath }, stdio: 'inherit', timeout: 90000,
  });
  assert.equal(generated.status, 0, 'production template fixture generation failed');
  const fixture = JSON.parse(fs.readFileSync(fixturePath, 'utf8'));
  const assetRoot = path.resolve(process.env.VIDEO_PLAYABLE_ASSET_ROOT || 'static/dist');
  const datastar = fs.readFileSync(path.join(assetRoot, 'datastar.js'), 'utf8');
  const browser = await chromium.launch({ headless: true });
  try {
    const page = await browser.newPage();
    const errors = [];
    page.on('pageerror', error => errors.push(error.message));
    await page.addInitScript(() => {
      document.addEventListener('DOMContentLoaded', () => {
        window.__player = document.querySelector('[data-video-player]');
        window.__video = window.__player.querySelector('video');
        window.__state = document.querySelector('#video-playable-state');
        window.__observed = 0;
        new MutationObserver(records => { window.__observed += records.length; })
          .observe(window.__state, { attributes: true });
      });
    });
    await page.route('**/*', async route => {
      const url = new URL(route.request().url());
      if (url.pathname === '/fixture') return route.fulfill({ contentType: 'text/html', body: `<!doctype html><html><body>
        <div data-video-player data-duration="12.5">${fixture.initial_state}<video><source src="/stream"></video></div>
        ${fixture.initial_metadata}<button id="refresh" data-on:click="@get('/fixture/closed')">refresh</button>
        <script type="module" src="/datastar.js"></script></body></html>` });
      if (url.pathname === '/datastar.js') return route.fulfill({ contentType: 'application/javascript', body: datastar });
      if (url.pathname === '/fixture/closed') return route.fulfill({ contentType: 'text/event-stream', body: fixture.closed_sse });
      return route.fulfill({ status: 404, body: '' });
    });
    await page.goto('http://rewind.playable/fixture');
    await page.locator('#refresh').click();
    await page.waitForFunction(() => document.querySelector('#video-playable-state').dataset.finalDuration === '240.000');
    const result = await page.evaluate(() => ({
      samePlayer: window.__player === document.querySelector('[data-video-player]'),
      sameVideo: window.__video === document.querySelector('video'),
      sameState: window.__state === document.querySelector('#video-playable-state'),
      observed: window.__observed,
      ingestOpen: document.querySelector('#video-playable-state').dataset.ingestOpen,
      finalDuration: document.querySelector('#video-playable-state').dataset.finalDuration,
      visibleDuration: document.querySelector('#video-metadata-duration').dataset.metadataDuration,
    }));
    assert.equal(result.samePlayer, true, 'SSE replaced the player container');
    assert.equal(result.sameVideo, true, 'SSE replaced the media element');
    assert.equal(result.sameState, true, 'SSE replaced the observed state node');
    assert.ok(result.observed > 0, 'state observer did not see the DataStar morph');
    assert.equal(result.ingestOpen, 'false');
    assert.equal(result.finalDuration, '240.000');
    assert.equal(result.visibleDuration, '240.000');
    assert.deepEqual(errors, [], 'browser reported JavaScript errors');
    console.log(JSON.stringify({ ok: true, ...result }));
  } finally {
    await browser.close();
    fs.rmSync(directory, { recursive: true, force: true });
  }
})().catch(error => { console.error(error); process.exitCode = 1; });
