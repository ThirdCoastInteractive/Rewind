import test from 'node:test';
import assert from 'node:assert/strict';
import {
  filterTranscriptCues,
  transcriptOffset,
  transcriptVisibleRange,
  cueIndexAtTime,
  TRANSCRIPT_ROW_ESTIMATE,
  TRANSCRIPT_OVERSCAN,
} from './transcript-view.js';

test('search finds the separated speaker or words without changing original caption text', () => {
  const cue = {text: 'mixed', concurrent_speech: [{name: 'Andy', text: 'wait a minute'}]};
  assert.deepEqual(filterTranscriptCues([cue], 'andy'), [cue]);
  assert.deepEqual(filterTranscriptCues([cue], 'minute'), [cue]);
  assert.equal(cue.text, 'mixed');
});

function cues(n) {
  return Array.from({ length: n }, (_, i) => ({
    start: i,
    end: i + 0.5,
    text: `line ${i}`,
    speaker: i % 2 ? 'Avery' : 'Blair',
  }));
}

test('search matches a cue that is far outside the first screen', () => {
  const all = cues(1000);
  const top = transcriptVisibleRange([], all.length, 0, 280, TRANSCRIPT_ROW_ESTIMATE, TRANSCRIPT_OVERSCAN);
  assert.ok(top.end < 900, 'the first screen must not be the whole transcript');
  const matches = filterTranscriptCues(all, 'line 900');
  assert.deepEqual(matches.map((cue) => cue.text), ['line 900']);
  const bySpeaker = filterTranscriptCues(all, 'avery');
  assert.equal(bySpeaker.length, 500);
  assert.equal(bySpeaker[0].speaker, 'Avery');
});

test('scrolling to a late cue paints that cue', () => {
  const count = 1000;
  const index = 900;
  const offset = transcriptOffset([], index, TRANSCRIPT_ROW_ESTIMATE);
  const range = transcriptVisibleRange([], count, offset, 280, TRANSCRIPT_ROW_ESTIMATE, TRANSCRIPT_OVERSCAN);
  assert.ok(range.start <= index && range.end > index);
  assert.ok(range.end - range.start < 40);
});

test('playhead lookup uses the full cue list', () => {
  const all = cues(1000);
  assert.equal(cueIndexAtTime(all, 900.2), 900);
  assert.equal(cueIndexAtTime(all, 50000), 999);
  assert.equal(cueIndexAtTime(all, -1), -1);
});
