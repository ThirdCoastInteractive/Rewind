import { test, before, after } from 'node:test';
import assert from 'node:assert/strict';
import { chromium } from '@playwright/test';
import fs from 'node:fs/promises';
import path from 'node:path';

let browser;
before(async () => { browser = await chromium.launch(); });
after(async () => { await browser?.close(); });

async function fixture(t, screen, state = {}) {
  const page = await browser.newPage({
    viewport: {width: screen === 'popup' ? 360 : 760, height: 700},
    colorScheme: state.dark ? 'dark' : 'light',
  });
  const errors = [];
  t.after(async () => {
    await page.close();
    assert.deepEqual(errors, []);
  });
  page.on('pageerror', err => errors.push(err.message));
  const dir = 'extensions/extension-common/';
  const html = await fs.readFile(dir + screen + '.html', 'utf8');
  await page.setContent(html.replace(/<script\b[^>]*><\/script>/gi, '').replace(/<link[^>]*>/gi, ''));
  await page.addStyleTag({path: dir + 'presentation.css'});
  await page.addScriptTag({path: dir + 'rewind_common.js'});
  await page.addScriptTag({path: dir + screen + '_impl.js'});
  await page.evaluate(({screen,state}) => {
    window.fixture = {
      storage: state.storage ?? {serverUrl:'https://rewind.example.org', authToken:'test-only'},
      url: state.url ?? 'https://www.youtube.com/watch?v=fixture',
      calls: [], errors: state.offline, options: 0, uploads: 0
    };
    const f = window.fixture;
    const adapter = {
      storageGet: async () => structuredClone(f.storage),
      storageSet: async values => Object.assign(f.storage, values),
      storageRemove: async keys => keys.forEach(key => delete f.storage[key]),
      openOptionsPage: async () => f.options++,
      getActiveTabUrl: async () => f.url,
      getActiveTab: async () => ({id: 7, url:f.url}),
      executeScript: async () => ({title:'Inside the studio with a live audience', live:state.live}),
      permissionsRequest: async () => !state.deny,
      cookiesGetAll: async () => [{domain:'youtube.com', name:'session', value:'fixture'}],
      getRedirectURL: () => 'https://fixture.invalid/callback',
      runtimeId: () => 'fixture',
      launchWebAuthFlow: async () => 'https://fixture.invalid/callback#token=test-only&state=abc'
    };
    const common = {
      ...window.RewindCommon,
      watchStatusStream: null,
      randomHex: () => 'abc',
      logout: async () => {},
      getStatus: async () => {
        if (f.errors) throw new Error('Server unavailable');
        return {authenticated:true, user:{username:'studio'}, running_jobs:1, cookie_count:0};
      },
      uploadCookiesContent: async () => f.uploads++,
      archiveUrl: async data => f.calls.push(data)
    };
    window[screen === 'options' ? 'RewindOptionsMain' : 'RewindPopupMain'](adapter,common);
    document.dispatchEvent(new Event('DOMContentLoaded'));
  }, {screen, state});
  return page;
}

async function screenshot(page, name) {
  const output = process.env.EXTENSION_SCREENSHOTS_DIR;
  if (!output) return;
  await fs.mkdir(output, { recursive:true });
  await page.mouse.move(0,0);
  await page.locator('main').screenshot({path: path.join(output,name + '.png')});
}

test('popup guides first use and blocks internal pages', async t => {
  const page = await fixture(t,'popup',{storage:{}});
  await page.locator('#loginBtn').waitFor();
  assert.equal(await page.isVisible('#settingsBtn'),false);
  await page.click('#loginBtn');
  assert.equal(await page.evaluate(() => fixture.options),1);
  assert.equal(await page.isVisible('#archiveBtn'),false);
  await screenshot(page,'setup');
  const invalid = await fixture(t,'popup',{url:'chrome://settings'});
  await invalid.getByText('Open a video tab').waitFor();
  assert.equal(await invalid.isVisible('#archiveBtn'),false);
});

test('popup recovers from disconnect and cookie denial without a stale or duplicate archive', async t => {
  const page = await fixture(t,'popup',{offline:true,deny:true});
  await page.locator('#retryBtn').waitFor();
  await page.evaluate(() => { fixture.errors = false; });
  await page.click('#retryBtn');
  await page.locator('#cookieOptions').waitFor();
  assert.equal(await page.locator('#archiveBtn').textContent(), 'Archive video');
  await screenshot(page,'ready');
  await page.click('summary');
  await page.click('#sendCookies');
  await page.getByText(/Permission denied/).waitFor();
  assert.equal(await page.isChecked('#sendCookies'),false);
  await page.evaluate(() => { fixture.url = 'https://example.org/next'; });
  await page.click('#archiveBtn');
  await page.getByText(/tab or account changed/).waitFor();
  assert.equal(await page.evaluate(() => fixture.calls.length),0);
  await page.evaluate(() => { document.getElementById('archiveBtn').click(); document.getElementById('archiveBtn').click(); });
  await page.locator('#progressLink').waitFor();
  assert.deepEqual(await page.evaluate(() => [fixture.calls.length, fixture.uploads]),[1,0]);
});

test('live controls are visible and submit minutes as seconds with explicit cookies', async t => {
  const page = await fixture(t,'popup',{live:true, dark:true});
  await page.check('#liveFromStart');
  await page.fill('#waitMinutes','2');
  await page.click('summary');
  await page.check('#sendCookies');
  await page.getByText('On',{exact:true}).waitFor();
  assert.equal(await page.locator('#archiveBtn').textContent(), 'Archive live stream');
  await screenshot(page,'live');
  assert.ok(await page.locator('main').evaluate(node => node.offsetHeight <= 600));
  await page.click('#archiveBtn');
  await page.locator('#progressLink').waitFor();
  assert.deepEqual(await page.evaluate(() => [fixture.calls[0].live_from_start,fixture.calls[0].wait_for_video,fixture.uploads]),[true,120,1]);
});

test('switching servers isolates login, cookie choices and pending marks', async t => {
  const page = await fixture(t,'options',{storage:{
    serverUrl:'https://old.example.org', authToken:'old',
    cookiesEnabledBySite:{'youtube.com':true}, rewindMarksByUrl:{example:{status:'waiting'}}
  }});
  await page.getByText(/Connected as/).waitFor();
  await page.fill('#serverUrl','file:///folder');
  await page.press('#serverUrl','Enter');
  await page.getByText(/Enter an http/).waitFor();
  await page.fill('#serverUrl','https://new.example.org/videos');
  await page.press('#serverUrl','Enter');
  await page.locator('#loginBtn').waitFor();
  const stored = await page.evaluate(() => fixture.storage);
  assert.equal(stored.serverUrl,'https://new.example.org');
  assert.equal(stored.authToken,'');
  assert.deepEqual(stored.cookiesEnabledBySite,{});
  assert.deepEqual(stored.rewindMarksByUrl,{});
  assert.equal(stored['rewindPending:https://old.example.org'].marks.example.status,'waiting');
  await page.click('#loginBtn');
  await page.getByText(/Connected as/).waitFor();
  await screenshot(page,'settings');
  await page.uncheck('#showMarks');
  await page.uncheck('#showThumbnails');
  assert.deepEqual(await page.evaluate(() => [fixture.storage.showMarks, fixture.storage.showThumbnails]), [false,false]);
  await page.click('#logoutBtn');
  await page.locator('#loginBtn').waitFor();
  assert.equal(await page.evaluate(() => fixture.storage.authToken),undefined);
});

test('player controls follow preference changes without a page reload', async t => {
  const page = await browser.newPage();
  t.after(() => page.close());
  await page.evaluate(() => {
    window.prefs = {showMarks:false};
    window.chrome = {};
    window.chrome.storage = {
      local:{get:async () => prefs},
      onChanged:{addListener:fn => { window.notify = fn; }}
    };
    window.RewindCommon = {
      mountMarkBar() { window.__rewindMarkBarController = {destroy(){delete window.__rewindMarkBarController;}}; },
      mountThumbnailArchive() { window.__rewindThumbnailArchive = {destroy(){delete window.__rewindThumbnailArchive;}}; }
    };
  });
  await page.addScriptTag({path:'extensions/extension-common/content_marks.js'});
  await page.waitForFunction(() => !window.__rewindMarkBarController && window.__rewindThumbnailArchive);
  await page.evaluate(() => {
    window.prefs = {showMarks:true,showThumbnails:false};
    window.notify({showMarks:{newValue:true},showThumbnails:{newValue:false}}, 'local');
  });
  await page.waitForFunction(() => window.__rewindMarkBarController && !window.__rewindThumbnailArchive);
});
