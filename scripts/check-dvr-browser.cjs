// Run after pnpm run build with a local Rewind DVR .ts file and adjacent
// .m3u8. All browser requests stay in Playwright, including telemetry.
const assert = require('node:assert/strict');
const fs = require('node:fs');
const { chromium } = require('@playwright/test');

async function check(browser, file, manifest, duration, start, hold) {
  const page = await browser.newPage();
  const events = [], ranges = [], errors = [];
  let release, reached;
  const blocked = new Promise(resolve => { release = resolve; });
  const requested = new Promise(resolve => { reached = resolve; });
  const controls = fs.readFileSync('cmd/web/templates/components/video_player_controls.templ', 'utf8')
    .split('templ VideoPlayerControls(canFlag bool) {')[1].replace(/if canFlag \{[^}]*\}/g, '');
  const fd = fs.openSync(file, 'r');
  const size = fs.fstatSync(fd).size;
  try {
    page.on('pageerror', e => errors.push(e.message));
    await page.route('**/*', async route => {
      const req = route.request();
      const url = new URL(req.url());
      if (url.pathname === '/') return route.fulfill({contentType:'text/html', body:`
        <div data-video-player data-duration="${duration}" data-ingest-open="true">
        <div data-playable-state data-dvr="true" data-ingest-open="true"
          data-playable-through="${duration}" data-authoritative-duration="${duration}"></div>
        <video muted playsinline id="videoPlayer" preload="none">
        <source src="/api/videos/fixture/stream" type="application/vnd.apple.mpegurl"></video>
        ${controls}</div><script src="/static/dist/video-player.js"></script>`});
      if (['/static/dist/live-hls.js','/static/dist/video-player.js'].includes(url.pathname)) {
        return route.fulfill({contentType:'text/javascript', path:'.'+url.pathname});
      }
      if (url.pathname.endsWith('/playback-events')) {
        events.push(req.postDataJSON());
        return route.fulfill({status:204});
      }
      if (!url.pathname.endsWith('/stream')) return route.fulfill({status:404});
      if (!url.searchParams.has('dvr')) {
        if (hold === 'playlist') { reached(); await blocked; }
        return route.fulfill({contentType:'application/vnd.apple.mpegurl', body:manifest});
      }
      const bounds = /^bytes=(\d+)-(\d+)$/.exec(req.headers().range || '');
      if (!bounds) return route.fulfill({status:416});
      const first = Number(bounds[1]), last = Number(bounds[2]);
      ranges.push({first, id:req.headers()['x-rewind-playback']});
      if (hold === 'fragment' && ranges.length === 1) {
        reached();
        await blocked;
        return route.abort('aborted');
      }
      const body = Buffer.alloc(last-first+1);
      assert.equal(fs.readSync(fd, body, 0, body.length, first), body.length);
      return route.fulfill({status:206, contentType:'video/mp2t', body,
        headers:{'content-range':`bytes ${first}-${last}/${size}`, 'accept-ranges':'bytes'}});
    });
    // Chrome can advertise native HLS even when it exposes no seekable timeline.
    await page.addInitScript(() => {
      const original = HTMLMediaElement.prototype.canPlayType;
      HTMLMediaElement.prototype.canPlayType = function(type) {
        return type === 'application/vnd.apple.mpegurl' ? 'maybe' : original.call(this, type);
      };
    });
    await page.goto('http://rewind.test/?t='+start);
    await page.waitForFunction(() => document.querySelector('[data-video-player]')._rewindPlayer?._dvr?.hls);
    if (hold) {
      let timer;
      try {
        await Promise.race([requested, new Promise((_, reject) => {
          timer = setTimeout(() => reject(new Error('No request for ' + hold)), 10000);
        })]);
      } finally { clearTimeout(timer); }
      const target = Math.floor(duration * .85);
      const state = await page.evaluate(target => {
        const slider = document.querySelector('.seek-slider');
        const status = document.querySelector('[data-player-load]');
        for (const time of [100, target]) {
          slider.value = String(time);
          slider.dispatchEvent(new Event('change'));
        }
        return [slider.disabled, Number(slider.value), status.hidden, status.dataset.playerLoad];
      }, target);
      assert.deepEqual(state, [false, target, false, hold === 'playlist' ? 'timeline' : 'frame']);
      // The old fragment is still blocked. The seek must be able to finish without it.
      if (hold === 'playlist') release();
      await page.waitForFunction(t => {
        const v = document.querySelector('video');
        return v.readyState >= 2 && v.paused && !v.seeking && Math.abs(v.currentTime - t) < .5 &&
          document.querySelector('[data-player-load]').hidden;
      }, target, {timeout:10000});
      assert.ok(ranges[hold === 'playlist' ? 0 : 1].first > size * .5);
      assert.deepEqual(errors, []);
      console.log('Deep seek during pending', hold, 'landed at', target, 'while paused');
      return;
    }
    await page.evaluate(() => { const v = document.querySelector('video'); v.muted = true; void v.play(); });
    for (const target of [start, Math.floor(duration*0.85), 0]) {
      if (target !== start || events.some(e => e.event === 'ready')) {
        await page.evaluate(t => window.seekToTime(t),target);
      }
      await page.waitForFunction(t => {
        const v = document.querySelector('video');
        return !v.seeking && v.readyState >= 3 && v.currentTime >= t+0.15 && v.currentTime < t+2 &&
          v.seekable.length && v.seekable.start(0) < 1 && v.seekable.end(0) > t;
      },target,{timeout:10000});
    }
    assert.equal(events[0].engine,'mse');
    assert.ok(events.some(e => e.event === 'ready'));
    assert.ok(events.some(e => e.event === 'seeked'));
    assert.ok(ranges.length && ranges.every(r => r.id && r.id === events[0].id));
    if (!start) assert.equal(ranges[0].first,0);
    assert.ok(ranges.some(r => r.first === 0));
    assert.deepEqual(errors,[]);
    console.log('Start', start, 'ready (ms)', events.find(e => e.event === 'ready').elapsed_ms, 'seek to late recording and zero passed');
  } finally {
    release();
    await page.close();
    fs.closeSync(fd);
  }
}

(async () => {
  const file = process.argv[2];
  assert.ok(file, 'Pass the path to a live Rewind .ts preview');
  const manifest = fs.readFileSync(file+'.m3u8','utf8');
  const duration = Array.from(manifest.matchAll(/#EXTINF:([\d.]+)/g)).reduce((n,m)=>n+Number(m[1]),0);
  assert.ok(duration > 180, 'Use at least three minutes of DVR media');
  const browser = await chromium.launch({channel:'chrome',headless:true});
  try {
    for (const start of [0, Math.floor(duration/2)]) await check(browser,file,manifest,duration,start);
    for (const hold of ['playlist', 'fragment']) await check(browser,file,manifest,duration,0,hold);
  } finally { await browser.close(); }
})().catch(err => {console.error(err);process.exitCode=1;});
