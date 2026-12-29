import { test, expect } from '@playwright/test';

test('shell history restores the last position in each direction after a delayed swap', async ({ page }) => {
  await page.route('**/*', route => route.fulfill({
    contentType: 'text/html',
    body: '<main id="page-content" tabindex="-1" style="height:3500px"></main>',
  }));
  await page.goto('/videos');
  await page.addScriptTag({ path: 'static/js/lib/navigation.js' });
  await page.evaluate(() => {
    const app = window as any;
    app.__dsAPI = {mergePatch() {}};
    window.addEventListener('rewind-navigate', () => setTimeout(() => {
      app.RewindNavigation.beforeSwap();
      document.querySelector('main')!.outerHTML = `<main id="page-content" data-page="${location.pathname}" tabindex="-1" style="height:3500px"></main>`;
      app.RewindNavigation.afterSwap();
    }, 80));
  });
  const position = () => page.evaluate(() => scrollY);
  await page.evaluate(() => scrollTo(0, 900));
  await page.evaluate(() => (window as any).RewindNavigation.navigate('/review'));
  await expect.poll(position).toBe(0);
  await page.evaluate(() => scrollTo(0, 500));
  await page.goBack();
  await expect(page.locator('main')).toHaveAttribute('data-page', '/videos');
  await expect.poll(position).toBe(900);
  await page.goForward();
  await expect(page.locator('main')).toHaveAttribute('data-page', '/review');
  await expect.poll(position).toBe(500);
});
