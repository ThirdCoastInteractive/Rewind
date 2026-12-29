import { test, expect } from '@playwright/test';

const project = process.env.E2E_STITCH_ID || '54000000-0000-4000-8000-000000000001';
test.beforeEach(async ({ page }) => {
  await page.goto('/login', { waitUntil: 'domcontentloaded' });
  if (new URL(page.url()).pathname === '/login') {
    await page.fill('input[name="username"]', 'e2e_test');
    await page.fill('input[name="password"]', 'e2e_test_password');
    await page.click('button[type="submit"]');
    await page.waitForURL(url => url.pathname !== '/login');
  }
});

test('desktop defers Sources until its tab opens and History until it expands', async ({ page }) => {
  await page.setViewportSize({width:1440,height:900});
  const requests: string[] = [];
  page.on('request', request => requests.push(new URL(request.url()).pathname));
  await page.goto(`/stitch/${project}`, {waitUntil:'domcontentloaded'});
  await expect(page.locator('[data-sync-state]')).toHaveText('Live');
  await expect(page.locator('[data-export-list]')).not.toContainText('Loading exports');
  expect(requests.filter(path=>path==='/api/stitch/sources/json')).toHaveLength(0);
  expect(requests.filter(path=>path.endsWith('/render-jobs'))).toHaveLength(1);
  expect(requests.filter(path=>path.endsWith('/history'))).toHaveLength(0);
  const sources = page.waitForResponse(response=>new URL(response.url()).pathname==='/api/stitch/sources/json'&&response.ok());
  await page.locator('[data-tab="sources"]').click();
  await sources;
  await expect(page.locator('[data-source-list]')).not.toContainText('Loading sources');
  await page.locator('[data-tab="edit"]').click();
  const history = page.waitForResponse(response=>new URL(response.url()).pathname.endsWith('/history')&&response.ok());
  await page.locator('[data-history-list]').locator('..').getByText('History',{exact:true}).click();
  await history;
  await expect(page.locator('[data-history-list]')).not.toContainText('Loading history');
});

test('mobile Tools defers Sources until its tab opens and keeps the loaded list on reopen', async ({ page }) => {
  await page.setViewportSize({width:390,height:844});
  const requests: string[] = [];
  page.on('request', request=>requests.push(new URL(request.url()).pathname));
  await page.goto(`/stitch/${project}`,{waitUntil:'domcontentloaded'});
  await expect(page.locator('[data-sync-state]')).toHaveText('Live');
  await page.waitForTimeout(300);
  const tools = ()=>requests.filter(path=>path==='/api/fonts/json'||path==='/api/stitch/sources/json'||path.endsWith('/render-jobs')||path.endsWith('/history'));
  expect(tools()).toEqual([]);
  const exports = page.waitForResponse(response=>new URL(response.url()).pathname.endsWith('/render-jobs')&&response.ok());
  await page.locator('[data-tools-toggle]').click();
  await exports;
  expect(requests.filter(path=>path==='/api/stitch/sources/json')).toHaveLength(0);
  const sources = page.waitForResponse(response=>new URL(response.url()).pathname==='/api/stitch/sources/json'&&response.ok());
  await page.locator('[data-tab="sources"]').click();
  await sources;
  await expect(page.locator('[data-source-list]')).not.toContainText('Loading sources');
  expect(requests.filter(path=>path.endsWith('/history'))).toHaveLength(0);
  const count = tools().length;
  await page.locator('[data-tools-close]').click();
  await page.locator('[data-tools-toggle]').click();
  expect(tools()).toHaveLength(count);
});
