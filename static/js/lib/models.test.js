import test from 'node:test';
import assert from 'node:assert/strict';
import {size,percent,catalogFilter,pickerChoices,safeSource,requestJSON} from './models.js';

const catalog=[
  {id:'gguf:first',runtime:'gguf',name:'Large',variant:'Q4',roles:['assistant','writing']},
  {id:'small',runtime:'ollama',name:'Small',roles:['assistant']},
];
test('picker only suggests compatible choices for the requested task, keeping the saved default separate',()=>{
  const data={catalog:[catalog[1],catalog[0],{id:'bad',compatibility:'unsupported',roles:['assistant']}],
    assignments:{assistant:'small'},recommendations:[{role:'context',model:'small'},{role:'assistant',model:'gguf:first'}]};
  assert.deepEqual(pickerChoices(data,'assistant'),{current:'small',suggested:'gguf:first',choices:catalog});
  assert.deepEqual(pickerChoices(data,'transcription').choices,[]);
  assert.equal(pickerChoices({...data,preferences:{quality:'manual'}},'assistant').choices[0].id,'small');
  assert.equal(data.catalog[0].id,'small');
});
test('model filters match selected roles, quantization and runtime together',()=>{
  assert.deepEqual(catalogFilter(catalog,' q4 ','writing','gguf'),[catalog[0]]);
  assert.deepEqual(catalogFilter(catalog,'small','writing','ollama'),[]);
  assert.deepEqual(catalogFilter(catalog,'','assistant',''),catalog);
});
test('indeterminate downloads and missing resources stay unknown',()=>{
  assert.equal(size(), 'Unknown');
  assert.equal(size(2**30), '1 GiB');
  assert.equal(percent(1,0),null);
  assert.equal(percent(-2,9),null);
  assert.equal(percent(12,10),100);
  assert.equal(percent(1,4),25);
});
test('only web source links without credentials are active',()=>{
  for(const value of ['javascript:alert(1)','file:///home/test','https://test:sensitive@example.com','not a URL'])assert.equal(safeSource(value),null);
  assert.equal(safeSource('https://example.org/repo'),'https://example.org/repo');
});
test('HTTP failures reach the user with the actionable server message',async t=>{
  t.mock.method(globalThis,'fetch',async()=>Response.json({error:'Insufficient disk space'},{status:409}));
  await assert.rejects(requestJSON('/api/v1/models'),/Insufficient disk space/);
});
