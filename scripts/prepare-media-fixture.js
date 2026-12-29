#!/usr/bin/env node
// Update only the selected, caller-owned fixture project's source labels via
// its supported revisioned API. No archive files or video rows are modified.
import { startCapture } from './capture-media-common.js';
const capture = await startCapture('readme', { width: 1440, height: 900 });
try {
  await capture.login();
  const result = await capture.page.evaluate(async project => {
    const endpoint = `/api/stitch/projects/${project}`;
    const response = await fetch(endpoint + '/document');
    if (!response.ok) throw new Error('Fixture project unavailable');
    const snapshot = await response.json();
    const titles = { composition: 'Composition starts with a clear idea', workshop: 'Restoring the power hammer', engine: 'From code to a working engine' };
    const segments = snapshot.document.segments;
    if (!segments.some(segment => titles[segment.id] && segment.text !== titles[segment.id])) return 'Fixture source labels already current';
    if (segments.length !== 3 || segments.some(segment => !titles[segment.id]) || ['captions', 'overlays', 'timing_links', 'position_groups'].some(key => snapshot.document[key]?.length)) throw new Error('Unexpected fixture project state; refusing segment replacement');
    // The supported update_segment operation is reserved for title cards.
    // Replace these three exact sample segments in one atomic revision,
    // preserving source IDs, timing, and creative properties.
    const operations = [...segments.map(segment => ({ type: 'remove_segment', target_id: segment.id })), ...segments.map(segment => {
      const creative = { ...segment, text: titles[segment.id] };
      delete creative.legacy;
      delete creative.legacy_metadata;
      return { type: 'insert_segment', segment: creative };
    })];
    const update = await fetch(endpoint + '/commands', { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ expected_revision: snapshot.revision, operation_key: `media-source-labels-${snapshot.revision}`, summary: 'Name public sample sources for media fixture', operations }) });
    if (!update.ok) throw new Error(`Fixture label update failed: ${update.status} ${await update.text()}`);
    return 'Fixture source labels updated through revisioned project API';
  }, capture.config.stitch);
  console.log(result);
} finally { await capture.browser.close(); }
