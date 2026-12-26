// Builds one room from photos taken by turning on the spot. A browser gets no depth sensor and, on
// iPhone, no AR, so the shape comes from the phone's tilt when it points at each corner: the lower
// it points, the nearer the corner. The photos are then projected onto the walls and the floor.
import * as T from './vendor/three.js';

const rad = Math.PI / 180, FOV = 66, ARM = 0.3; // usual phone: degrees along the long side; metres from the body to the phone
const TEXEL = 0.008, FAR = 20;

/** Where the phone's rear camera points, from a deviceorientation event. Y is up. */
export function pose({ alpha, beta, gamma }, screenAngle = 0) {
  return new T.Quaternion().setFromEuler(new T.Euler(beta * rad, alpha * rad, -gamma * rad, 'YXZ'))
    .multiply(new T.Quaternion(-Math.SQRT1_2, 0, 0, Math.SQRT1_2))
    .multiply(new T.Quaternion(0, 0, Math.sin(-screenAngle * rad / 2), Math.cos(screenAngle * rad / 2)));
}

export const forward = q => new T.Vector3(0, 0, -1).applyQuaternion(q);

/** The phone moves on a small circle around the person who holds it. */
function eye(q, height, arm) {
  const f = forward(q), flat = Math.hypot(f.x, f.z) || 1;
  return new T.Vector3(f.x / flat * arm, height, f.z / flat * arm);
}

/** The direction from the phone to a point of the room. */
export const toward = (point, q, height, arm = ARM) => point.clone().sub(eye(q, height, arm));

/** Where the middle of the picture meets the floor (level 0) or the ceiling, or null when it points elsewhere. */
export function aim(q, height, level = 0, arm = ARM) {
  const from = eye(q, height, arm), f = forward(q), t = (level - height) / f.y;
  return t > 0 && t * Math.hypot(f.x, f.z) < FAR ? from.addScaledVector(f, t) : null;
}

/** The ceiling height from pointing at the corner straight above a floor corner. */
export function ceilingAt(corner, q, height, arm = ARM) {
  const from = eye(q, height, arm), f = forward(q);
  return height + Math.hypot(corner.x - from.x, corner.z - from.z) / Math.hypot(f.x, f.z) * f.y;
}

/** The shape of the room. Every corner is seen from one spot, so sorting by direction puts them in order. */
export function outline({ height, top, corners }, arm = ARM) {
  const ceiling = ceilingAt(aim(corners[0].q, height, 0, arm), top, height, arm);
  const points = corners.map(c => aim(c.q, height, c.up ? ceiling : 0, arm));
  if (points.includes(null)) return null;
  points.sort((a, b) => Math.atan2(a.z, a.x) - Math.atan2(b.z, b.x));
  const around = points.every((p, i) => { const q = points[(i + 1) % points.length]; return p.x * q.z - q.x * p.z > 0; });
  return around ? { ceiling, points: points.map(p => [p.x, p.z]) } : null; // else the person stood outside it
}

/** The directions to photograph so that the pictures overlap, for a picture of this shape. */
export function targets(width, height, start) {
  const across = 2 * Math.atan(Math.tan(FOV / 2 * rad) * Math.min(1, width / height)) / rad, list = [];
  const row = (pitch, count) => { for (let i = 0; i < count; i++) { const yaw = start + i * 2 * Math.PI / count; list.push(new T.Vector3(Math.sin(yaw) * Math.cos(pitch * rad), Math.sin(pitch * rad), -Math.cos(yaw) * Math.cos(pitch * rad))); } };
  const count = Math.ceil(360 / (across * 0.7));
  row(-28, count); row(22, count); row(-68, 6);
  return list;
}

/** Where a direction shows up in a picture, in halves of its long side from the middle. */
export function onPicture(direction, q, fov = FOV) {
  const p = direction.clone().applyQuaternion(q.clone().conjugate());
  return p.z < 0 ? [p.x / -p.z / Math.tan(fov / 2 * rad), -p.y / -p.z / Math.tan(fov / 2 * rad)] : null;
}

/** Each wall and the floor as a corner, two directions and a size in metres. */
function faces({ ceiling, points }) {
  const xs = points.map(p => p[0]), zs = points.map(p => p[1]), [x, z] = [Math.min(...xs), Math.min(...zs)];
  return [{ at: [x, 0, z], u: [1, 0, 0], v: [0, 0, 1], w: Math.max(...xs) - x, h: Math.max(...zs) - z, floor: true },
    ...points.map(([ax, az], i) => {
      const [bx, bz] = points[(i + 1) % points.length], w = Math.hypot(bx - ax, bz - az);
      return { at: [ax, 0, az], u: [(bx - ax) / w, 0, (bz - az) / w], v: [0, 1, 0], w, h: ceiling };
    })];
}

/** A function that says which pixel of a shot shows a point of the room. It is called millions of times, so it makes no objects. */
function projector(shot, height, arm, fov) {
  const from = eye(shot.q, height, arm), m = new T.Matrix4().makeRotationFromQuaternion(shot.q).elements;
  const { width, height: tall } = shot, scale = Math.max(width, tall) / 2 / Math.tan(fov / 2 * rad), out = [0, 0];
  return (px, py, pz) => {
    const x = px - from.x, y = py - from.y, z = pz - from.z, depth = -(m[8] * x + m[9] * y + m[10] * z);
    if (depth < 0.05) return null;
    out[0] = width / 2 + (m[0] * x + m[1] * y + m[2] * z) / depth * scale;
    out[1] = tall / 2 - (m[4] * x + m[5] * y + m[6] * z) / depth * scale;
    return out[0] >= 0 && out[1] >= 0 && out[0] < width - 1 && out[1] < tall - 1 ? out : null;
  };
}

/** How the pictures compare, two by two, where they show the same points of the room; with `one`, only its pairs. */
function overlaps(shots, room, height, arm, fov, step, one = -1) {
  const n = shots.length, sums = new Float64Array(n * n * 12), project = shots.map(s => projector({ ...s, width: s.small.width, height: s.small.height }, height, arm, fov));
  const seen = [], values = new Float64Array(n * 3);
  for (const { at, u, v, w, h } of faces(room)) for (let a = step / 2; a < w; a += step) for (let b = step / 2; b < h; b += step) {
    seen.length = 0;
    if (one >= 0 && !project[one](at[0] + u[0] * a + v[0] * b, at[1] + v[1] * b, at[2] + u[2] * a + v[2] * b)) continue;
    for (let i = 0; i < n; i++) {
      const p = project[i](at[0] + u[0] * a + v[0] * b, at[1] + v[1] * b, at[2] + u[2] * a + v[2] * b);
      if (!p) continue;
      const { data, width } = shots[i].small, x = p[0] | 0, y = p[1] | 0, fx = p[0] - x, fy = p[1] - y, k = (y * width + x) * 4, d = k + width * 4;
      for (let c = 0; c < 3; c++) values[i * 3 + c] = (data[k + c] * (1 - fx) + data[k + 4 + c] * fx) * (1 - fy) + (data[d + c] * (1 - fx) + data[d + 4 + c] * fx) * fy;
      seen.push(i);
    }
    for (const i of seen) for (const j of seen) if (i < j && (one < 0 || i === one || j === one)) {
      const o = (i * n + j) * 12, p = values[i * 3] + values[i * 3 + 1] + values[i * 3 + 2], q = values[j * 3] + values[j * 3 + 1] + values[j * 3 + 2];
      sums[o]++; sums[o + 1] += p; sums[o + 2] += q; sums[o + 3] += p * p; sums[o + 4] += q * q; sums[o + 5] += p * q;
      for (let c = 0; c < 3; c++) { sums[o + 6 + c] += values[i * 3 + c]; sums[o + 9 + c] += values[j * 3 + c]; }
    }
  }
  return sums;
}

/** 1 when overlapping pictures match perfectly, whatever their brightness. */
function match(sums) {
  let total = 0, weight = 0;
  for (let o = 0; o < sums.length; o += 12) {
    const [n, a, b, aa, bb, ab] = sums.subarray(o, o + 6);
    if (n < 25) continue;
    const spread = Math.sqrt(Math.max(0, aa / n - (a / n) ** 2) * Math.max(0, bb / n - (b / n) ** 2));
    if (spread < 60) continue; // bare walls say nothing
    total += n * (ab / n - a / n * (b / n)) / spread;
    weight += n;
  }
  return weight ? total / weight : 0;
}

/** No browser tells the camera's field of view, and people hold a phone at different distances. The right
 *  values are the ones that make overlapping pictures agree. */
function calibrate(shots, scan) {
  let best = { fov: FOV, arm: ARM, score: -Infinity };
  const attempt = (fov, arm, step) => {
    const room = outline(scan, arm);
    if (!room) return;
    const score = match(overlaps(shots, room, scan.height, arm, fov, step)) - 0.0002 * (fov - FOV) ** 2 - 0.2 * (arm - ARM) ** 2;
    if (score > best.score) best = { fov, arm, score };
  };
  for (let fov = 52; fov <= 84; fov += 2) for (const arm of [0.1, 0.3, 0.5]) attempt(fov, arm, 0.2);
  for (const step of [1, 0.5]) { const { fov, arm } = best; for (const f of [-1, 0, 1]) for (const a of [-1, 0, 1]) attempt(fov + f * step, arm + a * step * 0.1, 0.14); }
  return best;
}

/** Turns each picture by up to about 2 degrees where that makes it fit its neighbours: the sensor drifts a little during a scan. */
function settle(shots, room, height, arm, fov) {
  const axes = [[0, 1, 0], [1, 0, 0], [0, 0, 1]].map(a => new T.Vector3(...a)), turned = shots.map(s => ({ ...s }));
  for (const step of [1, 0.5, 0.25]) for (let i = 0; i < turned.length; i++) {
    const score = () => match(overlaps(turned, room, height, arm, fov, 0.14, i));
    let best = score();
    for (const [n, axis] of axes.entries()) for (const way of [-1, 1]) {
      const { q } = turned[i], bend = new T.Quaternion().setFromAxisAngle(axis, way * step * rad);
      turned[i].q = n ? q.clone().multiply(bend) : bend.multiply(q); // yaw in the room, the rest in the picture
      const next = score();
      if (next > best + 0.0005) { best = next; break; }
      turned[i].q = q;
    }
  }
  return turned;
}

/** One factor for each picture and colour, so that the phone's changing exposure leaves no patches. */
function balance(sums, n) {
  const gain = Array.from({ length: n }, () => [0, 0, 0]);
  for (let round = 0; round < 60; round++) for (let i = 0; i < n; i++) for (let c = 0; c < 3; c++) {
    let total = 0, weight = 200;
    for (let j = 0; j < n; j++) {
      const o = (Math.min(i, j) * n + Math.max(i, j)) * 12, count = sums[o];
      if (i === j || count < 25) continue;
      const mine = sums[o + (i < j ? 6 : 9) + c], other = sums[o + (i < j ? 9 : 6) + c];
      total += count * (gain[j][c] + Math.log((other + count) / (mine + count)));
      weight += count;
    }
    gain[i][c] = total / weight;
  }
  return gain.map(g => g.map(Math.exp));
}

/** Paints the photos onto the room and returns it as a model. Each shot is { q, blob, width, height, small }. */
export async function build(scan, onProgress = () => {}) {
  const { height } = scan, { fov, arm } = calibrate(scan.shots, scan), room = outline(scan, arm);
  if (!room) return null;
  const shots = settle(scan.shots, room, height, arm, fov);
  const gain = balance(overlaps(shots, room, height, arm, fov, 0.14), shots.length);
  const sides = faces(room).map(f => {
    const W = Math.min(2048, Math.ceil(f.w / TEXEL)), H = Math.min(2048, Math.ceil(f.h / TEXEL));
    return { ...f, W, H, sum: new Float32Array(W * H * 4) };
  });
  const canvas = document.createElement('canvas'), pen = canvas.getContext('2d', { willReadFrequently: true });
  for (const [i, shot] of shots.entries()) {
    onProgress(i / shots.length);
    const picture = await createImageBitmap(shot.blob);
    [canvas.width, canvas.height] = [shot.width, shot.height];
    pen.drawImage(picture, 0, 0);
    picture.close();
    const { data } = pen.getImageData(0, 0, shot.width, shot.height), project = projector(shot, height, arm, fov);
    for (const { at, u, v, w, h, W, H, sum } of sides) for (let y = 0; y < H; y++) for (let x = 0; x < W; x++) {
      const a = (x + 0.5) / W * w, b = (y + 0.5) / H * h, p = project(at[0] + u[0] * a + v[0] * b, at[1] + v[1] * b, at[2] + u[2] * a + v[2] * b);
      if (!p) continue;
      // The middle of a picture is sharpest and least affected by small errors, so it counts far more.
      const edge = (1 - Math.abs(p[0] / shot.width * 2 - 1)) * (1 - Math.abs(p[1] / shot.height * 2 - 1)), weight = edge ** 4 + 1e-9;
      const k = ((p[1] | 0) * shot.width + (p[0] | 0)) * 4, o = (y * W + x) * 4;
      for (let c = 0; c < 3; c++) sum[o + c] += data[k + c] * gain[i][c] * weight;
      sum[o + 3] += weight;
    }
  }
  const model = new T.Group();
  for (const side of sides) model.add(new T.Mesh(side.floor ? ground(room, side) : wall(side), new T.MeshBasicMaterial({ map: paint(side) })));
  return { model, room, fov, arm, longest: Math.max(...sides.slice(1).map(s => s.w)) };
}

/** Averages the colours, and fills what no photo shows from what is around it, by way of ever smaller copies. */
function fill(W, H, sum) {
  if (W * H === 1) return sum[3] ? sum.map(v => v / sum[3]) : [200, 200, 200, 1];
  const w = Math.ceil(W / 2), h = Math.ceil(H / 2), small = new Float32Array(w * h * 4);
  let holes = false;
  for (let y = 0; y < H; y++) for (let x = 0; x < W; x++) {
    const o = (y * W + x) * 4, s = ((y >> 1) * w + (x >> 1)) * 4, n = sum[o + 3];
    if (!n) { holes = true; continue; }
    for (let c = 0; c < 4; c++) small[s + c] += sum[o + c] /= n;
  }
  if (holes) {
    const rough = fill(w, h, small);
    for (let y = 0; y < H; y++) for (let x = 0; x < W; x++) {
      const o = (y * W + x) * 4;
      if (!sum[o + 3]) for (let c = 0; c < 4; c++) sum[o + c] = rough[((y >> 1) * w + (x >> 1)) * 4 + c];
    }
  }
  return sum;
}

function paint({ W, H, sum }) {
  const canvas = Object.assign(document.createElement('canvas'), { width: W, height: H }), pen = canvas.getContext('2d'), image = pen.createImageData(W, H);
  image.data.set(fill(W, H, sum));
  for (let o = 3; o < image.data.length; o += 4) image.data[o] = 255;
  pen.putImageData(image, 0, 0);
  const map = new T.CanvasTexture(canvas);
  map.colorSpace = T.SRGBColorSpace;
  map.flipY = false; // rows start at v = 0, the way a GLB stores them
  map.userData.mimeType = 'image/jpeg';
  return map;
}

function shape(positions, uvs, index) {
  const g = new T.BufferGeometry();
  g.setAttribute('position', new T.Float32BufferAttribute(positions, 3));
  g.setAttribute('uv', new T.Float32BufferAttribute(uvs, 2));
  g.setIndex(index);
  return g;
}

const wall = ({ at: [x, , z], u, w, h }) => shape([x, 0, z, x + u[0] * w, 0, z + u[2] * w, x + u[0] * w, h, z + u[2] * w, x, h, z], [0, 0, 1, 0, 1, 1, 0, 1], [0, 1, 2, 0, 2, 3]);

function ground({ points }, { at, w, h }) {
  const flat = points.map(([x, z]) => new T.Vector2(x, z));
  const index = T.ShapeUtils.triangulateShape(flat, []).flatMap(([a, b, c]) => {
    const [p, q, r] = [flat[a], flat[b], flat[c]];
    return (q.x - p.x) * (r.y - p.y) - (q.y - p.y) * (r.x - p.x) > 0 ? [a, c, b] : [a, b, c]; // face up
  });
  return shape(points.flatMap(([x, z]) => [x, 0, z]), points.flatMap(([x, z]) => [(x - at[0]) / w, (z - at[2]) / h]), index);
}
