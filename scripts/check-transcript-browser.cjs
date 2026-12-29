// The watch transcript keeps every cue searchable and scrolls without paging the DOM.
const assert = require('node:assert/strict');
const fs = require('node:fs');
const os = require('node:os');
const path = require('node:path');
const { spawnSync } = require('node:child_process');
const { chromium } = require('@playwright/test');

// Exercise the Watch controls while the transcript is mounted. Intercept writes so
// this check never creates markers in a real archive.
async function checkMomentFlags(page) {
 const writes = [];
 let fail = false;
 await page.route('**/api/videos/fixture/markers', route => {
  if (route.request().method() !== 'POST') return route.fallback();
  writes.push(route.request().postDataJSON());
  return route.fulfill({ status: fail ? 500 : 200, body: fail ? 'failed' : 'created' });
 });
 const flag = page.getByRole('button', { name: 'Flag moment', exact: true });
 const clock = time => page.evaluate(t => {
  const video = document.querySelector('video');
  Object.defineProperty(video, 'currentTime', { configurable: true, value: t, writable: true });
  Object.defineProperty(video, 'readyState', { configurable: true, value: 4 });
  video.dispatchEvent(new Event('timeupdate'));
 }, time);
 await clock(12.75);
 await flag.click();
 await page.getByRole('status').filter({ hasText: 'Flagged 0:12 for review' }).waitFor();
 assert.deepEqual(writes, [{ timestamp: 12.75, duration: null, flag_for_review: true }]);
 await page.keyboard.down('g');
 await page.keyboard.down('g');
 await clock(15.5);
 await page.waitForTimeout(450);
 await page.keyboard.up('g');
 await page.getByText('Flagged 0:12–0:15 for review', { exact: true }).waitFor();
 assert.deepEqual(writes[1], { timestamp: 12.75, duration: 2.75, flag_for_review: true });
 await flag.hover();
 await page.mouse.down();
 await clock(21);
 await page.waitForTimeout(450);
 await page.mouse.up();
 await page.getByText('Flagged 0:15–0:21 for review', { exact: true }).waitFor();
 assert.deepEqual(writes[2], { timestamp: 15.5, duration: 5.5, flag_for_review: true });
 await page.keyboard.down('g');
 await page.keyboard.press('Escape');
 await page.keyboard.up('g');
 await page.locator('[data-transcript-search]').focus();
 await page.keyboard.press('g');
 fail = true;
 await flag.click();
 await page.getByText('Could not save the flag at 0:21. Try again.', { exact: true }).waitFor();
 assert.equal(writes.length, 4, 'repeat, cancel, typing, or a synthesized click duplicated the flag');
 console.log('Watch flags passed for taps, pointer and keyboard holds, cancellation, typing, and failed saves.');
}

(async () => {
 const directory = fs.mkdtempSync(path.join(os.tmpdir(), 'rewind-transcript-browser-'));
 const fixturePath = path.join(directory, 'fixture.json');
 const built = spawnSync('make', ['test', 'TEST_PACKAGES=./cmd/web/handlers/api/video_api -run TestTranscriptBrowserFixture -count=1'], {
  env: { ...process.env, TRANSCRIPT_BROWSER_FIXTURE: fixturePath }, stdio: 'inherit', timeout: 90000,
 });
 assert.equal(built.status, 0, 'server-rendered fixture generation failed');
 const fixture = JSON.parse(fs.readFileSync(fixturePath, 'utf8'));
 const assets = path.resolve(process.env.TRANSCRIPT_BROWSER_ASSETS || 'static/dist');
 const player = fs.readFileSync(path.join(assets, 'video-player.js'), 'utf8');
 const datastar = fs.readFileSync(path.join(assets, 'datastar.js'), 'utf8');
 const browser = await chromium.launch({ headless: true, channel: process.env.PLAYWRIGHT_CHANNEL || undefined });
 try {
  const page = await browser.newPage();
  page.setDefaultTimeout(8000);
  const errors = [];
  const requests = [];
  page.on('pageerror', error => errors.push(error.message));
  await page.addInitScript(() => {
   Object.defineProperty(HTMLMediaElement.prototype, 'duration', { get: () => 10000 });
   window.__transcriptMutations = { child: 0, all: 0 };
   document.addEventListener('DOMContentLoaded', () => {
    new MutationObserver(records => {
     window.__transcriptMutations.all += records.length;
     window.__transcriptMutations.child += records.filter(r => r.type === 'childList').length;
    }).observe(document.querySelector('[data-transcript-list]'), { childList: true, subtree: true, attributes: true });
   });
  });
  await page.route('**/*', async route => {
   const url = new URL(route.request().url());
   if (url.pathname === '/fixture') return route.fulfill({ contentType: 'text/html', body: `<!doctype html><html><head><style>[data-transcript-list]{height:280px;overflow:auto} [data-view-index]{min-height:28px}</style></head><body>
    <div data-video-player data-video-id="fixture"><video data-live-captions></video>${fixture.controls}</div>
    <section data-transcript-panel data-video-id="fixture" data-transcript-index="/api/videos/fixture/transcript/index"><input data-transcript-search><p data-transcript-status hidden></p><div data-transcript-list><div id="transcript-list-inner"></div><div id="transcript-index-rev" data-transcript-rev="0" hidden></div></div></section>
    <button id="attach" data-on:click="@get('/fixture/attach')">Refresh identity patch</button>
    <script src="/player.js"></script><script type="module" src="/datastar.js"></script></body></html>` });
   if (url.pathname === '/player.js') return route.fulfill({ contentType: 'application/javascript', body: player });
   if (url.pathname === '/datastar.js') return route.fulfill({ contentType: 'application/javascript', body: datastar });
   if (url.pathname === '/fixture/attach') return route.fulfill({ contentType: 'text/event-stream', body: fixture.refresh_sse });
   if (url.pathname.endsWith('/transcript/index')) {
    if (url.searchParams.has('since')) {
     requests.push(url.searchParams.get('since'));
     return route.fulfill({json: {replace_from: 9999, cues: [{start: 9999, end: 10000, text: 'Latest live sentence'}]}});
    }
    requests.push('index');
    const body = requests.length === 1 ? fixture.index : fixture.refresh;
    return route.fulfill({ contentType: 'application/json', body: JSON.stringify(body) });
   }
   if (url.pathname.endsWith('/seek/seek.json')) return route.fulfill({ status: 404, body: '{}' });
   return route.fulfill({ contentType: 'application/json', body: url.pathname.endsWith('/position') ? '{}' : '[]' });
  });
  await page.goto('http://rewind.fixture/fixture');
  await page.waitForFunction(() => document.querySelectorAll('[data-view-index]').length > 0);
  const firstCount = await page.locator('[data-view-index]').count();
  assert.ok(firstCount > 0 && firstCount <= 48, `painted ${firstCount} rows on the first screen`);
  assert.equal(requests.length, 1, 'opening the transcript fetched more than the full index');
  assert.ok(await page.locator('[data-view-index]').first().innerText().then(text => text.includes('Avery')));
  await page.evaluate(() => {
   const list = document.querySelector('[data-transcript-list]');
   list.scrollTop = list.scrollHeight;
   list.dispatchEvent(new Event('scroll'));
  });
  await page.waitForFunction(() => [...document.querySelectorAll('[data-view-index]')].some(el => Number(el.dataset.cueStart) >= 9900));
  const scrolledCount = await page.locator('[data-view-index]').count();
  assert.ok(scrolledCount <= 48, `painted ${scrolledCount} rows at the end of the transcript`);
  assert.equal(requests.length, 1, 'scrolling fetched another transcript page');
  const seek = async time => {
   await page.evaluate(at => { const video = document.querySelector('video'); video.currentTime = at; video.dispatchEvent(new Event('timeupdate')); }, time);
  };
  await seek(5000);
  await page.waitForFunction(() => [...document.querySelectorAll('[data-view-index]')].some(el => Number(el.dataset.cueStart) === 5000 && el.classList.contains('bg-white/10')));
  assert.equal(requests.length, 1, 'playhead follow fetched another page');
  const beforePastEnd = requests.length;
  for (let i = 0; i < 20; i++) await seek(20000);
  await page.waitForTimeout(200);
  assert.equal(requests.length, beforePastEnd, 'past-end playback refetched the transcript');
  await page.locator('[data-transcript-search]').fill('Fixture cue 4242');
  await page.waitForFunction(() => document.querySelector('[data-transcript-status]')?.textContent === '1 match' && document.querySelector('[data-view-index]')?.dataset.cueStart === '4242');
  assert.equal(requests.length, 1, 'search fetched a page instead of using the full index');
  await page.locator('#attach').click();
  await page.waitForFunction(() => document.querySelector('[data-view-index]')?.textContent.includes('Avery renamed'));
  assert.equal(requests.length, 2, 'speaker rename should reload the index once');
  const beforeIdle = requests.length;
  const mutations = await page.evaluate(() => ({ ...window.__transcriptMutations }));
  await page.waitForTimeout(700);
  const after = await page.evaluate(() => ({ ...window.__transcriptMutations }));
  assert.equal(requests.length, beforeIdle, 'identity refresh caused endless transcript requests');
  assert.ok(after.child - mutations.child < 10, `identity refresh did not settle (${after.child - mutations.child} child mutations)`);
  assert.ok(after.all - mutations.all < 100, `highlight mutations did not settle (${after.all - mutations.all})`);
  await checkMomentFlags(page);
  const searchBeforeAppend = await page.locator('[data-transcript-search]').inputValue();
  await seek(9999);
  await page.evaluate(() => {
    const marker = document.querySelector('#transcript-index-rev');
    marker.dataset.previousRev = marker.dataset.transcriptRev;
    marker.dataset.tailStart = '9999.000';
    marker.dataset.transcriptRev = '3';
  });
  await page.waitForFunction(() => Array.from(document.querySelector('video').textTracks[0].cues)
    .some(cue => cue.text === 'Latest live sentence'));
  assert.equal(requests.at(-1), '9999');
  assert.equal(await page.locator('[data-transcript-search]').inputValue(), searchBeforeAppend);
  assert.equal(await page.evaluate(() => document.querySelector('video').textTracks[0].cues.length < 150), true);
  assert.deepEqual(errors, [], 'browser reported JavaScript errors');
  console.log(JSON.stringify({ ok: true, input_cues: fixture.input_cues, painted_first: firstCount, painted_end: scrolledCount, transcript_requests: requests.length, idle_child_mutations: after.child - mutations.child, idle_mutations: after.all - mutations.all }));
 } finally {
  await browser.close();
  fs.unlinkSync(fixturePath);
  fs.rmdirSync(directory);
 }
})().catch(error => { console.error(error); process.exitCode = 1; });
