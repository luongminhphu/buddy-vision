import { test } from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';

const code = readFileSync(new URL('web/manage.js', import.meta.url), 'utf8');
const around = new Function(`${code.match(/^export function around\([\s\S]*?^}/m)[0].replace('export ', '')}; return around;`)();
const pictureOf = new Function(`${code.match(/^const PLACES = .*$/m)[0]} ${code.match(/^export const pictureOf = .*$/m)[0].replace('export ', '')} return pictureOf;`)();

test('no spoke touches another one, the hub or the edge', () => {
  for (const [width, height] of [[328, 416], [358, 560], [720, 500], [1100, 416], [1100, 640]]) for (let count = 1; count <= 30; count++) {
    const star = around(count, width, height), all = [...star.spots.map(s => ({ ...s, size: star.size })), { x: star.x, y: star.y, size: star.hub }];
    for (const [i, a] of all.entries()) {
      assert.ok(a.x >= a.size / 2 && a.x <= width - a.size / 2 && a.y >= a.size / 2 && a.y <= height - a.size / 2, `${count} in ${width}: ${i} over the edge`);
      for (const b of all.slice(i + 1)) assert.ok(Math.hypot(a.x - b.x, a.y - b.y) >= (a.size + b.size) / 2, `${count} in ${width}: two touch`);
    }
  }
});

test('the picture follows from the name', () => {
  for (const [name, picture] of [['Kho Đồng Nai', 'warehouse'], ['Nhà máy Bình Dương', 'factory'], ['Văn phòng Quận 3', 'building-2'], ['Nhà ba mẹ', 'house'], ['Khoa', 'house']]) assert.equal(pictureOf(name), picture);
});
