import test from 'node:test';
import assert from 'node:assert/strict';
import fs from 'node:fs';
import vm from 'node:vm';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

const here = path.dirname(fileURLToPath(import.meta.url));
const source = fs.readFileSync(path.join(here, 'background_impl.js'), 'utf8');

test('background serializes mark updates and rejects stale revisions', async () => {
  const listeners = {};
  const store = {};
  const ext = {
    runtime: {
      onInstalled: { addListener() {} },
      onStartup: { addListener() {} },
      onMessage: { addListener(fn) { listeners.message = fn; } }
    },
    storage: { onChanged: { addListener() {} } }
  };
  const adapter = {
    ext,
    async storageGet(keys) { await new Promise((resolve) => setTimeout(resolve, 2)); return Object.fromEntries(keys.map((key) => [key, store[key]])); },
    async storageSet(values) { Object.assign(store, values); },
    badgeSet: async () => {},
    alarmsGet: async () => null,
    alarmsCreate: async () => {}
  };
  const common = {
    MARKS_STORAGE_KEY: 'marks', MARKS_TOMBSTONES_KEY: 'tombstones', STORAGE_KEYS: { serverUrl: 'serverUrl', authToken: 'authToken' },
    ensureStatusAlarm: async () => {}, updateBadge: async () => {}
  };
  const sandbox = { self: {}, setTimeout, Promise, String, JSON, Number };
  vm.runInNewContext(source, sandbox);
  sandbox.self.RewindBackgroundMain(adapter, common);

  const send = (message) => new Promise((resolve) => {
    listeners.message({ type: 'marks:update', url: 'https://example.test/v', ...message }, {}, resolve);
  });
  const oldBody = { start_seconds: 20 };
  await send({ record: null, expectedBody: oldBody, revision: 15 });
  await send({ record: { status: 'waiting', revision: 15, body: oldBody } });
  assert.equal(store.marks['https://example.test/v'], undefined);
  assert.equal(store.tombstones['https://example.test/v'], 15);
  await send({ record: { status: 'waiting', revision: 20, body: oldBody } });
  await send({ record: null, expectedBody: oldBody, revision: 20 });
  await send({ record: { status: 'waiting', revision: 20, body: oldBody } });
  assert.equal(store.marks['https://example.test/v'], undefined);
  assert.equal(store.tombstones['https://example.test/v'], 20);
  const newerBody = { start_seconds: 30 };
  await send({ record: { status: 'waiting', revision: 30, body: newerBody } });
  await send({ record: { status: 'waiting', revision: 20, body: oldBody } });
  assert.equal(store.marks['https://example.test/v'].revision, 30);
  assert.equal(store.marks['https://example.test/v'].body.start_seconds, 30);
});

test('background archives a video url with the saved extension login', async () => {
  const listeners = {};
  const ext = {
    runtime: {
      onInstalled: { addListener() {} },
      onStartup: { addListener() {} },
      onMessage: { addListener(fn) { listeners.message = fn; } }
    },
    storage: { onChanged: { addListener() {} } }
  };
  const adapter = {
    ext,
    async storageGet() {
      return { serverUrl: 'https://fixture.invalid', authToken: 'synthetic-only' };
    },
    async storageSet() {},
    badgeSet: async () => {},
    alarmsGet: async () => null,
    alarmsCreate: async () => {}
  };
  const archived = [];
  const common = {
    MARKS_STORAGE_KEY: 'marks', MARKS_TOMBSTONES_KEY: 'tombstones',
    STORAGE_KEYS: { serverUrl: 'serverUrl', authToken: 'authToken' },
    ensureStatusAlarm: async () => {}, updateBadge: async () => {},
    archiveUrl: async (opts) => {
      archived.push(opts);
      return { job_id: 'job-1', redirect: '/jobs/job-1' };
    }
  };
  const sandbox = { self: {}, setTimeout, Promise, String, JSON, Number };
  vm.runInNewContext(source, sandbox);
  sandbox.self.RewindBackgroundMain(adapter, common);

  const send = (message) => new Promise((resolve) => {
    listeners.message(message, {}, resolve);
  });
  const missing = await send({ type: 'archive:url', url: '   ' });
  assert.equal(missing.ok, false);
  const ok = await send({ type: 'archive:url', url: ' https://www.youtube.com/watch?v=dQw4w9WgXcQ ' });
  assert.equal(ok.ok, true);
  assert.equal(ok.data.job_id, 'job-1');
  assert.equal(archived.length, 1);
  assert.equal(archived[0].url, 'https://www.youtube.com/watch?v=dQw4w9WgXcQ');
  assert.equal(archived[0].authToken, 'synthetic-only');
});
