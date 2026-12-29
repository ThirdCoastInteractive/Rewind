#!/usr/bin/env node
import { startCapture, pause } from './capture-media-common.js';
const capture = await startCapture('readme', { width: 1440, height: 900 });
const { config: c, page, go, shot } = capture;
try {
  await capture.login();
  const screens = [
    ['home', '/', 'form[action="/archive"]'], ['videos', '/videos?scope=all', '#videos-grid a'],
    ['creators', '/creators', '.creator-directory-entry'], ['creator-view', c.creatorPath, 'h1'],
    ['follows', '/follows', 'h1'], ['network', '/network', '#network-graph svg circle'],
    ['wiki', '/wiki', 'h1'], ['visual', '/visual', 'h1'],
    ['investigate', '/investigate', 'h1'], ['analyzer', '/channels/analyze', 'h1'],
    ['clips', '/clips?scope=all', `a[href*="clip=${c.clip}"]`],
    ['stitch', '/stitch?user=all', `a[href="/stitch/${c.stitch}"]`],
    ['stitch-editor', `/stitch/${c.stitch}`, '[data-stitch-workspace]'],
    ['show-notes', '/show-notes', 'h1'], ['show-notes-editor', `/show-notes/${c.show}`, '[data-show-workspace]'],
    ['jobs', '/jobs', '#jobs-list'], ['exports', '/exports', 'h1'],
    ['settings', '/settings', 'form'], ['keybindings', '/settings/keybindings', '#keybinding-settings'],
    ['people', '/people', '.people-person-card'],
    ['person', '/people/51000000-0000-4000-8000-000000000001', 'h1'],
    ['agents', '/agents', '#agents-activity'],
    ['upload', '/upload', '#upload-zone'],
  ];
  for (const [name, route, selector] of screens) {
    await go(route, selector);
    if (name === 'home') {
      await page.waitForSelector('#recently-archived a[href^="/videos/"]', {visible: true});
      await page.waitForFunction(() => document.querySelector('#home-stats') && !document.querySelector('#home-stats .skeleton, #home-stats .skeleton-text'));
    }
    if (name === 'stitch-editor') {
      await page.waitForFunction(() => !/loading/i.test(document.querySelector('[data-sync-state]')?.textContent || 'loading'));
      await page.waitForFunction(() => Number(document.querySelector('[data-duration-us]')?.dataset.durationUs || 0) > 0);
    }
    if (name === 'analyzer') await page.waitForFunction(() => /Stan Miller/.test(document.body.innerText));
    if (name === 'people') await page.waitForSelector('.people-portrait img', { visible: true });
    await shot(name, route, selector);
  }
  await go('/people', '.people-person-card');
  await page.click('[data-agent-toggle]');
  await page.waitForFunction(() => /contrast is the first decision/i.test(document.querySelector('#rewind-agent')?.innerText || ''));
  await shot('assistant', '/people', '#rewind-agent');
  const watch = `/videos/${c.video}`;
  await go(watch, '#videoPlayer, [data-watch-page]');
  await capture.readyVideo();
  async function tab(text) {
    const clicked = await page.evaluate(text => {
      const button = [...document.querySelectorAll('button')].find(button => button.textContent.trim() === text);
      if (!button) return false;
      button.click(); return true;
    }, text);
    if (!clicked) throw new Error(`Missing required ${text} tab.`);
    await pause(700);
  }
  await tab('Transcript');
  await page.waitForSelector('[data-transcript-search]', { visible: true });
  await shot('video-detail', watch, '[data-transcript-search]');
  const transcriptQuery = process.env.TRANSCRIPT_QUERY || 'contrast';
  await page.type('[data-transcript-search]', transcriptQuery);
  await page.waitForFunction(query => [...document.querySelectorAll('[data-cue-text]')].some(cue => cue.getBoundingClientRect().height > 0 && !cue.classList.contains('hidden') && cue.dataset.cueText.toLowerCase().includes(query.toLowerCase())), {}, transcriptQuery);
  await pause(600);
  await shot('video-detail-search', watch, '[data-transcript-search]');
  await tab('Context');
  await shot('video-detail-context', watch, '#page-content');
  const cut = `/videos/${c.video}/cut?clip=${c.clip}`;
  await go(cut, '[data-cut-page]');
  await page.waitForFunction(() => window.cutEditor?.duration > 0);
  await capture.readyVideo();
  await shot('cut-editor', cut, '[data-cut-page]');
  await tab('Look');
  await page.waitForSelector('#filter-stack', { visible: true });
  await shot('cut-editor-filters', cut, '#filter-stack');
  await go('/creators', '.creator-directory-entry');
  for (const theme of ['mono', 'federal', 'amber', 'ultraviolet']) {
    for (const mode of ['dark', 'light']) await shot(`theme-${theme}-${mode}`, '/creators', '.creator-directory-entry', theme, mode);
  }
  await capture.login(process.env.TEST_ADMIN_USERNAME || 'e2e_admin', c.password);
  await go('/admin', 'h1');
  await shot('admin', '/admin', 'h1');
  await go('/admin/processing', 'h1');
  await shot('processing', '/admin/processing', 'h1');
  await capture.login();
  capture.finish([...screens.map(([name]) => name + '.png'), 'assistant.png', 'video-detail.png', 'video-detail-search.png', 'video-detail-context.png', 'cut-editor.png', 'cut-editor-filters.png', 'admin.png', 'processing.png', ...['mono', 'federal', 'amber', 'ultraviolet'].flatMap(theme => ['dark', 'light'].map(mode => `theme-${theme}-${mode}.png`))]);
} finally { await capture.browser.close(); }
