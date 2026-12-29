import test from 'node:test';
import assert from 'node:assert/strict';
import { readFile } from 'node:fs/promises';
import vm from 'node:vm';

async function timerScope() {
 const cleanups = new Set(), timers = new Map(), frames = new Map();
 const controller = new AbortController();
 let next = 0;
 const scope = {signal: controller.signal, cleanup(fn) {cleanups.add(fn); return () => cleanups.delete(fn);}};
 const context = vm.createContext({
  window: {RewindPage: {scope}}, MutationObserver: class {}, ResizeObserver: class {},
  setTimeout(fn) {const id = ++next; timers.set(id, fn); return id;},
  clearTimeout(id) {timers.delete(id);},
  requestAnimationFrame(fn) {const id = ++next; frames.set(id, fn); return id;},
  cancelAnimationFrame(id) {frames.delete(id);},
 });
 const source = await readFile(new URL('./page-scope.js', import.meta.url), 'utf8');
 vm.runInContext(source.replace(/export /g, '') + '\nglobalThis.timerAPI = {pageTimeout, clearPageTimeout, pageFrame, cancelPageFrame};', context);
 return {api: context.timerAPI, cleanups, timers, frames, controller};
}

test('rescheduling player controls and transcript scroll timers releases canceled page cleanups', async () => {
 const {api, cleanups, timers} = await timerScope();
 let id, calls = 0;
 for (let i = 0; i < 32; i++) {
  api.clearPageTimeout(id);
  id = api.pageTimeout(() => calls++, 3000);
  assert.equal(cleanups.size, 1, 'canceled controls timeouts must not retain their player cleanup');
  assert.equal(timers.size, 1);
 }
 timers.get(id)();
 assert.equal(calls, 1);
 assert.equal(cleanups.size, 0, 'fired timers also release their cleanup');
});

test('canceled seek tooltip frames release their page cleanups', async () => {
 const {api, cleanups, frames} = await timerScope();
 let id, painted = 0;
 for (let i = 0; i < 32; i++) {
  api.cancelPageFrame(id);
  id = api.pageFrame(() => painted++);
  assert.equal(cleanups.size, 1);
  assert.equal(frames.size, 1);
 }
 frames.get(id)(100);
 assert.equal(painted, 1);
 assert.equal(cleanups.size, 0);
});

test('page disposal still cancels pending timers and frames and disallows new work', async () => {
 const {api, cleanups, timers, frames, controller} = await timerScope();
 const timer = api.pageTimeout(() => assert.fail('disposed timer fired'), 3000);
 const frame = api.pageFrame(() => assert.fail('disposed frame fired'));
 for (const cleanup of cleanups) cleanup();
 cleanups.clear();
 controller.abort();
 assert.equal(timers.size, 0);
 assert.equal(frames.size, 0);
 api.clearPageTimeout(timer);
 api.cancelPageFrame(frame);
 assert.equal(cleanups.size, 0);
 assert.equal(api.pageTimeout(() => {}, 3000), 0);
 assert.equal(api.pageFrame(() => {}), 0);
});