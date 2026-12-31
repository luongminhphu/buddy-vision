import { test } from 'node:test';
import assert from 'node:assert/strict';

globalThis.document = { cookie: '', documentElement: {} };
const { offered, sort, stickActions, turns } = await import('./web/things.js');
const of = (id, measures) => ({ id, kind: 'device', measures });

test('a flow for leaks and smoke together keeps both, whichever comes first', () => {
  const door = of(1, 'contact'), leak = of(2, 'leak'), smoke = of(3, 'smoke');
  assert.deepEqual(offered([door, leak, smoke], sort(leak), [2, 3]), [leak, smoke]);
  assert.deepEqual(offered([door, leak, smoke], sort(leak), []), [leak]);
  assert.equal(new Map(turns(leak, smoke)).get('high'), 'báo có');
  assert.equal(new Map(turns(leak, of(4, 'leak'))).get('high'), 'báo rò nước');
});

test('a warning about the Zigbee stick keeps the way to pair', () => {
  assert.deepEqual(stickActions({ phase: 'running' }, 0), ['pair']);
  assert.deepEqual(stickActions({ phase: 'running', warning: 'x' }, 0), ['retry', 'pair']);
  assert.deepEqual(stickActions({ phase: 'running', warning: 'x' }, 9), ['retry']); // already pairing
  assert.deepEqual(stickActions({ phase: 'failed' }, 0), ['retry']);
  assert.deepEqual(stickActions({ phase: 'running', warning: 'x', full: true }, 0), ['pair']); // trying again frees no room
  assert.deepEqual(stickActions({ phase: 'running', warning: 'x', full: true, counter: true }, 0), ['retry', 'pair']);
  assert.deepEqual(stickActions({ phase: 'gone' }, 0), []);
});
