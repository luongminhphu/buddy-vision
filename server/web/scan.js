// Turns a scan made with a phone into a model that stands straight on the map and loads quickly.
import * as T from './vendor/three.js';
import { GLTFLoader, GLTFExporter } from './vendor/gltf.js';

/** Opens a GLB. Photos already hold the light of the room, so nothing is lit again, and only the
 *  inside of each surface is drawn: from above, the ceiling and the nearest walls disappear. */
export async function open(raw) {
  const { scene } = await new GLTFLoader().parseAsync(raw, '');
  for (const mesh of meshes(scene)) {
    const old = [mesh.material].flat(), paint = old.map(m => new T.MeshBasicMaterial({ map: m.map, color: m.color, vertexColors: m.vertexColors, alphaTest: m.alphaTest, side: T.FrontSide }));
    mesh.material = Array.isArray(mesh.material) ? paint : paint[0];
    old.forEach(m => m.dispose());
  }
  return scene;
}

export function meshes(root) {
  const list = [];
  root.traverse(o => { if (o.isMesh) list.push(o); });
  return list;
}

export function dispose(root) {
  for (const { geometry, material } of meshes(root)) {
    geometry.dispose();
    for (const m of [material].flat()) { m.map?.dispose(); m.map?.source.data?.close?.(); m.dispose(); }
  }
}

/** Puts the floor at height 0 and the middle at 0, with most walls along the axes. */
export function straighten(root) {
  const a = new T.Vector3(), b = new T.Vector3(), c = new T.Vector3(), n = new T.Vector3(), floors = new Map();
  let cos = 0, sin = 0;
  root.updateMatrixWorld(true);
  for (const mesh of meshes(root)) {
    const { index, attributes: { position } } = mesh.geometry, count = index?.count ?? position.count;
    const at = (v, i) => v.fromBufferAttribute(position, index ? index.getX(i) : i).applyMatrix4(mesh.matrixWorld);
    for (let i = 0; i + 2 < count; i += 3) {
      at(a, i); at(b, i + 1); at(c, i + 2);
      n.crossVectors(b.sub(a), c.sub(a));
      const area = n.length() / 2;
      if (!area) continue;
      n.divideScalar(area * 2);
      if (n.y > 0.9) { const y = Math.round(a.y * 20); floors.set(y, (floors.get(y) ?? 0) + area); }
      if (Math.abs(n.y) < 0.2) { const turn = 4 * Math.atan2(n.z, n.x); cos += area * Math.cos(turn); sin += area * Math.sin(turn); }
    }
  }
  const group = new T.Group();
  group.add(root);
  group.rotation.y = Math.atan2(sin, cos) / 4;
  let { min, max } = box(group);
  // The lowest large flat area is the floor: tables lie above it and stray points below.
  const large = Math.max(...floors.values()) * 0.3, floor = Math.min(...[...floors].filter(([, area]) => area >= large).map(([y]) => y / 20));
  group.position.set(-(min.x + max.x) / 2, -(Number.isFinite(floor) ? floor : min.y), -(min.z + max.z) / 2);
  ({ min, max } = box(group));
  return { model: group, min: min.toArray(), max: max.toArray() };
}

/** The size of a model without the few points that a scan catches far away, through a window or in a mirror. */
function box(root) {
  const axes = [[], [], []], p = new T.Vector3();
  root.updateMatrixWorld(true);
  const all = meshes(root), step = Math.ceil(all.reduce((sum, m) => sum + m.geometry.attributes.position.count, 0) / 200000);
  for (const mesh of all) for (let i = 0; i < mesh.geometry.attributes.position.count; i += step) {
    p.fromBufferAttribute(mesh.geometry.attributes.position, i).applyMatrix4(mesh.matrixWorld);
    axes[0].push(p.x); axes[1].push(p.y); axes[2].push(p.z);
  }
  if (!axes[0].length) throw new Error('empty model');
  const sorted = axes.map(v => Float64Array.from(v).sort()), at = part => new T.Vector3(...sorted.map(v => v[Math.round((v.length - 1) * part)]));
  return { min: at(0.005), max: at(0.995) };
}

/** Writes a model as a small GLB: no normals, since nothing is lit, and no picture wider than 2048. */
export async function pack(model) {
  for (const { geometry } of meshes(model)) for (const name of Object.keys(geometry.attributes)) if (!['position', 'uv', 'color'].includes(name)) geometry.deleteAttribute(name);
  return new GLTFExporter().parseAsync(model, { binary: true, maxTextureSize: 2048 });
}
