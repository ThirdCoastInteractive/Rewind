import { test, expect } from '@playwright/test';

test.beforeEach(async ({ page }) => {
  await page.goto('/login', { waitUntil: 'domcontentloaded' });
  if (new URL(page.url()).pathname === '/login') {
    await page.fill('input[name="username"]', 'e2e_test');
    await page.fill('input[name="password"]', 'e2e_test_password');
    await page.click('button[type="submit"]');
    await page.waitForURL(url => url.pathname !== '/login');
  }
});

test('Account defers Fonts on hard and partial navigation; reveal patches both fragments once', async ({ page }) => {
  const fonts: string[] = [];
  page.on('request', request => { if (/\/api\/fonts|fonts\.googleapis\.com/.test(request.url())) fonts.push(request.url()); });
  await page.goto('/settings', { waitUntil: 'domcontentloaded' });
  await expect(page.locator('#settings-account')).toBeVisible();
  await page.waitForTimeout(300);
  expect(fonts).toEqual([]);
  await page.goto('/creators', { waitUntil: 'domcontentloaded' });
  await page.locator('#main-nav summary[data-nav-area="account"]').click();
  await page.locator('#main-nav a[href="/settings"]').click();
  await expect(page.locator('#settings-account')).toBeVisible();
  await page.waitForTimeout(300);
  expect(fonts).toEqual([]);
  const installed = page.waitForResponse(response => new URL(response.url()).pathname === '/api/fonts' && response.ok());
  const catalog = page.waitForResponse(response => new URL(response.url()).pathname === '/api/fonts/catalog' && response.ok());
  await page.getByRole('tab', { name: 'Fonts', exact: true }).click();
  await Promise.all([installed, catalog]);
  await expect(page.locator('#font-installed')).not.toContainText('Loading installed');
  await expect(page.locator('#font-catalog')).not.toContainText('Loading the typeface');
  const apiCount = fonts.filter(url => url.includes('/api/fonts')).length;
  await page.getByRole('tab', { name: 'Account', exact: true }).click();
  await page.goBack();
  await expect(page.locator('#settings-fonts')).toBeVisible();
  expect(fonts.filter(url => url.includes('/api/fonts')).length).toBe(apiCount);
});

test('direct Fonts entry loads both fragments without needing a retry', async ({ page }) => {
  const installed = page.waitForResponse(response => new URL(response.url()).pathname === '/api/fonts' && response.ok());
  const catalog = page.waitForResponse(response => new URL(response.url()).pathname === '/api/fonts/catalog' && response.ok());
  await page.goto('/settings?section=fonts', { waitUntil: 'domcontentloaded' });
  await Promise.all([installed, catalog]);
  await expect(page.locator('#font-installed')).not.toContainText('Loading installed');
  await expect(page.locator('#font-catalog')).not.toContainText('Loading the typeface');
  await expect(page.getByRole('button', { name: 'Retry', exact: true })).toBeHidden();
});

test('direct Fonts entry exposes transport failure and retries both fragment owners', async ({ page }) => {
  let fail = true;
  await page.route('**/api/fonts/catalog*', route => fail ? route.abort('failed') : route.continue());
  await page.goto('/settings?section=fonts', { waitUntil: 'domcontentloaded' });
  await expect(page.getByRole('button', { name: 'Retry', exact: true })).toBeVisible();
  fail = false;
  const installed = page.waitForResponse(response => new URL(response.url()).pathname === '/api/fonts' && response.ok());
  const catalog = page.waitForResponse(response => new URL(response.url()).pathname === '/api/fonts/catalog' && response.ok());
  await page.getByRole('button', { name: 'Retry', exact: true }).click();
  await Promise.all([installed, catalog]);
  await expect(page.locator('#font-installed')).not.toContainText('Loading installed');
  await expect(page.locator('#font-catalog')).not.toContainText('Loading the typeface');
  await expect(page.getByRole('button', { name: 'Retry', exact: true })).toBeHidden();
});
