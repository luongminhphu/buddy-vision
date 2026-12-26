import { House, ACTIVE_FOR, addRoom, bounds } from './house.js';
import { icon } from './icons.js';

/* ---------- small helpers ---------- */

function h(tag, props = {}, ...children) {
  const el = document.createElement(tag);
  for (const [key, value] of Object.entries(props)) {
    if (value === undefined || value === false) continue;
    if (key.startsWith('on')) el.addEventListener(key.slice(2), value);
    else if (key in el && key !== 'list' && key !== 'form') el[key] = value;
    else el.setAttribute(key, value === true ? '' : value);
  }
  el.append(...children.flat(Infinity).filter(c => c !== undefined && c !== null && c !== false));
  return el;
}

const button = (name, text, onclick, props = {}) => h('button', { type: 'button', onclick, ...props }, name && icon(name), text && h('span', {}, text));
const iconButton = (name, label, onclick, props = {}) => button(name, '', onclick, { 'aria-label': label, title: label, className: 'plain square', ...props });
const field = (label, control, hint) => h('label', { className: 'field' }, h('span', {}, label), control, hint && h('small', {}, hint));
const select = (options, value, onchange, props = {}) => {
  const el = h('select', { onchange: () => onchange(el.value), ...props }, options.map(([v, text]) => h('option', { value: v }, text)));
  el.value = value;
  return el;
};
const empty = (name, title, text, ...actions) => h('div', { className: 'empty' }, icon(name), h('h2', {}, title), text && h('p', {}, text), h('div', { className: 'row' }, actions));

class Refused extends Error {}

async function api(method, path, body) {
  let response;
  try {
    response = await fetch(path, { method, headers: body && { 'Content-Type': 'application/json' }, body: body && JSON.stringify(body) });
  } catch {
    throw new Refused('Không kết nối được tới máy chủ. Hãy kiểm tra mạng.');
  }
  if (response.ok) return response.headers.get('Content-Type')?.includes('json') ? response.json() : response;
  const error = await response.json().catch(() => ({ message: 'Máy chủ không trả lời đúng. Hãy thử lại sau.' }));
  if (error.code === 'signed_out' && state.user) { state.user = null; start(); }
  throw new Refused(error.message);
}

const toastEl = document.getElementById('toast');
let toastTimer;
function toast(text, failed) {
  const el = toastEl;
  ([...document.querySelectorAll('dialog[open]')].at(-1) ?? document.body).append(el); // an open dialog covers everything outside it
  el.setAttribute('role', failed ? 'alert' : 'status');
  el.textContent = text;
  el.className = failed ? 'show failed' : 'show';
  clearTimeout(toastTimer);
  toastTimer = setTimeout(() => { el.className = ''; }, failed ? 8000 : 3500);
}

/** Runs work for a control: it is off while busy, and a failure is told, never swallowed. */
async function run(control, work, done) {
  if (control) { control.disabled = true; control.setAttribute('aria-busy', 'true'); }
  try {
    const value = await work();
    if (done) toast(done);
    return value;
  } catch (error) {
    if (!(error instanceof Refused)) console.error(error);
    toast(error instanceof Refused ? error.message : 'Trang gặp lỗi. Hãy tải lại.', true);
  } finally {
    if (control) { control.disabled = false; control.removeAttribute('aria-busy'); }
  }
}

/** With { guarded } the person is asked before typed changes are thrown away; a function says if there are any. */
function dialog(title, content, onclose, { guarded } = {}) {
  let dirty = false;
  const leave = async e => {
    e.preventDefault();
    if (!(typeof guarded === 'function' ? guarded() : dirty) || await confirm('Bỏ các thay đổi chưa lưu?', 'Bỏ thay đổi')) el.close();
  };
  const el = h('dialog', { 'aria-label': title, oncancel: leave, oninput: () => { dirty = !!guarded; }, onclose: e => {
    if (e.target !== el) return;
    if (el.contains(toastEl)) document.body.append(toastEl);
    el.remove();
    onclose?.();
  } }, h('header', {}, h('h2', {}, title), iconButton('x', 'Đóng', leave)), content);
  document.body.append(el);
  el.showModal();
  return el;
}

const confirm = (question, action) => new Promise(resolve => {
  const el = dialog(question, h('div', { className: 'row end' }, button('', 'Huỷ', () => el.close()),
    button('', action, () => { resolve(true); el.close(); }, { className: 'danger' })), () => resolve(false));
});

const clock = seconds => new Date(seconds * 1000).toLocaleTimeString('vi-VN', { hour: '2-digit', minute: '2-digit' });
const when = seconds => new Date(seconds * 1000).toDateString() === new Date().toDateString() ? `lúc ${clock(seconds)}` : `${clock(seconds)}, ${new Date(seconds * 1000).toLocaleDateString('vi-VN', { weekday: 'short', day: 'numeric', month: 'numeric' })}`;
/** Rebuilds a part only when what it shows has changed, so focus and screen readers are left alone. */
const refresh = (el, data, build) => {
  const key = JSON.stringify(data);
  if (el.dataset.key === key) return;
  el.dataset.key = key;
  el.replaceChildren(...[build()].flat(Infinity).filter(Boolean));
};
const day = seconds => new Date(seconds * 1000).toLocaleDateString('vi-VN', { weekday: 'long', day: 'numeric', month: 'long' });
const now = () => Date.now() / 1000;
/* ---------- state ---------- */

const KINDS = {
  person: ['Có người', 'footprints'], vehicle: ['Có xe', 'car'], pet: ['Có thú cưng', 'paw-print'], face: ['Có khuôn mặt', 'scan-face'],
  line: ['Vượt hàng rào ảo', 'fence'], intrusion: ['Xâm nhập vùng', 'shield-alert'], tamper: ['Camera bị che hoặc xoay', 'triangle-alert'], motion: ['Có chuyển động', 'activity'],
};
const kind = k => KINDS[k] ?? KINDS.motion;
const ROLES = { viewer: ['Người xem', 'Xem camera, sự kiện và nhận việc khi có cảnh báo'], operator: ['Người vận hành', 'Xem, quay camera và chỉnh hình ảnh'], admin: ['Quản trị viên', 'Toàn quyền, gồm camera và người dùng'] };
const SCREENS = { home: ['Nhà', 'house'], cameras: ['Camera', 'cctv'], events: ['Sự kiện', 'bell'] };
const SECTIONS = { map: ['Bản đồ nhà', 'box'], assistant: ['Trợ lý Nhà', 'sparkles'], cameras: ['Camera', 'cctv'], events: ['Vừa xảy ra', 'bell'] };
const WATCHES = {
  door: ['Cửa, cổng', 'door-open'], shutter: ['Cửa cuốn', 'warehouse'], light: ['Đèn', 'lightbulb'], delivery: ['Giao hàng', 'package'], person: ['Có người', 'person-standing'], route: ['Đi từ camera này sang camera khác', 'footprints'],
};
const ACCENTS = { blue: 'Xanh lam', green: 'Xanh lục', purple: 'Tím', pink: 'Hồng', graphite: 'Than chì' };
const INITIAL = { home: Object.keys(SECTIONS), tabs: Object.keys(SCREENS), hidden: [], cameras: [], tile: 'large', theme: 'system', accent: 'blue' };

/** The person's own logo, or the app's. */
const logo = (size, own = state.layout.logo) => h('img', { className: 'logo', src: own ? `data:image/png;base64,${own}` : 'icon.png', alt: '', width: size, height: size });

const state = { user: null, layout: INITIAL, cameras: [], events: [], questions: { enabled: false, questions: [] }, map: { surfaces: [], pins: [] }, alerts: [], updated: 0, offline: false };
const app = document.getElementById('app');
const can = role => ['viewer', 'operator', 'admin'].indexOf(state.user?.role) >= ['viewer', 'operator', 'admin'].indexOf(role);
const shown = (area, name) => !state.layout.hidden.includes(`${area}:${name}`);
const tabs = () => state.layout.tabs.filter(t => shown('tab', t));
const sortedCameras = () => {
  const place = id => { const i = state.layout.cameras.indexOf(id); return i < 0 ? Infinity : i; };
  return [...state.cameras].sort((a, b) => place(a.id) - place(b.id) || 0);
};
const standing = () => state.alerts.filter(a => !a.endedAt);
const plain = text => text.normalize('NFD').replace(/\p{M}/gu, '').replace(/đ/gi, 'd').toLowerCase(); // typing without accents still finds a name
const narrow = matchMedia('(max-width: 1180px)');
const activeEvent = id => state.events.find(e => (!id || e.cameraId === id) && !lost(e.cameraId) && now() - e.at < ACTIVE_FOR);

function applyLook() {
  const { theme, accent } = state.layout;
  document.documentElement.dataset.accent = accent;
  if (theme === 'system') delete document.documentElement.dataset.theme; else document.documentElement.dataset.theme = theme;
}

async function arrange(change) {
  const before = state.layout, next = structuredClone(before);
  change(next);
  state.layout = next;
  applyLook();
  drawNav();
  const saved = await run(null, () => api('PUT', '/api/layout', next));
  if (!saved) { state.layout = before; applyLook(); drawNav(); }
}

async function loadAll() {
  [state.layout, state.cameras, state.map] = await Promise.all([api('GET', '/api/layout'), api('GET', '/api/cameras'), api('GET', '/api/map')]);
  applyLook();
  await poll();
}

async function poll() {
  try {
    [state.cameras, state.events, state.questions, state.alerts] = await Promise.all([api('GET', '/api/cameras'), api('GET', '/api/events'), api('GET', '/api/questions'), api('GET', '/api/alerts')]);
    state.updated = now();
    state.offline = false;
  } catch { state.offline = true; } // shown on every screen; the next try is seconds away
  const waiting = standing().filter(a => !a.takenBy).length, badge = nav?.querySelector('.count');
  document.title = (waiting ? `(${waiting}) ` : '') + 'Buddy Vision';
  if (badge) { badge.hidden = !waiting; badge.textContent = waiting; badge.setAttribute('aria-label', `${waiting} việc cần xem`); }
  document.getElementById('offline').hidden = !state.offline;
}

/* ---------- frame and routing ---------- */

let view = {}, nav, main;

function drawNav() {
  if (!nav) return;
  const here = location.hash.split('/')[1] || tabs()[0];
  const waiting = standing().filter(a => !a.takenBy).length;
  const link = (id, [text, name]) => h('a', { href: `#/${id}`, 'aria-current': (here === id || id === 'cameras' && here === 'camera') ? 'page' : undefined }, icon(name), h('span', {}, text), id === tabs()[0] && h('b', { className: 'count', hidden: !waiting, 'aria-label': `${waiting} việc cần xem` }, waiting));
  nav.replaceChildren(h('a', { href: '#/', className: 'brand' }, logo(36), h('span', {}, 'Buddy Vision')),
    ...tabs().map(t => link(t, SCREENS[t])), h('div', { className: 'gap' }), link('settings', ['Cài đặt', 'settings']));
}

async function start() {
  view.leave?.();
  view = {};
  nav = null;
  try { state.user = (await api('GET', '/api/session')).user; } catch { return login(); }
  nav = h('nav', { 'aria-label': 'Chính' });
  main = h('main', { id: 'main', tabIndex: -1 }, h('p', { className: 'loading' }, 'Đang tải nhà của bạn'));
  app.replaceChildren(h('a', { className: 'skip', href: '#main', onclick: e => { e.preventDefault(); main.focus(); } }, 'Tới nội dung chính'), nav, main,
    h('p', { id: 'offline', role: 'status', hidden: true }, icon('wifi-off'), 'Mất kết nối tới máy chủ. Đang thử lại.'));
  try { await loadAll(); } catch (error) {
    return main.replaceChildren(empty('wifi-off', 'Chưa tải được dữ liệu', error.message, button('refresh-cw', 'Thử lại', start, { className: 'primary' })));
  }
  route();
}

function route() {
  if (!state.user || !nav) return;
  view.leave?.();
  const [, name, id] = location.hash.split('/');
  drawNav();
  const screens = { home, cameras, events, settings, camera };
  view = (screens[name] ?? screens[tabs()[0]])(id && decodeURIComponent(id)) ?? {};
  main.scrollTop = 0;
}

addEventListener('hashchange', route);
narrow.addEventListener('change', () => { if (state.user && !document.querySelector('dialog[open]')) route(); });
setInterval(async () => {
  if (!nav || document.hidden) return;
  await poll();
  view.tick?.();
}, 5000);
matchMedia('(prefers-color-scheme: dark)').addEventListener('change', () => view.tick?.());

const heading = (title, ...actions) => h('header', { className: 'top' }, h('h1', {}, title), h('div', { className: 'row' }, actions));

async function login() {
  const box = h('div', { className: 'login' }, logo(80, ''), h('h1', {}, 'Buddy Vision'), h('p', {}, 'Mọi camera trong nhà, trên một bản đồ.'));
  app.replaceChildren(box);
  try {
    const { providers } = await api('GET', '/api/info');
    box.append(...providers.map(p => h('a', { className: 'button', href: `/auth/${p.id}/start?web` }, `Đăng nhập bằng ${p.name}`)),
      h('small', {}, 'Bạn sẽ cần thêm mã từ ứng dụng xác thực. Chưa có quyền vào? Hãy nhờ quản trị viên thêm tài khoản của bạn.'));
  } catch (error) { box.append(h('p', { role: 'alert' }, error.message), button('refresh-cw', 'Thử lại', start, { className: 'primary' })); }
}

/* ---------- pictures ---------- */

/** A camera picture that says how old it is. An old picture never passes for the current one. */
function snapshot(cam) {
  const img = h('img', { alt: `Hình từ ${cam.name}`, hidden: true }), note = h('p', {}, 'Đang lấy hình'), time = h('time');
  const el = h('div', { className: 'picture' }, img, note, time);
  let url;
  const load = async () => {
    try {
      const blob = await (await api('GET', `/api/cameras/${encodeURIComponent(cam.id)}/snapshot?small`)).blob();
      if (url) URL.revokeObjectURL(url);
      img.src = url = URL.createObjectURL(blob);
      [img.hidden, note.hidden, time.textContent] = [false, true, clock(now())];
    } catch (error) { [img.hidden, note.hidden, note.textContent, time.textContent] = [true, false, error.message, '']; }
  };
  load();
  const timer = setInterval(() => { if (!document.hidden) load(); }, 15000);
  return { el, stop: () => { clearInterval(timer); if (url) URL.revokeObjectURL(url); } };
}

const lost = id => state.cameras.find(c => c.id === id)?.offline;
/** What keeps a camera from watching, if anything. */
const trouble = id => { const c = state.cameras.find(x => x.id === id); return c?.offline ? ['Mất kết nối', 'wifi-off'] : c?.events === 'failed' ? ['Không báo sự kiện', 'bell-off'] : undefined; };
function drawBadge(el, id) {
  const e = activeEvent(id), bad = trouble(id), [text, name] = bad ?? (e ? kind(e.kind) : []);
  el.hidden = !text;
  el.classList.toggle('lost', !!bad);
  refresh(el, [text], () => text && [icon(name), text]);
}

function tile(cam) {
  const pic = snapshot(cam), badge = h('span', { className: 'badge', hidden: true });
  const el = h('a', { className: 'tile', href: `#/camera/${encodeURIComponent(cam.id)}` }, pic.el, h('div', { className: 'caption' }, h('strong', {}, cam.name), badge));
  const tick = () => drawBadge(badge, cam.id);
  tick();
  return { el, tick, stop: pic.stop };
}

/**
 * The same thing seen again by one camera is one row, and so are people seen by several cameras within minutes.
 * A camera that comes up again starts a new row, so a busy hour never hides who was at the gate.
 */
function grouped(list) {
  const groups = [];
  for (const e of list) {
    const last = groups.at(-1), before = last?.at(-1);
    const together = before?.kind === e.kind && (before.cameraId === e.cameraId ? before.at - e.at < 600
      : e.kind === 'person' && before.at - e.at < 180 && last[0].at - e.at < 600 && !last.some(x => x.cameraId === e.cameraId));
    if (together) last.push(e); else groups.push([e]);
  }
  return groups;
}

const places = g => [...new Set(g.toReversed().map(e => e.cameraName))].join(', ');

const eventPicture = (e, props) => e.picture ? h('img', { src: `/api/events/${e.id}/picture`, ...props }) : icon(kind(e.kind)[1]);

function eventRows(list, max = Infinity, here) {
  return grouped(list).slice(0, max).map(g => h('li', {}, h('button', { type: 'button', 'data-id': g[0].id, className: now() - g[0].at < ACTIVE_FOR ? 'hot' : '', onclick: () => showEvent(list, list.indexOf(g[0])) },
    h('span', { className: 'thumb' }, eventPicture(g[0], { alt: '', loading: 'lazy' })),
    h('span', { className: 'what' }, h('strong', {}, kind(g[0].kind)[0]), !here && ` ở ${places(g)}`, g.length > 1 && h('small', {}, `${g.length} lần từ ${clock(g.at(-1).at)}`)), h('time', {}, clock(g[0].at)))));
}

/** What the camera saw at that moment, with the events before and after it. */
function showEvent(list, at) {
  const go = step => { if (list[at + step]) { at += step; draw(); } };
  const picture = h('div', { className: 'picture' }), text = h('p', { role: 'status' });
  const strip = h('div', { className: 'strip' });
  const before = button('chevron-left', 'Trước đó', () => go(1)), after = button('chevron-right', 'Sau đó', () => go(-1));
  function draw() {
    const e = state.events.find(x => x.id === list[at].id) ?? list[at]; // its picture may have come later
    picture.replaceChildren(e.picture ? eventPicture(e, { alt: `${kind(e.kind)[0]} ở ${e.cameraName}` }) : h('p', {}, 'Camera chưa gửi ảnh cho sự kiện này.'));
    text.replaceChildren(h('strong', {}, `${kind(e.kind)[0]} ở ${e.cameraName}`), h('br'), `${clock(e.at)}, ${day(e.at)}`);
    const visit = grouped(list).find(g => g.includes(list[at])).toReversed();
    strip.hidden = visit.length < 2;
    refresh(strip, visit.map(x => [x.id, x.picture]), () => visit.map(x => h('button', { type: 'button', 'data-id': x.id, 'aria-label': `${clock(x.at)}, ${x.cameraName}`, onclick: () => { at = list.indexOf(x); draw(); } }, h('span', { className: 'thumb' }, eventPicture(x, { alt: '' })), clock(x.at), new Set(visit.map(v => v.cameraId)).size > 1 && h('small', {}, x.cameraName))));
    for (const b of strip.children) b.setAttribute('aria-current', b.dataset.id === String(e.id));
    strip.querySelector('[aria-current=true]')?.scrollIntoView({ block: 'nearest', inline: 'nearest' });
    // aria-disabled keeps the keyboard focus on the button at either end
    before.setAttribute('aria-disabled', !list[at + 1]);
    after.setAttribute('aria-disabled', at === 0);
  }
  draw();
  const el = dialog('Sự kiện', h('div', { className: 'moment' }, picture, text, strip, h('div', { className: 'row wrap' }, before, after,
    button('cctv', 'Xem trực tiếp', () => { el.close(); location.hash = `#/camera/${encodeURIComponent(list[at].cameraId)}`; }, { className: 'primary' }))));
  draw(); // again, now that the strip can scroll
  el.addEventListener('keydown', e => { if (e.key === 'ArrowLeft') go(1); if (e.key === 'ArrowRight') go(-1); });
}

/* ---------- keeping the house ---------- */

/** An alert goes to the whole household; whoever takes it is shown to the others. */
const alertCard = a => {
  const act = (method, done) => e => run(e.currentTarget, async () => { try { await api(method, `/api/alerts/${a.id}/take`); } finally { await poll(); view.tick?.(); } }, done).then(() => document.querySelector(`[data-alert='${a.id}'] button`)?.focus());
  return h('li', { 'data-alert': a.id, className: a.takenBy ? 'taken' : '' }, icon(WATCHES[a.kind]?.[1] ?? 'bell'),
    h('div', {}, h('strong', {}, a.text), h('span', {}, a.takenBy ? `${a.mine ? 'Bạn' : a.takenBy} đang lo việc này` : `${when(a.at)}, camera ${a.cameraName}`)),
    h('a', { className: 'button', href: `#/camera/${encodeURIComponent(a.cameraId)}` }, 'Xem camera'),
    a.mine && button('undo-2', 'Nhờ người khác', act('DELETE', 'Cả nhà sẽ thấy việc này chưa có ai lo')),
    !a.takenBy && button('hand', 'Để tôi lo', act('POST', 'Cả nhà sẽ thấy bạn đang lo việc này'), { className: 'primary' }));
};

const hours = w => w.from ? `từ ${w.from} đến ${w.to}` : 'cả ngày';
const cameraName = id => state.cameras.find(c => c.id === id)?.name ?? 'camera đã xoá';
const about = w => ({ delivery: `Báo khi có thể có người giao hàng, ${hours(w)}`, person: `Báo khi camera thấy người, ${hours(w)}`,
  route: `Báo khi có người đi từ ${cameraName(w.fromCameraId)} tới ${cameraName(w.cameraId)} trong ${w.minutes} phút, ${hours(w)}` })[w.kind]
  ?? `Nhắc khi ${w.kind === 'light' ? 'bật' : 'mở'} ${w.minutes ? `quá ${w.minutes} phút` : ''}, ${hours(w)}`.replace(' ,', ',');

const guard = box => section(box, 'Giữ nhà', () => api('GET', '/api/watches'), list => {
  const again = () => guard(box), path = w => `/api/watches/${w.id}`, past = state.alerts.filter(a => a.endedAt).slice(0, 5);
  box.replaceChildren(h('h2', {}, 'Giữ nhà'), h('p', { className: 'muted' }, 'Nhắc cả nhà khi cửa mở quá lâu, đèn còn sáng, có người, có người đi từ nơi này sang nơi khác hoặc có thể có người giao hàng.'),
    h('ul', { className: 'people' }, list.map(w => {
      const on = h('input', { type: 'checkbox', className: 'switch', checked: w.enabled, disabled: !can('admin'), 'aria-label': `Bật nhắc: ${w.name}`, onchange: async () => { await run(on, () => api('PUT', path(w), { ...w, enabled: on.checked })); again(); } });
      return h('li', {}, icon(WATCHES[w.kind][1]), h('div', {}, h('strong', {}, w.name), h('small', {}, about(w))),
        can('admin') && [iconButton('pencil', `Sửa ${w.name}`, () => editWatch(w, again)), iconButton('trash-2', `Xoá ${w.name}`, async e => { const c = e.currentTarget; if (await confirm(`Xoá lời nhắc "${w.name}"?`, 'Xoá')) { await run(c, () => api('DELETE', path(w)), 'Đã xoá lời nhắc'); again(); } })], on);
    })), can('admin') && state.cameras.length > 0 && button('plus', 'Thêm lời nhắc', () => editWatch({ kind: 'door', name: '', cameraId: sortedCameras()[0].id, minutes: 15, from: '', to: '', enabled: true }, again)),
    past.length > 0 && h('details', {}, h('summary', {}, 'Cảnh báo gần đây'), h('ul', {}, past.map(a => h('li', { className: 'line' }, a.text, h('small', {}, `${when(a.at)}${a.takenBy ? `, ${a.takenBy} đã lo` : ''}`))))));
});

function editWatch(w, done) {
  const next = { ...w }, body = h('div', { className: 'stack' }), save = h('button', { className: 'primary' }, 'Lưu lời nhắc');
  const name = h('input', { type: 'text', value: w.name, required: true, maxLength: 60, oninput: () => { next.name = name.value; } });
  function draw() {
    const route = next.kind === 'route', looks = !['delivery', 'person', 'route'].includes(next.kind), timed = next.from !== '';
    const time = key => h('input', { type: 'time', value: next[key], required: true, onchange: e => { next[key] = e.target.value; } });
    name.placeholder = { door: 'Cổng', shutter: 'Cửa cuốn trước', light: 'Đèn sân', delivery: 'Trước cổng', person: 'Sân sau', route: 'Từ cổng vào sân' }[next.kind];
    body.replaceChildren(h('div', { className: 'pair' }, field('Trông chừng', select(Object.entries(WATCHES).filter(([id]) => id !== 'route' || state.cameras.length > 1).map(([id, [text]]) => [id, text]), next.kind, v => { next.kind = v; if (v === 'route') { next.minutes = 5; next.fromCameraId = sortedCameras().find(c => c.id !== next.cameraId)?.id; } draw(); })),
      route && field('Thấy ở camera', select(sortedCameras().map(c => [c.id, c.name]), next.fromCameraId, v => { next.fromCameraId = v; })),
      field(route ? 'Rồi tới camera' : 'Nhìn từ camera', select(sortedCameras().map(c => [c.id, c.name]), next.cameraId, v => { next.cameraId = v; }))),
    field(route ? 'Tên lời nhắc' : looks ? 'Tên gọi trong nhà' : 'Tên khu vực', name),
    route && field('Cách nhau nhiều nhất', select([1, 2, 5, 10, 15, 30, 60].map(m => [m, m === 60 ? '1 giờ' : `${m} phút`]), String(next.minutes), v => { next.minutes = +v; })),
    looks && field(`Nhắc khi ${next.kind === 'light' ? 'bật' : 'mở'} quá`, select([[0, 'Ngay khi thấy'], [5, '5 phút'], [15, '15 phút'], [30, '30 phút'], [60, '1 giờ'], [120, '2 giờ']], String(next.minutes), v => { next.minutes = +v; })),
    field('Thời gian trông', select([['', 'Cả ngày'], ['x', 'Trong khoảng giờ']], timed ? 'x' : '', v => { [next.from, next.to] = v ? ['22:00', '06:00'] : ['', '']; draw(); })),
    timed && h('div', { className: 'pair' }, field('Từ', time('from')), field('Đến', time('to'))),
    h('small', {}, route ? 'Camera phải nhận ra người. Khi máy chủ có AI, hai ảnh được gửi tới dịch vụ AI để so quần áo và dáng người, không nhận diện khuôn mặt. Không có AI thì chỉ dựa vào thời gian, nên hai người khác nhau cũng có thể bị báo.' : next.kind === 'person' ? 'Dùng tính năng phát hiện người của camera, không gửi ảnh đi đâu.' : next.kind === 'delivery' ? 'Khi camera thấy chuyển động, một ảnh được gửi tới dịch vụ AI. AI có thể nhầm shipper với khách.' : 'Mỗi 5 phút trong thời gian trông, một ảnh được gửi tới dịch vụ AI. Camera cần nhìn rõ chỗ này. AI có thể nhầm, nên đừng dùng thay cho báo động. Khoảng giờ ngắn giúp giảm chi phí AI.'),
    h('div', { className: 'row end' }, save));
  }
  draw();
  const el = dialog(w.id ? 'Sửa lời nhắc' : 'Thêm lời nhắc', h('form', { onsubmit: e => {
    e.preventDefault();
    run(save, async () => { await api(w.id ? 'PUT' : 'POST', w.id ? `/api/watches/${w.id}` : '/api/watches', next); el.close(); done(); }, 'Đã lưu lời nhắc');
  } }, body), undefined, { guarded: true });
}

/** Fills a settings card, or says why it is empty and offers another try. */
async function section(box, title, load, draw) {
  if (!box.childElementCount) box.replaceChildren(h('h2', {}, title), h('p', { className: 'loading' }, 'Đang tải'));
  try { draw(await load()); } catch (error) {
    if (!(error instanceof Refused)) throw error;
    box.replaceChildren(h('h2', {}, title), h('p', { role: 'alert' }, error.message), button('refresh-cw', 'Thử lại', () => section(box, title, load, draw)));
  }
}

/* ---------- home ---------- */

function home() {
  const parts = [], tiles = [], title = h('h1'), note = h('p'), alerts = h('ul', { className: 'alerts', 'aria-live': 'polite', 'aria-label': 'Cảnh báo cho cả nhà' });
  let house;
  const open = id => { location.hash = `#/camera/${encodeURIComponent(id)}`; };
  const make = {
    map() {
      const box = h('div', { className: 'house' }), reset = iconButton('rotate-ccw', 'Về góc nhìn ban đầu', () => house.home(), { hidden: true, className: 'square' });
      const tools = h('div', { className: 'corner row' }, reset, can('admin') && button('pencil', 'Sửa bản đồ', editMap, { className: 'icon-only', title: 'Sửa bản đồ' }));
      const el = h('section', { className: 'card map', 'aria-label': 'Bản đồ nhà' }, box);
      if (!state.map.surfaces.length) {
        box.append(empty('box', 'Chưa có bản đồ nhà', can('admin') ? 'Quét nhà bằng iPhone có LiDAR trong ứng dụng, hoặc nhập kích thước từng phòng ở đây.' : 'Quản trị viên chưa dựng bản đồ.',
          can('admin') && button('plus', 'Dựng bản đồ', editMap, { className: 'primary' })));
        return el;
      }
      try { house = new House(box, { onSelect: open, onTurn: turned => { reset.hidden = !turned; } }); } catch {
        box.replaceChildren(empty('box', 'Trình duyệt này không hiện được hình 3D', 'Hãy bật tăng tốc đồ hoạ trong cài đặt trình duyệt. Các mục khác vẫn dùng bình thường.'));
        return el;
      }
      parts.push(() => house.update({ map: state.map, names: names(), events: state.events, now: now(), lost: state.cameras.filter(c => c.offline).map(c => c.id), silent: state.cameras.filter(c => c.events === 'failed').map(c => c.id) }));
      const mark = (name, text, props) => h('span', props, h('span', { className: `key ${name}` }), text), legend = mark('lost', 'Mất kết nối', { hidden: true }), muted = h('span', { hidden: true }, icon('bell-off'), 'Không báo sự kiện');
      parts.push(() => { legend.hidden = !state.cameras.some(c => c.offline); muted.hidden = !state.cameras.some(c => !c.offline && c.events === 'failed'); });
      el.append(h('div', { className: 'legend' }, mark('', 'Vùng camera nhìn thấy'), mark('hot', 'Đang phát hiện'), legend, muted, h('span', {}, 'Kéo ngang để xoay')), tools);
      return el;
    },
    assistant() {
      if (!state.questions.enabled) return can('admin') && h('section', { className: 'card' }, h('h2', {}, icon('sparkles'), 'Trợ lý Nhà'), h('p', { className: 'muted' }, 'Đang tắt. Hãy đặt khoá dịch vụ AI trong cấu hình máy chủ để bật.'));
      const answers = h('ul', { className: 'answers' });
      parts.push(() => refresh(answers, state.questions.questions, () => state.questions.questions.map(answerRow)));
      return h('section', { className: 'card' }, h('h2', {}, icon('sparkles'), 'Trợ lý Nhà'), can('operator') && askForm(), answers);
    },
    cameras() {
      const list = sortedCameras().slice(0, shown('tab', 'cameras') ? 6 : undefined).map(tile);
      tiles.push(...list);
      parts.push(() => list.forEach(t => t.tick()));
      return h('section', {}, h('h2', {}, 'Camera', shown('tab', 'cameras') && h('a', { href: '#/cameras' }, 'Xem tất cả')),
        list.length ? h('div', { className: 'tiles compact' }, list.map(t => t.el)) : noCameras());
    },
    events() {
      const list = h('ul', { className: 'events' });
      parts.push(() => refresh(list, [state.events, !!activeEvent()], () => state.events.length ? eventRows(state.events, 5) : h('li', { className: 'muted' }, 'Chưa có sự kiện nào.')));
      return h('section', { className: 'card' }, h('h2', {}, icon('bell'), 'Vừa xảy ra', shown('tab', 'events') && h('a', { href: '#/events' }, 'Xem tất cả')), list);
    },
  };
  const sections = state.layout.home.filter(s => shown('home', s));
  // One column keeps the person's own order, two put the pictures on the left.
  const wide = sections.filter(s => narrow.matches || s === 'map' || s === 'cameras'), side = sections.filter(s => !wide.includes(s));
  main.className = 'home';
  main.replaceChildren(h('header', { className: 'top' }, logo(44), h('div', {}, title, note), h('div', { className: 'row' }, button('layout-dashboard', 'Cá nhân hoá', () => dialog('Cá nhân hoá', arranger(), route), { className: 'icon-only', title: 'Cá nhân hoá' }))), alerts,
    h('div', { className: 'columns' + (wide.length && side.length ? '' : ' single') },
      wide.length > 0 && h('div', {}, wide.map(s => make[s]())), side.length > 0 && h('div', {}, side.map(s => make[s]()))));
  const tick = () => {
    const e = activeEvent(), dead = state.cameras.filter(c => c.offline), quiet = state.cameras.filter(c => !c.offline && c.events), broken = quiet.filter(c => c.events === 'failed' || quiet.length === state.cameras.length);
    title.textContent = state.offline ? 'Chưa rõ tình hình' : standing().some(a => !a.takenBy) ? 'Có việc cần xem' : !state.cameras.length ? 'Chưa có camera' : e ? `${kind(e.kind)[0]} ở ${e.cameraName}` : dead.length ? (dead.length === 1 ? `${dead[0].name} mất kết nối` : `${dead.length} camera mất kết nối`)
      : standing().length ? 'Đang có người lo việc nhà' : broken.length ? (broken.length === 1 ? `${broken[0].name} không báo sự kiện` : `${broken.length} camera không báo sự kiện`) : 'Nhà đang yên tĩnh';
    note.textContent = `Cập nhật lúc ${clock(state.updated)}${!state.offline && dead.length ? `. Không có hình từ ${dead.map(c => c.name).join(', ')}` : ''}${!state.offline && quiet.length ? `. Không nhận được sự kiện từ ${quiet.map(c => c.name).join(', ')}` : ''}`;
    note.className = dead.length || broken.length ? 'failed' : 'muted';
    refresh(alerts, standing(), () => standing().map(alertCard));
    parts.forEach(p => p());
  };
  tick();
  return { tick, leave: () => { house?.dispose(); tiles.forEach(t => t.stop()); main.className = ''; } };
}

const names = () => Object.fromEntries(state.cameras.map(c => [c.id, c.name]));
const noCameras = () => empty('cctv', 'Chưa có camera', can('admin') ? 'Buddy Vision tự tìm camera của mọi hãng trong mạng nhà bạn.' : 'Quản trị viên chưa thêm camera nào.',
  can('admin') && button('plus', 'Tìm camera', addCameras, { className: 'primary' }));

function answerRow(q) {
  const mark = { yes: ['check', 'yes'], no: ['x', 'no'], error: ['triangle-alert', 'error'] }[q.state] ?? ['circle-question-mark', 'no'];
  return h('li', {}, h('span', { className: `mark ${mark[1]}` }, icon(mark[0])),
    h('div', {}, h('span', { className: 'muted' }, q.text), h('strong', {}, q.answer || 'Chưa hỏi lần nào'), q.answeredAt > 0 && h('small', {}, when(q.answeredAt))),
    can('operator') && iconButton('refresh-cw', `Hỏi lại: ${q.text}`, e => run(e.currentTarget, async () => { await api('POST', `/api/questions/${q.id}/refresh`); await poll(); view.tick?.(); })),
    can('admin') && iconButton('pin-off', `Bỏ ghim: ${q.text}`, async e => {
      const control = e.currentTarget;
      if (await confirm(`Bỏ ghim câu hỏi "${q.text}"?`, 'Bỏ ghim')) run(control, async () => { await api('DELETE', `/api/questions/${q.id}`); await poll(); view.tick?.(); }, 'Đã bỏ ghim');
    }));
}

function askForm() {
  const text = h('input', { type: 'text', placeholder: 'Có xe lạ trước nhà không?', 'aria-label': 'Câu hỏi cho Trợ lý Nhà', required: true, maxLength: 300 });
  const from = select([['', 'Mọi camera'], ...sortedCameras().map(c => [c.id, c.name])], '', () => {}, { 'aria-label': 'Nhìn từ' });
  const answer = h('p', { className: 'answer', role: 'status', hidden: true });
  const every = select([['0', 'Chỉ khi bấm'], ['5', 'Mỗi 5 phút'], ['15', 'Mỗi 15 phút'], ['30', 'Mỗi 30 phút'], ['60', 'Mỗi giờ']], '30', () => {}, { 'aria-label': 'Cập nhật' });
  const pin = h('div', { className: 'row', hidden: true }, every, button('pin', 'Ghim câu này', e => run(e.currentTarget, async () => {
    await api('POST', '/api/questions', { text: text.value, cameraId: from.value, everyMinutes: +every.value });
    [pin.hidden, answer.hidden, text.value] = [true, true, ''];
    await poll();
    view.tick?.();
  }, 'Đã ghim. Câu trả lời sẽ tự cập nhật.')));
  const send = h('button', { className: 'primary' }, 'Hỏi');
  return h('form', { className: 'ask', onsubmit: e => {
    e.preventDefault();
    [answer.hidden, answer.textContent] = [false, 'Đang xem hình từ camera'];
    run(send, async () => {
      try { answer.textContent = (await api('POST', '/api/ask', { text: text.value, cameraId: from.value })).answer; } catch (error) { answer.hidden = true; throw error; }
      pin.hidden = !can('admin');
    });
  } }, text, h('div', { className: 'row' }, from, send), answer, pin, h('small', {}, 'Ảnh được gửi tới dịch vụ AI mà quản trị viên đã chọn. AI có thể nhầm, nên đừng dùng thay cho báo động.'));
}

/* ---------- map editor ---------- */

function editMap() {
  const map = structuredClone(state.map), box = h('div', { className: 'house' }), panel = h('div', { className: 'panel' });
  let selected = map.pins[0]?.cameraId ?? state.cameras[0]?.id, changed = false, saved = false, last = structuredClone(map), at = 0;
  const past = [], undo = button('undo-2', 'Hoàn tác', () => { if (!past.length) return; last = past.pop(); Object.assign(map, structuredClone(last)); [at, changed] = [0, past.length > 0]; house.map = null; draw(); }, { 'aria-disabled': 'true' });
  /** Called after every change. One drag is one step back. */
  function touched() {
    if (Date.now() - at > 800) past.push(last);
    [changed, at, last] = [true, Date.now(), structuredClone(map)];
    undo.setAttribute('aria-disabled', 'false');
  }
  const el = dialog('Sửa bản đồ', h('div', { className: 'editor' }, box, panel), () => house.dispose());
  el.append(h('footer', { className: 'row end' }, undo, button('', 'Lưu bản đồ', e => run(e.currentTarget, async () => {
    await api('PUT', '/api/map', map);
    [state.map, saved] = [map, true];
    el.close();
    route();
  }, 'Đã lưu bản đồ'), { className: 'primary' })));
  el.classList.add('wide');
  el.addEventListener('cancel', leave, true);
  el.querySelector('header button').replaceWith(iconButton('x', 'Đóng', leave));
  async function leave(e) {
    e.preventDefault();
    e.stopImmediatePropagation();
    if (!changed || saved || await confirm('Bỏ các thay đổi trên bản đồ?', 'Bỏ thay đổi')) el.close();
  }
  const house = new House(box, {
    onSelect: id => { selected = id; draw(); },
    onPlace: (id, x, z) => { Object.assign(map.pins.find(p => p.cameraId === id), { x, z }); touched(); draw(); },
  });
  const show = () => house.update({ map, names: names(), events: [], now: now(), selected });
  const slider = (label, key, min, max, unit) => {
    const pin = map.pins.find(p => p.cameraId === selected), out = h('output', {}, pin[key].toFixed(unit === 'm' ? 1 : 0) + unit);
    const input = h('input', { type: 'range', 'aria-label': label, min, max, step: unit === 'm' ? 0.1 : 1, oninput: () => { pin[key] = +input.value; touched(); out.textContent = (+input.value).toFixed(unit === 'm' ? 1 : 0) + unit; show(); } });
    input.value = pin[key];
    return h('label', { className: 'range' }, h('span', {}, label), out, input);
  };
  function draw() {
    show();
    undo.setAttribute('aria-disabled', !past.length);
    const { min, max } = bounds(map), pin = map.pins.find(p => p.cameraId === selected);
    const width = h('input', { type: 'number', min: 1, max: 50, step: 0.1, value: 4, required: true }), length = h('input', { type: 'number', min: 1, max: 50, step: 0.1, value: 5, required: true });
    panel.replaceChildren(
      h('section', {}, h('h3', {}, 'Phòng'), h('form', { className: 'row bottom', onsubmit: e => { e.preventDefault(); addRoom(map, +width.value, +length.value); touched(); house.map = null; draw(); } },
        field('Rộng (m)', width), field('Dài (m)', length), h('button', {}, icon('plus'), 'Thêm phòng')),
      h('p', { className: 'muted' }, 'Muốn có mô hình thật của nhà? Hãy quét bằng iPhone có LiDAR trong ứng dụng.'),
      map.surfaces.length > 0 && button('trash-2', 'Xoá mô hình', async () => { if (await confirm('Xoá mô hình nhà? Vị trí camera vẫn được giữ.', 'Xoá mô hình')) { map.surfaces = []; touched(); draw(); } }, { className: 'plain' })),
      state.cameras.length > 0 && h('section', {}, h('h3', {}, 'Camera'), select(sortedCameras().map(c => [c.id, c.name]), selected, id => { selected = id; draw(); }, { 'aria-label': 'Camera đang sửa' }),
        pin ? [h('p', { className: 'muted' }, 'Kéo hình thoi của camera trên mô hình, hoặc dùng thanh trượt.'),
          slider('Trái, phải', 'x', min.x - 5, max.x + 5, 'm'), slider('Trước, sau', 'z', min.z - 5, max.z + 5, 'm'), slider('Độ cao', 'y', 0, 12, 'm'),
          slider('Hướng nhìn', 'heading', -180, 180, '°'), slider('Góc nhìn', 'view', 20, 180, '°'), slider('Tầm nhìn', 'range', 1, 30, 'm'),
          button('x', 'Bỏ khỏi bản đồ', () => { map.pins = map.pins.filter(p => p !== pin); touched(); draw(); }, { className: 'plain' })]
          : button('plus', 'Đặt vào bản đồ', () => { map.pins.push({ cameraId: selected, x: (min.x + max.x) / 2, y: 2.2, z: (min.z + max.z) / 2, heading: 0, view: 90, range: 5 }); touched(); draw(); })));
  }
  draw();
}

/* ---------- cameras ---------- */

function cameras() {
  const list = sortedCameras().map(cam => ({ ...tile(cam), name: plain(cam.name), id: cam.id }));
  const find = h('input', { type: 'search', placeholder: 'Tìm camera', 'aria-label': 'Tìm camera theo tên', oninput: () => filter() });
  const none = h('p', { className: 'muted', role: 'status', hidden: true }, 'Không có camera nào khớp.');
  const dead = button('triangle-alert', '', () => { dead.setAttribute('aria-pressed', dead.ariaPressed !== 'true'); filter(); }, { 'aria-pressed': 'false', hidden: true }), count = h('span');
  dead.append(count);
  function filter() {
    const bad = list.filter(t => trouble(t.id)).length;
    count.textContent = `${bad} đang gặp lỗi`;
    dead.hidden = !bad;
    if (!bad) dead.setAttribute('aria-pressed', 'false');
    for (const t of list) t.el.hidden = !t.name.includes(plain(find.value.trim())) || (dead.ariaPressed === 'true' && !trouble(t.id));
    none.hidden = !list.length || list.some(t => !t.el.hidden);
  }
  filter();
  main.replaceChildren(heading('Camera', dead, list.length > 6 && find, select([['large', 'Ô lớn'], ['compact', 'Ô nhỏ']], state.layout.tile, async v => { await arrange(l => { l.tile = v; }); route(); }, { 'aria-label': 'Cỡ ô camera' }),
    can('admin') && button('plus', 'Thêm camera', addCameras, { className: 'primary' })),
  list.length ? h('div', { className: `tiles ${state.layout.tile}` }, list.map(t => t.el)) : noCameras(), none);
  return { tick: () => { list.forEach(t => t.tick()); filter(); }, leave: () => list.forEach(t => t.stop()) };
}

async function reloadCameras() {
  [state.cameras, state.map] = await Promise.all([api('GET', '/api/cameras'), api('GET', '/api/map')]);
}

function addCameras() {
  let found, brands = [], busy = false;
  const chosen = new Set(), results = new Map(), list = h('div', { className: 'found' });
  const logins = new Map(), accounts = h('div', { className: 'stack' }); // each brand has its own account
  const login = id => {
    if (!logins.has(id)) logins.set(id, { user: h('input', { type: 'text', value: 'admin', autocomplete: 'off', spellcheck: false }), password: h('input', { type: 'password', autocomplete: 'new-password' }) });
    return logins.get(id);
  };
  const address = h('input', { type: 'text', placeholder: '192.168.1.20', spellcheck: false, required: true, 'aria-label': 'Địa chỉ camera' });
  const guides = h('div'), again = button('refresh-cw', 'Tìm lại', search), add = h('button', { className: 'primary' }, 'Thêm camera');
  const host = url => { try { return new URL(url.includes('://') ? url : `http://${url}`).hostname; } catch { return url; } };
  const title = f => f.name || f.model || host(f.url);
  const brand = id => brands.find(b => b.id === id);
  const guide = b => h('details', {}, h('summary', {}, b.name), h('p', {}, h('strong', {}, `Nhập: ${b.account}`)), h('ol', {}, b.steps.map(s => h('li', {}, s))), h('p', { className: 'muted' }, `Có thêm: ${b.extras}`));
  const pending = () => (found ?? []).filter(f => chosen.has(f.url) && !f.added && results.get(f.url) !== true);
  function draw() {
    const count = pending().length;
    add.textContent = busy ? 'Đang thêm' : count > 1 ? `Thêm ${count} camera` : 'Thêm camera';
    add.disabled = busy || !count;
    again.disabled = !found || busy;
    const ids = [...new Set(pending().map(f => f.brand))];
    if (!busy) refresh(accounts, [ids, brands.length], () => ids.map(id => h('section', {}, h('h3', {}, `Tài khoản ${brand(id)?.name ?? 'camera'}`), brand(id) && h('small', {}, brand(id).account),
      h('div', { className: 'pair' }, field('Tên đăng nhập', login(id).user), field('Mật khẩu', login(id).password)))));
    if (!found) return list.replaceChildren(h('p', { className: 'loading', role: 'status' }, 'Đang tìm camera trong mạng nhà bạn'));
    if (!found.length) return list.replaceChildren(h('p', {}, 'Chưa thấy camera nào. Hãy xem hướng dẫn theo hãng hoặc nhập địa chỉ bên dưới.'));
    list.replaceChildren(...found.map(f => {
      const done = f.added || results.get(f.url) === true, failed = typeof results.get(f.url) === 'string' && results.get(f.url);
      const box = h('input', { type: 'checkbox', checked: done || chosen.has(f.url), disabled: done || busy, onchange: () => { box.checked ? chosen.add(f.url) : chosen.delete(f.url); draw(); } });
      return h('div', { className: 'item' }, h('label', {}, box, h('span', {}, h('strong', {}, title(f)), h('small', {}, done ? 'Đã thêm' : `${brand(f.brand)?.name ?? 'Camera khác'}, ${host(f.url)}`))),
        failed && h('p', { className: 'failed', role: 'alert' }, icon('triangle-alert'), failed), failed && brand(f.brand) && guide(brand(f.brand)));
    }));
  }
  async function search() {
    found = undefined;
    draw();
    found = await run(null, () => api('POST', '/api/discover', { network: '' })) ?? [];
    for (const f of found) if (!f.added) chosen.add(f.url);
    draw();
  }
  dialog('Thêm camera', h('div', { className: 'stack' },
    h('section', {}, h('h3', {}, 'Camera tìm thấy', again), list,
      h('form', { className: 'row', onsubmit: e => {
        e.preventDefault();
        const url = address.value.trim();
        if (!found?.some(f => f.url === url)) found = [...found ?? [], { url, name: `Camera ${url}`, model: '', brand: 'other', added: false }];
        chosen.add(url);
        address.value = '';
        draw();
      } }, address, h('button', {}, 'Thêm vào danh sách')), h('small', {}, 'Không thấy camera? Chỉ cần nhập địa chỉ IP, máy chủ tự tìm phần còn lại.')),
    h('form', { onsubmit: async e => {
      e.preventDefault();
      busy = true;
      for (const f of pending()) {
        draw();
        try { await api('POST', '/api/cameras', { name: title(f), url: f.url, username: login(f.brand).user.value, password: login(f.brand).password.value }); results.set(f.url, true); } catch (error) {
          results.set(f.url, error.message);
          chosen.delete(f.url); // adding again is a deliberate click, not a repeat
        }
      }
      busy = false;
      draw();
    } }, accounts,
    h('small', {}, 'Camera cùng hãng dùng chung một tài khoản. Nếu khác nhau, hãy chọn và thêm từng nhóm. Mỗi camera chỉ được thử một lần để không bị khoá tài khoản.'), h('div', { className: 'row end' }, add)),
    h('section', {}, h('h3', {}, 'Hướng dẫn theo hãng'), guides)), async () => { await run(null, reloadCameras); route(); }, { guarded: () => pending().some(f => login(f.brand).password.value) });
  draw();
  search();
  run(null, async () => { brands = await api('GET', '/api/brands'); guides.replaceChildren(...brands.map(guide)); draw(); });
}

/* ---------- one camera ---------- */

function camera(id) {
  const cam = state.cameras.find(c => c.id === id);
  if (!cam) return void main.replaceChildren(empty('cctv', 'Không tìm thấy camera', 'Có thể camera đã bị xoá.', h('a', { className: 'button', href: '#/cameras' }, 'Xem mọi camera')));
  const path = `/api/cameras/${encodeURIComponent(id)}`, side = h('div', { className: 'side' }), badge = h('span', { className: 'badge', hidden: true });
  const quality = h('div'), player = livePlayer(path, () => repair());
  const repair = () => can('admin') && button('pencil', 'Sửa kết nối', () => editCamera(cam));
  let detail, stopPad;
  const tab = (key, text) => h('button', { type: 'button', role: 'tab', id: `tab-${key}`, 'aria-controls': 'panel', 'aria-selected': 'false', onclick: () => show(key), onkeydown: e => {
    if (e.key === 'ArrowLeft' || e.key === 'ArrowRight') { const other = Object.values(tabsRow).find(t => t !== e.currentTarget); other.click(); other.focus(); }
  } }, text);
  const tabsRow = { basic: tab('basic', 'Cơ bản'), advanced: tab('advanced', 'Nâng cao') };
  const body = h('div', { role: 'tabpanel', id: 'panel', 'aria-labelledby': 'tab-basic' });
  let current = 'basic';
  function show(key) {
    current = key;
    body.setAttribute('aria-labelledby', `tab-${key}`);
    for (const [k, t] of Object.entries(tabsRow)) { t.setAttribute('aria-selected', k === key); t.tabIndex = k === key ? 0 : -1; }
    stopPad?.();
    stopPad = undefined;
    if (key === 'advanced') return body.replaceChildren(advanced(path));
    if (!detail) return body.replaceChildren(h('p', { className: 'loading' }, 'Đang hỏi camera'));
    const pad = detail.ptz && can('operator') && movePad(path);
    stopPad = pad?.stop;
    body.replaceChildren(...[pad?.el, h('section', { className: 'card' }, h('h2', {}, 'Thông tin'), h('dl', {},
      [['Hãng', detail.info.manufacturer], ['Mẫu', detail.info.model], ['Phiên bản', detail.info.firmware], ['Số máy', detail.info.serial]].map(([k, v]) => [h('dt', {}, k), h('dd', {}, v || 'Không rõ')])))].filter(Boolean));
  }
  const recent = h('ul', { className: 'events' }), quiet = h('div', { className: 'quiet' });
  const tick = () => {
    drawBadge(badge, id);
    const list = state.events.filter(x => x.cameraId === id);
    const silent = state.cameras.find(c => c.id === id)?.events;
    refresh(quiet, [silent, lost(id)], () => lost(id) ? '' : silent === 'failed' ? [h('p', { className: 'failed' }, 'Camera không gửi được sự kiện, nên Buddy Vision không biết khi có người. ', can('admin') ? 'Hãy kiểm tra mật khẩu và quyền ONVIF của tài khoản camera.' : 'Hãy nhờ quản trị viên kiểm tra kết nối của camera này.'), repair()]
      : silent === 'none' ? h('p', { className: 'muted' }, 'Camera này không hỗ trợ báo sự kiện. Bạn vẫn xem trực tiếp được.') : '');
    refresh(recent, [list, !!activeEvent(id), silent], () => list.length ? eventRows(list, 5, true) : !silent && h('li', { className: 'muted' }, 'Chưa có sự kiện nào từ camera này.'));
  };
  side.append(can('operator') ? h('div', { role: 'tablist', className: 'tabs', 'aria-label': 'Chế độ' }, tabsRow.basic, tabsRow.advanced) : '', body);
  const tools = h('div', { className: 'row tools' }, quality,
      button('camera', 'Chụp ảnh', e => run(e.currentTarget, async () => {
        const url = URL.createObjectURL(await (await api('GET', `${path}/snapshot`)).blob());
        h('a', { href: url, download: `${cam.name} ${new Date().toLocaleString('sv').replaceAll(':', '-')}.jpg` }).click();
        setTimeout(() => URL.revokeObjectURL(url), 10000);
      }, 'Đã lưu ảnh vào thư mục tải về'), { className: 'labelled' }),
      can('admin') && button('pencil', 'Sửa kết nối', () => editCamera(cam), { className: 'labelled' }),
      can('admin') && button('trash-2', 'Xoá', async e => {
        const control = e.currentTarget;
        if (await confirm(`Xoá ${cam.name}? Sự kiện và vị trí trên bản đồ cũng bị xoá.`, 'Xoá camera')) run(control, async () => { await api('DELETE', path); await reloadCameras(); location.hash = '#/cameras'; }, 'Đã xoá camera');
      }, { className: 'labelled', 'aria-label': `Xoá ${cam.name}` }));
  main.replaceChildren(h('header', { className: 'top' }, h('div', { className: 'row' }, h('a', { className: 'button plain square', href: '#/cameras', 'aria-label': 'Về danh sách camera', title: 'Về danh sách camera' }, icon('arrow-left')), h('h1', {}, cam.name), badge),
    !narrow.matches && tools),
  h('div', { className: 'camera' }, player.el, narrow.matches && tools, side, h('section', { className: 'card' }, h('h2', {}, 'Vừa xảy ra'), quiet, recent)));
  show('basic');
  tick();
  run(null, async () => {
    detail = await api('GET', path);
    if (current === 'basic') show('basic');
    if (detail.profiles.length > 1) quality.replaceChildren(select([['', 'Tự động'], ...detail.profiles.map(p => [p.token, `${p.name} (${p.width} × ${p.height})`])], '', p => player.play(p), { 'aria-label': 'Chất lượng hình' }));
  }).then(() => { if (!detail) body.replaceChildren(empty('wifi-off', 'Camera chưa trả lời', 'Kiểm tra nguồn điện, mạng và mật khẩu của camera.', button('refresh-cw', 'Thử lại', route), repair())); });
  return { tick, leave: () => { player.stop(); stopPad?.(); } };
}

/**
 * Live video that looks after itself: it reconnects when the picture stands still, and on "Tự động" it moves
 * to the camera's lighter profile when the network cannot keep up. A quality the person picked stays.
 */
function livePlayer(path, repair) {
  const video = h('video', { muted: true, autoplay: true, playsInline: true, controls: true, poster: `${path}/snapshot?small` });
  const note = h('div', { className: 'note', role: 'status' }), mark = h('span', { className: 'live' }), el = h('div', { className: 'player' }, video, mark, note);
  const live = text => { mark.textContent = text; mark.classList.toggle('on', text === 'Trực tiếp'); mark.hidden = !text; };
  live('');
  let hls, turn = 0, profile = '', lightest = true, saving = false, retries = 0, retry;
  let shown = false, last = 0, still = 0, slow = 0; // seconds without a new frame, now and lately
  const say = (...parts) => { note.hidden = !parts.length; note.replaceChildren(...parts); };
  const broken = text => { if (turn < 0) return; live(''); say(h('p', {}, text), h('div', { className: 'row' }, button('refresh-cw', 'Thử lại', () => play(profile), { className: 'primary' }), repair() || '')); };
  const failed = text => {
    if (turn < 0) return;
    if (retries === 5) return broken(text);
    hls?.destroy();
    hls = undefined;
    shown = false;
    live('');
    say(h('p', { className: 'loading' }, 'Đang kết nối lại'));
    clearTimeout(retry);
    retry = setTimeout(open, 1000 * 2 ** retries++);
  };
  const lost = 'Không mở được hình trực tiếp. Hãy kiểm tra camera rồi thử lại.';
  video.addEventListener('playing', () => { shown = true; say(); live('Trực tiếp'); });
  video.addEventListener('waiting', () => { if (shown) live('Đang chờ hình'); });
  video.addEventListener('pause', () => { if (shown) live('Đã dừng'); });
  const watch = setInterval(() => {
    if (!shown || video.paused || document.hidden) { still = 0; return; }
    const moved = video.currentTime - last;
    last = video.currentTime;
    still = moved ? 0 : still + 1;
    slow = moved > 0.9 ? Math.max(0, slow - 0.1) : slow + 1 - moved;
    if (moved && !slow) retries = 0;
    if (still >= 5) { // stopped for good; a picture that keeps stopping is a weak network
      slow = 2;
      failed(lost);
    } else if (slow >= 5 && !profile && !lightest && !saving) {
      [saving, slow] = [true, 0];
      toast('Mạng đang yếu nên hình được giảm nhẹ để xem mượt hơn');
      open();
    }
  }, 1000);
  function play(next = '') {
    [profile, saving, retries, slow] = [next, false, 0, 0];
    return open();
  }
  async function open() {
    const mine = ++turn;
    clearTimeout(retry);
    hls?.destroy();
    hls = undefined;
    [shown, still] = [false, 0];
    if (!retries) say(h('p', { className: 'loading' }, 'Đang mở camera'));
    try {
      const [{ path: url, lightest: least }, { default: Hls }] = await Promise.all([api('POST', `${path}/live`, { profile, light: saving }), import('./vendor/hls.js')]);
      if (mine !== turn) return;
      lightest = least;
      if (!Hls.isSupported()) {
        video.src = url;
        video.onerror = () => failed(lost);
        return;
      }
      // 1.5 s behind the camera; after a hiccup the player speeds up a little instead of jumping.
      hls = new Hls({ liveSyncDuration: 1.5, liveMaxLatencyDuration: 10, maxLiveSyncPlaybackRate: 1.1, backBufferLength: 30,
        manifestLoadPolicy: { default: { maxTimeToFirstByteMs: 25000, maxLoadTimeMs: 30000, timeoutRetry: null, errorRetry: null } } });
      hls.on(Hls.Events.ERROR, (_, data) => {
        if (!data.fatal || mine !== turn) return;
        if (data.type === Hls.ErrorTypes.MEDIA_ERROR || data.details === 'manifestIncompatibleCodecsError') broken('Trình duyệt này không phát được kiểu nén của camera. Hãy chọn chất lượng khác hoặc đổi camera sang H.264 ở Nâng cao.');
        else failed(lost);
      });
      hls.loadSource(url);
      hls.attachMedia(video);
      video.play().catch(() => {}); // some browsers wait for a click; the controls are there
    } catch (error) { if (mine === turn) retries ? failed(error.message) : broken(error.message); }
  }
  play();
  return { el, play, stop: () => { turn = -1; clearInterval(watch); clearTimeout(retry); hls?.destroy(); video.removeAttribute('src'); video.load(); } };
}

/** Moves while a button or arrow key is held. The server also stops the camera if this page goes silent. */
function movePad(path) {
  let moving, chain = Promise.resolve(), failed;
  const send = body => { chain = chain.then(() => api('POST', `${path}/move`, body)).catch(error => { if (!failed) toast(error.message, true); failed = true; }); };
  const still = { pan: 0, tilt: 0, zoom: 0 };
  const start = move => {
    if (moving) return;
    failed = false;
    const body = { ...still, ...move };
    send(body);
    moving = setInterval(() => send(body), 2000); // repeated within the server's 5-second limit
  };
  const stop = () => { if (!moving) return; clearInterval(moving); moving = undefined; send(still); };
  const hold = (name, label, move, area) => h('button', { type: 'button', 'aria-label': label, title: label, className: `hold ${area}`,
    onpointerdown: e => { e.currentTarget.setPointerCapture(e.pointerId); start(move); }, onpointerup: stop, onpointercancel: stop, oncontextmenu: e => e.preventDefault(),
    onkeydown: e => { if ((e.key === ' ' || e.key === 'Enter') && !e.repeat) { e.preventDefault(); start(move); } }, onkeyup: stop, onblur: stop }, icon(name));
  const keys = { ArrowUp: { tilt: 0.5 }, ArrowDown: { tilt: -0.5 }, ArrowLeft: { pan: -0.5 }, ArrowRight: { pan: 0.5 }, '+': { zoom: 0.5 }, '=': { zoom: 0.5 }, '-': { zoom: -0.5 } };
  const typing = e => e.target.closest?.('input, select, textarea, video, [role=tab], dialog');
  const down = e => { if (keys[e.key] && !e.repeat && !typing(e) && !e.ctrlKey && !e.metaKey) { e.preventDefault(); start(keys[e.key]); } };
  const up = e => { if (keys[e.key]) stop(); };
  addEventListener('keydown', down);
  addEventListener('keyup', up);
  addEventListener('blur', stop);
  const presets = h('div', { className: 'row wrap' });
  api('GET', `${path}/presets`).then(list => presets.replaceChildren(...list.map(p => button('', p.label, e => run(e.currentTarget, () => api('POST', `${path}/presets/goto`, { token: p.value }), `Đang quay tới ${p.label}`)))), () => {});
  return { el: h('section', { className: 'card' }, h('h2', {}, 'Quay quét'),
    h('div', { className: 'pad' }, hold('chevron-up', 'Lên', { tilt: 0.5 }, 'up'), hold('chevron-left', 'Trái', { pan: -0.5 }, 'left'), hold('chevron-right', 'Phải', { pan: 0.5 }, 'right'), hold('chevron-down', 'Xuống', { tilt: -0.5 }, 'down'),
      hold('zoom-in', 'Phóng to', { zoom: 0.5 }, 'in'), hold('zoom-out', 'Thu nhỏ', { zoom: -0.5 }, 'out')),
    h('p', { className: 'muted' }, 'Giữ nút để quay. ', h('span', { className: 'keys' }, 'Trên bàn phím, giữ phím mũi tên, hoặc phím + và - để phóng.')), presets),
  stop: () => { stop(); removeEventListener('keydown', down); removeEventListener('keyup', up); removeEventListener('blur', stop); } };
}

/** Draws whatever this camera says it can do. Nothing here knows about makers. */
function advanced(path) {
  const el = h('div', { className: 'stack' }, h('p', { className: 'loading' }, 'Đang hỏi camera có những gì'));
  const load = async () => {
    const options = await run(null, () => api('GET', `${path}/options`));
    if (!options) return el.replaceChildren(empty('wifi-off', 'Chưa đọc được tuỳ chọn', '', button('refresh-cw', 'Thử lại', load)));
    if (!options.length) return el.replaceChildren(empty('settings', 'Camera không có tuỳ chọn riêng'));
    el.replaceChildren(...Object.entries(Object.groupBy(options, o => o.group)).map(([group, list]) => h('section', { className: 'card' }, h('h2', {}, group), list.map(row))));
  };
  const set = async (control, o, value) => {
    await run(control, () => api('PUT', `${path}/options`, { id: o.id, value }), `Đã gửi tới camera: ${o.label}`);
    if (o.id !== 'system/reboot') await load(); // the camera has the last word on its value
  };
  const row = o => {
    if (o.kind === 'range') {
      const digits = o.step < 1 ? 2 : 0, out = h('output', {}, (+o.value).toFixed(digits));
      const input = h('input', { type: 'range', 'aria-label': o.label, min: o.min, max: o.max, step: o.step || 1, oninput: () => { out.textContent = (+input.value).toFixed(digits); }, onchange: () => set(input, o, digits ? (+input.value).toFixed(4) : String(Math.round(input.value))) });
      input.value = o.value;
      return h('label', { className: 'range' }, h('span', {}, o.label), out, input);
    }
    if (o.kind === 'choice') { const s = select((o.choices ?? []).map(c => [c.value, c.label]), o.value, v => set(s, o, v)); return h('label', { className: 'line' }, h('span', {}, o.label), s); }
    if (o.kind === 'toggle') { const t = h('input', { type: 'checkbox', className: 'switch', checked: o.value === 'true', onchange: () => set(t, o, String(t.checked)) }); return h('label', { className: 'line' }, h('span', {}, o.label), t); }
    if (o.kind === 'action') return h('div', { className: 'line' }, h('span', {}, o.label), h('div', { className: 'row wrap' }, (o.choices ?? []).map(c => button('', c.label, async e => {
      const control = e.currentTarget;
      if (!o.confirm || await confirm(o.id === 'system/reboot' ? 'Khởi động lại camera? Hình sẽ mất khoảng 1 đến 2 phút.' : `${c.label}?`, c.label)) set(control, o, c.value);
    }))));
    if (o.kind === 'note') return h('div', { className: 'info' }, h('strong', {}, o.label), h('p', {}, o.value));
  };
  load();
  return el;
}

function editCamera(cam) {
  const name = h('input', { type: 'text', value: cam.name, required: true }), url = h('input', { type: 'text', value: cam.url, required: true, spellcheck: false });
  const user = h('input', { type: 'text', value: cam.username, autocomplete: 'off', spellcheck: false }), password = h('input', { type: 'password', autocomplete: 'new-password' });
  const save = h('button', { className: 'primary' }, 'Lưu');
  const el = dialog('Sửa kết nối', h('form', { className: 'stack', onsubmit: e => {
    e.preventDefault();
    run(save, async () => { await api('PUT', `/api/cameras/${encodeURIComponent(cam.id)}`, { name: name.value, url: url.value, username: user.value, password: password.value }); await reloadCameras(); el.close(); route(); }, 'Đã lưu kết nối');
  } }, field('Tên', name), field('Địa chỉ', url), h('div', { className: 'pair' }, field('Tên đăng nhập', user), field('Mật khẩu', password, 'Để trống nếu không đổi')), h('div', { className: 'row end' }, save)), undefined, { guarded: true });
}

/* ---------- events ---------- */

function events() {
  let list = [], cam = '', type = '', date = '', end = false, turn = 0;
  const out = h('div', { className: 'days' }), clear = button('x', 'Bỏ lọc', () => { cam = type = date = camPick.value = typePick.value = datePick.value = ''; load(); }, { hidden: true });
  const query = before => new URLSearchParams({ ...cam && { camera: cam }, ...type && { kind: type }, ...date && { until: Math.floor(new Date(`${date}T23:59:59`) / 1000) + 1 }, ...before && { before } });
  const camPick = select([['', 'Mọi camera'], ...sortedCameras().map(c => [c.id, c.name])], '', v => { cam = v; load(); }, { 'aria-label': 'Lọc theo camera' });
  const typePick = select([['', 'Mọi loại'], ...Object.entries(KINDS).map(([k, [text]]) => [k, text])], '', v => { type = v; load(); }, { 'aria-label': 'Lọc theo loại' });
  const datePick = h('input', { type: 'date', max: new Date().toLocaleDateString('sv'), 'aria-label': 'Xem từ ngày này trở về trước', onchange: () => { date = datePick.value; load(); } });
  const more = button('', 'Xem sự kiện cũ hơn', e => run(e.currentTarget, async () => {
    const older = await api('GET', `/api/events?${query(list.at(-1).id)}`);
    end = older.length < 50;
    list = [...list, ...older];
    draw();
  }), { hidden: true });
  async function load() {
    const mine = ++turn;
    clear.hidden = !(cam || type || date);
    try {
      const fresh = await api('GET', `/api/events?${query()}`);
      if (mine !== turn) return;
      [list, end] = [fresh, fresh.length < 50];
      draw();
    } catch (error) { if (mine === turn) out.replaceChildren(empty('wifi-off', 'Chưa tải được sự kiện', error.message, button('refresh-cw', 'Thử lại', load, { className: 'primary' }))); }
  }
  function draw() {
    const focused = out.contains(document.activeElement) && document.activeElement.dataset.id;
    out.replaceChildren(...(list.length ? Object.entries(Object.groupBy(list, e => day(e.at))).map(([d, items]) => h('section', { className: 'card' }, h('h2', {}, d), h('ul', { className: 'events' }, eventRows(items))))
      : [cam || type || date ? empty('bell', 'Không có sự kiện khớp bộ lọc', '', button('', 'Bỏ lọc', () => clear.click())) : empty('bell', 'Chưa có sự kiện', 'Khi camera phát hiện người, xe hay chuyển động, bạn sẽ thấy ở đây.')]));
    more.hidden = end || !list.length;
    if (focused) out.querySelector(`[data-id='${focused}']`)?.focus({ preventScroll: true });
  }
  main.replaceChildren(heading('Sự kiện', camPick, typePick, h('label', { className: 'until' }, 'Đến ngày', datePick), clear), out, more);
  out.replaceChildren(h('p', { className: 'loading' }, 'Đang tải sự kiện'));
  load();
  return { tick: () => {
    const latest = new Map(state.events.map(e => [e.id, e])), newest = list[0]?.id ?? 0;
    const fresh = date && date !== datePick.max ? [] : state.events.filter(e => e.id > newest && (!cam || e.cameraId === cam) && (!type || e.kind === type));
    if (!fresh.length && !list.some(e => !e.picture && latest.get(e.id)?.picture)) return;
    const height = document.documentElement.scrollHeight;
    list = [...fresh, ...list.map(e => latest.get(e.id) ?? e)];
    draw();
    if (scrollY > 0) scrollBy(0, document.documentElement.scrollHeight - height); // what is being read stays where it is
  } };
}

/* ---------- settings ---------- */

/** Fits any picture inside 256 pixels, so it stays sharp and light. */
async function smallLogo(file) {
  const picture = new Image(), canvas = h('canvas', { width: 256, height: 256 });
  picture.src = URL.createObjectURL(file);
  try { await picture.decode(); } finally { URL.revokeObjectURL(picture.src); }
  const width = picture.naturalWidth || 256, height = picture.naturalHeight || 256, scale = 256 / Math.max(width, height);
  canvas.getContext('2d').drawImage(picture, (256 - width * scale) / 2, (256 - height * scale) / 2, width * scale, height * scale);
  return canvas.toDataURL('image/png').split(',')[1];
}

/** What is shown, in which order and how it looks. The same for this person on every device. */
function arranger() {
  const el = h('div', { className: 'stack' });
  const change = async work => {
    const controls = box => [...box?.querySelectorAll('button, select') ?? []], had = document.activeElement;
    const part = [...el.children].findIndex(x => x.contains(had)), label = had?.getAttribute('aria-label'), at = controls(el.children[part]).indexOf(had);
    await arrange(work);
    draw();
    if (part < 0) return;
    // The controls are new: the keyboard stays on the same one, or on its row when that one is now off.
    const list = controls(el.children[part]), other = label?.replace(/^(Ẩn|Hiện)/, w => (w === 'Ẩn' ? 'Hiện' : 'Ẩn'));
    const again = label ? list.find(b => [label, other].includes(b.getAttribute('aria-label'))) : list[Math.min(at, list.length - 1)];
    (again?.disabled ? again.closest('li').querySelector('button:enabled') : again)?.focus();
  };
  const list = (key, items, info, toggle) => h('ul', { className: 'sort' }, items.map((id, i) => {
    const move = to => change(l => { const next = [...items]; next.splice(to, 0, next.splice(i, 1)[0]); l[key] = next; });
    const [text, name] = info(id), visible = !toggle || shown(toggle, id), last = toggle === 'tab' && visible && tabs().length === 1;
    return h('li', { draggable: true, className: visible ? '' : 'off', ondragstart: e => { e.dataTransfer.setData('text/plain', `${key}:${i}`); e.dataTransfer.effectAllowed = 'move'; }, ondragover: e => { e.preventDefault(); e.currentTarget.classList.add('over'); }, ondragleave: e => e.currentTarget.classList.remove('over'), ondrop: e => {
      e.preventDefault();
      const [from, n] = e.dataTransfer.getData('text/plain').split(':');
      if (from === key && +n !== i) change(l => { const next = [...items]; next.splice(i, 0, next.splice(+n, 1)[0]); l[key] = next; });
    } }, icon(name), h('span', {}, text), iconButton('chevron-up', `Đưa ${text} lên`, () => move(i - 1), { disabled: i === 0 }), iconButton('chevron-down', `Đưa ${text} xuống`, () => move(i + 1), { disabled: i === items.length - 1 }),
    toggle && iconButton(visible ? 'eye' : 'eye-off', `${visible ? 'Ẩn' : 'Hiện'} ${text}`, () => change(l => { const k = `${toggle}:${id}`; l.hidden = visible ? [...l.hidden, k] : l.hidden.filter(x => x !== k); }), { disabled: last }));
  }));
  const pick = h('input', { type: 'file', accept: 'image/*', hidden: true, onchange: async () => {
    const file = pick.files[0];
    pick.value = '';
    if (!file) return;
    try { const own = await smallLogo(file); await change(l => { l.logo = own; }); } catch { toast('Không đọc được ảnh này. Hãy thử ảnh PNG hoặc JPEG.', true); }
  } });
  function draw() {
    const l = state.layout;
    el.replaceChildren(
      h('section', {}, h('h3', {}, 'Màn hình Nhà'), h('p', { className: 'muted' }, 'Kéo để đổi thứ tự, bấm con mắt để ẩn. Trên màn hình rộng, bản đồ và camera nằm bên trái, phần còn lại bên phải.'), list('home', l.home, id => SECTIONS[id], 'home')),
      h('section', {}, h('h3', {}, 'Thanh điều hướng'), h('p', { className: 'muted' }, 'Mục đầu tiên mở khi bạn vào ứng dụng.'), list('tabs', l.tabs, id => SCREENS[id], 'tab')),
      h('section', {}, h('h3', {}, 'Giao diện'), h('div', { className: 'line' }, h('span', {}, 'Logo'), h('div', { className: 'row' }, logo(44), pick, button('', 'Chọn ảnh', () => pick.click()), l.logo && button('', 'Dùng logo gốc', () => change(x => { delete x.logo; }), { className: 'plain' }))),
        h('label', { className: 'line' }, h('span', {}, 'Sáng tối'), select([['system', 'Theo máy'], ['light', 'Sáng'], ['dark', 'Tối']], l.theme, v => change(x => { x.theme = v; }))),
        h('label', { className: 'line' }, h('span', {}, 'Ô camera'), select([['large', 'Lớn'], ['compact', 'Nhỏ']], l.tile, v => change(x => { x.tile = v; }))),
        h('div', { className: 'line' }, h('span', {}, 'Màu nhấn'), h('div', { className: 'row' }, Object.entries(ACCENTS).map(([id, label]) => h('button', { type: 'button', className: 'swatch', 'data-accent': id, 'aria-label': label, title: label, 'aria-pressed': String(l.accent === id), onclick: () => change(x => { x.accent = id; }) }, l.accent === id && icon('check')))))),
      state.cameras.length > 1 && h('section', {}, h('h3', {}, 'Thứ tự camera'), list('cameras', sortedCameras().map(c => c.id), id => [names()[id], 'cctv'])),
      h('div', {}, button('', 'Về cách sắp xếp ban đầu', async () => { if (await confirm('Đặt lại toàn bộ cách sắp xếp và giao diện? Logo của bạn được giữ nguyên.', 'Đặt lại')) change(x => Object.assign(x, structuredClone(INITIAL))); }, { className: 'plain' })));
  }
  draw();
  return el;
}

const HELP = [
  ['Camera báo không kết nối được', 'Kiểm tra camera có điện và cùng mạng với máy chủ. Mở camera đó, chọn Sửa kết nối để kiểm tra địa chỉ và mật khẩu.'],
  ['Camera không báo sự kiện', 'Máy chủ xem được hình nhưng không nhận được tin khi có người. Thường do sai mật khẩu, hoặc tài khoản camera chưa có quyền dùng ONVIF. Mở camera đó, chọn Sửa kết nối. Vài camera không có tính năng này, khi đó bạn vẫn xem trực tiếp được.'],
  ['Thêm camera của hãng khác nhau', 'Vào Camera, bấm Thêm camera. Buddy Vision tự tìm camera trong mạng. Mở Hướng dẫn theo hãng để biết cần bật gì trên từng camera.'],
  ['Bản đồ nhà hoạt động thế nào', 'Vùng màu vàng là nơi camera vừa phát hiện. Dấu chấm vàng nối các camera thấy người lần lượt. Trên điện thoại, vuốt ngang để xoay. Trên máy tính, kéo để xoay, giữ Ctrl và cuộn để phóng to. Bản đồ cho biết khu vực, không phải vị trí chính xác.'],
  ['Trợ lý Nhà nhìn thấy gì', 'Khi bạn hỏi, máy chủ chụp một ảnh từ camera và gửi tới dịch vụ AI mà quản trị viên đã chọn. AI có thể nhầm, nên đừng dùng thay cho báo động.'],
  ['Nhắc cửa, đèn và giao hàng', 'Trong Giữ nhà, quản trị viên chọn camera nhìn rõ cửa hoặc đèn rồi đặt thời gian. Khi có cảnh báo, cả nhà đều thấy. Ai bấm Để tôi lo thì người khác biết để khỏi lo nữa.'],
  ['Mất điện thoại hoặc ứng dụng tạo mã đăng nhập', 'Nhờ quản trị viên vào Cài đặt, Người dùng, và bấm hình chìa khoá cạnh tên bạn.'],
  ['Ba vai trò khác nhau ra sao', 'Người xem xem camera, sự kiện và nhận việc khi có cảnh báo. Người vận hành còn quay camera, chỉnh hình ảnh và hỏi Trợ lý Nhà. Quản trị viên quản lý camera, bản đồ, lời nhắc và người dùng.'],
];

function settings() {
  const watch = h('section', { className: 'card' }), people = h('section', { className: 'card' });
  main.className = 'settings';
  main.replaceChildren(heading('Cài đặt'), h('div', { className: 'columns even' },
    h('div', {}, h('section', { className: 'card' }, h('h2', {}, 'Cá nhân hoá'), arranger())),
    h('div', {}, h('section', { className: 'card' }, h('h2', {}, 'Tài khoản'), h('dl', {}, h('dt', {}, 'Tên'), h('dd', {}, state.user.name), h('dt', {}, 'Vai trò'), h('dd', {}, `${ROLES[state.user.role][0]}. ${ROLES[state.user.role][1]}.`)),
      button('log-out', 'Đăng xuất', e => run(e.currentTarget, async () => { await api('DELETE', '/api/session'); location.hash = ''; start(); }))),
    watch, can('admin') && people, h('section', { className: 'card' }, h('h2', {}, 'Trợ giúp'), HELP.map(([q, a]) => h('details', {}, h('summary', {}, q), h('p', {}, a)))))));
  guard(watch);
  if (can('admin')) users(people);
  return { leave: () => { main.className = ''; } };
}

const users = box => section(box, 'Người dùng', () => api('GET', '/api/users'), list => {
  const roles = Object.entries(ROLES).map(([id, [text]]) => [id, text]), path = u => `/api/users/${u.id}`;
  const provider = select([['google', 'Google'], ['entra', 'Microsoft'], ['email', 'Mã gửi qua email']], 'google', v => { hint.textContent = v === 'google' ? 'Địa chỉ email Google' : v === 'email' ? 'Địa chỉ email' : 'Mã người dùng Microsoft (Object ID), quản trị viên Entra ID xem được ở trang người dùng'; });
  const hint = h('span', {}, 'Địa chỉ email Google'), who = h('input', { type: 'text', required: true, autocomplete: 'off', spellcheck: false }), role = select(roles, 'viewer', () => {}), add = h('button', { className: 'primary' }, 'Thêm người');
  box.replaceChildren(h('h2', {}, 'Người dùng'), h('ul', { className: 'people' }, list.map(u => {
    const pick = select(roles, u.role, async v => { await run(pick, () => api('PUT', path(u), { role: v }), `${u.name}: ${ROLES[v][0]}`); users(box); }, { 'aria-label': `Vai trò của ${u.name}` });
    return h('li', {}, h('div', {}, h('strong', {}, u.name), h('small', {}, u.protected ? 'Quản trị viên, đặt trong cấu hình máy chủ' : { google: 'Google', entra: 'Microsoft', email: 'Mã gửi qua email' }[u.provider])),
      !u.protected && [pick, iconButton('key-round', `Đặt lại mã đăng nhập cho ${u.name}`, async e => { const c = e.currentTarget; if (await confirm(`Đặt lại mã đăng nhập cho ${u.name}? Lần tới, người này phải quét lại mã QR bằng ứng dụng xác thực.`, 'Đặt lại mã')) run(c, () => api('POST', `${path(u)}/reset-mfa`), 'Đã đặt lại mã đăng nhập'); }),
        iconButton('trash-2', `Xoá ${u.name}`, async e => { const c = e.currentTarget; if (await confirm(`Xoá ${u.name}? Người này bị đăng xuất ngay.`, 'Xoá người dùng')) { await run(c, () => api('DELETE', path(u)), 'Đã xoá người dùng'); users(box); } })]);
  })), h('form', { onsubmit: e => {
    e.preventDefault();
    run(add, async () => { await api('POST', '/api/users', { provider: provider.value, principal: who.value, role: role.value }); await users(box); }, 'Đã thêm người dùng');
  } }, h('h3', {}, 'Thêm người'), h('div', { className: 'pair' }, field('Đăng nhập bằng', provider), h('label', { className: 'field' }, hint, who)), h('div', { className: 'row bottom end' }, field('Vai trò', role), add)));
});

start();
