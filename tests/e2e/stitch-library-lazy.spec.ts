import { test, expect } from '@playwright/test';
import { login } from './helpers';

test.skip(process.env.WEBSERVER_PORT !== '19115', 'Disposable preview fixture only.');

test('Stitch results load lazily and filters preserve toolbar focus and failed-request rows', async ({ page }) => {
  await login(page);
  const response = await page.goto('/stitch');
  expect(await response!.text()).toContain('Loading projects');
  await expect(page.locator('[data-stitch-library]')).toBeVisible();
  const first = page.locator('.studio-project-title').first();
  await expect(first).toBeVisible();
  const title = (await first.textContent())!.trim();
  const search = page.locator('[data-stitch-library-search] input[type=search]');
  await search.fill(title);
  await search.focus();
  await search.evaluate(el => (window as any).__stitchSearchNode = el);
  await search.press('Enter');
  await expect(page).toHaveURL(/q=/);
  expect(await search.evaluate(el => el === (window as any).__stitchSearchNode)).toBe(true);
  await expect(search).toBeFocused();
  const priorRows = await page.locator('.studio-project-title').allTextContents();
  let fail = true;
  await page.route('**/stitch?**', async route => {
    const url = new URL(route.request().url());
    if (url.searchParams.get('results') === '1' && fail) await route.fulfill({ status: 500, body: 'fixture failure' });
    else await route.continue();
  });
  await search.fill('missing-result-fixture');
  await search.press('Enter');
  await expect(page.getByRole('status').filter({ hasText: 'Could not load projects.' })).toBeVisible();
  expect(await page.locator('.studio-project-title').allTextContents()).toEqual(priorRows);
  fail = false;
  await page.getByRole('button', { name: 'Retry', exact: true }).click();
  await expect(page).toHaveURL(/q=missing-result-fixture/);
  await expect(page.locator('#stitch-library-results')).toContainText('No available projects on this page');
  await page.goBack();
  await expect(first).toBeVisible();
  const libraryURL = page.url();
  await first.click();
  await expect(page.locator('[data-stitch-workspace]')).toBeVisible();
  await page.goBack();
  await expect(page).toHaveURL(libraryURL);
  await expect(page.locator('[data-stitch-library]')).toBeVisible();
});

test('Stitch invalid library deep links normalize through results without a full HTML redirect', async ({ page }) => {
  await login(page);
  for (const query of ['user=invalid', 'folder=invalid', 'folder=99999999-0000-4000-8000-000000000099']) {
    await page.goto('/stitch?' + query);
    await expect(page.locator('[data-stitch-library]')).toBeVisible();
    await expect(page).toHaveURL(/\/stitch$/);
    await expect(page.getByRole('status').filter({ hasText: 'Could not load projects.' })).toBeHidden();
  }
});
