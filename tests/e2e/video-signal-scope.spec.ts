import { test, expect } from '@playwright/test';

// Uses the existing disposable fixture user; never registers or changes archive data.
test('video refresh sends nested asset filters and arrays without unrelated page signals', async ({ page }) => {
  await page.goto('/login', { waitUntil: 'domcontentloaded' });
  if (new URL(page.url()).pathname === '/login') {
    await page.fill('input[name="username"]', 'e2e_test');
    await page.fill('input[name="password"]', 'e2e_test_password');
    await page.click('button[type="submit"]');
    await page.waitForURL(url => url.pathname !== '/login');
  }
  await page.goto('/videos', { waitUntil: 'domcontentloaded' });
  await page.waitForFunction(() => Boolean((window as any).__dsAPI?.mergePatch && (window as any).refreshVideoIndex));
  const payload = (url: string) => JSON.parse(new URL(url).searchParams.get('datastar') || '{}');
  const requestPromise = page.waitForRequest(request => {
    if (new URL(request.url()).pathname !== '/api/videos/index') return false;
    return payload(request.url()).assetFilters?.context === true;
  });
  await page.evaluate(() => {
    (window as any).__dsAPI.mergePatch({ assetFilters: { context: true }, requiredAssets: ['context'], tags: ['scope-check'], unrelatedSecret: 'must-not-leave-page' });
    (window as any).refreshVideoIndex();
  });
  const signals = payload((await requestPromise).url());
  expect(signals.assetFilters.context).toBe(true);
  expect(signals.requiredAssets).toEqual(['context']);
  expect(signals.tags).toEqual(['scope-check']);
  expect(signals).not.toHaveProperty('unrelatedSecret');
});
