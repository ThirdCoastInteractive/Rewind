import test from 'node:test';
import assert from 'node:assert/strict';
import { readFile } from 'node:fs/promises';
import vm from 'node:vm';

async function transcriptClass() {
 const source = await readFile(new URL('../video-player.js', import.meta.url), 'utf8');
 const observers = [];
 const list = {dataset: {}, querySelector() {return null;}, addEventListener() {}};
 const panel = {style: {display: 'none'}, querySelector(selector) {return selector === '[data-transcript-list]' ? list : null;}};
 const context = vm.createContext({
  document: {querySelector() {return panel;}}, CSS: {escape(value) {return value;}},
  PageMutationObserver: class {constructor(callback) {this.callback = callback; observers.push(this);} observe(element, options) {this.element = element; this.options = options;}},
 });
 vm.runInContext(source.slice(source.indexOf('class TranscriptManager {'), source.indexOf('class ClipManager {')) + '\nglobalThis.TranscriptManager = TranscriptManager;', context);
 const player = {videoID: 'kino', video: {currentTime: 14032, hasAttribute() {return false;}, addEventListener() {}}};
 return {manager: new context.TranscriptManager(player), panel, observers};
}

test('hidden transcript playback does not request pages or scan and scroll cue rows', async () => {
 const {manager} = await transcriptClass();
 manager.followPlayhead = () => assert.fail('hidden playback followed the transcript');
 manager.cueElements = {filter() {assert.fail('hidden cue list was scanned');}};
 manager.onTimeUpdate();
});

test('scroll debounce cannot start a transcript request after its tab is hidden', async () => {
 const {manager} = await transcriptClass();
 manager.loadTranscriptPage = () => assert.fail('hidden transcript fetched a page');
 manager.followPlayhead();
});

test('revealing a paused transcript immediately resynchronizes playback', async () => {
 const {manager, panel, observers} = await transcriptClass();
 const reveal = observers.find(observer => observer.element === panel);
 assert.ok(reveal);
 assert.equal(reveal.options.attributes, true);
 assert.deepEqual([...reveal.options.attributeFilter], ['style']);
 let synced = 0;
 manager.onTimeUpdate = () => synced++;
 panel.style.display = '';
 reveal.callback();
 assert.equal(synced, 1);
});
