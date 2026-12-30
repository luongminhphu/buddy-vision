// Reads a QR code from a picture, on the device itself: Safari and Chrome on Windows have no reader that a page can use.
// Written from ISO/IEC 18004 for the labels of cameras.
// shortcut: versions 1 to 10 (up to 57 squares a side, 271 bytes), no kanji, dark on light. A label needs version 3 to 6.

/* ---------- the picture in black and white ---------- */

/** 1 where a point is darker than what is around it, so a shadow over half the label does no harm. */
function darken(grey, w, h, reach) {
  const sums = new Float64Array((w + 1) * (h + 1)), out = new Uint8Array(w * h);
  for (let y = 0; y < h; y++) for (let x = 0, line = 0; x < w; x++) {
    line += grey[y * w + x];
    sums[(y + 1) * (w + 1) + x + 1] = sums[y * (w + 1) + x + 1] + line;
  }
  for (let y = 0; y < h; y++) {
    const top = Math.max(0, y - reach), bottom = Math.min(h, y + reach + 1);
    for (let x = 0; x < w; x++) {
      const left = Math.max(0, x - reach), right = Math.min(w, x + reach + 1);
      const sum = sums[bottom * (w + 1) + right] - sums[top * (w + 1) + right] - sums[bottom * (w + 1) + left] + sums[top * (w + 1) + left];
      out[y * w + x] = grey[y * w + x] * (bottom - top) * (right - left) < sum * .93 ? 1 : 0;
    }
  }
  return out;
}

/* ---------- the three large corner squares ---------- */

/** Dark, light, dark, light, dark as 1:1:3:1:1. Returns the size of one square, or 0. */
function finder(runs) {
  const size = (runs[0] + runs[1] + runs[2] + runs[3] + runs[4]) / 7, slack = size * .6;
  return size >= 1 && Math.abs(runs[0] - size) < slack && Math.abs(runs[1] - size) < slack && Math.abs(runs[2] - 3 * size) < 2.2 * slack && Math.abs(runs[3] - size) < slack && Math.abs(runs[4] - size) < slack ? size : 0;
}

/** Looks from a dark point both ways along one direction. Returns the middle, as steps from the point, and the size. */
function across(bits, w, h, x, y, dx, dy) {
  const runs = [0, 0, 0, 0, 0], at = i => { const px = x + dx * i, py = y + dy * i; return px < 0 || py < 0 || px >= w || py >= h ? -1 : bits[py * w + px]; };
  const walk = (step, from) => {
    let i = from;
    for (const [run, want] of step < 0 ? [[2, 1], [1, 0], [0, 1]] : [[2, 1], [3, 0], [4, 1]]) for (; at(i) === want; i += step) runs[run]++;
    return i;
  };
  walk(-1, -1);
  const up = runs[2];
  walk(1, 0);
  const size = finder(runs);
  return size && { size, middle: (runs[2] - 1) / 2 - up };
}

function corners(bits, w, h) {
  const found = [];
  for (let y = 0; y < h; y += h > 700 ? 2 : 1) {
    const runs = [0, 0, 0, 0, 0];
    let dark = 0;
    for (let x = 0; x <= w; x++) {
      const now = x < w ? bits[y * w + x] : 0;
      if (x < w && now === dark) { runs[4]++; continue; }
      if (dark && finder(runs)) {
        const cx = Math.floor(x - runs[4] - runs[3] - runs[2] / 2), v = across(bits, w, h, cx, y, 0, 1), cy = v && Math.round(y + v.middle), z = v && across(bits, w, h, cx, cy, 1, 0);
        if (z && z.size < v.size * 2 && v.size < z.size * 2) {
          const p = { x: cx + z.middle + .5, y: y + v.middle + .5, size: (v.size + z.size) / 2, seen: 1 }, old = found.find(f => Math.hypot(f.x - p.x, f.y - p.y) < f.size * 2);
          if (old) { for (const k of ['x', 'y', 'size']) old[k] = (old[k] * old.seen + p[k]) / (old.seen + 1); old.seen++; } else found.push(p);
        }
      }
      runs.shift();
      runs.push(1);
      dark = now;
    }
  }
  return found.sort((a, b) => b.seen - a.seen).slice(0, 10);
}

/** Every three that could belong together, the likeliest first, as top left, top right and bottom left. */
function threes(all) {
  const list = [];
  for (let i = 0; i < all.length; i++) for (let j = i + 1; j < all.length; j++) for (let k = j + 1; k < all.length; k++) {
    const p = [all[i], all[j], all[k]], sizes = p.map(c => c.size);
    if (Math.max(...sizes) > 2 * Math.min(...sizes)) continue;
    const far = (a, b) => Math.hypot(a.x - b.x, a.y - b.y), sides = [far(p[1], p[2]), far(p[0], p[2]), far(p[0], p[1])], n = sides.indexOf(Math.max(...sides));
    const corner = p[n], [a, b] = p.filter(c => c !== corner), sa = far(corner, a), sb = far(corner, b);
    const wrong = Math.abs(sides[n] ** 2 / (sa ** 2 + sb ** 2) - 1) + Math.abs(Math.log(sa / sb)) + Math.log(Math.max(...sizes) / Math.min(...sizes));
    if (wrong > 1.2) continue;
    const turned = (a.x - corner.x) * (b.y - corner.y) - (a.y - corner.y) * (b.x - corner.x) > 0;
    list.push({ wrong, tl: corner, tr: turned ? a : b, bl: turned ? b : a });
  }
  return list.sort((a, b) => a.wrong - b.wrong).slice(0, 12);
}

/* ---------- from points in the code to points in the picture ---------- */

/** The perspective that takes four points to four others. */
function perspective(from, to) {
  const m = from.flatMap(([x, y], i) => [[x, y, 1, 0, 0, 0, -x * to[i][0], -y * to[i][0], to[i][0]], [0, 0, 0, x, y, 1, -x * to[i][1], -y * to[i][1], to[i][1]]]);
  for (let c = 0; c < 8; c++) {
    let best = c;
    for (let r = c + 1; r < 8; r++) if (Math.abs(m[r][c]) > Math.abs(m[best][c])) best = r;
    [m[c], m[best]] = [m[best], m[c]];
    if (Math.abs(m[c][c]) < 1e-9) return;
    for (let r = 0; r < 8; r++) if (r !== c) { const f = m[r][c] / m[c][c]; for (let k = c; k < 9; k++) m[r][k] -= f * m[c][k]; }
  }
  const a = m.map((row, i) => row[8] / row[i]);
  return (x, y) => { const z = a[6] * x + a[7] * y + 1; return [(a[0] * x + a[1] * y + a[2]) / z, (a[3] * x + a[4] * y + a[5]) / z]; };
}

/** The small square near the fourth corner, by how well its 5 x 5 pattern fits. */
function smallSquare(bits, w, h, affine, n) {
  let best = { fit: 20 };
  for (let dy = -5; dy <= 5; dy += .5) for (let dx = -5; dx <= 5; dx += .5) {
    let fit = 0;
    for (let r = -2; r <= 2; r++) for (let c = -2; c <= 2; c++) {
      const [x, y] = affine(n - 6.5 + dx + c, n - 6.5 + dy + r), px = Math.floor(x), py = Math.floor(y);
      if (px >= 0 && py >= 0 && px < w && py < h) fit += bits[py * w + px] === (Math.max(Math.abs(r), Math.abs(c)) === 1 ? 0 : 1);
    }
    const off = Math.hypot(dx, dy);
    if (fit > best.fit || fit === best.fit && off < best.off) best = { fit, off, at: affine(n - 6.5 + dx, n - 6.5 + dy) };
  }
  return best.at;
}

function sample(bits, w, h, place, n) {
  const out = new Uint8Array(n * n);
  for (let r = 0; r < n; r++) for (let c = 0; c < n; c++) {
    let dark = 0;
    for (const [dx, dy] of [[0, 0], [-.2, -.2], [.2, -.2], [-.2, .2], [.2, .2]]) {
      const [x, y] = place(c + .5 + dx, r + .5 + dy), px = Math.floor(x), py = Math.floor(y);
      if (!(px >= 0 && py >= 0 && px < w && py < h)) return;
      dark += bits[py * w + px];
    }
    out[r * n + c] = dark > 2 ? 1 : 0;
  }
  return out;
}

/* ---------- from squares to bytes ---------- */

const POWERS = new Uint8Array(510), LOGS = new Uint8Array(256);
for (let i = 0, x = 1; i < 255; i++) { POWERS[i] = POWERS[i + 255] = x; LOGS[x] = i; x = x << 1 ^ (x > 127 ? 0x11d : 0); }
const times = (a, b) => a && b ? POWERS[LOGS[a] + LOGS[b]] : 0, over = (a, b) => a ? POWERS[LOGS[a] + 255 - LOGS[b]] : 0;
const value = (poly, x) => poly.reduceRight((sum, c) => times(sum, x) ^ c, 0); // the lowest power comes first

/** Puts wrong bytes of a block right (Reed-Solomon). Returns false when there are too many. */
function mend(block, spare) {
  const faults = check();
  if (!faults) return true;
  let wrong = [1], before = [1], length = 0, gap = 1, last = 1;
  for (let i = 0; i < spare; i++) { // Berlekamp-Massey finds the polynomial whose roots tell where the faults are
    let d = faults[i];
    for (let k = 1; k <= length; k++) d ^= times(wrong[k] ?? 0, faults[i - k]);
    if (!d) { gap++; continue; }
    const kept = wrong.slice(), f = over(d, last);
    before.forEach((c, k) => { wrong[k + gap] = (wrong[k + gap] ?? 0) ^ times(f, c); });
    for (let k = 0; k < wrong.length; k++) wrong[k] ??= 0;
    if (2 * length > i) { gap++; continue; }
    [length, before, last, gap] = [i + 1 - length, kept, d, 1];
  }
  if (length > spare >> 1) return false;
  const size = Array(spare).fill(0);
  for (let i = 0; i < spare; i++) for (let k = 0; k <= i && k < wrong.length; k++) size[i] ^= times(wrong[k], faults[i - k]);
  const slope = wrong.slice(1).map((c, i) => i & 1 ? 0 : c);
  let found = 0;
  for (let i = 0; i < block.length; i++) {
    const x = POWERS[(255 - i) % 255];
    if (value(wrong, x)) continue;
    const by = value(slope, x);
    if (!by) return false;
    block[block.length - 1 - i] ^= times(POWERS[i % 255], over(value(size, x), by));
    found++;
  }
  return found === length && !check();

  function check() {
    const list = Array.from({ length: spare }, (_, i) => block.reduce((sum, c) => times(sum, POWERS[i]) ^ c, 0));
    return list.some(Boolean) && list;
  }
}

/** For versions 1 to 10 and the levels L, M, Q, H: spare bytes in each block, and the number of blocks. */
const BLOCKS = [[[7, 1], [10, 1], [13, 1], [17, 1]], [[10, 1], [16, 1], [22, 1], [28, 1]], [[15, 1], [26, 1], [18, 2], [22, 2]], [[20, 1], [18, 2], [26, 2], [16, 4]], [[26, 1], [24, 2], [18, 4], [22, 4]],
  [[18, 2], [16, 4], [24, 4], [28, 4]], [[20, 2], [18, 4], [18, 6], [26, 5]], [[24, 2], [22, 4], [22, 6], [26, 6]], [[30, 2], [22, 5], [20, 8], [24, 8]], [[18, 4], [26, 5], [24, 8], [28, 8]]];
const SMALL = [[], [6, 18], [6, 22], [6, 26], [6, 30], [6, 34], [6, 22, 38], [6, 24, 42], [6, 26, 46], [6, 28, 50]]; // where the small squares are
const MASKS = [(r, c) => r + c & 1, r => r & 1, (r, c) => c % 3, (r, c) => (r + c) % 3, (r, c) => (r >> 1) + Math.floor(c / 3) & 1, (r, c) => r * c % 2 + r * c % 3, (r, c) => r * c % 2 + r * c % 3 & 1, (r, c) => (r + c) % 2 + r * c % 3 & 1];
/** The 32 ways to write the level and the mask, each 15 bits long. */
const FORMATS = Array.from({ length: 32 }, (_, data) => {
  let rest = data << 10;
  for (let i = 14; i > 9; i--) if (rest >> i & 1) rest ^= 0x537 << i - 10;
  return (data << 10 | rest) ^ 0x5412;
});

/** Reads the squares of a code, 1 for dark. Returns its text, or undefined. */
export function readSquares(m, n) {
  const version = (n - 17) / 4, at = (r, c) => m[r * n + c];
  let one = 0, two = 0;
  for (let i = 0; i < 15; i++) {
    one = one << 1 | (i < 6 ? at(8, i) : i === 6 ? at(8, 7) : i === 7 ? at(8, 8) : i === 8 ? at(7, 8) : at(14 - i, 8));
    two = two << 1 | (i < 7 ? at(n - 1 - i, 8) : at(8, n - 15 + i));
  }
  const wrong = (a, b) => { let x = a ^ b, sum = 0; for (; x; x &= x - 1) sum++; return sum; };
  const fits = FORMATS.map((f, data) => [Math.min(wrong(f, one), wrong(f, two)), data]).sort((a, b) => a[0] - b[0])[0];
  if (fits[0] > 3) return;
  const [spare, count] = BLOCKS[version - 1][[1, 0, 3, 2][fits[1] >> 3]], mask = MASKS[fits[1] & 7], small = SMALL[version - 1], end = small.at(-1);
  const fixed = (r, c) => r < 9 && c < 9 || r < 9 && c >= n - 8 || r >= n - 8 && c < 9 || r === 6 || c === 6 || version > 6 && (r < 6 && c >= n - 11 || c < 6 && r >= n - 11) ||
    small.some(y => Math.abs(r - y) < 3 && small.some(x => Math.abs(c - x) < 3 && !(x === 6 && y === 6 || x === 6 && y === end || x === end && y === 6)));
  const bytes = [];
  let byte = 0, bits = 0;
  for (let right = n - 1, up = true; right > 0; right -= 2, up = !up) {
    if (right === 6) right--;
    for (let i = 0; i < n; i++) for (const c of [right, right - 1]) {
      const r = up ? n - 1 - i : i;
      if (fixed(r, c)) continue;
      byte = byte << 1 | at(r, c) ^ (mask(r, c) ? 0 : 1);
      if (++bits === 8) { bytes.push(byte); byte = bits = 0; }
    }
  }
  const total = bytes.length - spare * count, short = Math.floor(total / count), long = total % count;
  const blocks = Array.from({ length: count }, () => []);
  let next = 0;
  for (let i = 0; i <= short; i++) blocks.forEach((b, k) => { if (i < short || k >= count - long) b.push(bytes[next++]); });
  for (let i = 0; i < spare; i++) for (const b of blocks) b.push(bytes[next++]);
  if (!blocks.every(b => mend(b, spare))) return;
  return words(blocks.flatMap(b => b.slice(0, -spare)), version);
}

function words(data, version) {
  let at = 0;
  const left = () => data.length * 8 - at, take = n => { let x = 0; for (; n--; at++) x = x << 1 | (data[at >> 3] >> 7 - (at & 7) & 1); return x; };
  const letters = '0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZ $%*+-./:', out = [], put = text => out.push(...new TextEncoder().encode(text));
  while (left() >= 4) {
    const kind = take(4);
    if (!kind) break;
    if (kind === 7) { take(take(1) ? take(1) ? 21 - 2 : 14 : 7); continue; } // which alphabet follows; labels are plain
    if (![1, 2, 4].includes(kind)) return;
    let count = take(kind === 1 ? version < 10 ? 10 : 12 : kind === 2 ? version < 10 ? 9 : 11 : version < 10 ? 8 : 16);
    if (left() < count * { 1: 3.3, 2: 5.5, 4: 8 }[kind]) return;
    if (kind === 4) while (count--) out.push(take(8));
    else if (kind === 1) for (; count > 0; count -= 3) put(String(take([0, 4, 7, 10][Math.min(count, 3)])).padStart(Math.min(count, 3), '0'));
    else for (; count > 0; count -= 2) { const x = take(count > 1 ? 11 : 6); put(count > 1 ? letters[Math.floor(x / 45)] + letters[x % 45] : letters[x]); }
  }
  return new TextDecoder().decode(new Uint8Array(out));
}

/* ---------- all of it ---------- */

/** Finds a code in a picture (ImageData, or anything with its data, width and height) and returns its text, or undefined. */
export function readQR({ data, width: w, height: h }) {
  const grey = new Uint8Array(w * h);
  for (let i = 0; i < grey.length; i++) grey[i] = data[i * 4] * 77 + data[i * 4 + 1] * 150 + data[i * 4 + 2] * 29 >> 8;
  for (const reach of [Math.max(w, h) >> 3, Math.max(w, h) >> 5]) { // a code that fills the picture, then a small one in uneven light
    const bits = darken(grey, w, h, reach);
    for (const { tl, tr, bl } of threes(corners(bits, w, h))) {
      // Sizes were measured along the picture, which is longer than along the code when that is turned.
      const top = Math.hypot(tr.x - tl.x, tr.y - tl.y), side = Math.hypot(bl.x - tl.x, bl.y - tl.y), turned = Math.max(Math.abs(tr.x - tl.x), Math.abs(tr.y - tl.y)) / top;
      const guess = ((top + side) / 2 / ((tl.size + tr.size + bl.size) / 3 * turned) + 7 - 17) / 4;
      for (const version of [Math.round(guess), Math.round(guess) + (guess > Math.round(guess) ? 1 : -1)]) {
        if (version < 1 || version > 10) continue;
        const n = version * 4 + 17, ends = [[3.5, 3.5], [n - 3.5, 3.5], [3.5, n - 3.5]], seen = [tl, tr, bl].map(p => [p.x, p.y]);
        const affine = perspective([...ends, [n - 3.5, n - 3.5]], [...seen, [tr.x + bl.x - tl.x, tr.y + bl.y - tl.y]]);
        if (!affine) continue;
        const small = version > 1 && smallSquare(bits, w, h, affine, n), places = [affine];
        if (small) places.unshift(perspective([...ends, [n - 6.5, n - 6.5]], [...seen, small]));
        for (const place of places) {
          const squares = place && sample(bits, w, h, place, n), text = squares && readSquares(squares, n);
          if (text) return text;
        }
      }
    }
  }
}
