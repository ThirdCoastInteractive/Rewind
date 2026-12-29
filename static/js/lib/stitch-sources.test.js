import test from 'node:test';
import assert from 'node:assert/strict';
import {
  SOURCE_EMPTY,
  SOURCE_ERROR,
  SOURCE_LOADING,
  bindSourceSearch,
  dedupeSourceLists,
  formatSourceDuration,
  hasDatastarSearch,
  initialSourceRequestNeeded,
  listIsPlaceholder,
  restoreSourceQuery,
  showSourceStatus,
  sourceListRemovalIndexes,
} from './stitch-sources.js';

test('source durations are clocks, not raw microsecond integers', () => {
  assert.equal(formatSourceDuration(0), '0:00');
  assert.equal(formatSourceDuration(5), '0:05');
  assert.equal(formatSourceDuration(65.4), '1:05');
  assert.equal(formatSourceDuration(3661), '1:01:01');
  assert.equal(formatSourceDuration(36000), '10:00:00');
  assert.equal(formatSourceDuration(5_000_000), '1388:53:20');
  assert.notEqual(formatSourceDuration(5_000_000), '5000000');
  assert.equal(formatSourceDuration(Number.NaN), '0:00');
});

test('opening the Sources tab loads its catalogue on demand', () => {
  assert.equal(initialSourceRequestNeeded(''), false);
  assert.equal(initialSourceRequestNeeded('#edit'), false);
  assert.equal(initialSourceRequestNeeded('#layers'), false);
  assert.equal(initialSourceRequestNeeded('#sources'), true);
});

test('a patched source list does not stay duplicated', () => {
  assert.deepEqual(sourceListRemovalIndexes([{ parentIndex: null }, { parentIndex: 0 }]), [0]);
  assert.deepEqual(sourceListRemovalIndexes([{ parentIndex: null }, { parentIndex: null }]), [0]);
  assert.deepEqual(sourceListRemovalIndexes([{ parentIndex: null }]), []);

  const inner = { id: 'stitch-source-list', parentElement: null, remove() {}, replaceWith() {} };
  const outer = {
    id: 'stitch-source-list',
    parentElement: null,
    children: [inner],
    remove() {},
    replaceWith(node) { this.replaced = node; },
    closest() { return null; },
  };
  inner.parentElement = {
    closest(selector) { return selector === '#stitch-source-list' ? outer : null; },
  };
  const root = {
    querySelectorAll(selector) {
      return selector === '#stitch-source-list' ? [outer, inner] : [];
    },
    querySelector() { return inner; },
  };
  assert.equal(dedupeSourceLists(root), inner);
  assert.equal(outer.replaced, inner);
});

test('search binds once and again after the input node is replaced', () => {
  const calls = [];
  const first = {
    value: '',
    attributes: [{ name: 'data-on:input__debounce.300ms', value: '@get(/sources)' }],
    addEventListener(type, fn) { this.listener = fn; },
  };
  assert.equal(hasDatastarSearch(first), true);
  assert.equal(bindSourceSearch(first, (value, detail) => calls.push([value, detail.native])), true);
  assert.equal(bindSourceSearch(first, () => calls.push('again')), false);
  first.listener();
  assert.deepEqual(calls, [['', false]]);

  const replaced = {
    value: '',
    attributes: [],
    addEventListener(type, fn) { this.listener = fn; },
  };
  assert.equal(bindSourceSearch(replaced, (value, detail) => calls.push([value, detail.native])), true);
  replaced.value = 'kept';
  replaced.listener();
  assert.deepEqual(calls[1], ['kept', true]);
  assert.equal(restoreSourceQuery(replaced, 'kept'), false);
  assert.equal(restoreSourceQuery({ value: '' }, 'kept'), true);
});

test('loading, empty, and error states replace the list instead of appending another', () => {
  assert.equal(SOURCE_EMPTY, 'No matching sources.');
  const list = {
    dataset: {},
    children: [{ dataset: { sourceCard: '1' } }],
    querySelector() { return null; },
    replaceChildren(node) { this.children = [node]; },
  };
  assert.equal(listIsPlaceholder({ dataset: {}, querySelector: () => null }), true);
  assert.equal(listIsPlaceholder({ dataset: { sourceState: 'empty' }, querySelector: () => null }), false);
  const loading = showSourceStatus(list, 'loading', SOURCE_LOADING, { createElement: (tag) => ({ tag, dataset: {}, children: [], setAttribute() {}, append() {} }) });
  assert.equal(list.children.length, 1);
  assert.equal(loading.textContent, SOURCE_LOADING);
  assert.equal(list.dataset.sourceState, 'loading');
  const error = showSourceStatus(list, 'error', SOURCE_ERROR, { createElement: (tag) => ({ tag, dataset: {}, className: '', textContent: '', type: '', children: [], setAttribute() {}, append(...nodes) { this.children.push(...nodes); } }) });
  assert.equal(list.children.length, 1);
  assert.equal(error.dataset.sourceState, 'error');
  assert.equal(error.children.length, 2);
  assert.equal(list.dataset.sourceState, 'error');
});
