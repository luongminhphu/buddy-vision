import { icon } from './icons.js';
import { tr } from './i18n.js';
// The home as a 3D model. Shapes and meaning match HouseScene.swift in the iOS app.
import * as T from './vendor/three.js';

export const ACTIVE_FOR = 45, TRAIL_FOR = 600; // seconds
const rad = Math.PI / 180;

/** Adds a plain rectangular room beside what is already there. */
export function addRoom(map, width, length, height = 2.6) {
  const left = map.surfaces.length ? bounds(map).max.x + 0.1 : 0, cx = left + width / 2;
  const wall = (size, x, z, turned) => ({ kind: 'wall', size: [size, height, 0],
    transform: [...(turned ? [0, 0, -1, 0, 0, 1, 0, 0, 1, 0, 0, 0] : [1, 0, 0, 0, 0, 1, 0, 0, 0, 0, 1, 0]), cx + x, height / 2, z, 1] });
  map.surfaces.push(wall(width, 0, -length / 2), wall(width, 0, length / 2), wall(length, -width / 2, 0, true), wall(length, width / 2, 0, true),
    { kind: 'floor', size: [width, length, 0], transform: [1, 0, 0, 0, 0, 0, -1, 0, 0, 1, 0, 0, cx, 0, 0, 1] });
}

export function bounds(map) {
  const min = new T.Vector3(Infinity, Infinity, Infinity), max = new T.Vector3(-Infinity, -Infinity, -Infinity);
  const add = (x, y, z) => { const p = new T.Vector3(x, y, z); min.min(p); max.max(p); };
  for (const { size, transform: t } of map.surfaces) for (const d of [-0.5, 0.5]) add(t[12] + t[0] * d * size[0], t[13] + t[1] * d * size[0], t[14] + t[2] * d * size[0]);
  for (const s of map.scans ?? []) for (const x of [s.min[0], s.max[0]]) for (const z of [s.min[2], s.max[2]]) {
    const [px, pz] = turned(x, z, s.turn);
    add(s.x + px, s.y + s.min[1], s.z + pz);
    add(s.x + px, s.y + (s.cut || s.max[1]), s.z + pz);
  }
  if (min.x === Infinity) { min.set(-2, 0, -2); max.set(2, 2, 2); }
  return { min, max };
}

const turned = (x, z, degrees) => { const c = Math.cos(degrees * rad), s = Math.sin(degrees * rad); return [x * c + z * s, z * c - x * s]; };

/** The scan a camera stands in: the highest floor below it. */
function scanAt(map, pin) {
  return (map.scans ?? []).filter(s => {
    const [x, z] = turned(pin.x - s.x, pin.z - s.z, -s.turn);
    return s.y <= pin.y && x > s.min[0] - 0.5 && x < s.max[0] + 0.5 && z > s.min[2] - 0.5 && z < s.max[2] + 0.5;
  }).sort((a, b) => b.y - a.y)[0];
}

export class House {
  /** onSelect(cameraId) runs on a click; onPlace(cameraId, x, z) makes the markers draggable; getScan(id) returns the bytes of a scan. */
  constructor(box, { onSelect, onPlace, onTurn, getScan }) {
    Object.assign(this, { box, onSelect, onPlace, onTurn, getScan, labels: new Map(), scans: new Map(), only: 0 });
    this.renderer = new T.WebGLRenderer({ antialias: true, alpha: true });
    this.renderer.setPixelRatio(Math.min(devicePixelRatio, 2));
    this.renderer.domElement.setAttribute('aria-hidden', 'true'); // the labels carry the meaning
    this.renderer.localClippingEnabled = true;
    this.layer = Object.assign(document.createElement('div'), { className: 'labels' });
    this.status = Object.assign(document.createElement('p'), { className: 'scan-status', role: 'status', hidden: true });
    box.append(this.renderer.domElement, this.layer, this.status);
    this.scene = new T.Scene();
    this.root = new T.Group();
    const sun = new T.DirectionalLight(0xffffff, 2.2);
    sun.position.set(4, 10, 6);
    this.models = new T.Group();
    this.scene.add(this.root, this.models, sun, new T.AmbientLight(0xffffff, 1.6));
    this.camera = new T.PerspectiveCamera(26, 1, 0.1, 500);
    this.controls = new T.OrbitControls(this.camera, this.renderer.domElement);
    if (!onPlace) { // on the home screen the page must still scroll over the map
      this.renderer.domElement.style.touchAction = 'pan-y pinch-zoom';
      this.renderer.domElement.addEventListener('wheel', e => { this.controls.enableZoom = e.ctrlKey || e.metaKey; }, { capture: true, passive: true });
    }
    this.controls.maxPolarAngle = Math.PI / 2 - 0.05;
    this.controls.addEventListener('change', () => { if (this.turning) this.turned(true); this.draw(); });
    this.observer = new ResizeObserver(() => this.resize());
    this.observer.observe(box);
    this.drag();
  }

  dispose() {
    this.gone = true;
    for (const id of this.scans.keys()) this.dropScan(id);
    this.observer.disconnect();
    removeEventListener('pointerup', this.up);
    this.controls.dispose();
    this.clear();
    this.renderer.dispose();
    this.renderer.forceContextLoss();
    this.box.replaceChildren();
  }

  resize() {
    const { clientWidth: w, clientHeight: h } = this.box;
    if (!w || !h) return;
    this.renderer.setSize(w, h);
    this.camera.aspect = w / h;
    this.camera.updateProjectionMatrix();
    if (this.map && !this.touched) this.frame();
    this.draw();
  }

  turned(value) { this.touched = value; this.onTurn?.(value); }
  home() { this.frame(); this.turned(false); }

  /** Moves the camera until every corner of the home and every beam is inside the view. */
  frame() {
    const map = this.shown(), { min, max } = bounds(map), points = [], from = new T.Vector3(0.28, 0.8, 0.8).normalize(), target = min.clone().add(max).multiplyScalar(0.5);
    for (const x of [min.x, max.x]) for (const y of map.scans?.length ? [min.y, max.y] : [0, 2.6]) for (const z of [min.z, max.z]) points.push(new T.Vector3(x, y, z));
    for (const p of map.pins) for (const turn of [-0.5, 0, 0.5]) {
      const a = (p.heading - turn * p.view) * rad;
      points.push(new T.Vector3(p.x, p.y + 1, p.z), new T.Vector3(p.x - Math.sin(a) * p.range, scanAt(map, p)?.y ?? 0, p.z - Math.cos(a) * p.range)); // +1 leaves room for the label
    }
    let far = 25;
    for (let i = 0; i < 8; i++) {
      this.camera.position.copy(target).addScaledVector(from, far);
      this.camera.lookAt(target);
      this.camera.updateMatrixWorld();
      const seen = { min: new T.Vector3(9, 9, 9), max: new T.Vector3(-9, -9, -9) };
      for (const p of points) { const q = p.clone().project(this.camera); seen.min.min(q); seen.max.max(q); }
      const half = far * Math.tan(this.camera.fov / 2 * rad), side = new T.Vector3().setFromMatrixColumn(this.camera.matrixWorld, 0), up = new T.Vector3().setFromMatrixColumn(this.camera.matrixWorld, 1);
      target.addScaledVector(side, (seen.min.x + seen.max.x) / 2 * half * this.camera.aspect).addScaledVector(up, (seen.min.y + seen.max.y) / 2 * half);
      far *= Math.max((seen.max.x - seen.min.x) / 2 / 0.92, (seen.max.y - seen.min.y) / 2 / 0.86);
    }
    this.camera.position.copy(target).addScaledVector(from, far);
    this.controls.target.copy(target);
    this.controls.update();
  }

  /** The map, or only the floor that is picked. */
  shown() {
    const scan = this.map.scans?.find(s => s.id === this.only);
    return scan ? { surfaces: [], scans: [scan], pins: this.map.pins.filter(p => scanAt(this.map, p) === scan) } : this.map;
  }

  /** Shows one scan by its id, or everything with 0. */
  show(id) {
    this.only = id;
    if (this.last) this.update(this.last);
    this.frame();
    this.turned(false);
  }

  dropScan(id) {
    const model = this.scans.get(id);
    this.scans.delete(id);
    if (!model?.isObject3D) return;
    this.models.remove(model);
    this.tools.dispose(model);
  }

  async loadScan(id) {
    this.scans.set(id, 'loading');
    this.tell();
    try {
      const [raw, tools] = await Promise.all([this.getScan(id), import('./scan.js')]);
      this.tools = tools;
      const model = await tools.open(raw);
      if (this.gone || !this.scans.has(id)) return tools.dispose(model);
      this.scans.set(id, model);
      this.models.add(model);
      this.placeScans();
    } catch (error) {
      console.error(error);
      if (this.scans.has(id)) this.scans.set(id, 'failed');
    }
    if (this.gone) return;
    this.tell();
    this.draw();
  }

  tell() {
    const all = [...this.scans.values()];
    this.status.textContent = all.includes('loading') ? tr('Đang tải mô hình nhà') : tr('Chưa tải được mô hình nhà. Hãy mở lại trang.');
    this.status.hidden = !all.some(s => typeof s === 'string');
  }

  placeScans() {
    const { scans = [] } = this.shown();
    for (const [id, model] of this.scans) {
      if (!model.isObject3D) continue;
      const s = scans.find(x => x.id === id);
      model.visible = !!s;
      if (!s) continue;
      model.position.set(s.x, s.y, s.z);
      model.rotation.y = s.turn * rad;
      const cut = s.cut ? [new T.Plane(new T.Vector3(0, -1, 0), s.y + s.cut)] : null;
      model.traverse(o => { for (const m of [o.material ?? []].flat()) m.clippingPlanes = cut; });
    }
  }

  clear() {
    this.root.traverse(o => { o.geometry?.dispose(); o.material?.dispose(); });
    this.root.clear();
  }

  update(last) {
    const { names, events, now, selected, lost = [], silent = [], covered = [] } = last, first = !this.map;
    Object.assign(this, { last, map: last.map });
    const map = this.shown(), ids = (this.map.scans ?? []).map(s => s.id);
    for (const id of this.scans.keys()) if (!ids.includes(id)) this.dropScan(id);
    for (const id of ids) if (!this.scans.has(id)) this.loadScan(id);
    this.placeScans();
    const color = name => { this.layer.style.color = `var(${name})`; return new T.Color(getComputedStyle(this.layer).color); };
    const solid = c => new T.MeshStandardMaterial({ color: c, roughness: 0.95 });
    const glass = (c, opacity) => new T.MeshBasicMaterial({ color: c, transparent: true, opacity, side: T.DoubleSide, depthWrite: false });
    this.clear();
    for (const s of map.surfaces) {
      const thin = s.kind === 'wall' ? 0.08 : 0.12;
      const mesh = new T.Mesh(new T.BoxGeometry(...s.size.map(v => Math.max(Math.abs(v), thin))), {
        wall: () => Object.assign(solid(color('--wall')), { transparent: true, opacity: 0.5, depthWrite: false }),
        floor: () => solid(color('--floor')), door: () => solid(color('--door')), opening: () => glass(color('--door'), 0.5),
        window: () => glass(color('--window'), 0.7), object: () => solid(color('--object')),
      }[s.kind]());
      mesh.applyMatrix4(new T.Matrix4().fromArray(s.transform));
      this.root.add(mesh);
    }
    const active = id => !lost.includes(id) && !covered.includes(id) && events.find(e => e.cameraId === id && now - e.at < ACTIVE_FOR);
    for (const pin of map.pins) {
      const hot = active(pin.cameraId), floor = scanAt(map, pin)?.y ?? 0, paint = color(hot ? '--alert' : lost.includes(pin.cameraId) || covered.includes(pin.cameraId) ? '--control' : '--accent'), g = new T.Group();
      g.position.set(pin.x, floor, pin.z);
      g.rotation.y = pin.heading * rad;
      const ball = new T.Mesh(new T.BoxGeometry(1, 1, 1), solid(paint)); // a cube on its corner: the app's diamond
      ball.scale.setScalar(selected === pin.cameraId ? 0.42 : 0.28);
      ball.rotation.set(Math.atan(Math.SQRT1_2), 0, Math.PI / 4, 'XZY');
      ball.position.y = pin.y - floor;
      const pole = new T.Mesh(new T.BoxGeometry(0.03, pin.y - floor, 0.03), glass(paint, 0.5));
      pole.position.y = (pin.y - floor) / 2;
      const beam = new T.Mesh(fan(pin.view, pin.range), glass(paint, hot ? 0.55 : 0.2));
      beam.position.y = 0.08;
      g.add(ball, pole, beam);
      if (hot?.kind === 'person') {
        const person = new T.Mesh(new T.CapsuleGeometry(0.2, 1.2, 6, 16), solid(paint));
        person.position.set(0, 0.8, -pin.range * 0.6);
        g.add(person);
      }
      this.root.add(g);
    }
    this.trail(events, now, color('--alert'));
    this.label(names, active, selected, lost, silent, covered);
    this.layer.style.color = '';
    if (first) this.resize(); else this.draw();
  }

  // Joins the cameras that saw a person one after another: which area, not the exact spot.
  trail(events, now, paint) {
    let last;
    const stops = [];
    for (const e of [...events].sort((a, b) => a.id - b.id)) {
      const pin = this.shown().pins.find(p => p.cameraId === e.cameraId);
      if (e.kind !== 'person' || now - e.at > TRAIL_FOR || !pin || last === e.cameraId) continue;
      last = e.cameraId;
      stops.push(new T.Vector3(pin.x - Math.sin(pin.heading * rad) * pin.range * 0.6, (scanAt(this.map, pin)?.y ?? 0) + 0.15, pin.z - Math.cos(pin.heading * rad) * pin.range * 0.6));
    }
    const path = stops.slice(-4), dot = new T.BoxGeometry(0.15, 0.05, 0.15), ink = new T.MeshBasicMaterial({ color: paint });
    for (let i = 1; i < path.length; i++) {
      const steps = Math.max(1, Math.round(path[i - 1].distanceTo(path[i]) / 0.45));
      for (let n = 0; n <= steps; n++) {
        const step = new T.Mesh(dot, ink);
        step.rotation.y = Math.PI / 4;
        step.position.lerpVectors(path[i - 1], path[i], n / steps);
        this.root.add(step);
      }
    }
  }

  label(names, active, selected, lost, silent, covered) {
    const { pins } = this.shown();
    for (const [id, el] of this.labels) if (!pins.some(p => p.cameraId === id)) { el.remove(); this.labels.delete(id); }
    for (const { cameraId } of pins) {
      let el = this.labels.get(cameraId);
      if (!el) {
        el = Object.assign(document.createElement('button'), { type: 'button' });
        el.addEventListener('click', () => this.onSelect(cameraId));
        this.labels.set(cameraId, el);
        this.layer.append(el);
      }
      const hot = active(cameraId);
      el.className = 'tag' + (hot ? ' hot' : '') + (selected === cameraId ? ' selected' : '') + (lost.includes(cameraId) || covered.includes(cameraId) ? ' lost' : '');
      el.replaceChildren(...covered.includes(cameraId) ? [icon('eye-off')] : lost.includes(cameraId) ? [icon('wifi-off')] : silent.includes(cameraId) ? [icon('bell-off')] : [], names[cameraId] ?? '');
      el.setAttribute('aria-label', (names[cameraId] ?? '') + (hot ? tr(', đang phát hiện') : covered.includes(cameraId) ? tr(', đang che riêng tư') : lost.includes(cameraId) ? tr(', mất kết nối') : silent.includes(cameraId) ? tr(', không báo sự kiện') : ''));
    }
  }

  draw() {
    if (this.queued) return;
    this.queued = requestAnimationFrame(() => {
      this.queued = 0;
      this.renderer.render(this.scene, this.camera);
      const { clientWidth: w, clientHeight: h } = this.box;
      const names = (this.map?.pins ?? []).map(pin => [new T.Vector3(pin.x, pin.y + 0.35, pin.z).project(this.camera), this.labels.get(pin.cameraId)]).filter(([, el]) => el)
        .map(([p, el]) => ({ el, x: (p.x + 1) / 2 * w, y: (1 - p.y) / 2 * h, wide: el.offsetWidth + 4, tall: el.offsetHeight + 12 })); // 44px to press for each
      for (const n of names) if (n.x >= 0 && n.x <= w) n.x = Math.max(Math.min(n.x, w - n.wide / 2), n.wide / 2); // a long name is read whole while its camera is in view
      spread(names);
      for (const { el, x, y } of names) el.style.transform = `translate(-50%, -100%) translate(${x}px, ${y}px)`;
    });
  }

  drag() {
    const el = this.renderer.domElement, ray = new T.Raycaster(), ground = new T.Plane(new T.Vector3(0, 1, 0), 0);
    let held, start;
    const aim = e => {
      const r = el.getBoundingClientRect();
      ray.setFromCamera(new T.Vector2((e.clientX - r.left) / r.width * 2 - 1, 1 - (e.clientY - r.top) / r.height * 2), this.camera);
    };
    const near = () => this.map && this.shown().pins.find(p => ray.ray.distanceToPoint(new T.Vector3(p.x, p.y, p.z)) < 0.45);
    el.addEventListener('pointerdown', e => {
      aim(e);
      start = [e.clientX, e.clientY];
      held = near();
      if (held && this.onPlace) { this.controls.enabled = false; el.setPointerCapture(e.pointerId); this.onSelect(held.cameraId); }
    }, true);
    el.addEventListener('pointermove', e => {
      aim(e);
      el.style.cursor = near() ? 'pointer' : 'grab';
      if (!held || !this.onPlace || !start) return;
      ground.constant = -held.y;
      const hit = ray.ray.intersectPlane(ground, new T.Vector3());
      if (hit) this.onPlace(held.cameraId, hit.x, hit.z);
    });
    addEventListener('pointerup', this.up = e => {
      if (held && !this.onPlace && start && Math.hypot(e.clientX - start[0], e.clientY - start[1]) < 5) this.onSelect(held.cameraId);
      held = start = undefined;
      this.controls.enabled = true;
    });
    this.controls.addEventListener('start', () => { this.turning = true; });
    this.controls.addEventListener('end', () => { this.turning = false; });
  }
}

/** Names that would cover each other each give way a little, the shorter way. */
export function spread(names) {
  for (let pass = 0; pass < 8; pass++) for (const [i, a] of names.entries()) for (const b of names.slice(i + 1)) {
    const x = (a.wide + b.wide) / 2 - Math.abs(a.x - b.x), y = (a.tall + b.tall) / 2 - Math.abs(a.y - b.y);
    if (x <= 0 || y <= 0) continue;
    const way = x < y ? 'x' : 'y', by = Math.min(x, y) / 2 * (a[way] < b[way] ? -1 : 1);
    a[way] += by;
    b[way] -= by;
  }
}

function fan(view, range) {
  const steps = 24, points = [], at = i => { const a = (i / steps - 0.5) * view * rad; return [Math.sin(a) * range, 0, -Math.cos(a) * range]; };
  for (let i = 0; i < steps; i++) points.push(0, 0, 0, ...at(i), ...at(i + 1));
  const g = new T.BufferGeometry();
  g.setAttribute('position', new T.Float32BufferAttribute(points, 3));
  return g;
}
