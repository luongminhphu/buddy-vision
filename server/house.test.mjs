// The names on the house map in web/house.js: none may cover another.
import assert from 'node:assert/strict';
import test from 'node:test';
globalThis.document = { documentElement: {}, cookie: '' }; // the drawing around it expects a page
const { spread } = await import('./web/house.js');

test('names on the map give way to each other', () => {
  const names = [[100, 50, 60], [150, 60, 80], [205, 72, 90], [95, 90, 50], [160, 100, 54]].map(([x, y, wide]) => ({ x, y, wide, tall: 36 }));
  spread(names);
  for (const [i, a] of names.entries()) for (const b of names.slice(i + 1)) assert.ok(Math.abs(a.x - b.x) > (a.wide + b.wide) / 2 - 4 || Math.abs(a.y - b.y) > 32, JSON.stringify([a, b]));
  const apart = [{ x: 0, y: 0, wide: 50, tall: 30 }, { x: 200, y: 0, wide: 50, tall: 30 }];
  spread(apart);
  assert.deepEqual(apart.map(n => n.x), [0, 200]);
});
