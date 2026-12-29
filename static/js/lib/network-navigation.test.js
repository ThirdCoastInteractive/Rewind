import test from 'node:test';
import assert from 'node:assert/strict';
import { networkURL } from './network-navigation.js';
test('Network canonical URLs preserve hanging and normalize group plus transport state',()=>{
 assert.equal(networkURL('/network?hanging=1&bundle=BAD&results=1&datastar=secret'),'/network?hanging=1');
 assert.equal(networkURL('/network?bundle=ABCDEFAB-1234-5678-9123-ABCDEFABCDEF&hanging=1'),'/network?bundle=abcdefab-1234-5678-9123-abcdefabcdef&hanging=1');
 assert.equal(networkURL('/network',true),'/network?results=1');
});