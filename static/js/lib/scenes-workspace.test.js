import test from 'node:test';
import assert from 'node:assert/strict';
import {sceneQueryURL} from './scenes-workspace.js';

test('scene query URL preserves unrelated state and replaces reference search',()=>{
 const result=sceneQueryURL('http://localhost/visual?reference_id=old&video_id=fixture&section=reference&msg=old','red guitar & stage','channel','creator');
 const url=new URL(result,'http://localhost');
 assert.equal(url.searchParams.get('q'),'red guitar & stage');
 assert.equal(url.searchParams.get('channel_id'),'channel');
 assert.equal(url.searchParams.get('creator_id'),'creator');
 assert.equal(url.searchParams.get('video_id'),'fixture');
 assert.equal(url.searchParams.get('section'),'search');
 assert.equal(url.searchParams.has('reference_id'),false);
 assert.equal(url.searchParams.has('msg'),false);
});

test('clearing scene filters removes them instead of retaining stale URL values',()=>{
 const url=new URL(sceneQueryURL('http://localhost/visual?q=old&channel_id=old&creator_id=old','new','',''),'http://localhost');
 assert.equal(url.searchParams.has('channel_id'),false);
 assert.equal(url.searchParams.has('creator_id'),false);
});
