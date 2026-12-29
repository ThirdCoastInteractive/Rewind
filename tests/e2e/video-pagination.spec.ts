import { expect, test } from '@playwright/test';

test('library pagination keeps order, focus and search state across page changes', async ({ page }) => {
  await page.goto('/login', { waitUntil: 'domcontentloaded' });
  if (new URL(page.url()).pathname === '/login') {
    await page.fill('input[name="username"]', 'e2e_test');
    await page.fill('input[name="password"]', 'e2e_test_password');
    await page.click('button[type="submit"]');
    await page.waitForURL(url => url.pathname !== '/login');
  }

  const prefetch = page.waitForRequest(request => {
    const url = new URL(request.url());
    return url.pathname === '/api/videos/index' && url.searchParams.get('prefetch') === '1';
  }, {timeout: 8000}).catch(() => null);
  await page.goto('/videos?pageSize=24', {waitUntil:'domcontentloaded'});
  const nav = page.locator('#videos-pagination');
  await expect(nav).toHaveAttribute('data-current-page', '1');
  const pages = Number(await nav.getAttribute('data-total-pages'));
  test.skip(pages < 2, 'Requires two pages of playable videos');
  const request = await prefetch;
  expect(request).toBeTruthy();
  const signals = JSON.parse(new URL(request!.url()).searchParams.get('datastar')!);
  expect(signals.page).toBe(2);
  expect(signals.scopeChosen).toBe(false);
  const cards = page.locator('#videos-grid [data-video-id]');
  const first = await cards.first().getAttribute('data-video-id');
  await nav.getByRole('button', {name:'Next page'}).click();
  await expect(nav).toHaveAttribute('data-current-page','2');
  await expect(cards.first()).not.toHaveAttribute('data-video-id',first!);
  await expect(page.locator('#videos-grid')).toBeFocused();
  await page.keyboard.press('ArrowLeft');
  await expect(nav).toHaveAttribute('data-current-page','1');
  await expect(cards.first()).toHaveAttribute('data-video-id',first!);
  await nav.getByLabel('Jump to').fill(String(pages));
  await nav.getByLabel('Jump to').press('Enter');
  await expect(nav).toHaveAttribute('data-current-page',String(pages));
  await expect(nav.getByRole('button', {name:'Last page'})).toBeDisabled();
  expect(new URL(page.url()).searchParams.get('page')).toBe(String(pages));
  await page.setViewportSize({width:375,height:812});
  expect(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth)).toBe(true);
  await nav.getByRole('button', {name:'First page'}).click();
  await expect(nav).toHaveAttribute('data-current-page','1');
});
