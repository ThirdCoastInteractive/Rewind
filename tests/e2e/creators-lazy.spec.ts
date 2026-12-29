import { test, expect } from '@playwright/test';
import { login } from './helpers';

test.skip(process.env.WEBSERVER_PORT !== '19115', 'Disposable fixture only.');

test('Creators initial normalization preserves one-step Back navigation', async ({ page }) => {
  await login(page);
  await page.goto('/videos');
  for (let i = 0; i < 3; i++) {
    await page.evaluate(() => window.RewindNavigation.navigate('/creators'));
    await expect(page.locator('#creator-management')).toBeVisible();
    await expect(page.locator('#creator-management-list')).not.toHaveAttribute('aria-busy', 'true');
    await expect(page.locator('#creator-management-list')).not.toContainText('Loading channels and creators');
    // Wait for the completion event to normalize the URL before going back.
    await expect(page).toHaveURL(/\/creators\?.*page=1/);
    await page.goBack();
    await expect(page).toHaveURL(/\/videos$/);
    await expect(page.locator('#videos-page')).toBeVisible();
  }
});

test('Creators lazily loads scoped rows and defers hidden suggestion markup', async ({ page }) => {
  await login(page);
  const requests: Record<string, unknown>[] = [];
  page.on('request', request => {
    const url = new URL(request.url());
    if (url.pathname === '/api/creators/index') requests.push(JSON.parse(url.searchParams.get('datastar') || '{}'));
  });
  await page.route('**/api/creators/index?**', async route => {
    await new Promise(resolve => setTimeout(resolve, 250));
    await route.continue();
  });
  const response = await page.goto('/creators');
  const html = await response!.text();
  expect(html).toContain('Loading channels and creators');
  expect(html).not.toContain('No matching channels or creators.');
  await expect(page.locator('#creator-management-list')).not.toHaveAttribute('aria-busy', 'true');
  await expect(page.locator('#creator-management-suggestions')).toContainText('Suggestions load when this tab is opened.');
  expect(requests).toHaveLength(1);
  expect(Object.keys(requests[0]).sort()).toEqual(['creatorKind', 'creatorPage', 'creatorQuery', 'creatorSort', 'creatorTab', 'selectedSnapshots', 'targetCreatorID'].sort());
  await expect(page.getByRole('button', { name: /^Suggestions/ })).toBeHidden();
  await page.getByRole('button', { name: 'Manage groups' }).click();
  await page.getByRole('button', { name: /^Suggestions/ }).click();
  await expect(page.locator('#creator-management-suggestions')).not.toContainText('Suggestions load when this tab is opened.');
  expect(requests).toHaveLength(2);
  expect(requests[1].creatorTab).toBe('suggestions');
  await expect(page).toHaveURL(/tab=suggestions/);
  // Repeat shell replacements: each fresh directory must schedule its owned
  // request after DataStar attaches the element's refresh listener.
  for (let i = 0; i < 3; i++) {
    await page.evaluate(() => window.RewindNavigation.navigate('/videos'));
    await expect(page.locator('#videos-page')).toBeVisible();
    await page.evaluate(() => window.RewindNavigation.navigate('/creators'));
	await expect(page.locator('#creator-management')).toBeVisible();
    await expect(page.locator('#creator-management-list')).not.toHaveAttribute('aria-busy', 'true');
    await expect(page.locator('#creator-management-list')).not.toContainText('Loading channels and creators');
  }
});

test('Creators initial failed load offers retry and recovers without navigation', async ({ page }) => {
  await login(page);
  let fail = true;
  await page.route('**/api/creators/index?**', async route => {
    if (fail) await route.fulfill({ status: 500, body: 'fixture failure' });
    else await route.continue();
  });
  await page.goto('/creators');
  await expect(page.locator('#creator-management-list')).toContainText('Could not load channels and creators.');
  await expect(page.locator('#creator-management-list')).toHaveAttribute('aria-busy', 'false');
  fail = false;
  await page.locator('#creator-management-list').getByRole('button', { name: 'Retry', exact: true }).click();
  await expect(page.locator('#creator-management-list')).not.toContainText('Could not load channels and creators.');
  await expect(page.locator('#creator-management-list')).not.toHaveAttribute('aria-busy');
  await expect(page.locator('#creator-management-feedback')).toBeEmpty();
  await expect(page).toHaveURL(/\/creators/);
});
