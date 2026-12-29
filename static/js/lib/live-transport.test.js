import assert from 'node:assert/strict';
import test from 'node:test';
import { installLiveTransport } from './live-transport.js';

class MockSocket extends EventTarget {
  static instances = [];
  constructor(url, protocol) {
    super();
    this.url = url;
    this.protocol = protocol;
    this.sent = [];
    this.closed = false;
    MockSocket.instances.push(this);
  }
  send(value) { this.sent.push(value); }
  close(code = 1000, reason = '') {
    if (code !== 1000 && (code < 3000 || code > 4999)) throw new DOMException('Invalid close code', 'InvalidAccessError');
    this.closed = true;
    this.closeInfo = { code, reason };
  }
  open() { this.dispatchEvent(new Event('open')); }
  message(value) { this.dispatchEvent(new MessageEvent('message', { data: JSON.stringify(value) })); }
  raw(value) { this.dispatchEvent(new MessageEvent('message', { data: value })); }
  drop() { this.dispatchEvent(new Event('close')); }
}
class NativeEventSource {
  static instances = [];
  constructor(url, options) { this.url = url; this.options = options; NativeEventSource.instances.push(this); }
  close() { this.closed = true; }
}
function harness(protocol = 'http:') {
  MockSocket.instances = [];
  NativeEventSource.instances = [];
  let nativeFetchCalls = 0;
  const location = { protocol, href: `${protocol}//localhost:9115/page`, origin: `${protocol}//localhost:9115` };
  const windowRef = {
    location, WebSocket: MockSocket, EventSource: NativeEventSource, MessageEvent,
    fetch(...args) { nativeFetchCalls++; return Promise.resolve(new Response('native')); },
    setTimeout, clearTimeout,
  };
  const uninstall = installLiveTransport(windowRef);
  return { windowRef, uninstall, get nativeFetchCalls() { return nativeFetchCalls; } };
}
function eventSourceMessage(socket, data) { socket.message({ type: 'data', data }); }

 test('routes more than twelve allowlisted SSE fetches through WebSockets', async () => {
  const h = harness();
  const paths = [
    '/api/settings/live', '/api/agent/runs/a/events', '/api/stitch/projects/a/events', '/api/videos/a/live',
    '/api/videos/a/transcript/progress', '/api/clip-exports/a/stream', '/api/jobs/stream', '/api/jobs/a/logs/stream',
    '/api/show-notes/a/events', '/api/show-notes/a/content/b', '/api/show-notes/a/producer/stream',
    '/api/show-notes/a/scene/stream', '/api/extension/status/stream', '/exports/stream', '/api/jobs/index?live=1', '/api/models/operations?render=1', '/api/jobs/a/status',
  ];
  const pending = paths.map((path) => h.windowRef.fetch(path.includes('?') ? path : path + '?filter=recent', { headers: { Accept: 'text/event-stream', 'Datastar-Request': 'true', Cookie: 'private' } }));
  assert.equal(MockSocket.instances.length, 17);
  assert.equal(h.nativeFetchCalls, 0);
  MockSocket.instances.forEach((socket) => {
    assert.equal(socket.protocol, 'rewind.sse.v1');
    socket.open();
    const request = JSON.parse(socket.sent[0]);
    assert.equal(request.type, 'request');
    assert.deepEqual(request.headers, { accept: 'text/event-stream', 'datastar-request': 'true' });
    assert.match(socket.url, /\?(filter=recent|live=1|render=1)$/);
    socket.message({ type: 'headers', status: 200, headers: { 'Content-Type': 'text/event-stream' } });
  });
  const responses = await Promise.all(pending);
  assert.equal(responses.length, 17);
  h.uninstall();
});

test('leaves ordinary, non-GET, non-SSE, off-origin, and HTTPS fetches native', async () => {
  const h = harness();
  for (const [url, init] of [
    ['/api/videos/a/live', {}], ['/api/videos/a/live', { method: 'POST', headers: { Accept: 'text/event-stream' } }],
    ['/api/videos/a/live', { headers: { Accept: 'application/json' } }],
    ['https://elsewhere.test/api/videos/a/live', { headers: { Accept: 'text/event-stream' } }],
    ['/api/videos/a/live/extra', { headers: { Accept: 'text/event-stream' } }],
  ]) await h.windowRef.fetch(url, init);
  assert.equal(h.nativeFetchCalls, 5);
  assert.equal(MockSocket.instances.length, 0);
  h.uninstall();
  const https = harness('https:');
  await https.windowRef.fetch('/api/videos/a/live', { headers: { Accept: 'text/event-stream' } });
  assert.equal(https.nativeFetchCalls, 1);
  assert.equal(MockSocket.instances.length, 0);
});

test('propagates status, pre-header errors, aborts, and stream cancellation', async () => {
  const h = harness();
  const failed = h.windowRef.fetch('/api/jobs/stream', { headers: { Accept: 'text/event-stream' } });
  const errorSocket = MockSocket.instances.at(-1);
  errorSocket.open();
  errorSocket.message({ type: 'error', message: 'denied' });
  await assert.rejects(failed, /denied/);
  assert.equal(errorSocket.closeInfo.code, 4001);

  const nonOK = h.windowRef.fetch('/api/jobs/stream', { headers: { Accept: 'text/event-stream' } });
  const statusSocket = MockSocket.instances.at(-1);
  statusSocket.open();
  statusSocket.message({ type: 'headers', status: 429, headers: { 'Content-Type': 'text/plain' } });
  assert.equal((await nonOK).status, 429);

  const noContent = h.windowRef.fetch('/api/clip-exports/a/stream', { headers: { Accept: 'text/event-stream' } });
  const noContentSocket = MockSocket.instances.at(-1);
  noContentSocket.open();
  noContentSocket.message({ type: 'headers', status: 204, headers: {} });
  const noContentResponse = await noContent;
  assert.equal(noContentResponse.status, 204);
  assert.equal(noContentResponse.body, null);

  const controller = new AbortController();
  const aborted = h.windowRef.fetch('/api/jobs/stream', { headers: { Accept: 'text/event-stream' }, signal: controller.signal });
  const abortSocket = MockSocket.instances.at(-1);
  abortSocket.open();
  controller.abort();
  await assert.rejects(aborted, { name: 'AbortError' });
  assert.equal(abortSocket.closed, true);

  const responsePromise = h.windowRef.fetch('/api/jobs/stream', { headers: { Accept: 'text/event-stream' } });
  const socket = MockSocket.instances.at(-1);
  socket.open();
  socket.message({ type: 'headers', status: 200, headers: {} });
  const response = await responsePromise;
  await response.body.cancel();
  assert.equal(socket.closed, true);
  h.uninstall();
});

test('errors the body when the WebSocket ends before the SSE stream does', async () => {
  const h = harness();
  const pending = h.windowRef.fetch('/api/jobs/stream', { headers: { Accept: 'text/event-stream' } });
  const socket = MockSocket.instances.at(-1);
  socket.open();
  socket.message({ type: 'headers', status: 200, headers: {} });
  const response = await pending;
  const read = response.body.getReader().read();
  socket.drop();
  await assert.rejects(read, /closed unexpectedly/);
  h.uninstall();
});

test('accepts a large single SSE patch and closes with an application code when the queue exceeds its cap', async () => {
  const h = harness();
  const pending = h.windowRef.fetch('/api/jobs/stream', { headers: { Accept: 'text/event-stream' } });
  const socket = MockSocket.instances.at(-1);
  socket.open();
  socket.message({ type: 'headers', status: 200, headers: { 'Content-Type': 'text/event-stream' } });
  const response = await pending;
  const reader = response.body.getReader();
  socket.message({ type: 'data', data: 'x'.repeat(1024 * 1024) });
  assert.equal((await reader.read()).value.byteLength, 1024 * 1024);
  socket.message({ type: 'data', data: 'x'.repeat(9 * 1024 * 1024) });
  await assert.rejects(reader.read(), /too slow/);
  assert.equal(socket.closeInfo.code, 4009);
  h.uninstall();
});

test('terminal EventSource responses dispatch one error and close without retrying', () => {
  const h = harness();
  const source = new h.windowRef.EventSource('/api/show-notes/a/events');
  let errors = 0;
  source.onerror = () => errors++;
  const socket = MockSocket.instances.at(-1);
  socket.open();
  socket.message({ type: 'headers', status: 403, headers: { 'Content-Type': 'text/plain' } });
  assert.equal(errors, 1);
  assert.equal(source.readyState, h.windowRef.EventSource.CLOSED);
  assert.equal(socket.closed, true);
  h.uninstall();
});

test('EventSource parses SSE frames, dispatches custom events, and reconnects with last event ID', async () => {
  const h = harness();
  const source = new h.windowRef.EventSource('/api/videos/v1/live?mode=full');
  assert.equal(source.CONNECTING, 0);
  assert.equal(h.windowRef.EventSource.OPEN, 1);
  assert.equal(h.windowRef.EventSource.CLOSED, 2);
  const socket = MockSocket.instances.at(-1);
  const events = [];
  source.onopen = () => events.push('open');
  source.addEventListener('message', (event) => events.push([event.type, event.data, event.lastEventId]));
  source.addEventListener('progress', (event) => events.push([event.type, event.data, event.lastEventId]));
  socket.open();
  socket.message({ type: 'headers', status: 200, headers: { 'Content-Type': 'text/event-stream' } });
  eventSourceMessage(socket, ': comment\r\nretry: 1\r\nid: 42\r\nevent: progress\r\ndata: first\r\ndata: second\r\n\r\ndata: plain\n\n');
  assert.deepEqual(events, ['open', ['progress', 'first\nsecond', '42'], ['message', 'plain', '42']]);
  socket.message({ type: 'end' });
  await new Promise((resolve) => setTimeout(resolve, 15));
  const reconnect = MockSocket.instances.at(-1);
  assert.notEqual(reconnect, socket);
  reconnect.open();
  assert.deepEqual(JSON.parse(reconnect.sent[0]).headers, { accept: 'text/event-stream', 'last-event-id': '42' });
  source.close();
  assert.equal(source.readyState, h.windowRef.EventSource.CLOSED);
  h.uninstall();
});

test('uses native EventSource for routes outside the allowlist', () => {
  const h = harness();
  const source = new h.windowRef.EventSource('/api/other/stream');
  assert.equal(source instanceof NativeEventSource, true);
  assert.equal(NativeEventSource.instances.length, 1);
  assert.equal(MockSocket.instances.length, 0);
  h.uninstall();
});
