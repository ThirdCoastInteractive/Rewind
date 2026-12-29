import test from 'node:test';
import assert from 'node:assert/strict';
import fs from 'node:fs/promises';
import os from 'node:os';
import path from 'node:path';
import { chromium } from '@playwright/test';

test('Chrome and Firefox presentation uses configured origins and synthetic adapters', async () => {
  const browser = await chromium.launch({ headless: true });
  const output = process.env.EXTENSION_SCREENSHOTS_DIR || path.join(os.tmpdir(), 'rewind-extension-review');
  await fs.mkdir(output, { recursive: true });
  try {
    const css = await fs.readFile('extensions/extension-common/presentation.css', 'utf8');
    for (const variant of ['chrome-extension-v3', 'firefox-extension']) {
      for (const screen of ['popup', 'options']) {
        for (const theme of ['light', 'dark']) {
          const context = await browser.newContext({
            viewport: { width: screen === 'popup' ? 360 : 760, height: 900 },
            colorScheme: theme
          });
          const page = await context.newPage();
          const errors = [];
          page.on('pageerror', err => errors.push(err.message));
          let html = await fs.readFile(`extensions/${variant}/${screen}.html`, 'utf8');
          html = html.replace(/<script\b[^>]*>[\s\S]*?<\/script>/gi, '').replace(/<link[^>]*>/gi, `<style>${css}</style>`);
          await page.setContent(html);
          await page.evaluate(() => {
            window.fixtureCalls = { tabs: [], cookies: 0, archives: 0 };
            window.fixtureAdapter = {
              storageGet: async () => ({ serverUrl: 'https://fixture.invalid', authToken: 'synthetic-only', cookiesEnabledBySite: {} }),
              getActiveTabUrl: async () => 'https://example.invalid/video',
              getActiveTab: async () => ({ id: 1 }),
              executeScript: async () => ({ live: false, title: 'A public video worth keeping', mediaUrl: '' }),
              tabsCreate: async url => window.fixtureCalls.tabs.push(url),
              cookiesGetAll: async () => { window.fixtureCalls.cookies++; return []; },
              openOptionsPage: async () => {},
              sendMessage: async () => {},
            };
            window.fixtureCommon = {
              STORAGE_KEYS: { serverUrl: 'serverUrl', authToken: 'authToken', cookiesEnabledBySite: 'cookiesEnabledBySite' },
              siteKeyFromUrl: () => 'example.invalid',
              inspectPageLive: () => ({}),
              getStatus: async () => ({ authenticated: true, user: { username: 'fixture-viewer' }, running_jobs: 2, cookie_count: 0 }),
              archiveUrl: async () => { window.fixtureCalls.archives++; return { reused: true, redirect: '/jobs/fixture' }; },
            };
            window.close = () => {};
          });
          await page.addScriptTag({ path: `extensions/extension-common/${screen}_impl.js` });
          await page.evaluate(screen => {
            window[screen === 'popup' ? 'RewindPopupMain' : 'RewindOptionsMain'](window.fixtureAdapter, window.fixtureCommon);
            document.dispatchEvent(new Event('DOMContentLoaded'));
          }, screen);
          await page.waitForFunction(() => document.querySelector('[data-instance-path]')?.getAttribute('aria-disabled') === 'false');
          const links = await page.$$eval('[data-instance-path]', items => items.map(item => item.href));
          assert.deepEqual(links, ['https://fixture.invalid/videos', 'https://fixture.invalid/jobs', 'https://fixture.invalid/settings']);
          assert.equal(await page.evaluate(() => document.documentElement.scrollWidth > innerWidth), false);
          if (screen === 'popup') {
            await page.waitForFunction(() => !document.getElementById('archiveBtn').disabled);
            assert.equal(await page.$eval('details', el => el.open), false);
            await page.click('#archiveBtn');
            await page.waitForFunction(() => document.getElementById('result').textContent.includes('Already queued'));
            assert.equal(await page.$eval('#phase', el => el.textContent), 'Queued');
            assert.equal(await page.$eval('[data-instance-path="/jobs"]', el => el.textContent), 'Downloads');
            assert.equal(await page.isVisible('[data-instance-path="/jobs"]'), false);
            assert.equal(await page.locator('#progressLink').textContent(), 'View downloads');
            assert.equal(await page.evaluate(() => window.fixtureCalls.cookies), 0);
            assert.equal(await page.evaluate(() => window.fixtureCalls.archives), 1);
            assert.deepEqual(await page.evaluate(() => window.fixtureCalls.tabs), []);
          } else {
            await page.waitForFunction(() => document.getElementById('status').textContent.includes('Connected'));
            await page.evaluate(() => { window.fixtureCommon.getStatus = async () => { throw new Error('<img src=x>fixture failure'); }; });
            await page.click('#testBtn');
            await page.waitForFunction(() => document.getElementById('status').textContent.includes('Connection failed'));
            assert.equal(await page.$eval('#status', el => el.children.length), 0);
          }
          assert.deepEqual(errors, []);
          await page.screenshot({ path: path.join(output, `${variant}-${screen}-${theme}.png`), fullPage: true });
          await context.close();
        }
      }
    }
  } finally { await browser.close(); }
});
