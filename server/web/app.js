import { House, ACTIVE_FOR, addRoom, bounds } from './house.js';
import { HELP, TIPS, draw as picture, optionTip, topic } from './guide.js';
import homesOf from './homes.js';
import gatewayOf from './things.js';
import manageOf from './manage.js';
import automationsOf from './automations.js';
import facesOf from './faces.js';
import peopleOf from './people.js';
import floatingOf, { canFloat } from './floating.js';
import childrenOf, { CHILD_ALERTS } from './children.js';
import { icon } from './icons.js';
import { labels } from './label.js';
import { inHome, localHost, spokes, whatIs } from './spokes.js';
import { language, locale, tr } from './i18n.js';

/* ---------- small helpers ---------- */

function h(tag, props = {}, ...children) {
  const el = document.createElement(tag);
  for (const [key, value] of Object.entries(props)) {
    if (value === undefined || value === false) continue;
    if (key.startsWith('on')) el.addEventListener(key.slice(2), value);
    else if (key in el && key !== 'list' && key !== 'form') el[key] = value;
    else el.setAttribute(key, value === true ? '' : value);
  }
  if (/^(INPUT|TEXTAREA)$/.test(tag.toUpperCase()) && 'value' in props) el.defaultValue = el.value; // filled in here, not typed: see the 'change' of narrow and phone
  el.append(...children.flat(Infinity).filter(c => c !== undefined && c !== null && c !== false));
  return el;
}

const button = (name, text, onclick, props = {}) => h('button', { type: 'button', onclick, ...props }, name && icon(name), text && h('span', {}, text));
const iconButton = (name, label, onclick, props = {}) => button(name, '', onclick, { 'aria-label': label, title: label, className: 'plain square', ...props });
const copyButton = (label, value, { told, ...props } = {}) => button('copy', label, e => run(e.currentTarget, async () => { try { await navigator.clipboard.writeText(value.call?.() ?? value); } catch { throw new Refused(tr('Trình duyệt không cho sao chép. Hãy chọn chữ rồi sao chép bằng tay.')); } }, tr`Đã sao chép: ${told ?? (value.length < 40 ? value : tr('lệnh kết nối'))}`), props);
const copySign = (label, value) => copyButton('', value, { className: 'plain square', 'aria-label': label, title: label });
/** "Try again" for something that could not be loaded. When the server is back it is pressed by itself. */
const again = (load, props) => button('refresh-cw', tr('Thử lại'), () => load(), { 'data-retry': '', ...props });
const field = (label, control, hint) => h('label', { className: 'field' }, h('span', {}, label), control, hint && h('small', {}, hint));
const select = (options, value, onchange, props = {}) => {
  const el = h('select', { onchange: () => onchange(el.value), ...props }, options.map(([v, text]) => h('option', { value: v }, text)));
  el.value = value;
  return el;
};
const empty = (name, title, text, ...actions) => h('div', { className: 'empty' }, icon(name), h('h2', {}, title), text && h('p', {}, text), h('div', { className: 'row' }, actions));

class Refused extends Error {}

async function api(method, path, body, heard) {
  let response;
  try {
    response = await fetch(path, { method, headers: !body || body instanceof FormData ? undefined : { 'Content-Type': body instanceof Blob ? body.type : 'application/json' }, body: body instanceof Blob || body instanceof FormData ? body : body && JSON.stringify(body) });
  } catch {
    state.offline = true;
    throw Object.assign(new Refused(tr('Không kết nối được tới máy chủ. Hãy kiểm tra mạng.')), { offline: true });
  }
  if (response.ok) heard?.(response.headers);
  if (response.ok) return response.headers.get('Content-Type')?.includes('json') ? response.json() : response;
  const error = await response.json().catch(() => ({ message: tr('Máy chủ không trả lời đúng. Hãy thử lại sau.') }));
  if (error.code === 'signed_out' && state.user) { state.user = null; start(); }
  if (error.code === 'ai_consent') {
    if (!await confirm(tr('Cho phép gửi hình tới dịch vụ AI?'), tr('Đồng ý'), error.message)) throw Object.assign(new Refused(tr('Bạn chưa cho phép gửi hình tới dịch vụ AI, nên việc này chưa làm được. Đổi ý lúc nào cũng được trong Cài đặt, mục Dịch vụ AI.')), { calm: true });
    await api('PUT', '/api/ai-consent', { allowed: true });
    state.user.aiAllowed = true;
    return api(method, path, body, heard);
  }
  throw Object.assign(new Refused(error.message), { code: error.code });
}

const toastEl = document.getElementById('toast');
let toastTimer;
function toast(text, failed, link) {
  const el = toastEl;
  ([...document.querySelectorAll('dialog[open]')].at(-1) ?? document.body).append(el); // an open dialog covers everything outside it
  el.setAttribute('role', failed ? 'alert' : 'status');
  const [say, to] = link || [], hide = () => { el.className = ''; };
  el.replaceChildren(text, !link ? '' : typeof to === 'string' ? h('a', { href: to, onclick: hide }, say) : h('button', { type: 'button', onclick: () => { hide(); to(); } }, say));
  el.className = failed ? 'show failed' : 'show';
  clearTimeout(toastTimer);
  toastTimer = setTimeout(() => { el.className = ''; }, failed || link ? 8000 : 3500);
}
const told = text => h('p', { className: 'failed told', id: 'told', role: 'alert' }, icon('triangle-alert'), h('span', {}, text));
/** Says under a field what is wrong with it, until something else is typed. */
function blame(el, text) {
  const note = told(text);
  el.after(note);
  el.setAttribute('aria-invalid', 'true');
  el.setAttribute('aria-describedby', 'told');
  el.focus();
  el.addEventListener('input', () => { note.remove(); el.removeAttribute('aria-invalid'); el.removeAttribute('aria-describedby'); }, { once: true });
}
addEventListener('recovered', () => document.querySelectorAll('.told[data-offline]').forEach(x => x.remove()));
/** Another choice was made, so what was wrong before may not matter any more. */
const settle = part => part.closest('form')?.querySelector('[aria-invalid]')?.dispatchEvent(new Event('input'));
/** The browser's own bubble speaks the browser's language, not the app's. */
document.addEventListener('invalid', e => {
  const el = e.target, v = el.validity;
  if (!el.form || el.type === 'checkbox' || el.type === 'file') return;
  e.preventDefault();
  if (el !== [...el.form.elements].find(x => x.willValidate && !x.validity.valid)) { // words under the first one are enough
    el.setAttribute('aria-invalid', 'true');
    return el.addEventListener('input', () => el.removeAttribute('aria-invalid'), { once: true });
  }
  el.form.querySelector('.told')?.remove();
  for (const old of el.form.querySelectorAll('[aria-invalid]')) old.removeAttribute('aria-invalid');
  blame(el, v.valueMissing ? el.tagName === 'SELECT' ? tr('Hãy chọn một mục.') : tr('Hãy điền ô này.') : v.typeMismatch && el.type === 'email' ? tr('Địa chỉ email chưa đúng.')
    : v.rangeUnderflow || v.rangeOverflow ? tr`Hãy nhập số từ ${el.min} đến ${el.max}.` : tr('Nội dung ô này chưa đúng dạng.'));
}, true);


/** Runs work for a control: it is off while busy, and a failure is told, never swallowed. A form keeps its failure in view, at the field in question. */
async function run(control, work, done) {
  const form = control?.matches('form button:not([type=button])') && control.closest('form');
  for (const old of form ? form.querySelectorAll('[aria-invalid]') : []) old.removeAttribute('aria-invalid');
  let asked = form && form.querySelector('[data-asked]');
  form && form.querySelector('.told')?.remove();
  control?.setAttribute('aria-busy', 'true'); // not disabled, which would drop the keyboard's place
  try {
    const value = await work();
    if (done) toast(done);
    return value;
  } catch (error) {
    if (!(error instanceof Refused)) console.error(error);
    const text = error instanceof Refused ? error.message : tr('Trang gặp lỗi. Hãy tải lại.');
    if (!form?.isConnected || error.calm) return void toast(text, !error.calm, error.calm && [tr('Mở Dịch vụ AI'), '#/settings/ai']);
    if (error.offline) asked = null; // what was typed is not at fault
    if (error.code === 'account') asked = [...form.querySelectorAll('[type=password]')].find(x => x.checkVisibility()) ?? asked;
    if (asked) return blame(asked, text);
    const row = control.closest('.row') ?? control;
    const note = told(text);
    if (error.offline) note.dataset.offline = '';
    if (row === form) form.append(note); else row.before(note);
  } finally { control?.removeAttribute('aria-busy'); }
}
for (const type of ['click', 'submit']) {
  addEventListener(type, e => { if ((e.submitter ?? e.target).closest?.('[aria-busy=true]')) { e.preventDefault(); e.stopImmediatePropagation(); } }, true);
}

const nameOf = el => el.getAttribute('aria-label') || el.closest('label')?.textContent || el.textContent;
/** After a part was built anew the keyboard goes on from the same control, or from the heading when that one is gone. */
function refocus(box, had, name) {
  if (had.isConnected || document.activeElement !== document.body && document.activeElement !== document.querySelector('dialog[open]')) return;
  const to = [...box.querySelectorAll(had.tagName)].find(x => nameOf(x) === name && x.checkVisibility()) ?? box.querySelector('h1, h2');
  if (to?.matches('h1, h2')) to.tabIndex = -1;
  to?.focus({ preventScroll: true });
}
function keepFocus(box, draw) {
  const had = document.activeElement, name = box.contains(had) && had !== box && nameOf(had);
  draw();
  if (name) refocus(box, had, name);
}

/** With { guarded } the person is asked before typed changes are thrown away; a function says if there are any. */
function dialog(title, content, onclose, { guarded } = {}) {
  let dirty = false;
  const had = document.activeElement, opener = had.closest('.menu')?.previousElementSibling ?? had, name = nameOf(opener); // a menu is closed by now, its button is not
  const leave = async e => {
    if (e.type === 'cancel' && e.target !== el) return; // a file picker inside was closed, not the dialog
    e.preventDefault();
    if (!(typeof guarded === 'function' ? guarded() : dirty) || await confirm(tr('Bỏ các thay đổi chưa lưu?'), tr('Bỏ thay đổi'))) el.close();
  };
  const el = h('dialog', { 'aria-label': title, oncancel: leave, oninput: () => { dirty = !!guarded; }, onclose: async e => {
    if (e.target !== el) return;
    if (el.contains(toastEl)) document.body.append(toastEl);
    el.remove();
    await onclose?.();
    if (opener !== had && document.activeElement === document.body) opener.focus();
    if (opener !== document.body && main?.isConnected) refocus(main, opener, name);
  } }, h('header', {}, h('h2', {}, title), iconButton('x', tr('Đóng'), leave)), content);
  document.body.append(el);
  el.showModal();
  return el;
}

/** Asks before something. With an explanation it is a request for consent, not a warning, unless something is lost by it. */
const confirm = (question, action, why, loses = !why) => new Promise(resolve => {
  if (!why) [, question, why] = /^(.*?\?)\s+(\S.*)$/s.exec(question) ?? [, question]; // the question is the title, what follows from it stands below
  const el = dialog(question, h('div', { className: 'stack' }, why && h('p', {}, why), h('div', { className: 'row end' }, button('', loses ? tr('Huỷ') : tr('Không'), () => el.close()),
    button('', action, () => { resolve(true); el.close(); }, { className: loses ? 'danger' : 'primary' }))), () => resolve(false));
});

const clock = seconds => new Date(seconds * 1000).toLocaleTimeString(locale, { hour: '2-digit', minute: '2-digit' });
const when = seconds => new Date(seconds * 1000).toDateString() === new Date().toDateString() ? tr`lúc ${clock(seconds)}` : `${clock(seconds)}, ${new Date(seconds * 1000).toLocaleDateString(locale, { weekday: 'short', day: 'numeric', month: 'numeric' })}`;
/** Rebuilds a part only when what it shows has changed, so focus and screen readers are left alone. */
const refresh = (el, data, build) => {
  const key = JSON.stringify(data);
  if (el.dataset.key === key) return;
  el.dataset.key = key;
  el.replaceChildren(...[build()].flat(Infinity).filter(Boolean));
};
const day = seconds => new Date(seconds * 1000).toLocaleDateString(locale, { weekday: 'long', day: 'numeric', month: 'long' });
const now = () => Date.now() / 1000;
const dayName = seconds => { const d = new Date(seconds * 1000).toDateString(); return d === new Date().toDateString() ? tr`Hôm nay, ${day(seconds)}` : d === new Date(Date.now() - 864e5).toDateString() ? tr`Hôm qua, ${day(seconds)}` : day(seconds); };

/* ---------- state ---------- */

const KINDS = {
  person: [tr('Có người'), 'footprints'], vehicle: [tr('Có xe'), 'car'], pet: [tr('Có thú cưng'), 'paw-print'], face: [tr('Có khuôn mặt'), 'scan-face'],
  line: [tr('Vượt hàng rào ảo'), 'fence'], intrusion: [tr('Xâm nhập vùng'), 'shield-alert'], tamper: [tr('Camera bị che hoặc xoay'), 'triangle-alert'], motion: [tr('Có chuyển động'), 'activity'],
};
const kind = k => KINDS[k] ?? KINDS.motion;
const ROLES = { viewer: [tr('Người xem'), tr('Xem camera, sự kiện và nhận việc khi có cảnh báo')], operator: [tr('Người vận hành'), tr('Xem, quay camera và chỉnh hình ảnh')], admin: [tr('Quản trị viên'), tr('Toàn quyền, gồm camera và người dùng')] };
const SCREENS = { home: [tr('Nhà'), 'house'], cameras: [tr('Camera'), 'cctv'], events: [tr('Sự kiện'), 'bell'] };
/** Places from large to small: one only holds smaller ones, and a level may be left out. */
const PLACES = { site: [tr('Địa điểm', 1), 'map-pin', 1], building: [tr('Toà nhà'), 'building-2', 2], floor: [tr('Tầng'), 'layers', 3], room: [tr('Phòng'), 'door-closed', 4], open: [tr('Khoảng trống'), 'trees', 4] };
const SUBJECTS = { person: [tr('Người'), 'person-standing', tr('Đây là ai?')], vehicle: [tr('Xe'), 'car', tr('Đây là xe nào?')], pet: [tr('Vật nuôi'), 'paw-print', tr('Đây là con nào?')], object: [tr('Đồ vật'), 'package', tr('Đây là gì?')] };
const SECTIONS = { map: [tr('Bản đồ nhà'), 'box'], cameras: [tr('Camera'), 'cctv'], assistant: [tr('Trợ lý nhà'), 'sparkles'], events: [tr('Vừa xảy ra'), 'bell'] };
const WATCHES = {
  door: [tr('Cửa, cổng'), 'door-open'], shutter: [tr('Cửa cuốn'), 'warehouse'], light: [tr('Đèn'), 'lightbulb'], delivery: [tr('Giao hàng'), 'package'], person: [tr('Có người'), 'person-standing'], route: [tr('Đi từ camera này sang camera khác'), 'footprints'], laundry: [tr('Đồ đang phơi gặp mưa'), 'cloud-rain'],
};
const ENVIRONMENTS = { indoor: tr('Trong nhà'), outdoor: tr('Ngoài trời') };
const ACCENTS = { blue: tr('Xanh logo'), green: tr('Xanh rêu'), clay: tr('Đất nung'), brown: tr('Nâu ấm'), graphite: tr('Than chì') };
const INITIAL = { home: Object.keys(SECTIONS), tabs: Object.keys(SCREENS), hidden: [], cameras: [], tile: 'large', theme: 'system', accent: 'blue' };

/** The person's own logo, or the app's. */
const logo = (size, own = state.layout.logo) => h('img', { className: own ? 'logo own' : 'logo', src: own ? `data:image/png;base64,${own}` : 'icon.png', alt: '', width: size, height: size });

const state = { user: null, layout: INITIAL, cameras: [], places: [], subjects: [], events: [], questions: { enabled: false, questions: [] }, map: { surfaces: [], pins: [] }, alerts: [], updated: 0, offline: false, homes: { homes: [] }, gadgets: [], rhythm: { people: [], shared: [] }, homesAt: 0, children: { children: [], adults: [], problem: '' }, childrenAt: 0 };
const app = document.getElementById('app');
const can = role => ['viewer', 'operator', 'admin'].indexOf(state.user?.role) >= ['viewer', 'operator', 'admin'].indexOf(role);
const shown = (area, name) => !state.layout.hidden.includes(`${area}:${name}`);
const tabs = () => state.layout.tabs.filter(t => shown('tab', t));
const sortedCameras = () => {
  const place = id => { const i = state.layout.cameras.indexOf(id); return i < 0 ? Infinity : i; };
  return [...state.cameras].sort((a, b) => place(a.id) - place(b.id) || 0);
};
/** The places as a list to read from top to bottom, each with how deep it lies. */
const tree = (parent = 0, depth = 0) => state.places.filter(p => p.parentId === parent).flatMap(p => [{ ...p, depth }, ...tree(p.id, depth + 1)]);
const inside = id => new Set([id, ...tree(id).map(p => p.id)]);
const place = id => state.places.find(p => p.id === id);
const placeChain = id => { const p = place(id); return p ? [...placeChain(p.parentId), p.id] : []; };
const placePath = id => placeChain(id).map(x => place(x).name);
const placeOf = cam => (place(cam.placeId) ? cam.placeId : 0);
const indented = nodes => nodes.map(p => [String(p.id), '\u2003'.repeat(p.depth) + p.name]);
const standing = () => state.alerts.filter(a => !a.endedAt).sort((a, b) => !!a.takenBy - !!b.takenBy); // what nobody has taken yet comes first
const plain = text => text.normalize('NFD').replace(/\p{M}/gu, '').replace(/đ/gi, 'd').toLowerCase(); // typing without accents still finds a name
const narrow = matchMedia('(max-width: 1180px)'), phone = matchMedia('(max-width: 640px)');
const activeEvent = id => state.events.find(e => (!id || e.cameraId === id) && !lost(e.cameraId) && now() - e.at < ACTIVE_FOR);

function applyLook() {
  const { theme, accent } = state.layout;
  document.documentElement.dataset.accent = accent;
  if (theme === 'system') delete document.documentElement.dataset.theme; else document.documentElement.dataset.theme = theme;
  for (const bar of document.querySelectorAll('meta[name=theme-color]')) bar.content = getComputedStyle(document.body).backgroundColor; // the phone's status bar follows the chosen mode
}

async function arrange(change) {
  const before = state.layout, next = structuredClone(before);
  change(next);
  state.layout = next;
  applyLook();
  drawNav();
  const saved = await run(null, async () => { try { return await api('PUT', '/api/layout', next); } catch (error) { if (error instanceof Refused) error.message = `${tr('Chưa đổi được.')} ${error.message}`; throw error; } });
  if (!saved) { state.layout = before; applyLook(); drawNav(); }
  return saved;
}

async function loadAll() {
  [state.layout, state.cameras, state.map, state.places, state.subjects] = await Promise.all(['layout', 'cameras', 'map', 'places', 'subjects'].map(x => api('GET', `/api/${x}`)));
  applyLook();
  await Promise.all([poll(), homes.load().catch(() => {}), children.load().catch(() => {}), flows.load().catch(() => {})]); // the rest works without it
}

/** The browser's tab says which screen it is, and how much is waiting. */
function drawTitle() {
  const waiting = standing().filter(a => !a.takenBy).length, here = main?.dataset.title;
  document.title = (waiting ? `(${waiting}) ` : '') + (here ? `${here} · ` : '') + 'Buddy Vision';
}

async function poll() {
  try {
    [state.cameras, state.events, state.questions, state.alerts] = await Promise.all([api('GET', '/api/cameras'), api('GET', '/api/events'), api('GET', '/api/questions'), api('GET', '/api/alerts')]);
    state.updated = now();
    if (state.offline) { // back again
      state.offline = false;
      dispatchEvent(new Event('recovered'));
      main?.querySelectorAll('[data-retry]').forEach(b => b.click());
    }
  } catch { state.offline = true; } // shown on every screen; the next try is seconds away
  const waiting = standing().filter(a => !a.takenBy).length, badge = nav?.querySelector('.count');
  drawTitle();
  if (badge) { badge.hidden = !waiting; badge.textContent = waiting; badge.setAttribute('aria-label', tr`${waiting} việc cần xem`); }
  document.getElementById('offline').hidden = !state.offline;
}

/* ---------- frame and routing ---------- */

let view = {}, nav, main;

const isDark = () => (state.layout.theme === 'system' ? matchMedia('(prefers-color-scheme: dark)').matches : state.layout.theme === 'dark');

/** One tap between light and dark. Cài đặt shows the same choice, and can hand it back to the device. */
function look() {
  const dark = isDark(), text = dark ? tr('Nền sáng') : tr('Nền tối');
  return h('button', { type: 'button', className: 'look', title: text, onclick: e => {
    const top = e.currentTarget.closest('#look');
    const auto = state.layout.theme === 'system', back = () => arrange(l => { l.theme = 'system'; }).then(() => { view.looked?.(); view.tick?.(); });
    arrange(l => { l.theme = dark ? 'light' : 'dark'; }).then(() => { view.looked?.(); if (auto) toast(tr('Không còn đổi sáng tối theo máy.'), false, [tr('Theo máy như cũ'), back]); });
    (top ?? nav).querySelector('.look').focus(); // the button is a new one
    view.tick?.();
  } }, icon(dark ? 'sun' : 'moon'), h('span', {}, text));
}

/** The bar on a phone has room for five. Without a place there, the flows are one press away on the first screen. */
const flowsInNav = () => flows.pinned.length > 0 && (!phone.matches || tabs().length < 3);

function drawNav() {
  if (!nav) return;
  const here = { camera: 'cameras', known: 'events', ...can('admin') && { counter: 'settings', monitor: 'manage' }, ...phone.matches && { monitor: 'home', homes: 'home', manage: 'home', children: 'home', counter: 'settings', ...!flowsInNav() && { flows: 'home' } } }[location.hash.split(/[/?]/)[1]] ?? (location.hash.split(/[/?]/)[1] || tabs()[0]);
  const waiting = standing().filter(a => !a.takenBy).length;
  const link = (id, [text, name]) => h('a', { href: `#/${id}`, 'aria-current': here === id ? 'page' : undefined }, icon(name), h('span', {}, text), id === tabs()[0] && h('b', { className: 'count', hidden: !waiting, 'aria-label': tr`${waiting} việc cần xem` }, waiting));
  nav.replaceChildren(...[h('a', { href: '#/', className: 'brand' }, logo(36), h('span', {}, 'Buddy Vision')),
    ...tabs().map(t => link(t, SCREENS[t])), children.worth() && !phone.matches ? link('children', [tr('An toàn cho bé'), 'baby']) : '', homes.worth() && !phone.matches ? link('homes', [tr('Địa điểm'), 'map-pin']) : '', can('admin') && !phone.matches ? link('manage', [tr('Quản trị'), 'network']) : '', flowsInNav() ? link('flows', [tr('Tự động hoá'), 'workflow']) : '', !can('admin') && flows.used && !phone.matches ? link('counter', [tr('Màn hình quầy'), 'monitor']) : '', h('div', { className: 'gap' }), look(), link('help', [tr('Trợ giúp'), 'circle-help']), link('settings', [tr('Cài đặt'), 'settings'])].flat());
  document.getElementById('look').replaceChildren(look()); // on a phone it is at the top, the bar below is full
}

async function start() {
  view.leave?.();
  view = {};
  nav = null;
  const failed = (box, error) => {
    const told = empty('wifi-off', tr('Chưa tải được dữ liệu'), error.message, button('refresh-cw', tr('Thử lại'), start, { className: 'primary' }));
    box.replaceChildren(told);
    setTimeout(() => told.isConnected && start(), 8000);
  };
  try { ({ user: state.user, ai: state.ai, pushKey: state.pushKey } = await api('GET', '/api/session')); } catch (error) { return error.offline ? failed(app, error) : login(); }
  nav = h('nav', { 'aria-label': tr('Chính') });
  main = h('main', { id: 'main', tabIndex: -1 }, h('p', { className: 'loading' }, tr('Đang tải nhà của bạn')));
  app.replaceChildren(h('a', { className: 'skip', href: '#main', onclick: e => { e.preventDefault(); main.focus(); } }, tr('Tới nội dung chính')), nav, h('div', { id: 'look' }), main,
    h('p', { id: 'offline', role: 'status', hidden: true }, icon('wifi-off'), tr('Mất kết nối tới máy chủ. Đang thử lại.')));
  try { await loadAll(); } catch (error) {
    return failed(main, error);
  }
  route();
  view.land?.(partOf(location.hash));
  keepNotifying();
}

/* ---------- notifications on this device ---------- */

const worker = navigator.serviceWorker?.register('sw.js').catch(() => undefined);
const canNotify = 'serviceWorker' in navigator && 'PushManager' in window && 'Notification' in window;
const appleHint = /iPhone|iPad/.test(navigator.userAgent) || (navigator.platform === 'MacIntel' && navigator.maxTouchPoints > 1); // an iPad says it is a Mac
let install;
addEventListener('beforeinstallprompt', e => { e.preventDefault(); install = e; });

const subscription = async () => canNotify ? (await worker)?.pushManager.getSubscription() : undefined;
const register = (sub, first) => api('POST', '/api/browsers', { ...sub.toJSON(), try: first });

/** After a new sign-in the server has forgotten this browser, so tell it again. */
async function keepNotifying() {
  try {
    const sub = await subscription();
    if (sub) await register(sub, false);
  } catch (error) { console.error(error); }
}

async function notify(on) {
  const old = await subscription();
  if (!on) {
    await old?.unsubscribe();
    return api('DELETE', '/api/browsers');
  }
  if (await Notification.requestPermission() !== 'granted') throw new Refused(tr('Trình duyệt đang chặn thông báo. Hãy cho phép Buddy Vision trong phần cài đặt trang web của trình duyệt.'));
  await old?.unsubscribe(); // it may belong to an earlier server key
  const at = await worker;
  if (!at) throw new Refused(tr('Trình duyệt này đang chặn thông báo. Hãy thử cửa sổ thường, không ẩn danh.'));
  const sub = await at.pushManager.subscribe({ userVisibleOnly: true, applicationServerKey: state.pushKey })
    .catch(() => { throw new Refused(tr('Trình duyệt chưa đăng ký được thông báo. Hãy kiểm tra mạng rồi thử lại.')); });
  try { await register(sub, true); } catch (error) { await sub.unsubscribe(); throw error; }
}

function thisDevice() {
  const blocked = canNotify && Notification.permission === 'denied';
  const on = h('input', { type: 'checkbox', className: 'switch', disabled: true, onchange: async () => {
    await run(on, () => notify(on.checked));
    on.checked = !!await subscription();
  } });
  if (canNotify && state.pushKey) subscription().then(sub => { on.checked = !!sub; on.disabled = blocked && !sub; });
  const standalone = matchMedia('(display-mode: standalone)').matches || navigator.standalone;
  return h('section', { className: 'card' }, h('h2', {}, icon('bell'), tr('Trên thiết bị này'), helpLink('no-notifications')),
    canNotify ? h('label', { className: 'line' }, h('span', {}, tr('Báo khi trong nhà có việc')), on) : !appleHint && h('p', {}, tr('Trình duyệt này chưa hỗ trợ thông báo. Hãy thử Chrome, Edge, Firefox hoặc Safari.')),
    blocked && h('p', { className: 'failed' }, tr('Trình duyệt đang chặn thông báo. Hãy cho phép Buddy Vision trong phần cài đặt trang web của trình duyệt.')),
    canNotify && h('p', { className: 'muted' }, tr('Cảnh báo tới cả khi bạn đã đóng Buddy Vision.')),
    !standalone && appleHint && h('p', {}, tr('Để nhận thông báo trên iPhone hoặc iPad: bấm Chia sẻ, chọn Thêm vào MH chính, rồi mở Buddy Vision từ biểu tượng mới.')),
    !standalone && install && button('plus', tr('Cài lên thiết bị'), async e => { const c = e.currentTarget; install.prompt(); if ((await install.userChoice).outcome === 'accepted') c.remove(); install = undefined; }));
}

function route() {
  if (!state.user || !nav) return;
  view.leave?.();
  view = {};
  const [where, query] = location.hash.split('?'), [, name, id] = where.split('/');
  drawNav();
  const screens = { home, cameras, events, settings, help, camera, known, homes: () => homes.page(main), children: (id, q) => children.page(main, +q.get('skip')), skip: id => location.replace(`#/${can('admin') ? 'settings/automations' : 'children'}?skip=${id}`), flows: flows.menu, ...can('operator') && { counter: flows.counter }, ...can('admin') && { monitor, manage: id => manage.page(main, id) } };
  keepFocus(main, () => { view = (name ? Object.hasOwn(screens, name) ? screens[name] : ['monitor', 'manage'].includes(name) ? forAdmins : missing : screens[tabs()[0]])(id && decodeURIComponent(id), new URLSearchParams(query)) ?? {}; });
  main.dataset.title = view.title ?? (name && name !== 'home' ? main.querySelector('h1')?.textContent ?? '' : '');
  drawTitle();
}

const forAdmins = () => void main.replaceChildren(empty('lock', tr('Trang này dành cho quản trị viên'), tr('Hãy nhờ quản trị viên của nhà nếu bạn cần dùng.'), h('a', { className: 'button primary', href: '#/' }, tr('Về trang đầu'))));
const missing = () => void main.replaceChildren(empty('circle-help', tr('Không có trang này'), tr('Địa chỉ có thể đã gõ sai hoặc đã đổi.'), h('a', { className: 'button primary', href: '#/' }, tr('Về trang đầu'))));

/** What was typed into a settings form and not saved: going away asks first. A form that was saved or redrawn is gone from the page. */
const typed = new Set(), unsaved = () => [...typed].some(x => x.isConnected);
addEventListener('input', e => { if (e.target.closest?.('.settings form') && !e.target.closest('dialog')) typed.add(e.target.closest('form')); });
const partOf = hash => /^#\/settings\/(\w+)/.exec(hash)?.[1];
addEventListener('hashchange', async e => { // links, the browser's Back and typed addresses alike; before visit() below
  if (view.land?.(partOf(location.hash))) return e.stopImmediatePropagation(); // still on the same page, where nothing is lost
  if (!unsaved()) return typed.clear();
  e.stopImmediatePropagation();
  const to = location.hash;
  history.replaceState(null, '', new URL(e.oldURL).hash || '#/');
  if (!await confirm(tr('Bỏ các thay đổi chưa lưu?'), tr('Bỏ thay đổi'))) return;
  typed.clear();
  location.hash = to || '#/';
});
addEventListener('beforeunload', e => { if (unsaved()) e.preventDefault(); });

/** Going to another screen starts at its top, and a screen reader hears its name. */
function visit() {
  for (const el of document.querySelectorAll('dialog[open]')) el.close(); // the browser's Back leaves a dialog too
  toastEl.className = ''; // what it said was about the screen before
  route();
  scrollTo(0, 0);
  const title = main?.querySelector('h1');
  if (!title) return;
  title.tabIndex = -1;
  title.focus({ preventScroll: true });
  view.land?.(partOf(location.hash));
}
addEventListener('hashchange', visit);
navigator.serviceWorker?.addEventListener('message', e => { if (e.data?.open) location.hash = e.data.open; }); // a notification was pressed
/** "/" goes to the screen's search or question box, as on most sites. */
addEventListener('keydown', e => {
  if (e.key !== '/' || e.ctrlKey || e.metaKey || e.target.closest?.('input, select, textarea, dialog')) return;
  const box = main?.querySelector('input[type=search], .ask input');
  if (box) { e.preventDefault(); box.focus(); }
});
for (const size of [narrow, phone]) size.addEventListener('change', () => {
  if (!state.user || document.querySelector('dialog[open]')) return;
  if (view.resized) { drawNav(); view.resized(); } else if (![...main.querySelectorAll('input, textarea')].some(x => x.value !== x.defaultValue)) route(); // nothing typed is lost
});
/**
 * A page can stay open for weeks, and a phone brings back old copies of it. When the server has a newer version the page
 * loads it by itself, once for each version, when nothing would be lost.
 */
async function renew() {
  if (document.hidden || state.offline || window.documentPictureInPicture?.window) return; // loading again would close the floating window
  const mine = document.querySelector('meta[name=version]').content;
  const got = await fetch('app.js', { method: 'HEAD', cache: 'no-store' }).then(r => (r.ok ? r.headers.get('ETag')?.split('"')[1] : ''), () => '');
  if (!got || got === mine || sessionStorage.renewed === got || unsaved() || document.fullscreenElement || document.querySelector('dialog[open], .replaying, input:focus, textarea:focus') || [...document.querySelectorAll('input, textarea')].some(x => x.value !== x.defaultValue)) return;
  sessionStorage.renewed = got;
  location.reload();
}
renew();
setInterval(renew, 60000);
document.addEventListener('visibilitychange', renew);
addEventListener('pageshow', e => { if (e.persisted) renew(); });
addEventListener('recovered', renew);

setInterval(async () => {
  if (!nav || document.hidden) return;
  await poll();
  view.tick?.();
  floating.tick();
}, 5000);
matchMedia('(prefers-color-scheme: dark)').addEventListener('change', () => { applyLook(); drawNav(); view.tick?.(); });

const heading = (title, ...actions) => h('header', { className: 'top' }, fromHome() ? h('div', { className: 'row' }, h('a', { className: 'button plain square', href: '#/', 'aria-label': tr('Về trang đầu'), title: tr('Về trang đầu') }, icon('arrow-left')), h('h1', {}, title)) : h('h1', {}, title), h('div', { className: 'row' }, actions));
/** On a phone these pages have no tab of their own, only a line on the first screen. */
const fromHome = () => phone.matches && (/^#\/(homes|children|manage)\b/.test(location.hash) || (/^#\/flows\b/.test(location.hash) && !flowsInNav()));

/** The names stay in their own language, so nobody has to read the other one to find them. */
const languagePick = () => {
  const el = select([['vi', 'Tiếng Việt'], ['en', 'English']], language, () => run(el, async () => { await api('POST', '/api/language', { language: el.value }); location.reload(); }), { 'aria-label': 'Ngôn ngữ, Language' });
  return el;
};

async function login() {
  floating.close();
  lastPictures.clear(); // the next person may not be allowed to see them
  const box = h('div', { className: 'login' }, logo(80, ''), h('h1', {}, 'Buddy Vision'), h('p', {}, tr('Mọi camera trong nhà, trên một bản đồ.')));
  app.replaceChildren(h('div', { className: 'language' }, languagePick()), box);
  try {
    const { providers } = await api('GET', '/api/info');
    box.append(...providers.map(p => h('a', { className: 'button', href: `/auth/${p.id}/start?web` }, tr`Đăng nhập bằng ${p.name}`)),
      h('small', {}, providers.some(p => p.id === 'passkey') ? tr('Passkey không cần thêm mã. Các cách khác cần mã từ ứng dụng xác thực. Chưa có quyền vào? Hãy nhờ quản trị viên thêm tài khoản của bạn.') : tr('Bạn sẽ cần thêm mã từ ứng dụng xác thực. Chưa có quyền vào? Hãy nhờ quản trị viên thêm tài khoản của bạn.')));
  } catch (error) { box.append(h('p', { role: 'alert' }, error.message), button('refresh-cw', tr('Thử lại'), start, { className: 'primary' })); }
}

/** The address of a camera's screen, with other cameras beside it (ids and commas) or the moment to look back at. */
const cameraHref = (id, more) => `#/camera/${encodeURIComponent(id)}${more ? `?${new URLSearchParams(more)}` : ''}`;

/* ---------- pictures ---------- */

/** The latest picture of each camera, so that coming back to a page shows something at once. */
const lastPictures = new Map();

/* The eye covers a camera for the whole household. The server holds back the pictures; this only asks for it and says so. */

const covered = id => state.cameras.find(c => c.id === id)?.private;
const coverText = c => [c.by ? tr`${c.by} che ${when(c.since)}` : tr`Che ${when(c.since)}`, c.until > 0 && tr`Tự mở lại ${when(c.until)}`].filter(Boolean).map(text => h('span', {}, text));

/** Covers a camera, for so many minutes or until somebody opens it (0), or opens it (null). */
async function setCover(cam, minutes) {
  const path = `/api/cameras/${encodeURIComponent(cam.id)}/privacy`, send = sure => api('PUT', path, { minutes, sure });
  const got = minutes === null ? await api('DELETE', path) : await send(false).catch(async error => {
    if (error.code !== 'child_watch') throw error;
    return await confirm(tr`Che ${cam.name}?`, tr('Vẫn che'), error.message) ? send(true) : null;
  });
  if (!got) return;
  const mine = state.cameras.find(c => c.id === cam.id);
  if (mine) mine.private = got.private;
  view.tick?.();
  if (got.private) toast(tr`Đã che ${cam.name}. Cả nhà không xem được và camera này không báo sự kiện.`, false, [tr('Mở lại'), () => setCover(cam, null).catch(error => toast(error.message, true))]);
}

function eye(cam) {
  const el = iconButton('eye', '', () => run(el, () => setCover(cam, covered(cam.id) ? null : 0)), { className: 'eye' });
  const tick = () => refresh(el, !!covered(cam.id), () => {
    el.ariaPressed = !!covered(cam.id);
    el.title = covered(cam.id) ? tr('Mở lại camera') : tr('Che camera');
    el.ariaLabel = tr`Che riêng tư ${cam.name}`;
    return icon(covered(cam.id) ? 'eye-off' : 'eye');
  });
  tick();
  return { el, tick };
}

/** A camera picture that says how old it is. An old picture never passes for the current one. */
function snapshot(cam) {
  const img = h('img', { alt: tr`Hình từ ${cam.name}`, hidden: true }), note = h('p', {}, tr('Đang lấy hình')), time = h('time');
  const el = h('div', { className: 'picture' }, img, note, time);
  let url;
  const show = ({ blob, at }) => {
    if (url) URL.revokeObjectURL(url);
    img.src = url = URL.createObjectURL(blob);
    [img.hidden, note.hidden, time.textContent] = [false, true, tr`Ảnh lúc ${clock(at)}`];
  };
  const last = lastPictures.get(cam.id);
  if (last && now() - last.at < 600 && !covered(cam.id)) show(last);
  let hidden, asked;
  /** The server's last picture, for someone who just opened the app: the camera takes a moment for a new one. */
  const before = async () => {
    try {
      const response = await api('GET', `/api/cameras/${encodeURIComponent(cam.id)}/snapshot?last`);
      if (response.status !== 200) return;
      const at = now() - response.headers.get('X-Picture-Age'), blob = await response.blob();
      if (!asked && !covered(cam.id)) show({ blob, at });
    } catch { /* the new picture tells what is wrong */ }
  };
  const load = async () => {
    const cover = covered(cam.id);
    hidden = JSON.stringify(cover);
    if (cover) {
      lastPictures.delete(cam.id);
      img.removeAttribute('src');
      [img.hidden, note.hidden, time.textContent] = [true, false, ''];
      return note.replaceChildren(icon('eye-off'), ...coverText(cover));
    }
    if (img.hidden) note.textContent = tr('Đang lấy hình');
    try {
      const blob = await (await api('GET', `/api/cameras/${encodeURIComponent(cam.id)}/snapshot?small`)).blob(), picture = { blob, at: now() };
      asked = true;
      if (covered(cam.id)) return;
      if (state.user) lastPictures.set(cam.id, picture);
      show(picture);
    } catch (error) { asked = true; if (covered(cam.id)) return; lastPictures.delete(cam.id); [img.hidden, note.hidden, note.textContent, time.textContent] = [true, false, error.message, '']; }
  };
  if (img.hidden && !covered(cam.id)) before();
  load();
  addEventListener('recovered', load);
  const timer = setInterval(() => { if (!document.hidden && !el.hidden) load(); }, 15000);
  return { el, load, tick: () => { if (hidden !== JSON.stringify(covered(cam.id))) load(); }, stop: () => { removeEventListener('recovered', load); clearInterval(timer); if (url) URL.revokeObjectURL(url); } };
}

const lost = id => state.cameras.find(c => c.id === id)?.offline;
/** What keeps a camera from watching, if anything. */
const trouble = id => { const c = state.cameras.find(x => x.id === id); return c?.private ? [tr('Riêng tư'), 'eye-off'] : c?.offline ? [tr('Mất kết nối'), 'wifi-off'] : c?.events === 'failed' ? [tr('Không báo sự kiện'), 'bell-off'] : undefined; };
const failing = id => !covered(id) && !!trouble(id); // covered on purpose is no fault
function drawBadge(el, id) {
  const e = activeEvent(id), bad = trouble(id), [text, name] = bad ?? (e ? kind(e.kind) : []);
  el.hidden = !text;
  el.classList.toggle('lost', !!bad);
  refresh(el, [text], () => text && [icon(name), text]);
}

function tile(cam) {
  // Whoever points at a camera is likely to open it, and its video takes a moment to come.
  // Passing over it on the way elsewhere, or scrolling, is not pointing.
  let resting;
  const leave = () => clearTimeout(resting);
  const warm = () => { leave(); resting = setTimeout(() => { if (!lost(cam.id) && !covered(cam.id)) api('POST', `/api/cameras/${encodeURIComponent(cam.id)}/warm`).catch(() => {}); }, 200); };
  const pic = snapshot(cam), badge = h('span', { className: 'badge', hidden: true }), lid = can('operator') && eye(cam);
  const el = h('div', { className: 'tile' }, h('a', { href: `#/camera/${encodeURIComponent(cam.id)}`, onpointerenter: warm, onpointerleave: leave, onfocus: warm, onblur: leave }, pic.el, h('div', { className: 'caption' }, h('strong', {}, cam.name), badge)), lid && lid.el);
  const tick = () => { drawBadge(badge, cam.id); pic.tick(); if (lid) lid.tick(); };
  tick();
  let player;
  /** Its lightest live video in place of the picture, or the picture again. */
  const play = on => {
    if (on === !!player) return;
    pic.el.hidden = on;
    if (on) el.prepend((player = livePlayer(`/api/cameras/${encodeURIComponent(cam.id)}`, () => '', true, cam.id)).el);
    else {
      player.stop();
      player.el.remove();
      player = undefined;
      pic.load();
    }
  };
  return { el, tick, play, wake: () => player?.wake(), stop: () => { player?.stop(); pic.stop(); } };
}

/**
 * The same thing seen again by one camera is one row, and so are people seen by several cameras within minutes.
 * No row covers more than ten minutes. A camera that comes up again starts a new row, so a busy hour never hides who was at the gate.
 */
function grouped(list) {
  const groups = [];
  for (const e of list) {
    const last = groups.at(-1), before = last?.at(-1);
    const together = before?.kind === e.kind && last[0].at - e.at < 600 && (before.cameraId === e.cameraId
      || e.kind === 'person' && before.at - e.at < 180 && !last.some(x => x.cameraId === e.cameraId));
    if (together) last.push(e); else groups.push([e]);
  }
  return groups;
}

/** Who or what it was, by name when someone named it. A name only the AI thinks of never reads as a fact. */
const who = g => {
  const all = g.flatMap(e => e.labels ?? []), known = [...new Set(all.filter(l => !l.guess).map(l => l.name))];
  return known.join(', ') || (all.length ? tr`Có thể là ${all[0].name}` : kind(g[0].kind)[0]);
};
const places = g => [...new Set(g.toReversed().map(e => e.cameraName))].join(', ');

const eventPicture = (e, props) => e.picture ? h('img', { src: `/api/events/${e.id}/picture`, onerror: x => x.target.replaceWith(icon(kind(e.kind)[1])), ...props }) : icon(kind(e.kind)[1]);

function eventRows(list, max = Infinity, here, groups = grouped(list)) {
  return groups.slice(0, max).map(g => h('li', {}, h('button', { type: 'button', 'data-id': g[0].id, className: now() - g[0].at < ACTIVE_FOR ? 'hot' : '', onclick: () => showEvent(list, list.indexOf(g[0])) },
    h('span', { className: 'thumb' }, eventPicture(g[0], { alt: '', loading: 'lazy' })),
    h('span', { className: 'what' }, h('strong', {}, who(g)), !here && tr` ở ${places(g)}`, g.length > 1 && h('small', {}, tr`${g.length} lần từ ${clock(g.at(-1).at)}`), g[0].late && h('small', {}, tr('Gửi bù sau khi mất mạng'))), h('time', {}, clock(g[0].at)))));
}

/** What the camera saw at that moment, with the events before and after it. */
function showEvent(list, at) {
  let el;
  const go = step => { if (list[at + step]) { at += step; draw(); } };
  const picture = h('div', { className: 'picture' }), text = h('p', { role: 'status' });
  const strip = h('div', { className: 'strip' });
  const named = h('div', { className: 'row wrap names' });
  const relabel = async (control, work, done) => {
    const e = list[at];
    await run(control, async () => {
      await work(e);
      const [fresh] = await api('GET', `/api/events?id=${e.id}`);
      for (const x of [e, state.events.find(x => x.id === e.id)]) if (x && fresh?.id === e.id) x.labels = fresh.labels;
      state.subjects = await api('GET', '/api/subjects');
    }, done);
    draw();
    (view.redraw ?? view.tick)?.();
    named.querySelector('button')?.focus();
  };
  const label = (method, id, done) => c => relabel(c.currentTarget, e => api(method, `/api/events/${e.id}/labels/${id}`), done);
  const drawNames = e => named.replaceChildren(...[(e.labels ?? []).map(l => h('span', { className: `chip${l.guess ? ' guess' : ''}` }, icon(l.guess ? 'sparkles' : SUBJECTS[l.kind][1]), h('span', {}, l.guess ? tr`Có thể là ${l.name}` : l.name, l.percent > 0 && `, ${l.percent}%`, ' ', people.mark(l.subjectId)),
    can('operator') && (l.guess ? [button('check', tr('Đúng'), label('PUT', l.subjectId, tr`Đã ghi là ${l.name}`)), button('x', tr('Không phải'), label('DELETE', l.subjectId, tr('Đã bỏ gợi ý')))] : iconButton('x', tr`Bỏ tên ${l.name}`, label('DELETE', l.subjectId, tr('Đã bỏ tên')))))),
    can('operator') && e.picture && button('tag', e.labels?.length ? tr('Thêm tên') : tr('Đặt tên'), c => nameEvent(e, subject => relabel(c.target, x => api('PUT', `/api/events/${x.id}/labels/${subject.id}`), tr`Đã ghi là ${subject.name}`)))].flat().filter(Boolean));
  const before = button('chevron-left', tr('Trước đó'), () => go(1)), after = button('chevron-right', tr('Sau đó'), () => go(-1));
  function draw() {
    const e = state.events.find(x => x.id === list[at].id) ?? list[at]; // its picture may have come later
    picture.replaceChildren(e.picture ? eventPicture(e, { alt: tr`${who([e])} ở ${e.cameraName}` }) : h('p', {}, tr('Camera chưa gửi ảnh cho sự kiện này.')));
    const said = tr`${who([e])} ở ${e.cameraName}`;
    text.replaceChildren(`${clock(e.at)}, ${dayName(e.at)}`, e.onlyMe ? h('small', { className: 'only' }, tr('Chỉ có người đánh dấu Tôi, nên app không gửi cảnh báo có người.')) : '');
    if (el) { el.querySelector('h2').textContent = said; el.setAttribute('aria-label', said); }
    drawNames(e);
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
  el = dialog(tr`${who([list[at]])} ở ${list[at].cameraName}`, h('div', { className: 'moment' }, picture, text, named, strip, h('div', { className: 'even' }, before, after,
    button('history', tr('Xem lại'), () => { el.close(); location.hash = cameraHref(list[at].cameraId, { at: list[at].at - 5 }); }),
    button('cctv', tr('Trực tiếp'), () => { el.close(); location.hash = cameraHref(list[at].cameraId); }, { className: 'primary' })), h('small', { className: 'keys' }, tr('Phím mũi tên trái và phải chuyển sang sự kiện trước đó và sau đó.'))));
  draw(); // again, now that the strip can scroll
  el.addEventListener('keydown', e => { if (e.target.closest('dialog') !== el) return; if (e.key === 'ArrowLeft') go(1); if (e.key === 'ArrowRight') go(-1); });
}

/** Picks who or what an event shows, from those already known or as someone new. */
function nameEvent(e, done) {
  const kinds = SUBJECTS[e.kind] ? [e.kind] : ['face', 'line', 'intrusion'].includes(e.kind) ? ['person'] : Object.keys(SUBJECTS);
  const known = state.subjects.filter(s => kinds.includes(s.kind)), taken = new Set((e.labels ?? []).map(l => l.subjectId));
  const pick = s => { el.close(); done(s); };
  const el = dialog(kinds.length === 1 ? SUBJECTS[kinds[0]][2] : tr('Đây là ai, là gì?'), h('div', { className: 'stack' },
    known.length > 0 && h('div', { className: 'row wrap' }, known.filter(s => !taken.has(s.id)).map(s => button(SUBJECTS[s.kind][1], s.name, () => pick(s)))),
    subjectForm({ kind: kinds[0], name: '', note: '', auto: false }, kinds, pick, known.length ? tr('Hoặc thêm tên mới') : '')), undefined, { guarded: true });
}

function subjectForm(s, kinds, done, title) {
  const next = { ...s }, ai = state.questions.enabled, save = h('button', { className: 'primary' }, tr('Lưu tên')), body = h('div', { className: 'stack' });
  const name = h('input', { type: 'text', value: s.name, required: true, maxLength: 60, autofocus: !s.name, oninput: () => { next.name = name.value; } });
  const note = h('input', { type: 'text', value: s.note, maxLength: 200, oninput: () => { next.note = note.value; } });
  const auto = h('input', { type: 'checkbox', className: 'switch', checked: s.auto, onchange: () => { next.auto = auto.checked; } });
  function draw() {
    name.placeholder = { person: tr('Bà ngoại'), vehicle: tr('Xe nhà'), pet: tr('Miu'), object: tr('Thùng rác') }[next.kind];
    note.placeholder = { person: tr('Hay đội nón lá'), vehicle: tr('Xe trắng, biển số cuối 123'), pet: tr('Mèo vàng, đuôi ngắn'), object: tr('Thùng xanh cạnh cổng') }[next.kind];
    body.replaceChildren(...[title && h('h3', {}, title), h('div', { className: kinds.length > 1 ? 'pair' : '' }, kinds.length > 1 && field(tr('Loại'), select(kinds.map(k => [k, SUBJECTS[k][0]]), next.kind, v => { next.kind = v; draw(); })), field(tr('Tên'), name)),
      field(tr('Đặc điểm nhận ra (không bắt buộc)'), note), ai && h('div', {}, h('label', { className: 'line' }, h('span', {}, tr('AI gợi ý tên này cho sự kiện mới')), auto), h('small', {}, aiNote(next.kind))),
      h('div', { className: 'row end' }, save)].filter(Boolean));
  }
  draw();
  return h('form', { onsubmit: e => {
    e.preventDefault();
    run(save, async () => {
      const saved = await api(s.id ? 'PUT' : 'POST', s.id ? `/api/subjects/${s.id}` : '/api/subjects', { kind: next.kind, name: next.name, note: next.note, auto: next.auto });
      state.subjects = await api('GET', '/api/subjects');
      done(saved);
    });
  } }, body);
}

const aiNote = k => tr`Khi bật, ảnh của sự kiện mới được gửi tới dịch vụ AI để so với ảnh bạn đã đặt tên. ${k === 'person' ? tr('Người chỉ được so bằng quần áo, dáng người và đồ mang theo trong khoảng 18 giờ gần nhất. Dịch vụ AI không so khuôn mặt. ') : ''}AI có thể nhầm, nên tên luôn chờ bạn xác nhận.`;

/** Everyone and everything the household has given a name. */
function known() {
  const help = helpLink('names');
  const out = h('div', { className: 'days' });
  const edit = s => { const el = dialog(s.id ? tr`Sửa ${s.name}` : tr('Thêm tên'), subjectForm(s, s.id ? [s.kind] : Object.keys(SUBJECTS), () => { el.close(); draw(); toast(tr('Đã lưu tên')); }), undefined, { guarded: true }); };
  const create = () => edit({ kind: 'person', name: '', note: '', auto: false });
  const seen = people.section(() => { ready = true; draw(); });
  let ready = false;
  const fresh = async () => { state.subjects = await api('GET', '/api/subjects'); ready = true; draw(); };
  const first = () => fresh().catch(error => { if (!ready) out.replaceChildren(empty('wifi-off', tr('Chưa tải được tên'), error.message, again(first))); });
  const row = s => {
    const auto = h('input', { type: 'checkbox', className: 'switch', checked: s.auto, disabled: !can('operator'), 'aria-label': tr`AI gợi ý tên ${s.name}`, onchange: () => run(auto, async () => { try { await api('PUT', `/api/subjects/${s.id}`, { kind: s.kind, name: s.name, note: s.note, auto: auto.checked }); } catch (error) { auto.checked = !auto.checked; if (error instanceof Refused) error.message = `${tr('Chưa đổi được.')} ${error.message}`; throw error; } await fresh(); }) });
    return h('li', {}, icon(SUBJECTS[s.kind][1]), h('div', {}, h('strong', {}, s.name, ' ', people.mark(s.id)), s.note && h('span', {}, s.note),
      h('small', {}, s.samples ? tr`${s.samples} ảnh đã đặt tên${s.seen ? tr`, gần nhất ${when(s.seen)}` : ''}` : can('operator') ? tr('Chưa có ảnh. Mở một sự kiện và bấm Đặt tên.') : tr('Chưa có ảnh')), s.kind === 'person' && h('small', {}, s.faces ? s.learned ? tr`Đã nhớ khuôn mặt, tự học thêm ${s.learned} ảnh` : tr('Đã nhớ khuôn mặt') : s.looks ? tr('Chưa nhớ khuôn mặt. App nhớ dáng những ngày trước để gợi ý tên') : tr('Chưa nhớ khuôn mặt, nên chỉ nhận ra trong ngày')), s.kind === 'person' && people.progress(s) && h('small', {}, people.progress(s))),
    h('div', { className: 'row wrap' }, can('operator') && s.faceSeen.length > 0 && (can('admin') || !s.adminId) && button('scan-face', tr('Nhớ khuôn mặt'), () => people.face(s, fresh), { 'aria-label': tr`Nhớ khuôn mặt của ${s.name}` }),
      h('a', { className: 'button', href: `#/events/${s.id}`, 'aria-label': tr`Xem sự kiện của ${s.name}` }, tr('Sự kiện')),
      can('operator') && rare(s, button('pencil', tr('Sửa'), () => edit(s), { 'aria-label': tr`Sửa ${s.name}` }), can('admin') && s.kind === 'person' && [0, state.user.id].includes(s.adminId) && !state.children.children.some(c => c.id === s.id) && button('user-check', tr('Đây là tôi'), () => people.me(s, fresh), { 'aria-label': tr`${s.name} là tôi` }), s.kind === 'person' && (can('admin') || !s.adminId) && button('scan-face', tr('Khuôn mặt'), () => people.face(s, fresh), { 'aria-label': tr`Khuôn mặt của ${s.name}` }),
        can('admin') && button('trash-2', tr('Xoá'), async e => { const c = e.currentTarget; if (await confirm(tr`Xoá ${s.name}?`, tr('Xoá'), tr('Ảnh đã đặt tên và tên trên các sự kiện cũng bị xoá.'), true)) run(c, async () => { await api('DELETE', `/api/subjects/${s.id}`); await fresh(); }, tr('Đã xoá')); }, { 'aria-label': tr`Xoá ${s.name}`, className: 'risky' }))),
    state.questions.enabled && h('label', { className: 'told-by' }, h('small', {}, tr('AI gợi ý')), auto));
  };
  const add = button('plus', tr('Thêm tên'), create, { className: 'primary' }), find = h('input', { type: 'search', placeholder: slash(tr('Tìm tên')), 'aria-label': tr('Tìm tên'), oninput: () => draw() });
  function draw() {
    const asked = plain(find.value.trim()), groups = Object.groupBy(state.subjects.filter(s => plain(`${s.name} ${s.note}`).includes(asked)), s => s.kind);
    find.hidden = state.subjects.length < 9;
    out.replaceChildren(...(state.subjects.length ? Object.keys(SUBJECTS).filter(k => groups[k]).map(k => h('section', { className: 'card' }, h('h2', {}, { person: tr('Người quen'), vehicle: tr('Xe quen'), pet: tr('Vật nuôi trong nhà'), object: tr('Đồ vật quen') }[k]), h('ul', { className: 'people roomy' }, groups[k].map(row)))).concat(Object.keys(groups).length ? [] : empty('tags', tr('Không có tên nào khớp'), '', button('x', tr('Xoá tìm kiếm'), () => { find.value = ''; draw(); find.focus(); })))
      : [empty('tags', tr('Chưa có tên nào'), can('operator') ? tr('Mở một sự kiện có ảnh rồi bấm Đặt tên. Lần sau bạn lọc được sự kiện theo người, xe hay vật nuôi đó.') : tr('Người vận hành đặt tên từ một sự kiện có ảnh.'), h('a', { className: 'button', href: '#/events' }, tr('Xem sự kiện')), can('operator') && button('plus', tr('Thêm tên'), create, { className: 'primary' }))]));
    add.hidden = !can('operator') || !state.subjects.length;
    help.hidden = !state.subjects.length;
  }
  main.replaceChildren(h('header', { className: 'top' }, h('div', { className: 'row' }, h('a', { className: 'button plain square', href: '#/events', 'aria-label': tr('Về sự kiện'), title: tr('Về sự kiện') }, icon('arrow-left')), h('h1', {}, tr('Nhận diện'), help)),
    h('div', { className: 'row' }, find, add)),
  can('admin') && state.questions.enabled && !state.user.aiAllowed ? h('p', { className: 'muted note-above' }, tr('Bạn chưa cho phép gửi hình, nên AI chỉ gợi ý tên khi một quản trị viên khác đã cho phép.'), ' ', h('a', { href: '#/settings/ai' }, tr('Mở Dịch vụ AI'))) : '',
  seen.el, out, state.questions.enabled ? h('details', { className: 'card past' }, h('summary', {}, tr('AI gợi ý tên hoạt động thế nào')), h('p', {}, aiNote('person')), h('p', {}, tr('AI chỉ gợi ý khi có ít nhất một quản trị viên cho phép gửi hình.'))) : h('p', { className: 'muted lead' }, tr('Dịch vụ AI đang tắt, nên xe, vật nuôi và đồ vật chỉ có tên do người nhà đặt.')));
  if (state.subjects.length) draw(); else out.replaceChildren(h('p', { className: 'loading' }, tr('Đang tải')));
  first();
  seen.start();
}

/* ---------- keeping the house ---------- */

/** An alert goes to the whole household; whoever takes it is shown to the others. */
const alertCard = a => {
  const act = (method, done) => e => run(e.currentTarget, async () => { try { await api(method, `/api/alerts/${a.id}/take`); } finally { await poll(); view.tick?.(); } }, done).then(() => document.querySelector(`[data-alert='${a.id}'] button`)?.focus());
  return h('li', { 'data-alert': a.id, className: a.takenBy ? 'taken' : '' }, icon(CHILD_ALERTS[a.kind] ?? WATCHES[a.kind]?.[1] ?? 'bell'),
    h('div', {}, h('strong', {}, a.text), h('span', {}, a.takenBy ? tr`${a.mine ? tr('Bạn') : a.takenBy} đang lo việc này` : tr`${when(a.at)}, camera ${a.cameraName}`)),
    a.fromCameraId && state.cameras.some(c => c.id === a.fromCameraId) ? h('a', { className: 'button', href: cameraHref(a.cameraId, { with: a.fromCameraId }) }, icon('picture-in-picture-2'), tr('Xem cả hai camera'))
      : h('a', { className: 'button', href: cameraHref(a.cameraId) }, tr('Xem camera')),
    a.kind in CHILD_ALERTS && !location.hash.startsWith('#/children') && h('a', { className: 'button', href: '#/children' }, icon('baby'), tr('Hành trình của bé')),
    a.mine && button('undo-2', tr('Tôi không lo nữa'), act('DELETE', tr('Cả nhà sẽ thấy việc này chưa có ai lo'))),
    !a.takenBy && button('hand', tr('Để tôi lo'), act('POST', tr('Cả nhà sẽ thấy bạn đang lo việc này')), { className: 'primary' }));
};

const hours = w => w.from ? tr`từ ${w.from} đến ${w.to}` : tr('cả ngày');
const cameraName = id => state.cameras.find(c => c.id === id)?.name ?? tr('camera đã xoá');
const about = w => ({ laundry: tr`Báo khi có vẻ mưa mà đồ còn phơi, ${hours(w)}`, delivery: tr`Báo khi có thể có người giao hàng, ${hours(w)}`, person: tr`Báo khi camera thấy người, ${hours(w)}`,
  route: tr`Báo khi có người đi từ ${cameraName(w.fromCameraId)} tới ${cameraName(w.cameraId)} trong ${w.minutes} phút, ${hours(w)}` })[w.kind]
  ?? tr`Nhắc khi ${w.kind === 'light' ? tr('bật') : tr('mở')} ${w.minutes ? tr`quá ${w.minutes} phút` : ''}, ${hours(w)}`.replace(' ,', ',');

/** One reminder with its switch. */
function watchRow(w, again) {
  const path = `/api/watches/${w.id}`;
  const on = h('input', { type: 'checkbox', className: 'switch', checked: w.enabled, disabled: !can('admin'), 'aria-label': tr`Bật nhắc: ${w.name}`, onchange: async () => { await run(on, () => api('PUT', path, { ...w, enabled: on.checked })); again(); } });
  return h('li', {}, icon(WATCHES[w.kind][1]), h('div', {}, h('strong', {}, w.name), h('small', {}, about(w) + homes.switched(w))),
    can('admin') && [iconButton('pencil', tr`Sửa ${w.name}`, () => editWatch(w, again)), iconButton('trash-2', tr`Xoá ${w.name}`, async e => { const c = e.currentTarget; if (await confirm(tr`Xoá lời nhắc "${w.name}"?`, tr('Xoá'))) { await run(c, () => api('DELETE', path), tr('Đã xoá lời nhắc')); again(); } })], on);
}

const guard = box => section(box, tr('Lời nhắc'), async () => (await api('GET', '/api/watches')).filter(w => w.kind !== 'laundry'), list => {
  const again = () => guard(box);
  const add = can('admin') && state.cameras.length > 0 && button('plus', tr('Thêm lời nhắc'), () => editWatch({ kind: 'door', name: '', cameraId: sortedCameras()[0].id, minutes: 15, from: '', to: '', enabled: true }, again), { className: 'primary' });
  box.replaceChildren(h('h2', {}, tr('Lời nhắc'), helpLink('reminders')), h('p', { className: 'muted' }, tr('Nhắc cả nhà khi cửa mở quá lâu, đèn còn sáng, có người, có người đi từ nơi này sang nơi khác hoặc có thể có người giao hàng.'), ' ', h('a', { href: '#/settings/weather' }, tr('Nhắc khi mưa nằm ở Tự động hoá')), '.'),
    h('ul', { className: 'people' }, list.map(w => watchRow(w, again))), list.length ? '' : empty('bell', tr('Chưa có lời nhắc nào'), '', add), list.length > 0 && add ? h('div', { className: 'row end' }, add) : '');
});

function editWatch(w, done) {
  const next = { ...w }, body = h('div', { className: 'stack' }), save = h('button', { className: 'primary' }, tr('Lưu lời nhắc'));
  const name = h('input', { type: 'text', value: w.name, maxLength: 60, oninput: () => { next.name = name.value; } });
  const dry = sortedCameras().filter(c => c.environment !== 'indoor' || w.kind === 'laundry' && [w.cameraId, w.fromCameraId].includes(c.id)); // rain is only seen outside
  function draw() {
    const route = next.kind === 'route', laundry = next.kind === 'laundry', looks = !['delivery', 'person', 'route', 'laundry'].includes(next.kind), timed = next.from !== '';
    const time = key => h('input', { type: 'time', value: next[key], required: true, onchange: e => { next[key] = e.target.value; } });
    name.placeholder = { door: tr('Cổng'), shutter: tr('Cửa cuốn trước'), light: tr('Đèn sân'), delivery: tr('Trước cổng'), person: tr('Sân sau'), route: tr('Từ cổng vào sân'), laundry: tr('Dây phơi') }[next.kind];
    body.replaceChildren(...[h('div', { className: 'pair' }, !laundry && field(tr('Trông chừng'), select(Object.entries(WATCHES).filter(([id]) => id !== 'laundry' && (id !== 'route' || state.cameras.length > 1)).map(([id, [text]]) => [id, text]), next.kind, v => { next.kind = v; if (v === 'route') { next.minutes = 5; next.fromCameraId = sortedCameras().find(c => c.id !== next.cameraId)?.id; } draw(); })),
      route && field(tr('Thấy ở camera'), select(sortedCameras().map(c => [c.id, c.name]), next.fromCameraId, v => { next.fromCameraId = v; })),
      field(route ? tr('Rồi tới camera') : laundry ? tr('Camera nhìn thấy đồ phơi') : tr('Nhìn từ camera'), select((laundry ? dry : sortedCameras()).map(c => [c.id, c.name]), next.cameraId, v => { next.cameraId = v; draw(); })),
      laundry && dry.length > 1 && field(tr('Camera nhìn thấy mưa'), select([['', tr('Cùng camera')], ...dry.filter(c => c.id !== next.cameraId).map(c => [c.id, c.name])], next.fromCameraId ?? '', v => { next.fromCameraId = v; }))),
    field(route ? tr('Tên lời nhắc') : looks || laundry ? tr('Tên gọi trong nhà') : tr('Tên khu vực'), name),
    route && field(tr('Cách nhau nhiều nhất'), select([1, 2, 5, 10, 15, 30, 60].map(m => [m, m === 60 ? tr('1 giờ') : tr`${m} phút`]), String(next.minutes), v => { next.minutes = +v; })),
    looks && field(tr`Nhắc khi ${next.kind === 'light' ? tr('bật') : tr('mở')} quá`, select([[0, tr('Ngay khi thấy')], [5, tr('5 phút')], [15, tr('15 phút')], [30, tr('30 phút')], [60, tr('1 giờ')], [120, tr('2 giờ')]], String(next.minutes), v => { next.minutes = +v; })),
    field(tr('Thời gian trông'), select([['', tr('Cả ngày')], ['x', tr('Trong khoảng giờ')]], timed ? 'x' : '', v => { [next.from, next.to] = v ? laundry ? ['08:00', '18:00'] : ['22:00', '06:00'] : ['', '']; draw(); })),
    timed && h('div', { className: 'pair' }, field(tr('Từ'), time('from')), field(tr('Đến'), time('to'))),
    homes.switching(next),
    h('small', {}, route ? tr('Camera phải nhận ra người. Khi máy chủ có AI, hai ảnh được gửi tới dịch vụ AI để so quần áo và dáng người, không nhận diện khuôn mặt. Không có AI thì chỉ dựa vào thời gian, nên hai người khác nhau cũng có thể bị báo.') : next.kind === 'person' ? tr('Dùng tính năng phát hiện người của camera, không gửi ảnh đi đâu.') : laundry ? tr('Camera cần nhìn rõ chỗ phơi. Ảnh được gửi tới dịch vụ AI mỗi 15 phút để xem có đồ không, và mỗi 3 phút khi có đồ để xem có mưa không. App chỉ biết khi mưa đã rơi và có thể nhầm, nhất là khi trời tối.') : next.kind === 'delivery' ? tr('Khi camera thấy chuyển động, một ảnh được gửi tới dịch vụ AI. AI có thể nhầm shipper với khách.') : tr('Mỗi 5 phút trong thời gian trông, một ảnh được gửi tới dịch vụ AI. Camera cần nhìn rõ chỗ này. AI có thể nhầm, nên đừng dùng thay cho báo động. Khoảng giờ ngắn giúp giảm chi phí AI.')),
    h('div', { className: 'row end' }, save)].filter(Boolean));
  }
  draw();
  const el = dialog(w.kind === 'laundry' ? tr('Nhắc khi mưa') : w.id ? tr('Sửa lời nhắc') : tr('Thêm lời nhắc'), h('form', { onsubmit: e => {
    e.preventDefault();
    if (!next.name.trim()) next.name = name.placeholder; // the grey name is a real offer
    run(save, async () => { await api(w.id ? 'PUT' : 'POST', w.id ? `/api/watches/${w.id}` : '/api/watches', next); el.close(); done(); }, tr('Đã lưu lời nhắc'));
  } }, body), undefined, { guarded: true });
}

/** Fills a settings card, or says why it is empty and offers another try. */
async function section(box, title, load, draw) {
  if (!box.childElementCount) box.replaceChildren(h('h2', {}, title), h('p', { className: 'loading' }, tr('Đang tải')));
  try { const got = await load(); keepFocus(box, () => draw(got)); box.dataset.drawn = ''; } catch (error) {
    if (!(error instanceof Refused)) throw error;
    if ('drawn' in box.dataset) return void toast(error.message, true); // what is shown, and typed, stays
    const told = [h('h2', {}, title), h('p', { className: 'failed', role: 'alert' }, icon('triangle-alert'), h('span', {}, error.message)), again(() => section(box, title, load, draw))];
    box.replaceChildren(...box.matches('.pages') ? [h('section', { className: 'card' }, told)] : told);
  }
}

/* ---------- home ---------- */

function home() {
  const parts = [], tiles = [], title = h('h1'), note = h('p'), alerts = h('ul', { className: 'alerts', 'aria-live': 'polite', 'aria-label': tr('Cảnh báo cho cả nhà') }), others = h('div', { className: 'others' });
  let house;
  const open = id => { location.hash = `#/camera/${encodeURIComponent(id)}`; };
  const make = {
    map() {
      const box = h('div', { className: 'house' }), reset = iconButton('rotate-ccw', tr('Về góc nhìn ban đầu'), () => house.home(), { hidden: true, className: 'plain square' });
      const el = h('section', { className: 'card map', 'aria-label': tr('Bản đồ nhà') }, box);
      const scans = state.map.scans ?? [];
      if (!state.map.surfaces.length && !scans.length) {
        el.classList.add('bare');
        box.append(empty('box', tr('Chưa có bản đồ nhà'), can('admin') ? tr('Quét nhà bằng điện thoại hoặc nhập kích thước từng phòng, rồi đặt camera vào đúng chỗ.') : tr('Quản trị viên chưa dựng bản đồ.'),
          can('admin') && button('plus', tr('Dựng bản đồ'), editMap, { className: 'primary' })));
        return el;
      }
      try { house = new House(box, { onSelect: open, onTurn: turned => { reset.hidden = !turned; }, getScan }); } catch {
        box.replaceChildren(empty('box', tr('Trình duyệt này không hiện được hình 3D'), tr('Hãy bật tăng tốc đồ hoạ trong cài đặt trình duyệt. Các mục khác vẫn dùng bình thường.')));
        return el;
      }
      parts.push(() => house.update({ map: state.map, names: names(), events: state.events, now: now(), lost: state.cameras.filter(c => c.offline).map(c => c.id), silent: state.cameras.filter(c => c.events === 'failed').map(c => c.id), covered: state.cameras.filter(c => c.private).map(c => c.id) }));
      const mark = (name, text, props) => h('span', props, h('span', { className: `key ${name}` }), text), legend = mark('lost', tr('Mất kết nối'), { hidden: true }), muted = h('span', { hidden: true }, icon('bell-off'), tr('Không báo sự kiện')), closed = h('span', { hidden: true }, icon('eye-off'), tr('Riêng tư'));
      parts.push(() => { legend.hidden = !state.cameras.some(c => c.offline); muted.hidden = !state.cameras.some(c => !c.offline && c.events === 'failed'); closed.hidden = !state.cameras.some(c => c.private); });
      el.append(h('div', { className: 'legend' }, mark('', tr('Vùng camera nhìn thấy')), mark('hot', tr('Đang phát hiện')), legend, muted, closed, h('span', {}, tr('Kéo ngang để xoay'))));
      const parted = scans.length > 1 && select([['0', tr('Cả nhà')], ...scans.map(s => [s.id, s.name])], '0', id => house.show(+id), { 'aria-label': tr('Phần nhà đang xem') });
      el.prepend(h('header', {}, h('h2', {}, icon('box'), tr('Bản đồ nhà'), helpLink('map')), h('div', { className: 'row' }, reset, parted, can('admin') && button('pencil', tr('Sửa bản đồ'), editMap, { className: 'icon-only' }))));
      return el;
    },
    assistant() {
      if (!state.questions.enabled) return can('admin') && h('section', { className: 'card' }, h('h2', {}, icon('sparkles'), tr('Trợ lý nhà'), helpLink('assistant')), h('p', { className: 'muted' }, tr('Đang tắt. Bật được trong Cài đặt.')), h('a', { className: 'button', href: '#/settings/ai' }, tr('Mở Cài đặt')));
      const answers = h('ul', { className: 'answers' });
      parts.push(() => refresh(answers, state.questions.questions, () => state.questions.questions.map(answerRow)));
      return h('section', { className: 'card' }, h('h2', {}, icon('sparkles'), tr('Trợ lý nhà'), helpLink('assistant')), can('operator') && askForm(), answers);
    },
    cameras() {
      const list = sortedCameras().slice(0, shown('tab', 'cameras') ? 24 : undefined).map(tile), grid = fit(h('div', { className: 'tiles compact' }, list.map(t => t.el)), 230, false);
      tiles.push(...list);
      parts.push(() => list.forEach(t => t.tick()));
      return h('section', {}, h('h2', {}, icon('cctv'), tr('Camera'), helpLink('cameras'), shown('tab', 'cameras') && h('a', { href: '#/cameras' }, list.length < state.cameras.length ? tr`Xem tất cả (${state.cameras.length})` : tr('Xem tất cả'))),
        list.length ? grid : noCameras());
    },
    events() {
      const list = h('ul', { className: 'events' });
      parts.push(() => refresh(list, [state.events, !!activeEvent()], () => state.events.length ? eventRows(state.events, narrow.matches ? 5 : 4) : h('li', { className: 'muted' }, tr('Chưa có sự kiện nào.'))));
      return h('section', { className: 'card' }, h('h2', {}, icon('bell'), tr('Vừa xảy ra'), helpLink('recent'), shown('tab', 'events') && h('a', { href: '#/events' }, tr('Xem tất cả'))), list);
    },
  };
  const sections = state.layout.home.filter(s => shown('home', s));
  // The map and the cameras take the whole width, in the person's own order; the other two stand beside each other,
  // above them if one of them comes first. One column keeps the person's order as it is.
  const bare = sections.includes('map') && !state.map.surfaces.length && !state.map.scans?.length;
  if (bare && !can('admin')) sections.push(...sections.splice(sections.indexOf('map'), 1)); // nothing this person can do there
  const large = ['map', 'cameras'], halves = sections.filter(s => !large.includes(s)), order = narrow.matches ? sections : halves.includes(sections[0]) ? [...halves, ...sections.filter(s => large.includes(s))] : [...sections.filter(s => large.includes(s)), ...halves];
  const drawn = order.map(s => [s, make[s]()]).filter(([, el]) => el), pair = drawn.filter(([s]) => !large.includes(s)).length === 2;
  for (const [s, el] of drawn) if (large.includes(s) || !pair) el.classList.add('whole');
  main.className = 'home';
  main.replaceChildren(h('header', { className: 'top' }, logo(44), h('div', {}, title, note), h('div', { className: 'row' }, button('layout-dashboard', tr('Cá nhân hoá'), () => { const { looks, order } = arranger(); dialog(tr('Cá nhân hoá'), h('div', { className: 'stack' }, looks, order), route); }, { className: 'icon-only', title: tr('Cá nhân hoá') }))), alerts, others,
    h('div', { className: 'columns' }, drawn.map(([, el]) => el)));
  const tick = () => {
    const e = activeEvent(), dead = state.cameras.filter(c => c.offline), quiet = state.cameras.filter(c => !c.offline && c.events), broken = quiet.filter(c => c.events === 'failed' || quiet.length === state.cameras.length), waiting = standing().filter(a => !a.takenBy).length;
    title.textContent = state.offline ? tr('Chưa rõ tình hình') : waiting ? e ? tr`${who([e])} ở ${e.cameraName}, ${waiting} việc cần xem` : tr('Có việc cần xem') : !state.cameras.length ? tr('Chưa có camera') : e ? tr`${who([e])} ở ${e.cameraName}` : dead.length ? (dead.length === 1 ? tr`${dead[0].name} mất kết nối` : tr`${dead.length} camera mất kết nối`)
      : standing().length ? tr('Đang có người lo việc nhà') : broken.length ? (broken.length === 1 ? tr`${broken[0].name} không báo sự kiện` : tr`${broken.length} camera không báo sự kiện`) : tr('Không có cảnh báo');
    const rest = list => (state.offline ? [] : list.map(c => c.name).filter(name => !title.textContent.includes(name))).join(', '), [unseen, unheard] = [rest(dead), rest(quiet)]; // the title may have said it
    const shut = rest(state.cameras.filter(c => c.private)), seen = !e && !unseen && !unheard && !shut && !dead.length && !broken.length && state.events.find(x => x.kind === 'person');
    note.textContent = seen ? tr`Lần cuối có người: ${when(seen.at)}, ${seen.cameraName}` : tr`Cập nhật lúc ${clock(state.updated)}${unseen ? tr`. Không có hình từ ${unseen}` : ''}${unheard ? tr`. Không nhận được sự kiện từ ${unheard}` : ''}${shut ? tr`. Đang che riêng tư: ${shut}` : ''}`;
    note.className = dead.length || broken.length ? 'failed' : 'muted';
    refresh(alerts, standing(), () => standing().map(alertCard));
    refresh(others, [state.homes, state.rhythm, children.strip().map(x => x.textContent), flows.pinned.map(a => a.name), flowsInNav()], () => [children.strip(), homes.strip(), flows.pinned.length > 0 && !flowsInNav() ? h('a', { className: 'card homes', href: '#/flows' }, icon('workflow'), h('span', {}, h('span', {}, flows.pinned.map(a => a.name).join(', '))), icon('chevron-right')) : []].flat());
    if (children.worth() && Date.now() - state.childrenAt > 15000) { state.childrenAt = Date.now(); children.load().catch(() => {}); }
    if (Date.now() - state.homesAt > 60000) { state.homesAt = Date.now(); homes.load().catch(() => {}); }
    parts.forEach(p => p());
  };
  tick();
  return { tick, leave: () => { house?.dispose(); tiles.forEach(t => t.stop()); main.className = ''; } };
}

/** How many things side by side: as many as fit, or a few less when that leaves a smaller hole in the last row. */
function across(count, width, min = 230, gap = 16) {
  const most = Math.max(1, Math.min(count, Math.floor((width + gap) / (min + gap)))), hole = n => (n - count % n) % n;
  let best = most;
  for (let n = most; n > most / 2; n--) if (hole(n) < hole(best)) best = n;
  return best;
}

/** How `count` 16:9 pictures get as large as they can with all of them in view. Where they would be too small to tell anything, the page scrolls. */
function wallOf(count, width, height, gap = 8, least = 160) {
  let best = { across: 1, tile: 0 };
  for (let across = 1; across <= count; across++) {
    const rows = Math.ceil(count / across), tile = Math.floor(Math.min((width - gap * (across - 1)) / across, (height - gap * (rows - 1)) / rows * 16 / 9));
    if (tile > best.tile) best = { across, tile };
  }
  if (best.tile >= least) return best;
  const across = Math.max(1, Math.floor((width + gap) / (least + gap)));
  return { across, tile: Math.floor((width - gap * (across - 1)) / across) };
}

/**
 * The one way things stand side by side: equal columns, chosen by their number and the width. The last card is as wide as the
 * hole beside it (pictures keep one size), and a .whole one stands on its own row. lay(el) again after some were hidden or shown.
 */
const fits = new WeakMap(), widths = new ResizeObserver(list => list.forEach(e => lay(e.target)));
const redrawn = new MutationObserver(list => new Set(list.map(e => e.target)).forEach(lay)); // new cards of the same size don't change the width
function lay(el) {
  const { min, cards } = fits.get(el), shown = [...el.children].filter(c => !c.hidden && !c.matches('.whole')), width = el.clientWidth, n = across(shown.length, width, cards || width < 600 ? min : Math.min(min, width / 2 - 16)); // a tablet shows two pictures side by side
  el.style.setProperty('--across', n);
  if (cards) shown.forEach((c, i) => { c.style.gridColumn = i === shown.length - 1 && i % n < n - 1 ? `${i % n + 1} / -1` : ''; });
}
function fit(el, min, cards = true) {
  el.classList.add('fit');
  fits.set(el, { min, cards });
  widths.observe(el);
  redrawn.observe(el, { childList: true });
  return el;
}

const names = () => Object.fromEntries(state.cameras.map(c => [c.id, c.name]));
const noCameras = () => empty('cctv', tr('Chưa có camera'), can('admin') ? tr('Buddy Vision tự tìm camera của mọi hãng trong mạng nhà bạn, hoặc bạn nhập địa chỉ.') : tr('Quản trị viên chưa thêm camera nào.'),
  can('admin') && button('plus', tr('Thêm camera'), addCameras, { className: 'primary' }));

function answerRow(q) {
  const mark = { yes: ['check', 'yes'], no: ['x', 'no'], error: ['triangle-alert', 'error'] }[q.state] ?? ['circle-question-mark', 'no'];
  return h('li', {}, h('span', { className: `mark ${mark[1]}` }, icon(mark[0])),
    h('div', {}, h('span', { className: 'muted' }, q.text), h('strong', {}, q.answer || tr('Chưa hỏi lần nào')), q.answeredAt > 0 && h('small', {}, when(q.answeredAt))),
    can('operator') && iconButton('refresh-cw', tr`Hỏi lại: ${q.text}`, e => run(e.currentTarget, async () => { await api('POST', `/api/questions/${q.id}/refresh`); await poll(); view.tick?.(); })),
    can('admin') && iconButton('pin-off', tr`Bỏ ghim: ${q.text}`, async e => {
      const control = e.currentTarget;
      if (await confirm(tr`Bỏ ghim câu hỏi "${q.text}"?`, tr('Bỏ ghim'))) run(control, async () => { await api('DELETE', `/api/questions/${q.id}`); await poll(); view.tick?.(); }, tr('Đã bỏ ghim'));
    }));
}

function askForm() {
  const text = h('input', { type: 'text', placeholder: slash(tr('Có xe lạ trước nhà không?')), 'aria-label': tr('Câu hỏi cho Trợ lý nhà'), required: true, maxLength: 300 });
  const from = select([['', tr('Mọi camera')], ...sortedCameras().map(c => [c.id, c.name])], '', () => {}, { 'aria-label': tr('Nhìn từ') });
  const answer = h('p', { className: 'answer', role: 'status', hidden: true });
  const every = select([['0', tr('Chỉ khi bấm')], ['5', tr('Mỗi 5 phút')], ['15', tr('Mỗi 15 phút')], ['30', tr('Mỗi 30 phút')], ['60', tr('Mỗi giờ')]], '30', () => {}, { 'aria-label': tr('Cập nhật') });
  const pin = h('div', { className: 'row', hidden: true }, every, button('pin', tr('Ghim câu này'), e => run(e.currentTarget, async () => {
    await api('POST', '/api/questions', { text: text.value, cameraId: from.value, everyMinutes: +every.value });
    [pin.hidden, answer.hidden, text.value] = [true, true, ''];
    await poll();
    view.tick?.();
  }, tr('Đã ghim. Câu trả lời sẽ tự cập nhật.'))));
  const send = h('button', { className: 'primary' }, tr('Hỏi'));
  const tries = !state.questions.questions.length && h('div', { className: 'even tries' }, [tr('Cổng đóng chưa?'), tr('Có ai ở ngoài sân không?'), tr('Đèn còn bật không?'), tr('Xe đã về chưa?')].map(q => button('', q, e => { text.value = q; e.currentTarget.form.requestSubmit(send); })));
  return h('form', { className: 'ask', onsubmit: e => {
    e.preventDefault();
    [answer.hidden, answer.textContent] = [!state.user.aiAllowed, tr('Đang xem hình từ camera')]; // without consent nothing is looked at yet
    run(send, async () => {
      try { answer.textContent = (await api('POST', '/api/ask', { text: text.value, cameraId: from.value })).answer; answer.hidden = false; } catch (error) { answer.hidden = true; throw error; }
      pin.hidden = !can('admin');
    });
  } }, text, h('div', { className: 'row' }, from, send), tries, answer, pin, h('small', {}, tr('Ảnh được gửi tới dịch vụ AI mà quản trị viên đã chọn. AI có thể nhầm, nên đừng dùng thay cho báo động.')));
}

/* ---------- map editor ---------- */

const getScan = async id => (await api('GET', `/api/scans/${id}`)).arrayBuffer();

function editMap() {
  const map = structuredClone(state.map), box = h('div', { className: 'house' }), panel = h('div', { className: 'panel' });
  let selected = map.pins[0]?.cameraId ?? state.cameras[0]?.id, changed = false, saved = false, last = structuredClone(map), at = 0;
  const fresh = new Map(), sent = new Map(); // models that are only in this browser so far, by an id below zero, and their id once sent
  let part = map.scans?.[0]?.id;
  const past = [], undo = button('undo-2', tr('Hoàn tác'), () => { if (!past.length) return; last = past.pop(); Object.assign(map, structuredClone(last)); [at, changed] = [0, past.length > 0]; house.map = null; draw(); }, { 'aria-disabled': 'true' });
  /** Called after every change. One drag is one step back. */
  function touched() {
    if (Date.now() - at > 800) past.push(last);
    [changed, at, last] = [true, Date.now(), structuredClone(map)];
    undo.setAttribute('aria-disabled', 'false');
  }
  const blank = () => !map.surfaces.length && !map.scans?.length, save = button('', tr('Lưu bản đồ'), e => run(e.currentTarget, async () => {
    const next = structuredClone({ ...map, scans: map.scans ?? [] });
    for (const s of next.scans) {
      if (fresh.has(s.id) && !sent.has(s.id)) sent.set(s.id, (await api('POST', '/api/scans', new Blob([fresh.get(s.id)], { type: 'model/gltf-binary' }))).id);
      s.id = sent.get(s.id) ?? s.id;
    }
    await api('PUT', '/api/map', next);
    [state.map, saved] = [next, true];
    el.close();
    route();
  }, tr('Đã lưu bản đồ')), { className: 'primary' });
  const el = dialog(map.surfaces.length || map.scans?.length ? tr('Sửa bản đồ') : tr('Dựng bản đồ'), h('div', { className: 'editor' }, box, panel), () => house?.dispose()), hint = empty('box', tr('Bản đồ đang trống'), tr('Quét phòng, nhập tệp GLB hoặc nhập kích thước phòng để bắt đầu.'));
  el.append(h('footer', { className: 'row end' }, undo, save));
  el.classList.add('wide');
  el.addEventListener('cancel', leave, true);
  el.querySelector('header button').replaceWith(iconButton('x', tr('Đóng'), leave));
  el.querySelector('header button').focus();
  async function leave(e) {
    if (e.type === 'cancel' && e.target !== el) return;
    e.preventDefault();
    e.stopImmediatePropagation();
    if (!changed || saved || await confirm(tr('Bỏ các thay đổi trên bản đồ?'), tr('Bỏ thay đổi'))) el.close();
  }
  let house;
  try { house = new House(box, {
    onSelect: id => { selected = id; draw(); },
    onPlace: (id, x, z) => { Object.assign(map.pins.find(p => p.cameraId === id), { x, z }); touched(); draw(); },
    getScan: async id => fresh.has(id) ? fresh.get(id).slice(0) : getScan(id),
  }); } catch {
    el.querySelector('footer').remove();
    return el.querySelector('.editor').replaceWith(empty('box', tr('Trình duyệt này không hiện được hình 3D'), tr('Hãy bật tăng tốc đồ hoạ trong cài đặt trình duyệt. Các mục khác vẫn dùng bình thường.')));
  }
  /** Puts a model beside what is already on the map. */
  function addScan(raw, name, min, max) {
    const id = -1 - fresh.size, x = map.surfaces.length || map.scans?.length ? bounds(map).max.x + 0.3 - min[0] : 0;
    fresh.set(id, raw);
    (map.scans ??= []).push({ id, name, x, y: 0, z: 0, turn: 0, min, max, cut: 0 });
    part = id;
    touched();
    house.map = null;
    draw();
  }
  box.append(hint);
  const file = h('input', { type: 'file', accept: '.glb,model/gltf-binary', hidden: true, onchange: async () => {
    const [picked] = file.files;
    file.value = '';
    if (!picked) return;
    toast(tr('Đang chuẩn bị mô hình. Bản quét lớn có thể mất khoảng một phút.'));
    await run(null, async () => {
      if (!/\.glb$/i.test(picked.name)) throw new Refused(tr('Hãy chọn tệp GLB. Trong ứng dụng quét, chọn xuất GLTF hoặc GLB.'));
      if (picked.size > 300 * 2 ** 20) throw new Refused(tr('Tệp lớn hơn 300 MB. Hãy quét từng tầng hoặc xuất bản nhẹ hơn.'));
      const { open, straighten, pack, dispose } = await import('./scan.js');
      let model, min, max, raw;
      try {
        ({ model, min, max } = straighten(await open(await picked.arrayBuffer())));
        raw = await pack(model);
      } catch (error) {
        console.error(error);
        throw new Refused(tr('Không đọc được mô hình này. Hãy xuất lại từ ứng dụng quét rồi thử lần nữa.'));
      }
      dispose(model);
      if (raw.byteLength > 40 * 2 ** 20) throw new Refused(tr('Mô hình vẫn lớn hơn 40 MB sau khi làm nhẹ. Hãy quét từng tầng hoặc xuất bản nhẹ hơn.'));
      if (el.open) addScan(raw, picked.name.replace(/\.glb$/i, '').slice(0, 60) || tr('Bản quét'), min, max);
    }, tr('Đã thêm mô hình. Hãy kiểm tra rồi bấm Lưu bản đồ.'));
  } });
  const show = () => { hint.hidden = map.surfaces.length + map.pins.length + (map.scans?.length ?? 0) > 0; house.update({ map, names: names(), events: [], now: now(), selected }); };
  const slider = (label, key, min, max, unit, pin = map.pins.find(p => p.cameraId === selected)) => {
    const out = h('output', {}, pin[key].toFixed(unit === 'm' ? 1 : 0) + unit);
    const input = h('input', { type: 'range', 'aria-label': label, min, max, step: unit === 'm' ? 0.1 : 1, oninput: () => { pin[key] = +input.value; touched(); out.textContent = (+input.value).toFixed(unit === 'm' ? 1 : 0) + unit; show(); } });
    input.value = pin[key];
    return h('label', { className: 'range' }, h('span', {}, label), out, input);
  };
  function draw() {
    show();
    undo.setAttribute('aria-disabled', !past.length);
    save.disabled = !changed && blank();
    const { min, max } = bounds(map), scan = map.scans?.find(s => s.id === part) ?? map.scans?.[0], pin = map.pins.find(p => p.cameraId === selected);
    const width = h('input', { type: 'number', min: 1, max: 50, step: 0.1, value: 4, required: true }), length = h('input', { type: 'number', min: 1, max: 50, step: 0.1, value: 5, required: true });
    panel.replaceChildren(
      h('section', {}, h('h3', {}, tr('Mô hình từ điện thoại'), iconButton('circle-help', tr('Nên chọn cách nào'), scanHelp)),
        h('div', { className: 'even' }, button('camera', tr('Quét phòng'), () => scanRoom(addScan)), button('upload', tr('Nhập tệp GLB'), () => file.click())), file,
        scan && [map.scans.length > 1 && select(map.scans.map(s => [s.id, s.name]), scan.id, id => { part = +id; draw(); }, { 'aria-label': tr('Mô hình đang sửa') }),
          field(tr('Tên'), h('input', { type: 'text', value: scan.name, maxLength: 60, onchange: e => { scan.name = e.target.value.trim() || scan.name; touched(); draw(); } })),
          slider(tr('Trái, phải'), 'x', min.x - 10, max.x + 10, 'm', scan), slider(tr('Trước, sau'), 'z', min.z - 10, max.z + 10, 'm', scan), slider(tr('Độ cao sàn'), 'y', -5, 30, 'm', scan), slider(tr('Xoay'), 'turn', -180, 180, '°', scan),
          cutSlider(scan),
          button('trash-2', tr('Xoá mô hình này'), () => { map.scans = map.scans.filter(s => s !== scan); touched(); draw(); }, { className: 'plain' })]),
      h('section', {}, h('h3', {}, tr('Phòng nhập tay'), helpLink('made')), h('form', { className: 'row bottom', onsubmit: e => { e.preventDefault(); addRoom(map, +width.value, +length.value); touched(); house.map = null; draw(); } },
        field(tr('Rộng (m)'), width), field(tr('Dài (m)'), length), h('button', {}, icon('plus'), tr('Thêm phòng'))),
      map.surfaces.length > 0 && button('trash-2', tr('Xoá phòng nhập tay'), async () => { if (await confirm(tr('Xoá các phòng nhập tay? Vị trí camera và mô hình từ điện thoại vẫn được giữ.'), tr('Xoá phòng'))) { map.surfaces = []; touched(); draw(); } }, { className: 'plain' })),
      state.cameras.length > 0 && h('section', {}, h('h3', {}, tr('Camera'), helpLink('pins')), select(sortedCameras().map(c => [c.id, c.name]), selected, id => { selected = id; draw(); }, { 'aria-label': tr('Camera đang sửa') }),
        pin ? [h('p', { className: 'muted' }, tr('Kéo hình thoi của camera trên mô hình, hoặc dùng thanh trượt.')),
          slider(tr('Trái, phải'), 'x', min.x - 5, max.x + 5, 'm'), slider(tr('Trước, sau'), 'z', min.z - 5, max.z + 5, 'm'), slider(tr('Độ cao'), 'y', 0, 33, 'm'),
          slider(tr('Hướng nhìn'), 'heading', -180, 180, '°'), slider(tr('Góc nhìn'), 'view', 20, 180, '°'), slider(tr('Tầm nhìn'), 'range', 1, 30, 'm'),
          button('x', tr('Bỏ khỏi bản đồ'), () => { map.pins = map.pins.filter(p => p !== pin); touched(); draw(); }, { className: 'plain' })]
          : button('plus', tr('Đặt vào bản đồ'), () => { map.pins.push({ cameraId: selected, x: (min.x + max.x) / 2, y: 2.2, z: (min.z + max.z) / 2, heading: 0, view: 90, range: 5 }); touched(); draw(); })));
  }
  /** Hides the ceiling and what hangs from it, for scans whose ceiling covers the view. */
  function cutSlider(scan) {
    const top = Math.max(1, scan.max[1]), text = v => v >= top ? tr('Không cắt') : `${v.toFixed(1)}m`, out = h('output', {}, text(scan.cut || top));
    const input = h('input', { type: 'range', 'aria-label': tr('Cắt phần trên'), min: 0.5, max: top, step: 'any', oninput: () => { scan.cut = +input.value >= top - 0.02 ? 0 : +input.value; touched(); out.textContent = text(scan.cut || top); show(); } });
    input.value = scan.cut || top;
    return h('label', { className: 'range' }, h('span', {}, tr('Cắt phần trên')), out, input);
  }
  draw();
}

const scanHelp = () => dialog(tr('Dựng mô hình từ điện thoại'), h('div', { className: 'stack' },
  h('h3', {}, tr('Giống thật nhất: ứng dụng quét')),
  h('p', {}, tr('Dùng một ứng dụng quét 3D như Polycam trên iPhone. Đi chậm quanh nhà, xuất tệp GLTF hoặc GLB, rồi bấm Nhập tệp GLB ở đây. iPhone Pro có LiDAR cho kết quả tốt nhất. Nhà nhiều tầng thì quét từng tầng.')),
  h('p', { className: 'muted' }, tr('Nếu ứng dụng hỏi, hãy chọn xử lý trên máy để hình trong nhà không phải gửi đi.')),
  h('h3', {}, tr('Nhanh, không cần cài gì: quét phòng')),
  h('p', {}, tr('Mở Buddy Vision trên điện thoại, đứng giữa phòng, chụp một vòng rồi ngắm từng góc tường. Tường và sàn có ảnh thật, còn đồ đạc nằm bẹt trên đó. Kích thước chỉ gần đúng. Ảnh được xử lý ngay trên điện thoại.'))));

/* ---------- scanning a room with the phone ---------- */

/** Takes photos all around, marks the corners, then hands the finished room to onDone(raw, name, min, max). */
function scanRoom(onDone) {
  const video = h('video', { muted: true, playsInline: true, autoplay: true }), over = h('canvas', { 'aria-hidden': 'true' }), say = h('p', { role: 'status' }), tools = h('div', { className: 'row' });
  const stage = h('div', { className: 'stage' }, video, over), body = h('div', { className: 'stack' }), shots = [], corners = [];
  const tall = h('input', { type: 'number', min: 0.8, max: 2, step: 0.05, value: 1.4, required: true });
  let stream, room, lens, q, turning = 0, left, top, up = false, busy = false, closed = false, before;
  const el = dialog(tr('Quét phòng'), body, () => { closed = true; removeEventListener('deviceorientation', listen); stream?.getTracks().forEach(t => t.stop()); }, { guarded: () => shots.length > 0 });
  el.classList.add('capture');

  body.replaceChildren(h('ol', {}, [tr('Đứng giữa phòng, chỗ nhìn thấy mọi góc tường.'), tr('Cầm điện thoại dọc, ngang ngực, và giữ đều độ cao đó.'), tr('Đứng yên một chỗ, xoay cả người.')].map(t => h('li', {}, t))),
    h('form', { className: 'stack', onsubmit: e => { e.preventDefault(); run(e.submitter, begin); } }, field(tr('Điện thoại cách sàn (m)'), tall, tr('Đo càng đúng thì kích thước phòng càng đúng.')),
      h('small', {}, tr('Ảnh được xử lý ngay trên điện thoại. Chỉ mô hình đã dựng được lưu vào máy chủ của bạn.')), h('div', { className: 'row end' }, h('button', { className: 'primary' }, icon('camera'), tr('Bắt đầu')))));

  function listen(e) {
    if (e.beta === null) return;
    q = room.pose(e, screen.orientation?.angle ?? 0);
    const at = performance.now(), past = at - before?.at; // over a moment, so a trembling hand does not count as turning
    if (before && past < 150) return;
    if (before) turning = q.angleTo(before.q) / past * 1000;
    before = { q, at };
  }

  async function begin() {
    const allowed = window.DeviceOrientationEvent?.requestPermission?.(); // iPhone only asks right after a tap
    if (await allowed?.catch(() => 'denied') === 'denied') throw new Refused(tr('Buddy Vision cần cảm biến chuyển động để đo phòng. Hãy tải lại trang, bấm Bắt đầu và chọn Cho phép.'));
    room = await import('./room.js');
    if (closed) return;
    addEventListener('deviceorientation', listen);
    try {
      stream = await navigator.mediaDevices.getUserMedia({ audio: false, video: { facingMode: { ideal: 'environment' }, width: { ideal: 1440 }, height: { ideal: 1080 } } });
    } catch { throw new Refused(tr('Không mở được camera. Hãy cho phép Buddy Vision dùng camera trong cài đặt trình duyệt.')); }
    if (closed) return stream.getTracks().forEach(t => t.stop());
    video.srcObject = stream;
    await video.play();
    for (let i = 0; i < 20 && !q; i++) await new Promise(done => setTimeout(done, 100));
    if (!q) { stream.getTracks().forEach(t => t.stop()); throw new Refused(tr('Thiết bị này không có cảm biến chuyển động. Hãy mở Buddy Vision trên điện thoại.')); }
    const f = room.forward(q);
    left = room.targets(video.videoWidth, video.videoHeight, Math.atan2(f.x, -f.z));
    body.replaceChildren(stage, say, tools);
    sweep();
    draw();
  }

  function sweep() {
    say.textContent = tr`Đưa vòng tròn vào từng chấm và giữ yên. Còn ${left.length} ảnh.`;
    tools.replaceChildren(...shots.length > 7 ? [button('', tr('Bỏ qua phần còn lại'), mark)] : []);
  }

  async function shoot(target) {
    busy = true;
    try {
      const shot = { q: q.clone() }, scale = Math.min(1, 1280 / Math.max(video.videoWidth, video.videoHeight));
      const picture = (scale, read) => {
        const canvas = h('canvas', { width: Math.round(video.videoWidth * scale), height: Math.round(video.videoHeight * scale) }), pen = canvas.getContext('2d', { willReadFrequently: read });
        pen.imageSmoothingQuality = 'high';
        pen.drawImage(video, 0, 0, canvas.width, canvas.height);
        return canvas;
      };
      const large = picture(scale), small = picture(128 / Math.max(video.videoWidth, video.videoHeight), true);
      Object.assign(shot, { width: large.width, height: large.height, small: small.getContext('2d').getImageData(0, 0, small.width, small.height) });
      shot.blob = await new Promise(done => large.toBlob(done, 'image/jpeg', 0.9));
      shots.push(shot);
      left = left.filter(t => t !== target);
      navigator.vibrate?.(30);
      if (left.length) sweep(); else mark();
    } finally { busy = false; }
  }

  const height = () => +tall.value;
  function mark() {
    left = [];
    const last = corners.length > 0 && button('undo-2', tr('Bỏ góc vừa rồi'), () => { if (top && corners.length === 1) top = undefined; else corners.pop(); if (!corners.length) top = undefined; up = up && corners.length > 0; mark(); }, { className: 'icon-only', title: tr('Bỏ góc vừa rồi') });
    if (corners.length === 1 && !top) {
      say.textContent = tr('Ngước lên góc trần ngay phía trên góc vừa rồi, rồi bấm Đánh dấu.');
      tools.replaceChildren(last, button('', tr('Đánh dấu'), () => {
        if (room.forward(q).y <= 0) return toast(tr('Hãy ngước điện thoại lên góc trần.'), true);
        top = q.clone();
        mark();
      }, { className: 'primary' }));
      return;
    }
    say.textContent = !corners.length ? tr('Ngắm một góc phòng, đúng chỗ hai bức tường gặp sàn. Chọn góc không bị đồ đạc che.')
      : tr`Đã có ${corners.length} góc. ${up ? tr('Ngắm góc trần tiếp theo.') : tr('Ngắm góc sàn tiếp theo. Góc bị che thì đổi sang góc trần.')}`;
    tools.replaceChildren(...[last, corners.length > 0 && button('', up ? tr('Dùng góc sàn') : tr('Dùng góc trần'), () => { up = !up; mark(); }), button('', tr('Đánh dấu'), () => {
      const level = up ? room.ceilingAt(room.aim(corners[0].q, height()), top, height()) : 0;
      if (!room.aim(q, height(), level)) return toast(up ? tr('Hãy ngước điện thoại lên góc trần.') : tr('Hãy chúc điện thoại xuống góc sàn.'), true);
      corners.push({ q: q.clone(), up });
      navigator.vibrate?.(30);
      mark();
    }, corners.length < 3 ? { className: 'primary' } : {}), corners.length > 2 && button('check', tr('Đủ góc'), e => run(e.currentTarget, finish), { className: 'primary' })].filter(Boolean));
  }

  async function finish() {
    const scan = { shots, corners, top, height: height() };
    if (!room.outline(scan)) throw new Refused(tr('Các góc này chưa khép thành phòng. Hãy đánh dấu đủ mọi góc quanh bạn.'));
    say.textContent = tr('Đang dựng phòng. Việc này có thể mất tới một phút.');
    await new Promise(done => setTimeout(done, 50)); // lets the message show
    const built = await room.build(scan);
    if (closed) return;
    if (!built) throw new Refused(tr('Chưa dựng được phòng từ các góc này. Hãy bỏ góc bị lệch rồi thử lại.'));
    stream.getTracks().forEach(t => t.stop());
    const name = h('input', { type: 'text', value: tr('Phòng'), required: true, maxLength: 60 }), length = h('input', { type: 'number', min: 0.5, max: 40, step: 0.01, value: built.longest.toFixed(2), required: true });
    body.replaceChildren(h('form', { className: 'stack', onsubmit: e => { e.preventDefault(); run(e.submitter, async () => {
      const { straighten, pack, dispose } = await import('./scan.js');
      built.model.scale.setScalar(+length.value / built.longest);
      const { model, min, max } = straighten(built.model), raw = await pack(model);
      dispose(model);
      shots.length = 0;
      el.close();
      onDone(raw, name.value.trim() || tr('Phòng'), min, max);
    }); } }, h('p', {}, tr`Đã dựng xong phòng có ${built.room.points.length} bức tường, trần cao khoảng ${built.room.ceiling.toFixed(1)} m.`), field(tr('Tên phòng'), name),
      field(tr('Bức tường dài nhất (m)'), length, tr('Nếu có thước, hãy đo và sửa số này. Cả phòng sẽ được chỉnh theo.')), h('div', { className: 'row end' }, h('button', { className: 'primary' }, tr('Thêm vào bản đồ')))));
  }

  /** Draws the ring, the directions still to photograph and the marked corners over the picture. */
  function draw() {
    if (closed || !stage.isConnected) return;
    requestAnimationFrame(draw);
    const { clientWidth: w, clientHeight: tallness } = stage, ratio = Math.min(devicePixelRatio, 2);
    if (over.width !== Math.round(w * ratio) || over.height !== Math.round(tallness * ratio)) [over.width, over.height] = [Math.round(w * ratio), Math.round(tallness * ratio)];
    const pen = over.getContext('2d'), half = Math.max(video.videoWidth, video.videoHeight) / 2 * Math.max(w / video.videoWidth, tallness / video.videoHeight);
    pen.setTransform(ratio, 0, 0, ratio, w / 2 * ratio, tallness / 2 * ratio);
    pen.clearRect(-w, -tallness, 2 * w, 2 * tallness);
    const dot = (x, y, r, fill) => { pen.beginPath(); pen.arc(x, y, r, 0, 7); pen.fillStyle = fill; pen.fill(); pen.lineWidth = 2; pen.strokeStyle = '#14203a'; pen.stroke(); };
    const place = d => room.onPicture(d, q)?.map(v => v * half);
    let near, off = 9;
    for (const t of left) {
      const at = place(t), angle = room.forward(q).angleTo(t);
      if (angle < off) [near, off] = [t, angle];
      if (at) dot(...at, 9, '#fff');
    }
    if (near && off > 0.5) { // nothing in view: point the way
      const c = near.clone().applyQuaternion(q.clone().conjugate()), a = Math.atan2(-c.y, c.x);
      dot(Math.cos(a) * w * 0.36, Math.sin(a) * w * 0.36, 7, '#ecc077');
    }
    const ceiling = top && room.ceilingAt(room.aim(corners[0].q, height()), top, height());
    for (const c of corners) {
      const p = room.aim(c.q, height(), c.up ? ceiling : 0);
      if (!p) continue;
      const at = place(room.toward(p, q, height()));
      if (at) dot(...at, 9, '#ecc077');
    }
    const still = near && off < 0.09;
    for (const [color, line] of [['#14203a', 5], ['#fff', 2.5]]) {
      pen.strokeStyle = still && line < 5 ? '#ecc077' : color;
      pen.lineWidth = line;
      pen.beginPath();
      pen.arc(0, 0, 20, 0, 7);
      if (!left.length) { pen.moveTo(-9, 0); pen.lineTo(9, 0); pen.moveTo(0, -9); pen.lineTo(0, 9); }
      pen.stroke();
    }
    if (still && !busy && turning < 0.25) shoot(near);
  }
}

/* ---------- cameras ---------- */

/** Over HTTP/1.1 a browser opens six connections to a server, and every video holds one: the rest of the app needs some too. */
const mostLive = () => (performance.getEntriesByType('navigation')[0]?.nextHopProtocol === 'http/1.1' ? 4 : Infinity);

function cameras(at = '') {
  const nodes = tree(), list = sortedCameras().map(cam => ({ ...tile(cam), name: plain(cam.name), id: cam.id, place: placeOf(cam) }));
  const groups = nodes.length ? [...nodes, { id: 0, kind: 'cctv', name: tr('Chưa xếp khu vực') }].map(p => ({ ...p, items: list.filter(t => t.place === p.id) })).filter(p => p.items.length) : [];
  const area = select([['', tr('Mọi khu vực')], ...indented(nodes), ...groups.some(p => !p.id) ? [['0', tr('Chưa xếp khu vực')]] : []], '', v => { history.replaceState(null, '', v ? `#/cameras/${v}` : '#/cameras'); filter(); }, { 'aria-label': tr('Lọc theo khu vực') });
  if (nodes.some(p => String(p.id) === at) || at === '0' && groups.some(p => !p.id)) area.value = at;
  const find = h('input', { type: 'search', placeholder: slash(tr('Tìm camera')), 'aria-label': tr('Tìm camera theo tên'), oninput: () => filter() });
  const none = empty('cctv', tr('Không có camera nào khớp'), tr('Hãy thử tên khác, hoặc xem lại mọi camera.'), button('x', tr('Bỏ lọc'), () => all(), { className: 'primary' }));
  none.hidden = true;
  const dead = button('triangle-alert', '', () => { dead.setAttribute('aria-pressed', dead.ariaPressed !== 'true'); filter(); }, { 'aria-pressed': 'false', hidden: true }), count = h('span');
  dead.append(count);
  const all = () => { [find.value, area.value] = ['', '']; dead.setAttribute('aria-pressed', 'false'); filter(); find.focus(); };
  function filter() {
    const bad = list.filter(t => failing(t.id)).length;
    count.textContent = tr`${bad} đang gặp lỗi`;
    dead.hidden = !bad;
    if (!bad) dead.setAttribute('aria-pressed', 'false');
    const ids = area.value && inside(+area.value);
    for (const t of list) t.el.hidden = ids && !ids.has(t.place) || !t.name.includes(plain(find.value.trim())) || (dead.ariaPressed === 'true' && !failing(t.id));
    none.hidden = !list.length || list.some(t => !t.el.hidden);
    for (const p of groups) p.el.hidden = p.items.every(t => t.el.hidden);
    arrangeWall();
  }
  const min = state.layout.tile === 'compact' ? 180 : 380, grid = (items, own) => { const el = h('div', { className: `tiles ${state.layout.tile}` }, items.map(t => t.el)); return own ? el : fit(el, min, false); }, areas = h('div', { className: 'areas' });
  // Every area is as many columns wide as it has cameras, so that all pictures on the page line up.
  const line = new ResizeObserver(() => {
    const all = Math.max(1, Math.floor((areas.clientWidth + 16) / (min + 16)));
    areas.style.setProperty('--across', all);
    for (const p of groups) { const n = Math.min(all, p.items.length); p.el.style.gridColumn = `span ${n}`; p.el.style.setProperty('--across', n); }
  });
  for (const p of groups) p.el = h('section', { className: 'area' }, h('h2', {}, icon(PLACES[p.kind]?.[1] ?? p.kind), p.name, p.parentId > 0 && h('small', {}, placePath(p.parentId).join(', '))), grid(p.items, true));
  areas.append(...groups.map(p => p.el));
  line.observe(areas);
  // Phát tất cả: all cameras on one screen, each with its lightest video. Only those in sight play, and none while the page is hidden.
  // sessionStorage keeps it on after a look at one camera, and when the page renews itself.
  const wall = h('div', {}, groups.length ? areas : grid(list)), playing = () => !!sessionStorage.playAll, sight = new Set();
  const eyes = new IntersectionObserver(seen => { for (const e of seen) sight[e.isIntersecting ? 'add' : 'delete'](e.target); sync(); }, { rootMargin: '100px' });
  const due = () => (playing() && !document.hidden ? list.filter(t => sight.has(t.el) && !lost(t.id) && !covered(t.id)) : []);
  const sync = () => { const now = due().slice(0, mostLive()); list.filter(t => !now.includes(t)).forEach(t => t.play(false)); now.forEach(t => t.play(true)); };
  const wake = () => list.forEach(t => t.wake());
  function arrangeWall() {
    if (!playing()) return;
    const n = list.filter(t => !t.el.hidden).length, width = wall.clientWidth;
    const height = innerHeight - (phone.matches ? nav.offsetHeight + 24 : wall.getBoundingClientRect().top + scrollY + parseFloat(getComputedStyle(main).paddingBottom)); // a phone scrolls the buttons away
    const { across, tile } = wallOf(n, width, height);
    wall.style.setProperty('--across', across);
    wall.style.setProperty('--tile', `${tile}px`);
  }
  const playAll = button('', '', () => {
    if (playing()) delete sessionStorage.playAll; else sessionStorage.playAll = 1;
    drawWall();
    if (playing() && phone.matches) wall.scrollIntoView({ block: 'start', behavior: 'smooth' });
    if (due().length > mostLive()) toast(tr`Kết nối này chỉ phát được ${mostLive()} camera cùng lúc. Các camera khác hiện ảnh chụp.`);
  });
  function drawWall() {
    const on = playing();
    playAll.replaceChildren(icon(on ? 'square' : 'play'), h('span', {}, on ? tr('Dừng tất cả') : tr('Phát tất cả')));
    wall.className = on ? 'wall' : '';
    size.disabled = on; // still there, so that no other button moves under the pointer
    arrangeWall();
    sync();
  }
  list.forEach(t => eyes.observe(t.el));
  const afloat = canFloat && list.length > 0 && button('picture-in-picture-2', tr('Cửa sổ nổi'), () => (floating.on() ? floating.close() : floating.start())), pressed = () => { if (afloat) afloat.ariaPressed = floating.on(); };
  pressed();
  addEventListener('floated', pressed);
  const small = state.layout.tile === 'compact', size = button('layout-dashboard', small ? tr('Ô lớn') : tr('Ô nhỏ'), async () => { menu.hidePopover(); await arrange(l => { l.tile = small ? 'large' : 'compact'; }); route(); });
  const menu = h('div', { className: 'menu', popover: 'auto' }, size, phone.matches && afloat, can('admin') && button('map-pin', tr('Khu vực'), () => { menu.hidePopover(); managePlaces(); }),
    phone.matches && can('admin') && button('network', tr('Quản trị'), () => { location.hash = '#/manage'; }));
  main.replaceChildren(...[heading([tr('Camera'), helpLink('add')], dead, list.length > 6 && find, nodes.length > 0 && area,
    list.length > 0 && h('span', { className: 'asked' }, playAll, helpLink('play-all')),
    afloat && !phone.matches && h('span', { className: 'asked' }, afloat, helpLink('several')),
    list.length > 0 && button('ellipsis', tr('Khác'), null, { popoverTargetElement: menu }), list.length > 0 && menu,
    can('admin') && button('plus', tr('Thêm camera'), addCameras, { className: 'primary' })),
  list.length ? wall : noCameras(), none].flat().filter(Boolean));
  filter();
  drawWall();
  const room = new ResizeObserver(arrangeWall);
  room.observe(main);
  addEventListener('resize', arrangeWall);
  document.addEventListener('visibilitychange', sync);
  addEventListener('recovered', wake);
  return { tick: () => { list.forEach(t => t.tick()); filter(); sync(); }, leave: () => {
    removeEventListener('floated', pressed);
    removeEventListener('resize', arrangeWall);
    document.removeEventListener('visibilitychange', sync);
    removeEventListener('recovered', wake);
    [room, eyes, line].forEach(o => o.disconnect());
    list.forEach(t => t.stop());
  } };
}

/* ---------- how the cameras are doing, for admins ---------- */

const CONDITIONS = { lost: [tr('Mất kết nối'), 'wifi-off'], trouble: [tr('Cần xem'), 'triangle-alert'], unknown: [tr('Chưa đo'), 'ellipsis'], good: [tr('Ổn định'), 'check'] };
const figure = (n, digits) => n.toLocaleString(locale, { maximumFractionDigits: digits });
/** Bits a second, as internet plans count them. */
const speed = bits => bits === null ? tr('Chưa rõ') : bits >= 1e6 ? `${figure(bits / 1e6, 1)} Mbps` : `${figure(bits / 1e3, 0)} kbps`;
const delay = ms => ms === null ? tr('Chưa rõ') : `${ms < 1 ? '< 1' : figure(ms, 0)} ms`;
const share = part => part === null ? tr('Chưa rõ') : `${figure(part * 100, 2)}%`;

const highest = (points, series) => Math.max(...points.flatMap(p => series.map(s => p[s.key] ?? 0)), 1);
/** 0, or less in a freezer. */
const lowest = (points, series) => Math.min(...points.flatMap(p => series.map(s => p[s.key] ?? 0)), 0);

/** A line for each series over one scale. Where nothing was measured the line stops, so that no data never looks like zero. */
function curves(points, from, until, series) {
  const W = 600, H = 120, step = (until - from) / 96, top = highest(points, series), bottom = lowest(points, series);
  const x = p => (p.at + step / 2 - from) / (until - from) * W, y = v => H - (v - bottom) / (top - bottom) * (H - 4) - 2;
  const svg = document.createElementNS('http://www.w3.org/2000/svg', 'svg');
  svg.setAttribute('viewBox', `0 0 ${W} ${H}`);
  svg.setAttribute('preserveAspectRatio', 'none');
  svg.setAttribute('aria-hidden', 'true');
  for (const s of series) {
    let d = '', before;
    for (const p of points) {
      if (p[s.key] === null) { before = undefined; continue; }
      d += `${before && p.at - before.at < step * 1.5 ? 'L' : 'M'}${x(p).toFixed(1)} ${y(p[s.key]).toFixed(1)}h.01`;
      before = p;
    }
    const path = document.createElementNS('http://www.w3.org/2000/svg', 'path');
    path.setAttribute('d', d);
    path.setAttribute('class', s.name);
    svg.append(path);
  }
  return svg;
}

function lines(points, from, until, series, unit) {
  const step = (until - from) / 96, place = p => (p.at + step / 2 - from) / (until - from) * 100;
  const needle = h('i', { className: 'needle', hidden: true }), tip = h('p', { className: 'tip', hidden: true });
  const hide = () => { needle.hidden = tip.hidden = true; };
  const plot = h('div', { className: 'plot', onpointerleave: hide, onpointermove: e => {
    const box = plot.getBoundingClientRect(), at = from + (e.clientX - box.left) / box.width * (until - from), p = points.find(p => at >= p.at && at < p.at + step);
    if (!p) return hide();
    needle.hidden = tip.hidden = false;
    needle.style.left = `${place(p)}%`;
    tip.style.left = `${Math.min(Math.max(place(p), 18), 82)}%`;
    tip.replaceChildren(h('strong', {}, when(p.at)), ...series.map(s => h('span', {}, series.length > 1 ? `${s.text}: ${unit(p[s.key])}` : unit(p[s.key]))));
  } }, curves(points, from, until, series), needle, tip);
  return h('div', {}, h('div', { className: 'scale' }, h('small', {}, lowest(points, series) < 0 ? tr`Từ ${unit(lowest(points, series))} đến ${unit(Math.max(...points.flatMap(p => series.map(s => p[s.key] ?? -Infinity))))}` : tr`Cao nhất ${unit(highest(points, series))}`), series.length > 1 && h('small', { className: 'series' }, series.map(s => h('span', {}, h('i', { className: s.name }), s.text)))), plot);
}

const axis = (from, until) => h('div', { className: 'ticks', 'aria-hidden': 'true' }, [0, .25, .5, .75, 1].map(part => {
  const at = new Date((from + part * (until - from)) * 1000), long = until - from > 2 * 86400;
  return h('span', { style: `left:${part * 100}%` }, long ? at.toLocaleDateString(locale, { day: 'numeric', month: 'numeric' }) : at.toLocaleTimeString(locale, { hour: '2-digit', minute: '2-digit' }));
}));

/** When the camera answered, when it did not, and when nobody asked because the server was off. */
function presenceStrip(points, from, until) {
  const step = (until - from) / 96;
  return h('div', { className: 'answered' }, points.map(p => h('i', { className: p.up === 1 ? '' : p.up > 0 ? 'some' : 'none', style: `left:${(p.at - from) / (until - from) * 100}%;width:calc(${100 / 96}% + .5px)`, title: `${when(p.at)}: ${share(p.up)}` })));
}

const volume = bytes => bytes >= 1e9 ? `${figure(bytes / 1e9, 1)} GB` : bytes >= 1e6 ? `${figure(bytes / 1e6, 1)} MB` : `${figure(Math.ceil(bytes / 1e3), 0)} KB`;
const countryNames = new Intl.DisplayNames([locale], { type: 'region' });
const country = code => code ? countryNames.of(code) : tr('Chưa rõ nước');

/** Where a camera sends to on the internet. Without reports from the router nothing is known, and that is what it says. */
function whereTo(c, data, open) {
  const f = data.flows, hours = Math.round((data.until - data.from) / 3600);
  if (!f) return h('section', { className: 'where' }, h('h3', {}, tr('Kết nối ra Internet')), h('p', { className: 'muted' }, tr('Chưa biết camera gửi dữ liệu tới IP hay nước nào, vì dữ liệu đó đi thẳng qua router.'), ' ', h('a', { href: '#/settings/router' }, tr('Nhận dữ liệu từ router'))));
  const none = !c.tracked ? tr('Chưa nhận ra card mạng của camera này, nên chưa ghép được với dữ liệu của router.')
    : !f.hours ? tr('Chưa có dữ liệu từ router, nên chưa biết camera này gửi đi đâu.')
      : tr`Router chưa báo kết nối Internet nào của camera này. Router có gửi dữ liệu trong ${f.hours} trên ${hours} giờ.`;
  return h('section', { className: 'where' }, h('h3', {}, tr('Kết nối ra Internet')), c.destinations.length ? c.destinations.map(d => {
    const key = `${c.id} ${d.country}`;
    return h('details', { open: open.has(key), ontoggle: e => { e.stopPropagation(); e.currentTarget.open ? open.add(key) : open.delete(key); } },
      h('summary', {}, h('span', {}, h('strong', {}, country(d.country)), d.abroad && h('small', { className: 'abroad' }, tr('Nước ngoài'))), h('small', {}, tr`Gửi ${volume(d.sent)}, nhận ${volume(d.received)}`)),
      h('ul', {}, d.top.map(x => h('li', {}, h('code', {}, x.ip), h('small', {}, tr`Gửi ${volume(x.sent)}, nhận ${volume(x.received)}, lần cuối ${when(x.last)}`)))),
      d.addresses > d.top.length && h('small', {}, tr`Và ${d.addresses - d.top.length} địa chỉ khác`));
  }) : h('p', { className: 'muted' }, none), h('p', { className: 'muted' }, [tr('Kết nối ra Internet do router báo, chỉ tính IPv4. Nước được tra trong máy chủ này theo địa chỉ IP, nên có thể sai với dịch vụ có máy chủ ở nhiều nước.'),
    f.sampled > 1 && tr`Router chỉ báo khoảng 1 trong ${f.sampled} kết nối, nên có thể sót.`].filter(Boolean).join(' ')));
}

const flow = c => c.source || c.points.some(p => p.sent !== null) ? [{ key: 'sent', name: 'one', text: tr('Gửi') }, { key: 'received', name: 'two', text: tr('Nhận') }] : [{ key: 'video', name: 'one', text: tr('Hình tới máy chủ') }];

/** One camera over time. All of them together are on the page Quản trị, see manage.js. */
function monitor(id) {
  if (!id) return void location.replace('#/manage'); // where all cameras were until 1.30
  let period = state.monitored?.period ?? '1', asked = 0, turn = 0;
  const open = new Set(), box = h('div', { className: 'monitor' }, h('p', { className: 'loading' }, tr('Đang tải')));
  const pick = select([['1', tr('24 giờ qua')], ['7', tr('7 ngày qua')]], period, v => { period = v; load(); }, { 'aria-label': tr('Khoảng thời gian') });
  const details = (c, data) => {
    const [text, name] = CONDITIONS[c.state], traffic = flow(c), counted = traffic.length > 1;
    const rows = [[tr('Địa chỉ'), c.host], [tr('Đo lần cuối'), c.checked ? when(c.checked) : tr('Chưa đo')], ...counted ? [[tr('Hình tới máy chủ'), speed(c.video)], ...c.source ? [[tr('Lưu lượng đo bởi'), c.source === 'snmp' ? 'SNMP' : 'UniFi']] : [], ...c.snmp?.uptime ? [[tr('Bật liên tục từ'), when(now() - c.snmp.uptime)]] : []] : []];
    const charts = c.points.length > 0 && [h('section', {}, h('div', { className: 'scale' }, h('h3', {}, tr('Kết nối')), h('small', { className: 'series' }, [['up', tr('Có kết nối')], ['none', tr('Bị mất')], ['blank', tr('Không đo')]].map(([key, text]) => h('span', {}, h('i', { className: key }), text)))), presenceStrip(c.points, data.from, data.until), axis(data.from, data.until)),
      c.points.some(p => traffic.some(s => p[s.key] !== null)) && h('section', {}, h('h3', {}, counted ? tr('Lưu lượng của camera') : tr('Hình tới máy chủ')), lines(c.points, data.from, data.until, traffic, speed), axis(data.from, data.until)),
      c.points.some(p => p.answer !== null) && h('section', {}, h('h3', {}, tr('Thời gian trả lời')), lines(c.points, data.from, data.until, [{ key: 'answer', name: 'one', text: tr('Trả lời') }], delay), axis(data.from, data.until)), whereTo(c, data, open)];
    return h('section', { className: `card state-${c.state}` }, h('p', { className: 'who' }, icon(name), h('strong', {}, c.reasons.join(', ') || text)),
      h('div', { className: 'about overview' }, manage.rings(c), manage.abroadLine(c),
        c.state === 'lost' && h('p', {}, h('a', { href: '#/help/camera-lost' }, tr('Camera báo không kết nối được: thử từng bước'))),
        c.bridged && h('p', { className: 'muted' }, tr('Camera này đi qua một cầu nối trên máy chủ, nên số liệu kết nối là của cầu nối.')),
        c.snmp?.error && h('p', { className: 'failed' }, icon('triangle-alert'), h('span', {}, c.snmp.error)),
        !counted && !data.router && h('p', { className: 'muted' }, tr('Nhà dùng UniFi thì biết được lưu lượng của mọi camera, kể cả camera không có SNMP.'), ' ', h('a', { href: '#/settings/router' }, tr('Kết nối UniFi'))),
        h('details', { open: open.has('more'), ontoggle: e => { e.currentTarget.open ? open.add('more') : open.delete('more'); } }, h('summary', {}, tr('Thông số khác')), h('dl', {}, rows.map(([what, value]) => h('div', {}, h('dt', {}, what), h('dd', {}, value))))),
        h('div', { className: 'row wrap even' }, h('a', { className: 'button', href: cameraHref(c.id) }, tr('Mở camera')), !c.bridged && button('', c.snmp ? tr('Sửa SNMP') : tr('Thiết lập SNMP'), () => editSNMP(c, load)))),
      h('div', { className: 'charts' }, charts || h('p', { className: 'muted' }, tr('Chưa có số liệu. Lần đo đầu tiên có trong vòng một phút.'))));
  };
  const draw = () => {
    const { data } = state.monitored, c = data.cameras.find(x => x.id === id);
    keepFocus(box, () => box.replaceChildren(c ? details(c, data) : empty('cctv', tr('Không tìm thấy camera'), tr('Có thể camera đã bị xoá.'), h('a', { className: 'button', href: '#/manage' }, tr('Về Quản trị')))));
  };
  const load = async () => {
    const mine = ++turn;
    asked = now();
    try { const got = await api('GET', `/api/monitor?days=${period}`); if (mine === turn) { state.monitored = { period, data: got }; draw(); } } catch (error) {
      if (mine === turn && !state.monitored) box.replaceChildren(empty('wifi-off', tr('Chưa tải được dữ liệu'), error.message, again(load)));
    }
  };
  const title = state.cameras.find(c => c.id === id)?.name ?? 'Camera', top = heading(title, pick);
  top.firstChild.replaceWith(h('div', { className: 'row' }, h('a', { className: 'button plain square', href: '#/manage', 'aria-label': tr('Về Quản trị'), title: tr('Về Quản trị') }, icon('arrow-left')), h('h1', {}, title)));
  main.replaceChildren(top, box);
  if (state.monitored) draw();
  load();
  return { tick: () => { if (now() - asked > 29 && !box.querySelector('.tip:not([hidden])')) load(); } };
}

function editSNMP(c, done) {
  const old = c.snmp ?? { version: '3', port: 161, username: '', auth: 'SHA', privacy: 'AES' }, path = `/api/cameras/${encodeURIComponent(c.id)}/snmp`;
  const text = (value, props) => h('input', { type: 'text', value, autocomplete: 'off', spellcheck: false, ...props }), secret = props => h('input', { type: 'password', autocomplete: 'new-password', ...props });
  const keep = c.snmp && tr('Để trống nếu không đổi.'), user = text(old.username, { 'data-asked': '' }), authKey = secret(), privKey = secret(), community = secret(), port = h('input', { type: 'number', min: 1, max: 65535, value: old.port, required: true });
  const auth = select([['SHA', 'SHA'], ['SHA256', 'SHA-256'], ['MD5', 'MD5']], old.auth || 'SHA', () => {}), privacy = select([['AES', 'AES'], ['DES', 'DES']], old.privacy || 'AES', () => {});
  const safe = h('div', { className: 'stack' }, field(tr('Tên người dùng SNMP'), user), h('div', { className: 'pair' }, field(tr('Mật khẩu xác thực'), authKey, keep), field(tr('Kiểu xác thực'), auth), field(tr('Mật khẩu mã hoá'), privKey, keep), field(tr('Kiểu mã hoá'), privacy)));
  const plainly = h('div', { className: 'stack' }, field('Community', community, keep), h('p', { className: 'muted' }, tr('Phiên bản 2c gửi community không mã hoá trong mạng nhà. Chỉ dùng khi camera không có phiên bản 3, và đừng dùng lại mật khẩu khác.')));
  const show = v => { safe.hidden = v !== '3'; plainly.hidden = v === '3'; }, version = select([['3', tr('SNMP 3, có mã hoá')], ['2c', 'SNMP 2c']], old.version, show), save = h('button', { className: 'primary' }, tr('Thử và lưu'));
  show(old.version);
  const el = dialog(tr`SNMP của ${c.name}`, h('form', { className: 'stack', onsubmit: e => {
    e.preventDefault();
    run(save, async () => { await api('PUT', path, { version: version.value, port: +port.value, username: user.value.trim(), authKey: authKey.value, auth: auth.value, privKey: privKey.value, privacy: privacy.value, community: community.value }); el.close(); done(); }, tr('Camera đã trả lời. Lưu lượng sẽ có sau khoảng một phút.'));
  } }, h('p', {}, tr('Hãy bật SNMP trong trang của camera trước, rồi nhập đúng thông tin ở đó. Buddy Vision chỉ đọc, không đổi gì trên camera.')),
  h('div', { className: 'pair' }, field(tr('Phiên bản'), version), field(tr('Cổng'), port)), safe, plainly,
  h('div', { className: 'row end' }, c.snmp && button('', tr('Tắt SNMP'), e => run(e.currentTarget, async () => { await api('DELETE', path); el.close(); done(); }, tr('Đã tắt SNMP'))), save)), undefined, { guarded: true });
}

/* ---------- places and who may see them ---------- */

/** Sites, buildings, floors, rooms and open spaces, and which camera is where. */
function managePlaces() {
  const list = h('div', { className: 'stack' }), chosen = new Set(), told = h('p', { role: 'status' });
  const redraw = control => { draw(); control?.focus(); }, setAll = value => Object.fromEntries([...chosen].map(id => [id, value]));
  const reload = async () => { [state.places, state.cameras] = await Promise.all([api('GET', '/api/places'), api('GET', '/api/cameras')]); draw(); };
  const every = h('input', { type: 'checkbox', onchange: () => { for (const x of list.querySelectorAll('[data-camera]')) { x.checked = every.checked; every.checked ? chosen.add(x.dataset.camera) : chosen.delete(x.dataset.camera); } count(); } });
  const where = select([], '', () => count(), { 'aria-label': tr('Khu vực') });
  const move = button('', tr('Chuyển'), async () => { await sortOut(move, '/api/cameras/places', setAll(+where.value), tr`Đã chuyển ${chosen.size} camera`); redraw(move); }, { className: 'primary' });
  const sorts = Object.entries(ENVIRONMENTS).map(([to, text]) => { const b = button('', text, async () => { await classify(b, setAll(to), tr`Đã đổi ${chosen.size} camera`); redraw(b); }); return b; });
  const count = () => {
    const n = chosen.size;
    told.textContent = n ? tr`Đã chọn ${n} camera` : tr('Chọn một hay nhiều camera, rồi đặt một lần.');
    [every.checked, every.indeterminate] = [n === state.cameras.length, n > 0 && n < state.cameras.length];
    for (const b of sorts) b.disabled = !n;
    move.disabled = !n || !where.value;
  };
  const remove = p => async e => {
    const c = e.currentTarget, up = p.parentId ? `"${place(p.parentId).name}"` : tr('ngoài cùng');
    if (await confirm(tr`Xoá "${p.name}"? Camera và khu vực bên trong được chuyển ra ${up}. Quyền xem đã cấp riêng cho khu vực này cũng mất.`, tr('Xoá khu vực'))) run(c, async () => { await api('DELETE', `/api/places/${p.id}`); await reload(); }, tr('Đã xoá khu vực'));
  };
  function draw() {
    for (const id of chosen) if (!state.cameras.some(c => c.id === id)) chosen.delete(id);
    const nodes = tree(), kept = where.value, hints = state.cameras.filter(c => !c.environment && c.environmentGuess);
    where.replaceChildren(...[['', tr('Chọn khu vực')], ...indented(nodes), ['0', tr('Chưa xếp khu vực')]].map(([value, text]) => h('option', { value }, text)));
    where.value = nodes.some(p => String(p.id) === kept) || kept === '0' ? kept : '';
    list.replaceChildren(h('section', {}, h('h3', {}, h('span', {}, tr('Các khu vực'), helpLink('areas')), button('plus', tr('Thêm khu vực'), () => editPlace({ parentId: 0, kind: nodes.length ? 'room' : 'building', name: '', address: '' }, reload))),
      nodes.length ? h('ul', { className: 'people tree' }, nodes.map(p => {
        const count = state.cameras.filter(c => inside(p.id).has(c.placeId)).length;
        return h('li', { style: `--depth: ${p.depth}` }, icon(PLACES[p.kind][1]), h('div', {}, h('strong', {}, p.name), h('small', {}, [PLACES[p.kind][0], p.address, tr`${count} camera`].filter(Boolean).join(', '))),
          PLACES[p.kind][2] < 4 && iconButton('plus', tr`Thêm khu vực trong ${p.name}`, () => editPlace({ parentId: p.id, kind: { site: 'building', building: 'floor', floor: 'room' }[p.kind], name: '', address: '' }, reload)),
          iconButton('pencil', tr`Sửa ${p.name}`, () => editPlace(p, reload)), iconButton('trash-2', tr`Xoá ${p.name}`, remove(p)));
      })) : h('p', { className: 'muted' }, tr('Chia nhà theo địa điểm, toà nhà, tầng, phòng và khoảng trống như sân, vườn. Bạn có thể bỏ qua cấp nào không cần. Camera sẽ được xếp nhóm theo khu vực, và mỗi người có thể chỉ được xem một vài khu vực.'))),
    state.cameras.length > 0 ? h('section', { className: 'stack' }, h('h3', {}, h('span', {}, tr('Đặt cho nhiều camera'), helpLink('environment')), hints.length > 0 && button('check', tr`Dùng gợi ý cho ${hints.length} camera`, async e => { await classify(e.currentTarget, Object.fromEntries(hints.map(c => [c.id, c.environmentGuess])), tr('Đã xếp theo gợi ý')); redraw(); })),
      h('div', { className: 'checks', role: 'group', 'aria-label': tr('Chọn camera') }, h('label', {}, every, h('strong', {}, tr('Chọn tất cả'))), sortedCameras().map(c => {
        const input = h('input', { type: 'checkbox', checked: chosen.has(c.id), 'data-camera': c.id, onchange: () => { input.checked ? chosen.add(c.id) : chosen.delete(c.id); count(); } });
        return h('label', {}, input, h('span', { className: 'apart-if-wide' }, c.name, h('small', {}, [placeOf(c) ? place(c.placeId).name : nodes.length > 0 && tr('Chưa xếp khu vực'), ENVIRONMENTS[c.environment] ?? (c.environmentGuess === 'indoor' ? tr('Có vẻ trong nhà') : c.environmentGuess ? tr('Có vẻ ngoài trời') : tr('Chưa rõ trong hay ngoài'))].filter(Boolean).join(', '))));
      })),
      told, nodes.length > 0 && h('div', { className: 'row' }, where, move), h('div', { className: 'even' }, sorts),
      h('small', {}, tr('Camera trong nhà không hiện phần nắng mưa. Ban công, sân, cổng là ngoài trời.'))) : '');
    count();
  }
  draw();
  dialog(tr('Khu vực'), list, route);
}

function editPlace(p, done) {
  const next = { ...p }, body = h('div', { className: 'stack' }), save = h('button', { className: 'primary' }, tr('Lưu khu vực'));
  const name = h('input', { type: 'text', value: p.name, required: true, maxLength: 60, oninput: () => { next.name = name.value; } });
  const address = h('input', { type: 'text', value: p.address, maxLength: 200, oninput: () => { next.address = address.value; } });
  function draw() {
    const larger = tree().filter(x => PLACES[x.kind][2] < PLACES[next.kind][2] && x.id !== p.id);
    if (!larger.some(x => x.id === next.parentId)) next.parentId = 0;
    name.placeholder = { site: tr('Nhà Đà Lạt'), building: tr('Nhà chính'), floor: tr('Tầng 1'), room: tr('Phòng khách'), open: tr('Sân sau') }[next.kind];
    body.replaceChildren(h('div', { className: 'pair' }, field(tr('Loại'), select(Object.entries(PLACES).map(([k, [text]]) => [k, text]), next.kind, v => { next.kind = v; draw(); })),
      field(tr('Nằm trong'), select([['0', tr('Không nằm trong khu vực nào')], ...indented(larger)], String(next.parentId), v => { next.parentId = +v; }))), field(tr('Tên'), name),
    next.kind === 'site' ? field(tr('Địa chỉ (không bắt buộc)'), address) : '', h('div', { className: 'row end' }, save));
  }
  draw();
  const el = dialog(p.id ? tr('Sửa khu vực') : tr('Thêm khu vực'), h('form', { onsubmit: e => {
    e.preventDefault();
    run(save, async () => { await api(p.id ? 'PUT' : 'POST', p.id ? `/api/places/${p.id}` : '/api/places', { parentId: next.parentId, kind: next.kind, name: next.name, address: next.kind === 'site' ? next.address : '' }); el.close(); await done(); }, tr('Đã lưu khu vực'));
  } }, body), undefined, { guarded: true });
  name.focus();
}

/** The cameras an access setting lets someone see, as the server works it out. */
const seen = a => { const ids = new Set(a.places.flatMap(id => [...inside(id)])); return state.cameras.filter(c => !a.limited || ids.has(c.placeId) || a.cameras.includes(c.id)); };
const aboutAccess = a => (!a.limited ? tr('Xem mọi camera') : [...a.places.map(id => place(id)?.name), ...a.cameras.map(id => names()[id])].filter(Boolean).join(', ').replace(/^(?=.)/, tr('Chỉ xem ')) || tr('Chưa được xem camera nào'));

function editAccess(u, done) {
  const areas = new Set(u.access.places), cams = new Set(u.access.cameras), body = h('div', { className: 'stack' }), save = h('button', { className: 'primary' }, tr('Lưu quyền xem'));
  let limited = u.access.limited;
  const chosen = () => { // what lies inside a chosen place is not listed again
    const within = id => placeChain(id).some(p => areas.has(p));
    return { limited, places: limited ? [...areas].filter(id => !within(place(id)?.parentId)) : [], cameras: limited ? [...cams].filter(id => !within(state.cameras.find(c => c.id === id)?.placeId)) : [] };
  };
  const box = (set, id, parts, given, depth) => {
    const input = h('input', { type: 'checkbox', checked: given || set.has(id), disabled: given, onchange: () => { input.checked ? set.add(id) : set.delete(id); draw(`${id}`); }, 'data-id': id });
    return h('label', { style: `--depth: ${depth}` }, input, parts, given && h('small', {}, tr('đã gồm')));
  };
  const way = (value, title, text) => h('label', { className: 'item' }, h('input', { type: 'radio', name: 'limited', checked: limited === value, onchange: () => { limited = value; draw(); } }), h('span', {}, h('strong', {}, title), h('small', {}, text)));
  function draw(focus) {
    const cameraBox = (c, given, depth) => box(cams, c.id, [icon('cctv'), h('span', {}, c.name)], given, depth);
    const branch = (parent, given, depth) => state.places.filter(p => p.parentId === parent).flatMap(p => {
      const all = given || areas.has(p.id);
      return [box(areas, p.id, [icon(PLACES[p.kind][1]), h('strong', {}, p.name)], given, depth), ...sortedCameras().filter(c => c.placeId === p.id).map(c => cameraBox(c, all, depth + 1)), ...branch(p.id, all, depth + 1)];
    });
    const loose = sortedCameras().filter(c => !placeOf(c)), sees = seen(chosen());
    body.replaceChildren(h('div', { role: 'radiogroup', 'aria-label': tr('Phạm vi') }, way(false, tr('Mọi camera'), tr('Kể cả camera thêm sau này')), way(true, tr('Chỉ khu vực và camera được chọn'), tr('Chọn một khu vực là gồm mọi camera bên trong, kể cả camera chuyển vào sau'))),
      limited ? h('div', { className: 'tree checks', role: 'group', 'aria-label': tr('Được xem') }, branch(0, false, 0), loose.map(c => cameraBox(c, false, 0))) : '',
      h('p', { role: 'status', className: sees.length ? '' : 'failed' }, !limited ? tr('Xem được mọi camera.') : sees.length ? tr`Xem được ${sees.length} trên ${state.cameras.length} camera: ${sees.map(c => c.name).join(', ')}.` : tr('Chưa chọn gì, nên người này không xem được camera nào.')),
      limited ? h('small', {}, tr('Sự kiện, cảnh báo, bản đồ và thông báo trên điện thoại cũng chỉ còn những camera này.')) : '', h('div', { className: 'row end' }, save));
    if (focus) body.querySelector(`[data-id="${CSS.escape(focus)}"]`)?.focus();
  }
  draw();
  const el = dialog(tr`${u.name} được xem gì`, h('form', { onsubmit: e => {
    e.preventDefault();
    run(save, async () => { await api('PUT', `/api/users/${u.id}/access`, chosen()); el.close(); done(); }, tr('Đã lưu quyền xem'));
  } }, body), undefined, { guarded: true });
}

async function reloadCameras() {
  [state.cameras, state.map] = await Promise.all([api('GET', '/api/cameras'), api('GET', '/api/map')]);
}

/** An IP address or a name with a dot, alone or as the web or RTSP address of a camera. */
function isAddress(text) {
  const host = text.replace(/^(https?|rtsps?):\/\//i, '').split(/[/?#]/)[0].split('@').at(-1);
  let url;
  try { url = new URL(`http://${host}`); } catch { return false; }
  const name = host.replace(/:\d*$/, '');
  return url.hostname.startsWith('[') || (/^[\d.]+$/.test(name) ? url.hostname === name : /^[a-z\d-]+(\.[a-z\d-]+)+$/i.test(name));
}

/** First asks how: nothing is searched before the person chooses it. `home` is the spoke whose page it was opened from. */
function addCameras(home) {
  let found = [], brands = [], homes = [], at = Number.isInteger(home) ? home : 0, busy = false, byHand = false, byLabel = false, turn = 0;
  const chosen = new Set(), results = new Map(), list = h('div', { className: 'found' });
  const logins = new Map(), accounts = h('div', { className: 'stack' }); // each brand has its own account, and each home too
  const isNew = id => id.endsWith('|new'); // cameras without a password, which get this one; it is never shown again, so it is typed in the open
  const login = id => {
    if (!logins.has(id)) logins.set(id, { user: h('input', { type: 'text', value: 'admin', autocomplete: 'off', spellcheck: false }), password: h('input', { type: isNew(id) ? 'text' : 'password', autocomplete: isNew(id) ? 'off' : 'new-password', autocapitalize: 'none', spellcheck: false }) });
    return logins.get(id);
  };
  const address = h('input', { type: 'text', placeholder: '192.168.1.20', spellcheck: false, required: true, 'data-asked': '', 'aria-label': tr('Địa chỉ camera') }), put = h('button', {}, tr('Thêm vào danh sách'));
  const why = h('small', {}, tr('Hãy chọn ít nhất một camera ở trên.')), guides = h('div'), again = button('refresh-cw', tr('Tìm lại'), search), back = button('arrow-left', tr('Cách khác'), () => show(false), { className: 'plain other-way' }), add = h('button', { className: 'primary' }, tr('Thêm camera'));
  const host = url => { try { return new URL(url.includes('://') ? url : `http://${url}`).hostname; } catch { return url; } };
  const spokeOf = f => +(/\.s(\d+)\.spoke$/.exec(host(f.url))?.[1] ?? 0), group = f => `${f.brand}|${spokeOf(f)}${f.new ? '|new' : ''}`, homeName = id => homes.find(s => s.id === id)?.name;
  const title = f => f.name || f.model || localHost(host(f.url));
  const brand = id => brands.find(b => b.id === id);
  const guide = b => h('details', {}, h('summary', {}, b.name), h('p', {}, h('strong', {}, tr`Nhập: ${b.account}`)), h('ol', {}, b.steps.map(s => h('li', {}, s))), h('p', { className: 'muted' }, tr`Có thêm: ${b.extras}`));
  const pending = () => (found ?? []).filter(f => chosen.has(f.url) && !f.added && results.get(f.url) !== true);
  function draw() {
    const count = pending().length;
    add.textContent = busy ? tr('Đang thêm') : count > 1 ? tr`Thêm ${count} camera` : tr('Thêm camera');
    add.disabled = busy || !count;
    why.hidden = busy || !!count;
    again.disabled = !found || busy;
    back.disabled = busy;
    form.hidden = byLabel || byHand && !found.length;
    const ids = [...new Set(pending().map(group))];
    if (!busy) refresh(accounts, [ids, brands.length, homes.length], () => ids.map(id => [id, brand(id.split('|')[0]), homeName(+id.split('|')[1])]).map(([id, b, there]) => h('section', {}, h('h3', {}, isNew(id) ? tr`Mật khẩu mới cho camera ${b?.name ?? ''}` : there ? tr`Tài khoản ${b?.name ?? 'camera'} ở ${there}` : tr`Tài khoản ${b?.name ?? 'camera'}`), isNew(id) ? h('small', {}, tr('Từ 8 đến 32 ký tự, có cả chữ và số. Hãy ghi lại, vì app không hiện lại mật khẩu.')) : b && h('small', {}, b.account),
      isNew(id) ? field(tr('Mật khẩu mới'), login(id).password) : h('div', { className: 'pair' }, field(tr('Tên đăng nhập'), login(id).user), field(tr('Mật khẩu'), login(id).password)))));
    if (!found) return list.replaceChildren(h('p', { className: 'loading', role: 'status' }, at ? tr`Đang tìm camera ở ${homeName(at) ?? tr('nhà đó')}. Thường mất dưới 30 giây.` : tr('Đang tìm camera trong mạng nhà bạn. Thường mất dưới 15 giây.')));
    if (!found.length && byHand) return list.replaceChildren();
    if (!found.length) return list.replaceChildren(h('p', {}, tr('Chưa thấy camera nào. Hãy xem hướng dẫn theo hãng hoặc nhập địa chỉ bên dưới.')));
    list.replaceChildren(...found.map(f => {
      const done = f.added || results.get(f.url) === true, failed = typeof results.get(f.url) === 'string' && results.get(f.url);
      const box = h('input', { type: 'checkbox', checked: done || chosen.has(f.url), disabled: done || busy, onchange: () => { box.checked ? chosen.add(f.url) : chosen.delete(f.url); draw(); } });
      return h('div', { className: 'item' }, h('label', {}, box, h('span', {}, h('strong', {}, title(f)), h('small', {}, done ? tr('Đã thêm') : whatIs(f, brand(f.brand)?.name, localHost(host(f.url)))))),
        f.new && !done && h('p', { className: 'about' }, tr('Camera này chưa có mật khẩu. Chọn camera rồi đặt mật khẩu bên dưới.')),
        f.closed && !f.new && !done && h('p', { className: 'about' }, tr('Camera có đó nhưng chưa cho app khác xem. Bật ONVIF hoặc RTSP trong app của hãng, rồi bấm Tìm lại.')), f.closed && !f.new && !done && brand(f.brand) && guide(brand(f.brand)),
        failed && h('p', { className: 'failed', role: 'alert' }, icon('triangle-alert'), failed), failed && brand(f.brand) && guide(brand(f.brand)));
    }));
  }
  async function search() {
    const mine = ++turn;
    found = undefined;
    draw();
    const got = await run(null, () => api('POST', '/api/discover', { network: '', spoke: at })) ?? [];
    if (mine !== turn) return; // the person chose another way meanwhile
    found = [...got, ...(found ?? []).filter(f => !got.some(g => g.url === f.url))]; // what was typed during the search stays
    for (const f of got) if (!f.added && !f.closed && !f.new) chosen.add(f.url);
    draw();
  }
  /** Shows one way of adding cameras, or the choice between them. */
  function show(way) {
    turn++;
    byHand = way === 'hand';
    byLabel = way === 'label';
    byLabel ? label.start() : label.stop();
    list.closest('section').hidden = byLabel;
    found = [];
    chosen.clear();
    ways.hidden = !!way;
    steps.hidden = !way;
    again.hidden = byHand;
    caption.textContent = byHand ? tr('Nhập địa chỉ camera') : tr('Camera tìm thấy');
    hint.textContent = byHand ? tr('Chỉ cần nhập địa chỉ IP, máy chủ tự tìm phần còn lại.') : tr('Không thấy camera? Chỉ cần nhập địa chỉ IP, máy chủ tự tìm phần còn lại.');
    byHand ? typing.after(list) : typing.before(list);
    draw();
    if (way === 'scan') search();
    (byHand ? address : way ? back : ways.querySelector('button')).focus();
  }
  const xiaomiPart = h('details', { ontoggle: () => { if (xiaomiPart.open && xiaomiPart.childElementCount === 1) xiaomiPart.append(xiaomi()); } }, h('summary', {}, tr('Thêm camera Xiaomi, IMILAB')));
  const caption = h('span'), hint = h('small');
  const typing = h('form', { className: 'row wrap by-hand', onsubmit: e => {
    e.preventDefault();
    const typed = address.value.trim(), url = inHome(typed, at);
    run(put, async () => { if (!isAddress(typed)) throw new Refused(tr('Hãy nhập địa chỉ IP như 192.168.1.20, hoặc tên miền của camera.')); });
    if (!isAddress(typed)) return;
    if (!found?.some(f => f.url === url)) found = [...found ?? [], { url, name: tr`Camera ${localHost(url)}`, model: '', brand: 'other', added: false }];
    chosen.add(url);
    address.value = '';
    draw();
  } }, address, put);
  const form = h('form', { onsubmit: async e => {
    e.preventDefault();
    const open = [...new Set(pending().map(group))].find(id => !login(id).password.value);
    if (open !== undefined && isNew(open)) return login(open).password.focus();
    if (open !== undefined && !await confirm(tr('Thêm camera không có mật khẩu?'), tr('Thêm không mật khẩu'), tr('Ô mật khẩu đang trống. Hầu hết camera cần mật khẩu, và có thể khoá tài khoản sau vài lần thử sai.'))) return login(open).password.focus();
    busy = true;
    for (const f of pending()) {
      draw();
      try { await api('POST', '/api/cameras', { name: title(f), url: f.url, username: login(group(f)).user.value, password: login(group(f)).password.value, new: !!f.new }); results.set(f.url, true); } catch (error) {
        results.set(f.url, error.message);
        chosen.delete(f.url); // adding again is a deliberate click, not a repeat
      }
    }
    busy = false;
    draw();
  } }, accounts,
  h('small', {}, tr('Camera cùng hãng dùng chung một tài khoản. Nếu khác nhau, hãy chọn và thêm từng nhóm. Mỗi camera chỉ được thử một lần để không bị khoá tài khoản.')), h('div', { className: 'row end' }, why, add));
  const way = (id, name, title, about) => h('li', {}, h('button', { type: 'button', onclick: () => show(id) }, icon(name), h('span', {}, h('strong', {}, title), h('small', {}, about)), icon('chevron-right')));
  const where = h('div', { hidden: true }), ways = h('div', { className: 'stack' }, where, h('ul', { className: 'ways' },
    way('label', 'qr-code', tr('Quét tem camera'), tr('Nhanh nhất với Imou, Ezviz: app tự tìm camera và đăng nhập.')),
    way('scan', 'search', tr('Tự tìm trong mạng'), tr('Máy chủ quét mạng nhà, thường mất dưới 15 giây.')),
    way('hand', 'pencil', tr('Tự nhập địa chỉ'), tr('Khi bạn đã biết địa chỉ IP hoặc tên miền của camera.'))), xiaomiPart);
  const label = readLabels(), steps = h('div', { className: 'stack' }, h('div', {}, back), label.el, h('section', {}, h('h3', {}, caption, again), list, typing, hint), form, h('section', {}, h('h3', {}, tr('Hướng dẫn theo hãng')), guides));
  dialog(tr('Thêm camera'), h('div', {}, ways, steps), async () => { label.stop(); await run(null, reloadCameras); route(); }, { guarded: () => pending().some(f => login(group(f)).password.value) });
  show(false);
  api('GET', '/api/spokes').then(list => {
    homes = list.filter(s => s.joinedAt);
    if (homes.length) where.replaceChildren(field(tr('Camera ở nhà nào'), select([['0', tr('Nhà có máy chủ')], ...homes.map(s => [String(s.id), s.name])], String(at), v => { at = +v; })));
    where.hidden = !homes.length;
    draw();
  }, () => {}); // without other homes the dialog is as it always was
  run(null, async () => { brands = await api('GET', '/api/brands'); guides.replaceChildren(...brands.map(guide)); draw(); });
}

/* ---------- one camera ---------- */

/** Changes one or many cameras at once. When something stops with it, or other people see more or less, the server says what, and it is asked first. */
const sortOut = (control, path, cameras, done) => run(control, async () => {
  const save = confirmed => api('PUT', path, { cameras, confirmed });
  try { await save(false); } catch (error) {
    const ask = { stops: [tr('Xếp vào trong nhà?'), tr('Xếp vào trong nhà')], access: [tr('Đổi người xem được camera?'), tr('Chuyển')] }[error.code];
    if (!ask) throw error;
    if (!await confirm(...ask, error.message, true)) return;
    await save(true);
  }
  await reloadCameras();
  toast(done);
});
const classify = (control, cameras, done) => sortOut(control, '/api/cameras/environments', cameras, done);

/** The places drawn for the sun on one camera: what is known now, and the usual hours. */
function sunAreas(sun) {
  const at = m => `${Math.min(Math.max((m - 360) / 7.2, 0), 100)}%`, time = m => `${Math.floor(m / 60)}:${String(m % 60).padStart(2, '0')}`; // from 6 to 18 o'clock
  return sun.areas.map(a => h('div', {}, h('strong', {}, a.name), h('p', { className: 'muted' }, a.text),
    a.hours.length > 0 && [h('div', { className: 'timeline', role: 'img', 'aria-label': tr`Thường có nắng ${a.hours.map(t => tr`từ ${time(t.from)} đến ${time(t.to)}`).join(', ')}` },
      h('div', { className: 'spans' }, a.hours.map(t => h('i', { className: 'event', style: `left: ${at(t.from)}; width: ${(t.to - t.from) / 7.2}%` }))), sun.minute >= 360 && sun.minute <= 1080 && h('i', { className: 'needle', style: `left: ${at(sun.minute)}` })),
    h('div', { className: 'ticks', 'aria-hidden': 'true' }, [6, 9, 12, 15, 18].map(n => h('span', { style: `left: ${at(n * 60)}` }, `${n}h`)))]));
}
const cameraPath = id => `/api/cameras/${encodeURIComponent(id)}`;

/** Sun and rain today, on the page of a camera that has some of it. Everything about it is set in Tự động hoá. */
function weatherCard(cam) {
  const box = h('div', { className: 'stack' }), rain = h('div', { className: 'stack' });
  const el = h('section', { className: 'card sun', hidden: true }, h('h2', {}, icon('sun'), tr('Thời tiết hôm nay'), helpLink('weather')), box, rain, can('admin') && h('div', { className: 'row end' }, h('a', { className: 'button', href: '#/settings/weather' }, icon('settings'), h('span', {}, tr('Sửa trong Tự động hoá')))));
  let asked = 0;
  const tick = () => { // a new picture is taken every five minutes
    if (Date.now() - asked < 300000) return;
    asked = Date.now();
    Promise.all([api('GET', `${cameraPath(cam.id)}/sun`), api('GET', '/api/watches')]).then(([sun, list]) => {
      const mine = list.filter(w => w.kind === 'laundry' && [w.cameraId, w.fromCameraId].includes(cam.id));
      box.replaceChildren(...sunAreas(sun));
      rain.replaceChildren(...mine.map(w => h('div', {}, h('strong', {}, w.name), h('p', { className: 'muted' }, w.enabled ? about(w) : tr('Đang tắt')))));
      box.hidden = !sun.areas.length;
      rain.hidden = !mine.length;
      el.hidden = box.hidden && rain.hidden;
    }, () => { asked = 0; }); // the page itself says when the server is lost
  };
  tick();
  return { el, tick };
}

/** In Tự động hoá: every rain reminder and every place drawn for the sun. Flows can wait for both. */
const weather = box => section(box, tr('Thời tiết hôm nay'), async () => {
  const [spots, watches] = await Promise.all([api('GET', '/api/weather'), api('GET', '/api/watches')]), ids = [...new Set(spots.filter(s => s.kind === 'sun').map(s => s.cameraId))];
  return { rains: watches.filter(w => w.kind === 'laundry'), suns: await Promise.all(ids.map(async id => ({ id, sun: await api('GET', `${cameraPath(id)}/sun`) }))) };
}, ({ rains, suns }) => {
  const again = () => { flows.fresh(); return weather(box); }, dry = sortedCameras().filter(c => c.environment !== 'indoor'), free = dry.filter(c => !suns.some(s => s.id === c.id)), mayAdd = can('admin') && dry.length > 0;
  /** What to draw on, and whether it can turn away from there, is asked of the camera. */
  const draw = (control, id) => run(control, async () => { const [sun, detail] = await Promise.all([api('GET', `${cameraPath(id)}/sun`), api('GET', cameraPath(id)).catch(() => ({}))]); editSun(cameraPath(id), state.cameras.find(c => c.id === id), sun, detail.panTilt || detail.zoom, again); });
  const pick = e => {
    if (free.length === 1) return void draw(e.currentTarget, free[0].id);
    const el = dialog(tr('Vẽ trên camera nào?'), h('div', { className: 'row wrap' }, free.map(c => button('cctv', c.name, async x => { await draw(x.currentTarget, c.id); el.close(); }))));
  };
  box.classList.add('sun');
  box.replaceChildren(h('h2', {}, icon('sun'), tr('Thời tiết hôm nay'), helpLink('weather')), h('p', { className: 'muted' }, tr('Camera ngoài trời nhận ra mưa và nắng. Luồng dùng được cả hai trong ô Khi, khối Nắng mưa.')),
    !dry.length && can('admin') ? h('p', { className: 'info' }, tr('Chưa có camera ngoài trời nào.'), ' ', h('a', { href: '#/cameras' }, tr('Xếp ở trang Camera'))) : '',
    h('div', { className: 'row between' }, h('h3', {}, tr('Mưa')), mayAdd && button('cloud-rain', tr('Nhắc khi mưa'), () => editWatch({ kind: 'laundry', name: '', cameraId: dry[0].id, fromCameraId: '', minutes: 15, from: '08:00', to: '18:00', enabled: true }, again))),
    rains.length ? h('ul', { className: 'people' }, rains.map(w => watchRow(w, again))) : h('p', { className: 'muted' }, tr('Nhắc cả nhà khi có vẻ đang mưa mà đồ còn phơi. Tính năng này cần dịch vụ AI.')),
    h('div', { className: 'row between' }, h('h3', {}, tr('Nắng')), mayAdd && free.length > 0 && button('pencil', tr('Vẽ vùng'), pick)),
    ...(suns.length ? suns.map(({ id, sun }) => h('div', { className: 'stack' }, h('div', { className: 'row between' }, h('a', { className: 'row', href: cameraHref(id) }, icon('cctv'), h('span', {}, cameraName(id))), can('admin') && iconButton('pencil', tr`Sửa vùng nắng ở ${cameraName(id)}`, e => draw(e.currentTarget, id))), sunAreas(sun))) : [h('p', { className: 'muted' }, tr('Vẽ chỗ phơi đồ, chỗ để xe hoặc chậu cây trên hình. Sau vài ngày nắng, Buddy Vision cho biết chỗ đó có nắng lúc nào.'))]));
});

/** Up to three boxes on the camera's picture: drag to move, drag the corner to resize, or use the arrow keys. */
function editSun(path, cam, sun, moves, done) {
  const areas = sun.areas.map(({ name, x, y, w, h }) => ({ name, x, y, w, h })), frame = h('div', { className: 'sunframe' }), list = h('div', { className: 'stack' });
  const relearn = h('input', { type: 'checkbox' }), save = h('button', { className: 'primary' }, tr('Lưu')), clamp = (v, min, max) => Math.min(Math.max(v, min), max);
  let changed = false;
  let picture = h('img', { src: `${path}/snapshot?small`, alt: tr`Ảnh mới nhất từ ${cam.name}`, draggable: false, onerror: () => { picture = h('p', { className: 'muted' }, tr('Chưa lấy được hình từ camera. Hãy đóng cửa sổ này rồi thử lại.')); save.disabled = true; draw(); } });
  const place = (el, a) => { Object.assign(el.style, { left: `${a.x * 100}%`, top: `${a.y * 100}%`, width: `${a.w * 100}%`, height: `${a.h * 100}%` }); };
  const change = (el, a, dx, dy, resize) => {
    if (resize) { a.w = clamp(a.w + dx, 0.05, 1 - a.x); a.h = clamp(a.h + dy, 0.05, 1 - a.y); } else { a.x = clamp(a.x + dx, 0, 1 - a.w); a.y = clamp(a.y + dy, 0, 1 - a.h); }
    changed = true;
    place(el, a);
  };
  function box(a) {
    const label = h('span', {}, a.name), corner = h('i');
    let last;
    const el = h('div', { className: 'sunbox', tabIndex: 0, role: 'group', 'aria-label': tr`Vùng ${a.name}. Phím mũi tên để dời, giữ Shift để đổi cỡ.`,
      onpointerdown: e => { e.preventDefault(); el.focus(); el.setPointerCapture(e.pointerId); last = { x: e.clientX, y: e.clientY, resize: e.target === corner }; },
      onpointermove: e => { if (!last) return; const r = frame.getBoundingClientRect(); change(el, a, (e.clientX - last.x) / r.width, (e.clientY - last.y) / r.height, last.resize); [last.x, last.y] = [e.clientX, e.clientY]; },
      onpointerup: () => { last = undefined; }, onpointercancel: () => { last = undefined; },
      onkeydown: e => { const d = { ArrowLeft: [-0.01, 0], ArrowRight: [0.01, 0], ArrowUp: [0, -0.01], ArrowDown: [0, 0.01] }[e.key]; if (d) { e.preventDefault(); change(el, a, ...d, e.shiftKey); } } }, label, corner);
    place(el, a);
    return { el, label };
  }
  function draw() {
    const boxes = areas.map(box);
    frame.replaceChildren(picture, ...picture.tagName === 'IMG' ? boxes.map(b => b.el) : []);
    const add = areas.length < 3 && picture.tagName === 'IMG' && button('plus', tr('Thêm vùng'), () => {
      areas.push({ name: [tr('Dây phơi'), tr('Chỗ để xe'), tr('Chậu cây')].find(n => !areas.some(a => a.name === n)) ?? '', x: 0.35, y: 0.35, w: 0.3, h: 0.3 });
      changed = true;
      draw();
      frame.lastElementChild.focus();
    });
    list.replaceChildren(...areas.map((a, i) => h('div', { className: 'row bottom' }, field(tr`Tên vùng ${i + 1}`, h('input', { type: 'text', value: a.name, required: true, maxLength: 40, oninput: e => { a.name = boxes[i].label.textContent = e.target.value; } })),
      iconButton('trash-2', tr`Xoá vùng ${a.name}`, () => { areas.splice(i, 1); changed = true; draw(); list.querySelector('button')?.focus(); }))), ...add ? [h('div', {}, add)] : []);
  }
  if (!areas.length) areas.push({ name: tr('Dây phơi'), x: 0.35, y: 0.35, w: 0.3, h: 0.3 });
  draw();
  const el = dialog(tr('Vẽ vùng nắng'), h('form', { className: 'stack', oninput: () => { changed = true; }, onsubmit: e => {
    e.preventDefault();
    run(save, async () => { done(await api('PUT', `${path}/sun`, { areas, relearn: relearn.checked })); el.close(); }, tr('Đã lưu vùng nắng'));
  } }, h('p', { className: 'muted' }, tr`Kéo khung tới chỗ cần xem nắng, kéo góc để đổi cỡ.${moves ? tr(' Mỗi lần xoay camera này, việc học bắt đầu lại từ đầu.') : ''}`), frame, list,
  sun.areas.length > 0 && h('label', { className: 'row' }, relearn, tr('Camera đã đổi hướng, học lại từ đầu')),
  h('small', {}, tr('Buddy Vision giữ một hình xám rất nhỏ mỗi 5 phút ban ngày, tự xoá sau 14 ngày.')), h('div', { className: 'row end' }, save)), undefined, { guarded: () => changed });
}

function camera(id, params) {
  const cam = state.cameras.find(c => c.id === id);
  if (!cam) return void main.replaceChildren(empty('cctv', tr('Không tìm thấy camera'), tr('Có thể camera đã bị xoá.'), h('a', { className: 'button', href: '#/cameras' }, tr('Xem mọi camera'))));
  const path = `/api/cameras/${encodeURIComponent(id)}`, side = h('div', { className: 'side' }), badge = h('span', { className: 'badge', hidden: true });
  const quality = h('div'), player = livePlayer(path, () => repair(), false, id);
  const minis = new Map(), shelf = h('div', { className: 'minis' }), most = () => (phone.matches ? 2 : 3), others = sortedCameras().filter(c => c.id !== id);
  // The address follows without adding a step to go back through.
  const address = (to, beside) => cameraHref(to, beside.length && { with: beside.join() });
  const beside = others.length > 0 && select([], '', v => { if (v && minis.size < most()) { put(v); arranged(); } }, { 'aria-label': tr('Xem cùng camera khác'), title: tr('Xem cùng camera khác') });
  function arranged() {
    history.replaceState(null, '', address(id, [...minis.keys()]));
    offer();
  }
  function offer() {
    if (!beside) return;
    const rest = others.filter(c => !minis.has(c.id)), full = minis.size >= most();
    beside.replaceChildren(h('option', { value: '' }, full ? tr`Đủ ${most()} khung` : tr('Thêm khung nhỏ')), ...rest.map(c => h('option', { value: c.id }, c.name)));
    beside.disabled = full || !rest.length;
    shelf.style.setProperty('--count', minis.size);
  }
  function put(other) {
    const { name } = state.cameras.find(c => c.id === other), mini = livePlayer(`/api/cameras/${encodeURIComponent(other)}`, () => '', true, other);
    mini.el.append(button('arrow-left-right', name, () => location.replace(address(other, [...minis.keys()].map(x => (x === other ? id : x)))), { className: 'swap', 'aria-label': tr`Đưa ${name} lên hình lớn`, title: tr`Đưa ${name} lên hình lớn` }),
      iconButton('x', tr`Đóng ${name}`, () => { drop(other); arranged(); beside.focus(); }));
    minis.set(other, mini);
    shelf.append(mini.el);
  }
  function drop(other) {
    minis.get(other).stop();
    minis.get(other).el.remove();
    minis.delete(other);
  }
  for (const other of new Set(params.get('with')?.split(','))) if (minis.size < most() && others.some(c => c.id === other)) put(other);
  offer();
  let replaying = false; // the pad turns the real camera, which is not what a recording shows
  const back = recordings(path, player, +params.get('at'), on => { player.el.classList.toggle('replaying', on); if (on !== replaying) { replaying = on; if (current === 'basic') show('basic'); } }), replay = button('history', tr('Xem lại'), () => { replay.setAttribute('aria-expanded', back.toggle()); }, { className: 'labelled', 'aria-expanded': String(!!params.get('at')) });
  if (rewound?.camera === id && params.get('at')) back.el.prepend(button('scan-search', tr('Về kết quả Rewind'), () => rewind(cam, rewound)));
  const repair = () => can('admin') && button('pencil', tr('Sửa kết nối'), () => editCamera(cam));
  const picture = lens(player.el), lid = can('operator') && eye(cam);
  if (lid) player.el.append(lid.el);
  player.el.querySelector('.controls').append(canFloat ? iconButton('picture-in-picture-2', tr('Cửa sổ nổi'), () => floating.show([id, ...minis.keys()])) : '', quality);
  let detail, stopPad, sun;
  const tab = (key, text) => h('button', { type: 'button', role: 'tab', id: `tab-${key}`, 'aria-controls': 'panel', 'aria-selected': 'false', onclick: () => show(key), onkeydown: e => {
    if (e.key === 'ArrowLeft' || e.key === 'ArrowRight') { const other = Object.values(tabsRow).find(t => t !== e.currentTarget); other.click(); other.focus(); }
  } }, text);
  const tabsRow = { basic: tab('basic', tr('Cơ bản')), advanced: tab('advanced', tr('Nâng cao')) };
  const body = h('div', { role: 'tabpanel', id: 'panel', 'aria-labelledby': 'tab-basic' });
  let current = 'basic';
  function show(key) {
    current = key;
    body.setAttribute('aria-labelledby', `tab-${key}`);
    for (const [k, t] of Object.entries(tabsRow)) { t.setAttribute('aria-selected', k === key); t.tabIndex = k === key ? 0 : -1; }
    stopPad?.();
    stopPad = undefined;
    const about = () => h('section', { className: 'card' }, h('h2', {}, tr('Thông tin'), helpLink('info')), h('dl', {},
      [[tr('Hãng'), detail.info.manufacturer], [tr('Mẫu'), detail.info.model], [tr('Phiên bản'), detail.info.firmware], [tr('Số máy'), detail.info.serial]].map(([k, v]) => [h('dt', {}, k), h('dd', {}, v || tr('Không rõ'))])));
    if (key === 'advanced') return body.replaceChildren(...[advanced(path), detail && about()].filter(Boolean));
    if (covered(id)) return body.replaceChildren(privacyCard(cam));
    if (!detail) return body.replaceChildren(h('p', { className: 'loading' }, tr('Đang hỏi camera')));
    const pad = !replaying && (detail.panTilt || detail.zoom) && can('operator') && movePad(path, detail);
    stopPad = pad ? () => { pad.stop(); picture.turn = undefined; } : undefined;
    picture.turn = pad && detail.panTilt ? pad.turn : undefined;
    if (cam.environment !== 'indoor') sun ??= weatherCard(cam);
    body.replaceChildren(...[pad && pad.el, sun?.el, !can('operator') && about()].filter(Boolean));
  }
  const recent = h('ul', { className: 'events' }), quiet = h('div', { className: 'quiet' });
  let away = false, shut = JSON.stringify(covered(id));
  const tick = () => {
    sun?.tick();
    if (lid) lid.tick();
    minis.forEach(m => m.cover());
    for (const el of [look, shooting]) if (el) el.hidden = !!covered(id);
    if (shut !== JSON.stringify(covered(id))) {
      shut = JSON.stringify(covered(id));
      player.cover();
      if (current === 'basic') show('basic');
    }
    drawBadge(badge, id);
    const gone = state.offline || !!lost(id);
    if (away && !gone) { // back again: whatever gave up starts over by itself
      player.wake();
      minis.forEach(m => m.wake());
      if (!detail) ask(); else if (body.querySelector('.empty')) show(current);
    }
    away = gone;
    const list = state.events.filter(x => x.cameraId === id);
    const silent = state.cameras.find(c => c.id === id)?.events;
    refresh(quiet, [silent, lost(id)], () => lost(id) ? '' : silent === 'failed' ? [h('p', { className: 'failed' }, tr('Camera không gửi được sự kiện, nên Buddy Vision không biết khi có người. '), can('admin') ? tr('Hãy kiểm tra mật khẩu và quyền ONVIF của tài khoản camera.') : tr('Hãy nhờ quản trị viên kiểm tra kết nối của camera này.')), h('div', { className: 'row' }, repair() || '', helpLink('no-events'))]
      : silent === 'none' ? h('p', { className: 'muted' }, tr('Camera này không hỗ trợ báo sự kiện. Bạn vẫn xem trực tiếp được.')) : '');
    refresh(recent, [list, !!activeEvent(id), silent], () => list.length ? eventRows(list, 5, true) : !silent && h('li', { className: 'muted' }, tr('Chưa có sự kiện nào từ camera này.')));
  };
  side.append(can('operator') ? h('div', { role: 'tablist', className: 'tabs', 'aria-label': tr('Chế độ') }, tabsRow.basic, tabsRow.advanced) : '', body);
  const other = cam.environment === 'indoor' ? 'outdoor' : 'indoor';
  const menu = h('div', { className: 'menu', popover: 'auto' }, button('pencil', tr('Sửa kết nối'), () => { menu.hidePopover(); editCamera(cam); }),
    button(other === 'indoor' ? 'house' : 'trees', other === 'indoor' ? tr('Xếp vào trong nhà') : tr('Xếp vào ngoài trời'), async e => { const control = e.currentTarget; menu.hidePopover(); await classify(control, { [id]: other }, other === 'indoor' ? tr('Đã xếp vào trong nhà') : tr('Đã xếp vào ngoài trời')); route(); }),
    button('trash-2', tr('Xoá camera'), async e => {
      const control = e.currentTarget;
      menu.hidePopover();
      if (await confirm(tr`Xoá ${cam.name}?`, tr('Xoá camera'), tr('Sự kiện và vị trí trên bản đồ cũng bị xoá.'), true)) run(control, async () => { await api('DELETE', path); await reloadCameras(); location.hash = '#/cameras'; }, tr('Đã xoá camera'));
    }, { className: 'risky' }));
  const look = can('operator') && button('scan-search', 'Rewind', () => rewind(cam), { className: 'labelled', title: tr('Tìm checkpoint: một chỗ trên hình đã thay đổi lúc nào') }),
    shooting = h('div', { className: 'asked shoot' }, button('camera', tr('Chụp ảnh'), e => run(e.currentTarget, () => takePicture(cam, player)), { className: 'labelled' }), helpLink('snapshot'));
  const tools = h('div', { className: 'row tools' }, beside && h('div', { className: 'asked' }, beside, helpLink('several')), replay, look, shooting,
      can('admin') && button('ellipsis', tr('Khác'), null, { className: 'labelled', popoverTargetElement: menu }), can('admin') && menu);
  const top = h('header', { className: 'top' }, h('div', { className: 'row named' }, h('a', { className: 'button plain square', href: '#/cameras', 'aria-label': tr('Về danh sách camera'), title: tr('Về danh sách camera') }, icon('arrow-left')), h('div', {}, h('h1', {}, cam.name), h('div', { className: 'row' }, placeOf(cam) > 0 && h('a', { className: 'where', href: `#/cameras/${cam.placeId}` }, placePath(cam.placeId).join(', ')), cam.environment && h('small', {}, ENVIRONMENTS[cam.environment]))), badge));
  const stage = h('div', { className: 'stage' }, h('div', {}, player.el, shelf), back.el), resized = () => {
    (narrow.matches ? stage : top).append(tools);
    while (minis.size > most()) drop([...minis.keys()].at(-1));
    offer();
  };
  resized();
  main.replaceChildren(top, h('div', { className: 'camera' }, h('div', { className: 'seen' }, stage, h('section', { className: 'card' }, h('h2', {}, icon('bell'), tr('Vừa xảy ra'), helpLink('recent')), quiet, recent)), side));
  show(params.get('tab') === 'advanced' && can('operator') ? 'advanced' : 'basic');
  const ask = () => (async () => {
    detail = await api('GET', path);
    if (current === 'basic') show('basic');
    if (detail.profiles.length > 1) quality.replaceChildren(select([['', tr('Tự động')], ...detail.profiles.map(p => [p.token, `${p.width} × ${p.height}${detail.profiles.some(x => x !== p && x.width === p.width && x.height === p.height) ? `, ${p.name}` : ''}`])], '', p => player.play(p), { 'aria-label': tr('Chất lượng hình') }));
  })().catch(error => { if (!(error instanceof Refused)) throw error; if (detail || covered(id)) return; away = state.offline; body.replaceChildren(state.offline ? empty('wifi-off', tr('Mất kết nối tới máy chủ'), tr('Hình và nút điều khiển sẽ tự trở lại khi có mạng.'))
    : empty('wifi-off', tr('Camera chưa trả lời'), tr('Kiểm tra nguồn điện, mạng và mật khẩu của camera.'), button('refresh-cw', tr('Thử lại'), () => { ask(); player.wake(); }), repair()), cam.environment === 'indoor' ? '' : (sun ??= weatherCard(cam)).el); });
  tick();
  ask();
  return { resized, tick, leave: () => { picture.stop(); player.stop(); minis.forEach(m => m.stop()); back.stop(); stopPad?.(); } };
}

/** Beside a covered camera: what that means, and when it opens by itself. */
function privacyCard(cam) {
  const c = covered(cam.id), length = select([...c.until ? [['', tr`Lúc ${clock(c.until)}`]] : [], ['0', tr('Tới khi có người mở')], ['30', tr('Sau 30 phút')], ['60', tr('Sau 1 giờ')], ['240', tr('Sau 4 giờ')], ['480', tr('Sau 8 giờ')]], c.until ? '' : '0', v => { if (v) run(length, () => setCover(cam, +v)); });
  return h('section', { className: 'card' }, h('h2', {}, icon('eye-off'), tr('Riêng tư'), helpLink('privacy')),
    h('p', {}, tr('Không ai xem được hình, không có sự kiện, và AI không nhìn camera này. Đoạn đang che cũng không xem lại được trong app.')),
    h('p', { className: 'muted' }, c.lens ? tr('Camera cũng đã tự che ống kính.') : tr('Camera hoặc đầu ghi có thể vẫn ghi hình. App chỉ chặn phần xem trong app.')),
    can('operator') && field(tr('Tự mở lại'), length));
}

/**
 * Live video that looks after itself: it reconnects when the picture stands still, and on "Tự động" it moves
 * to the camera's lighter profile when the network cannot keep up. A quality the person picked stays.
 * A small one sits over another picture: always light, without controls. replay(at, last, next) plays a recording
 * instead, and calls next(position) when the device stops at the end of a file. While camera `id` is covered it shows that.

 * `win` is the window it will stand in: its clock runs while the app's own page is out of sight.
 */
function livePlayer(path, repair, small, id, win = window) {
  const video = h('video', { muted: true, autoplay: true, playsInline: true });
  const note = h('div', { className: 'note', role: 'status' }), mark = h('span', { className: 'live' }), el = h('div', { className: small ? 'player mini' : 'player' }, video, mark, note);
  const sound = iconButton('volume-x', tr('Bật tiếng'), () => { video.muted = !video.muted; });
  video.addEventListener('volumechange', () => { sound.replaceChildren(icon(video.muted ? 'volume-x' : 'volume-2')); sound.ariaLabel = sound.title = video.muted ? tr('Bật tiếng') : tr('Tắt tiếng'); });
  if (!small) el.append(h('div', { className: 'controls' }, playButton(video), sound, iconButton('maximize', tr('Toàn màn hình'), () => { if (document.fullscreenElement) document.exitFullscreen(); else if (el.requestFullscreen) el.requestFullscreen(); else video.webkitEnterFullscreen?.(); })));
  let waits; // a picture that stops for a moment is no news
  const live = text => { win.clearTimeout(waits); mark.textContent = text; mark.classList.toggle('on', text === tr('Trực tiếp')); mark.hidden = !text || small && text === tr('Trực tiếp'); };
  live('');
  let hls, turn = 0, quick = true, silent = true, held = false, profile = '', lightest = true, saving = false, retries = 0, retry;
  let plain = false, tried = -Infinity; // the server turns the picture into H.264; when a failed picture was last opened again
  let at = 0, end = 0, paused = 0; // recordings: where this stream starts, where the last one ends, when it was paused
  let origin = 0, next = null; // where in the video the recording starts
  const position = () => (!at ? 0 : hls?.playingDate ? hls.playingDate / 1000 : video.getStartDate?.() > 0 ? video.getStartDate() / 1000 + video.currentTime : origin ? at + Math.max(0, video.currentTime - origin) : at);
  let stuck = false, shown = false, last = 0, still = 0, slow = 0; // seconds without a new frame, now and lately
  const say = (...parts) => { note.hidden = !parts.length; note.replaceChildren(...parts); };
  const broken = text => { if (turn < 0) return; stuck = true; live(''); say(h('p', {}, reason(text)), h('div', { className: 'row wrap' }, button('refresh-cw', tr('Thử lại'), () => (at ? replay(position(), end, next) : play(profile)), { className: 'primary' }), !state.offline && repair() || '', !small && helpLink('camera-lost'))); };
  const failed = text => {
    if (turn < 0) return;
    if (at && position() > end - 5) return over();
    if (retries === 5) return broken(text);
    if (at) at = position();
    hls?.destroy();
    hls = undefined;
    shown = false;
    live('');
    say(h('p', { className: 'loading' }, tr('Đang kết nối lại')));
    win.clearTimeout(retry);
    retry = win.setTimeout(open, 1000 * 2 ** retries++);
  };
  const finished = () => { const now = position(); if (now > end - 5) over(); else next(now); };
  const over = () => { hls?.destroy(); hls = undefined; win.clearTimeout(retry); shown = false; live(''); say(h('p', {}, tr('Đã hết bản ghi của ngày này.'))); };
  const lost = tr('Không mở được hình trực tiếp. Hãy kiểm tra camera rồi thử lại.'), reason = text => (state.offline ? tr('Không kết nối được tới máy chủ. Hãy kiểm tra mạng.') : text);
  video.addEventListener('playing', () => { shown = true; say(); live(at ? tr('Xem lại') : tr('Trực tiếp')); });
  video.addEventListener('ended', () => { if (at) finished(); });
  video.addEventListener('volumechange', () => { if (!video.muted && silent && hls?.now) at ? replay(position(), end, next) : open(); }); // the fast stream carries sound only for those who listen
  video.addEventListener('play', () => { if (at && paused && Date.now() - paused > 10000) replay(position(), end, next); else if (held) open(); paused = 0; }); // the server lets go of a stream nobody reads
  video.addEventListener('waiting', () => { win.clearTimeout(waits); waits = win.setTimeout(() => { if (shown && !video.paused) live(tr('Đang chờ hình')); }, 1000); });
  video.addEventListener('pause', () => { if (!shown) return; live(tr('Đã dừng')); paused = Date.now(); if (hls?.now && !at) { hls.destroy(); hls = undefined; held = true; } });
  const lighter = () => {
    if (at || profile || lightest || saving) return false;
    saving = true;
    toast(tr('Mạng đang yếu nên hình được giảm nhẹ để xem mượt hơn'));
    return true;
  };
  /** The browser cannot decode this. Once more, as decoders do fail by chance, then the light picture, then H.264 from the server. */
  const unplayable = known => {
    if (!known && performance.now() - tried > 60000) tried = performance.now();
    else if (!at && !profile && !lightest && !saving) {
      saving = true;
      toast(tr('Trình duyệt không phát được hình nét của camera này, nên app chuyển sang hình nhẹ hơn.'));
    } else if (!plain) plain = true;
    else return broken(tr('Trình duyệt này không phát được hình của camera. Hãy cập nhật trình duyệt, hoặc xem bằng trình duyệt khác hay app iPhone.'));
    if (at) at = position();
    [quick, slow] = [true, 0];
    open();
  };
  const watch = win.setInterval(() => {
    if (!shown || video.paused || win.document.hidden) { still = 0; return; }
    const moved = video.currentTime - last;
    last = video.currentTime;
    still = moved ? 0 : still + 1;
    slow = moved > 0.9 ? Math.max(0, slow - 0.1) : slow + 1 - moved;
    if (moved && !slow) retries = 0;
    if (still >= 5) { // stopped for good; a picture that keeps stopping is a weak network
      slow = 2;
      failed(lost);
    } else if (slow >= 5 && !at) {
      if (!lighter()) { if (!hls?.now) return; quick = false; }
      slow = 0;
      open();
    }
  }, 1000);
  function play(next = '') {
    [profile, saving, retries, slow, at, quick, plain] = [next, small, 0, 0, 0, true, false];
    return open();
  }
  function replay(from, last, then) {
    if (!at) plain = false; // else one place of the recordings after another, all alike
    [at, end, next, retries, slow, paused, quick] = [from, last, then, 0, 0, 0, true];
    return open();
  }
  const begin = mine => { video.play().catch(error => { if (error.name === 'NotAllowedError' && mine === turn) say(button('play', tr('Phát hình'), () => video.play(), { className: 'primary' })); }); }; // some browsers wait for a tap
  async function open() {
    const mine = ++turn;
    win.clearTimeout(retry);
    hls?.destroy();
    hls = undefined;
    [stuck, shown, still, last, held, video.onerror] = [false, false, 0, 0, false, null]; // the next stream has its own time
    if (!at && covered(id)) {
      [retries, video.poster] = [0, ''];
      video.removeAttribute('src');
      video.load();
      live('');
      return say(icon('eye-off'), h('p', {}, tr('Đang che riêng tư'), !small && h('small', {}, coverText(covered(id)))), !small && can('operator') ? button('eye', tr('Mở lại'), e => run(e.currentTarget, () => setCover(state.cameras.find(c => c.id === id), null)), { className: 'primary' }) : '');
    }
    video.poster = at ? '' : `${path}/snapshot?small`;
    if (!retries) say(h('p', { className: 'loading' }, small ? tr('Đang mở') : at ? tr('Đang mở bản ghi') : tr('Đang mở camera')));
    try {
      const [{ path: url, now: nowUrl, lightest: least, wide, at: start }, { playNow, supported }] = await Promise.all([at ? api('POST', `${path}/playback`, { at: Math.floor(at), plain }) : api('POST', `${path}/live`, { profile, light: saving, plain }), import('./live.js')]);
      if (mine !== turn) return;
      lightest = least;
      el.classList.toggle('wide', !!wide);
      if (at) [at, origin] = [start, 0];
      if (nowUrl && quick && supported) {
        silent = video.muted;
        hls = playNow(video, nowUrl + (silent ? '' : '?sound'), why => {
          if (mine !== turn) return;
          if (why === 'unknown') return unplayable(true);
          if (why === 'ended' && (at || shown || retries)) return failed(lost);
          if (why !== 'slow' || !lighter()) quick = false; // HLS copes with more browsers and weaker networks
          open();
        }, at ? seconds => { origin = seconds; } : undefined, small);
        return begin(mine);
      }
      const { default: Hls } = await import('./vendor/hls.js');
      if (mine !== turn) return;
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
        if (data.type === Hls.ErrorTypes.MEDIA_ERROR) unplayable(data.details === 'manifestIncompatibleCodecsError');
        else if (at && shown && data.response?.code === 410) finished();
        else failed(lost);
      });
      hls.loadSource(url);
      hls.attachMedia(video);
      begin(mine);
    } catch (error) { if (mine === turn) retries ? failed(error.message) : broken(error.message); }
  }
  play();
  let shut = JSON.stringify(covered(id));
  const cover = () => { // told at every tick; a recording of another time plays on
    const next = JSON.stringify(covered(id));
    if (next !== shut) { shut = next; if (!at) play(profile); }
  };
  /** What is on the screen now as a JPEG, null when there is no picture. It takes no time, unlike asking the camera. */
  const grab = async () => {
    if (!shown || video.readyState < 2 || !video.videoWidth) return null;
    const height = video.videoHeight, width = el.classList.contains('wide') ? Math.round(height * 16 / 9) : video.videoWidth; // some light pictures are squeezed
    const canvas = h('canvas', { width, height });
    canvas.getContext('2d').drawImage(video, 0, 0, width, height);
    return new Promise(done => canvas.toBlob(done, 'image/jpeg', 0.92));
  };
  /** When the picture on the screen was taken, in milliseconds. */
  const taken = () => (at ? position() * 1000 : shown && video.paused && paused ? paused : Date.now());
  return { el, video, play, replay, position, grab, taken, cover, wake: () => { if (stuck || retries) at ? replay(position(), end, next) : play(profile); }, playing: () => shown && !video.paused, stop: () => { turn = -1; win.clearInterval(watch); win.clearTimeout(retry); win.clearTimeout(waits); hls?.destroy(); video.removeAttribute('src'); video.load(); } };
}

function savePicture(file) {
  const url = URL.createObjectURL(file);
  h('a', { href: url, download: file.name }).click();
  setTimeout(() => URL.revokeObjectURL(url), 10000);
  toast(tr('Đã lưu ảnh vào thư mục tải về'));
}

/** Takes the picture on the screen, or asks the camera while nothing plays. A phone sends it on at once, a computer saves it. */
async function takePicture(cam, player) {
  const at = player.taken(), seen = await player.grab();
  if (!seen && player.position()) return toast(tr('Bản ghi chưa hiện hình. Hãy đợi một chút rồi chụp lại.'), true); // the camera only has the picture of now
  const picture = seen ?? await (await api('GET', `/api/cameras/${encodeURIComponent(cam.id)}/snapshot`)).blob();
  const file = new File([picture], `${cam.name} ${new Date(at).toLocaleString('sv')}.jpg`.replace(/[^\p{L}\p{M}\p{N} ._-]/gu, '-'), { type: 'image/jpeg' });
  if (!matchMedia('(pointer: coarse)').matches || !navigator.canShare?.({ files: [file] })) return savePicture(file);
  const send = () => navigator.share({ files: [file] });
  try { await send(); } catch (error) {
    if (error.name === 'AbortError') return; // closed without sending
    // After a wait for the camera the phone wants another tap.
    const url = URL.createObjectURL(file), el = dialog(tr('Ảnh vừa chụp'), h('div', { className: 'stack' }, h('img', { className: 'taken', src: url, alt: tr`Hình từ ${cam.name}` }), h('div', { className: 'row end' },
      button('file-down', tr('Lưu ảnh'), () => { savePicture(file); el.close(); }),
      button('share', tr('Chia sẻ'), () => send().then(() => el.close(), error => { if (error.name !== 'AbortError') toast(tr('Điện thoại không mở được bảng chia sẻ. Hãy bấm Lưu ảnh.'), true); }), { className: 'primary' }))), () => URL.revokeObjectURL(url));
  }
}

/** `first` may do something else than playing on; it returns true when it did not. */
function playButton(video, first = () => true) {
  const el = iconButton('pause', tr('Tạm dừng'), () => { if (first()) video.paused ? video.play().catch(() => {}) : video.pause(); });
  const draw = () => { el.replaceChildren(icon(video.paused ? 'play' : 'pause')); el.ariaLabel = el.title = video.paused ? tr('Phát') : tr('Tạm dừng'); };
  video.addEventListener('play', draw);
  video.addEventListener('pause', draw);
  return el;
}

/**
 * What the memory card or the recorder kept, one day at a time, on a bar to point at.
 * The live picture stays on until a moment is chosen; changed(true) says that a recording took its place.
 */
function recordings(path, player, from, changed) {
  const today = () => new Date().toLocaleDateString('sv'), clockLong = s => new Date(s * 1000).toLocaleTimeString(locale);
  let day = from ? new Date(from * 1000).toLocaleDateString('sv') : today(), list = [], shut = [], start, length, turn = 0, cursor = 0, playing = false, drag = false;
  const shift = days => { const d = new Date(`${day}T12:00`); d.setDate(d.getDate() + days); return d.toLocaleDateString('sv'); };
  const pick = h('input', { type: 'date', 'aria-label': tr('Ngày xem lại'), onchange: () => { if (pick.value) load(pick.value); else pick.value = day; } });
  const earlier = iconButton('chevron-left', tr('Ngày trước'), () => load(shift(-1))), later = iconButton('chevron-right', tr('Ngày sau'), () => { if (day < today()) load(shift(1)); });
  const out = h('output'), needle = h('i', { className: 'needle', hidden: true }), spans = h('div', { className: 'spans' }), text = h('p', { className: 'muted', role: 'status' });
  const bar = h('div', { className: 'timeline', role: 'slider', tabIndex: 0, 'aria-label': tr('Thời điểm xem lại'), 'aria-valuemin': 0, onpointerdown: e => { if (!list.length) return; e.preventDefault(); bar.focus(); bar.setPointerCapture(e.pointerId); drag = true; point(e); }, onpointermove: e => { if (drag) point(e); },
    onpointerup: () => { if (drag) { drag = false; seek(cursor); } }, onpointercancel: () => { drag = false; }, onkeydown: e => {
      const step = { ArrowLeft: -10, ArrowDown: -10, ArrowRight: 10, ArrowUp: 10, PageDown: -600, PageUp: 600 }[e.key];
      if (!list.length || !step && e.key !== 'Home' && e.key !== 'End') return;
      e.preventDefault();
      move(step ? cursor + step : e.key === 'Home' ? list[0].start : list.at(-1).end - 10);
    } }, spans, needle);
  const ticks = h('div', { className: 'ticks', 'aria-hidden': 'true' }, [0, 3, 6, 9, 12, 15, 18, 21, 24].map(n => h('span', { style: `left: ${n / 24 * 100}%` }, `${n}h`)));
  const back = button('radio', tr('Về trực tiếp'), () => { stopReplay(); player.play(); }, { className: 'primary', hidden: true });
  const jump = step => {
    const marks = list.some(r => r.event) ? list.filter(r => r.event) : list, next = step > 0 ? marks.find(r => r.start > cursor + 1) : marks.findLast(r => r.start < cursor - 5);
    if (next) seek(next.start); else toast(step > 0 ? tr('Không còn đoạn nào sau lúc này') : tr('Không còn đoạn nào trước lúc này'));
  };
  const hold = playButton(player.video, () => { if (playing) return true; seek(cursor || list[0].start); });
  const steps = h('div', { className: 'row wrap' }, iconButton('skip-back', tr('Đoạn trước'), () => jump(-1)), iconButton('rewind', tr('Lùi 10 giây'), () => move(cursor - 10)), hold, out, iconButton('fast-forward', tr('Tới 10 giây'), () => move(cursor + 10)), iconButton('skip-forward', tr('Đoạn sau'), () => jump(1)));
  const key = (name, label) => h('span', {}, h('i', { className: name }), label);
  const closed = key('private', tr('Đã che riêng tư'));
  const track = h('div', { className: 'stack' }, h('div', {}, bar, ticks), h('div', { className: 'row wrap between' }, steps, h('div', { className: 'keysof' }, key('', tr('Có bản ghi')), key('event', tr('Có sự kiện')), closed)));
  const el = h('section', { className: 'card replay', hidden: !from, 'aria-label': tr('Xem lại') }, h('div', { className: 'row wrap between' }, h('h2', {}, icon('history'), tr('Xem lại'), helpLink('replay')), h('div', { className: 'row' }, earlier, pick, later), back), track, text);

  let typed; // several quick presses are one seek
  const move = to => { cursor = Math.min(Math.max(to, start), Math.min(start + length, now())); show(); clearTimeout(typed); typed = setTimeout(() => { typed = 0; seek(cursor); }, 500); };
  function point(e) {
    const box = bar.getBoundingClientRect();
    cursor = start + Math.min(Math.max((e.clientX - box.left) / box.width, 0), 1) * length;
    show();
  }
  function show() {
    const here = list.find(r => r.start <= cursor && cursor < r.end);
    needle.hidden = !cursor;
    needle.style.left = `${(cursor - start) / length * 100}%`;
    out.textContent = cursor ? clockLong(cursor) : '--:--:--';
    bar.setAttribute('aria-valuemax', length);
    bar.setAttribute('aria-valuenow', cursor ? Math.round(cursor - start) : 0);
    bar.setAttribute('aria-valuetext', cursor ? `${clockLong(cursor)}, ${here ? here.event ? tr('có sự kiện') : tr('có bản ghi') : hides(cursor) ? tr('đã che riêng tư') : tr('không có bản ghi')}` : tr('Chưa chọn'));
  }
  const hides = at => shut.some(x => x.start <= at && at < x.end);
  /** Plays from there, or from the next recording when nothing was kept at that moment. */
  function seek(to) {
    clearTimeout(typed);
    typed = 0;
    const next = list.find(r => r.end - 1 > to);
    if (!next) { text.textContent = tr('Không có bản ghi nào sau lúc này. Hãy chọn sớm hơn.'); return; }
    cursor = Math.max(to, next.start);
    text.textContent = next.start > to ? hides(to) ? tr`Lúc đó camera đã che riêng tư. Phát từ ${clockLong(next.start)}.` : tr`Lúc đó không có bản ghi. Phát từ ${clockLong(next.start)}.` : '';
    [playing, back.hidden] = [true, false];
    changed(true);
    show();
    player.replay(cursor, list.at(-1).end, goOn);
  }
  /** The device stops at the end of each file: go on in the next, a second later so as not to get the last picture again. */
  function goOn(at) {
    const here = list.find(r => r.start <= at && at < r.end);
    seek(here && at > here.end - 5 ? here.end : at + 1);
  }
  function stopReplay() { clearTimeout(typed); typed = 0; [playing, back.hidden, cursor, text.textContent] = [false, true, 0, list.length ? hint : '']; changed(false); show(); }
  const hint = tr('Bấm hoặc kéo trên thanh để chọn lúc muốn xem. Chưa biết việc xảy ra lúc nào? Rewind tìm giúp.');
  async function load(next, then) {
    const mine = ++turn;
    if (playing) { stopReplay(); player.play(); }
    [day, list, shut, cursor] = [next, [], [], 0];
    [pick.value, pick.max] = [day, today()];
    later.setAttribute('aria-disabled', day >= today());
    start = new Date(`${day}T00:00`) / 1000;
    length = new Date(`${shift(1)}T00:00`) / 1000 - start;
    spans.replaceChildren();
    show();
    track.hidden = true;
    text.className = 'loading';
    text.textContent = tr('Đang tìm bản ghi trên thẻ nhớ hoặc đầu ghi');
    try {
      const got = await api('GET', `${path}/recordings?${new URLSearchParams({ from: start, until: Math.floor(Math.min(start + length, now())) })}`);
      if (mine !== turn) return;
      [list, shut, closed.hidden] = [got.recordings, got.private, !got.private.length];
      [track.hidden, text.className, text.textContent] = [!list.length, 'muted', list.length ? hint : shut.length ? tr('Không có bản ghi nào xem được trong ngày này, vì camera có lúc đã che riêng tư. Hãy chọn ngày khác.') : tr('Không có bản ghi nào trong ngày này. Hãy chọn ngày khác.')];
      spans.replaceChildren(...[...list, ...shut.map(x => ({ ...x, hidden: true }))].map(r => { const i = h('i', { className: r.hidden ? 'private' : r.event ? 'event' : '' }); i.style.left = `${(r.start - start) / length * 100}%`; i.style.width = `${(r.end - r.start) / length * 100}%`; return i; }));
      if (!list.length) text.append(' ', button('history', tr('Tìm ngày gần nhất có bản ghi'), e => run(e.currentTarget, nearest)));
      if (then && list.length) seek(then);
    } catch (error) {
      if (mine !== turn) return;
      text.className = '';
      if (error.code === 'imou_needed') return text.replaceChildren(error.message, ' ', can('admin') ? h('a', { className: 'button', href: '#/settings/imou' }, tr('Kết nối Imou')) : '');
      text.replaceChildren(error.message, error.code === 'no_recordings' ? '' : h('br'), error.code === 'no_recordings' ? '' : button('refresh-cw', tr('Thử lại'), () => load(day, then)));
    }
  }
  async function nearest() {
    const mine = turn;
    for (let back = 1; back <= 30; back++) {
      const date = shift(-back), from = new Date(`${date}T00:00`) / 1000, got = await api('GET', `${path}/recordings?${new URLSearchParams({ from, until: from + 86400 })}`);
      if (mine !== turn) return;
      if (got.recordings.length) return load(date);
    }
    toast(tr('Không có bản ghi nào trong 30 ngày trước đó.'));
  }
  const timer = setInterval(() => { if (playing && !drag && !typed && player.playing()) { cursor = player.position(); show(); } }, 500);
  if (from) load(day, from);
  return { el, stop: () => { turn = -1; clearInterval(timer); clearTimeout(typed); }, toggle: () => {
    el.hidden = !el.hidden;
    if (!el.hidden) load(day); else { turn++; if (playing) { stopReplay(); player.play(); } }
    return String(!el.hidden);
  } };
}

/**
 * Rewind: the person frames a spot, and the server walks back through the recordings to when it last changed.
 * The frame moves by hand or with the arrow keys; closing the window stops the search.
 */
let rewound; // the last result, to come back to from its recording
function rewind(cam, found) {
  const path = `/api/cameras/${encodeURIComponent(cam.id)}`, box = found?.box ?? { x: .4, y: .38, w: .2, h: .24 }, body = h('div', { className: 'stack rewind' });
  let search = found?.search, closed = false, timer;
  const picture = (name, version) => `/api/lookbacks/${search.id}/pictures/${name}?${version}`;
  const note = h('small', {}, tr('Hình đã ghi quanh chỗ này được gửi tới dịch vụ AI để so sánh, nhiều nhất 60 lần. Rewind không nhận diện người, và có thể nhầm.'));

  function choose() {
    const frame = h('div', { className: 'spot', tabIndex: 0, role: 'group', 'aria-label': tr('Khung cần tìm. Phím mũi tên để dời, giữ Shift để đổi cỡ.') }, h('i'));
    const draw = () => { for (const [k, v] of Object.entries({ left: box.x, top: box.y, width: box.w, height: box.h })) frame.style[k] = `${v * 100}%`; };
    const fit = (x, y, w, hh) => { box.w = Math.min(1, Math.max(.04, w)); box.h = Math.min(1, Math.max(.05, hh)); box.x = Math.min(1 - box.w, Math.max(0, x)); box.y = Math.min(1 - box.h, Math.max(0, y)); draw(); };
    const size = by => fit(box.x + box.w * (1 - by) / 2, box.y + box.h * (1 - by) / 2, box.w * by, box.h * by);
    const go = button('scan-search', tr('Chỗ này đổi từ lúc nào?'), () => find(0, go), { className: 'primary', disabled: true });
    const area = h('div', { className: 'area' }, h('img', { src: `${path}/snapshot?${Date.now()}`, alt: tr`Hình hiện tại từ ${cam.name}`, draggable: false, onload: () => { frame.hidden = go.disabled = false; }, onerror: () => area.replaceChildren(h('p', {}, tr('Chưa lấy được hình từ camera. Hãy đóng rồi thử lại.'))) }), frame);
    frame.hidden = true;
    let grip;
    area.onpointerdown = e => {
      if (frame.hidden) return;
      e.preventDefault();
      frame.focus();
      area.setPointerCapture(e.pointerId);
      const r = area.getBoundingClientRect(), x = (e.clientX - r.left) / r.width, y = (e.clientY - r.top) / r.height;
      const corner = e.target.tagName === 'I';
      if (!corner && !frame.contains(e.target)) fit(x - box.w / 2, y - box.h / 2, box.w, box.h); // a tap brings the frame there
      grip = { x, y, corner, box: { ...box }, r };
    };
    area.onpointermove = e => {
      if (!grip) return;
      const dx = (e.clientX - grip.r.left) / grip.r.width - grip.x, dy = (e.clientY - grip.r.top) / grip.r.height - grip.y, b = grip.box;
      if (grip.corner) fit(b.x, b.y, Math.min(b.w + dx, 1 - b.x), Math.min(b.h + dy, 1 - b.y)); else fit(b.x + dx, b.y + dy, b.w, b.h);
    };
    area.onpointerup = area.onpointercancel = () => { grip = undefined; };
    frame.onkeydown = e => {
      const [dx, dy] = { ArrowLeft: [-.02, 0], ArrowRight: [.02, 0], ArrowUp: [0, -.02], ArrowDown: [0, .02] }[e.key] ?? [];
      if (dx === undefined) return;
      e.preventDefault();
      if (e.shiftKey) fit(box.x, box.y, box.w + dx, box.h + dy); else fit(box.x + dx, box.y + dy, box.w, box.h);
    };
    draw();
    body.replaceChildren(h('p', { className: 'muted' }, tr('Kéo khung vào chỗ vừa mất, vỡ hoặc bị dời. App tìm ngược trong 24 giờ qua.')), area,
      h('div', { className: 'row wrap between' }, h('div', { className: 'row' }, h('span', { 'aria-hidden': 'true' }, tr('Cỡ khung')), iconButton('minus', tr('Khung nhỏ hơn'), () => size(1 / 1.25)), iconButton('plus', tr('Khung lớn hơn'), () => size(1.25))), go), note);
  }

  const find = (until, control) => run(control, async () => {
    search = await api('POST', `${path}/lookback`, { ...box, until });
    if (closed) return void stop();
    look();
  });
  const stop = () => api('DELETE', `/api/lookbacks/${search.id}`).catch(() => {});

  function look() {
    const shown = h('img', { alt: tr('Hình đang xem'), hidden: true }), title = h('p', { role: 'status', className: 'loading' }, tr('Đang tua ngược')), range = h('i'), needle = h('b');
    const span = h('div', { className: 'narrowing', 'aria-hidden': 'true' }, range, needle), left = h('p'), small = h('small', { className: 'ends', 'aria-hidden': 'true' }, h('span', {}, tr('24 giờ trước')), h('span', {}, tr('Bây giờ')));
    body.replaceChildren(title, h('div', { className: 'area wait' }, shown), h('div', {}, span, small), left, h('div', { className: 'row end' }, button('square', tr('Dừng'), async e => { e.currentTarget.disabled = true; clearTimeout(timer); await stop(); choose(); })), note);
    let failures = 0;
    const tick = async () => {
      try { search = await api('GET', `/api/lookbacks/${search.id}`); failures = 0; } catch (error) {
        if (++failures === 5) return void body.replaceChildren(h('p', { role: 'alert' }, error.message), h('div', { className: 'row end' }, button('refresh-cw', tr('Thử lại'), choose)));
      }
      if (closed) return;
      if (search.state !== 'running') return result();
      const share = t => (t - search.start) / 864;
      range.style.left = `${share(search.from)}%`;
      range.style.width = `${share(search.until) - share(search.from)}%`;
      left.textContent = search.from > search.start ? tr`Đổi trong khoảng ${when(search.from)} đến ${when(search.until)}, đang thu hẹp.` : search.looked ? tr`Từ ${clock(search.until)} đến giờ vẫn như hiện tại.` : tr('Đang mở bản ghi.');
      needle.hidden = !search.at;
      needle.style.left = `${share(search.at)}%`;
      if (search.at) title.textContent = tr`Đang xem hình ${when(search.at)}`;
      if (search.looked) { shown.hidden = false; if (shown.dataset.n !== String(search.looked)) { shown.dataset.n = search.looked; shown.src = picture('current', search.looked); } }
      timer = setTimeout(tick, 1000);
    };
    tick();
  }

  function result() {
    const { state, from, until, sure, message } = search, between = tr`Đổi trong khoảng ${when(from)} đến ${when(until)}`;
    const [title, text] = {
      found: [`${sure ? tr('Đổi') : tr('Có thể đổi')} ${when(until).replace(tr('lúc '), tr('lúc khoảng '))}`, sure ? '' : tr('App không chắc. Hãy xem đoạn này để kiểm tra.')],
      gap: [between, tr('Lúc đó camera không ghi hình.')], blocked: [between, tr('Lúc đó chỗ này bị che nên không thấy rõ.')],
      unfinished: [from > search.start ? between : tr('Chưa tìm ra'), tr('App đã hết lượt tìm. Bạn có thể tìm lại với khung sát hơn.')],
      none: [tr('Không thấy khác ở các mốc đã xem'), tr('Có thể món đồ bị lấy rồi trả lại trong thời gian ngắn, hoặc đã đổi từ hơn 24 giờ trước.')],
      moved: [tr('Camera đã xoay, không so được'), tr('Hãy đưa camera về hướng cũ rồi thử lại.')], unclear: [tr('Không thấy rõ chỗ này'), tr('Khung nhỏ quá, tối hoặc bị che. Hãy khoanh rộng hơn.')],
    }[state] ?? [tr('Chưa tìm được'), message];
    const some = ['found', 'gap', 'blocked'].includes(state) || state === 'unfinished' && from > search.start;
    const shot = (name, label) => h('figure', {}, h('img', { src: picture(name, search.looked), alt: label, onerror: e => e.target.closest('figure').remove() }), h('figcaption', {}, label));
    const heading = h('h3', { tabIndex: -1 }, title);
    body.replaceChildren(heading, text ? h('p', {}, text) : '', some ? h('div', { className: 'pair' }, shot('before', tr`Trước, ${when(from)}`), shot('after', tr`Sau, ${when(until)}`)) : '',
      h('div', { className: 'row wrap end' }, some ? button('search', tr('Chưa đúng, tìm sớm hơn'), e => find(from, e.currentTarget)) : '', button('scan-search', tr('Chọn chỗ khác'), choose),
        some ? button('play', tr('Xem đoạn này'), () => { rewound = { camera: cam.id, search, box }; el.close(); location.replace(cameraHref(cam.id, { at: from - 10 })); }, { className: 'primary' }) : ''));
    heading.focus();
  }
  if (search) result(); else choose();
  const el = dialog(tr('Rewind: Tìm checkpoint'), body, () => { closed = true; clearTimeout(timer); if (search?.state === 'running') stop(); });
  el.classList.add('roomy');
}

/**
 * Enlarges the picture itself, so it works on every camera: pinch, or the button. Enlarged, a drag looks around;
 * otherwise a drag turns the camera, when `turn` is set.
 */
function lens(el) {
  const video = el.querySelector('video'), arrow = h('div', { className: 'turning', hidden: true });
  const fingers = new Map(), self = { set turn(f) { turn = f; touch(); } };
  let scale = 1, x = 0, y = 0, begin, heading, dragged = false, turn;
  const touch = () => { video.style.touchAction = turn || scale > 1 ? 'none' : 'pan-y'; }; // otherwise a finger scrolls the page
  const chip = button('zoom-in', '1×', () => set(scale >= 4 ? 1 : scale >= 2 ? 4 : 2), { className: 'magnify' });
  const set = (next, cx = 0.5, cy = 0.5) => { // cx, cy: the point that stays put, as a share of the picture
    next = Math.min(5, Math.max(1, next));
    const edge = v => Math.min(0, Math.max(1 - next, v));
    x = edge(cx - (cx - x) * next / scale);
    y = edge(cy - (cy - y) * next / scale);
    scale = next < 1.05 ? 1 : next;
    if (scale === 1) x = y = 0;
    video.style.transform = scale === 1 ? '' : `translate(${x * 100}%, ${y * 100}%) scale(${scale})`;
    touch();
    const text = `${scale.toLocaleString(locale, { maximumFractionDigits: 1 })}×`;
    chip.lastChild.textContent = text;
    chip.setAttribute('aria-label', tr`Phóng hình, đang ${text}`);
  };
  const at = e => { const r = el.getBoundingClientRect(); return [(e.clientX - r.left) / video.offsetWidth, (e.clientY - r.top) / video.offsetHeight]; }; // on a phone a bar follows the picture
  const gap = () => { const [a, b] = [...fingers.values()]; return Math.hypot(a[0] - b[0], a[1] - b[1]); };
  const head = to => {
    if (to === heading) return;
    heading = to;
    arrow.hidden = !to;
    if (to) arrow.replaceChildren(icon({ up: 'chevron-up', down: 'chevron-down', left: 'chevron-left', right: 'chevron-right' }[to]));
    arrow.dataset.to = to ?? '';
    turn?.({ up: { tilt: 0.5 }, down: { tilt: -0.5 }, left: { pan: -0.5 }, right: { pan: 0.5 } }[to]);
  };
  video.addEventListener('pointerdown', e => {
    if (e.button) return;
    const p = at(e);
    fingers.set(e.pointerId, p);
    begin = { p, x, y, scale, gap: fingers.size === 2 ? gap() : 0 };
    dragged = false;
    head();
  });
  const move = e => {
    if (!fingers.has(e.pointerId)) return;
    const p = at(e);
    fingers.set(e.pointerId, p);
    if (fingers.size === 2) { dragged = true; const [a, b] = [...fingers.values()]; return set(begin.scale * gap() / begin.gap, (a[0] + b[0]) / 2, (a[1] + b[1]) / 2); }
    const dx = p[0] - begin.p[0], dy = p[1] - begin.p[1];
    if (Math.hypot(dx, dy) < 0.03 && !dragged) return;
    dragged = true;
    if (scale > 1) { [x, y] = [begin.x + dx, begin.y + dy]; set(scale); } else if (turn) head(Math.abs(dx) > Math.abs(dy) ? dx > 0 ? 'right' : 'left' : dy > 0 ? 'down' : 'up');
  };
  addEventListener('pointermove', move);
  const up = e => { if (fingers.delete(e.pointerId)) { head(); fingers.clear(); } };
  addEventListener('pointerup', up);
  addEventListener('pointercancel', up);
  video.addEventListener('dblclick', e => { e.preventDefault(); set(scale > 1 ? 1 : 2, ...at(e)); });
  let told; // once: how a mouse zooms, for those who just try the wheel
  el.addEventListener('wheel', e => { if (e.ctrlKey) { e.preventDefault(); set(scale * Math.exp(-e.deltaY / 100), ...at(e)); } else if (!told) { told = true; toast(tr('Giữ Ctrl và cuộn để phóng hình')); } }, { passive: false }); // a pinch on a trackpad
  set(1);
  el.append(arrow);
  el.querySelector('.controls').append(chip);
  self.stop = () => { head(); removeEventListener('pointermove', move); removeEventListener('pointerup', up); removeEventListener('pointercancel', up); };
  return self;
}

/** Moves while a button or arrow key is held. The server also stops the camera if this page goes silent. */
function movePad(path, { panTilt, zoom }) {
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
  const keys = { ...panTilt && { ArrowUp: { tilt: 0.5 }, ArrowDown: { tilt: -0.5 }, ArrowLeft: { pan: -0.5 }, ArrowRight: { pan: 0.5 } }, ...zoom && { '+': { zoom: 0.5 }, '=': { zoom: 0.5 }, '-': { zoom: -0.5 } } };
  const typing = e => e.target.closest?.('input, select, textarea, video, [role=tab], [role=slider], dialog');
  const down = e => { if (keys[e.key] && !e.repeat && !typing(e) && !e.ctrlKey && !e.metaKey) { e.preventDefault(); start(keys[e.key]); } };
  const up = e => { if (keys[e.key]) stop(); };
  addEventListener('keydown', down);
  addEventListener('keyup', up);
  addEventListener('blur', stop);
  const presets = h('div', { className: 'even' });
  api('GET', `${path}/presets`).then(list => presets.replaceChildren(...list.map(p => button('', p.label, e => run(e.currentTarget, () => api('POST', `${path}/presets/goto`, { token: p.value }), tr`Đang quay tới ${p.label}`)))), () => {});
  return { turn: move => { stop(); if (move) start(move); }, el: h('section', { className: 'card' }, h('h2', {}, panTilt ? tr('Quay quét') : tr('Phóng to, thu nhỏ'), helpLink('pad')),
    h('div', { className: panTilt ? 'pad' : 'row' }, panTilt && [hold('chevron-up', tr('Lên'), { tilt: 0.5 }, 'up'), hold('chevron-left', tr('Trái'), { pan: -0.5 }, 'left'), hold('chevron-right', tr('Phải'), { pan: 0.5 }, 'right'), hold('chevron-down', tr('Xuống'), { tilt: -0.5 }, 'down')],
      zoom && [hold('zoom-in', tr('Phóng to'), { zoom: 0.5 }, 'in'), hold('zoom-out', tr('Thu nhỏ'), { zoom: -0.5 }, 'out')]),
    h('p', { className: 'muted' }, panTilt ? tr('Giữ nút, hoặc giữ và kéo trên hình về phía muốn xem. ') : tr('Giữ nút để phóng bằng ống kính. '), h('span', { className: 'keys' }, tr`Trên bàn phím, giữ ${[panTilt && tr('phím mũi tên'), zoom && tr('phím + và -')].filter(Boolean).join(tr(' hoặc '))}.`)), presets),
  stop: () => { stop(); removeEventListener('keydown', down); removeEventListener('keyup', up); removeEventListener('blur', stop); } };
}

/** Draws whatever this camera says it can do. Nothing here knows about makers. */
function advanced(path) {
  const el = h('div', { className: 'stack' }, h('p', { className: 'loading' }, tr('Đang hỏi camera có những gì'))), opened = new Set();
  let options, asked;
  // The server keeps what the camera said, so only the first visit and a change wait for it.
  const load = async scan => {
    const got = await run(scan, () => api('GET', `${path}/options${scan ? '?scan' : ''}`, undefined, x => { asked = Date.parse(x.get('Last-Modified')) / 1000; }), scan && tr('Đã quét lại camera'));
    if (scan && !got) return; // what was there stays
    options = got || undefined;
    if (!options) return el.replaceChildren(empty('wifi-off', tr('Chưa đọc được tuỳ chọn'), '', again(load)));
    if (!options.length) return el.replaceChildren(empty('settings', tr('Camera không có tuỳ chọn riêng'), '', rescan()));
    draw();
  };
  const rescan = () => button('refresh-cw', tr('Quét lại'), e => load(e.currentTarget));
  const draw = () => {
    const main = options.find(o => o.id.startsWith('encoder/'));
    // The second stream and what concerns the device itself are rarely wanted: they open on demand and stay open after a change.
    const seldom = o => /^(relay|device|system)\//.test(o.id) || o.id.startsWith('encoder/') && o.group !== main.group;
    const part = ([group, list]) => list.every(seldom) ? h('details', { className: 'card past', open: opened.has(group), ontoggle: e => opened[e.currentTarget.open ? 'add' : 'delete'](group) }, h('summary', {}, group), h('div', {}, list.map(row)))
      : h('section', { className: 'card' }, h('h2', {}, group, helpLink(main === list[0] ? 'stream' : /Detect|VideoAnalyse/.test(list[0].id) ? 'chip' : 'advanced')), list.map(row));
    el.replaceChildren(h('div', { className: 'row wrap between' }, h('p', { className: 'muted' }, tr`Đọc từ camera ${when(asked)}. Quét lại khi thay camera khác hoặc vừa đổi cài đặt trong app của hãng.`), rescan()), ...Object.entries(Object.groupBy(options, o => o.group)).sort((x, y) => x[1].every(seldom) - y[1].every(seldom)).map(part),
      ...(can('admin') ? [h('section', { className: 'card' }, h('h2', {}, 'Firmware'), h('div', { className: 'line' }, h('span', {}, tr('Xem phiên bản và nâng cấp')), h('a', { className: 'button', href: '#/settings/firmware' }, tr('Mở Firmware'))))] : []));
  };
  const set = async (control, o, value) => {
    const sent = await run(control, () => api('PUT', `${path}/options`, { id: o.id, value, was: o.value }).catch(async e => { if (e.code === 'changed') await load(); throw e; }));
    if (sent) toast(tr`Đã gửi tới camera: ${o.label}`, false, o.kind !== 'action' && o.value !== value && [tr('Hoàn tác'), () => { const now = options?.find(x => x.id === o.id); if (now) set(null, now, o.value); }]);
    if (!sent) return keepFocus(el, draw); // nothing changed: back to what the camera last said
    if (o.id !== 'system/reboot') await load(); // the camera has the last word on its value
  };
  const row = o => {
    const about = optionTip(o.id), said = h('span', {}, o.label, about && tip(o.label, about, 'advanced'));
    if (o.kind === 'range') {
      const digits = o.step < 1 ? 2 : 0, out = h('output', {}, (+o.value).toFixed(digits));
      const input = h('input', { type: 'range', 'aria-label': o.label, min: o.min, max: o.max, step: o.step || 1, oninput: () => { out.textContent = (+input.value).toFixed(digits); }, onchange: () => set(input, o, digits ? (+input.value).toFixed(4) : String(Math.round(input.value))) });
      input.value = o.value;
      return h('label', { className: 'range' }, said, out, input);
    }
    if (o.kind === 'choice') { const s = select((o.choices ?? []).map(c => [c.value, c.label]), o.value, v => set(s, o, v), { 'aria-label': o.label }); return h('label', { className: 'line' }, said, s); }
    if (o.kind === 'toggle') { const t = h('input', { type: 'checkbox', className: 'switch', 'aria-label': o.label, checked: o.value === 'true', onchange: () => set(t, o, String(t.checked)) }); return h('label', { className: 'line' }, said, t); }
    if (o.kind === 'action') return h('div', { className: 'line' }, said, h('div', { className: 'row wrap' }, (o.choices ?? []).map(c => button('', c.label, async e => {
      const control = e.currentTarget;
      if (!o.confirm || await confirm({ 'system/reboot': tr('Khởi động lại camera?'), 'ptz/set-home': tr('Đặt hướng đang nhìn làm vị trí gốc?') }[o.id] ?? `${c.label}?`, c.label, { 'system/reboot': tr('Hình sẽ mất khoảng 1 đến 2 phút.'), 'ptz/set-home': tr('Vị trí gốc cũ bị thay.') }[o.id] ?? (o.id.startsWith('relay/') && tr`${o.label}. Nếu ngõ ra này nối với khoá cửa hoặc còi, nó có tác dụng ngay.`))) set(control, o, c.value);
    }))));
    if (o.kind === 'note') return h('div', { className: 'info' }, h('strong', {}, o.label), h('p', {}, o.value), o.id === 'vendor/imou' && can('admin') && h('a', { className: 'button', href: '#/settings/imou' }, tr('Kết nối Imou')),
      o.id === 'vendor/tapo' && can('admin') && h('div', { className: 'row' }, button('key-round', tr('Nhập mật khẩu TP-Link'), () => tapo(path, load)), helpLink('tapo')));
  };
  load();
  return el;
}

function tapo(path, done) {
  const password = h('input', { type: 'password', required: true, autocomplete: 'off' }), save = h('button', { className: 'primary' }, tr('Thử và lưu'));
  const el = dialog(tr('Mật khẩu TP-Link'), h('form', { className: 'stack', onsubmit: e => {
    e.preventDefault();
    run(save, async () => { await api('PUT', `${path}/tapo`, { password: password.value }); el.close(); done(); }, tr('Camera đã nhận mật khẩu'));
  } }, field(tr('Mật khẩu'), password, tr('Là mật khẩu bạn đăng nhập app Tapo. Nhập một lần, các camera Tapo khác tự dùng chung.')), h('div', { className: 'row end' }, save)), undefined, { guarded: true });
}

function editCamera(cam) {
  const host = u => { try { return new URL(u.includes('://') ? u : `http://${u}`).hostname; } catch { return u; } }, away = /\.s(\d+)\.spoke$/.exec(host(cam.url))?.[1];
  const name = h('input', { type: 'text', value: cam.name, required: true }), url = h('input', { type: 'text', value: localHost(host(cam.url)) === host(cam.url) ? cam.url : cam.url.replace(host(cam.url), localHost(host(cam.url))), required: true, spellcheck: false, 'data-asked': '' });
  const user = h('input', { type: 'text', value: cam.username, autocomplete: 'off', spellcheck: false }), password = h('input', { type: 'password', autocomplete: 'new-password' });
  const save = h('button', { className: 'primary' }, tr('Lưu'));
  const el = dialog(tr('Sửa kết nối'), h('form', { className: 'stack', onsubmit: e => {
    e.preventDefault();
    run(save, async () => { await api('PUT', `/api/cameras/${encodeURIComponent(cam.id)}`, { name: name.value, url: inHome(url.value.trim(), away), username: user.value, password: password.value }); await reloadCameras(); el.close(); route(); }, tr('Đã lưu kết nối'));
  } }, field(tr('Tên'), name), field(tr('Địa chỉ'), url), h('div', { className: 'pair' }, field(tr('Tên đăng nhập'), user), field(tr('Mật khẩu'), password, tr('Để trống nếu không đổi.'))), h('div', { className: 'row end' }, save)), undefined, { guarded: true });
}

/* ---------- events ---------- */

function events(id, params) {
  const past = state.alerts.filter(a => a.endedAt).slice(0, 5), known = (list, v) => (list.some(([x]) => x === v) ? v : '');
  const cams = [['', tr('Mọi camera')], ...sortedCameras().map(c => [c.id, c.name])], types = [['', tr('Mọi loại')], ...Object.entries(KINDS).map(([k, [text]]) => [k, text])], names = [['', tr('Mọi người và vật')], ...state.subjects.map(s => [String(s.id), s.name])];
  let list = [], cam = known(cams, params.get('camera')), type = known(types, params.get('kind')), date = /^\d{4}-\d\d-\d\d$/.test(params.get('date')) ? params.get('date') : '', subject = known(names, id ?? params.get('subject')), end = false, turn = 0;
  const out = h('div', { className: 'days' }), count = h('p', { className: 'muted', role: 'status' }), clear = button('x', tr('Bỏ lọc'), () => { cam = type = date = subject = camPick.value = typePick.value = datePick.value = subjectPick.value = ''; load(); (camPick.checkVisibility() ? camPick : open).focus(); }, { hidden: true });
  const query = before => new URLSearchParams({ ...cam && { camera: cam }, ...type && { kind: type }, ...subject && { subject }, ...date && { until: Math.floor(new Date(`${date}T23:59:59`) / 1000) + 1 }, ...before && { before } });
  const camPick = select(cams, cam, v => { cam = v; load(); }, { 'aria-label': tr('Lọc theo camera') });
  const typePick = select(types, type, v => { type = v; load(); }, { 'aria-label': tr('Lọc theo loại') });
  const subjectPick = select(names, subject, v => { subject = v; load(); }, { 'aria-label': tr('Lọc theo tên') });
  const datePick = h('input', { type: 'date', value: date, max: new Date().toLocaleDateString('sv'), onchange: () => { date = datePick.value; load(); } });
  const filters = h('div', { className: 'row filters' }, camPick, typePick, state.subjects.length > 0 && subjectPick, h('label', { className: 'until' }, tr('Đến ngày'), datePick)), said = () => [[camPick, cam], [typePick, type], [subjectPick, subject]].filter(x => x[1]).map(([p]) => p.selectedOptions[0].textContent).concat(date ? tr`đến ${new Date(`${date}T12:00`).toLocaleDateString(locale)}` : []).join(', ');
  const open = button('list-filter', tr('Lọc'), () => { filters.classList.toggle('open'); open.setAttribute('aria-expanded', filters.classList.contains('open')); }, { className: 'filter', 'aria-expanded': 'false' });
  const more = button('', tr('Xem sự kiện cũ hơn'), e => run(e.currentTarget, async () => {
    const older = await api('GET', `/api/events?${query(list.at(-1).id)}`);
    end = older.length < 50;
    const next = older[0]?.id;
    list = [...list, ...older];
    draw();
    (out.querySelector(`[data-id='${next}']`) ?? [...out.querySelectorAll('[data-id]')].at(-1))?.focus(); // on from where the reading stopped
  }), { hidden: true });
  async function load() {
    const mine = ++turn, on = [cam, type, date, subject].filter(Boolean).length;
    clear.hidden = !on;
    open.lastChild.textContent = on ? tr`Lọc (${on})` : tr('Lọc');
    const kept = new URLSearchParams({ ...cam && { camera: cam }, ...type && { kind: type }, ...subject && { subject }, ...date && { date } }).toString();
    history.replaceState(null, '', `#/events${kept && `?${kept}`}`); // coming back from a camera finds the same list
    try {
      const fresh = await api('GET', `/api/events?${query()}`);
      if (mine !== turn) return;
      [list, end] = [fresh, fresh.length < 50];
      draw();
    } catch (error) { if (mine === turn) [count.textContent, more.hidden, clear.hidden] = ['', true, true], out.replaceChildren(empty('wifi-off', tr('Chưa tải được sự kiện'), error.message, again(load, { className: 'primary' }))); }
  }
  function draw() {
    const focused = out.contains(document.activeElement) && document.activeElement.dataset.id, visits = grouped(list), at = f => g => f(new Date(g[0].at * 1000));
    // By hour, so that several columns still read in order.
    out.replaceChildren(...(list.length ? Object.values(Object.groupBy(visits, at(d => d.toDateString()))).map(groups => h('section', { className: 'card' }, h('h2', {}, dayName(groups[0][0].at)),
      [...Map.groupBy(groups, at(d => d.getHours()))].map(([hour, some]) => h('div', { className: 'hour' }, h('h3', {}, `${String(hour).padStart(2, '0')}:00`), h('ul', { className: 'events' }, eventRows(list, Infinity, false, some))))))
      : [cam || type || date || subject ? empty('bell', tr('Không có sự kiện khớp bộ lọc'), tr`Đang lọc: ${said()}`, button('x', tr('Bỏ lọc'), () => clear.click(), { className: 'primary' })) : empty('bell', tr('Chưa có sự kiện'), tr('Khi camera phát hiện người, xe hay chuyển động, bạn sẽ thấy ở đây.'))]));
    count.textContent = !list.length ? '' : (end ? tr`${list.length} sự kiện` : tr`${list.length} sự kiện mới nhất`) + (visits.length < list.length ? tr`, gộp thành ${visits.length} dòng` : '') + (said() && `: ${said()}`);
    clear.hidden = !said() || !list.length;
    more.hidden = end || !list.length;
    if (focused) out.querySelector(`[data-id='${focused}']`)?.focus({ preventScroll: true });
  }
  main.replaceChildren(...[heading([tr('Sự kiện'), helpLink('seen')], open, h('a', { className: 'button', href: '#/known' }, icon('tags'), tr('Nhận diện'))), filters, past.length > 0 && h('details', { className: 'card past' }, h('summary', {}, tr('Cảnh báo gần đây')), h('ul', {}, past.map(a => h('li', { className: 'line' }, a.text, h('small', {}, `${when(a.at)}${a.takenBy ? tr`, ${a.takenBy} đã lo` : ''}`))))), h('div', { className: 'row wrap counted' }, count, clear), out, more].filter(Boolean));
  out.replaceChildren(h('p', { className: 'loading' }, tr('Đang tải sự kiện')));
  load();
  return { redraw: draw, tick: () => {
    const latest = new Map(state.events.map(e => [e.id, e])), newest = list[0]?.id ?? 0;
    const fresh = date && date !== datePick.max ? [] : state.events.filter(e => e.id > newest && (!cam || e.cameraId === cam) && (!type || e.kind === type) && (!subject || e.labels.some(l => String(l.subjectId) === subject)));
    const changed = e => { const x = latest.get(e.id); return x && (x.picture !== e.picture || JSON.stringify(x.labels) !== JSON.stringify(e.labels)); };
    if (!fresh.length && !list.some(changed)) return;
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
  const looks = h('div', { className: 'stack' }), order = h('div', { className: 'stack' }), parts = () => [...looks.children, ...order.children];
  const change = async (work, done) => {
    const controls = box => [...box?.querySelectorAll('button, select') ?? []], had = document.activeElement;
    const part = parts().findIndex(x => x.contains(had)), label = had?.getAttribute('aria-label'), at = controls(parts()[part]).indexOf(had);
    const saved = await arrange(work);
    draw();
    if (saved && done) toast(done);
    if (part < 0) return;
    // The controls are new: the keyboard stays on the same one, or on its row when that one is now off.
    const list = controls(parts()[part]), other = label?.replace(new RegExp(`^(${tr('Ẩn')}|${tr('Hiện')})`), w => (w === tr('Ẩn') ? tr('Hiện') : tr('Ẩn')));
    const again = label ? list.find(b => [label, other].includes(b.getAttribute('aria-label'))) : list[Math.min(at, list.length - 1)];
    (again?.disabled ? again.closest('li').querySelector('button:enabled') : again)?.focus();
  };
  const list = (key, items, info, toggle) => h('ul', { className: 'sort' }, items.map((id, i) => {
    const move = to => change(l => { const next = [...items]; next.splice(to, 0, next.splice(i, 1)[0]); l[key] = next; }, tr`${text}: vị trí ${to + 1} trên ${items.length}`);
    const [text, name] = info(id), visible = !toggle || shown(toggle, id), last = toggle === 'tab' && visible && tabs().length === 1;
    return h('li', { draggable: true, className: visible ? '' : 'off', ondragstart: e => { e.dataTransfer.setData('text/plain', `${key}:${i}`); e.dataTransfer.effectAllowed = 'move'; }, ondragover: e => { e.preventDefault(); e.currentTarget.classList.add('over'); }, ondragleave: e => e.currentTarget.classList.remove('over'), ondrop: e => {
      e.preventDefault();
      const [from, n] = e.dataTransfer.getData('text/plain').split(':');
      if (from === key && +n !== i) change(l => { const next = [...items]; next.splice(i, 0, next.splice(+n, 1)[0]); l[key] = next; });
    } }, icon('grip-vertical'), icon(name), h('span', {}, text), iconButton('chevron-up', tr`Đưa ${text} lên`, () => move(i - 1), { disabled: i === 0 }), iconButton('chevron-down', tr`Đưa ${text} xuống`, () => move(i + 1), { disabled: i === items.length - 1 }),
    toggle && iconButton(visible ? 'eye' : 'eye-off', `${visible ? tr('Ẩn') : tr('Hiện')} ${text}`, () => change(l => { const k = `${toggle}:${id}`; l.hidden = visible ? [...l.hidden, k] : l.hidden.filter(x => x !== k); }, visible ? tr`Đã ẩn ${text}` : tr`Đã hiện ${text}`), { disabled: last, ...last && { title: tr('Cần ít nhất một mục') } }));
  }));
  const pick = h('input', { type: 'file', accept: 'image/*', hidden: true, onchange: async () => {
    const file = pick.files[0];
    pick.value = '';
    if (!file) return;
    try { const own = await smallLogo(file); await change(l => { l.logo = own; }); } catch { toast(tr('Không đọc được ảnh này. Hãy thử ảnh PNG hoặc JPEG.'), true); }
  } });
  /** Puts only these parts of the layout back as they were at first, at once: one press brings one's own back. */
  const reset = (text, keys) => h('div', { className: 'whole' }, button('rotate-ccw', text, async () => {
    const own = structuredClone(state.layout), put = from => change(x => { for (const k of keys) x[k] = structuredClone(from[k]); });
    await put(INITIAL);
    toast(tr('Đã đặt lại'), false, [tr('Hoàn tác'), () => put(own)]);
  }));
  function draw() {
    const l = state.layout;
    looks.replaceChildren(
      h('section', {}, h('label', { className: 'line' }, h('span', {}, tr('Ngôn ngữ, Language')), languagePick()), h('label', { className: 'line' }, h('span', {}, tr('Chế độ sáng tối')), select([['system', tr('Theo máy')], ['light', tr('Sáng (Light)')], ['dark', tr('Tối (Dark)')]], l.theme, v => change(x => { x.theme = v; }))), h('div', { className: 'line' }, h('span', {}, tr('Logo')), h('div', { className: 'row' }, logo(44), pick, button('', tr('Chọn ảnh'), () => pick.click()), l.logo && button('', tr('Dùng logo gốc'), () => change(x => { delete x.logo; }), { className: 'plain' }))),
        h('label', { className: 'line' }, h('span', {}, tr('Cỡ ô camera')), select([['large', tr('Ô lớn')], ['compact', tr('Ô nhỏ')]], l.tile, v => change(x => { x.tile = v; }))),
        h('div', { className: 'line' }, h('span', {}, tr('Màu nhấn')), h('div', { className: 'row' }, Object.entries(ACCENTS).map(([id, label]) => h('button', { type: 'button', className: 'swatch', 'data-accent': id, 'aria-label': label, title: label, 'aria-pressed': String(l.accent === id), onclick: () => change(x => { x.accent = id; }) }, l.accent === id && icon('check')))))));
    order.replaceChildren(...[
      h('section', {}, h('h2', {}, tr('Màn hình nhà'), helpLink('personal')), h('p', { className: 'muted' }, tr('Kéo để đổi thứ tự, bấm con mắt để ẩn. Trên màn hình rộng, bản đồ và camera trải hết chiều ngang, Trợ lý nhà và Vừa xảy ra nằm cạnh nhau.')), list('home', l.home, id => SECTIONS[id], 'home')),
      h('section', {}, h('h2', {}, tr('Thanh điều hướng'), helpLink('tabs')), list('tabs', l.tabs, id => SCREENS[id], 'tab')),
      state.cameras.length > 1 && h('section', {}, h('h2', {}, tr('Thứ tự camera'), helpLink('sort')), list('cameras', sortedCameras().map(c => c.id), id => [names()[id], 'cctv'])),
      reset(tr('Đặt lại cách sắp xếp'), ['home', 'tabs', 'cameras', 'hidden'])].filter(Boolean));
  }
  draw();
  return { looks, order, reset, draw };
}

/** Says that "/" jumps here, where there is a keyboard. */
const slash = text => (matchMedia('(hover: hover)').matches ? `${text} (/)` : text);

/* ---------- the "?" beside things, and Trợ giúp ---------- */

let tipFor, tipTimer; // whose words are showing
const tipBox = h('div', { className: 'hint', popover: 'auto', id: 'hint', role: 'group', onpointerenter: () => clearTimeout(tipTimer), onpointerleave: e => { if (e.pointerType === 'mouse') tipLater(); },
  ontoggle: e => { if (e.newState === 'closed') { tipFor?.setAttribute('aria-expanded', 'false'); tipFor = undefined; } } });
const tipLater = () => { clearTimeout(tipTimer); tipTimer = setTimeout(() => { if (!tipFor?.held) tipBox.hidePopover(); }, 250); };
/** Shows the words under the "?", or above it where there is no room. On a phone the stylesheet puts them at the bottom. */
function showTip(from, title, words, more) {
  clearTimeout(tipTimer);
  if (tipFor === from && tipBox.matches(':popover-open')) return;
  if (tipFor) tipBox.hidePopover();
  const inside = from.closest('dialog');
  (inside ?? document.body).append(tipBox); // an open dialog covers everything outside it
  tipBox.setAttribute('aria-label', title);
  tipBox.replaceChildren(h('strong', {}, title), h('p', {}, words), !inside && more ? h('a', { href: `#/help/${more}`, onclick: () => tipBox.hidePopover() }, tr('Xem hình hướng dẫn'), icon('chevron-right')) : '');
  tipBox.showPopover({ source: from });
  tipFor = from;
  from.setAttribute('aria-expanded', 'true');
  const at = from.getBoundingClientRect(), { offsetWidth: w, offsetHeight: hh } = tipBox, left = Math.max(12, Math.min(at.left + at.width / 2 - w / 2, document.documentElement.clientWidth - w - 12)), below = at.bottom + hh + 12 < innerHeight;
  tipBox.style.left = `${left}px`;
  tipBox.style.top = `${below ? at.bottom + 2 : Math.max(12, at.top - hh - 2)}px`;
}
addEventListener('scroll', e => { if (tipFor && !phone.matches && e.target !== tipBox) tipBox.hidePopover(); }, { capture: true, passive: true });
addEventListener('hashchange', () => tipBox.hidePopover());

/** A "?" that explains in one or two sentences: a mouse only has to rest on it, a finger or a key presses it. */
function tip(title, words, more) {
  let was; // pressing it again closes it
  const el = iconButton('circle-help', tr`Giải thích: ${title}`, e => { if (was) return; showTip(e.currentTarget, title, words, more); el.held = true; }, { title: undefined, className: 'plain square ask-tip', 'aria-expanded': 'false',
    onpointerdown: () => { was = tipFor === el && el.held; clearTimeout(tipTimer); }, onkeydown: () => { was = false; },
    onpointerenter: e => { if (e.pointerType !== 'mouse') return; clearTimeout(tipTimer); tipTimer = setTimeout(() => { if (el.isConnected && !tipFor?.held) { el.held = false; showTip(el, title, words, more); } }, tipFor ? 60 : 180); },
    onpointerleave: e => { if (e.pointerType === 'mouse') tipLater(); } });
  return el;
}
const helpLink = id => { const t = topic(id); return t ? tip(t.name ?? t.q, t.tip, id) : tip(...TIPS[id]); };

function help(id) {
  const asked = id && topic(id);
  return asked ? answer(asked) : (topics(), {});
}

/** All questions as pictures. */
function topics() {
  const none = empty('circle-help', tr('Không có câu trả lời nào khớp'), tr('Hãy thử một từ ngắn hơn, như thông báo, mật khẩu hay bản ghi.'), button('x', tr('Xoá tìm kiếm'), () => { find.value = ''; find.oninput(); find.focus(); })), found = h('p', { className: 'muted counted', role: 'status', hidden: true });
  none.hidden = true;
  const groups = HELP.map(([title, name, list]) => {
    const items = list.map(t => ({ words: plain([t.q, t.tip, t.also, t.note, ...t.shots.map(s => s[0])].join(' ')), el: h('li', {}, h('a', { className: 'topic', href: `#/help/${t.id}` }, picture(t.shots[t.cover ?? 0]), h('strong', {}, t.q))) }));
    return { items, el: h('section', {}, h('h2', {}, icon(name), title), h('ul', { className: 'topics' }, items.map(x => x.el))) };
  });
  const find = h('input', { type: 'search', placeholder: slash(tr('Tìm trong trợ giúp')), 'aria-label': tr('Tìm trong trợ giúp'), oninput: () => {
    const typed = plain(find.value).split(/\s+/).filter(Boolean), items = groups.flatMap(g => g.items), all = items.filter(x => typed.every(w => x.words.includes(w)));
    const some = typed.filter(w => w.length > 2), score = x => some.filter(w => x.words.includes(w)).length, best = Math.max(...items.map(score));
    const hits = new Set(all.length || !best ? all : items.filter(x => score(x) === best)); // no answer has every word: those with most of them
    for (const g of groups) {
      for (const x of g.items) x.el.hidden = !hits.has(x);
      g.el.hidden = g.items.every(x => x.el.hidden);
    }
    none.hidden = hits.size > 0;
    found.hidden = !typed.length || !hits.size;
    found.textContent = found.hidden ? '' : tr`${hits.size} câu trả lời`;
  } });
  main.replaceChildren(heading(tr('Trợ giúp'), find), found, none, h('div', { className: 'stack' }, groups.map(g => g.el)));
}

/** One question: pictures to follow, a line under each. */
function answer(t) {
  const list = h(t.plain ? 'ul' : 'ol', { className: `shots${t.plain ? ' unnumbered' : ''}` }, t.shots.map((s, i) => h('li', {}, picture(s), h('p', {}, !t.plain && t.shots.length > 1 && h('b', { ariaHidden: 'true' }, i + 1), h('span', {}, s[0])))));
  list.style.setProperty('--shots', t.shots.length === 4 ? 2 : Math.min(3, t.shots.length));
  main.replaceChildren(h('header', { className: 'top' }, h('div', { className: 'row' }, h('a', { className: 'button plain square', href: '#/help', 'aria-label': tr('Về Trợ giúp'), title: tr('Về Trợ giúp') }, icon('arrow-left')), h('h1', {}, t.q))),
    h('div', { className: 'explained' }, h('p', { className: 'lead' }, t.tip), list, t.note && h('p', { className: 'info noted' }, icon('lightbulb'), h('span', {}, t.note)),
      t.to && (!t.role || can(t.role)) && h('a', { className: 'button primary', href: t.to }, t.open)));
  return { title: t.q };
}

/**
 * Only settings live here: few pages, each with a few parts under one another. A part keeps its own address, which opens
 * its page there. The last value of a part puts its name above it, for parts whose cards don't say it themselves.
 * On a wide window the list stays beside the page, on a phone it is a screen of its own.
 */
const SETTINGS = [
  [tr('Cá nhân hoá'), 'layout-dashboard', [
    ['look', tr('Giao diện')],
    ['order', tr('Sắp xếp')],
  ]],
  [tr('Tài khoản'), 'users', [
    ['account', tr('Hồ sơ')],
    ['users', tr('Người dùng'), () => can('admin')],
    ['signin', tr('Đăng nhập'), () => can('admin'), true],
    ['activity', tr('Nhật ký hoạt động'), () => can('admin')],
  ]],
  [tr('Thông báo'), 'bell', [
    ['notifications', tr('Trên thiết bị này')],
    ['reminders', tr('Lời nhắc')],
    ['channels', tr('Kênh cảnh báo'), () => can('admin'), true],
  ]],
  [tr('Tự động hoá'), 'workflow', [
    ['automations', tr('Tự động hoá'), () => can('operator')],
    ['weather', tr('Thời tiết hôm nay')],
    ['children', tr('An toàn cho bé'), () => can('admin')],
  ]],
  [tr('Địa điểm'), 'map-pin', [
    ['rules', tr('Quy tắc'), () => can('admin')],
    ['rhythm', tr('Hoạt động thường nhật')],
  ]],
  [tr('Thiết bị'), 'cctv', [
    ['gadgets', tr('Thiết bị thông minh'), () => can('admin')],
    ['router', 'Router', () => can('admin'), true],
    ['imou', 'Imou', () => can('admin')],
    ['firmware', 'Firmware', () => can('admin'), true], // last: asking every camera takes long
  ]],
  ['AI', 'sparkles', [
    ['ai', tr('Dịch vụ AI'), () => state.ai || can('admin')],
    ['ai-chip', tr('Chip AI'), () => can('admin')],
  ]],
  [tr('Máy chủ'), 'server', [
    ['update', tr('Cập nhật'), () => can('admin')],
    ['backup', tr('Sao lưu'), () => can('admin')],
    ['domain', tr('Tên miền'), () => can('admin') && state.domain],
    ['problems', tr('Nhật ký lỗi'), () => can('admin')],
    ['diagnosis', tr('Chẩn đoán'), () => can('admin')],
  ]],
];

const readLabels = labels({ h, api, run, button, field, helpLink });
const links = spokes({ h, api, run, button, iconButton, dialog, confirm, field, copyButton, addCameras });

function settings(id) {
  if (id === 'homes') return void location.replace('#/manage'); // where the other homes were until 1.26
  const pages = SETTINGS.map(([title, name, parts]) => ({ title, name, parts: parts.filter(([, , may]) => !may || may()) })).filter(p => p.parts.length);
  const here = pages.find(p => p.parts.some(([x]) => x === id)) ?? (phone.matches ? undefined : pages[0]);
  if (!can('admin') && id && !pages.some(p => p.parts.some(([x]) => x === id)) && SETTINGS.some(([, , parts]) => parts.some(([x]) => x === id))) return forAdmins();
  const redraw = () => { if (location.hash.startsWith('#/settings') && !scrollY && !unsaved()) { route(); view.land?.(id); } }; // not once somebody has moved on in the page
  if (can('admin') && state.domain === undefined) {
    state.domain = false;
    api('GET', '/api/address').then(d => { state.domain = !!d.domain; if (d.domain) redraw(); }, () => { state.domain = undefined; });
  }
  if (can('admin') && state.update === undefined) {
    state.update = null;
    api('GET', '/api/update').then(u => { state.update = u; if (newVersion(u)) redraw(); }, () => { state.update = undefined; });
  }
  const inside = p => (p.parts.some(([x]) => x === 'update') && newVersion(state.update) ? tr('Có bản mới') : p.parts.map(([, text]) => text).join(', '));
  const menu = h('div', { className: 'menu-list', role: 'navigation', 'aria-label': tr('Các mục cài đặt') }, h('ul', {}, pages.map(p => h('li', {}, h('a', { href: `#/settings/${p.parts[0][0]}`, 'aria-current': here === p ? 'page' : undefined }, icon(p.name), h('span', {}, h('strong', {}, p.title), h('small', {}, inside(p))), icon('chevron-right'))))));
  main.className = 'settings';
  const leave = () => { main.className = ''; removeEventListener('scroll', reading); };
  let reading;
  if (!here) return main.replaceChildren(heading(tr('Cài đặt')), menu), { leave };
  const card = (...parts) => h('section', { className: 'card' }, parts), filled = (fill, ...more) => { const box = card(); fill(box, ...more); return box; }, body = h('div', { className: 'pages' });
  const alone = here.parts[0][0] === 'look' ? arranger() : undefined;
  const make = {
    look: () => [card(h('h2', {}, tr('Giao diện'), helpLink('personal')), alone.looks), alone.reset(tr('Đặt lại giao diện'), ['tile', 'theme', 'accent'])],
    order: () => [fit(alone.order, 460)],
    notifications: () => [thisDevice()],
    account: () => [account(), filled(passkeys)],
    rules: () => [homes.rules()],
    gadgets: () => [filled(homes.gadgets), filled(gateway.card)],
    children: () => [filled(children.settings)],
    rhythm: () => [filled(homes.rhythm)],
    reminders: () => [filled(guard)],
    automations: () => [flows.part()],
    weather: () => [filled(weather)],
    channels: () => [channels()],
    ai: () => [state.ai && consent(), can('admin') && filled(aiSetup)],
    'ai-chip': () => [filled(aiChip)],
    router: () => [filled(router), filled(flowSource)],
    domain: () => [filled(address)],
    diagnosis: () => [filled(diagnosis)],
    imou: () => [filled(imou)],
    firmware: () => [firmwares()],
    update: () => [updates()],
    backup: () => [filled(backups), filled(clouds), filled(takeBackup)],
    signin: () => [signIns()],
    problems: () => [filled(problems)],
    activity: () => [presence(), pastActivity()],
    users: () => [filled(users)],
  };
  const parts = here.parts.map(([x, text, , named]) => h('section', { className: 'pages part', 'data-part': x }, named && h('h2', { className: 'group' }, text), make[x]().filter(Boolean)));
  body.append(...[here.parts.length > 2 && h('div', { className: 'jumps', role: 'navigation', 'aria-label': tr('Trong trang này') }, here.parts.map(([x, text]) => h('a', { href: `#/settings/${x}`, onclick: e => { if (location.hash === e.currentTarget.hash) land(x); } }, text))), ...parts].filter(Boolean));
  // The row of names stays in sight, and shows which part is being read.
  const names = [...body.querySelectorAll('.jumps a')];
  reading = () => {
    const at = innerHeight + scrollY >= document.documentElement.scrollHeight - 2 && scrollY > 0 ? parts.length - 1 : scrollY > 0 ? Math.max(0, parts.findLastIndex(p => p.getBoundingClientRect().top < innerHeight / 3)) : 0;
    names.forEach((a, i) => { if ((i === at) === a.hasAttribute('aria-current')) return; if (i === at) { a.setAttribute('aria-current', 'location'); a.parentElement.scrollTo({ left: a.offsetLeft - 40, behavior: 'smooth' }); } else a.removeAttribute('aria-current'); });
  };
  if (names.length) { addEventListener('scroll', reading, { passive: true }); }
  /** To one part of this page, also while the parts are still growing. False when it isn't on this page. */
  const land = x => {
    const at = parts.findIndex(p => p.dataset.part === x);
    if (at < 0) return false;
    if (!at) return scrollTo(0, 0), true;
    const show = () => parts[at].scrollIntoView(), grown = new ResizeObserver(show), over = new AbortController(), stop = () => { grown.disconnect(); over.abort(); };
    for (const p of parts) grown.observe(p); // those below too: a short page can't scroll far enough yet
    for (const what of ['wheel', 'touchstart', 'pointerdown', 'keydown']) addEventListener(what, stop, { signal: over.signal, passive: true });
    setTimeout(stop, 4000);
    show();
    parts[at].tabIndex = -1;
    parts[at].focus({ preventScroll: true });
    return true;
  };
  const frame = () => main.replaceChildren(...phone.matches
    ? [h('header', { className: 'top' }, h('div', { className: 'row' }, h('a', { className: 'button plain square', href: '#/settings', 'aria-label': tr('Về Cài đặt'), title: tr('Về Cài đặt') }, icon('arrow-left')), h('h1', {}, here.title))), body]
    : [heading(tr('Cài đặt')), h('div', { className: 'split' }, menu, body)]);
  frame();
  reading();
  return { title: here.title, land, looked: alone?.draw, leave, resized: alone ? undefined : () => keepFocus(main, frame) }; // a turned phone keeps what is typed
}

const account = () => h('section', { className: 'card' }, h('h2', {}, tr('Hồ sơ'), helpLink('account')), h('dl', {}, h('dt', {}, tr('Tên')), h('dd', {}, state.user.name), h('dt', {}, tr('Vai trò')), h('dd', {}, `${ROLES[state.user.role][0]}. ${ROLES[state.user.role][1]}.`)),
  h('p', { className: 'muted' }, tr('Admin có thể xem được lịch sử đăng nhập và hoạt động của người dùng')),
  h('div', { className: 'line' }, h('span', {}, tr('Thiết bị này')), button('log-out', tr('Đăng xuất'), e => run(e.currentTarget, async () => { await (await subscription())?.unsubscribe(); await api('DELETE', '/api/session'); location.hash = ''; start(); }))),
  h('div', { className: 'line apart' }, h('span', {}, tr('Xoá tài khoản')),
    button('user-x', tr('Xoá'), async e => { const c = e.currentTarget; if (await confirm(tr('Xoá tài khoản của bạn khỏi máy chủ này? Bạn bị đăng xuất trên mọi thiết bị, và chỉ vào lại được khi quản trị viên thêm bạn.'), tr('Xoá tài khoản'))) await run(c, async () => { await api('DELETE', '/api/me'); location.hash = ''; start(); }, tr('Đã xoá tài khoản')); }, { 'aria-label': tr('Xoá tài khoản của tôi'), className: 'plain risky' })));

const passkeys = box => section(box, 'Passkey', () => api('GET', '/api/me/passkeys'), ({ possible, needsCode, passkeys: list }) => {
  let options; // kept, so trying again needs no new code
  const machine = [[/iPhone/, 'iPhone'], [/iPad/, 'iPad'], [/Android/, 'Android'], [/Windows/, 'Windows'], [/Mac/, 'Mac']].find(([x]) => x.test(navigator.userAgent))?.[1] ?? '';
  const name = h('input', { type: 'text', required: true, maxLength: 60, value: machine }), add = h('button', { className: 'primary' }, tr('Thêm passkey'));
  const code = needsCode && h('input', { type: 'text', inputMode: 'numeric', autocomplete: 'one-time-code', pattern: '[0-9 ]{6,7}', required: true, 'data-asked': '' });
  const make = async () => {
    if (!window.PublicKeyCredential?.parseCreationOptionsFromJSON) throw new Refused(tr('Trình duyệt này chưa tạo được passkey. Hãy cập nhật trình duyệt.'));
    options ??= await api('POST', '/api/me/passkeys/start', { code: code ? code.value : '' });
    try { return await navigator.credentials.create({ publicKey: PublicKeyCredential.parseCreationOptionsFromJSON(options) }); }
    catch (error) { throw new Refused(error.name === 'InvalidStateError' ? tr('Máy này đã có passkey của bạn.') : tr('Chưa xác nhận được trên máy. Hãy thử lại.')); }
  };
  const form = h('form', { onsubmit: e => {
    e.preventDefault();
    run(add, async () => {
      const credential = await make();
      options = undefined;
      await api('POST', '/api/me/passkeys', { name: name.value, credential });
      await passkeys(box);
    }, tr('Đã thêm passkey'));
  } }, h('div', { className: 'pair' }, field(tr('Tên máy'), name), code && field(tr('Mã 6 số trong ứng dụng xác thực'), code)), h('div', { className: 'row end' }, add));
  box.replaceChildren(...[h('h2', {}, 'Passkey', helpLink('passkey')),
    h('p', { className: 'muted' }, tr('Đăng nhập bằng khuôn mặt, vân tay hoặc mã PIN của máy. Passkey thay cho cả tài khoản lẫn mã xác thực, nên chỉ thêm trên máy của riêng bạn.')),
    list.length > 0 && h('ul', { className: 'people' }, list.map(k => h('li', { className: 'row between' }, h('div', {}, h('strong', {}, k.name), h('small', {}, k.usedAt ? tr`Dùng gần nhất ${when(k.usedAt)}` : tr`Thêm ${when(k.createdAt)}, chưa dùng lần nào`)),
      button('trash-2', tr('Gỡ'), async e => { const c = e.currentTarget; if (await confirm(tr`Gỡ passkey ${k.name}? Máy đó không đăng nhập bằng passkey này được nữa.`, tr('Gỡ passkey'))) { await run(c, () => api('DELETE', `/api/me/passkeys/${k.id}`), tr('Đã gỡ passkey')); passkeys(box); } }, { 'aria-label': tr`Gỡ passkey ${k.name}`, className: 'plain risky' })))),
    possible ? h('details', { open: !list.length }, h('summary', {}, tr('Thêm passkey cho máy này')), form) : h('p', { className: 'muted' }, tr('Passkey cần một tên miền. Địa chỉ của máy chủ này chưa dùng được.'))].filter(Boolean));
});

/** Where the alerts of the whole house also go. A new address is saved only once a test message got there. */
const CHANNELS = {
  email: ['Email', 'mail', tr('Địa chỉ nhận, cách nhau bằng dấu phẩy'), []],
  teams: ['Microsoft Teams', 'users', tr('Đường dẫn nhận tin của kênh (webhook URL)'), [tr('Trong Teams, bấm dấu ba chấm cạnh tên kênh, chọn Workflows.'), tr('Chọn mẫu Send webhook alerts to a channel rồi bấm Save.'), tr('Sao chép địa chỉ hiện ra và dán vào đây.')]],
  discord: ['Discord', 'message-circle', tr('Đường dẫn nhận tin của kênh (webhook URL)'), [tr('Trong Discord, mở Edit Channel (hình bánh răng cạnh tên kênh), chọn Integrations.'), tr('Chọn Webhooks, bấm New Webhook.'), tr('Bấm Copy Webhook URL rồi dán vào đây.')]],
};

function channels() {
  const box = h('div', { className: 'pages' });
  /** After something was done on one card. What is open or typed on the others stays, and on this one too unless it was saved. */
  const load = (which, saved) => section(box, tr('Kênh cảnh báo'), () => api('GET', '/api/channels'), d => {
    const olds = box.querySelector('#mailbox') ? [...box.children] : [], kinds = ['', 'mail', ...d.channels.map(c => c.kind)];
    box.replaceChildren(...[h('p', { className: 'muted' }, tr('Mọi cảnh báo của nhà được gửi thêm tới các kênh đang bật. Ai đọc được kênh sẽ thấy cảnh báo của mọi camera, nên hãy chọn kênh riêng của nhà. Chỉ gửi chữ, không gửi hình.'), ' ', h('a', { href: '#/help/channels' }, tr('Xem trợ giúp'))),
      mailbox(d.mail, saved => load('mail', saved), !d.channels.find(c => c.kind === 'email')?.target), ...d.channels.map(c => channelCard(c, d.mail, saved => load(c.kind, saved)))].map((card, i) => {
      const open = olds[i]?.querySelector('details[open]');
      if (!open || kinds[i] === which && saved) return card;
      if (kinds[i] !== which) return olds[i];
      card.querySelector('details')?.replaceWith(open);
      return card;
    }));
  });
  load();
  return box;
}

/** One look for how a connection is doing: on, off, wait or bad. */
const condition = (mark, text) => [h('dt', {}, tr('Trạng thái')), h('dd', { className: `lamp ${mark}` }, text)];
const unset = () => h('dl', {}, condition('off', tr('Chưa thiết lập')));

function channelCard(c, mail, reload) {
  const [name, sign, label, steps] = CHANNELS[c.kind], path = `/api/channels/${c.kind}`, ready = c.kind !== 'email' || mail.source;
  const target = h('input', { type: 'text', required: true, spellcheck: false, autocomplete: 'off', 'data-asked': '', value: c.kind !== 'email' ? '' : c.target || mine(), placeholder: { email: 'ten@example.com', teams: 'https://….webhook.office.com/…', discord: 'https://discord.com/api/webhooks/…' }[c.kind] }), save = h('button', { className: 'primary' }, tr('Gửi thử và lưu'));
  const on = h('input', { type: 'checkbox', className: 'switch', checked: c.on, 'aria-label': tr`Gửi cảnh báo tới ${name}`, onchange: async () => {
    let kept;
    await run(on, async () => { await api('PUT', path, { target: '', on: on.checked }); kept = true; }, on.checked ? tr`Đã bật ${name}` : tr`Đã tắt ${name}`);
    if (kept) reload(); else on.checked = !on.checked;
  } });
  const form = h('form', { onsubmit: e => {
    e.preventDefault();
    run(save, async () => { await api('PUT', path, { target: target.value, on: !c.target || c.on }); await reload(true); }, tr`Đã gửi thử tới ${name}. Hãy mở xem tin đã tới chưa.`);
  } }, steps.length > 0 && h('ol', { className: 'steps' }, steps.map(x => h('li', {}, x))), field(label, target, c.kind !== 'email' && c.target && tr('Đường dẫn đang dùng được giữ tới khi đường dẫn mới nhận được tin thử.')), h('div', { className: 'row end' }, c.target && button('', tr('Huỷ'), () => reload(true)), save));
  return h('section', { className: 'card' }, h('h2', {}, icon(sign), c.kind === 'email' ? tr('Email nhận cảnh báo') : name, c.target && on),
    c.target && h('p', { className: 'where-to' }, c.target),
    c.target && [h('dl', {}, condition(!c.on ? 'off' : c.error ? 'bad' : 'on', !c.on ? tr('Đang tắt') : c.error ? tr('Không tới nơi') : tr('Đang bật')), h('dt', {}, tr('Gửi gần nhất')), h('dd', {}, c.sentAt ? when(c.sentAt) : tr('Chưa gửi'))),
      c.error && h('p', { className: 'failed' }, icon('triangle-alert'), h('span', {}, tr`Lần gửi ${when(c.sentAt)} không tới nơi. ${c.error}`))],
    !ready ? [!c.target && unset(), h('p', { className: 'muted' }, tr('Email cần một hộp thư để gửi đi.')), h('div', { className: 'row pairs' }, button('send', tr('Thiết lập hộp thư'), () => { const form = document.querySelector('#mailbox details'); form.open = true; form.scrollIntoView({ block: 'center' }); form.querySelector('select').focus({ preventScroll: true }); }))]
      : [!c.target && unset(), c.target && h('div', { className: 'row pairs' }, button('send', tr('Gửi thử'), e => run(e.currentTarget, async () => { await api('POST', `${path}/test`); await reload(); }, tr`Đã gửi thử tới ${name}. Hãy mở xem tin đã tới chưa.`)),
        button('trash-2', tr('Gỡ kênh'), async e => { const b = e.currentTarget; if (await confirm(tr`Gỡ ${name}? Cảnh báo không còn gửi tới đây.`, tr('Gỡ kênh'))) { await run(b, () => api('DELETE', path), tr`Đã gỡ ${name}`); reload(true); } }, { className: 'plain risky' })),
        h('details', {}, h('summary', {}, !c.target ? tr`Thiết lập ${name}` : c.kind === 'email' ? tr('Đổi địa chỉ nhận') : tr('Đổi đường dẫn')), form)]);
}

/** The signed-in person's own address, where they sign in with one. */
const mine = () => state.user.principal?.includes('@') ? state.user.principal : '';

/** These services refuse the everyday password. */
function appPassword(server) {
  const link = href => [' ', h('a', { href, target: '_blank', rel: 'noopener' }, tr('Tạo mật khẩu ứng dụng'))];
  if (server.startsWith('smtp.gmail')) return [tr('Gmail: bật Xác minh 2 bước cho tài khoản, tạo mật khẩu ứng dụng rồi dán vào ô Mật khẩu.'), ...link('https://myaccount.google.com/apppasswords')];
  if (server.startsWith('smtp.mail.me')) return [tr('iCloud: mở Đăng nhập và bảo mật, tạo mật khẩu dành riêng cho ứng dụng rồi dán vào ô Mật khẩu.'), ...link('https://account.apple.com')];
  if (server.startsWith('smtp.mail.yahoo')) return [tr('Yahoo: mở phần bảo mật của tài khoản, tạo mật khẩu ứng dụng rồi dán vào ô Mật khẩu.'), ...link('https://login.yahoo.com/account/security')];
  if (server.includes('.zoho.')) return [tr('Zoho: nếu tài khoản bật xác minh 2 bước, tạo mật khẩu ứng dụng rồi dán vào ô Mật khẩu. Địa chỉ gửi phải thuộc tài khoản này.'), ...link('https://accounts.zoho.com/home#security/app_password'), ' ', tr('Nếu Zoho ghi máy chủ khác cho tài khoản của bạn, chọn Dịch vụ khác rồi nhập máy chủ đó.'), ' ', h('a', { href: 'https://mail.zoho.com/zm/#settings/all/mailaccounts', target: '_blank', rel: 'noopener' }, tr('Xem máy chủ trong Zoho'))];
  return [tr('Tìm máy chủ gửi thư (SMTP) trong phần trợ giúp của dịch vụ thư. Cổng thường là 587. Nếu dịch vụ có mật khẩu ứng dụng thì dùng mật khẩu đó.')];
}

/** Alerts and sign-in codes leave from this mailbox. What is typed is kept only after a test mail went out. */
function mailbox(mail, reload, lone) {
  const too = h('input', { type: 'checkbox', checked: true });
  const text = (value, props) => h('input', { type: 'text', value: value ?? '', spellcheck: false, autocomplete: 'off', ...props });
  const known = [['smtp.gmail.com:587', 'Gmail', 'gmail.com'], ['smtp.mail.me.com:587', 'iCloud', 'icloud.com'], ['smtp.mail.yahoo.com:587', 'Yahoo', 'yahoo.com'], ['smtp.zoho.com:465', tr('Zoho Mail, cá nhân hoặc gói miễn phí'), 'zohomail.com'], ['smtppro.zoho.com:465', tr('Zoho Mail, tên miền riêng gói trả phí'), 'example.com'], ['', tr('Dịch vụ khác'), 'example.com']];
  let listed = true; // a service from the list, where the sender is the user name
  const sender = () => { from.required = !listed && !user.value.includes('@'); };
  const pick = v => { listed = !!v; settle(own); own.hidden = !!v; if (v || known.some(([x]) => x === server.value)) server.value = v; for (const [el, on] of [[server, !v], [user, v]]) if (on) el.dataset.asked = ''; else delete el.dataset.asked; hint.replaceChildren(...appPassword(v)); user.type = v ? 'email' : 'text'; user.placeholder = `name@${known.find(([x]) => x === v)[2]}`; user.required = !!v; sender(); password.required = !!v && !(mail.user && mail.server === v); };
  const server = text(mail.server, { required: true, placeholder: 'mail.example.com:587' }), user = text(mail.user), password = h('input', { type: 'password', autocomplete: 'new-password', placeholder: mail.source && mail.user ? '••••••••' : '' });
  const from = text(mail.from === mail.user ? '' : mail.from), to = h('input', { type: 'email', required: true, autocomplete: 'email', value: mine() }), save = h('button', { className: 'primary' }, tr('Gửi thử và lưu'));
  const own = field(tr('Máy chủ thư và cổng'), server), first = mail.server ? known.find(([x]) => x === mail.server)?.[0] ?? '' : known[0][0];
  const hint = h('p', { className: 'muted' });
  user.addEventListener('input', sender);
  pick(first);
  const form = h('form', { onsubmit: e => {
    e.preventDefault();
    run(save, async () => { await api('PUT', '/api/mail', { server: server.value, user: user.value, password: password.value, from: from.value || user.value, to: to.value }); try { if (lone && too.checked) await api('PUT', '/api/channels/email', { target: to.value, on: true }); } finally { await reload(true); } }, tr`Đã lưu. Thư thử đã gửi tới ${to.value}.`);
  } }, field(tr('Dịch vụ thư'), select(known, first, pick)), own, hint, h('div', { className: 'pair' }, field(tr('Tên đăng nhập'), user), field(tr('Mật khẩu'), password, mail.source && mail.user && tr('Để trống nếu không đổi.')), field(tr('Địa chỉ gửi (nếu khác tên đăng nhập)'), from), field(tr('Gửi thư thử tới'), to)),
    lone && h('label', { className: 'row tick' }, too, h('span', {}, tr('Gửi luôn mọi cảnh báo tới địa chỉ nhận thư thử'))), mail.source && h('p', { className: 'muted' }, tr('Hộp thư mới chỉ được lưu khi thư thử gửi đi được, nên mã đăng nhập không bị gián đoạn.')), h('div', { className: 'row end' }, mail.source && button('', tr('Huỷ'), () => reload(true)), save));
  return h('section', { className: 'card', id: 'mailbox' }, h('h2', {}, icon('send'), tr('Hộp thư gửi'), helpLink('mailbox')),
    h('p', { className: 'muted' }, mail.source ? tr`Đang gửi từ ${mail.from}${mail.source === 'server' ? tr(', đặt trong cấu hình máy chủ') : ''}. Hộp thư này gửi cả cảnh báo và mã đăng nhập.` : tr('Dùng để gửi cảnh báo qua email. Khi có hộp thư, người đã được thêm vào nhà cũng đăng nhập được bằng mã gửi qua email.')),
    mail.source ? h('dl', {}, condition('on', tr('Đang dùng'))) : unset(),
    mail.source === 'app' && h('div', { className: 'row pairs' }, button('trash-2', tr('Gỡ hộp thư'), async e => { const b = e.currentTarget; if (await confirm(mail.spare ? tr('Gỡ hộp thư đã lưu ở đây? Cảnh báo qua email và mã đăng nhập sẽ dùng hộp thư trong cấu hình máy chủ.') : tr('Gỡ hộp thư? Cảnh báo qua email ngừng gửi, và không ai đăng nhập được bằng mã gửi qua email.'), tr('Gỡ hộp thư'))) { await run(b, () => api('DELETE', '/api/mail'), tr('Đã gỡ hộp thư')); reload(true); } }, { className: 'plain risky' })),
    h('details', {}, h('summary', {}, mail.source ? tr('Đổi hộp thư') : tr('Thiết lập hộp thư')), form));
}

function consent() {
  const on = h('input', { type: 'checkbox', className: 'switch', checked: state.user.aiAllowed, onchange: async () => {
    const allowed = on.checked;
    await run(on, async () => { await api('PUT', '/api/ai-consent', { allowed }); state.user.aiAllowed = allowed; });
    on.checked = state.user.aiAllowed;
  } });
  return h('section', { className: 'card' }, h('h2', {}, icon('sparkles'), tr('Dịch vụ AI'), helpLink('assistant')), h('label', { className: 'line' }, h('span', {}, tr`Cho phép gửi hình tới ${state.ai}`), on),
    h('p', { className: 'muted' }, tr('Dùng cho Trợ lý nhà, Rewind và các lời nhắc cần nhìn hình. Lời nhắc tự chạy khi có ít nhất một quản trị viên đồng ý.')));
}

const aiSetup = box => section(box, tr('Dịch vụ AI'), () => api('GET', '/api/ai'), ai => {
  const models = [['claude-opus-5-6', tr('Claude Opus 5.6, kỹ nhất')], ['claude-sonnet-5-6', tr('Claude Sonnet 5.6, cân bằng')], ['claude-haiku-5-5', tr('Claude Haiku 5.5, nhanh và rẻ nhất')]];
  if (!models.some(([id]) => id === ai.model)) models.unshift([ai.model, ai.model]);
  const model = select(models, ai.model, () => {}), key = h('input', { type: 'password', autocomplete: 'off', spellcheck: false, 'data-asked': '', required: !ai.source, placeholder: ai.ending ? `••••${ai.ending}` : '' }), save = h('button', { className: 'primary' }, tr('Thử và lưu'));
  const reload = async () => {
    ({ ai: state.ai } = await api('GET', '/api/session'));
    state.questions = await api('GET', '/api/questions');
    route();
  };
  box.replaceChildren(h('h2', {}, icon('key-round'), tr('Dịch vụ AI'), helpLink('key')), h('p', { className: 'muted' }, (ai.source === 'app' ? tr('Đã có API key, lưu ở đây.') : ai.source ? tr('Đã có API key trong cấu hình máy chủ.') : tr('AI đang tắt vì chưa có API key.')) + (ai.source && !state.user.aiAllowed ? ` ${tr('AI chưa trả lời được cho bạn, vì bạn chưa cho phép gửi hình.')}` : '')),
    h('form', { className: 'stack', onsubmit: e => {
      e.preventDefault();
      run(save, async () => {
        await api('PUT', '/api/ai', { model: model.value, key: key.value });
        await reload();
      }, state.user.aiAllowed ? tr('Đã thử và lưu. AI trả lời được.') : tr('Đã thử, key dùng được, và đã lưu. Hãy bật Cho phép gửi hình để dùng AI.'));
    } }, h('div', { className: 'pair' }, field(tr('Phiên bản Claude'), model, tr('Bản kỹ hơn trả lời đúng hơn, bản nhanh rẻ hơn.')), field('API key', key, ai.source ? tr('Để trống nếu chỉ đổi model.') : '')),
      h('p', { className: 'muted' }, tr('API key là mã riêng để app dùng được Claude. Chi phí tính vào tài khoản Claude của bạn. Máy chủ lưu key ở dạng mã hoá và không hiện lại.'), ' ', h('a', { href: 'https://platform.claude.com/settings/keys', target: '_blank', rel: 'noopener' }, tr('Lấy API key'))),
      h('div', { className: 'row end' }, ai.source === 'app' && button('', tr('Xoá key đã lưu'), async e => {
        const c = e.currentTarget;
        if (await confirm(tr('Xoá API key đã lưu? AI sẽ tắt, trừ khi máy chủ có key riêng trong cấu hình.'), tr('Xoá key đã lưu'))) await run(c, async () => { await api('DELETE', '/api/ai'); await reload(); }, tr('Đã xoá API key'));
      }, { className: 'plain' }), save)));
});

/** The card in this server that finds people in the place of the processor. The server fetches what it needs by itself. */
const aiChip = box => section(box, tr('Chip AI'), () => api('GET', '/api/chip'), c => {
  const instead = tr('Trong lúc đó, bộ xử lý của máy chủ vẫn tìm người như thường.');
  const [mark, text, words] = {
    none: ['off', tr('Không có chip'), c.ready ? tr('Bộ xử lý của máy chủ đang tìm người trong hình. Bạn không cần làm gì thêm.') : tr('Bản máy chủ này chưa có phần tìm người.')],
    other: ['off', tr('Chưa dùng được'), tr('Máy chủ có một chip Hailo khác loại. App mới dùng được Hailo-8. Bộ xử lý của máy chủ vẫn tìm người như thường.')],
    kept: ['off', tr('Chưa dùng được'), tr('Máy chủ có chip Hailo-8, nhưng hệ điều hành chưa giao chip cho app. Bộ xử lý của máy chủ vẫn tìm người như thường.')],
    fetching: ['wait', tr('Đang tải tệp từ Hailo'), instead],
    starting: ['wait', tr('Đang khởi động'), instead],
    works: ['on', tr('Đang chạy'), tr('Chip Hailo-8 đang tìm người trong hình.')],
    failed: ['bad', tr('Không chạy'), instead],
  }[c.state];
  const busy = ['fetching', 'starting'].includes(c.state);
  box.replaceChildren(...[h('h2', {}, icon('cpu'), tr('Chip AI'), helpLink('ai-chip')),
    h('dl', { role: 'status' }, condition(mark, text), c.tookMs > 0 && !busy && [h('dt', {}, tr('Mỗi ảnh mất')), h('dd', {}, tr`${(c.tookMs / 1000).toLocaleString(locale, { maximumFractionDigits: 2 })} giây`)]),
    c.problem && h('p', { className: 'failed', role: 'alert' }, icon('triangle-alert'), h('span', {}, c.problem)),
    h('p', { className: 'muted' }, words),
    c.state === 'failed' && h('div', { className: 'row end' }, button('refresh-cw', tr('Thử lại'), e => run(e.currentTarget, async () => { await api('POST', '/api/chip/try'); await aiChip(box); })))].filter(Boolean));
  if (busy) setTimeout(() => box.isConnected && aiChip(box), 2000);
});

/** Where the home's network equipment is asked how much each camera sends and receives. */
const router = box => section(box, tr('Kết nối UniFi'), () => api('GET', '/api/router'), ({ router: d }) => {
  const text = (value, props) => h('input', { type: 'text', value: value ?? '', autocomplete: 'off', spellcheck: false, ...props }), secret = had => h('input', { type: 'password', autocomplete: 'new-password', placeholder: had ? '••••••••' : '' }), keep = d && tr('Để trống nếu không đổi.');
  const at = text(d?.address, { required: true, placeholder: '192.168.0.1', 'data-asked': '' }), user = text(d?.username), password = secret(d?.username), key = secret(d && !d.username), save = h('button', { className: 'primary' }, tr('Thử và lưu'));
  const steps = list => h('ol', { className: 'steps' }, list.map(x => h('li', {}, x)));
  const account = h('div', { className: 'stack' }, steps([tr('Trong UniFi, mở Admins & Users và thêm một admin mới.'), tr('Chọn Restrict to Local Access Only, rồi đặt tên và mật khẩu.'), tr('Ở quyền của Network, chọn View Only.')]), h('div', { className: 'pair' }, field(tr('Tên đăng nhập'), user), field(tr('Mật khẩu'), password, d?.username && keep)));
  const byKey = h('div', { className: 'stack' }, steps([tr('Đăng nhập UniFi bằng tài khoản chỉ xem, vì API key có đúng quyền của người tạo.'), tr('Mở Settings, Control Plane, Integrations rồi tạo API key.')]), field('API key', key, d && !d.username && keep));
  const show = v => { settle(account); account.hidden = v !== 'account'; byKey.hidden = v === 'account'; user.required = !account.hidden; password.required = user.required && !d?.username; key.required = !byKey.hidden && !(d && !d.username); }, was = d && !d.username ? 'key' : 'account', way = select([['account', tr('Tài khoản chỉ xem')], ['key', 'API key']], was, show);
  show(was);
  box.replaceChildren(...[h('h2', {}, icon('router'), tr('Kết nối UniFi'), helpLink('unifi')),
    h('p', { className: 'muted' }, tr('Dành cho nhà dùng UniFi. UniFi đếm lưu lượng của từng thiết bị trong nhà, nên trang Quản trị biết mỗi camera gửi và nhận bao nhiêu. Máy chủ chỉ đọc, không đổi gì trong UniFi.'), d && [' ', h('a', { href: '#/manage' }, tr('Mở Quản trị'))]),
    !d && h('dl', {}, condition('off', tr('Chưa kết nối'))),
    d && h('dl', {}, condition(d.error ? 'bad' : 'on', d.error ? tr('Không đọc được') : tr('Đã kết nối')), h('dt', {}, tr('Địa chỉ')), h('dd', {}, d.address), h('dt', {}, tr('Đọc lần cuối')), h('dd', {}, d.checked ? when(d.checked) : tr('Chưa đọc')), !d.error && [h('dt', {}, tr('Nhận ra camera')), h('dd', {}, tr`${d.seen} trên ${state.cameras.length}`)]),
    d?.error && h('p', { className: 'failed', role: 'alert' }, icon('triangle-alert'), h('span', {}, d.error)),
    d && h('div', { className: 'row pairs' }, button('refresh-cw', tr('Kiểm tra lại'), e => run(e.currentTarget, async () => {
      await api('POST', '/api/router/test');
      const open = box.querySelector('details[open]');
      await router(box);
      if (open) box.querySelector('details').replaceWith(open); // what is typed stays
    }, tr('Đã hỏi lại UniFi'))), button('trash-2', tr('Gỡ kết nối'), async e => {
    const c = e.currentTarget;
    if (await confirm(tr('Gỡ kết nối UniFi? Số liệu đã đo vẫn giữ đủ 7 ngày.'), tr('Gỡ kết nối'))) await run(c, async () => { await api('DELETE', '/api/router'); router(box); }, tr('Đã gỡ kết nối UniFi'));
  }, { className: 'plain risky' })),
    h('details', { open: !!d?.error }, h('summary', {}, d ? tr('Đổi kết nối') : tr('Nhập địa chỉ và cách đăng nhập')), h('form', { className: 'stack', onsubmit: e => {
      e.preventDefault();
      const named = way.value === 'account';
      run(save, async () => { await api('PUT', '/api/router', { kind: 'unifi', address: at.value, username: named ? user.value : '', password: named ? password.value : '', key: named ? '' : key.value }); router(box); if (![...typed].some(x => box.nextElementSibling?.contains(x))) flowSource(box.nextElementSibling); }, tr('Đã kết nối UniFi. Lưu lượng sẽ có sau khoảng một phút.'));
    } }, h('div', { className: 'pair' }, field(tr('Địa chỉ UniFi trong mạng nhà'), at), field(tr('Cách đăng nhập'), way)), account, byKey,
      h('div', { className: 'row end' }, d && button('', tr('Huỷ'), () => router(box)), save),
      h('p', { className: 'muted' }, tr('Camera cắm vào switch không phải của UniFi thì có thể chỉ đếm được phần đi qua router. Bản này dùng được với UniFi OS như UCG Ultra, Dream Machine và Cloud Key.'))))].filter(Boolean));
});

/** How each brand's equipment is told to report connections, and which lines cannot. */
const EXPORTERS = (at, port) => [
  ['UniFi (UCG, Dream Machine)', [tr('Mở Settings, CyberSecure, Traffic Logging và bật NetFlow (IPFIX).'), tr`Chọn mạng có camera, Version 10, Collector Address ${at}, Port ${port}.`, tr('Tắt Sampling, hoặc đặt Sampling Rate là 2. Số lớn làm sót kết nối, số nhỏ làm router tốn CPU hơn một chút.')]],
  ['TP-Link Omada', [tr('Router như ER605 và ER7206: chưa thấy tài liệu nào của TP-Link nói gửi được NetFlow hay sFlow, nên không dùng được cho việc này.'), tr`Switch dòng SG3000 trở lên có sFlow: mở Maintenance, sFlow, đặt Collector ${at}, cổng ${port}, rồi bật ở cổng cắm camera.`], true],
  ['Aruba', [tr`Switch Aruba CX có sFlow: chạy sflow, rồi sflow collector ${at} port ${port}.`, tr`Gateway dùng ArubaOS 8 có IPFIX: mở Configuration, Services, External Services, đặt Collector ${at}, cổng ${port}.`, tr('Dòng Instant On: chưa thấy tài liệu nào nói gửi được.')], true],
  ['Cisco IOS XE', [tr`Tạo flow exporter với destination ${at}, transport udp ${port}, export-protocol netflow-v9.`, tr('Tạo flow record có địa chỉ IPv4 nguồn, IPv4 đích và counter bytes long.'), tr('Tạo flow monitor dùng record và exporter đó, đặt cache timeout active 60.'), tr('Ở cổng của mạng camera, chạy ip flow monitor cho cả input và output.'), tr('Dòng Cisco Business và switch không có Flexible NetFlow thì không dùng được cách này.')]],
  ['Meraki MX, Z', [tr('Mở Network-wide, General, Reporting và bật NetFlow traffic reporting.'), tr`Đặt collector ${at}, cổng ${port}.`]],
];

/** The router's reports of who talks to whom, and where home is. */
const flowSource = box => section(box, tr('Camera gửi tới nước nào'), async () => ({ ...await api('GET', '/api/flows'), near: await api('GET', '/api/router').then(x => x.router?.address.match(/^[\d.]+$/)?.[0], () => {}) }), ({ flows: d, collector, near }) => {
  const at = h('input', { type: 'text', value: d?.address ?? near ?? '', required: true, placeholder: '192.168.0.1', spellcheck: false, autocomplete: 'off', 'data-asked': '' }), port = h('input', { type: 'number', min: 1024, max: 65535, required: true, value: d?.port ?? 2055 }), save = h('button', { className: 'primary' }, d ? tr('Lưu') : tr('Bật nhận dữ liệu'));
  const brands = () => EXPORTERS(collector || tr('IP của máy chủ này'), port.validity.valid ? port.value : 2055), steps = h('div', { 'aria-live': 'polite' });
  /** One device: steps in order. Several kinds of device: one paragraph each. */
  const how = i => { const [, list, kinds] = brands()[i]; steps.replaceChildren(h(kinds ? 'ul' : 'ol', { className: 'steps' }, list.map(x => h('li', {}, x)))); };
  let brand = 0;
  try { brand = +localStorage.getItem('bv.router') || 0; } catch {} // a browser may refuse storage
  if (!brands()[brand]) brand = 0;
  how(brand);
  const portRow = h('dd', { className: 'copied' }), showPort = () => { const p = port.validity.valid ? port.value : '2055'; portRow.replaceChildren(p, copySign(tr('Sao chép cổng'), p)); };
  showPort();
  port.addEventListener('input', () => { showPort(); how(brand); });
  const letters = [...'ABCDEFGHIJKLMNOPQRSTUVWXYZ'], codes = letters.flatMap(x => letters.map(y => x + y)).filter(x => !/^(ZZ|EU|EZ|UN|QO|XA|XB)$/.test(x) && countryNames.of(x) !== x && new Intl.Locale(`und-${x}`).region === x).map(x => [x, countryNames.of(x)]).sort((x, y) => x[1].localeCompare(y[1], locale));
  const home = select(d ? codes : [['', tr('Chọn nước')], ...codes], d ? new Intl.Locale(`und-${d.country}`).region : /Ho_Chi_Minh|Saigon/.test(Intl.DateTimeFormat().resolvedOptions().timeZone) ? 'VN' : '', () => {}, { required: true });
  box.replaceChildren(...[h('h2', {}, icon('map-pin'), tr('Camera gửi tới nước nào'), helpLink('abroad')),
    h('p', { className: 'muted' }, tr('Dành cho router gửi được NetFlow, như UniFi, Aruba, Cisco IOS XE và Meraki. Router Omada như ER605 thì chưa. Nước được tra ngay tại đây, không gửi địa chỉ nào ra ngoài.'), d && [' ', h('a', { href: '#/manage' }, tr('Mở Quản trị'))]),
    !d && h('dl', {}, condition('off', tr('Chưa nhận dữ liệu'))),
    d && h('dl', {}, condition(d.error ? 'bad' : d.last ? 'on' : 'wait', d.error ? tr('Không nhận được') : d.last ? tr('Đang nhận dữ liệu') : tr('Đang chờ router gửi')), h('dt', {}, tr('IP của router')), h('dd', {}, d.address), h('dt', {}, tr('Nhận lần cuối')), h('dd', {}, d.last ? when(d.last) : tr('Chưa nhận được gì')), d.sampled > 1 && [h('dt', {}, tr('Router báo')), h('dd', {}, tr`1 trong ${d.sampled} kết nối`)]),
    d?.error && h('p', { className: 'failed', role: 'alert' }, icon('triangle-alert'), h('span', {}, d.error)),
    d && h('div', { className: 'row pairs' }, button('trash-2', tr('Gỡ kết nối'), async e => {
    const c = e.currentTarget;
    if (await confirm(tr('Gỡ kết nối với router? Số liệu đã có vẫn giữ đủ 7 ngày.'), tr('Gỡ kết nối'))) await run(c, async () => { await api('DELETE', '/api/flows'); flowSource(box); }, tr('Đã gỡ kết nối với router'));
  }, { className: 'plain risky' })),
    h('details', { open: !d || !!d.error }, h('summary', {}, d ? tr('Bước 1: đổi cách nhận') : tr('Bước 1: bật nhận dữ liệu')), h('form', { className: 'stack', onsubmit: e => {
      e.preventDefault();
      run(save, async () => { await api('PUT', '/api/flows', { address: at.value, port: +port.value, country: home.value }); flowSource(box); }, tr('Đã lưu. Dữ liệu đầu tiên có thể mất vài phút.'));
    } }, h('div', { className: 'pair three' }, field(tr('IP của router'), at), field(tr('Cổng nhận'), port, tr('Giữ 2055, trừ khi cổng này đã có ứng dụng khác dùng.')), field(tr('Nhà bạn ở'), home, tr('Để biết nước nào là nước ngoài.'))),
      h('div', { className: 'row end' }, d && button('', tr('Huỷ'), () => flowSource(box)), save))),
    h('details', { open: !!d && !d.last }, h('summary', {}, tr('Bước 2: cài đặt trong router')), h('div', { className: 'stack' },
    h('p', { className: 'muted' }, tr('Khi được hỏi nơi nhận (router thường gọi là Collector), điền hai số dưới đây. Đừng mở cổng này ra Internet.')),
    h('dl', {}, h('dt', {}, tr('Địa chỉ nhận')), h('dd', { className: 'copied' }, collector || tr('IP của máy chủ này'), collector && copySign(tr('Sao chép địa chỉ'), collector)),
      h('dt', {}, tr('Cổng nhận')), portRow),
    field(tr('Hãng router hoặc switch của nhà bạn'), select(brands().map(([name], i) => [i, name]), String(brand), i => { brand = +i; how(brand); try { localStorage.setItem('bv.router', i); } catch {} })), steps,
    d && !d.last && h('p', { className: 'muted' }, tr('Sau vài phút mà chưa nhận được gì, hãy xem lại hai số trên trong router, và xem tường lửa của máy chủ có cho cổng UDP này vào không.')))),
    h('p', { className: 'muted' }, tr('Dữ liệu tra nước:'), ' This site or product includes IP2Location LITE data available from ', h('a', { href: 'https://lite.ip2location.com', target: '_blank', rel: 'noopener' }, 'ip2location.com'), '.')].filter(Boolean));
  const card = box.firstElementChild, look = async () => {
    if (!card.isConnected) return;
    const last = await api('GET', '/api/flows').then(x => x.flows?.last, () => 0);
    if (!last || [...typed].some(x => box.contains(x))) setTimeout(look, 20000); else if (card.isConnected) flowSource(box);
  };
  if (d && !d.last) setTimeout(look, 20000);
});

/** The domain follows the router's public address. Not shown where the server has no way to do it. */
const address = box => section(box, tr('Tên miền'), () => api('GET', '/api/address'), d => {
  const on = h('input', { type: 'checkbox', className: 'switch', checked: d.on, onchange: async () => {
    await run(on, () => api('PUT', '/api/address', { on: on.checked }), on.checked ? tr('Đã bật. Tên miền đang trỏ đúng IP public.') : tr('Đã tắt tự cập nhật tên miền'));
    address(box);
  } });
  const token = h('input', { type: 'password', autocomplete: 'off', spellcheck: false, required: true, 'data-asked': '' }), save = h('button', { className: 'primary' }, tr('Thử và bật'));
  const form = h('form', { onsubmit: e => {
    e.preventDefault();
    run(save, async () => { await api('PUT', '/api/address', { on: true, token: token.value }); await address(box); }, tr('Đã bật. Tên miền đang trỏ đúng IP public.'));
  } }, h('p', {}, tr('App cần một token của Cloudflare, nơi quản lý tên miền.')), h('a', { className: 'button', href: CLOUDFLARE, target: '_blank', rel: 'noopener noreferrer' }, tr('Mở trang tạo token')),
    h('ol', { className: 'steps' }, h('li', {}, tr('Trang đã điền sẵn hai quyền Zone:Read và DNS:Edit. Nên giới hạn ở đúng tên miền của bạn.')), h('li', {}, tr('Bấm Continue to summary, rồi Create Token, và sao chép token.'))), field('Token Cloudflare', token), h('div', { className: 'row end' }, save));
  box.replaceChildren(...[h('h2', {}, icon('globe'), tr('Tên miền'), helpLink('domain')), d.possible && h('label', { className: 'line' }, h('span', {}, tr`Tự cập nhật ${d.domain} khi IP đổi`), on),
    d.on && h('dl', {}, h('dt', {}, tr('IP public hiện tại')), h('dd', {}, d.ip || tr('Chưa kiểm tra')), h('dt', {}, tr('Kiểm tra gần nhất')), h('dd', {}, d.checkedAt ? when(d.checkedAt) : tr('Chưa kiểm tra')), h('dt', {}, tr('Đổi IP gần nhất')), h('dd', {}, d.changedAt ? when(d.changedAt) : tr('Chưa đổi lần nào'))),
    d.on && d.error && h('p', { className: 'failed', role: 'alert' }, icon('triangle-alert'), h('span', {}, d.error)),
    d.https && h('dl', {}, h('dt', {}, tr('Chứng chỉ HTTPS')), h('dd', {}, d.https.until ? tr`Dùng tới ${when(d.https.until)}, tự gia hạn` : tr('Chưa có'))),
    d.https?.error && h('p', { className: 'failed', role: 'alert' }, icon('triangle-alert'), h('span', {}, d.https.error)),
    d.https?.error && h('div', { className: 'row' }, button('refresh-cw', tr('Thử lấy lại chứng chỉ'), e => run(e.currentTarget, () => api('POST', '/api/address/https'), tr('Đang thử lại. Mở lại mục này sau một phút để xem kết quả.')))),
    h('p', { className: 'muted' }, tr('Máy chủ kiểm tra mỗi 5 phút. Khi router nhận IP mới, bản ghi A của tên miền trên Cloudflare được đổi theo. Các bản ghi khác không bị đụng tới.')),
    d.possible ? h('details', {}, h('summary', {}, tr('Đổi token Cloudflare')), form) : form,
    d.token === 'app' && h('div', { className: 'row pairs' }, button('trash-2', tr('Gỡ token đã lưu'), async e => { const c = e.currentTarget; if (await confirm(d.spare ? tr('Gỡ token đã lưu ở đây? Máy chủ dùng lại token trong cấu hình của nó.') : tr('Gỡ token? Tên miền không còn tự đổi theo IP public.'), tr('Gỡ token đã lưu'))) await run(c, async () => { await api('DELETE', '/api/address'); await address(box); }, tr('Đã gỡ')); }, { className: 'plain risky' }))].filter(Boolean));
});

/** Lets Claude read how the app is doing, step by step until it has called. */
const diagnosis = box => section(box, tr('Chẩn đoán'), () => api('GET', '/api/diagnosis'), d => {
  const machine = select([['windows', 'Windows'], ['unix', tr('Mac hoặc Linux')]], /Mac|Linux/.test(navigator.userAgent) && !/Android/.test(navigator.userAgent) ? 'unix' : 'windows', () => fill(), { 'aria-label': tr('Máy tính của bạn') });
  const away = appleHint && navigator.maxTouchPoints > 0 || /Android/.test(navigator.userAgent), connected = d.on && d.usedAt > 0;
  const shell = h('strong'), open = h('p'), paste = h('p'), spare = h('div', { className: 'stack', hidden: true }), wait = h('p', { role: 'status' });
  let made; // the key, which the server tells only once and this page never shows by itself
  const fill = () => {
    const windows = machine.value === 'windows';
    shell.textContent = windows ? tr('Mở PowerShell') : tr('Mở Terminal');
    open.textContent = windows ? tr('Bấm phím Windows, gõ PowerShell rồi bấm Enter.') : tr('Trên Mac, bấm Command và phím cách, gõ Terminal rồi bấm Enter.');
    paste.textContent = windows ? tr('Bấm nút dưới đây, rồi bấm Ctrl+V và Enter trong PowerShell. Lệnh tự cài Claude Code nếu máy chưa có.') : tr('Bấm nút dưới đây, rồi dán vào Terminal và bấm Enter. Lệnh tự cài Claude Code nếu máy chưa có.');
    spare.hidden = true;
  };
  const waiting = step => {
    const failed = { install: tr('Lệnh đã chạy nhưng máy này không cài được Claude Code. Hãy cài từ trang của Claude, rồi dán lại lệnh.'), done: tr('Claude Code đã có trên máy này nhưng không kết nối được tới máy chủ. Hãy dán lại lệnh một lần. Nếu vẫn vậy, gửi cho Claude vài dòng cuối trong cửa sổ đó.') }[step];
    if (wait.dataset.step === (step ?? '')) return;
    wait.dataset.step = step ?? '';
    wait.className = failed ? 'failed' : '';
    wait.replaceChildren(...failed ? [icon('triangle-alert'), h('span', {}, failed, ' ', step === 'install' && h('a', { href: 'https://code.claude.com/docs/en/setup', target: '_blank', rel: 'noopener noreferrer' }, tr('Mở trang cài đặt')))]
      : [h('span', { className: 'loading' }, step ? tr('Lệnh đang chạy. Máy chưa có Claude Code thì cần thêm vài phút để cài.') : tr('Đang chờ lệnh chạy trên máy tính. Trang này tự báo khi xong.'))]);
  };
  const copy = button('copy', tr('Chép lệnh kết nối'), async e => {
    const c = e.currentTarget;
    if (!made && connected && !await confirm(tr('Tạo mã mới? Mã đang dùng ngừng hoạt động ngay.'), tr('Tạo mã mới'))) return;
    await run(c, async () => {
      made ??= await api('PUT', '/api/diagnosis');
      waiting();
      const command = connectCommand(machine.value, made);
      try { await navigator.clipboard.writeText(command); } catch {
        spare.replaceChildren(h('code', { className: 'command' }, command), h('p', { className: 'muted' }, tr('Lệnh có mã kết nối, đừng gửi cho người khác.')));
        spare.hidden = false;
        throw new Refused(tr('Trình duyệt không cho sao chép. Hãy chọn chữ rồi sao chép bằng tay.'));
      }
    }, tr('Đã chép. Giờ dán vào cửa sổ vừa mở.'));
  }, { className: connected ? '' : 'primary' });
  fill();
  if (d.on && !connected) waiting(d.step);
  const timer = setInterval(async () => {
    if (!wait.isConnected) return clearInterval(timer);
    if (document.hidden || !made && (connected || !d.on)) return;
    const now = await api('GET', '/api/diagnosis').catch(() => {}); // no answer now: asked again in a moment
    if (!now || !wait.isConnected) return;
    if (!now.usedAt) return waiting(now.step);
    clearInterval(timer);
    toast(tr('Claude đã kết nối'));
    diagnosis(box);
  }, 3000);
  const connect = [h('li', {}, h('div', { className: 'row between' }, shell, machine), open, h('p', { className: 'muted' }, tr('Mở trên máy tính bạn đang ngồi, không phải cửa sổ đang SSH vào máy chủ.'))),
    h('li', {}, h('strong', {}, tr('Dán lệnh kết nối')), paste, h('div', {}, copy), spare, wait)];
  const ask = tag => h(tag, { className: tag === 'div' ? 'stack' : '' }, h('strong', {}, tr('Hỏi Claude')), h('p', {}, connected ? tr('Bấm nút dưới đây, rồi dán vào PowerShell hoặc Terminal và bấm Enter.') : tr('Khi trang này báo đã kết nối, bấm nút dưới đây, dán vào cùng cửa sổ đó và bấm Enter.')),
    h('p', { className: 'muted' }, tr('Lần đầu, Claude Code mở trình duyệt để bạn đăng nhập tài khoản Claude.')),
    h('div', {}, copyButton(tr('Chép câu hỏi mẫu'), () => askCommand(machine.value, tr('Dùng buddy-vision để tìm lỗi và chỗ chậm nhất trong app đang chạy, rồi đề xuất cách sửa, việc quan trọng trước. Code ở https://github.com/luongminhphu/buddy-vision, nhánh main. Chưa sửa gì khi tôi chưa đồng ý.')), { className: connected ? 'primary' : '', told: tr('câu hỏi mẫu') })));
  const trouble = h('details', {}, h('summary', {}, tr('Không thấy báo đã kết nối?')), h('ul', { className: 'steps' },
    h('li', {}, tr('Cửa sổ phải là của máy tính này. Nếu dòng chữ đầu là tên máy chủ, hãy mở cửa sổ mới.')),
    h('li', {}, tr('Nếu có chữ đỏ về cài đặt, đóng cửa sổ, mở lại rồi dán lần nữa.')),
    h('li', {}, tr('Nếu có chữ 401, bấm Chép lệnh kết nối lần nữa rồi dán lại.'))));
  const off = button('', tr('Tắt kết nối'), async e => {
    const c = e.currentTarget;
    if (await confirm(tr('Tắt kết nối? Mã đang dùng ngừng hoạt động ngay.'), tr('Tắt'))) await run(c, async () => { await api('DELETE', '/api/diagnosis'); await diagnosis(box); }, tr('Đã tắt kết nối Claude'));
  });
  box.replaceChildren(...[h('h2', {}, tr('Chẩn đoán'), helpLink('diagnosis')),
    connected ? h('p', { className: 'linked', role: 'status' }, icon('check'), h('span', {}, h('strong', {}, tr('Đã kết nối')), h('small', {}, tr`Claude đọc lần cuối ${when(d.usedAt)}. Mã hết hạn ${when(d.expiresAt)}.`)))
      : h('p', { className: 'muted' }, d.createdAt && !d.on ? tr('Mã đã hết hạn. Làm lại hai bước đầu để kết nối tiếp.') : tr('Claude Code trên máy tính của bạn đọc số liệu của app đang chạy để tìm lỗi và chỗ chậm, rồi giúp bạn sửa code. Claude chỉ đọc, không đổi được gì.')),
    away && h('p', { className: 'failed' }, icon('triangle-alert'), h('span', {}, tr('Hãy mở trang này trên máy tính sẽ dùng Claude. Điện thoại không chạy được Claude Code.'))),
    ...connected ? [ask('div'), h('details', {}, h('summary', {}, tr('Kết nối lại hoặc đổi máy tính')), h('ol', { className: 'guide' }, connect), trouble)] : [h('ol', { className: 'guide' }, connect, ask('li')), trouble],
    h('details', {}, h('summary', {}, tr('Claude đọc được gì')), h('p', {}, h('strong', {}, tr('Claude đọc được:')), ' ', tr('Lỗi, tốc độ xử lý, dung lượng và tốc độ cơ sở dữ liệu, tình trạng, hãng và firmware của camera.')),
      h('p', {}, h('strong', {}, tr('Không gửi đi:')), ' ', tr('Hình, video, mật khẩu, API key, tên người, tên camera, địa chỉ, câu hỏi cho Trợ lý nhà và ai đã xem gì.')),
      h('p', { className: 'muted' }, tr('Mã dùng được 30 ngày. Mỗi lần Claude đọc đều hiện trong Hoạt động.'))),
    d.on && h('div', { className: 'row end' }, off)].filter(Boolean));
});

/** Claude Code on Windows, in $c. Not the Claude app, whose claude.exe has the same name and often comes first; and the .exe or .cmd,
    because Windows may forbid the .ps1 that npm puts beside them. */
const FIND_CLAUDE = '$env:Path = "$env:USERPROFILE\\.local\\bin;$env:Path"; $c = (Get-Command claude.exe, claude.cmd -All -ErrorAction SilentlyContinue | Where-Object { $_.Source -notmatch "WindowsApps|AnthropicClaude" } | Select-Object -First 1).Source';

/** One line that installs Claude Code where it is missing, replaces an older key and calls the server once, so that this page sees it. */
function connectCommand(machine, { url, key }) {
  const add = `mcp add --transport http --scope user buddy-vision ${url} --header "Authorization: Bearer ${key}"`;
  const step = (curl, name) => `${curl} -s -m 10 -H "Authorization: Bearer ${key}" -d ${name} ${url}/step`; // tells this page how far it came
  if (machine === 'unix') return `export PATH="$HOME/.local/bin:$PATH"; ${step('curl', 'started')}; command -v claude >/dev/null || curl -fsSL https://claude.ai/install.sh | bash; if command -v claude >/dev/null; then claude mcp remove --scope user buddy-vision >/dev/null 2>&1; claude ${add} && claude mcp get buddy-vision; ${step('curl', 'done')}; else ${step('curl', 'install')}; fi`;
  return `${step('curl.exe', 'started')}; ${FIND_CLAUDE}; if (!$c) { powershell -NoProfile -ExecutionPolicy Bypass -Command "irm https://claude.ai/install.ps1 | iex"; ${FIND_CLAUDE} }; if ($c) { & $c mcp remove --scope user buddy-vision *> $null; & $c ${add}; & $c mcp get buddy-vision; ${step('curl.exe', 'done')} } else { ${step('curl.exe', 'install')} }`;
}

/** The sample question. The window may be a new one, which doesn't know yet where Claude Code is. */
const askCommand = (machine, question) => machine === 'unix' ? `export PATH="$HOME/.local/bin:$PATH"; claude "${question}"` : `${FIND_CLAUDE}; & $c "${question}"`;

/** What each camera runs, and how to update it. Every update is confirmed here by an admin, one camera at a time. */
/* ---------- the server itself ---------- */

/** What proves who is there before all data leaves or is replaced. Without a code the server wants a recent sign-in. */
const codeField = () => h('input', { type: 'text', inputMode: 'numeric', autocomplete: 'one-time-code', pattern: '[0-9 ]{6,7}', required: true, 'data-asked': '' });
const size = bytes => (bytes < 1e5 ? `${figure(Math.max(1, bytes / 1e3), 0)} KB` : volume(bytes));

/** The page can't work while the server starts anew, so it waits and loads again. */
function comeBack(title, why) {
  const box = dialog(title, h('div', { className: 'stack', role: 'status' }, h('p', {}, why), h('p', { className: 'loading' }, tr('Đang chờ máy chủ. Trang sẽ tự tải lại.'))));
  box.oncancel = e => e.preventDefault();
  box.querySelector('header button').remove();
  const look = async () => {
    try { if ((await fetch('/api/info', { cache: 'no-store' })).ok) return location.reload(); } catch { /* still starting */ }
    setTimeout(look, 2000);
  };
  setTimeout(look, 5000);
}

const KINDS_OF_BACKUP = { night: tr('Sao lưu'), undo: tr('Trước khi khôi phục hoặc cập nhật') };

const HOW_OFTEN = [[-1, tr('Hằng ngày')], [1, tr('Thứ hai hằng tuần')], [2, tr('Thứ ba hằng tuần')], [3, tr('Thứ tư hằng tuần')], [4, tr('Thứ năm hằng tuần')], [5, tr('Thứ sáu hằng tuần')], [6, tr('Thứ bảy hằng tuần')], [0, tr('Chủ nhật hằng tuần')]];
const oclock = hour => `${String(hour).padStart(2, '0')}:00`;
/** When the server backs up by itself, and how many of those it keeps. */
function backupPlan(d, saved) {
  const next = { ...d.plan }, warn = h('p', { className: 'info', hidden: true, role: 'status' }), save = h('button', { className: 'primary' }, tr('Lưu'));
  const gone = () => Math.max(0, d.backups.filter(b => b.kind === 'night').length - next.keep);
  const set = key => v => { next[key] = +v; warn.hidden = !gone(); warn.textContent = tr`Khi lưu, ${gone()} bản cũ nhất trên máy chủ sẽ bị xoá.`; };
  const on = h('input', { type: 'checkbox', className: 'switch', checked: next.on, onchange: () => { next.on = on.checked; } });
  return h('details', {}, h('summary', {}, tr('Đổi lịch và số bản giữ lại')), h('form', { onsubmit: async e => {
    e.preventDefault();
    const n = gone();
    if (n && !await confirm(tr`Xoá ${n} bản sao lưu cũ nhất?`, tr('Xoá và lưu'), tr`Máy chủ chỉ còn giữ ${next.keep} bản gần nhất. Các bản bị xoá không lấy lại được.`, true)) return;
    run(save, async () => { await api('PUT', '/api/backups/plan', { ...next, remove: n }); await saved(); }, tr('Đã lưu'));
  } }, h('label', { className: 'line' }, h('span', {}, tr('Tự sao lưu')), on),
    h('div', { className: 'pair' },
      field(tr('Bao lâu một lần'), select(HOW_OFTEN, String(next.weekday), set('weekday'))),
      field(tr('Lúc mấy giờ'), select(Array.from({ length: 24 }, (_, i) => [i, oclock(i)]), String(next.hour), set('hour')), tr('Theo giờ của máy chủ.')),
      field(tr('Giữ lại bao nhiêu bản'), select([...new Set([3, 7, 14, 30, 60, 90, next.keep])].sort((a, b) => a - b).map(n => [n, tr`${n} bản gần nhất`]), String(next.keep), set('keep')), tr('Tính cả bản do bạn bấm Sao lưu ngay.'))),
    warn, h('div', { className: 'row end' }, save)));
}

const backups = box => section(box, tr('Bản sao lưu trên máy chủ'), () => api('GET', '/api/backups'), d => {
  const back = b => {
    const code = d.askCode && codeField(), sure = h('input', { type: 'checkbox', required: true }), go = h('button', { className: 'danger' }, tr('Khôi phục'));
    const el = dialog(tr`Quay về ${when(b.at)}?`, h('form', { className: 'stack', onsubmit: e => {
      e.preventDefault();
      run(go, async () => { await api('POST', `/api/backups/saved/${encodeURIComponent(b.name)}/restore`, { code: code ? code.value : '' }); el.close(); restored(); });
    } }, whatIsLost(), code && field(tr('Mã 6 số trong ứng dụng xác thực'), code), agree(sure), h('div', { className: 'row end' }, button('', tr('Huỷ'), () => el.close()), go)));
  };
  const rows = list => h('ul', { className: 'people' }, list.map(b => h('li', {}, icon('hard-drive'), h('div', {}, h('strong', {}, sentence(when(b.at))), h('small', {}, `${KINDS_OF_BACKUP[b.kind]}, ${size(b.size)}`)),
    button('rotate-ccw', tr('Khôi phục'), () => back(b), { 'aria-label': tr`Khôi phục bản ${when(b.at)}` }))));
  box.replaceChildren(...[h('h2', {}, tr('Bản sao lưu trên máy chủ'), helpLink('backup')),
    d.possible ? h('p', { className: 'muted' }, d.plan.on ? tr`Tự sao lưu: ${HOW_OFTEN.find(([v]) => v === d.plan.weekday)[1]}, ${oclock(d.plan.hour)}. Giữ ${d.plan.keep} bản gần nhất.` : tr('Tự sao lưu đang tắt. Máy chủ chỉ sao lưu khi bạn bấm, và trước mỗi lần cập nhật hoặc khôi phục.')) : h('p', { className: 'info' }, tr('Máy chủ này chưa có chỗ để tự sao lưu. Hãy tải một bản về máy ở dưới.')),
    d.failed && h('p', { className: 'failed', role: 'alert' }, icon('triangle-alert'), h('span', {}, tr('Lần tự sao lưu gần nhất không xong. Có thể ổ đĩa của máy chủ đã đầy.'))),
    d.possible && !d.backups.length && h('p', { className: 'muted' }, tr('Chưa có bản nào.')),
    d.backups.length > 0 && rows(d.backups.slice(0, 7)),
    d.backups.length > 7 && h('details', {}, h('summary', {}, tr`Các bản cũ hơn (${d.backups.length - 7})`), rows(d.backups.slice(7))),
    d.possible && h('div', { className: 'row end pairs' }, button('', tr('Sao lưu ngay'), e => run(e.currentTarget, async () => { await api('POST', '/api/backups'); await backups(box); }, tr('Đã sao lưu')), { className: d.failed ? 'primary' : '' })),
    d.possible && backupPlan(d, () => backups(box))].filter(Boolean));
});
const sentence = text => text[0].toUpperCase() + text.slice(1);
const whatIsLost = () => h('p', {}, tr('Camera, người dùng, khu vực, bản đồ và mọi cài đặt hiện tại được thay bằng dữ liệu trong bản sao lưu. Ảnh của các sự kiện cũ và số liệu giám sát sẽ mất. Máy chủ khởi động lại, camera mất hình khoảng một phút và mọi người phải đăng nhập lại.'));
const agree = sure => h('label', { className: 'line sure' }, h('span', {}, tr('Tôi đồng ý thay toàn bộ dữ liệu hiện tại')), sure);
const restored = () => comeBack(tr('Đã khôi phục'), tr('Máy chủ đang khởi động lại với dữ liệu trong bản sao lưu. Sau đó hãy đăng nhập lại.'));

const takeBackup = box => section(box, tr('File sao lưu'), () => api('GET', '/api/backups'), d => {
  const password = () => h('input', { type: 'password', autocomplete: 'new-password', required: true, minLength: 10 });
  const mine = password(), again = password(), code = d.askCode && codeField(), get = h('button', { className: 'primary' }, tr('Tải bản sao lưu'));
  const down = h('form', { onsubmit: e => {
    e.preventDefault();
    run(get, async () => {
      if (mine.value !== again.value) { again.dataset.asked = ''; delete mine.dataset.asked; throw new Refused(tr('Hai mật khẩu chưa giống nhau.')); }
      const file = await (await api('POST', '/api/backups/download', { password: mine.value, code: code ? code.value : '' })).blob();
      const link = h('a', { href: URL.createObjectURL(file), download: `buddy-vision-${new Date().toLocaleDateString('sv')}.bvbackup` });
      document.body.append(link);
      link.click();
      link.remove();
      setTimeout(() => URL.revokeObjectURL(link.href), 60_000);
      e.target.reset();
    }, tr('Đã tải bản sao lưu'));
  } }, h('div', { className: 'pair' }, field(tr('Đặt mật khẩu cho file'), mine, tr('Ít nhất 10 ký tự. Quên mật khẩu này thì không mở lại được file.')), field(tr('Nhập lại mật khẩu'), again), code && field(tr('Mã 6 số trong ứng dụng xác thực'), code)), h('div', { className: 'row end' }, get));
  const pick = h('input', { type: 'file', required: true, accept: '.bvbackup' }), open = h('input', { type: 'password', autocomplete: 'off', required: true }), code2 = d.askCode && codeField(), sure = h('input', { type: 'checkbox', required: true }), go = h('button', { className: 'danger' }, tr('Khôi phục từ file'));
  const up = h('form', { onsubmit: e => {
    e.preventDefault();
    run(go, async () => {
      const form = new FormData(); // the server reads it in this order
      form.append('code', code2 ? code2.value : '');
      form.append('password', open.value);
      form.append('file', pick.files[0]);
      await api('POST', '/api/backups/restore', form);
      restored();
    });
  } }, h('div', { className: 'pair' }, field(tr('File sao lưu'), pick), field(tr('Mật khẩu của file'), open), code2 && field(tr('Mã 6 số trong ứng dụng xác thực'), code2)), whatIsLost(), agree(sure), h('div', { className: 'row end' }, go));
  box.replaceChildren(h('h2', {}, tr('File sao lưu')), h('p', { className: 'muted' }, tr('Bản trên máy chủ mất theo khi ổ đĩa hỏng. Nếu không dùng cloud, hãy tải một bản về máy khác sau mỗi lần thay đổi lớn. File dùng được cả khi chuyển sang máy chủ mới.')),
    h('details', {}, h('summary', {}, tr('Tải bản sao lưu về máy')), down), h('details', {}, h('summary', {}, tr('Khôi phục từ file')), up));
});

/** Where to create what each storage asks for. */
const CLOUDS = {
  google: { sign: 'cloud', about: tr('15 GB miễn phí. Bản sao nằm trong thư mục Buddy Vision.') },
  onedrive: { sign: 'cloud', about: tr('5 GB miễn phí. Bản sao nằm trong thư mục Apps.') },
  s3: { sign: 'server', about: 'Cloudflare R2, Backblaze B2, Amazon S3, Wasabi' },
};
const outside = (name, href, text) => h('a', { className: 'button', href, target: '_blank', rel: 'noopener noreferrer' }, icon(name), h('span', {}, text));
/** Google's own pages for the project that a client ID belongs to. */
const googlePage = (path, clientId) => `https://console.cloud.google.com/${path}${/^\d+-/.test(clientId) ? `?project=${parseInt(clientId, 10)}` : ''}`;
const driveSwitch = clientId => outside('globe', googlePage('apis/library/drive.googleapis.com', clientId), tr('Bật Google Drive API'));

const clouds = box => section(box, tr('Bản sao lưu trên cloud'), () => api('GET', '/api/backups/clouds'), d => {
  const reload = () => clouds(box), connected = d.clouds.filter(c => c.connected);
  const code = () => d.askCode && codeField(), codeRow = input => input && field(tr('Mã 6 số trong ứng dụng xác thực'), input);
  const plain = (value = '', more) => h('input', { type: 'text', value, required: true, autocomplete: 'off', spellcheck: false, ...more });
  const hidden = (known, required = !known) => h('input', { type: 'password', autocomplete: 'off', required, placeholder: known ? '••••••••' : '' });

  const connect = c => {
    const digits = code(), go = h('button', { className: 'primary' }, c.kind === 's3' ? tr('Thử và lưu') : tr`Mở ${c.name} để cho phép`), body = h('div', { className: 'stack' });
    let read;
    const own = (known, id, secret) => h('div', { className: 'pair' }, field('Client ID', id), field('Client secret', secret, known && tr('Để trống nếu không đổi.')));
    const address = () => [h('p', {}, tr('Địa chỉ cần dán vào trang đó (redirect URI):')), h('div', { className: 'row between copied' }, h('code', {}, c.redirect), copySign(tr('Sao chép địa chỉ'), c.redirect))];
    const steps = list => h('ol', { className: 'steps' }, list.map(x => h('li', {}, x)));
    const forms = {
      google() {
        if (c.ready) {
          read = () => ({});
          return [h('p', {}, tr('Buddy Vision chỉ thấy những file do chính nó tạo, không đọc được file khác trong Drive của bạn.')),
            steps([tr('Lần đầu, bấm nút dưới đây rồi bấm Enable ở trang của Google.'), tr('Ở trang Audience, nếu thấy Testing thì bấm Publish app. Nếu không, Google ngắt kết nối sau 7 ngày.')]),
            h('div', { className: 'row pairs' }, driveSwitch(c.clientId), outside('globe', googlePage('auth/audience', c.clientId), tr('Mở trang Audience')))];
        }
        const id = plain(c.clientId), secret = hidden(c.connected);
        read = () => ({ clientId: id.value, secret: secret.value });
        return [...address(), h('div', { className: 'row pairs' }, outside('globe', PROVIDERS.google.page, PROVIDERS.google.open), driveSwitch(c.clientId)),
          steps([...PROVIDERS.google.steps, tr('Bấm Bật Google Drive API rồi bấm Enable.'), tr('Ở trang Audience, nếu thấy Testing thì bấm Publish app. Nếu không, Google ngắt kết nối sau 7 ngày.')]), own(c.connected, id, secret)];
      },
      onedrive() {
        let personal = c.connected ? c.personal : !c.ready;
        const id = plain(c.personal ? c.clientId : ''), secret = hidden(c.connected && c.personal), part = h('div', { className: 'stack' });
        const draw = () => part.replaceChildren(...(personal ? [...address(), h('div', { className: 'row pairs' }, outside('globe', PROVIDERS.entra.page, PROVIDERS.entra.open)),
          steps([tr('Bấm New registration. Ở Supported account types, chọn Personal Microsoft accounts.'), tr('Ở Redirect URI, chọn Web rồi dán địa chỉ ở trên.'), tr('Ở trang Overview, sao chép Application (client) ID vào đây.'), tr('Vào Certificates & secrets, bấm New client secret, rồi sao chép cột Value.')]), own(c.connected && c.personal, id, secret)]
          : c.ready ? [h('p', {}, tr('Dùng chung cài đặt với Đăng nhập Microsoft. Microsoft có thể hỏi quản trị viên của công ty.'))]
          : [h('p', { className: 'info' }, tr('Hãy thiết lập Đăng nhập Microsoft trước, rồi quay lại đây.')), h('div', { className: 'row' }, h('a', { className: 'button', href: '#/settings/signin', onclick: () => el.close() }, tr('Mở Đăng nhập Microsoft')))]));
        draw();
        read = () => (personal ? { personal, clientId: id.value, secret: secret.value } : { personal });
        return [h('p', {}, tr('Buddy Vision chỉ dùng thư mục riêng của nó, không đọc được file khác trong OneDrive của bạn.')),
          field(tr('Loại tài khoản'), select([['me', tr('Cá nhân (Outlook, Hotmail)')], ['work', tr('Công ty, trường học')]], personal ? 'me' : 'work', v => { personal = v === 'me'; draw(); })), part];
      },
      s3() {
        const at = plain(c.address, { type: 'url', placeholder: 'https://….r2.cloudflarestorage.com/ten-bucket' }), bucket = plain(c.bucket, { required: false }), id = plain(c.clientId), secret = hidden(c.connected);
        read = () => ({ address: at.value, bucket: bucket.value, clientId: id.value, secret: secret.value });
        return [steps([tr('Tạo một bucket riêng, không công khai, ở nơi bạn chọn.'), tr('Tạo một khoá (API token) có quyền đọc, ghi và xoá trong bucket đó.'), tr('Sao chép địa chỉ S3 và khoá vào đây.')]),
          h('div', { className: 'row pairs' }, outside('globe', 'https://dash.cloudflare.com/?to=/:account/r2/overview', tr('Mở Cloudflare R2')), outside('globe', 'https://secure.backblaze.com/b2_buckets.htm', tr('Mở Backblaze B2'))),
          field(tr('Địa chỉ S3 (endpoint)'), at), h('div', { className: 'pair three' }, field(tr('Tên bucket'), bucket, tr('Để trống nếu địa chỉ đã có.')), field('Access key', id), field('Secret key', secret, c.connected && tr('Để trống nếu không đổi.')))];
      },
    };
    body.append(...forms[c.kind]().filter(Boolean));
    const el = dialog(tr`Kết nối ${c.name}`, h('form', { className: 'stack', onsubmit: e => {
      e.preventDefault();
      run(go, async () => {
        const got = await api('POST', `/api/backups/clouds/${c.kind}/connect`, { ...read(), code: digits ? digits.value : '' });
        el.close();
        if (c.kind !== 's3') location.href = `${got.url}&web`;
        else { toast(tr`Đã kết nối ${c.name}`); await reload(); }
      });
    } }, body, codeRow(digits), h('div', { className: 'row end' }, button('', tr('Huỷ'), () => el.close()), go)));
  };

  const send = () => api('POST', '/api/backups/clouds');
  const secretForm = () => {
    const fresh = () => h('input', { type: 'password', autocomplete: 'new-password', required: true, minLength: 10 });
    const one = fresh(), two = fresh(), digits = code(), save = h('button', { className: 'primary' }, d.password ? tr('Đổi mật khẩu') : tr('Lưu và gửi bản đầu tiên'));
    return h('form', { onsubmit: e => {
      e.preventDefault();
      run(save, async () => {
        if (one.value !== two.value) { two.dataset.asked = ''; throw new Refused(tr('Hai mật khẩu chưa giống nhau.')); }
        delete two.dataset.asked;
        await api('PUT', '/api/backups/clouds/password', { password: one.value, code: digits ? digits.value : '' });
        try { if (!d.password) await send(); } finally { await reload(); }
      }, tr('Đã lưu mật khẩu'));
    } }, h('p', { className: 'info' }, tr('Ghi mật khẩu này ra giấy hoặc lưu trong trình quản lý mật khẩu. Khi máy chủ hỏng, đây là thứ duy nhất mở được bản sao lưu.'), ' ', d.password && tr('Các bản đã gửi vẫn dùng mật khẩu cũ.')),
      h('div', { className: 'pair' }, field(tr('Mật khẩu cho bản sao trên cloud'), one, tr('Ít nhất 10 ký tự.')), field(tr('Nhập lại mật khẩu'), two), codeRow(digits)), h('div', { className: 'row end' }, save));
  };

  const take = async c => {
    const list = h('div', { className: 'stack' }, h('p', { className: 'loading' }, tr('Đang tải'))), el = dialog(tr`Bản sao trên ${c.name}`, list);
    const show = async () => {
      let files;
      try { files = await api('GET', `/api/backups/clouds/${c.kind}/files`); } catch (error) {
        if (!(error instanceof Refused)) throw error;
        return list.replaceChildren(h('p', { className: 'failed', role: 'alert' }, icon('triangle-alert'), h('span', {}, error.message)), again(show));
      }
      list.replaceChildren(files.length ? h('ul', { className: 'people' }, files.map(f => h('li', {}, icon('cloud'), h('div', {}, h('strong', {}, sentence(when(f.at))), h('small', {}, [size(f.size), !f.mine && tr`từ máy chủ ${f.home}`].filter(Boolean).join(', '))),
        button('rotate-ccw', tr('Khôi phục'), () => { el.close(); back(c, f); }, { 'aria-label': tr`Khôi phục bản ${when(f.at)}` })))) : h('p', { className: 'muted' }, tr('Chưa có bản nào.')));
    };
    await show();
  };
  const back = (c, f) => {
    const key = hidden(d.password), digits = code(), sure = h('input', { type: 'checkbox', required: true }), go = h('button', { className: 'danger' }, tr('Khôi phục'));
    const el = dialog(tr`Quay về ${when(f.at)}?`, h('form', { className: 'stack', onsubmit: e => {
      e.preventDefault();
      run(go, async () => { await api('POST', `/api/backups/clouds/${c.kind}/restore`, { file: f.id, password: key.value, code: digits ? digits.value : '' }); el.close(); restored(); });
    } }, whatIsLost(), field(tr('Mật khẩu của bản sao'), key, d.password && tr('Để trống nếu bản này dùng mật khẩu hiện tại.')), codeRow(digits), agree(sure), h('div', { className: 'row end' }, button('', tr('Huỷ'), () => el.close()), go)));
  };

  const state = c => (!c.connected ? CLOUDS[c.kind].about : [c.account, c.sentAt ? tr`Đã gửi ${when(c.sentAt)}` : tr('Chưa gửi bản nào')].filter(Boolean).join('. '));
  const row = c => h('li', {}, icon(CLOUDS[c.kind].sign), h('div', {}, h('strong', {}, c.name), h('small', {}, state(c)),
    c.fault && h('small', { className: 'failed', role: 'alert' }, c.reason), c.fault === 'api' && h('div', { className: 'row' }, driveSwitch(c.clientId))),
    h('div', { className: 'row wrap' }, c.connected && button('rotate-ccw', tr('Khôi phục'), () => take(c), { 'aria-label': tr`Khôi phục từ ${c.name}` }),
      button(c.connected ? 'refresh-cw' : 'plug', c.connected ? tr('Kết nối lại') : tr('Kết nối ngay'), () => connect(c), { 'aria-label': c.connected ? tr`Kết nối lại ${c.name}` : tr`Kết nối ${c.name}`, className: ['signin', 'secret', 'refused', 'bucket'].includes(c.fault) ? 'primary' : '' }),
      c.connected && button('trash-2', tr('Ngắt'), async e => {
        const by = e.currentTarget;
        if (await confirm(tr`Ngắt ${c.name}?`, tr('Ngắt'), tr('Máy chủ không gửi bản mới lên đó nữa. Các bản đã gửi vẫn còn nguyên.'))) await run(by, async () => { await api('DELETE', `/api/backups/clouds/${c.kind}`); await reload(); }, tr('Đã ngắt'));
      }, { className: 'plain risky', 'aria-label': tr`Ngắt ${c.name}` })));

  box.replaceChildren(...[h('h2', {}, tr('Bản sao lưu trên cloud'), helpLink('cloud')),
    h('p', { className: 'muted' }, tr('Theo lịch sao lưu ở trên, máy chủ gửi thêm một bản đã mã hoá lên đây và giữ cùng số bản. Máy chủ hỏng hẳn thì lấy lại từ đây.')),
    connected.length > 0 && !d.plan.on && h('p', { className: 'info' }, tr('Tự sao lưu đang tắt, nên cloud chỉ nhận bản mới khi bạn bấm gửi.')),
    h('ul', { className: 'people roomy' }, d.clouds.map(row)),
    connected.length > 0 && !d.password && [h('h3', {}, tr('Bước cuối: đặt mật khẩu')), h('p', { className: 'muted' }, tr('Đang chuyển sang máy chủ mới? Hãy bấm Khôi phục ở trên trước, chưa cần đặt mật khẩu.')), secretForm()],
    connected.length > 0 && d.password && h('div', { className: 'row end pairs' }, button('upload', tr('Gửi lên cloud ngay'), e => run(e.currentTarget, async () => { try { await send(); } finally { await reload(); } }))),
    d.password && h('details', {}, h('summary', {}, tr('Đổi mật khẩu của bản sao trên cloud')), secretForm())].flat().filter(Boolean));
  if (new URLSearchParams(location.search).get('saved') === 'cloud') {
    history.replaceState(null, '', `/${location.hash}`);
    toast(d.password ? tr('Đã kết nối.') : tr('Đã kết nối. Còn một bước: đặt mật khẩu.'));
  }
});

const newVersion = u => u?.installed && u.changes.length > 0;

/** The notes of one version, folded under its number. */
const release = (r, open) => h('details', { className: 'release', open }, h('summary', {}, h('strong', {}, r.version), h('span', {}, r.title), h('small', {}, new Date(r.date * 1000).toLocaleDateString(locale, { day: 'numeric', month: 'numeric', year: 'numeric' }))),
  h('div', { className: 'stack' }, [[tr('Mới'), r.new], [tr('Cải thiện'), r.better], [tr('Đã sửa'), r.fixed]].filter(([, list]) => list.length).map(([title, list]) => h('div', {}, h('h4', {}, title), h('ul', { className: 'steps' }, list.map(x => h('li', {}, x)))))));

/** How far an update is, one stretch for each thing the server does. It is built once and then changed, so that it moves smoothly. */
function updateProgress(title) {
  const names = [['hard-drive', tr('Sao lưu')], ['file-down', tr('Tải bản mới')], ['refresh-cw', tr('Khởi động lại')]];
  const says = { saving: tr('Đang sao lưu dữ liệu hiện tại. Camera vẫn chạy.'), asked: tr('Đang gọi bộ cập nhật. Camera vẫn chạy.'), fetching: tr('Đang tải bản mới. Camera vẫn chạy.'),
    building: tr('Chưa có bản dựng sẵn nên máy chủ tự dựng, có thể mất hơn một giờ. Camera vẫn chạy.'), trying: tr('Đang thử bản mới trên Hub phụ. Camera vẫn chạy.'), restarting: tr('Đang chuyển sang bản mới. Camera mất hình khoảng một phút.'), done: tr('Đã xong. Đang mở bản mới.') };
  const at = { saving: 0, asked: 1, fetching: 1, building: 1, trying: 2, restarting: 2, done: 3 };
  const say = h('p', { role: 'status' }), percent = h('output', { 'aria-hidden': 'true' }), stages = names.map(([name, text]) => h('li', {}, h('i', {}, h('b')), h('span', {}, icon(name), icon('check'), h('span', {}, text))));
  const calm = h('p', { className: 'muted' }, tr('Có thể đóng trang này. Máy chủ vẫn làm tiếp.'));
  const bar = h('ol', { className: 'stages', role: 'progressbar', 'aria-label': title }, stages);
  const el = h('div', { className: 'upgrading' }, h('div', { className: 'row between' }, h('strong', {}, title), percent), bar, say, calm);
  return { el, show(u, silence) {
    const here = at[u.phase], known = u.phase === 'fetching' && u.progress > 0;
    stages.forEach((li, i) => {
      li.className = i < here ? 'done' : i > here ? '' : known ? 'here known' : 'here';
      li.querySelector('b').style.width = known && i === here ? `${u.progress}%` : '';
    });
    stages[1].querySelector('span > span').textContent = u.phase === 'building' ? tr('Dựng bản mới') : names[1][1];
    calm.hidden = here > 2;
    percent.textContent = known ? `${u.progress}%` : '';
    bar.setAttribute('aria-valuetext', here > 2 ? tr('Đã xong') : tr`Bước ${here + 1} trên 3: ${stages[here].textContent.trim()}` + (known ? `, ${u.progress}%` : ''));
    const text = silence > 300 ? tr('Máy chủ chưa trả lời đã hơn 5 phút. Hãy xem máy chủ có điện và có mạng không. Trang vẫn tự thử lại.') : silence && u.phase !== 'restarting' ? tr('Chưa liên lạc được với máy chủ. Có thể máy chủ đang khởi động lại. Trang tự nối lại.') : says[u.phase];
    if (say.textContent !== text) say.textContent = text;
  } };
}

function updates() {
  const el = h('section', { className: 'card' });
  const SHOWN = 5; // versions, before the older ones are folded
  const STALE = 300; // seconds, after which an open page looks for a new version by itself
  let seen, waiting = 0; // the answer to "look now" is newer than this
  let progress, sending, lost = 0, ended; // lost: since when the server is silent; ended: when the update before this one did
  const COMMAND = 'cd ~/buddy-vision/deploy/docker && git pull origin main && sh updater.sh install';
  const running = u => ['saving', 'asked', 'fetching', 'building', 'trying', 'restarting'].includes(u.phase);
  const install = why => h('div', { className: 'stack' }, h('p', {}, why), h('ol', { className: 'steps' }, h('li', {}, tr('Đăng nhập vào máy chủ như lúc cài đặt.')), h('li', {}, tr('Dán lệnh dưới đây. Máy hỏi mật khẩu của tài khoản máy chủ một lần.'))),
    h('code', { className: 'command' }, COMMAND), h('div', {}, copyButton(tr('Sao chép lệnh'), COMMAND)), h('p', { className: 'muted' }, tr('Nếu code nằm ở thư mục khác, hãy đổi phần đầu của lệnh.')));
  const go = async () => {
    if (!await confirm(seen.next && seen.next !== seen.version ? tr`Cập nhật lên phiên bản ${seen.next}?` : tr('Cập nhật Buddy Vision?'), tr('Cập nhật'), tr('Việc này thường mất vài phút. Camera vẫn chạy trong lúc chuẩn bị, rồi mất hình khoảng một phút. Dữ liệu được sao lưu trước, và máy chủ tự quay lại bản cũ nếu bản mới không chạy.'))) return;
    let refusal;
    sending = true;
    draw(seen = { ...seen, phase: 'saving' }); // at once: the backup alone may take a minute
    try { await api('POST', '/api/update'); } catch (error) { if (!(error instanceof Refused)) throw error; refusal = error; } finally { sending = false; }
    await follow();
    if (refusal && !refusal.offline && seen.phase !== 'failed') toast(refusal.message, true); // without a connection the server may be at it all the same
  };
  const look = async () => { await api('POST', '/api/update/check'); waiting = now() - 5; await load(); };
  const lookAgain = () => {
    if (waiting || !seen.installed || seen.silent || running(seen) || now() - seen.checkedAt < STALE) return;
    waiting = now() - 5; // also when asking fails, so that it is not asked again at once
    draw(seen);
    look().catch(() => {});
  };
  const draw = u => {
    state.update = u;
    const fresh = newVersion(u), busy = running(u), looking = waiting && u.checkedAt < waiting, updated = u.phase === 'done' && !fresh && now() - u.at < 86400;
    if (!busy) progress = undefined;
    else progress ??= updateProgress(u.next && (u.next !== u.version || u.phase === 'restarting') ? tr`Đang cập nhật lên phiên bản ${u.next}` : tr('Đang cập nhật Buddy Vision'));
    progress?.show(u, lost && now() - lost);
    refresh(el, busy ? ['busy', u.version, u.news.length] : [u, looking], () => [h('div', { className: 'row between' }, h('h2', {}, tr('Phiên bản'), helpLink('update')), u.installed && !busy && button('refresh-cw', tr('Kiểm tra ngay'), e => run(e.currentTarget, look), { 'aria-busy': looking ? 'true' : undefined })),
      !busy && h('dl', {}, h('dt', {}, tr('Đang dùng')), h('dd', {}, h('strong', {}, u.version)),
        fresh && [h('dt', {}, tr('Bản mới')), h('dd', {}, !u.next ? tr`Bản ${when(u.latest)}` : u.next === u.version ? tr`Bản dựng lại của ${u.next}` : h('strong', {}, u.next))],
        u.installed && [h('dt', {}, tr('Kiểm tra gần nhất')), h('dd', {}, when(u.checkedAt))]),
      !u.possible ? h('p', { className: 'muted' }, tr('Máy chủ này chạy trong Kubernetes, nên được cập nhật ở đó.'))
        : !u.installed ? install(tr('Máy chủ chưa có bộ cập nhật. Chỉ cần cài một lần, sau đó mọi bản mới đều cập nhật bằng một nút ở đây.'))
        : [progress?.el,
          u.phase === 'failed' && h('div', { className: 'outcome bad', role: 'alert' }, icon('triangle-alert'), h('div', {}, h('strong', {}, tr`Lần cập nhật ${when(u.at)} không xong.`), h('p', {}, u.reason))),
          updated && h('div', { className: 'outcome', role: 'status' }, icon('check'), h('div', {}, h('strong', {}, tr`Đã cập nhật lên phiên bản ${u.version}`), h('p', {}, tr`Xong ${when(u.at)}. Máy chủ đã tự kiểm tra, bản mới chạy tốt.`))),
          u.silent && install(tr('Bộ cập nhật trên máy chủ đã ngừng trả lời. Hãy cài lại.')),
          !busy && (fresh ? h('div', { className: 'row end pairs' }, button('upload', u.phase === 'failed' ? tr('Thử lại') : tr('Cập nhật'), go, { className: 'primary' })) : looking ? h('p', { className: 'loading', role: 'status' }, tr('Đang tìm bản mới')) : !updated && h('p', { className: 'lamp on' }, tr('Đang dùng bản mới nhất'))),
          fresh && u.next === u.version && h('p', { className: 'muted' }, tr('Bản này chỉ thay đổi bên trong, cách dùng không đổi.')),
          u.news.length > 0 && h('div', {}, h('h3', {}, tr('Có gì trong bản mới')), u.news.map((r, i) => release(r, !i)))],
      h('div', {}, h('h3', {}, tr('Ghi chú phát hành')), u.releases.slice(0, SHOWN).map((r, i) => release(r, !i && !u.news.length)),
        u.releases.length > SHOWN && h('details', { className: 'older' }, h('summary', {}, tr`Các phiên bản trước (${u.releases.length - SHOWN})`), h('div', {}, u.releases.slice(SHOWN).map(r => release(r)))))].flat(3).filter(Boolean));
  };
  async function load() {
    const u = await api('GET', '/api/update');
    if (sending && !running(u)) return; // read before the server had heard of it
    const before = seen;
    [seen, lost] = [u, 0];
    if (running(before) && u.phase === 'done' && u.at !== ended) { // this page is still the old version's
      clearInterval(timer);
      progress.show(u);
      return void setTimeout(() => location.reload(), 1800);
    }
    if (!running(u)) ended = u.at;
    if (u.checkedAt >= waiting || now() - waiting > 90) waiting = 0;
    draw(u);
  }
  /** While the server restarts it doesn't answer, which is told and not taken for a failure. */
  const follow = () => load().catch(error => { if (!(error instanceof Refused)) throw error; if (running(seen)) { lost ||= now(); draw(seen); } });
  section(el, tr('Phiên bản'), () => api('GET', '/api/update'), u => { seen = u; if (!running(u)) ended = u.at; draw(u); lookAgain(); });
  const timer = setInterval(() => { if (!el.isConnected) clearInterval(timer); else if (!document.hidden && seen) { if (running(seen) || waiting) follow(); else lookAgain(); } }, 2000);
  return el;
}

const problems = box => section(box, tr('Nhật ký lỗi'), () => api('GET', '/api/problems'), d => {
  const named = text => (text ?? '').replace(/camera=(\S+)/, (all, id) => (names()[id] ? tr`camera ${names()[id]}` : all));
  const report = [`Buddy Vision, ${new Date().toISOString()}`, JSON.stringify(d.server), ...d.problems.map(p => `${new Date(p.last * 1000).toISOString()} x${p.count} ${p.level} ${p.message}${p.details ? ` | ${p.details}` : ''}${p.reason ? ` | ${p.reason}` : ''}`)].join('\n');
  box.replaceChildren(h('div', { className: 'row between' }, h('h2', {}, tr('Nhật ký lỗi'), helpLink('problems')), button('refresh-cw', tr('Tải lại'), e => run(e.currentTarget, () => problems(box)))),
    h('p', { className: 'muted' }, tr`Lỗi và cảnh báo từ khi máy chủ khởi động, ${when(d.since)}. Lỗi giống nhau được gộp lại. Nội dung bằng tiếng Anh, dành cho người sửa app.`),
    h('div', { className: 'row end pairs' }, copyButton(tr('Sao chép để gửi đi'), report, { className: d.problems.length ? 'primary' : '', told: tr('nhật ký lỗi') })),
    h('p', { className: 'muted' }, tr('Bản sao chép đã che mật khẩu, địa chỉ, tên người và tên camera.')),
    d.problems.length ? h('ul', { className: 'people' }, d.problems.map(p => h('li', {}, icon(p.level === 'ERROR' ? 'triangle-alert' : 'circle-question-mark'),
      h('div', {}, h('strong', { lang: 'en' }, p.message), (p.details || p.reason) && h('small', { lang: 'en' }, [named(p.details), p.reason].filter(Boolean).join('. ')), h('small', {}, p.count > 1 ? tr`${p.count} lần, gần nhất ${when(p.last)}` : when(p.last))))))
      : h('p', { className: 'lamp on' }, tr('Chưa có lỗi nào.')));
});

/** Where to create what Google or Microsoft asks for. */
const PROVIDERS = {
  google: { page: 'https://console.cloud.google.com/auth/clients', open: tr('Mở trang của Google'), steps: [tr('Bấm Create client, chọn loại Web application. Lần đầu, Google hỏi thêm tên app và email của bạn.'), tr('Dán địa chỉ ở trên vào Authorized redirect URIs, rồi bấm Create.'), tr('Sao chép Client ID và Client secret vào đây.')] },
  entra: { page: 'https://entra.microsoft.com/#view/Microsoft_AAD_RegisteredApps/ApplicationsListBlade', open: tr('Mở trang của Microsoft'), steps: [tr('Bấm New registration. Ở Redirect URI, chọn Web rồi dán địa chỉ ở trên.'), tr('Ở trang Overview, sao chép Application (client) ID và Directory (tenant) ID vào đây.'), tr('Vào Certificates & secrets, bấm New client secret, rồi sao chép cột Value.')] },
};

function signIns() {
  const box = h('div', { className: 'pages' });
  const load = () => section(box, tr('Đăng nhập'), () => api('GET', '/api/signin'), list => box.replaceChildren(h('p', { className: 'muted' }, tr('Các nút ở màn hình đăng nhập. Chỉ người bạn đã thêm vào nhà mới vào được, dù bật cách nào.')), ...list.map(p => {
    const set = PROVIDERS[p.id], text = value => h('input', { type: 'text', value, required: true, autocomplete: 'off', spellcheck: false });
    const id = text(p.clientId), tenant = p.id === 'entra' && text(p.tenant), secret = h('input', { type: 'password', autocomplete: 'off', required: !p.source, placeholder: p.source ? '••••••••' : '' }), save = h('button', { className: 'primary' }, tr('Đăng nhập thử và lưu'));
    const form = h('form', { onsubmit: e => {
      e.preventDefault();
      run(save, async () => {
        const { url } = await api('POST', `/api/signin/${p.id}/try`, { clientId: id.value, secret: secret.value, tenant: tenant ? tenant.value : '' });
        typed.clear();
        location.href = `${url}&web`;
      });
    } }, h('p', {}, tr('Địa chỉ cần dán vào trang đó (redirect URI):')), h('div', { className: 'row between copied' }, h('code', {}, p.redirect), copySign(tr('Sao chép địa chỉ'), p.redirect)),
      h('a', { className: 'button', href: set.page, target: '_blank', rel: 'noopener noreferrer' }, set.open), h('ol', { className: 'steps' }, set.steps.map(s => h('li', {}, s))),
      h('div', { className: 'pair' }, field(p.id === 'entra' ? 'Application (client) ID' : 'Client ID', id), tenant && field('Directory (tenant) ID', tenant), field('Client secret', secret, p.source && tr('Để trống nếu không đổi.'))),
      h('p', { className: 'muted' }, tr`Trang ${p.name} mở ra để bạn đăng nhập thử. Cài đặt chỉ được lưu khi đăng nhập thử thành công, nên không ai bị khoá ngoài.`), h('div', { className: 'row end' }, save));
    return h('section', { className: 'card' }, h('h2', {}, p.name, helpLink('signin')), h('dl', {}, condition(p.source ? 'on' : 'off', p.source === 'app' ? tr('Đang dùng') : p.source ? tr('Đang dùng, đặt trong cấu hình máy chủ') : tr('Chưa thiết lập'))),
      h('details', {}, h('summary', {}, p.source ? tr('Đổi', 1) : tr('Thiết lập')), form),
      p.source === 'app' && h('div', { className: 'row pairs' }, button('trash-2', tr('Gỡ'), async e => {
        const c = e.currentTarget;
        if (await confirm(p.spare ? tr`Gỡ cài đặt ${p.name} đã lưu ở đây? Máy chủ dùng lại cài đặt trong cấu hình của nó.` : tr`Gỡ đăng nhập bằng ${p.name}? Người đang dùng cách này không đăng nhập lại được.`, tr('Gỡ'))) await run(c, async () => { await api('DELETE', `/api/signin/${p.id}`); await load(); }, tr('Đã gỡ'));
      }, { className: 'plain risky', 'aria-label': tr`Gỡ ${p.name}` })));
  })));
  const saved = new URLSearchParams(location.search).get('saved');
  if (saved) {
    history.replaceState(null, '', `/${location.hash}`);
    toast(tr('Đăng nhập thử thành công. Đã lưu.'));
  }
  load();
  return box;
}

const CLOUDFLARE = `https://dash.cloudflare.com/profile/api-tokens?${new URLSearchParams({ permissionGroupKeys: JSON.stringify([{ key: 'zone', type: 'read' }, { key: 'dns', type: 'edit' }]), accountId: '*', zoneId: 'all', name: 'Buddy Vision' })}`;

/** Signing in to Xiaomi takes up to three steps, and which ones is up to Xiaomi. */
/** Imou keeps person detection closed on the home network, so its own service switches it. */
const imou = box => section(box, tr('Kết nối Imou'), () => api('GET', '/api/imou'), d => {
  const id = h('input', { type: 'text', value: d.appId, required: true, autocomplete: 'off', spellcheck: false, 'data-asked': '' }), secret = h('input', { type: 'password', required: true, autocomplete: 'off', placeholder: d.connected ? '••••••••' : '' }), save = h('button', { className: 'primary' }, tr('Thử và kết nối'));
  const free = state.cameras.filter(c => !d.cameras.some(x => x.cameraId === c.id));
  box.replaceChildren(...[h('h2', {}, icon('cctv'), tr('Kết nối Imou'), helpLink('imou')),
    h('p', { className: 'muted' }, tr('Để bật tắt nhận diện người trên camera Imou, biết khi camera thấy người và xem lại bản ghi trên thẻ nhớ. Hình trực tiếp vẫn đi trong mạng nhà, còn lệnh và bản ghi xem lại đi qua máy chủ của Imou.')),
    h('dl', {}, condition(!d.connected ? 'off' : d.error ? 'bad' : 'on', !d.connected ? tr('Chưa kết nối') : d.error ? tr('Không đọc được') : tr('Đã kết nối')),
      d.connected && !d.error && [h('dt', {}, tr('Báo khi thấy người')), h('dd', {}, d.events ? tr('Chưa nhận được') : tr('Đang nhận'))]),
    (d.error || d.events) && h('p', { className: 'failed', role: 'alert' }, icon('triangle-alert'), h('span', {}, d.error || d.events)),
    d.connected && !d.error && !d.cameras.length && h('p', { className: 'info' }, tr('Tài khoản Imou này không có camera nào. Hãy dùng đúng tài khoản của app Imou Life.')),
    d.cameras.length > 0 && h('ul', { className: 'people roomy' }, d.cameras.map(x => h('li', {}, icon('cctv'), h('div', {}, h('strong', {}, x.deviceName || x.deviceId), h('small', {}, x.cameraId ? tr`Là camera ${names()[x.cameraId] ?? ''}` : tr('Chưa biết là camera nào ở đây'))),
      x.cameraId ? h('a', { className: 'button', href: cameraHref(x.cameraId, { tab: 'advanced' }) }, tr('Mở Nâng cao'))
        : free.length > 0 && select([['', tr('Chọn camera')], ...free.map(c => [c.id, c.name])], '', v => v && run(null, async () => { await api('PUT', '/api/imou/cameras', { deviceId: x.deviceId, cameraId: v }); await imou(box); }), { 'aria-label': tr`Camera của ${x.deviceName || x.deviceId}` })))),
    d.connected && h('div', { className: 'row pairs' }, button('refresh-cw', tr('Kiểm tra lại'), e => run(e.currentTarget, async () => { await api('POST', '/api/imou/check'); await imou(box); }, tr('Đã hỏi lại Imou'))), button('trash-2', tr('Gỡ kết nối'), async e => {
      const c = e.currentTarget;
      if (await confirm(tr('Gỡ kết nối Imou? Camera vẫn xem được, nhưng app không bật tắt được nhận diện người nữa.'), tr('Gỡ kết nối'))) await run(c, async () => { await api('DELETE', '/api/imou'); await imou(box); }, tr('Đã gỡ kết nối Imou'));
    }, { className: 'plain risky' })),
    h('details', { open: !d.connected }, h('summary', {}, d.connected ? tr('Đổi kết nối') : tr('Kết nối một lần')), h('form', { className: 'stack', onsubmit: e => {
      e.preventDefault();
      run(save, async () => { await api('PUT', '/api/imou', { appId: id.value, secret: secret.value }); await imou(box); }, tr('Đã kết nối Imou'));
    } }, h('ol', { className: 'steps' }, [tr('Mở trang của Imou, đăng nhập bằng đúng tài khoản của app Imou Life.'), tr('Vào Control board, mở App Information. Chưa có ứng dụng nào thì tạo một cái.'), tr('Chép App ID và App Secret vào đây.')].map(x => h('li', {}, x))),
      h('div', { className: 'row' }, outside('globe', 'https://open.imoulife.com', tr('Mở trang của Imou'))), h('div', { className: 'pair' }, field('App ID', id), field('App Secret', secret)), h('div', { className: 'row end' }, save)))].filter(Boolean));
});

function xiaomi() {
  const box = h('div', { className: 'stack' });
  const ask = (parts, read, text) => {
    const go = h('button', {}, text);
    box.replaceChildren(h('form', { className: 'stack', onsubmit: e => {
      e.preventDefault();
      run(go, async () => { next(await api('POST', '/api/xiaomi/login', read())); });
    } }, parts, h('div', { className: 'row end' }, go)));
    box.querySelector('input').focus();
  };
  const next = got => {
    const answer = h('input', { type: 'text', required: true, autocomplete: got.step === 'verify' ? 'one-time-code' : 'off', spellcheck: false, 'data-asked': '' });
    if (got.step === 'captcha') ask([h('img', { src: `data:image/jpeg;base64,${got.captcha}`, alt: tr('Hình có chữ của Xiaomi') }), field(tr('Nhập chữ trong hình'), answer)], () => ({ captcha: answer.value }), tr('Tiếp tục'));
    else if (got.step === 'verify') ask([field(tr`Mã Xiaomi vừa gửi tới ${got.sentTo}`, answer)], () => ({ verify: answer.value }), tr('Tiếp tục'));
    else load();
  };
  const first = () => {
    const user = h('input', { type: 'text', required: true, autocomplete: 'off', spellcheck: false }), password = h('input', { type: 'password', required: true, autocomplete: 'off', 'data-asked': '' });
    ask([h('p', { className: 'muted' }, tr('Dùng tài khoản của app Xiaomi Home. Máy chủ không giữ mật khẩu, chỉ giữ khoá mà Xiaomi cấp, ở dạng mã hoá.')), h('div', { className: 'pair' }, field(tr('Số điện thoại, email hoặc mã tài khoản'), user), field(tr('Mật khẩu'), password))], () => ({ username: user.value, password: password.value }), tr('Đăng nhập Xiaomi'));
  };
  const load = async () => {
    box.replaceChildren(h('p', { className: 'loading', role: 'status' }, tr('Đang hỏi Xiaomi')));
    const d = await run(null, () => api('GET', '/api/xiaomi'));
    if (!d) return box.replaceChildren(again(load));
    if (!d.possible) return box.replaceChildren(h('p', { className: 'info' }, tr('Máy chủ này chưa có phần đọc camera Xiaomi. Hãy cập nhật Buddy Vision.')));
    if (!d.accounts.length) return first();
    box.replaceChildren(...d.accounts.map(x => h('section', {}, h('div', { className: 'row between' }, h('strong', {}, tr`Tài khoản ${x.id}`), button('trash-2', tr('Gỡ'), async e => {
      const c = e.currentTarget;
      if (await confirm(tr('Gỡ tài khoản Xiaomi này? Các camera Xiaomi đã thêm bằng tài khoản này sẽ mất hình.'), tr('Gỡ'))) await run(c, async () => { await api('DELETE', `/api/xiaomi/${encodeURIComponent(x.id)}`); await load(); });
    }, { className: 'plain risky' })),
      x.failed ? h('p', { className: 'failed' }, tr('Chưa đọc được danh sách camera. Hãy đăng nhập lại.')) : !x.cameras.length && h('p', { className: 'muted' }, tr('Tài khoản này không có camera nào.')),
      x.cameras.length > 0 && h('ul', { className: 'people' }, x.cameras.map(c => h('li', {}, icon('cctv'), h('div', {}, h('strong', {}, c.name), h('small', {}, [c.model, c.address].filter(Boolean).join(', '))),
        c.cameraId ? h('small', {}, tr('Đã thêm')) : button('plus', tr('Thêm'), e => run(e.currentTarget, async () => { await api('POST', '/api/xiaomi/cameras', { account: x.id, did: c.did }); await load(); }, tr`Đã thêm ${c.name}`), { 'aria-label': tr`Thêm ${c.name}` })))))));
    box.append(h('div', { className: 'row end' }, button('', tr('Đăng nhập tài khoản khác'), first, { className: 'plain' })));
  };
  load();
  return box;
}

function firmwares() {
  let rows, jobs = [], was = false;
  const list = h('div', {}, h('p', { className: 'loading' }, tr('Đang hỏi từng camera. Có thể mất nửa phút.')));
  const recheck = button('refresh-cw', tr('Kiểm tra lại'), e => run(e.currentTarget, () => look(true))), checked = h('p', { className: 'muted' }, tr('App tự tìm bản mới mỗi ngày.'));
  const el = h('section', { className: 'card' }, h('div', { className: 'row between' }, h('h2', {}, tr('Phiên bản'), helpLink('firmware')), recheck),
    h('p', { className: 'muted' }, tr('App không tự nâng cấp. Quản trị viên xác nhận từng camera, mỗi lần một camera.')), checked, list);
  const STEPS = { downloading: tr('Camera đang tải firmware từ hãng'), sending: tr('Đang gửi file tới camera'), installing: tr('Camera đang cài firmware'), restarting: tr('Camera đang khởi động lại') };
  const about = f => [f.manufacturer, f.model, f.hardware && tr`phần cứng ${f.hardware}`].filter(Boolean).join(', ');
  const running = u => u && !u.endedAt;
  const draw = () => {
    if (!rows) return;
    const busy = jobs.some(running), notes = Object.entries(Object.groupBy(rows.filter(f => f.note), f => f.note)).filter(([, some]) => some.length > 1).map(([note]) => note); // said once for all of them
    refresh(list, [rows, jobs, state.cameras.map(c => c.name)], () => (rows.length ? h('div', { className: 'stack' }, notes.map(note => h('p', { className: 'info' }, note)), h('ul', { className: 'people roomy' }, rows.toSorted((a, b) => ['new', 'found'].includes(b.state) - ['new', 'found'].includes(a.state)).map(f => {
      const cam = state.cameras.find(c => c.id === f.cameraId), u = jobs.find(x => x.cameraId === f.cameraId), on = running(u), name = cam?.name ?? f.cameraId;
      const byHand = !['new', 'latest'].includes(f.state) || u?.state === 'failed'; // the maker's own answer comes first
      return h('li', {}, icon({ new: 'upload', found: 'upload', latest: 'check', lost: 'wifi-off' }[f.state] ?? 'cctv'),
        h('div', {}, h('strong', {}, name), about(f) && h('small', {}, about(f)), f.firmware && h('small', {}, tr`Đang chạy ${f.firmware}`),
          on ? h('div', { className: 'upgrading', role: 'status' }, h('span', {}, `${STEPS[u.state] ?? STEPS.installing}${u.percent ? `, ${u.percent}%` : ''}. ${tr('Đừng tắt nguồn camera.')}`), h('progress', { max: 100, value: u.percent || undefined, 'aria-label': name }))
            : [['new', 'found'].includes(f.state) && h('small', {}, h('strong', {}, tr`Có bản mới ${f.latest}`)), f.state === 'latest' && h('small', {}, tr('Đã là bản mới nhất của hãng')), f.note && !notes.includes(f.note) && h('small', {}, f.note),
              u?.state === 'done' && h('small', {}, tr`Đã nâng cấp từ ${u.from} lên ${u.to}, ${u.by} xác nhận ${when(u.startedAt)}`), u?.state === 'failed' && h('small', { className: 'failed' }, tr`Lần nâng cấp ${when(u.startedAt)} không xong. ${u.message}`)]),
        !on && h('div', { className: 'row wrap' }, f.state === 'new' && button('upload', tr('Nâng cấp'), () => upgrade(f, name), { className: 'primary', disabled: busy, 'aria-label': tr`Nâng cấp ${name}` }),
          byHand && f.upload && button('upload', tr('Tải file lên'), () => upgrade(f, name, true), { disabled: busy, 'aria-label': tr`Tải file firmware lên cho ${name}` }),
          byHand && f.page && h('a', { className: 'button', href: f.page, target: '_blank', rel: 'noopener noreferrer' }, tr('Trang của hãng')),
          f.device && h('a', { className: 'button', href: f.device, target: '_blank', rel: 'noopener noreferrer' }, tr('Trang của camera'))));
    }))) : h('p', { className: 'muted' }, tr('Chưa có camera nào.'))));
  };
  const look = async scan => {
    const got = await api('GET', `/api/firmware${scan ? '?scan' : ''}`), before = rows ?? [], times = got.map(f => f.checkedAt).filter(Boolean);
    if (times.length) checked.textContent = tr`App tự tìm bản mới mỗi ngày. Lần gần nhất ${when(Math.min(...times))}.`;
    rows = got.map(f => (f.state === 'busy' ? { ...before.find(x => x.cameraId === f.cameraId), cameraId: f.cameraId, state: 'busy' } : f));
    draw();
  };
  const poll = async () => {
    try { jobs = await api('GET', '/api/firmware/upgrades'); } catch { return; } // the next look tells
    draw();
    const on = jobs.some(running);
    if (was && !on) await look().catch(() => {});
    was = on;
  };
  const upgrade = (f, name, byHand) => {
    const pick = h('input', { type: 'file', required: true, accept: '.zip,.dav,.bin,.img,.pak', 'data-asked': '', onchange: () => {
      const plainName = x => x.toLowerCase().replace(/[^a-z0-9]/g, ''), file = pick.files[0];
      odd.hidden = !file || !f.model || plainName(file.name).includes(plainName(f.model));
    } });
    const odd = h('p', { className: 'info', role: 'status', hidden: true }, tr`Tên file không có chữ ${f.model}. Hãy chắc chắn file này dành cho camera của bạn.`);
    const sure = h('input', { type: 'checkbox', required: true }), go = h('button', { className: 'danger' }, tr('Xác nhận nâng cấp'));
    const box = dialog(tr`Nâng cấp ${name}?`, h('form', { className: 'stack', onsubmit: e => {
      e.preventDefault();
      run(go, async () => {
        const path = `/api/cameras/${encodeURIComponent(f.cameraId)}/firmware`;
        if (byHand) await api('PUT', `${path}?${new URLSearchParams({ from: f.firmware, name: pick.files[0].name })}`, new Blob([pick.files[0]], { type: 'application/octet-stream' }));
        else await api('POST', path, { from: f.firmware, to: f.latest });
        box.close();
        await poll();
      });
    } }, h('dl', {}, h('dt', {}, 'Model'), h('dd', {}, about(f)), h('dt', {}, tr('Đang chạy')), h('dd', {}, f.firmware), !byHand && [h('dt', {}, tr('Bản mới')), h('dd', {}, f.latest)]),
      !byHand && f.changes && h('details', {}, h('summary', {}, tr('Hãng ghi gì về bản này')), h('p', { className: 'notes' }, f.changes)),
      byHand && field(tr('File firmware lấy từ hãng'), pick, tr('File .zip, .dav, .bin, .img hoặc .pak, tối đa 128 MB')), byHand && odd,
      h('p', {}, tr('Camera mất hình vài phút và tự khởi động lại. Đừng tắt nguồn cho tới khi xong. Mất điện giữa chừng hoặc sai file có thể làm hỏng camera.')),
      h('label', { className: 'line sure' }, h('span', {}, byHand ? tr('Tôi đã đối chiếu model, phiên bản phần cứng và vùng bán của camera với file này') : tr('Tôi đồng ý nâng cấp camera này lên bản mới')), sure),
      h('div', { className: 'row end' }, button('', tr('Huỷ'), () => box.close()), go)));
  };
  run(null, () => look()).then(() => { if (!rows) list.replaceChildren(empty('wifi-off', tr('Chưa đọc được firmware'), '', again(() => run(null, () => look())))); });
  poll();
  const timer = setInterval(() => { if (!el.isConnected) clearInterval(timer); else if (!document.hidden) poll(); }, 3000);
  return el;
}

/** Who is signed in and what they watch now, kept fresh while it is on the screen. */
function presence() {
  const list = h('div', {}, h('p', { className: 'loading' }, tr('Đang tải'))), el = h('section', { className: 'card' }, h('h2', {}, tr('Đang đăng nhập'), helpLink('watching')), list);
  const load = async () => {
    let people;
    try { people = await api('GET', '/api/presence'); } catch (error) { return refresh(list, [error.message], () => h('p', { role: 'alert' }, error.message)); }
    const does = p => (p.watching.length ? tr`Đang xem ${p.watching.map(w => (w.recording ? tr`${w.cameraName} (bản ghi)` : w.cameraName)).join(', ')}` : p.active ? tr('Đang mở, không xem camera nào') : tr`Hoạt động gần nhất ${when(p.lastSeen)}`);
    people.sort((a, b) => b.watching.length - a.watching.length || b.active - a.active || b.lastSeen - a.lastSeen);
    refresh(list, people.map(p => [p.name, does(p), p.devices]), () => h('ul', { className: 'people' }, people.map(p => h('li', {}, icon(p.watching.length ? 'eye' : p.active ? 'activity' : 'moon'),
      h('div', {}, h('strong', {}, p.name), h('small', {}, does(p))), h('small', { className: 'muted' }, p.devices === 1 ? tr('1 thiết bị') : tr`${p.devices} thiết bị`)))));
  };
  load();
  const timer = setInterval(() => { if (!el.isConnected) clearInterval(timer); else if (!document.hidden) load(); }, 5000);
  return el;
}

/** The same thing done by the same person several times in a row is one line. */
function runs(items) {
  const out = [];
  for (const x of items) { const before = out.at(-1)?.[0]; if (before && ['name', 'kind', 'text', 'about'].every(k => before[k] === x[k])) out.at(-1).push(x); else out.push([x]); }
  return out;
}

/** What people did in the last 90 days, newest first. */
function pastActivity() {
  let list = [], who = '', kind = '', until = '', turn = 0;
  const box = h('div', { className: 'stack' }), pick = h('div'), more = button('', tr('Xem cũ hơn'), e => run(e.currentTarget, () => load(true)), { hidden: true });
  const load = async older => {
    const mine = older ? turn : ++turn, got = await api('GET', `/api/activity?${new URLSearchParams({ ...who && { user: who }, ...kind && { kind }, ...until && { until: Math.floor(new Date(`${until}T23:59:59`) / 1000) + 1 }, ...older && { before: list.at(-1).id } })}`);
    if (mine !== turn) return;
    list = older ? [...list, ...got] : got;
    more.hidden = got.length < 50;
    const long = x => { const m = Math.round((x.endedAt - x.at) / 60); return ['watch', 'replay'].includes(x.kind) && m > 0 ? tr`, ${m} phút` : ''; };
    box.replaceChildren(...(list.length ? Object.values(Object.groupBy(list, x => day(x.at))).map(items => h('section', {}, h('h3', {}, dayName(items[0].at)), h('ul', { className: 'people' }, runs(items).map(([x, ...rest]) => h('li', {},
      icon({ signin: 'key-round', watch: 'eye', replay: 'history', diagnose: 'scan-search' }[x.kind] ?? 'pencil'), h('div', {}, h('strong', {}, `${x.text}${x.about ? `: ${x.about}` : ''}`), h('small', {}, `${x.name}${rest.length ? `, ${tr`${rest.length + 1} lần từ ${clock(rest.at(-1).at)}`}` : long(x)}`)), h('time', {}, clock(x.at))))))) : [h('p', { className: 'muted' }, tr('Chưa có hoạt động nào.'))]));
  };
  const first = () => { clear.hidden = !who && !kind && !until; return load().catch(error => { if (!(error instanceof Refused)) throw error; more.hidden = true; box.replaceChildren(empty('wifi-off', tr('Chưa tải được hoạt động'), error.message, again(first))); }); };
  const clear = button('x', tr('Bỏ lọc'), () => { [who, kind, until, kinds.value, to.value] = ['', '', '', '', '']; const person = pick.querySelector('select'); if (person) person.value = ''; first(); }, { hidden: true });
  api('GET', '/api/users').then(people => pick.replaceChildren(select([['', tr('Mọi người')], ...people.map(u => [String(u.id), u.name])], '', v => { who = v; first(); }, { 'aria-label': tr('Lọc theo người') })), () => {});
  const kinds = select([['', tr('Mọi hoạt động')], ['signin', tr('Đăng nhập')], ['watch', tr('Xem trực tiếp')], ['replay', tr('Xem lại')], ['change', tr('Thay đổi')]], '', v => { kind = v; first(); }, { 'aria-label': tr('Lọc theo loại') });
  const to = h('input', { type: 'date', max: new Date().toLocaleDateString('sv'), onchange: () => { until = to.value; first(); } });
  first();
  return h('section', { className: 'card' }, h('h2', {}, tr('Lịch sử hoạt động'), helpLink('past')), h('div', { className: 'row filters open' }, pick, kinds, h('label', { className: 'until' }, tr('Đến ngày'), to)), h('div', {}, clear), box, more);
}

function rare(u, ...actions) {
  const menu = h('div', { className: 'menu', popover: 'auto', onclick: () => menu.hidePopover() }, actions);
  return h('div', { className: 'rare' }, button('ellipsis', tr('Khác'), null, { popoverTargetElement: menu, 'aria-label': tr`Việc khác với ${u.name}` }), menu);
}

const users = box => section(box, tr('Người dùng'), () => api('GET', '/api/users'), list => {
  const roles = Object.entries(ROLES).map(([id, [text]]) => [id, text]), path = u => `/api/users/${u.id}`;
  const provider = select([['google', 'Google'], ['entra', 'Microsoft'], ['email', tr('Mã gửi qua email')]], 'google', v => { hint.textContent = v === 'google' ? tr('Địa chỉ email Google') : v === 'email' ? tr('Địa chỉ email') : tr('Mã người dùng Microsoft'); where.hidden = v !== 'entra'; who.inputMode = v === 'entra' ? 'text' : 'email'; });
  const hint = h('span', {}, tr('Địa chỉ email Google')), where = h('small', { hidden: true }, tr('Gọi là Object ID, quản trị viên Microsoft xem được ở trang người dùng của Entra ID.')), who = h('input', { type: 'text', required: true, autocomplete: 'off', spellcheck: false, inputMode: 'email', 'data-asked': '' }), does = h('small', {}, ROLES.viewer[1]), role = select(roles, 'viewer', v => { does.textContent = ROLES[v][1]; }), add = h('button', { className: 'primary' }, tr('Thêm người'));
  box.replaceChildren(h('h2', {}, tr('Người dùng'), helpLink('roles')), h('ul', { className: 'people roomy' }, list.map(u => {
    const pick = select(roles, u.role, async v => { if (!await confirm(tr`Đổi vai trò của ${u.name} thành ${ROLES[v][0]}?`, tr('Đổi vai trò'), `${ROLES[v][1]}.${u.id === state.user.id ? ` ${tr('Bạn sẽ không còn quản lý được camera và người dùng.')}` : ''}`)) return void (pick.value = u.role); await run(pick, () => api('PUT', path(u), { role: v }), `${u.name}: ${ROLES[v][0]}`); users(box); }, { 'aria-label': tr`Vai trò của ${u.name}` });
    return h('li', {}, h('div', {}, h('strong', {}, u.name, u.id === state.user.id && ` ${tr('(bạn)')}`), h('small', {}, u.protected ? tr('Quản trị viên, đặt trong cấu hình máy chủ') : { google: 'Google', entra: 'Microsoft', email: tr('Mã gửi qua email') }[u.provider]), !u.protected && h('small', {}, aboutAccess(u.role === 'admin' ? { limited: false } : u.access))),
      !u.protected && h('div', { className: 'row wrap' }, u.role !== 'admin' && button('cctv', tr('Chọn camera'), () => editAccess(u, () => users(box)), { 'aria-label': tr`Chọn camera ${u.name} được xem` }), pick, rare(u, button('key-round', tr('Đặt lại mã đăng nhập'), async e => { const c = e.currentTarget; if (await confirm(tr`Đặt lại mã đăng nhập cho ${u.name}?`, tr('Đặt lại mã'), tr('Lần tới, người này phải quét lại mã QR bằng ứng dụng xác thực. Passkey của họ cũng bị xoá.'), true)) run(c, () => api('POST', `${path(u)}/reset-mfa`), tr('Đã đặt lại mã đăng nhập')); }, { 'aria-label': tr`Đặt lại mã đăng nhập cho ${u.name}` }),
        u.id !== state.user.id && button('trash-2', tr('Xoá'), async e => { const c = e.currentTarget; if (await confirm(tr`Xoá ${u.name}?`, tr('Xoá người dùng'), tr('Người này bị đăng xuất ngay.'), true)) { await run(c, () => api('DELETE', path(u)), tr('Đã xoá người dùng')); users(box); } }, { 'aria-label': tr`Xoá ${u.name}`, className: 'risky' }))));
  })), h('form', { onsubmit: async e => {
    e.preventDefault();
    if (role.value === 'admin' && !await confirm(tr`Thêm ${who.value} làm quản trị viên?`, tr('Thêm người'), `${ROLES.admin[1]}.`)) return;
    run(add, async () => { await api('POST', '/api/users', { provider: provider.value, principal: who.value, role: role.value }); await users(box); }, tr('Đã thêm người dùng'));
  } }, h('h3', {}, tr('Thêm người')), h('div', { className: 'pair three' }, field(tr('Đăng nhập bằng'), provider), h('label', { className: 'field' }, hint, who, where), field(tr('Vai trò'), role)), does, h('div', { className: 'row end' }, add)));
});

/* ---------- other homes ---------- */

// Down here, since it takes what is defined above.
const children = childrenOf({ h, button, iconButton, field, select, empty, api, run, section, confirm, dialog, when, clock, now, plain, refresh, state, can, helpLink, cameraHref, cameraName, sortedCameras, condition, heading, standing, alertCard, flows: () => flows });
const manage = manageOf({ copyButton, toast, h, button, iconButton, field, select, empty, api, run, section, confirm, dialog, when, fit, state, helpLink, heading, again, keepFocus, lines, axis, presence: presenceStrip, traffic: flow, country, cameraHref, delay, speed, share, figure, links });
const gateway = gatewayOf({ h, button, iconButton, field, select, api, run, toast, section, confirm, dialog, state, helpLink, copyButton, figure, keepFocus });
const homes = homesOf({ h, button, iconButton, field, select, empty, api, run, section, confirm, dialog, when, fit, state, can, helpLink, cameraHref, cameraName, sortedCameras, condition, heading, clock, phone, keepFocus });
const takeFaces = facesOf({ h, button, api, run, confirm, dialog });
const people = peopleOf({ h, button, iconButton, api, run, confirm, dialog, when, state, can, helpLink, cameraName, sortedCameras, subjectForm, takeFaces });
const flows = automationsOf({ h, main: () => main, button, iconButton, field, select, empty, again, api, run, confirm, dialog, when, clock, fit, state, can, heading, drawNav, helpLink, cameraName, sortedCameras, tree, place, rare, phone, eventPicture, plain, slash, takeFaces, faceAtHome: people.face, subjectForm });
const floating = floatingOf({ h, button, iconButton, toast, poll, state, livePlayer, sortedCameras, cameraHref });

start();
