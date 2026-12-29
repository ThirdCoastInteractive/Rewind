import assert from 'node:assert/strict';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import test from 'node:test';
import { atomicReplace } from './atomic-write.js';

test('atomicReplace replaces an existing file', (t) => {
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'rewind-atomic-'));
  t.after(() => fs.rmSync(dir, { recursive: true, force: true }));
  const destination = path.join(dir, 'asset.js');
  fs.writeFileSync(destination, 'old');

  atomicReplace(destination, Buffer.from('new'));

  assert.equal(fs.readFileSync(destination, 'utf8'), 'new');
  assert.deepEqual(fs.readdirSync(dir), ['asset.js']);
});

test('atomicReplace preserves the prior file when rename fails', (t) => {
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'rewind-atomic-'));
  t.after(() => fs.rmSync(dir, { recursive: true, force: true }));
  const destination = path.join(dir, 'asset.js');
  fs.writeFileSync(destination, 'old');
  const filesystem = Object.create(fs);
  filesystem.renameSync = () => { throw Object.assign(new Error('mapped file'), { code: 'EPERM' }); };

  assert.throws(() => atomicReplace(destination, Buffer.from('new'), filesystem), /Could not replace generated asset/);
  assert.equal(fs.readFileSync(destination, 'utf8'), 'old');
  assert.deepEqual(fs.readdirSync(dir), ['asset.js']);
});
