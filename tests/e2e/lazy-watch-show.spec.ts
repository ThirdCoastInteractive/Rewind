import {test, expect} from '@playwright/test';
import {login} from './helpers';

test('Show keeps both read-only streams alive and cancels both on navigation', async ({page}) => {
  test.skip(!process.env.E2E_SHOW_ID, 'Requires a disposable owned Show fixture');
  await login(page);
  const streams = new Set<string>();
  const cancelled = new Set<string>();
  const streamKind = (url: string) => url.includes('/producer/stream') ? 'producer' : url.includes('/scene/stream') ? 'scene' : null;
  page.on('response', response => {
    const kind = streamKind(response.url());
    if (kind && response.status() === 200) streams.add(kind);
  });
  page.on('requestfailed', request => {
    const kind = streamKind(request.url());
    if (kind) cancelled.add(kind);
  });
  await page.goto(`/show-notes/${process.env.E2E_SHOW_ID}`);
  await expect.poll(() => streams.size).toBe(2);
  await page.waitForTimeout(600);
  expect(cancelled.size).toBe(0);
  await page.locator('#main-nav summary[data-nav-area="library"]').click();
  await page.locator('#main-nav').getByRole('link', {name: 'Library', exact: true}).click();
  await expect(page).toHaveURL(/\/videos$/);
  await expect.poll(() => cancelled.size).toBe(2);
});

test('real Watch SSE patches keep the player and panel input mounted', async ({page}) => {
  test.skip(!process.env.E2E_TASK_VIDEO_ID, 'Requires a disposable video fixture');
  await login(page);
  await page.goto(`/videos/${process.env.E2E_TASK_VIDEO_ID}`);
  await page.evaluate(() => {
    (window as any).__lazyPlayer = document.querySelector('video');
    (window as any).__lazyContext = document.querySelector('#context-search');
  });
  const response = page.waitForResponse(r => r.url().includes('/context-windows?render=1') && r.status() === 200);
  await page.getByRole('button', {name: 'Context', exact: true}).click();
  expect((await response).headers()['content-type']).toContain('text/event-stream');
  await expect(page.locator('#context-window-results')).not.toContainText('Loading context');
  await page.locator('#context-search').fill('retained draft');
  await page.getByRole('button', {name: 'Chapters & markers', exact: true}).click();
  await page.getByRole('button', {name: 'Context', exact: true}).click();
  await expect(page.locator('#context-search')).toHaveValue('retained draft');
  expect(await page.evaluate(() => document.querySelector('video') === (window as any).__lazyPlayer && document.querySelector('#context-search') === (window as any).__lazyContext)).toBe(true);
});

test('Watch loads hidden evidence only on demand and stops hidden processing polling', async ({page}) => {
  test.skip(!process.env.E2E_TASK_VIDEO_ID, 'Requires a disposable video fixture');
  await login(page);
  const counts = {audio: 0, context: 0, jobs: 0, transcript: 0, comments: 0, clips: 0};
  await page.route('**/api/videos/*/**', async route => {
    const url = new URL(route.request().url());
    const path = url.pathname;
    // The visible player has its own JSON context rail; count only the hidden
    // evidence panel's render=1 SSE request, and preserve that player request.
    const key = path.endsWith('/audio-analysis') ? 'audio' : path.endsWith('/context-windows') && url.searchParams.get('render') === '1' ? 'context' : path.endsWith('/jobs') ? 'jobs' : path.endsWith('/transcript/render') ? 'transcript' : path.endsWith('/comments/render') ? 'comments' : path.endsWith('/clips/export-status') ? 'clips' : null;
    if (!key) return route.continue();
    counts[key]++;
    // Empty SSE keeps the real mounted placeholder and its lifecycle attributes.
    await route.fulfill({contentType: 'text/event-stream', body: ': ready\n\n'});
  });
  await page.goto(`/videos/${process.env.E2E_TASK_VIDEO_ID}`);
  await expect(page.locator('[data-watch-page]')).toBeVisible();
  await page.waitForTimeout(1100);
  expect(counts).toEqual({audio: 0, context: 0, jobs: 0, transcript: 0, comments: 0, clips: 0});
  for (const [label, key] of [['Transcript', 'transcript'], ['Comments (0)', 'comments'], ['Clips', 'clips']] as const) {
    await page.getByRole('button', {name: key === 'comments' ? /^Comments \(/ : label, exact: key !== 'comments'}).click();
    await expect.poll(() => counts[key]).toBe(1);
  }
  await page.getByRole('button', {name: 'Audio', exact: true}).click();
  await expect.poll(() => counts.audio).toBe(1);
  await page.getByRole('button', {name: 'Chapters & markers', exact: true}).click();
  await page.getByRole('button', {name: 'Audio', exact: true}).click();
  await page.waitForTimeout(300);
  expect(counts.audio).toBe(1);
  await page.getByRole('button', {name: 'Context', exact: true}).click();
  await expect.poll(() => counts.context).toBeGreaterThan(0);
  const tasks = page.getByRole('tablist', {name: 'Recording tasks'});
  await tasks.getByRole('tab', {name: 'Processing', exact: true}).click();
  await page.locator('#video-jobs-list').scrollIntoViewIfNeeded();
  await expect.poll(() => counts.jobs).toBeGreaterThan(0);
  await tasks.getByRole('tab', {name: 'Details', exact: true}).click();
  await page.getByRole('button', {name: 'Chapters & markers', exact: true}).click();
  const paused = {...counts};
  await page.waitForTimeout(5500);
  expect(counts).toEqual(paused);
});

test('Show Direct sources load once when the controls panel becomes visible', async ({page}) => {
  test.skip(!process.env.E2E_SHOW_ID, 'Requires a disposable owned Show fixture');
  await login(page);
  let requests = 0;
  await page.route('**/api/show-notes/*/content-sources*', async route => {
    requests++;
    await route.fulfill({contentType: 'text/event-stream', body: ': ready\n\n'});
  });
  await page.goto(`/show-notes/${process.env.E2E_SHOW_ID}?layout=planning`);
  await expect(page.locator('[data-workspace-panel="controls"]')).toBeHidden();
  await page.waitForTimeout(500);
  expect(requests).toBe(0);
  await page.getByRole('button', {name: 'Directing', exact: true}).click();
  await expect.poll(() => requests).toBe(1);
  await page.getByRole('button', {name: 'Planning', exact: true}).click();
  await page.getByRole('button', {name: 'Directing', exact: true}).click();
  await page.waitForTimeout(300);
  expect(requests).toBe(1);
});
