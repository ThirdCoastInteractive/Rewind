import test from 'node:test';
import assert from 'node:assert/strict';
import {readFileSync} from 'node:fs';
import {operationPaths,clock,rangeFor,barBounds} from './clipping.js';
import {connectionValue} from './agent-connection.js';

test('clipping controls share the registered application operation groups',()=>{
  const catalog=readFileSync(new URL('../../../internal/editorial/catalog.go',import.meta.url),'utf8');
  const paths=Object.fromEntries([...catalog.matchAll(/"([a-z_]+)"\s*:\s*\{\s*"([a-z-]+)"/g)].map(([,name,group])=>[name,group+'/'+name]));
  assert.deepEqual(operationPaths,paths);
});
test('recording selections round once into half-open microsecond intervals',()=>{
  assert.deepEqual(rangeFor('source','0.000001','89.989123'),{video_id:'source',start_us:1,end_us:89989123});
  for(const invalid of [['',4],[-1,1],[3,3],[0,0.0000001],[1,NaN],[10,9]])assert.throws(()=>rangeFor('source',...invalid));
  assert.equal(clock(3601000000),'1:00:01');
  assert.equal(clock(59999999),'00:59');
});
test('coverage lanes are bounded to the recording and preserve repeated spans',()=>{
  assert.deepEqual(barBounds({start_us:1,end_us:2},4),{left:'25%',width:'25%'});
  assert.deepEqual(barBounds({start_us:-1,end_us:3},2),{left:'0%',width:'100%'});
  assert.equal(barBounds({start_us:0,end_us:0},0),null);
});
test('Codex config uses the private endpoint and requires a credential',()=>{
  assert.equal(connectionValue('codex','http://localhost:8080',''),'');
  assert.equal(connectionValue('codex','http://localhost:8181/settings','test-key'),[
    '[mcp_servers.rewind]','url = "http://localhost:8181/mcp"','http_headers = { Authorization = "Bearer test-key" }'
  ].join('\n'));
});
