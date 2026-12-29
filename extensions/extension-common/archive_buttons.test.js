import test from 'node:test';
import assert from 'node:assert/strict';
import fs from 'node:fs';
import vm from 'node:vm';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

const here = path.dirname(fileURLToPath(import.meta.url));
const source = fs.readFileSync(path.join(here, 'rewind_common.js'), 'utf8');
const css = fs.readFileSync(path.join(here, 'presentation.css'), 'utf8');
const popup = fs.readFileSync(path.join(here, '..', 'chrome-extension-v3', 'popup.html'), 'utf8');
const content = fs.readFileSync(path.join(here, 'content_marks.js'), 'utf8');

const sandbox = { window: null, self: null, URL, document: undefined };
sandbox.window = sandbox;
sandbox.self = sandbox;
vm.runInNewContext(source, sandbox);
const { canonicalVideoUrl } = sandbox.RewindCommon;

test('canonical video urls keep a watch id and drop channel pages', () => {
  const page = 'https://www.youtube.com/@LOSPodClips/videos';
  assert.equal(
    canonicalVideoUrl('https://www.youtube.com/watch?v=dQw4w9WgXcQ&t=10s&list=PL', page),
    'https://www.youtube.com/watch?v=dQw4w9WgXcQ'
  );
  assert.equal(canonicalVideoUrl('/watch?v=dQw4w9WgXcQ', page), 'https://www.youtube.com/watch?v=dQw4w9WgXcQ');
  assert.equal(canonicalVideoUrl('https://youtu.be/dQw4w9WgXcQ', page), 'https://www.youtube.com/watch?v=dQw4w9WgXcQ');
  assert.equal(canonicalVideoUrl('https://www.youtube.com/shorts/dQw4w9WgXcQ', page), 'https://www.youtube.com/shorts/dQw4w9WgXcQ');
  assert.equal(canonicalVideoUrl('https://www.youtube.com/@LOSPodClips/videos', page), '');
  assert.equal(canonicalVideoUrl('https://www.youtube.com/watch?list=PL', page), '');
  assert.equal(canonicalVideoUrl('https://example.com/watch?v=dQw4w9WgXcQ', page), '');
});

test('extension chrome stays square and mono', () => {
  assert.equal(css.includes('#3e6035'), false);
  assert.equal(css.includes('#c8d8a9'), false);
  assert.equal(css.includes('border-radius:3px'), false);
  assert.equal(source.includes('#3e6035'), false);
  assert.equal(source.includes('border-radius:3px'), false);
  assert.equal(source.includes('border-radius:4px'), false);
  assert.equal(popup.includes('Archive video'), true);
  assert.equal(popup.includes('Archive current tab'), false);
  assert.equal(content.includes('mountArchiveButtons'), false);
  assert.equal(content.includes('mountThumbnailArchive'), true);
  assert.equal(source.includes('mountArchiveButtons'), false);
  assert.equal(source.includes('data-rewind-hover-archive'), true);
  assert.equal(source.includes("addButton('Archive'"), true);
});
