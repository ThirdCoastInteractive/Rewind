#!/usr/bin/env node
import { readFileSync } from 'node:fs';
import { createHash } from 'node:crypto';
import { join } from 'node:path';

if (!process.env.CAPTURE_BUILD_ID) throw new Error('Set the reviewed CAPTURE_BUILD_ID before validating media.');
let assetVersions;
for (const folder of ['readme', 'tweet']) {
  const root = join('screenshots', folder);
  const manifest = JSON.parse(readFileSync(join(root, 'manifest.json'), 'utf8'));
  if (manifest.fixture !== 'rewind-redesign-media' || !manifest.build || !manifest.outputs?.length) throw new Error(`${folder}: missing fixture/build/output evidence`);
  if (manifest.build !== process.env.CAPTURE_BUILD_ID) throw new Error(`${folder}: stale build`);
  if (!manifest.assets?.length || assetVersions && JSON.stringify(assetVersions) !== JSON.stringify(manifest.assets)) throw new Error(`${folder}: inconsistent application assets`);
  assetVersions = manifest.assets;
  for (const item of manifest.outputs) {
    const digest = createHash('sha256').update(readFileSync(join(root, item.file))).digest('hex');
    if (digest !== item.sha256 || !item.route || !item.requiredSelector || !item.viewport || !item.theme || !item.mode) throw new Error(`${folder}/${item.file}: stale or incomplete evidence`);
  }
  {
    const readme = readFileSync('README.md', 'utf8');
    for (const match of readme.matchAll(new RegExp(`screenshots/${folder}/([^)\\s]+)`, 'g'))) {
      if (!manifest.outputs.some(item => item.file === match[1])) throw new Error(`README references uncaptured ${match[1]}`);
    }
  }
  console.log(`${folder}: ${manifest.outputs.length} current outputs verified`);
}
