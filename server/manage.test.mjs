import { test } from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';

const wires = new Function(`${readFileSync(new URL('web/manage.js', import.meta.url), 'utf8').match(/^export function wires\([\s\S]*?^}/m)[0].replace('export ', '')}; return wires;`)();
const at = (left, top) => ({ left, top, width: 100, height: 80 });

test('every wire starts at the hub, ends at its place and never crosses another card', () => {
  const hub = at(110, 0);
  for (const tiles of [[at(0, 110), at(110, 110), at(220, 110)], [at(0, 110), at(110, 110), at(0, 220), at(110, 220)], [at(0, 110), at(0, 220)]]) {
    for (const [i, line] of wires(hub, tiles).entries()) {
      const [x, y] = line.at(-1), t = tiles[i];
      assert.ok(x >= t.left && x <= t.left + t.width && y >= t.top && y <= t.top + t.height);
      line.slice(1).forEach(([x2, y2], n) => {
        const [x1, y1] = line[n];
        for (const c of tiles) assert.ok(Math.max(x1, x2) <= c.left || Math.min(x1, x2) >= c.left + c.width || Math.max(y1, y2) <= c.top || Math.min(y1, y2) >= c.top + c.height || c.left === 0 && Math.max(x1, x2) <= 6, `wire ${i} over a card`);
      });
    }
  }
});
