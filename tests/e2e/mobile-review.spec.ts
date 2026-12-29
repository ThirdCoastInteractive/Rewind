import { test, expect, type Page } from '@playwright/test';
import { execFileSync } from 'node:child_process';
import { mkdtemp, readFile, rm } from 'node:fs/promises';
import { tmpdir } from 'node:os';
import path from 'node:path';

let dir: string;
test.beforeAll(async () => {
  test.setTimeout(120_000);
  dir = await mkdtemp(path.join(tmpdir(), 'rewind-review-'));
  execFileSync('go', ['test', './cmd/web/templates', '-run', '^TestMobileReviewFixture$', '-count=1'], {
    env: { ...process.env, REVIEW_FIXTURE_DIR: dir }, stdio: 'inherit',
  });
});
test.afterAll(async () => { if (dir) await rm(dir, { recursive: true, force: true }); });

function fixture(name: string) {
  return readFile(path.join(dir, name + '.html'), 'utf8');
}
async function layout(page: Page) {
  return page.evaluate(() => {
    const rect = (selector: string) => document.querySelector(selector)!.getBoundingClientRect();
    const y = (selector: string) => Math.round(rect(selector).top + scrollY);
    return {
      article: y('.stitch-review-meta'),
      notes: y('.stitch-review-actions'),
      player: y('.stitch-review-stage'),
      pageHeight: document.documentElement.scrollHeight,
      overflow: document.documentElement.scrollWidth - innerWidth,
    };
  });
}

test.use({ isMobile: true, hasTouch: true, viewport: { width: 390, height: 730 } });
for (const shape of ['portrait', 'landscape']) {
  for (const mode of ['live', 'file']) {
    test(shape + ' ' + mode + ' review stays in place when scrolling', async ({ page }) => {
      const html = await fixture(shape + (mode === 'file' ? '-file' : ''));
      await serveReview(page, html);
      await page.goto('/review/queue');
      const pending = await layout(page);
      if (mode === 'live') {
        await page.locator('[id^="stitch-review-live-"]').evaluate((el, loaded) => { el.outerHTML = loaded; }, await fixture(shape + '-loaded'));
        await page.locator('[data-transport-time]').evaluate(el => { el.textContent = '0:00 / 2:00'; });
      }
      const loaded = await layout(page);
      expect(loaded.overflow).toBe(0);
      const player = page.locator(mode === 'file' ? '.stitch-review-player' : '.stitch-preview');
      expect((await player.boundingBox())!.height).toBeGreaterThan(shape === 'portrait' ? 400 : 180);
      await page.evaluate(top => scrollTo(0, top - 200), loaded.article);
      const scroll = await page.evaluate(() => scrollY);
      expect(scroll).toBeGreaterThan(100);
      for (const height of [810, 754, 730]) {
        await page.setViewportSize({width: 390, height});
        expect(await layout(page)).toEqual(loaded);
        expect(await page.evaluate(() => scrollY)).toBe(scroll);
      }
      await page.evaluate(() => {
        document.querySelector('[data-timing-progress]')?.remove();
        document.querySelector<HTMLImageElement>('.stitch-review-meta img')!.src = 'data:image/svg+xml,<svg xmlns="http://www.w3.org/2000/svg" width="640" height="360"/>';
      });
      await page.locator('.stitch-review-meta img').evaluate(img => (img as HTMLImageElement).decode());
      expect(await layout(page)).toEqual(loaded);
      expect(loaded).toEqual(pending);
    });
  }
}

async function serveReview(page: Page, html: string) {
  await page.route('**/*', async route => {
    const url = new URL(route.request().url());
    if (url.pathname === '/review/queue' || url.pathname === '/review') return route.fulfill({ contentType: 'text/html', body: html });
    if (url.pathname === '/static/dist/stitch-review.js') return route.fulfill({ path: '.' + url.pathname, contentType: 'application/javascript' });
    if (url.pathname === '/fixture.mp4') {
      const file = await readFile('scratch/stitch-demo/sample.mp4');
      const range = /^bytes=(\d+)-(\d*)$/.exec(route.request().headers().range || '');
      const start = Number(range?.[1] || 0);
      const end = Math.min(file.length - 1, Number(range?.[2] || file.length - 1));
      return route.fulfill({
        status: range ? 206 : 200, contentType: 'video/mp4', body: file.subarray(start, end + 1),
        headers: { 'accept-ranges': 'bytes', ...(range && {'content-range': `bytes ${start}-${end}/${file.length}`}) },
      });
    }
    if (/^\/static\/dist\/(main|stitch-workspace|video-player)\.css$/.test(url.pathname)) {
      return route.fulfill({ path: '.' + url.pathname, contentType: 'text/css' });
    }
    return route.abort();
  });
}

test.describe('desktop export controls', () => {
  test.use({ isMobile: false, hasTouch: false, viewport: { width: 1180, height: 640 } });
  for (const view of ['portrait-file', 'landscape-file', 'approved']) {
    test(view + ' keeps the transport visible and handles playback shortcuts', async ({ page }) => {
      await serveReview(page, await fixture(view));
      await page.goto(view === 'approved' ? '/review' : '/review/queue');
      const video = page.locator('video.stitch-review-player');
      if (view === 'approved') {
        await page.locator('#approved-player').evaluate((dialog: HTMLDialogElement) => {
          dialog.querySelector('video')!.src = '/fixture.mp4';
          dialog.showModal();
        });
      }
      const scrub = page.locator('[data-transport-scrub]');
      await expect(scrub).toBeEnabled();
      await expect(video).toHaveJSProperty('controls', false);
      for (const selector of ['[data-transport="play"]', '[data-transport-rate]', '[data-transport-time]', '[data-transport-scrub]']) {
        await expect(page.locator(selector)).toBeInViewport({ ratio: 1 });
      }
      expect(await scrub.evaluate(el => el.tagName)).toBe('DIV');
      await scrub.click();
      await expect.poll(() => video.evaluate((el: HTMLVideoElement) =>
        Math.abs(el.currentTime - el.duration / 2))).toBeLessThan(0.1);
      await expect(scrub).toHaveCSS('outline-style', 'none');
      await page.keyboard.press('k');
      await expect(video).toHaveJSProperty('paused', false);
      await video.click();
      await expect(video).toHaveJSProperty('paused', true);
      await page.keyboard.press('Home');
      await page.keyboard.press('ArrowRight');
      await expect(video).toHaveJSProperty('currentTime', 5);
      await page.keyboard.press('m');
      await expect(video).toHaveJSProperty('muted', true);
      await page.keyboard.press('>');
      await expect(page.locator('[data-transport-rate]')).toHaveValue('1.25');
      await scrub.focus();
      await page.keyboard.press('ArrowRight');
      await expect(video).toHaveJSProperty('currentTime', 10);
      await page.keyboard.press('Space');
      await expect(video).toHaveJSProperty('paused', false);
      if (view !== 'approved') {
        await page.locator('textarea[name="note"]').press('k');
        await expect(video).toHaveJSProperty('paused', false);
      }
    });
  }
});

test('review gallery keeps cards in place when thumbnails load during scroll', async ({ page }) => {
  await serveReview(page, await fixture('gallery'));
  await page.goto('/review');
  await expect(page.locator('.approved-card')).toHaveCount(24);
  const positions = () => page.locator('.approved-card').evaluateAll(cards =>
    cards.map(card => Math.round(card.getBoundingClientRect().top + scrollY)));
  const before = await positions();
  await page.evaluate(top => scrollTo(0, top - 80), before[8]);
  await page.setViewportSize({ width: 390, height: 810 });
  await page.locator('.approved-thumb img').evaluateAll(images => Promise.all(images.map(img => {
    const cover = img as HTMLImageElement;
    cover.loading = 'eager';
    cover.src = 'data:image/svg+xml,<svg xmlns="http://www.w3.org/2000/svg" width="640" height="360"/>';
    return cover.decode();
  })));
  expect(await positions()).toEqual(before);
  expect(await page.evaluate(() => scrollY)).toBe(before[8] - 80);
});
