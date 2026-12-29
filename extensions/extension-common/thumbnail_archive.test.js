import test from 'node:test';
import assert from 'node:assert/strict';
import { chromium } from '@playwright/test';

const html = `<!doctype html><html><body style="margin:0;background:#111">
  <div id="movie_player"><button class="ytp-mute-button" aria-label="Mute" style="width:40px;height:40px"></button></div>
  <ytd-rich-item-renderer id="card" style="display:block;width:320px;position:relative">
    <a href="/watch?v=dQw4w9WgXcQ">video</a>
    <div class="stack" style="display:flex;flex-direction:column;gap:8px;width:40px"></div>
  </ytd-rich-item-renderer>
  <ytd-ad-slot-renderer>
    <ytd-rich-item-renderer id="ad" style="display:block;width:320px">
      <a href="/watch?v=abcdefghijk">ad</a>
      <div class="stack" style="display:flex;flex-direction:column;width:40px">
        <button class="ytp-mute-button" aria-label="Mute" style="width:40px;height:40px"></button>
        <button class="ytp-subtitles-button" aria-label="Subtitles" style="width:40px;height:40px"></button>
      </div>
    </ytd-rich-item-renderer>
  </ytd-ad-slot-renderer>
</body></html>`;

test('archive button joins the thumbnail hover stack and leaves with the pointer', async () => {
  const browser = await chromium.launch({ headless: true });
  const page = await browser.newPage({ viewport: { width: 480, height: 360 } });
  try {
    await page.route('https://www.youtube.com/**', (route) => {
      route.fulfill({ status: 200, contentType: 'text/html', body: html });
    });
    await page.goto('https://www.youtube.com/');
    await page.evaluate(() => {
      window.__rewindObservers = 0;
      const Native = window.MutationObserver;
      window.MutationObserver = class extends Native {
        constructor(callback) {
          super(callback);
          window.__rewindObservers += 1;
        }
        disconnect() {
          window.__rewindObservers -= 1;
          super.disconnect();
        }
      };
      window.chrome = {
        storage: { local: {} },
        runtime: {
          sendMessage(message) {
            window.__sent = message;
            return Promise.resolve({ ok: true, data: { job_id: 'job-1' } });
          }
        }
      };
    });
    await page.addScriptTag({ path: 'extensions/extension-common/rewind_common.js' });
    await page.evaluate(() => window.RewindCommon.mountThumbnailArchive());
    const observersBefore = await page.evaluate(() => window.__rewindObservers);
    await page.locator('#card').dispatchEvent('pointerover');
    assert.equal(await page.locator('[data-rewind-hover-archive]').count(), 0);
    assert.equal(await page.evaluate(() => window.__rewindObservers), observersBefore + 1);
    await page.evaluate(() => {
      const stack = document.querySelector('#card .stack');
      for (const [cls, label] of [['ytp-mute-button', 'Mute'], ['ytp-subtitles-button', 'Subtitles']]) {
        const button = document.createElement('button');
        button.className = cls;
        button.setAttribute('aria-label', label);
        button.style.width = '40px';
        button.style.height = '40px';
        stack.appendChild(button);
      }
    });
    const archive = page.locator('#card [data-rewind-hover-archive]');
    await archive.waitFor();
    assert.equal(await page.evaluate(() => window.__rewindObservers), observersBefore);
    const order = await page.evaluate(() => [...document.querySelector('#card .stack').children].map((el) => el.getAttribute('aria-label')));
    assert.deepEqual(order, ['Mute', 'Subtitles', 'Archive with Rewind']);
    const tops = await page.evaluate(() => {
      const stack = document.querySelector('#card .stack');
      return [...stack.children].map((el) => el.getBoundingClientRect().top);
    });
    assert.ok(tops[2] > tops[1], 'archive sits below captions');
    await page.locator('#movie_player').dispatchEvent('pointerover');
    assert.equal(await page.locator('#movie_player [data-rewind-hover-archive]').count(), 0);
    await page.locator('#ad').dispatchEvent('pointerover');
    assert.equal(await page.locator('#ad [data-rewind-hover-archive]').count(), 0);
    await page.locator('#card').dispatchEvent('pointerover');
    await archive.waitFor();
    await archive.click();
    await page.waitForFunction(() => window.__sent?.url === 'https://www.youtube.com/watch?v=dQw4w9WgXcQ');
    assert.equal(await archive.getAttribute('aria-label'), 'Queued');
    await page.evaluate(() => {
      document.querySelector('#card').dispatchEvent(new PointerEvent('pointerout', { bubbles: true, relatedTarget: document.body }));
    });
    await page.waitForFunction(() => !document.querySelector('[data-rewind-hover-archive]'));
  } finally {
    await browser.close();
  }
});
