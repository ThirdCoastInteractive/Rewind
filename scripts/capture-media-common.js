import { createHash } from 'node:crypto';
import { mkdirSync, readFileSync, writeFileSync, statSync, mkdtempSync, copyFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import puppeteer from 'puppeteer';

export const pause = ms => new Promise(resolve => setTimeout(resolve, ms));
export function required(name) {
  const value = process.env[name];
  if (!value) throw new Error(`Set ${name} explicitly for the isolated media fixture.`);
  return value;
}
export function fixtureConfig() {
  const base = new URL(required('BASE_URL'));
  if (!['localhost', '127.0.0.1'].includes(base.hostname) || base.port !== '19115' || base.protocol !== 'http:') throw new Error('Capture requires the isolated localhost:19115 fixture.');
  if (required('CAPTURE_FIXTURE') !== 'rewind-redesign-media') throw new Error('Unexpected capture fixture.');
  return { base: base.origin, build: required('CAPTURE_BUILD_ID'), fixture: process.env.CAPTURE_FIXTURE,
    username: required('TEST_USERNAME'), password: required('TEST_PASSWORD'), video: required('TARGET_VIDEO_ID'),
    stitch: required('TARGET_STITCH_ID'), show: required('TARGET_SHOW_NOTE_ID'), creator: required('TARGET_CREATOR_ID'), creatorPath: process.env.TARGET_CREATOR_PATH || `/creators/${required('TARGET_CREATOR_ID')}`, clip: required('TARGET_CLIP_ID') };
}
export async function startCapture(folder, viewport) {
  const config = fixtureConfig();
  const browser = await puppeteer.launch({ headless: true, executablePath: process.env.CHROME_PATH || (process.platform === 'win32' ? 'C:\\Program Files\\Google\\Chrome\\Application\\chrome.exe' : undefined), args: ['--no-sandbox', '--disable-setuid-sandbox'] });
  const page = await browser.newPage();
  await page.setViewport({ ...viewport, deviceScaleFactor: 1 });
  page.setDefaultTimeout(25000);
  const errors = [];
  page.on('pageerror', error => errors.push(error.message));
  const destination = join(process.cwd(), 'screenshots', folder);
  const output = mkdtempSync(join(tmpdir(), `rewind-media-${folder}-`));
  const records = [];
  let assets;
  page.on('response', response => { if (response.url().startsWith(config.base) && response.status() >= 400 && !response.url().endsWith('/favicon.ico')) errors.push(`HTTP ${response.status()} ${new URL(response.url()).pathname}`); });
  page.on('requestfailed', request => { const reason = request.failure()?.errorText || ''; if (request.url().startsWith(config.base) && !reason.includes('ERR_ABORTED')) errors.push(`Request failed ${new URL(request.url()).pathname}: ${reason}`); });
  async function go(route, selector) {
    errors.length = 0;
    const response = await page.goto(config.base + route, { waitUntil: 'domcontentloaded', timeout: 60000 });
    if (!response?.ok() || page.url().includes('/login')) throw new Error(`Required route unavailable: ${route}`);
    if (new URL(page.url()).pathname !== new URL(config.base + route).pathname) throw new Error(`Required route redirected: ${route}`);
    await page.waitForSelector(selector, { visible: true });
    await pause(700);
    const fingerprint = await page.evaluate(() => [...document.querySelectorAll('link[href*="/static/dist/main.css"],script[src*="/static/dist/main.js"]')].map(el => el.getAttribute('href') || el.getAttribute('src')));
    if (!fingerprint.length) throw new Error('Missing versioned application assets.');
    if (assets && JSON.stringify(assets) !== JSON.stringify(fingerprint)) throw new Error('Application build changed during capture.');
    assets = fingerprint;
    if (await page.evaluate(() => /Paging\s*Fixture/.test(document.body.innerText))) throw new Error('Synthetic paging fixture must be removed before marketing capture.');
    if (errors.length) throw new Error(`${route}: ${errors.join('; ')}`);
  }
  async function theme(theme = 'mono', mode = 'dark') {
    await page.waitForFunction(() => !!window.__dsAPI?.mergePatch);
    await page.evaluate((theme, mode) => window.__dsAPI.mergePatch({ uiTheme: theme, uiColorMode: mode }), theme, mode);
    await page.waitForFunction((theme, mode) => document.documentElement.dataset.theme === theme && document.documentElement.dataset.colorMode === mode, {}, theme, mode);
    await pause(150);
  }
  function recordFile(name, route, selector, themeName = 'mono', mode = 'dark') {
    const file = join(output, name);
    if (statSync(file).size < 1000) throw new Error(`Empty media output: ${name}`);
    records.push({ file: name, route, requiredSelector: selector, viewport, theme: themeName, mode, sha256: createHash('sha256').update(readFileSync(file)).digest('hex') });
  }
  async function shot(name, route, selector, themeName = 'mono', mode = 'dark') {
    await theme(themeName, mode);
    await page.waitForSelector(selector, { visible: true });
    await page.evaluate(async () => {
      for (const image of document.querySelectorAll('[data-timeline-thumbnail]')) {
        const box = image.getBoundingClientRect();
        if (box.width <= 0 || image.hidden) continue;
        if (!image.getAttribute('src') && image.dataset.thumbnailUrl) image.src = image.dataset.thumbnailUrl;
      }
      const images = [...document.images].filter(img => img.getBoundingClientRect().width > 0 && img.currentSrc);
      await Promise.all(images.map(img => { img.loading = 'eager'; return img.decode(); }));
    });
    if (errors.length) throw new Error(errors.join('; '));
    await page.screenshot({ path: join(output, name + '.png'), fullPage: false });
    recordFile(name + '.png', route, selector, themeName, mode);
    console.log(`Captured ${name}`);
  }
  async function login(username = config.username, password = config.password) {
    await browser.deleteCookie(...await browser.cookies());
    await page.goto(config.base + '/login', { waitUntil: 'domcontentloaded' });
    await page.type('input[name="username"]', username);
    await page.type('input[name="password"]', password);
    await Promise.all([page.waitForNavigation({ waitUntil: 'domcontentloaded' }), page.click('button[type="submit"]')]);
    if (page.url().includes('/login')) throw new Error('Fixture login failed.');
  }
  async function readyVideo() {
    await page.waitForFunction(() => [...document.querySelectorAll('video')].some(video => video.readyState >= 2 && video.duration > 21));
    await page.evaluate(async () => {
      const video = [...document.querySelectorAll('video')].find(video => video.readyState >= 2 && video.duration > 21);
      video.muted = true;
      const frame = video.requestVideoFrameCallback ? new Promise((resolve, reject) => { video.requestVideoFrameCallback(resolve); setTimeout(() => reject(new Error('Decoded frame timed out')), 12000); }) : Promise.resolve();
      await new Promise((resolve, reject) => { video.addEventListener('seeked', resolve, { once: true }); setTimeout(() => reject(new Error('Preview seek timed out')), 12000); video.currentTime = 21; });
      await frame;
    });
  }
  function finish(requiredNames) {
    if (errors.length) throw new Error(errors.join('; '));
    if (!requiredNames || requiredNames.length !== records.length || requiredNames.some(name => !records.some(item => item.file === name))) throw new Error('Capture output set is incomplete.');
    mkdirSync(destination, { recursive: true });
    for (const item of records) copyFileSync(join(output, item.file), join(destination, item.file));
    writeFileSync(join(destination, 'manifest.json'), JSON.stringify({ capturedAt: new Date().toISOString(), fixture: config.fixture, build: config.build, baseUrl: config.base, assets, targets: { video: config.video, stitch: config.stitch, show: config.show, creator: config.creator, clip: config.clip }, outputs: records }, null, 2) + '\n');
  }
  return { config, browser, page, output, go, shot, theme, recordFile, login, readyVideo, finish };
}
