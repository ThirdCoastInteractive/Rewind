const SOCKET_PROTOCOL = 'rewind.sse.v1';
const MAX_QUEUED_BYTES = 8 * 1024 * 1024;
const LIVE_PATHS = [
  /^\/api\/settings\/live$/, /^\/api\/agent\/runs\/[^/]+\/events$/,
  /^\/api\/stitch\/projects\/[^/]+\/events$/, /^\/api\/videos\/[^/]+\/live$/,
  /^\/api\/videos\/[^/]+\/transcript\/progress$/, /^\/api\/clip-exports\/[^/]+\/stream$/,
  /^\/api\/jobs\/stream$/, /^\/api\/jobs\/index$/, /^\/api\/models\/operations$/, /^\/api\/jobs\/[^/]+\/status$/, /^\/api\/jobs\/[^/]+\/logs\/stream$/,
  /^\/api\/show-notes\/[^/]+\/events$/, /^\/api\/show-notes\/[^/]+\/content\/[^/]+$/,
  /^\/api\/show-notes\/[^/]+\/producer\/stream$/, /^\/api\/show-notes\/[^/]+\/scene\/stream$/,
  /^\/api\/extension\/status\/stream$/, /^\/exports\/stream$/, /^\/agents\/stream$/,
];
const FORWARDED_HEADERS = ['accept', 'datastar-request', 'content-type', 'last-event-id'];

function liveURL(value, location) {
  if (location?.protocol !== 'http:') return null;
  try {
    const url = new URL(value, location.href);
    return url.origin === location.origin && LIVE_PATHS.some((path) => path.test(url.pathname)) ? url : null;
  } catch { return null; }
}

function fetchRequest(input, init, location) {
  let rawURL;
  try { rawURL = input instanceof Request ? input.url : input; } catch { rawURL = input; }
  const url = liveURL(rawURL, location);
  const method = (init?.method || (input instanceof Request ? input.method : 'GET')).toUpperCase();
  if (!url || method !== 'GET') return null;
  const headers = new Headers(input instanceof Request ? input.headers : undefined);
  new Headers(init?.headers).forEach((value, name) => headers.set(name, value));
  if (!headers.get('accept')?.toLowerCase().includes('text/event-stream')) return null;
  return { url, headers };
}

function socketURL(url) {
  const target = new URL(url.href);
  target.protocol = 'ws:';
  return target.href;
}

function abortError() { return new DOMException('The operation was aborted.', 'AbortError'); }

function openSocket(WebSocketImpl, url, headers, handlers) {
  const socket = new WebSocketImpl(socketURL(url), SOCKET_PROTOCOL);
  let gotHeaders = false;
  let ended = false;
  const cleanup = () => handlers.signal?.removeEventListener('abort', onAbort);
  const fail = (error) => {
    if (ended) return;
    ended = true;
    cleanup();
    try { socket.close(4001, 'live stream failed'); } catch {}
    try { handlers.error(error); } catch {}
  };
  const onAbort = () => {
    try { socket.close(1000, 'aborted'); } catch {}
    fail(abortError());
  };
  if (handlers.signal?.aborted) {
    onAbort();
    return { socket, stop: () => {} };
  }
  handlers.signal?.addEventListener('abort', onAbort, { once: true });
  socket.addEventListener('open', () => {
    if (ended) return;
    const forwarded = {};
    for (const name of FORWARDED_HEADERS) {
      const value = headers.get(name);
      if (value != null) forwarded[name] = value;
    }
    if (!forwarded.accept) forwarded.accept = 'text/event-stream';
    try { socket.send(JSON.stringify({ type: 'request', headers: forwarded })); }
    catch (error) { fail(error); }
  });
  socket.addEventListener('message', (event) => {
    if (ended) return;
    let message;
    try { message = JSON.parse(typeof event.data === 'string' ? event.data : new TextDecoder().decode(event.data)); }
    catch { fail(new TypeError('Invalid live stream message.')); return; }
    if (message.type === 'headers') {
      if (gotHeaders) return;
      gotHeaders = true;
      try { handlers.headers(message); } catch (error) { fail(error); }
    } else if (message.type === 'data' && gotHeaders) {
      try { handlers.data(String(message.data ?? '')); } catch (error) { fail(error); }
    } else if (message.type === 'end' && gotHeaders) {
      ended = true;
      cleanup();
      try { socket.close(1000, 'stream ended'); } catch {}
      try { handlers.end(); } catch (error) { try { handlers.error(error); } catch {} }
    } else if (message.type === 'error') {
      fail(new TypeError(message.message || 'Live stream failed.'));
    }
  });
  socket.addEventListener('error', () => { if (!ended) fail(new TypeError('Live stream connection failed.')); });
  socket.addEventListener('close', () => {
    if (!ended) fail(new TypeError(gotHeaders ? 'Live stream closed unexpectedly.' : 'Live stream connection closed.'));
  });
  return {
    socket,
    stop(code = 1000, reason = 'closed') {
      if (ended) return;
      ended = true;
      cleanup();
      try { socket.close(code, reason); } catch {}
    },
  };
}

function fetchOverSocket(WebSocketImpl, url, headers, signal) {
  return new Promise((resolve, reject) => {
    if (signal?.aborted) { reject(abortError()); return; }
    let controller;
    let resolved = false;
    let connection;
    const stream = new ReadableStream({
      start(value) { controller = value; },
      cancel() { connection?.stop(1000, 'cancelled'); },
    }, { highWaterMark: 256 * 1024, size: (chunk) => chunk.byteLength });
    const fail = (error) => {
      if (!resolved) reject(error);
      else { try { controller.error(error); } catch {} }
    };
    connection = openSocket(WebSocketImpl, url, headers, {
      signal,
      headers(message) {
        const status = message.status || 200;
        const body = [204, 205, 304].includes(status) ? null : stream;
        const response = new Response(body, { status, headers: message.headers || {} });
        resolved = true;
        resolve(response);
      },
      data(data) {
        try {
          const chunk = new TextEncoder().encode(data);
          if (controller.desiredSize != null && chunk.byteLength > controller.desiredSize + MAX_QUEUED_BYTES) {
            connection.stop(4009, 'consumer is too slow');
            fail(new TypeError('Live stream consumer is too slow.'));
            return;
          }
          controller.enqueue(chunk);
        } catch {}
      },
      end() { try { controller.close(); } catch {} },
      error: fail,
    });
  });
}

function dispatchSSEFrame(frame, source) {
  let eventName = '';
  const data = [];
  for (const line of frame.split(/\r\n|\r|\n/)) {
    if (!line || line.startsWith(':')) continue;
    const colon = line.indexOf(':');
    const field = colon < 0 ? line : line.slice(0, colon);
    let value = colon < 0 ? '' : line.slice(colon + 1);
    if (value.startsWith(' ')) value = value.slice(1);
    if (field === 'data') data.push(value);
    else if (field === 'event') eventName = value;
    else if (field === 'id' && !value.includes('\0')) source._lastEventId = value;
    else if (field === 'retry' && /^\d+$/.test(value)) source._retry = Number(value);
  }
  if (!data.length) return;
  const type = eventName || 'message';
  const EventMessage = source._MessageEvent || globalThis.MessageEvent;
  const event = EventMessage
    ? new EventMessage(type, { data: data.join('\n'), lastEventId: source._lastEventId, origin: source._location.origin })
    : new Event(type);
  if (!EventMessage) Object.defineProperties(event, {
    data: { value: data.join('\n') }, lastEventId: { value: source._lastEventId }, origin: { value: source._location.origin },
  });
  source.dispatchEvent(event);
}

function installEventSource(windowRef, NativeEventSource, WebSocketImpl) {
  class RewindEventSource extends EventTarget {
    static CONNECTING = 0;
    static OPEN = 1;
    static CLOSED = 2;
    constructor(url, options = {}) {
      super();
      const parsed = liveURL(url, windowRef.location);
      if (!parsed) return new NativeEventSource(url, options);
      this.url = parsed.href;
      this.withCredentials = Boolean(options.withCredentials);
      this.readyState = RewindEventSource.CONNECTING;
      this._location = windowRef.location;
      this._MessageEvent = windowRef.MessageEvent;
      this._retry = 1000;
      this._lastEventId = '';
      this._closed = false;
      this._timer = null;
      this._buffer = '';
      this._frame = '';
      this._socket = null;
      this._connect();
    }
    dispatchEvent(event) {
      const result = super.dispatchEvent(event);
      if (typeof this[`on${event.type}`] === 'function') this[`on${event.type}`].call(this, event);
      return result;
    }
    _connect() {
      if (this._closed) return;
      this.readyState = RewindEventSource.CONNECTING;
      this._buffer = '';
      this._frame = '';
      const headers = new Headers({ accept: 'text/event-stream' });
      if (this._lastEventId) headers.set('last-event-id', this._lastEventId);
      this._connection = openSocket(WebSocketImpl, new URL(this.url), headers, {
        headers: (message) => {
          if (this._closed) return;
          const contentType = new Headers(message.headers || {}).get('content-type') || '';
          if (message.status === 204) { this.close(); return; }
          if (message.status !== 200 || !/^text\/event-stream(?:\s*;|\s*$)/i.test(contentType)) {
            this._fail();
            this.close();
            return;
          }
          this.readyState = RewindEventSource.OPEN;
          this.dispatchEvent(new Event('open'));
        },
        data: (chunk) => { if (!this._closed) { this._buffer += chunk; this._drain(false); } },
        end: () => this._reconnect(),
        error: () => this._reconnect(),
      });
    }
    _drain(final) {
      while (true) {
        const match = /\r\n|\r|\n/.exec(this._buffer);
        if (!match || (!final && match[0] === '\r' && match.index === this._buffer.length - 1)) break;
        const line = this._buffer.slice(0, match.index);
        this._buffer = this._buffer.slice(match.index + match[0].length);
        if (!line) {
          dispatchSSEFrame(this._frame, this);
          this._frame = '';
          if (this._closed) return;
        }
        else this._frame += line + '\n';
      }
      if (final && this._buffer) { this._frame += this._buffer; this._buffer = ''; }
    }
    _fail() { this.dispatchEvent(new Event('error')); }
    _reconnect() {
      if (this._closed) return;
      this.readyState = RewindEventSource.CONNECTING;
      this._fail();
      if (this._closed) return;
      if (this._timer != null) windowRef.clearTimeout(this._timer);
      this._timer = windowRef.setTimeout(() => this._connect(), this._retry);
    }
    close() {
      this._closed = true;
      this.readyState = RewindEventSource.CLOSED;
      if (this._timer != null) windowRef.clearTimeout(this._timer);
      this._connection?.stop(1000, 'closed');
    }
  }
  for (const type of ['open', 'message', 'error']) Object.defineProperty(RewindEventSource.prototype, `on${type}`, { configurable: true, writable: true, value: null });
  for (const [name, value] of [['CONNECTING', 0], ['OPEN', 1], ['CLOSED', 2]]) {
    Object.defineProperty(RewindEventSource.prototype, name, { value, enumerable: true });
  }
  windowRef.EventSource = RewindEventSource;
  return () => { windowRef.EventSource = NativeEventSource; };
}

/** Installs the local HTTP SSE-over-WebSocket transport and returns an uninstall function. */
export function installLiveTransport(windowRef = globalThis.window) {
  if (!windowRef || windowRef.location?.protocol !== 'http:' || !windowRef.WebSocket) return () => {};
  const nativeFetch = windowRef.fetch;
  const nativeEventSource = windowRef.EventSource;
  const WebSocketImpl = windowRef.WebSocket;
  if (!nativeFetch || !nativeEventSource) return () => {};
  const uninstallEventSource = installEventSource(windowRef, nativeEventSource, WebSocketImpl);
  windowRef.fetch = function(input, init) {
    const request = fetchRequest(input, init, windowRef.location);
    if (!request) return nativeFetch.call(this, input, init);
    const signal = init?.signal || (input instanceof Request ? input.signal : undefined);
    return fetchOverSocket(WebSocketImpl, request.url, request.headers, signal);
  };
  return () => { windowRef.fetch = nativeFetch; uninstallEventSource(); };
}
