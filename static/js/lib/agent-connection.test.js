import test from 'node:test';
import assert from 'node:assert/strict';
import {connectionValue} from './agent-connection.js';

test('Rewind uses the browser address including custom ports, without page or query data', () => {
  assert.equal(connectionValue('address','http://localhost:8088/settings?section=connections#connect-agent','rw_test'), 'http://localhost:8088/mcp');
  assert.equal(connectionValue('address','https://archive.example'), 'https://archive.example/mcp');
});

test('Rewind copies a raw bearer token or a complete configuration only when a token is available', () => {
  assert.equal(connectionValue('token','http://localhost:8080','rw_test'),'rw_test');
  assert.equal(connectionValue('config','http://localhost:8080',''),'');
  assert.equal(connectionValue('other','http://localhost:8080','rw_test'),'');
  assert.deepEqual(JSON.parse(connectionValue('config','http://localhost:8088','rw_test')), {
    mcpServers: {rewind:{url:'http://localhost:8088/mcp', headers:{Authorization:'Bearer rw_test'}}}
  });
});
