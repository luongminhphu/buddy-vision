import { test } from 'node:test';
import assert from 'node:assert/strict';

globalThis.document = { cookie: '', documentElement: {} };
const { offered, sort, turns } = await import('./web/things.js');
const of = (id, measures) => ({ id, kind: 'device', measures });

test('a flow for leaks and smoke together keeps both, whichever comes first', () => {
  const door = of(1, 'contact'), leak = of(2, 'leak'), smoke = of(3, 'smoke');
  assert.deepEqual(offered([door, leak, smoke], sort(leak), [2, 3]), [leak, smoke]);
  assert.deepEqual(offered([door, leak, smoke], sort(leak), []), [leak]);
  assert.equal(new Map(turns(leak, smoke)).get('high'), 'báo có');
  assert.equal(new Map(turns(leak, of(4, 'leak'))).get('high'), 'báo rò nước');
});
