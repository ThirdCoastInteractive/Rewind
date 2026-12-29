#!/usr/bin/env node
import { spawnSync } from 'node:child_process';
import { join } from 'node:path';
import { copyFileSync } from 'node:fs';
import { startCapture, pause } from './capture-media-common.js';

const capture = await startCapture('tweet', { width: 1440, height: 900 });
const { config: c, page, go, shot, output } = capture;
try {
  await capture.login();
  for (const [name, route, selector] of [
    ['library', '/videos?scope=all', '#videos-grid a'],
    ['creators', '/creators', '.creator-directory-entry'],
    ['clips', '/clips?scope=all', `a[href*="clip=${c.clip}"]`],
    ['stitch', `/stitch/${c.stitch}`, '[data-stitch-workspace]'],
    ['shows', `/show-notes/${c.show}`, '[data-show-workspace]'],
    ['network', '/network', '#network-graph svg circle'],
    ['settings', '/settings', 'form'],
  ]) {
    await go(route, selector);
    if (name === 'stitch') {
      await page.waitForFunction(() => !/loading/i.test(document.querySelector('[data-sync-state]')?.textContent || 'loading'));
      await page.waitForFunction(() => Number(document.querySelector('[data-duration-us]')?.dataset.durationUs || 0) > 0);
    }
    await shot(name, route, selector);
  }
  async function record(name, route, selector, action) {
    await go(route, selector);
    await capture.theme();
    const recorder = await page.screencast({ path: join(output, name + '.webm'), fps: 30 });
    try { await pause(1000); await action(); await pause(1200); } finally { await recorder.stop(); }
    // Chrome's streaming WebM has no duration header. Finalize it before
    // publishing so normal players and ffprobe can verify its full duration.
    const finalized = join(output, name + '-finalized.webm');
    const remux = spawnSync(process.env.FFMPEG_PATH || 'ffmpeg', ['-y', '-i', join(output, name + '.webm'), '-c', 'copy', finalized], { encoding: 'utf8' });
    if (remux.status !== 0) throw new Error(`WebM finalization failed: ${remux.stderr}`);
    copyFileSync(finalized, join(output, name + '.webm'));
    const conversion = spawnSync(process.env.FFMPEG_PATH || 'ffmpeg', ['-y', '-i', join(output, name + '.webm'), '-an', '-c:v', 'libx264', '-pix_fmt', 'yuv420p', '-movflags', '+faststart', join(output, name + '.mp4')], { encoding: 'utf8' });
    if (conversion.status !== 0) throw new Error(`MP4 conversion failed: ${conversion.stderr}`);
    capture.recordFile(name + '.webm', route, selector, name === 'theme-gallery' ? 'all-four' : 'mono', name === 'theme-gallery' ? 'dark-and-light' : 'dark');
    capture.recordFile(name + '.mp4', route, selector, name === 'theme-gallery' ? 'all-four' : 'mono', name === 'theme-gallery' ? 'dark-and-light' : 'dark');
  }
  await record('library-navigation', '/videos?scope=all', '#videos-grid a', async () => {
    await page.mouse.wheel({ deltaY: 400 }); await pause(1000);
    await page.mouse.wheel({ deltaY: -400 }); await pause(700);
    await page.click('#main-nav a[href="/clips"]');
    await page.waitForSelector(`a[href*="clip=${c.clip}"]`); await pause(1400);
  });
  await record('cut-playback', `/videos/${c.video}/cut?clip=${c.clip}`, '[data-cut-page]', async () => {
    await page.waitForFunction(() => window.cutEditor?.duration > 0);
    await capture.readyVideo();
    await page.evaluate(async () => {
      const video = document.querySelector('video');
      if (!video) throw new Error('Cut playback element missing');
      video.muted = true; await video.play();
    });
    await pause(4500);
    await page.evaluate(() => document.querySelector('video').pause());
  });
  await record('theme-gallery', '/creators', '.creator-directory-entry', async () => {
    for (const theme of ['mono', 'federal', 'amber', 'ultraviolet']) {
      for (const mode of ['dark', 'light']) { await capture.theme(theme, mode); await pause(900); }
    }
  });
  await record('network', '/network', '#network-graph svg circle', async () => {
    await pause(1500);
    await page.click('#network-graph svg circle');
    await page.waitForSelector('#network-inspector-panel', { visible: true });
    await page.waitForSelector('#network-context-results', { timeout: 25000 });
    await page.evaluate(() => document.querySelector('#network-context-results').scrollIntoView({ block: 'nearest' }));
    await page.waitForFunction(() => !/Loading context/i.test(document.querySelector('#network-context-results')?.innerText || 'Loading context'), { timeout: 25000 });
    await pause(2500);
  });
  await shot('network-inspector', '/network', '#network-inspector-panel');
  capture.finish(['library', 'creators', 'clips', 'stitch', 'shows', 'network', 'settings', 'network-inspector'].map(name => name + '.png').concat(['library-navigation', 'cut-playback', 'theme-gallery', 'network'].flatMap(name => [name + '.webm', name + '.mp4'])));
} finally { await capture.browser.close(); }
