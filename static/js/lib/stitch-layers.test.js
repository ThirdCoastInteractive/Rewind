import test from 'node:test';
import assert from 'node:assert/strict';
import {
  formatAxisPercent,
  geometryFieldPatch,
  geometryFieldValues,
  geometryFromDrag,
  isOutsideCanvas,
  isOutsidePlayhead,
  linkedSelectionPlan,
  normalizeLayerEffect,
  opacityFromPercent,
  overlayCanvasSize,
  pixelsFromAxisPercent,
  textPreviewStyle,
  transformLayerPath,
} from './stitch-layers.js';

test('shape changes choose only compatible effects and preserve valid amounts', () => {
  const fields = { kind: { value: 'polygon' }, effect: { value: '' }, amount: { value: '0' } };
  normalizeLayerEffect(fields);
  assert.equal(fields.effect.value, 'blur');
  assert.equal(fields.amount.value, '12');
  fields.effect.value = 'pixelate';
  fields.amount.value = '12.5';
  normalizeLayerEffect(fields);
  assert.equal(fields.amount.value, '16');
  fields.kind.value = 'ellipse';
  fields.effect.value = 'delogo';
  normalizeLayerEffect(fields);
  assert.equal(fields.effect.value, 'blur');
  assert.equal(fields.amount.value, '16');
});

test('dragging a polygon scales its points and translates its motion without changing timing', () => {
  const before = { x: 10, y: 20, width: 40, height: 60 };
  const after = { x: 20, y: 15, width: 80, height: 30 };
  assert.equal(transformLayerPath('10,20\n50 20\n30, 80', before, after), '20,15\n100,15\n60,45');
  assert.equal(transformLayerPath('0.500000 20 30\n2 40 20', before, after, true), '0.500000 30 25\n2 50 15');
});

function roundTrip(pixels, canvas) {
  const once = formatAxisPercent(pixels, canvas);
  const back = pixelsFromAxisPercent(once, canvas);
  const twice = formatAxisPercent(back, canvas);
  assert.equal(twice, once);
  assert.ok(Math.abs(back - pixels) <= 1, `${pixels} on ${canvas} came back as ${back}`);
  return once;
}

test('canvas pixels round-trip through percent on 1080x1920, 100x100, and the 1920x1080 default', () => {
  assert.deepEqual(overlayCanvasSize(0, 0), { width: 1920, height: 1080 });
  assert.deepEqual(overlayCanvasSize(1080, 1920), { width: 1080, height: 1920 });
  assert.deepEqual(overlayCanvasSize(100, 100), { width: 100, height: 100 });

  assert.equal(roundTrip(70, 1920), '3.645833');
  assert.equal(roundTrip(880, 1080), '81.481481');
  assert.equal(roundTrip(70, 1080), '6.481481');
  assert.equal(roundTrip(880, 1920), '45.833333');
  assert.equal(roundTrip(70, 100), '70.000000');
  assert.equal(roundTrip(880, 100), '880.000000');
  assert.equal(pixelsFromAxisPercent('10.000000', overlayCanvasSize(0, 0).width), 192);
  assert.equal(pixelsFromAxisPercent('10.000000', overlayCanvasSize(0, 0).height), 108);
});

test('percent fields are not clamped and a cosmetic save does not rewrite them', () => {
  const canvas = { width: 100, height: 100 };
  const geometry = { x: 150, y: -10, width: 250, height: 0 };
  const fields = geometryFieldValues(geometry, canvas);
  assert.equal(fields.x_percent, '150.000000');
  assert.equal(fields.y_percent, '-10.000000');
  assert.equal(fields.width_percent, '250.000000');
  assert.equal(fields.height_percent, '0.000000');
  assert.deepEqual(geometryFieldPatch(fields, geometry, canvas), {});

  const portrait = { width: 1080, height: 1920 };
  const stored = { x: 70, y: 880, width: 1780, height: 130 };
  const shown = geometryFieldValues(stored, portrait);
  assert.deepEqual(geometryFieldPatch(shown, stored, portrait), {});
  assert.equal(opacityFromPercent(80), 0.8);
  assert.notEqual(opacityFromPercent(80), 0.8 * portrait.width);
});

test('canvas move and resize write the same pixel geometry the percent fields use', () => {
  const canvas = { width: 1080, height: 1920 };
  const moved = geometryFromDrag({ x: 70, y: 880, width: 400, height: 130 }, { x: -90, y: 40 }, 'move');
  assert.equal(moved.x, -20);
  assert.equal(moved.y, 920);
  assert.equal(moved.width, 400);
  const grown = geometryFromDrag({ x: 10, y: 20, width: 30, height: 40 }, { x: 2000, y: 10 }, 'se');
  assert.equal(grown.width, 2030);
  assert.ok(grown.width > canvas.width);
  const fields = geometryFieldValues(moved, canvas);
  assert.ok(Math.abs(pixelsFromAxisPercent(fields.x_percent, canvas.width) - moved.x) <= 1);
  assert.ok(Math.abs(pixelsFromAxisPercent(fields.y_percent, canvas.height) - moved.y) <= 1);
});

test('text style can be previewed without a server round-trip', () => {
  assert.deepEqual(textPreviewStyle({ font: 'Tomorrow', fontSize: '64', color: '#ff00aa' }), {
    fontFamily: 'Tomorrow',
    fontSize: 64,
    fill: '#ff00aa',
  });
  assert.equal(textPreviewStyle({ color: 'red' }).fill, '#ffffff');
});

test('selection links the list, timeline, and canvas, and off-canvas or off-playhead layers stay marked', () => {
  assert.deepEqual(linkedSelectionPlan('list', { layerPressed: true, timelineSelected: false }), { clickLayer: false, clickTimeline: true });
  assert.deepEqual(linkedSelectionPlan('timeline', { layerPressed: false, timelineSelected: true }), { clickLayer: true, clickTimeline: false });
  assert.deepEqual(linkedSelectionPlan('canvas', { layerPressed: false, timelineSelected: false }), { clickLayer: true, clickTimeline: true });
  assert.equal(linkedSelectionPlan('list', { layerPressed: true, timelineSelected: true }).clickTimeline, false);

  const canvas = { width: 100, height: 100 };
  assert.equal(isOutsideCanvas({ x: 150, y: 10, width: 10, height: 10 }, canvas), true);
  assert.equal(isOutsideCanvas({ x: -30, y: -30, width: 10, height: 10 }, canvas), true);
  assert.equal(isOutsideCanvas({ x: 90, y: 10, width: 20, height: 10 }, canvas), false);
  assert.equal(isOutsidePlayhead(0, 1_000_000, 1_500_000), true);
  assert.equal(isOutsidePlayhead(0, 1_000_000, 0), false);
  assert.equal(isOutsidePlayhead(0, 1_000_000, 1_000_000), true);
});
