import test from 'node:test';
import assert from 'node:assert/strict';
import {
  chooseRulerStepUS, chooseZoomAnchor, fitSelectionView, formatRulerLabel, rulerModel,
  selectionRangeUS, snapTimelinePointUS, timeAtViewportX, timelineScaleForRange, trimSegmentRange,
  visibleRangeUS, zoomAnchorScroll,
} from './stitch-timeline.js';

test('left and right timeline trims preserve the opposite edge in source-relative time', () => {
  assert.deepEqual(trimSegmentRange({ edge: 'start', originalStartUS: 5_000_000, originalEndUS: 10_000_000, pointerUS: 7_000_000, fps: 30 }), {
    startSeconds: 2, endSeconds: 5,
  });
  assert.deepEqual(trimSegmentRange({ edge: 'end', originalStartUS: 5_000_000, originalEndUS: 10_000_000, pointerUS: 8_000_000, fps: 30 }), {
    startSeconds: 0, endSeconds: 3,
  });
});

test('trims clamp to the existing segment and retain at least one frame', () => {
  const left = trimSegmentRange({ edge: 'start', originalStartUS: 0, originalEndUS: 1_000_000, pointerUS: 2_000_000, fps: 30 });
  const right = trimSegmentRange({ edge: 'end', originalStartUS: 0, originalEndUS: 1_000_000, pointerUS: -2_000_000, fps: 30 });
  assert.equal(Math.round((left.endSeconds - left.startSeconds) * 1e6), 33_333);
  assert.equal(Math.round(right.endSeconds * 1e6), 33_333);
  assert.equal(trimSegmentRange({ edge: 'start', originalStartUS: 0, originalEndUS: 10_000, pointerUS: 0, fps: 30 }), null);
});

test('left trim can extend to source start while right trim stays within known bounds', () => {
  assert.deepEqual(trimSegmentRange({ edge: 'start', originalStartUS: 5_000_000, originalEndUS: 8_000_000, pointerUS: 1_000_000, sourceInUS: 5_000_000, fps: 25 }), {
    startSeconds: -4, endSeconds: 3,
  });
  assert.deepEqual(trimSegmentRange({ edge: 'start', originalStartUS: 2_000_000, originalEndUS: 5_000_000, pointerUS: -1_000_000, sourceInUS: 1_000_000, fps: 25 }), {
    startSeconds: -1, endSeconds: 3,
  });
  assert.equal(trimSegmentRange({ edge: 'end', originalStartUS: 0, originalEndUS: 1_000_000, pointerUS: 4_000_000, fps: 25 }).endSeconds, 1);
});

test('fit scale uses the same time range for full sequence and selection', () => {
  assert.equal(timelineScaleForRange(900, 0, 30_000_000), 30);
  assert.equal(timelineScaleForRange(900, 10_000_000, 20_000_000), 90);
  assert.equal(timelineScaleForRange(100, 0, 2_000_000), 50);
});

test('timeline snapping uses microseconds for playhead, clip boundaries, frame grid, and Alt bypass', () => {
  const options = { ratio: 0.501, durationUS: 10_000_000, candidatesUS: [5_000_000], playheadUS: 7_000_000, fps: 30, viewportWidth: 1000 };
  assert.equal(snapTimelinePointUS(options), 5_000_000);
  assert.equal(snapTimelinePointUS({ ...options, ratio: 0.7001 }), 7_000_000);
  assert.equal(snapTimelinePointUS({ ...options, ratio: 0.513, candidatesUS: [], playheadUS: null }), 5_133_333);
  assert.equal(snapTimelinePointUS({ ...options, ratio: 0.501, bypass: true }), 5_000_000);
  assert.equal(snapTimelinePointUS({ ...options, ratio: 0.501, snapToFrames: false }), 5_010_000);
  for (const fps of [30, 29.97]) {
    const rawUS = 876_543_210;
    const got = snapTimelinePointUS({ ratio: rawUS / 3_600_000_000, durationUS: 3_600_000_000, candidatesUS: [875_000_000], fps, viewportWidth: 1000, bypass: true });
    const frame = Math.round(got * fps / 1_000_000);
    assert.ok(Math.abs(got - Math.round(frame * 1_000_000 / fps)) <= 1, `Alt result is not frame aligned at ${fps}fps`);
  }
});

test('frame snapping stays tied to exact rates on long timelines and clamps to duration', () => {
  const durationUS = 3_600_000_000;
  const rawUS = 3_599_999_000;
  const ratio = rawUS / durationUS;
  for (const fps of [30, 29.97]) {
    const snapped = snapTimelinePointUS({ ratio, durationUS, fps, viewportWidth: 1_000_000 });
    const frameIndex = Math.round(rawUS * fps / 1_000_000);
    assert.equal(snapped, Math.min(durationUS, Math.round(frameIndex * 1_000_000 / fps)));
    assert.ok(snapped <= durationUS);
  }
});

test('ruler ticks follow the visible range and stay far below one node per frame', () => {
  const hour = 3_600_000_000;
  const fitted = rulerModel({ durationUS: 3_000_000, scrollLeft: 0, viewportWidth: 1200, gutterPx: 96, scale: (1200 - 96) / 3, fps: 30 });
  assert.equal(fitted.overview, true);
  assert.equal(fitted.ticks.length, 11);
  assert.equal(fitted.ticks.find((tick) => tick.timeUS === 300_000)?.leftPercent, 10);
  const overview = rulerModel({ durationUS: hour, scrollLeft: 0, viewportWidth: 1000, gutterPx: 96, scale: (1000 - 96) / 3600, fps: 30 });
  assert.equal(overview.ticks.length, 11);
  assert.ok(overview.ticks.length < hour / 1_000_000);
  const close = rulerModel({ durationUS: hour, scrollLeft: 96, viewportWidth: 900, gutterPx: 96, scale: 2000, fps: 30 });
  assert.equal(close.overview, false);
  assert.equal(close.frameLevel, true);
  assert.ok(close.ticks.length >= 2 && close.ticks.length <= 20);
  for (let index = 1; index < close.ticks.length; index++) {
    assert.equal(close.ticks[index].timeUS - close.ticks[index - 1].timeUS, Math.round(1_000_000 / 30));
  }
  assert.ok(close.ticks.every((tick) => tick.timeUS <= 500_000));
  assert.equal(formatRulerLabel(300_000, 300_000, 30), '0.3s');
  assert.equal(chooseRulerStepUS(2_000_000, 800, Math.round(1_000_000 / 30), 18) >= 100_000, true);
});

test('zoom keeps the pointer time fixed and otherwise uses the playhead', () => {
  const visible = visibleRangeUS({ scrollLeft: 0, viewportWidth: 1200, gutterPx: 96, scale: 368, durationUS: 3_000_000 });
  assert.equal(visible.startUS, 0);
  assert.ok(Math.abs(visible.endUS - 3_000_000) < 2);
  const before = { scrollLeft: 40, viewportX: 180, gutterPx: 96, scale: 10, durationUS: 120_000_000, viewportWidth: 800 };
  const time = timeAtViewportX(before);
  const scrollLeft = zoomAnchorScroll({ ...before, oldScale: before.scale, newScale: 20 });
  const after = timeAtViewportX({ ...before, scrollLeft, scale: 20 });
  assert.equal(Math.round(after), Math.round(time));
  const pointer = chooseZoomAnchor({
    pointerX: 200, pointerY: 40, timelineLeft: 20, timelineTop: 10, timelineRight: 900, timelineBottom: 200,
    scrollLeft: 0, gutterPx: 96, scale: 10, durationUS: 32_000_000, playheadUS: 9_000_000, playheadViewportX: 40,
  });
  assert.equal(pointer.source, 'pointer');
  assert.equal(Math.round(pointer.timeUS), Math.round(timeAtViewportX({ scrollLeft: 0, viewportX: 180, gutterPx: 96, scale: 10, durationUS: 32_000_000 })));
  const playhead = chooseZoomAnchor({
    pointerX: 20, pointerY: 20, timelineLeft: 100, timelineTop: 100, timelineRight: 900, timelineBottom: 400,
    playheadUS: 8_000_000, playheadViewportX: 50, durationUS: 32_000_000,
  });
  assert.equal(playhead.source, 'playhead');
  assert.equal(playhead.timeUS, 8_000_000);
  assert.equal(playhead.viewportX, 50);
});

test('fit selection unions captions and overlays into one visible range', () => {
  const range = selectionRangeUS([
    { startUS: 4_000_000, endUS: 6_500_000 },
    { startUS: 16_570_000, endUS: 21_570_000 },
    { startUS: 7_000_000, endUS: 11_000_000 },
  ]);
  assert.deepEqual(range, { fromUS: 4_000_000, toUS: 21_570_000 });
  assert.equal(selectionRangeUS([]), null);
  const fitted = fitSelectionView({ viewportWidth: 996, gutterPx: 96, fromUS: range.fromUS, toUS: range.toUS });
  assert.equal(fitted.scale, timelineScaleForRange(900, range.fromUS, range.toUS));
  assert.equal(fitted.scrollLeft, range.fromUS / 1e6 * fitted.scale);
});
