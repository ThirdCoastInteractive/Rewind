import { test, expect, webkit, type Browser } from '@playwright/test';
import { existsSync } from 'node:fs';
import { createServer } from 'node:http';
import { readFile } from 'node:fs/promises';
import { fileURLToPath } from 'node:url';
import path from 'node:path';
import { build } from 'esbuild';

const root = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '../..');
const datastar = await readFile(path.join(root, 'static/dist/datastar.js'), 'utf8');
const workspaceCSS = await readFile(path.join(root, 'static/css/stitch-workspace.css'), 'utf8');
const playback = (await build({
  stdin: {
    resolveDir: path.join(root, 'static/js/lib'),
    contents: `export { StitchLivePlayback, attachStitchLiveControls } from './stitch-live-playback.js';
      export { initStitchLayers } from './stitch-layers.js';
      export { initStitchTimelineView } from './stitch-timeline-view.js';
      export { initStitchTracks } from './stitch-tracks.js';

      export { FilterPreviewEngine } from './filter-preview-engine.js';`,
  },
  bundle: true,
  format: 'esm',
  write: false,
})).outputFiles[0].text;
let server: ReturnType<typeof createServer>;
let baseURL = '';

test.beforeAll(async () => {
  server = createServer(async (request, response) => {
    if (request.url?.startsWith('/sample.mp4')) {
      const file = await readFile(path.join(root, 'scratch/stitch-demo/sample.mp4'));
      const range = /^bytes=(\d+)-(\d*)$/.exec(request.headers.range || '');
      const start = range ? Number(range[1]) : 0;
      const end = range?.[2] ? Math.min(file.length-1,Number(range[2])) : file.length-1;
      response.writeHead(range ? 206 : 200, { 'content-type':'video/mp4', 'accept-ranges':'bytes',
        'content-length':end-start+1, ...(range && {'content-range':'bytes '+start+'-'+end+'/'+file.length}) });
      response.end(file.subarray(start,end+1));
      return;
    }
    if (request.url === '/real-media') {
      const part = (start:number, end:number, sourceIn:number) => `<div data-live-segment data-start-us="${start*1e6}" data-end-us="${end*1e6}" data-source-in-us="${sourceIn*1e6}" data-source-url="/sample.mp4?part=${start}">
        <div data-live-state data-start-us="${start*1e6}" data-end-us="${end*1e6}"><div data-live-pane-state></div></div></div>`;
      const layer = (name:string) => `<div data-live-layer="${name}" ${name==='secondary'?'hidden':''}><div data-live-pane data-pane-slot="0"><video data-live-video playsinline></video></div></div>`;
      response.writeHead(200,{'content-type':'text/html'});
      response.end(`<meta name="viewport" content="width=device-width,initial-scale=1">
        <button id="start">Play</button><button id="forward">Forward</button><button id="back">Back</button>
        <div id="stage"><div data-live-preview data-duration-us="10000000" data-censor-mode="silence">
          ${part(0,5,1)}${part(5,10,8)}${layer('primary')}${layer('secondary')}
          <div data-live-bleep data-start-us="2000000" data-end-us="3000000"></div></div></div>
        <script type="module">import { StitchLivePlayback } from '/playback.js';
        const p = window.player = new StitchLivePlayback(document.querySelector('#stage'));
        window.mediaLog=[];
        for (const type of ['loadedmetadata','loadeddata','seeked','error','emptied','seeking','canplay']) {
          document.addEventListener(type,e=>{const v=e.target;if(v.matches?.('video')) {
            window.mediaLog.push([type,v.readyState,v.currentTime]); if(window.mediaLog.length>15)window.mediaLog.shift();
          }}, true);
        }
        document.querySelector('#start').onclick = () => {
          p.play();
          const video = p.clockVideo();
          const Context = window.AudioContext || window.webkitAudioContext;
          if (!Context || !Context.prototype.createMediaElementSource) return;
          const ctx = new Context(); ctx.resume();
          const analyser = ctx.createAnalyser(); analyser.fftSize=1024;
          ctx.createMediaElementSource(video).connect(analyser); analyser.connect(ctx.destination);
          window.rms = () => { const samples = new Float32Array(1024); analyser.getFloatTimeDomainData(samples);
            return Math.sqrt(samples.reduce((n,v)=>n+v*v,0)/samples.length); };
        };
        document.querySelector('#forward').onclick = () => { p.seekTo(2.4); p.seekTo(7); };
        document.querySelector('#back').onclick = () => { p.pause(); p.seekTo(8); p.seekTo(1); };
        </script>`);
      return;
    }
    if (request.url === '/datastar.js') {
      response.writeHead(200, { 'content-type': 'text/javascript' });
      response.end(datastar);
      return;
    }
    if (request.url === '/playback.js') {
      response.writeHead(200, { 'content-type': 'text/javascript' });
      response.end(playback);
      return;
    }
    if (request.url === '/workspace.css') {
      response.writeHead(200, { 'content-type': 'text/css' });
      response.end(workspaceCSS);
      return;
    }
    if (request.url === '/patch') {
      let body = '';
      for await (const chunk of request) body += chunk.toString();
      const crop = new URLSearchParams(body).get('crop') || '20';
      const patch = `<div id="stitch-live-preview" data-live-preview data-timeline-revision="2" data-duration-us="2000000" data-preview-unavailable="false" data-censor-mode="silence"><div data-live-segment data-start-us="0" data-end-us="2000000" data-source-in-us="0" data-source-url="/api/videos/source/stream"><div data-live-state data-start-us="0" data-end-us="2000000"><div data-live-pane-state data-pane-style="left:0%;top:0%;width:100%;height:100%" data-video-style="left:-${crop}%;top:0%;width:140%;height:100%"></div></div></div><div id="stitch-live-panes" data-live-panes data-ignore-morph><div data-live-pane data-pane-slot="0"><video id="stitch-live-video-0" data-live-video></video></div><div data-live-pane data-pane-slot="1"><video id="stitch-live-video-1" data-live-video></video></div><div data-live-pane data-pane-slot="2"><video id="stitch-live-video-2" data-live-video></video></div></div><div data-live-captions></div><div data-live-bleeps></div></div>`;
      response.writeHead(200, { 'content-type': 'text/event-stream', 'cache-control': 'no-cache' });
      const grayscale = patch.replace('data-live-segment ', 'data-live-segment data-preview-filter="grayscale(1)" ');
      response.end(`event: datastar-patch-elements\ndata: selector #stitch-live-preview\ndata: elements ${grayscale}\n\n`);
      return;
    }
    const html = '<!doctype html><html><body><form id="crop-form" data-on:input__debounce.300ms="@post(\'/patch\',{contentType:\'form\',selector:\'#crop-form\'})"><input id="crop" name="crop" value="0"></form><div id="workspace"><div id="stitch-live-preview" data-live-preview data-timeline-revision="1" data-duration-us="2000000" data-preview-unavailable="false" data-censor-mode="silence"><div data-live-segment data-start-us="0" data-end-us="2000000" data-source-in-us="0" data-source-url="/api/videos/source/stream"><div data-live-state data-start-us="0" data-end-us="2000000"><div data-live-pane-state data-pane-style="left:0%;top:0%;width:100%;height:100%" data-video-style="left:0%;top:0%;width:100%;height:100%"></div></div></div><div id="stitch-live-panes" data-live-panes data-ignore-morph><div data-live-pane data-pane-slot="0"><video id="stitch-live-video-0" data-live-video></video></div><div data-live-pane data-pane-slot="1"><video id="stitch-live-video-1" data-live-video></video></div><div data-live-pane data-pane-slot="2"><video id="stitch-live-video-2" data-live-video></video></div></div><div data-live-captions></div><div data-live-bleeps></div></div></div><script>Object.defineProperty(HTMLMediaElement.prototype,"readyState",{configurable:true,get(){return 1}});Object.defineProperty(HTMLMediaElement.prototype,"currentTime",{configurable:true,get(){return this.__time||0},set(v){this.__time=v;queueMicrotask(()=>this.dispatchEvent(new Event("seeked")))}});Object.defineProperty(HTMLMediaElement.prototype,"paused",{configurable:true,get(){return this.__paused!==false}});HTMLMediaElement.prototype.load=function(){};HTMLMediaElement.prototype.pause=function(){this.__paused=true};HTMLMediaElement.prototype.play=function(){this.__paused=false;return Promise.resolve()};</script><script type="module">import "/datastar.js";import {StitchLivePlayback} from "/playback.js";window.livePlayer=new StitchLivePlayback(document.querySelector("#workspace"));</script></body></html>';
    response.writeHead(200, { 'content-type': 'text/html' });
    response.end(html);
  });
  await new Promise<void>((resolve) => server.listen(0, '127.0.0.1', resolve));
  const address = server.address();
  if (!address || typeof address === 'string') throw new Error('test server did not bind a TCP port');
  baseURL = `http://127.0.0.1:${address.port}`;
});

test.afterAll(async () => { await new Promise<void>((resolve, reject) => server.close((error) => error ? reject(error) : resolve())); });

test('a selected title and its handles disappear exactly at the end of the overlay and return when seeking back', async ({ page }) => {
  await page.goto(baseURL);
  await page.waitForFunction(() => Boolean((window as any).livePlayer));
  await page.addStyleTag({ url: baseURL + '/workspace.css' });
  await page.evaluate(async (url) => {
    const { initStitchLayers } = await import(url);
    const workspace = document.querySelector('#workspace')!;
    workspace.insertAdjacentHTML('beforeend', `
      <div id="stitch-overlay-editor"><button data-layer-id="intro" data-start-us="0" data-end-us="500000"
        data-layer-kind="text" data-layer-text="COMING UP" aria-pressed="true"></button></div>
      <svg data-overlay-svg viewBox="0 0 1920 1080"></svg>`);
    workspace.querySelector('[data-live-preview]')!.insertAdjacentHTML('beforeend', `
      <div data-live-overlays><div class="stitch-live-overlay" data-live-overlay data-overlay-id="intro"
        data-start-us="0" data-end-us="500000" hidden><div class="stitch-live-overlay-text">COMING UP</div></div></div>`);
    (window as any).livePlayer.load();
    initStitchLayers(workspace);
  }, baseURL + '/playback.js');
  const overlay = page.locator('[data-live-overlay]');
  const handles = page.locator('[data-canvas-layer="intro"]');
  await expect(overlay).toHaveCSS('display', 'block');
  await expect(handles).toHaveCount(1);
  await page.evaluate(() => (window as any).livePlayer.seekTo(0.5));
  await expect(overlay).toHaveCSS('display', 'none');
  await expect(handles).toHaveCount(0);
  await page.evaluate(() => (window as any).livePlayer.seekTo(0.25));
  await expect(overlay).toHaveCSS('display', 'block');
  await expect(handles).toHaveCount(1);
  await page.evaluate(() => (window as any).livePlayer.destroy());
});

test('clicking a review bleep mark seeks once to the matching project time', async ({ page }) => {
  await page.goto(baseURL);
  await page.waitForFunction(() => Boolean((window as any).livePlayer));
  await page.addStyleTag({ url: baseURL + '/workspace.css' });
  await page.evaluate(async (url) => {
    const { attachStitchLiveControls } = await import(url);
    const workspace = document.querySelector('#workspace')!;
    workspace.insertAdjacentHTML('beforeend', `
      <div class="stitch-review-timeline" style="width:1000px">
        <div class="stitch-review-timeline-track"><span class="stitch-live-bleep" style="left:65%;width:1px"></span>
        <span class="stitch-review-playhead" data-transport-playhead></span></div>
        <div class="stitch-review-timeline" role="slider" data-transport-scrub aria-label="Seek video"></div>
      </div>`);
    const player = (window as any).livePlayer;
    (window as any).reviewSeeks = [];
    player.on('timeupdate', (time: number) => (window as any).reviewSeeks.push(time));
    attachStitchLiveControls(workspace, player);
  }, baseURL + '/playback.js');
  const marker = (await page.locator('.stitch-live-bleep').boundingBox())!;
  await page.mouse.click(marker.x, marker.y + marker.height / 2);
  await expect(page.locator('[data-transport-playhead]')).toHaveCSS('left', '650px');
  expect(await page.evaluate(() => (window as any).reviewSeeks)).toEqual([1.3]);
  await page.evaluate(() => (window as any).livePlayer.destroy());
});

test('toolbar zoom keeps the timeline time under the last cursor position', async ({ page }) => {
  await page.goto(baseURL);
  await page.evaluate(async (url) => {
    const { initStitchTimelineView } = await import(url);
    const workspace = document.querySelector('#workspace')!;
    workspace.insertAdjacentHTML('beforeend', `
      <div data-timeline data-duration-us="1000000000" style="width:500px;height:50px;overflow:auto;--timeline-gutter:0px;--timeline-content:1000px">
        <div class="timeline-ruler-content" style="width:var(--timeline-content);height:30px"></div>
      </div>
      <input data-zoom type="range" min="0.001" max="2000" step="0.001" value="1">
      <button data-action="zoom-in">Zoom in</button>`);
    initStitchTimelineView(workspace);
    const timeline = workspace.querySelector<HTMLElement>('[data-timeline]')!;
    timeline.scrollLeft = 200;
    workspace.querySelector('[data-action="zoom-in"]')!.addEventListener('click', () => {
      workspace.querySelector<HTMLInputElement>('[data-zoom]')!.value = '1.2';
      timeline.style.setProperty('--timeline-content', '1200px');
    });
  }, baseURL + '/playback.js');
  const timeline = page.locator('[data-timeline]');
  await timeline.hover({ position: { x: 300, y: 20 } });
  await page.getByRole('button', { name: 'Zoom in' }).click();
  expect(await timeline.evaluate((node) => node.scrollLeft)).toBe(300);
});

test('Cut previews hue desaturation', async ({ page }) => {
  await page.goto(baseURL);
  const result = await page.evaluate(async (url) => {
    const { FilterPreviewEngine } = await import(url);
    const cut = FilterPreviewEngine.prototype.compile([{ type: 'hue', params: { s: '0' } }]);
    return cut.filter;
  }, baseURL + '/playback.js');
  expect(result).toBe('saturate(0)');
});

test('debounced scalar form patch updates preview geometry under one second and preserves media', async ({ page }) => {
  await page.goto(baseURL);
  await page.waitForFunction(() => Boolean((window as any).livePlayer));
  const before = await page.evaluate(() => {
    const video = document.querySelector('#stitch-live-video-0') as HTMLVideoElement;
    (video as any).__identity = { stable: true };
    (window as any).beforeVideo = video;
    video.src = '/api/videos/source/stream';
    video.currentTime = 0.5;
    (window as any).livePlayer.time = 0.5;
    return { src: video.getAttribute('src'), time: video.currentTime, identity: (video as any).__identity };
  });
  const started = Date.now();
  await page.locator('#crop').fill('20');
  await page.waitForFunction(() => document.querySelector('#stitch-live-preview')?.getAttribute('data-timeline-revision') === '2');
  await page.waitForFunction(() => (document.querySelector('#stitch-live-video-0') as HTMLVideoElement | null)?.style.left === '-20%');
  const after = await page.evaluate(() => {
    const video = document.querySelector('#stitch-live-video-0') as HTMLVideoElement;
    return {
      same: video === (window as any).beforeVideo,
      src: video.getAttribute('src'), time: video.currentTime, identity: (video as any).__identity,
      count: document.querySelectorAll('[data-live-video]').length,
      playhead: (window as any).livePlayer.currentTime,
      crop: (document.querySelector('#stitch-live-video-0') as HTMLVideoElement)?.style.left,
      filter: getComputedStyle(video).filter,
    };
  });
  expect(Date.now() - started).toBeLessThan(1000);
  expect(after.count).toBe(3);
  expect(after.same).toBe(true);
  expect(after.src).toBe(before.src);
  expect(after.time).toBe(before.time);
  expect(after.identity).toEqual(before.identity);
  expect(after.playhead).toBe(0.5);
  expect(after.crop).toBe('-20%');
  expect(after.filter).toBe('grayscale(1)');
  await page.evaluate(() => (window as any).livePlayer.destroy());
});


async function checkTouchPlayback(browser: Browser, sampleAudio: boolean) {
  const context = await browser.newContext({ isMobile:true, hasTouch:true, viewport:{width:390,height:844} });
  try {
    const page = await context.newPage();
    await page.goto(baseURL + '/real-media');
    await page.waitForFunction(() => Boolean((window as any).player?.clockVideo()));
    await page.locator('#start').tap();
    await page.waitForFunction((sample) => {
      const w = window as any;
      return w.player.time > .1 && (!sample || w.rms?.() > .001);
    }, sampleAudio);
    await page.waitForFunction(() => {
      const p = (window as any).player;
      return p.time > 2 && p.time < 3 && p.clockVideo().muted;
    });
    await page.waitForFunction((sample) => {
      const p = (window as any).player;
      return p.time > 3 && !p.clockVideo().muted && (!sample || (window as any).rms?.() > .001);
    }, sampleAudio);
    if (browser.browserType().name() === 'chromium') {
      expect(await page.evaluate(() => typeof (window as any).rms)).toBe('function');
    }
    await page.locator('#forward').tap();
    await page.waitForFunction(() => {
      const p = (window as any).player, v = p.clockVideo();
      return p.time > 7.05 && v.currentSrc.endsWith('part=5') && Math.abs(v.currentTime - (p.time + 3)) < .1;
    });
    await page.locator('#back').tap();
    await page.waitForFunction(() => {
      const p = (window as any).player, v = p.clockVideo();
      return p.paused && v.paused && !v.seeking && v.currentSrc.endsWith('part=0') && Math.abs(v.currentTime - 2) < .03;
    },null,{timeout:5000}).catch(async (err) => {
      const state=await page.evaluate(()=>{const p=(window as any).player,v=p.clockVideo();return {playing:p.playing,paused:p.paused,time:p.time,source:v.currentTime,url:v.currentSrc,ready:v.readyState,seeking:v.seeking,events:(window as any).mediaLog};});
      throw new Error('Paused seek missed its target '+JSON.stringify(state), {cause:err});
    });
  } finally { await context.close(); }
}

test('touch playback decodes audible AAC and the last seek lands across source changes', async ({browser}) => {
  await checkTouchPlayback(browser, true);
});

test('a music edit plays through a cut without loading distant reaction inserts', async ({page}) => {
  await page.goto(baseURL + '/real-media');
  await page.evaluate(async () => {
    const w = window as any;
    const stage = document.querySelector<HTMLElement>('#stage')!;
    const live = stage.querySelector<HTMLElement>('[data-live-preview]')!;
    const canvas = document.createElement('div');
    canvas.className = 'stitch-live-canvas';
    live.append(canvas);
    for (const part of live.querySelectorAll<HTMLElement>('[data-live-segment]')) part.dataset.gainDb = '-30';
    w.player.load();
    const track = document.createElement('div');
    track.dataset.mixTrack = '';
    for (let i = 0; i < 9; i++) {
      const clip = document.createElement('div');
      Object.assign(clip.dataset, { trackClip: '', clipId: String(i), sourceUrl: '/sample.mp4?lane=' + i,
        startUs: i ? 7_000_000 + i * 100_000 : 0, endUs: i ? 7_100_000 + i * 100_000 : 10_000_000,
        sourceInUs: 0, durationUs: i ? 100_000 : 10_000_000, shown: String(i > 0), audible: String(i === 0) });
      track.append(clip);
    }
    stage.append(track);
    const moduleURL = '/playback.js';
    const { initStitchTracks } = await import(moduleURL);
    initStitchTracks(stage, w.player, () => {});
    w.player.seekTo(4);
  });
  const requests = new Set<string>();
  page.on('request', req => { if (req.url().includes('?lane=')) requests.add(req.url()); });
  await page.locator('#start').click();
  await page.waitForFunction(() => (window as any).player.time > 5.2);
  const volume = await page.evaluate(() => (window as any).player.clockVideo().volume);
  expect(volume).toBeCloseTo(10 ** (-30 / 20), 4);
  expect([...requests].filter(url => !url.endsWith('lane=0'))).toHaveLength(0);
  await page.waitForFunction(() => document.querySelectorAll('.stitch-live-track-video[src]').length > 0);
  await page.evaluate(() => { const p = (window as any).player; p.pause(); p.seekTo(1); });
  await expect(page.locator('.stitch-live-track-video[src]')).toHaveCount(0);
});

test('mobile WebKit unmutes at the word boundary and seeks across sources', async () => {
  test.skip(!existsSync(webkit.executablePath()), 'Playwright WebKit is not installed');
  const browser = await webkit.launch();
  try { await checkTouchPlayback(browser, false); } finally { await browser.close(); }
});
