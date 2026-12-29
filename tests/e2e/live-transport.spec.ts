import { createHash } from 'node:crypto';
import { createServer, type IncomingMessage, type Server, type ServerResponse } from 'node:http';
import { readFile } from 'node:fs/promises';
import { fileURLToPath } from 'node:url';
import path from 'node:path';
import { expect, test, type BrowserContext, type Page } from '@playwright/test';

const root = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '../..');
const HTTP_ACCEPT_GUID = '258EAFA5-E914-47DA-95CA-C5AB0DC85B11';
const TAB_COUNT = 18;
const WAIT_MS = 12_000;

type Stream = {
  socket: import('node:net').Socket;
  buffer: Buffer;
  started: boolean;
  kind: 'datastar' | 'eventsource';
  requestHeaders: Record<string, string>;
};

let server: Server;
let baseURL = '';
let streams = new Set<Stream>();
let datastar = '';
let main = '';
let liveVersion = 0;
let normalRequests = 0;
let upgrades = 0;
let initialSnapshots = 0;
let eventAdapterRequests: string[] = [];

function webSocketFrame(text: string): Buffer {
  const payload = Buffer.from(text);
  let header: Buffer;
  if (payload.length < 126) {
    header = Buffer.from([0x81, payload.length]);
  } else if (payload.length <= 0xffff) {
    header = Buffer.alloc(4);
    header[0] = 0x81;
    header[1] = 126;
    header.writeUInt16BE(payload.length, 2);
  } else {
    header = Buffer.alloc(10);
    header[0] = 0x81;
    header[1] = 127;
    header.writeBigUInt64BE(BigInt(payload.length), 2);
  }
  return Buffer.concat([header, payload]);
}

function patch(version: number, snapshot?: number): string {
  const signals = snapshot === undefined
    ? { liveVersion: version }
    : { liveVersion: version, liveSnapshot: snapshot };
  return `event: datastar-patch-signals\ndata: signals ${JSON.stringify(signals)}\n\n`;
}

function broadcast(version: number) {
  const frame = webSocketFrame(JSON.stringify({ type: 'data', data: patch(version) }));
  for (const stream of streams) {
    if (stream.kind === 'datastar' && !stream.socket.destroyed) stream.socket.write(frame);
  }
}

function sendInitial(stream: Stream) {
  stream.socket.write(webSocketFrame(JSON.stringify({
    type: 'headers',
    status: 200,
    headers: { 'Content-Type': 'text/event-stream' },
  })));
  if (stream.kind === 'datastar') {
    const snapshot = ++initialSnapshots;
    stream.socket.write(webSocketFrame(JSON.stringify({ type: 'data', data: patch(liveVersion, snapshot) })));
    return;
  }

  const request = stream.requestHeaders;
  const lastEventID = Object.entries(request).find(([name]) => name.toLowerCase() === 'last-event-id')?.[1] || '';
  eventAdapterRequests.push(lastEventID);
  const id = lastEventID === 'show-1' ? 'show-2' : 'show-1';
  const value = id === 'show-1' ? 'first' : 'second';
  stream.socket.write(webSocketFrame(JSON.stringify({
    type: 'data',
    data: `retry: 10\nid: ${id}\nevent: jobs-tick\ndata: ${value}\n\n`,
  })));
  if (id === 'show-1') {
    stream.socket.write(webSocketFrame(JSON.stringify({ type: 'end' })));
    setTimeout(() => stream.socket.end(), 25);
  }
}

function serve(request: IncomingMessage, response: ServerResponse) {
  const url = new URL(request.url || '/', baseURL || 'http://127.0.0.1');
  if (url.pathname === '/static/dist/datastar.js') {
    response.writeHead(200, { 'content-type': 'text/javascript; charset=utf-8' });
    response.end(datastar);
    return;
  }
  if (url.pathname === '/static/dist/main.js') {
    response.writeHead(200, { 'content-type': 'text/javascript; charset=utf-8' });
    response.end(main);
    return;
  }
  if (url.pathname === '/api/normal') {
    normalRequests++;
    response.writeHead(200, { 'content-type': 'text/plain; charset=utf-8' });
    response.end('normal HTTP request completed');
    return;
  }
  if (url.pathname === '/plain-page') {
    response.writeHead(200, { 'content-type': 'text/html; charset=utf-8' });
    response.end('<!doctype html><title>Plain page</title><main id="plain-page">ordinary navigation completed</main>');
    return;
  }
  if (url.pathname === '/api/jobs/stream') {
    // Keep an ordinary SSE response alive too. A client that skips the
    // WebSocket transport will eventually occupy Chromium's HTTP/1 pool.
    response.writeHead(200, {
      'content-type': 'text/event-stream',
      'cache-control': 'no-cache, no-transform',
      connection: 'keep-alive',
    });
    response.write(patch(liveVersion));
    response.on('close', () => {});
    return;
  }

  response.writeHead(200, { 'content-type': 'text/html; charset=utf-8' });
  response.end(`<!doctype html>
    <html><head><meta charset="utf-8">
      <script defer src="/static/dist/main.js"></script>
      <script type="module" src="/static/dist/datastar.js"></script>
    </head><body>
      <main id="live" data-signals="{liveVersion: -1, liveSnapshot: 0}" data-init="@get('/api/jobs/stream', {openWhenHidden: true})">
        <span id="live-version" data-text="$liveVersion">waiting</span>
        <span id="live-snapshot" data-text="$liveSnapshot">0</span>
      </main>
    </body></html>`);
}

function trackFrameData(stream: Stream, chunk: Buffer) {
  // Consume masked client frames so a real browser WebSocket stays healthy.
  // The fixture does not need client messages, but parsing frame boundaries
  // prevents pings or close frames from accumulating in the receive buffer.
  stream.buffer = Buffer.concat([stream.buffer, chunk]);
  while (stream.buffer.length >= 2) {
    const first = stream.buffer[0];
    const second = stream.buffer[1];
    let length = second & 0x7f;
    let offset = 2;
    if (length === 126) {
      if (stream.buffer.length < 4) return;
      length = stream.buffer.readUInt16BE(2);
      offset = 4;
    } else if (length === 127) {
      if (stream.buffer.length < 10) return;
      const largeLength = stream.buffer.readBigUInt64BE(2);
      if (largeLength > BigInt(Number.MAX_SAFE_INTEGER)) {
        stream.socket.destroy();
        return;
      }
      length = Number(largeLength);
      offset = 10;
    }
    const masked = Boolean(second & 0x80);
    let mask: Buffer | undefined;
    if (masked) offset += 4;
    if (stream.buffer.length < offset + length) return;
    const opcode = first & 0x0f;
    if (masked) mask = stream.buffer.subarray(offset - 4, offset);
    let payload = stream.buffer.subarray(offset, offset + length);
    if (mask) {
      payload = Buffer.from(payload);
      for (let index = 0; index < payload.length; index++) payload[index] ^= mask[index % 4];
    }
    if (opcode === 0x8) stream.socket.end();
    if (opcode === 0x9) {
      const pong = Buffer.concat([Buffer.from([0x8a, payload.length]), payload]);
      stream.socket.write(pong);
    }
    if (opcode === 0x1 && !stream.started) {
      stream.started = true;
      let message: { type?: string; headers?: Record<string, string> } | undefined;
      try { message = JSON.parse(payload.toString('utf8')); } catch { /* Ignore non-JSON frames. */ }
      if (message?.type === 'request') {
        stream.requestHeaders = message.headers || {};
        sendInitial(stream);
      }
    }
    stream.buffer = stream.buffer.subarray(offset + length);
  }
}

test.beforeAll(async () => {
  datastar = await readFile(path.join(root, 'static/dist/datastar.js'), 'utf8');
  main = await readFile(path.join(root, 'static/dist/main.js'), 'utf8');
  if (!main.includes('rewind.sse.v1')) {
    throw new Error('static/dist/main.js is stale; run make assets after the live transport client is integrated');
  }
  server = createServer(serve);
  server.on('upgrade', (request, socket) => {
    const key = request.headers['sec-websocket-key'];
    if (typeof key !== 'string') {
      socket.destroy();
      return;
    }
    const accept = createHash('sha1').update(key + HTTP_ACCEPT_GUID).digest('base64');
    socket.write([
      'HTTP/1.1 101 Switching Protocols',
      'Upgrade: websocket',
      'Connection: Upgrade',
      'Sec-WebSocket-Protocol: rewind.sse.v1',
      `Sec-WebSocket-Accept: ${accept}`,
      '',
      '',
    ].join('\r\n'));
    upgrades++;
    const wsURL = new URL(request.url || '/', 'http://127.0.0.1');
    const kind = wsURL.pathname === '/api/jobs/stream' ? 'datastar' : 'eventsource';
    const stream: Stream = { socket, buffer: Buffer.alloc(0), started: false, kind, requestHeaders: {} };
    streams.add(stream);
    socket.on('data', chunk => trackFrameData(stream, chunk));
    socket.on('close', () => streams.delete(stream));
    socket.on('error', () => streams.delete(stream));
  });
  await new Promise<void>((resolve, reject) => {
    server.once('error', reject);
    server.listen(0, '127.0.0.1', resolve);
  });
  const address = server.address();
  if (!address || typeof address === 'string') throw new Error('test server did not bind a TCP port');
  baseURL = `http://127.0.0.1:${address.port}`;
});

test.afterAll(async () => {
  for (const stream of streams) stream.socket.destroy();
  streams.clear();
  server.closeAllConnections();
  await new Promise<void>((resolve, reject) => server.close(error => error ? reject(error) : resolve()));
});

async function waitForUpgrades(count: number) {
  await expect.poll(() => upgrades, { timeout: WAIT_MS }).toBeGreaterThanOrEqual(count);
}

async function openStreamPage(context: BrowserContext): Promise<Page> {
  const page = await context.newPage();
  await page.goto(baseURL, { waitUntil: 'domcontentloaded' });
  await expect(page.locator('#live-version')).toHaveText(String(liveVersion), { timeout: WAIT_MS });
  return page;
}

test('many live tabs keep receiving updates while ordinary HTTP remains available', async ({ browser }) => {
  test.setTimeout(60_000);
  liveVersion = 1;
  normalRequests = 0;
  upgrades = 0;
  initialSnapshots = 0;
  eventAdapterRequests = [];
  const context = await browser.newContext();
  const pages: Page[] = [];
  try {
    const initialUpgradeCount = upgrades;
    const opened = await Promise.all(Array.from({ length: TAB_COUNT }, () => openStreamPage(context)));
    pages.push(...opened);
    await waitForUpgrades(initialUpgradeCount + TAB_COUNT);
    for (const page of pages) {
      await expect(page.locator('#live-version')).toHaveText('1', { timeout: WAIT_MS });
    }

    // This request uses the same origin and HTTP/1 connection pool as the
    // streams. It must not wait behind the long-lived live connections.
    const started = Date.now();
    const normalResponses = await Promise.all(pages.map(page => page.evaluate(async () => {
      const response = await fetch('/api/normal');
      return { status: response.status, text: await response.text() };
    })));
    expect(normalResponses).toHaveLength(TAB_COUNT);
    for (const response of normalResponses) {
      expect(response).toEqual({ status: 200, text: 'normal HTTP request completed' });
    }
    expect(Date.now() - started).toBeLessThan(2_000);
    expect(normalRequests).toBe(TAB_COUNT);

    liveVersion = 2;
    broadcast(liveVersion);
    await Promise.all(pages.map(page => expect(page.locator('#live-version')).toHaveText('2', { timeout: WAIT_MS })));

    const plainPage = await context.newPage();
    const navigationStarted = Date.now();
    await plainPage.goto(`${baseURL}/plain-page`, { waitUntil: 'domcontentloaded' });
    await expect(plainPage.locator('#plain-page')).toHaveText('ordinary navigation completed');
    expect(Date.now() - navigationStarted).toBeLessThan(2_000);
    expect(upgrades).toBe(initialUpgradeCount + TAB_COUNT);
    await plainPage.close();

    // Drop one established socket, then prove the client reconnects and gets
    // the current state followed by another live patch.
    const disconnected = streams.values().next().value as Stream | undefined;
    if (!disconnected) throw new Error('fixture has no open WebSocket clients');
    disconnected.socket.destroy();
    await expect.poll(() => streams.size, { timeout: WAIT_MS }).toBeGreaterThanOrEqual(TAB_COUNT - 1);
    await expect.poll(() => upgrades, { timeout: WAIT_MS }).toBeGreaterThanOrEqual(initialUpgradeCount + TAB_COUNT + 1);
    await expect.poll(() => [...streams].filter(stream => stream.started).length, { timeout: WAIT_MS }).toBeGreaterThanOrEqual(TAB_COUNT);
    await expect.poll(async () => {
      const snapshots = await Promise.all(pages.map(page => page.locator('#live-snapshot').textContent()));
      return snapshots.map(Number).includes(initialSnapshots);
    }, { timeout: WAIT_MS }).toBe(true);

    liveVersion = 3;
    broadcast(liveVersion);
    await Promise.all(pages.map(page => expect(page.locator('#live-version')).toHaveText('3', { timeout: WAIT_MS })));

    const closedPage = pages.pop();
    if (!closedPage) throw new Error('expected at least one open page');
    await closedPage.close();
    const reopened = await openStreamPage(context);
    pages.push(reopened);
    await expect(reopened.locator('#live-version')).toHaveText('3', { timeout: WAIT_MS });
    liveVersion = 4;
    broadcast(liveVersion);
    await expect(reopened.locator('#live-version')).toHaveText('4', { timeout: WAIT_MS });

    // The application's EventSource adapter must dispatch custom named events
    // and resume from the last event ID after the websocket ends unexpectedly.
    await pages[0].evaluate(() => {
      (window as any).__adapterTicks = [];
      const source = new EventSource('/api/show-notes/fixture/events');
      source.addEventListener('jobs-tick', (event: MessageEvent) => {
        (window as any).__adapterTicks.push({ id: event.lastEventId, data: event.data });
      });
    });
    await expect.poll(async () => pages[0].evaluate(() => (window as any).__adapterTicks.length), { timeout: WAIT_MS }).toBe(2);
    expect(eventAdapterRequests).toEqual(['', 'show-1']);
    const adapterTicks = await pages[0].evaluate(() => (window as any).__adapterTicks);
    expect(adapterTicks).toEqual([
      { id: 'show-1', data: 'first' },
      { id: 'show-2', data: 'second' },
    ]);
  } finally {
    await context.close();
  }
});
