import test from 'node:test';
import assert from 'node:assert/strict';
import {moveStoryShot,storyClock,storyPosition} from './creative-story.js';

test('shot ordering is immutable and bounded',()=>{
  const ids=['A','B','C'];
  assert.deepEqual(moveStoryShot(ids,2,0),['C','A','B']);
  assert.deepEqual(moveStoryShot(ids,0,2),['B','C','A']);
  assert.equal(moveStoryShot(ids,-1,2),ids);
  assert.deepEqual(ids,['A','B','C']);
});

test('time display counts actual downbeats and holds typography at boundaries',()=>{
  const markers=['downbeat','beat','beat','downbeat'].map((kind,n)=>({kind,time_us:n*250000}));
  assert.equal(storyClock(720000,'Bars',30,markers),'1.3');
  assert.equal(storyClock(750000,'Bars',30,markers),'2.1');
  assert.equal(storyClock(750000,'Frames',24,markers),'18f');
  assert.equal(storyClock(60002000,'Timecode',24,[]),'1:00.002');
  assert.equal(storyPosition([{x:1,at_us:0},{x:2,at_us:100}],100).x,2);
});
