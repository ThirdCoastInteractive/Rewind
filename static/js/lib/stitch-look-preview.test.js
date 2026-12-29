import test from 'node:test';
import assert from 'node:assert/strict';
import {
  LOOK_PRESETS,
  approximationGaps,
  buildLookState,
  captionPreviewIsStale,
  captionSampleStyle,
  createSettleQueue,
  effectiveLook,
  faithfulRequestPlan,
  looksMatch,
  parseLookDocument,
  playheadUSFromTransport,
  previewFilter,
  previewIsStale,
  projectLookFromForm,
  resolveLook,
  scopeLabel,
  segmentAt,
  transitionAt,
  transitionOpacities,
  transitionSummary,
} from './stitch-look-preview.js';

// Landscape example: project punch, a short grayscale segment, then a long fade to black.
const landscape = {
  project: { preset: 'punch' },
  segments: [
    { id: 'short', inherit: false, look: { preset: 'grayscale' }, start_us: 0, end_us: 4_800_000 },
    { id: 'long', inherit: true, start_us: 4_800_000, end_us: 3_604_800_000, transition_kind: 'fade_black', transition_duration_us: 500_000 },
    { id: 'plain', inherit: false, look: {}, start_us: 3_604_800_000, end_us: 3_605_800_000 },
  ],
};

test('picture look presets match the menu, including none', () => {
  assert.deepEqual(LOOK_PRESETS, ['none', 'grayscale', 'sepia', 'noir', 'punch', 'warm', 'cool', 'negative', 'soft', 'vivid']);
});

test('preview filters approximate the menu the way the server CSS does', () => {
  assert.equal(previewFilter({ preset: 'punch' }), 'contrast(1.120) saturate(1.100)');
  assert.equal(previewFilter({ preset: 'grayscale' }), 'grayscale(1)');
  assert.equal(previewFilter({ preset: 'noir' }), 'contrast(1.200) grayscale(1)');
  assert.equal(previewFilter({ preset: 'sepia' }), 'sepia(.8)');
  assert.equal(previewFilter({ preset: 'warm' }), 'sepia(.35)');
  assert.equal(previewFilter({ preset: 'cool' }), 'hue-rotate(18deg) saturate(.85)');
  assert.equal(previewFilter({ preset: 'negative' }), 'invert(1)');
  assert.equal(previewFilter({ preset: 'soft' }), 'blur(0.80px)');
  assert.equal(previewFilter({ preset: 'vivid' }), 'saturate(1.270)');
  assert.equal(previewFilter({}), '');
  assert.equal(previewFilter({ preset: 'none' }), '');
  assert.deepEqual(approximationGaps({ preset: 'punch', gamma: 1.4, sharpen: 0.2, extra: 'vignette=a=0.4' }), ['gamma', 'sharpen', 'extra filters']);
  assert.deepEqual(approximationGaps({ preset: 'soft' }), []);
});

test('effective punch defaults match a form that already shows those slider values', () => {
  assert.equal(previewFilter(effectiveLook({ preset: 'punch' })), previewFilter({ preset: 'punch', contrast: 1.12, saturation: 1.1 }));
  assert.equal(looksMatch({ preset: 'punch' }, { preset: 'punch', contrast: 1.12, saturation: 1.1 }), true);
  assert.equal(looksMatch({ preset: 'punch' }, { preset: 'punch', contrast: 1.5, saturation: 1.1 }), false);
});

test('landscape fixture: short grayscale overrides punch, long fade_black inherits, empty look is untreated', () => {
  const short = buildLookState({ documentLooks: landscape, formLook: null, timeUs: 1_000_000, savedRevision: 8, previewRevision: 8 });
  assert.equal(short.segment.id, 'short');
  assert.equal(short.resolved.inherited, false);
  assert.equal(short.filter, 'grayscale(1)');
  assert.equal(short.scope, 'Grayscale');
  assert.equal(short.motionKind, '');
  assert.equal(short.motionLabel, 'Cut');

  const long = buildLookState({ documentLooks: landscape, formLook: null, timeUs: 10_000_000, savedRevision: 8, previewRevision: 8 });
  assert.equal(long.segment.id, 'long');
  assert.equal(long.resolved.inherited, true);
  assert.equal(long.filter, 'contrast(1.120) saturate(1.100)');
  assert.equal(long.scope, 'Punch');
  assert.equal(long.motionLabel, 'Dip 0.50s');

  const plain = buildLookState({ documentLooks: landscape, formLook: null, timeUs: 3_605_000_000, savedRevision: 8, previewRevision: 8 });
  assert.equal(plain.segment.id, 'plain');
  assert.equal(plain.filter, '');
  assert.equal(plain.scope, 'No look');
  assert.equal(resolveLook(landscape.project, plain.segment).inherited, false);

  const overlap = transitionAt(landscape.segments, 4_800_000 + 125_000);
  assert.equal(overlap.kind, 'fade_black');
  assert.equal(overlap.outgoing.id, 'short');
  assert.equal(overlap.incoming.id, 'long');
  assert.equal(overlap.progress, 0.25);
  const during = buildLookState({ documentLooks: landscape, formLook: null, timeUs: 4_800_000 + 125_000, savedRevision: 8, previewRevision: 8 });
  assert.equal(during.activeTransition.outgoing.id, 'short');
  assert.equal(during.activeTransition.incoming.id, landscape.segments[1].id);
});

test('the readout names the saved transition on the clip under the playhead', () => {
  const first = { id: 'a', start_us: 0, end_us: 1_000_000, transition_kind: 'fade', transition_duration_us: 300_000 };
  const second = { id: 'b', start_us: 1_000_000, end_us: 2_000_000, transition_kind: 'fade', transition_duration_us: 400_000 };
  const dip = { id: 'c', start_us: 2_000_000, end_us: 3_000_000, transition_kind: 'fade_black', transition_duration_us: 500_000, transition_out_us: 200_000, transition_in_us: 300_000 };
  const bare = { id: 'd', start_us: 3_000_000, end_us: 4_000_000, transition_kind: 'fade', transition_duration_us: 0 };
  const segments = [first, second, dip, bare];
  assert.equal(transitionSummary(first, segments), 'Fade in 0.30s');
  assert.equal(transitionSummary(second, segments), 'Crossfade 0.40s');
  assert.equal(transitionSummary(dip, segments), 'Dip 0.20s / 0.30s');
  assert.equal(transitionSummary(bare, segments), 'Cut');
  assert.equal(transitionSummary(landscape.segments[1], landscape.segments), 'Dip 0.50s');
  assert.deepEqual(transitionOpacities('fade', 0.4), { outgoing: 1, incoming: 0.4, black: 0 });
  assert.deepEqual(transitionOpacities('fade_black', 0), { outgoing: 1, incoming: 0, black: 0 });
  assert.deepEqual(transitionOpacities('fade_black', 0.25), { outgoing: 0.5, incoming: 0, black: 0.5 });
  assert.deepEqual(transitionOpacities('fade_black', 0.5), { outgoing: 0, incoming: 0, black: 1 });
  assert.deepEqual(transitionOpacities('fade_black', 0.75), { outgoing: 0, incoming: 0.5, black: 0.5 });
  assert.equal(transitionOpacities('wipe', 0.2), null);
  assert.equal(segmentAt(landscape.segments, 4_800_000).id, 'long');
});

test('staleness is the saved document ahead of the on-screen preview', () => {
  assert.equal(previewIsStale({ savedRevision: 8, previewRevision: 8 }), false);
  assert.equal(previewIsStale({ savedRevision: 9, previewRevision: 8 }), true);
  assert.equal(previewIsStale({ savedRevision: 9, previewRevision: 9, frameRevision: 8 }), true);
  assert.equal(previewIsStale({ savedRevision: 9, previewRevision: 9, frameRevision: null }), false);
  assert.equal(captionPreviewIsStale({ savedRevision: 9, captionRevision: 8 }), true);
  assert.equal(captionPreviewIsStale({ savedRevision: 9, captionRevision: null }), false);
});

test('look sliders stay local and a faithful frame waits until the playhead settles', () => {
  const slider = faithfulRequestPlan({ reason: 'input', dirty: true, inFlight: false, key: '8:1000', lastKey: '' });
  assert.equal(slider.start, false);
  assert.equal(slider.reason, 'local-only');
  const unsaved = faithfulRequestPlan({ reason: 'settle', dirty: true, inFlight: false, key: '8:4800000', lastKey: '' });
  assert.equal(unsaved.start, false);
  assert.equal(unsaved.reason, 'unsaved-look');
  const started = [];
  const timers = [];
  const queue = createSettleQueue(450, (fn, ms) => {
    timers.push({ fn, ms });
    return timers.length;
  }, (id) => { timers[id - 1] = null; });
  queue.queue({ key: '8:1000' }, (item) => started.push(item.key));
  queue.queue({ key: '8:2000' }, (item) => started.push(item.key));
  queue.queue({ key: '8:4800000' }, (item) => started.push(item.key));
  assert.equal(started.length, 0);
  assert.equal(timers.filter(Boolean).length, 1);
  assert.equal(timers.filter(Boolean)[0].ms, 450);
  timers.filter(Boolean)[0].fn();
  assert.deepEqual(started, ['8:4800000']);
  assert.equal(faithfulRequestPlan({ reason: 'settle', dirty: false, inFlight: false, key: '8:4800000', lastKey: '8:4800000' }).start, false);
  assert.equal(faithfulRequestPlan({ reason: 'settle', dirty: false, inFlight: true, key: '8:4800000', lastKey: '8:4800000' }).reason, 'in-flight');
  assert.equal(faithfulRequestPlan({ reason: 'settle', dirty: false, inFlight: true, key: '8:9000000', lastKey: '8:4800000' }).start, true);
  queue.cancel();
});

test('project form values and the placeholder transport time', () => {
  const form = {
    querySelector(selector) {
      const name = selector.match(/name="([^"]+)"/)?.[1];
      const values = {
        look_preset: 'punch',
        look_brightness: '0',
        look_contrast: '1.12',
        look_saturation: '1.1',
        look_gamma: '1',
        look_hue: '0',
        look_sharpen: '0',
        look_blur: '0',
        look_vignette: '0',
        look_vibrance: '0',
        look_extra: '',
      };
      if (!name || !(name in values)) return null;
      return { value: values[name] };
    },
  };
  const look = projectLookFromForm(form);
  assert.equal(looksMatch(look, landscape.project), true);
  const parsed = parseLookDocument(JSON.stringify(landscape));
  assert.equal(parsed.segments[1].transition_kind, 'fade_black');
  assert.equal(parseLookDocument('not-json').segments.length, 0);
  assert.equal(playheadUSFromTransport('01:00:00:00 / 01:00:00:00', 30, { placeholder: true }), 0);
  assert.equal(playheadUSFromTransport('00:00:04:00 / 01:00:00:00', 30, { placeholder: false }), 4_000_000);
  assert.equal(scopeLabel({ inherited: true, look: landscape.project }, landscape.project), 'Punch');
});

test('caption sample is local and does not claim to be the burned frame', () => {
  const sample = captionSampleStyle({ color: '#fff', font: 'Anton', animation: 'fade', bold: true, uppercase: true, letterSpacing: 1 });
  assert.equal(sample.animationClass, 'is-fade');
  assert.equal(sample.fontWeight, '700');
  assert.equal(sample.textTransform, 'uppercase');
  assert.match(sample.note, /approximation/i);
  assert.match(sample.note, /after the picture look/i);
});
