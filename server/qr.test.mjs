// The reader of QR codes, on drawings of real label texts made with another program (segno 1.6).
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { test } from 'node:test';
import { readQR, readSquares } from './web/qr.js';

const codes = JSON.parse(readFileSync(new URL('./testdata/qr.json', import.meta.url)));
const squares = q => Uint8Array.from([...Buffer.from(q.squares, 'base64')].flatMap(b => [...b.toString(2).padStart(8, '0')].map(Number)).slice(0, q.n * q.n));

test('every version, level and kind of text is read, and mended', () => {
  assert.ok(codes.length > 40);
  for (const q of codes) {
    const m = squares(q);
    assert.equal(readSquares(m, q.n), q.text);
    if (q.n > 21) for (let r = q.n - 5; r < q.n - 3; r++) for (let c = q.n - 5; c < q.n - 3; c++) m[r * q.n + c] ^= 1;
    assert.equal(readSquares(m, q.n), q.text, 'with a scratch');
  }
});

/** A photo of a label: turned, tilted, half in shadow, a little blurred and noisy. */
function photo(q, { turn, scale, tilt }) {
  const m = squares(q), side = 600, data = new Uint8ClampedArray(side * side * 4), cos = Math.cos(turn) / scale, sin = Math.sin(turn) / scale;
  let seed = 7;
  const noise = () => (seed = seed * 48271 % 2147483647) / 2147483647 * 24 - 12;
  for (let y = 0; y < side; y++) for (let x = 0; x < side; x++) {
    let light = 0;
    for (const [dx, dy] of [[-.7, 0], [.7, 0], [0, -.7], [0, .7]]) {
      const px = x + dx - side / 2, py = y + dy - side / 2, z = 1 + px * tilt / side, c = (px * cos + py * sin) / z + q.n / 2, r = (py * cos - px * sin) / z + q.n / 2;
      const inside = c >= 0 && r >= 0 && c < q.n && r < q.n;
      light += inside && m[Math.floor(r) * q.n + Math.floor(c)] ? 12 : Math.abs(c - q.n / 2) < q.n / 2 + 4 && Math.abs(r - q.n / 2) < q.n / 2 + 4 ? 55 : 28;
    }
    light = light * (x < side / 2 ? 1 : .55) + noise();
    data.set([light, light, light, 255], (y * side + x) * 4);
  }
  return { data, width: side, height: side };
}

test('labels are read from photos at any angle', () => {
  const q = codes.find(c => c.text.startsWith('{SN:'));
  for (const turn of [0, .3, .8, 1.5, 2.4, 3.6, 5.2]) for (const scale of [4, 9]) assert.equal(readQR(photo(q, { turn, scale, tilt: .2 })), q.text, `turned ${turn}, ${scale} points a square`);
});

test('a picture without a code gives nothing', () => {
  const flat = new Uint8ClampedArray(300 * 300 * 4).fill(200);
  assert.equal(readQR({ data: flat, width: 300, height: 300 }), undefined);
  assert.equal(readQR({ data: flat.map((_, i) => i * 7919 % 251), width: 300, height: 300 }), undefined);
});
