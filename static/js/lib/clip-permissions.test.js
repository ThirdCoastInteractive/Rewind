import test from 'node:test';
import assert from 'node:assert/strict';
import {readFile} from 'node:fs/promises';
import vm from 'node:vm';
test('shared selected clips cannot enter editing, dirty timing, split, or schedule autosave',async()=>{
 const source=(await readFile(new URL('./clip-editing.js',import.meta.url),'utf8')).replace(/^import .*;\r?\n/gm,'').replace('export const ClipEditingMixin','const ClipEditingMixin');
 let scheduled=0;
 const mixin=vm.runInNewContext(source+'\nClipEditingMixin',{window:{__dsAPI:{getPath:()=>true}},document:{querySelector:()=>null},pageTimeout:()=>scheduled++,clearTimeout(){},console});
 const editor=Object.assign({selectedClipId:'shared',editMode:false,pendingClipTiming:false},mixin);
 editor.enterEditMode();editor.markPendingClipTiming();editor.splitClipAtPlayhead();editor.scheduleAutoSave();
 assert.equal(editor.editMode,false);assert.equal(editor.pendingClipTiming,false);assert.equal(scheduled,0);
});
