// Quản trị, for admins: this server (the hub), the devices in other homes (the spokes), and what they watch there.
// How a home gets connected is in spokes.js. The parts of the page come from app.js, which hands them over once.
import { icon } from './icons.js';
import { locale, tr } from './i18n.js';
import { secondHub } from './second.js';
import { alarming, signOf, told, yesNo } from './things.js';

const LOOKS = { lost: [tr('Mất kết nối'), 'wifi-off'], trouble: [tr('Cần xem'), 'triangle-alert'], locked: [tr('Đã khoá'), 'lock'], waiting: [tr('Chờ cắm thiết bị'), 'history'], unknown: [tr('Chưa đo'), 'ellipsis'], good: [tr('Ổn định'), 'check'] };
const SENSED = { '': ['off', tr('Chưa đo')], ok: ['on', tr('Bình thường')], low: ['bad', tr('Thấp hơn mức')], high: ['bad', tr('Cao hơn mức')], silent: ['bad', tr('Không trả lời')] };
const UNITS = [[/(tC|temperature|temp)$/i, '°C'], [/(rh|humidity|percent)$/i, '%'], [/(apower|power)$/i, 'W'], [/voltage$/i, 'V'], [/current$/i, 'A'], [/pressure$/i, 'hPa']];
/** The unit that a device most likely means, from what it calls the number. */
export const unitOf = path => UNITS.find(([x]) => x.test(path))?.[1] ?? '';

const POINTS = { power: tr('Công suất'), energy: tr('Điện đã dùng'), energyOut: tr('Điện đã phát'), voltage: tr('Điện áp'), current: tr('Dòng điện'), frequency: tr('Tần số'), temperature: tr('Nhiệt độ'), battery: tr('Pin'), health: tr('Độ bền pin') };
const KINDS = { u16: tr('16 bit'), i16: tr('16 bit có dấu'), u32: tr('32 bit'), i32: tr('32 bit có dấu'), f32: tr('32 bit số lẻ'), u32s: tr('32 bit đảo'), i32s: tr('32 bit có dấu đảo'), f32s: tr('32 bit số lẻ đảo'), u64: tr('64 bit'), bit: tr('Bật tắt') };
/** What a device calls a number, or what it is when that is known: "voltage2" is the voltage of the second phase. */
const sayField = n => {
  const [, what, phase] = /^([a-zA-Z]+)(\d?)$/.exec(n.measures ?? '') ?? [];
  if (POINTS[what]) return phase ? tr`${POINTS[what]} pha ${phase}` : POINTS[what];
  return n.path?.startsWith('modbus:') ? KINDS[n.field.split('/')[2]] : n.field;
};

const PLACES = [[/xưởng|nhà máy|factory|plant|workshop/i, 'factory'], [/(^|\s)kho(\s|$)|warehouse|depot/i, 'warehouse'], [/văn phòng|công ty|chi nhánh|cửa hàng|quán|office|branch|company|shop|store/i, 'building-2'], [/vườn|trang trại|garden|farm/i, 'trees']];
/** The picture for a place, from the name that people gave it. */
export const pictureOf = name => PLACES.find(([x]) => x.test(name.normalize()))?.[1] ?? 'house';

/**
 * A star: the hub in the middle and `count` spokes around it, in up to three rings so that they never touch.
 * Every spot is the middle of a circle `size` wide, `angle` is where it stands seen from the hub.
 */
export function around(count, width, height) {
  const narrow = width < 600, rings = [[1], [1, .64], [1, .76, .52]][count <= 8 ? 0 : count <= 18 ? 1 : 2], size = (narrow ? [54, 38, 30] : [70, 52, 44])[rings.length - 1], hub = size * 1.1 + 24;
  const x = width / 2, middle = height / 2 - 14, across = Math.min(x - size / 2 - (narrow ? 20 : 48), height * .75), up = middle - size / 2 - (narrow ? 30 : 32), y = count === 1 ? middle - up / 2 : middle; // one spoke stands below the hub, the two of them in the middle
  const spots = Array.from({ length: count }, (_, i) => {
    const angle = (i + .5) / count * 2 * Math.PI - Math.PI / 2, far = rings[i % rings.length];
    return { angle, x: x + Math.cos(angle) * across * far, y: y + Math.sin(angle) * up * far };
  });
  const nearest = Math.min(...spots.flatMap((a, i) => spots.slice(i + 1).map(b => Math.hypot(a.x - b.x, a.y - b.y))));
  return { x, y, size: Math.min(size, nearest - 2), hub, spots };
}

/** Part of a circle around 0, 0. */
const arc = (r, from, to) => `M${[from, to].map(a => `${r * Math.cos(a)} ${r * Math.sin(a)}`).join(`A${r} ${r} 0 ${to - from > Math.PI ? 1 : 0} 1 `)}`;
const svg = (tag, props, ...children) => {
  const el = document.createElementNS('http://www.w3.org/2000/svg', tag);
  for (const [key, value] of Object.entries(props)) el.setAttribute(key, value);
  el.append(...children);
  return el;
};

export default function manageOf({ copyButton, toast, h, button, iconButton, field, select, empty, api, run, section, confirm, dialog, when, fit, state, helpLink, heading, again, keepFocus, lines, axis, presence, traffic, country, cameraHref, delay, speed, share, figure, links }) {
  const second = secondHub({ h, api, run, button, iconButton, dialog, confirm, field, copyButton, helpLink, when, toast });
  let data; // the last answer, so that going to one node and back shows something at once
  const nameOf = n => (n.id === 0 ? 'Hub' : n.name);
  const percent = v => (v === null || v === undefined ? tr('Chưa rõ') : `${figure(v, 0)}%`), degrees = v => (v === null || v === undefined ? tr('Chưa rõ') : `${figure(v, 0)} °C`);
  const amount = (v, unit) => (v === null ? tr('Chưa rõ') : [figure(v, 1), unit].join(unit === '%' ? '' : ' ').trim());
  const sensorsOf = n => data.sensors.filter(x => x.node === n.id);
  const long = s => (s >= 172800 ? tr`${Math.floor(s / 86400)} ngày` : s >= 7200 ? tr`${Math.floor(s / 3600)} giờ` : tr`${Math.max(1, Math.floor(s / 60))} phút`);
  const load = async () => { data = await api('GET', '/api/nodes'); };
  const camerasOf = n => state.monitored?.data.cameras.filter(c => c.node === n.id) ?? [];
  const wrongCameras = n => camerasOf(n).filter(c => ['lost', 'trouble'].includes(c.state));
  const abroadOf = c => c.destinations.filter(d => d.abroad);

  /** A picture, a name and a value in a ring that is as full as `part` of 100. */
  const ring = ([sign, name, text, part, wrong], props = {}) => h('div', { className: `ring${wrong ? ' wrong' : ''}${text.length > 6 ? ' long' : ''}`, ...props }, h('dt', {}, name),
    h('dd', {}, svg('svg', { viewBox: '-39 -39 78 78', 'aria-hidden': 'true' }, svg('circle', { r: 36 }), svg('circle', { r: 36, pathLength: 100, 'stroke-dasharray': `${Math.max(1, Math.min(100, part))} 101`, transform: 'rotate(-90)' })), icon(sign), text));

  /** The figures of one camera, only those that are known. */
  function figuresOf(c) {
    const abroad = abroadOf(c).length; // without any nothing is said: the router may not have told everything
    return [c.answer !== null && ['gauge', tr('Trả lời'), delay(c.answer), c.answer / 5, c.answer > 500], c.up !== null && ['plug', tr('Có kết nối'), share(c.up), c.up * 100, c.up < .99],
      ...traffic(c).map(s => [{ sent: 'arrow-up', received: 'arrow-down', video: 'activity' }[s.key], s.key === 'video' ? tr('Hình') : s.text, c[s.key]]).filter(x => x[2] !== null).map(([sign, name, v]) => [sign, name, speed(v), 100]),
      c.signal && ['wifi', 'Wi-Fi', `${c.signal} dBm`, (c.signal + 95) / 45 * 100, c.signal < -75], abroad > 0 && ['globe', tr('Nước ngoài'), String(abroad), 100, true]].filter(Boolean);
  }
  const rings = c => { const list = figuresOf(c); return list.length > 0 && h('dl', { className: 'rings' }, list.map(x => ring(x))); };
  const abroadLine = c => abroadOf(c).length > 0 && h('p', { className: 'told' }, icon('globe'), h('span', {}, tr`Có kết nối tới ${abroadOf(c).map(d => country(d.country)).join(', ')}`));

  /** What shows next to a round button while the pointer is on it. */
  function brief(tip, to, name, look, words, list) {
    const at = to.getBoundingClientRect(), box = tip.parentElement.getBoundingClientRect();
    tip.replaceChildren(h('strong', {}, name), h('small', { className: `state-${look}` }, icon(LOOKS[look][1]), words), ...list.length ? [h('p', {}, list.map(([sign, , text]) => h('span', {}, icon(sign), text)))] : []);
    tip.hidden = false;
    const over = at.top - box.top - tip.offsetHeight - 8;
    tip.style.left = `${Math.max(8, Math.min(box.width - tip.offsetWidth - 8, at.left - box.left + at.width / 2 - tip.offsetWidth / 2))}px`;
    tip.style.top = `${over < 4 ? at.bottom - box.top + 8 : over}px`;
  }

  /* ---------- the map ---------- */

  const says = n => n.reasons.join(', ') || (n.state === 'lost' ? tr`Mất kết nối từ ${when(n.lastSeen)}` : LOOKS[n.state][0]);
  const wrongSensor = n => sensorsOf(n).some(alarming);

  /** What is measured there: a picture, a name, the value, how full its ring is, and if it is too much. */
  function measures(n) {
    const x = n.health, lost = camerasOf(n).filter(c => c.state === 'lost').length, spokes = data.nodes.slice(1), there = spokes.filter(s => s.online).length;
    if (!n.online) return [];
    return [...x ? [['cpu', tr('Bộ xử lý'), x.cpu, percent, 90], ['memory-stick', tr('Bộ nhớ'), x.memory, percent, 90], ['hard-drive', tr('Ổ đĩa'), x.disk, percent, 90], ['thermometer', tr('Nhiệt độ'), x.temperature, degrees, 80]].filter(m => m[2] !== null && m[2] !== undefined).map(([sign, name, v, text, limit]) => [sign, name, text(v), v, v >= limit]) : [],
      ...n.id ? [n.delay !== null && ['gauge', tr('Trả lời'), delay(n.delay), n.delay / 5, n.delay >= 500]] : [state.monitored && ['activity', tr('Đang nhận'), speed(state.monitored.data.cameras.reduce((sum, c) => sum + (c.video ?? 0), 0)), 100], spokes.length > 0 && ['router', tr('Đang nối'), `${there}/${spokes.length}`, there / spokes.length * 100]],
      ['cctv', 'Camera', lost ? `${n.cameras - lost}/${n.cameras}` : String(n.cameras), lost ? (n.cameras - lost) / n.cameras * 100 : 100, lost > 0]].filter(Boolean);
  }

  /** The hub and its spokes as a star. Colour and sign say how each one is, pointing at one or pressing it says more. */
  function starOf(changed, add) {
    let nodes = [], open = null, only = '', drawn = '';
    const tally = h('div', { className: 'health', role: 'group', 'aria-label': tr('Lọc theo tình trạng') }), world = h('div', { className: 'world' }), figures = h('dl', { className: 'figures' }), tip = h('div', { className: 'brief', hidden: true }), card = h('div', { className: 'about-node', hidden: true });
    const stage = h('div', { className: 'heaven', onclick: e => { if (!e.target.closest('button')) choose(null); } }, world, figures, tip);
    const el = h('section', { className: 'card star', 'aria-label': tr('Sơ đồ Hub và các Spoke'), onkeydown: e => { if (e.key === 'Escape' && open !== null) { e.stopPropagation(); choose(null); } } }, stage, card);
    const choose = id => {
      const before = open;
      [open, only, drawn] = [id === before ? null : id, '', ''];
      tip.hidden = true;
      draw();
      if (open !== null) card.querySelector('h2').focus({ preventScroll: true });
      else world.querySelector(`[data-node="${before}"]`)?.focus({ preventScroll: true });
    };

    const badge = n => {
      const sign = ['lost', 'trouble', 'locked'].includes(n.state) ? LOOKS[n.state][1] : n.version === 'failed' || n.system?.version === 'failed' ? 'refresh-cw' : wrongCameras(n).length ? 'cctv' : wrongSensor(n) ? 'activity' : n.version === 'waiting' || n.version === 'updating' || systemBehind(n) ? 'arrow-down' : '';
      return sign && h('i', { className: `flag${sign === 'arrow-down' ? ' fresh' : ['lost', 'locked'].includes(n.state) ? '' : ' look'}` }, icon(sign));
    };
    const spot = (n, at, size, crowded) => {
      const show = e => { if (open === null && (e.type === 'focus' ? e.target.matches(':focus-visible') : e.pointerType === 'mouse')) brief(tip, e.currentTarget, nameOf(n), n.state, says(n), measures(n).filter(([sign]) => ['cpu', 'thermometer', n.id ? 'gauge' : 'activity'].includes(sign))); }, hide = () => { tip.hidden = true; };
      return h('button', { type: 'button', className: `orb state-${n.state}${n.id ? '' : ' hub'}${open === n.id || only === n.state ? ' on' : ''}`, 'data-node': n.id, 'aria-label': `${nameOf(n)}, ${says(n)}`, 'aria-expanded': String(open === n.id), style: `left:${at.x}px;top:${at.y}px;width:${size}px;height:${size}px`, onclick: () => choose(n.id), onpointerenter: show, onfocus: show, onpointerleave: hide, onblur: hide },
        icon(n.id ? pictureOf(n.name) : 'server'), badge(n), n.id > 0 && !(crowded && n.state === 'good') && h('span', {}, n.name));
    };

    /** Dots run to the hub while a spoke is connected, a lost one has a broken line. */
    function wire(n, at, star) {
      const far = Math.hypot(star.x - at.x, star.y - at.y), [dx, dy] = [(star.x - at.x) / far, (star.y - at.y) / far], from = star.size / 2 + 6, to = far - star.hub / 2 - 15, half = (from + to) / 2, point = t => `${at.x + dx * t} ${at.y + dy * t}`, line = (a, b, name) => svg('path', { d: `M${point(a)}L${point(b)}`, class: name });
      const parts = n.state === 'lost' ? [line(from, Math.max(from, half - 11), 'cable'), line(Math.min(to, half + 11), to, 'cable'), svg('path', { d: 'M-5-5 5 5M5-5-5 5', class: 'cable', transform: `translate(${point(half)})` })] : n.online ? [line(from, to, 'cable faint'), line(from, to, 'running')] : [line(from, to, 'cable none')];
      return svg('g', { class: `state-${n.state}${[n.id, 0].includes(open) || only === n.state ? ' on' : ''}` }, ...parts);
    }

    function draw() {
      const width = stage.clientWidth, height = stage.clientHeight, node = nodes.find(n => n.id === open);
      if (!node) open = null;
      const spokes = nodes.slice(1), star = around(Math.max(1, spokes.length), width, height), looks = JSON.stringify([width, height, open, only, nodes.map(n => [n.id, n.name, n.state, n.reasons, n.version, n.system?.version, wrongSensor(n), wrongCameras(n).length > 0])]);
      el.classList.toggle('beside', width >= 760);
      stage.className = `heaven${node ? measures(node).length ? ' open' : ' open quiet' : ''}`;
      if (stage.clientHeight !== height) return draw();
      if (width && looks !== drawn) { // the same picture is left alone, so that its movement goes on
        const fresh = drawn === '', turn = Math.PI / Math.max(1, spokes.length);
        drawn = looks;
        world.className = `world${node ? ' one' : only ? ' some' : ''}`;
        keepFocus(world, () => world.replaceChildren(svg('svg', { 'aria-hidden': 'true' }, ...spokes.map((n, i) => wire(n, star.spots[i], star)), ...spokes.length ? [] : [wire({ id: -1, state: 'waiting' }, star.spots[0], star)],
          svg('g', { transform: `translate(${star.x} ${star.y})`, class: 'halo' }, ...spokes.map((n, i) => svg('path', { d: arc(star.hub / 2 + 8, star.spots[i].angle - turn + .05, star.spots[i].angle + (spokes.length > 1 ? turn - .05 : turn - .06)), class: `state-${n.state}` })))),
        spot(nodes[0], star, star.hub), ...spokes.map((n, i) => spot(n, star.spots[i], star.size, spokes.length > 8)),
        ...spokes.length ? [] : [h('button', { type: 'button', className: 'orb state-waiting', style: `left:${star.spots[0].x}px;top:${star.spots[0].y}px;width:${star.size}px;height:${star.size}px`, onclick: add }, icon('plus'), h('span', {}, tr('Thêm nhà')))]));
        const beside = width >= 760, x = beside ? (width - 350) / 2 : width / 2, y = height / 2, at = node && (node.id ? star.spots[spokes.indexOf(node)] : star), scale = node?.id ? 1.3 : 1;
        world.style.transform = node ? `translate(${x - at.x * scale}px,${y - at.y * scale}px) scale(${scale})` : '';
        figures.className = `figures${fresh ? ' fresh' : ''}`;
        Object.assign(figures.style, { left: `${x}px`, top: `${y - 10}px` });
      }
      const list = node ? measures(node) : [], far = Math.min((width >= 760 ? width - 350 : width) / 2 - 42, height / 2 - 66, 190);
      figures.replaceChildren(...list.map((x, i) => {
        const a = i / list.length * 2 * Math.PI - Math.PI / 2;
        return ring(x, { style: `left:${Math.cos(a) * far}px;top:${Math.sin(a) * far}px;animation-delay:${i * 45}ms` });
      }));
      keepFocus(card, () => card.replaceChildren(...node ? about(node) : []));
      card.hidden = !node;
      keepFocus(tally, () => tally.replaceChildren(...Object.keys(LOOKS).toReversed().map(s => { const count = nodes.filter(n => n.state === s).length; return count > 0 && h('button', { type: 'button', className: `state-${s}`, 'aria-pressed': String(only === s), onclick: () => { [only, open] = [only === s ? '' : s, null]; draw(); } }, icon(LOOKS[s][1]), LOOKS[s][0], ' ', h('b', {}, count)); }).filter(Boolean)));
    }

    const about = n => {
      const list = sensorsOf(n), wrong = n.online ? wrongCameras(n) : [], hint = n.state === 'lost' ? tr('Kiểm tra điện và dây mạng ở đó. Có mạng là nó tự nối lại.') : n.state === 'locked' ? tr('Thiết bị ở đó không nối vào được, camera ở đó ngừng.') : n.state === 'waiting' ? tr('Chưa có thiết bị nào nối về. Bấm Cài thiết bị để tải thẻ nhớ cho Raspberry Pi.') : n.version === 'failed' ? whyNot(n) : n.system?.version === 'failed' ? whyNoSystem(n) : n.online && !n.health && n.checked > 0 ? tr('Spoke ở đây chạy bản cũ nên chưa báo sức khoẻ. Nó báo được sau khi cập nhật.') : '';
      return [h('header', {}, h('div', {}, h('h2', { tabIndex: -1 }, nameOf(n)), h('small', { className: `state-${n.state}` }, icon(LOOKS[n.state][1]), says(n))), iconButton('x', tr('Đóng'), () => choose(open))),
        hint && h('p', {}, hint), wrong.length > 0 && h('ul', {}, wrong.slice(0, 3).map(c => h('li', {}, icon('cctv'), h('a', { href: `#/monitor/${encodeURIComponent(c.id)}` }, c.name), h('span', { className: 'lamp bad' }, saysOf(c)))), wrong.length > 3 && h('li', {}, h('small', {}, tr`Và ${wrong.length - 3} camera khác`))),
        list.length > 0 && h('ul', {}, list.map(x => h('li', {}, icon(x.kind === 'online' ? 'plug' : 'activity'), x.name, h('span', { className: `lamp ${mark(x)}` }, reading(x))))),
        h('div', { className: 'row wrap' }, n.state === 'waiting' ? links.main(n, changed) : [updateButton(n, changed) || systemButton(n, changed), h('a', { className: 'button', href: `#/manage/${n.id}` }, tr('Xem chi tiết'))])].filter(Boolean);
    };

    new ResizeObserver(() => { tip.hidden = true; draw(); }).observe(stage); // ends with the stage
    return { el: h('div', { className: 'overview' }, tally, el), update: list => { nodes = list; draw(); } };
  }

  /* ---------- the cameras ---------- */

  const saysOf = c => c.reasons.join(', ') || LOOKS[c.state][0];

  /** Every camera as a round button, those with a problem first. Pressing one opens its figures below. */
  function camerasOfAll() {
    let open = null;
    const grid = h('div', { className: 'lenses' }), tip = h('div', { className: 'brief', hidden: true }), card = h('div', { className: 'about-node', hidden: true }), told = h('div', { className: 'stack' });
    const choose = id => {
      const before = open;
      open = id === before ? null : id;
      tip.hidden = true;
      draw();
      if (open !== null) { card.querySelector('h3').focus({ preventScroll: true }); card.scrollIntoView({ block: 'nearest', behavior: 'smooth' }); } else grid.querySelector(`[data-camera="${CSS.escape(before)}"]`)?.focus({ preventScroll: true });
    };
    const lens = c => {
      const show = e => { if (open !== c.id && (e.type === 'focus' ? e.target.matches(':focus-visible') : e.pointerType === 'mouse')) brief(tip, e.currentTarget, c.name, c.state, saysOf(c), figuresOf(c).slice(0, 3)); }, hide = () => { tip.hidden = true; }, sign = ['lost', 'trouble'].includes(c.state) ? LOOKS[c.state][1] : abroadOf(c).length ? 'globe' : '';
      return h('button', { type: 'button', className: `lens state-${c.state}`, 'data-camera': c.id, 'aria-label': `${c.name}, ${saysOf(c)}${abroadOf(c).length ? `, ${tr('có kết nối ra nước ngoài')}` : ''}`, 'aria-expanded': String(open === c.id), onclick: () => choose(c.id), onpointerenter: show, onfocus: show, onpointerleave: hide, onblur: hide },
        h('i', {}, icon('cctv'), sign && h('i', { className: `flag${c.state === 'lost' ? '' : ' look'}` }, icon(sign))), h('span', {}, c.name));
    };
    const about = c => {
      const { from, until } = state.monitored.data, place = data.nodes.length > 1 && data.nodes.find(n => n.id === c.node);
      return [h('header', {}, h('div', {}, h('h3', { tabIndex: -1 }, c.name), h('small', { className: `state-${c.state}` }, icon(LOOKS[c.state][1]), [saysOf(c), place && nameOf(place)].filter(Boolean).join(' · '))), iconButton('x', tr('Đóng'), () => choose(c.id))),
        rings(c), abroadLine(c), c.points.length > 0 && h('div', {}, presence(c.points, from, until), axis(from, until)),
        h('div', { className: 'row wrap end' }, h('a', { className: 'button', href: cameraHref(c.id) }, tr('Mở camera')), h('a', { className: 'button', href: `#/monitor/${encodeURIComponent(c.id)}` }, tr('Xem chi tiết')))].filter(Boolean);
    };
    const el = h('section', { className: 'card overview lit', hidden: true, onkeydown: e => { if (e.key === 'Escape' && open !== null) { e.stopPropagation(); choose(open); } } });
    function draw(problem) {
      if (!state.monitored) {
        if (problem) { el.hidden = false; el.replaceChildren(h('h2', {}, icon('cctv'), tr('Sức khoẻ camera')), h('p', { className: 'failed' }, icon('triangle-alert'), h('span', {}, problem))); }
        return;
      }
      const { cameras, router, flows } = state.monitored.data, order = Object.keys(LOOKS), list = cameras.toSorted((a, b) => order.indexOf(a.state) - order.indexOf(b.state) || a.name.localeCompare(b.name, locale)), chosen = list.find(c => c.id === open);
      if (!chosen) open = null;
      el.hidden = !list.length;
      if (grid.parentElement !== el) el.replaceChildren(h('h2', {}, icon('cctv'), tr('Sức khoẻ camera'), helpLink('monitor')), grid, card, told, tip);
      keepFocus(grid, () => grid.replaceChildren(...list.map(lens)));
      keepFocus(card, () => card.replaceChildren(...chosen ? about(chosen) : []));
      card.hidden = !chosen;
      told.replaceChildren(...[router?.error, flows?.error].filter(Boolean).map(text => h('p', { className: 'failed' }, icon('triangle-alert'), h('span', {}, text, ' ', h('a', { href: '#/settings/router' }, tr('Mở cài đặt router'))))));
      told.hidden = !told.firstChild;
    }
    return { el, draw };
  }

  /* ---------- versions ---------- */

  const VERSIONS = { '': tr('Chưa rõ'), current: tr('Bản mới nhất'), waiting: tr('Chờ cập nhật'), updating: tr('Đang cập nhật'), failed: tr('Chưa cập nhật được') };
  const whyNot = n => (!n.online ? tr('Spoke chưa nối lại sau khi cập nhật. Các nhà khác tạm giữ bản cũ.') : /not signed/.test(n.failure) ? tr('Bản mới không có chữ ký của Buddy Vision nên Spoke không nhận. Bản cũ vẫn chạy.') : /cannot reach the hub/.test(n.failure) ? tr('Bản mới không gọi được về máy chủ từ nơi đó. Bản cũ vẫn chạy.') : tr('Bản mới chưa cài được ở đó. Bản cũ vẫn chạy.'));
  const updateButton = (n, changed) => n.online && ['waiting', 'failed'].includes(n.version) && button('refresh-cw', n.version === 'failed' ? tr('Thử lại') : tr('Cập nhật ngay'), async e => {
    const c = e.currentTarget;
    if (await confirm(tr`Cập nhật Spoke ở ${n.name}?`, tr('Cập nhật'), tr('Camera ở đó ngắt trong khoảng một phút. Nếu bản mới không gọi được về đây, Spoke giữ bản cũ.'))) { await run(c, () => api('POST', `/api/nodes/${n.id}/update`), tr('Đã bắt đầu cập nhật')); changed(); }
  }, { 'aria-label': tr`Cập nhật Spoke ở ${n.name}` });

  // The system on a memory card. A new one is tried once, and the Pi goes back to the old one by itself.
  const systemBehind = n => !!n.system && ['waiting', 'updating', 'failed'].includes(n.system.version);
  const whyNoSystem = n => (/went back/.test(n.system.failure) ? tr('Hệ điều hành mới không chạy tốt ở đó. Spoke đã tự quay lại bản cũ.') : /not signed/.test(n.system.failure) ? tr('Hệ điều hành mới không có chữ ký của Buddy Vision nên Spoke không nhận. Bản cũ vẫn chạy.') : /no room/.test(n.system.failure) ? tr('Thẻ nhớ ở đó không đủ chỗ cho hệ điều hành mới. Bản cũ vẫn chạy.') : tr('Hệ điều hành mới chưa cài được ở đó. Bản cũ vẫn chạy.'));
  const systemButton = (n, changed, listed) => n.online && n.version !== 'updating' && systemBehind(n) && n.system.version !== 'updating' && button('refresh-cw', n.system.version === 'failed' ? (listed ? tr('Thử lại') : tr('Thử lại hệ điều hành')) : listed ? tr('Cập nhật ngay') : tr('Cập nhật hệ điều hành'), async e => {
    const c = e.currentTarget;
    if (await confirm(tr`Cập nhật hệ điều hành ở ${n.name}?`, tr('Cập nhật'), tr('Spoke khởi động lại để thử bản mới, camera ở đó ngắt vài phút. Nếu bản mới không nối về đây trong 10 phút, Spoke tự quay lại bản cũ.'))) { await run(c, () => api('POST', `/api/nodes/${n.id}/system`), tr('Đã bắt đầu cập nhật')); changed(); }
  }, { 'aria-label': tr`Cập nhật hệ điều hành ở ${n.name}` });

  /** Who still waits for a new version shows on the map. */
  function versions(spokes, changed) {
    const on = h('input', { type: 'checkbox', className: 'switch', checked: data.byItself, onchange: async () => { await run(on, () => api('PUT', '/api/nodes/updates', { byItself: on.checked })); changed(); } }), joined = spokes.filter(n => n.joinedAt > 0 && !n.lockedAt), behind = joined.filter(n => n.version !== 'current' || systemBehind(n)).length;
    return h('section', { className: 'card' }, h('h2', {}, icon('refresh-cw'), tr('Cập nhật Spoke')),
      h('label', { className: 'line' }, h('span', {}, tr('Tự cập nhật')), on),
      joined.length > 0 && h('p', { className: `told${behind ? '' : ' ok'}` }, icon(behind ? 'arrow-down' : 'check'), h('span', {}, behind ? tr`${behind} nơi chờ bản mới. Một nhà cập nhật trước, chạy ổn thì các nhà khác mới theo.` : tr('Mọi Spoke đang chạy bản mới nhất.'))));
  }

  /* ---------- sensors ---------- */

  const old = x => x.at > 0 && Date.now() / 1000 - x.at > 900, mark = x => (old(x) ? 'off' : yesNo(x) && !alarming(x) ? { high: 'on', ok: 'off' }[x.state] ?? 'off' : SENSED[x.state][0]);
  function reading(x) {
    const text = SENSED[x.state][1], value = yesNo(x) ? told(x) ?? text : x.kind === 'online' ? (x.state === 'ok' ? tr('Đang hoạt động') : text) : x.state === 'silent' || !x.state ? text : `${amount(x.value, x.unit)}${x.state === 'ok' ? '' : `, ${text.toLowerCase()}`}`;
    return old(x) ? tr`${value}, đo ${when(x.at)}` : value;
  }

  function sensorRow(x, changed) {
    return h('li', {}, icon(signOf(x)), h('div', {}, h('strong', {}, x.name), h('small', {}, h('span', { className: `lamp ${mark(x)}` }, reading(x)))),
      iconButton('pencil', tr`Sửa ${x.name}`, () => editSensor(x, changed)),
      iconButton('trash-2', tr`Gỡ ${x.name}`, async e => { const c = e.currentTarget; if (await confirm(tr`Gỡ ${x.name}?`, tr('Gỡ'), tr('Số đã ghi của cảm biến này cũng bị xoá.'))) { await run(c, () => api('DELETE', `/api/sensors/${x.id}`), tr('Đã gỡ cảm biến')); changed(); } }));
  }

  const limits = next => {
    const box = key => h('input', { type: 'number', step: 'any', value: next[key] ?? '', oninput: e => { next[key] = e.target.value === '' ? null : e.target.valueAsNumber; } });
    return h('div', { className: 'pair' }, field(tr('Báo khi thấp hơn'), box('low'), tr('Để trống nếu không cần.')), field(tr('Báo khi cao hơn'), box('high'), tr('Để trống nếu không cần.')));
  };

  function editSensor(x, changed) {
    const next = { ...x }, save = h('button', { className: 'primary' }, tr('Lưu')), name = h('input', { type: 'text', value: x.name, required: true, maxLength: 60 }), unit = h('input', { type: 'text', value: x.unit, maxLength: 12 });
    const el = dialog(tr('Sửa cảm biến'), h('form', { className: 'stack', onsubmit: e => {
      e.preventDefault();
      run(save, async () => { await api('PUT', `/api/sensors/${x.id}`, { ...next, name: name.value, unit: unit.value }); el.close(); changed(); }, tr('Đã lưu cảm biến'));
    } }, x.kind !== 'online' && !yesNo(x) ? [h('div', { className: 'pair' }, field(tr('Tên gọi'), name), field(tr('Đơn vị'), unit)), limits(next)] : field(tr('Tên gọi'), name), h('div', { className: 'row end' }, save)), undefined, { guarded: true });
  }

  /** Where, which device, what of it. The device is chosen from those found there, so nobody has to know an address. */
  function addSensor(nodeID, changed) {
    const places = data.nodes.filter(n => n.online), next = { node: nodeID ?? 0, kind: 'online', mac: '', address: '', path: '', field: '', low: null, high: null };
    const name = h('input', { type: 'text', required: true, maxLength: 60, placeholder: tr('Kho lạnh') }), unit = h('input', { type: 'text', maxLength: 12, placeholder: '°C' });
    const which = h('div', { className: 'stack' }), what = h('div', { className: 'stack' }), save = h('button', { className: 'primary', disabled: true }, tr('Lưu'));
    let turn = 0;
    const ready = () => { save.disabled = !next.address || (next.kind === 'number' && !next.field); };
    let modbus = false, choosing = () => measure();
    /** What was read, to choose one of. */
    const choose = (list, label, start, more) => {
      const pick = i => { const n = list[i]; next.field = n?.field ?? ''; next.path = n?.path ?? ''; unit.value = n?.unit ?? unitOf(next.field); ready(); };
      pick(start);
      return [field(label, select(list.map((n, i) => [String(i), `${sayField(n)}: ${figure(n.value, 2)}${n.unit ? ` ${n.unit}` : ''}`]), String(start), v => pick(+v))), more, h('div', { className: 'pair' }, field(tr('Tên gọi'), name), field(tr('Đơn vị'), unit)), limits(next)].filter(Boolean);
    };
    const measure = () => {
      if (next.kind === 'online') { what.replaceChildren(field(tr('Tên gọi'), name)); return ready(); }
      const found = h('div', { className: 'stack' }), clear = () => { next.field = ''; found.replaceChildren(); ready(); };
      clear();
      if (modbus) return measureModbus(found, clear);
      const path = h('input', { type: 'text', spellcheck: false, placeholder: '/rpc/Shelly.GetStatus', maxLength: 300, oninput: clear });
      what.replaceChildren(h('p', { className: 'muted' }, tr('Dùng được với thiết bị trả lời JSON qua HTTP trong mạng, như Shelly và Tasmota.')),
        h('details', {}, h('summary', {}, tr('Thiết bị loại khác')), field(tr('Đường dẫn tới số đo'), path, tr('Để trống với Shelly và Tasmota.'))),
        h('div', { className: 'row' }, button('search', tr('Đọc thử'), e => run(e.currentTarget, async () => {
          if (!next.address) return name.focus();
          const list = await api('POST', `/api/nodes/${next.node}/numbers`, { address: next.address, path: path.value.trim() });
          found.replaceChildren(...choose(list, tr('Theo dõi số nào'), Math.max(0, list.findIndex(n => unitOf(n.field)))));
        }))), found);
    };
    /** Meters that the app knows show their numbers by themselves. For all others the register from the manual is enough. */
    const measureModbus = (found, clear) => {
      const box = (more = {}) => h('input', { type: 'text', inputMode: 'numeric', spellcheck: false, maxLength: 6, oninput: clear, ...more });
      const station = box({ value: '1', maxLength: 3 }), register = box({ placeholder: '40101' });
      let table = '', divide = 1;
      what.replaceChildren(h('div', { className: 'row between' }, h('p', { className: 'muted' }, tr('App chỉ đọc, không bao giờ ghi vào máy. Đồng hồ điện Eastron, Chint, ABB, Orno và inverter điện mặt trời theo SunSpec thì tự hiện số đo.')), helpLink('modbus')),
        field(tr('Số trạm'), station, tr('Thường là 1. Có bộ chuyển RS485 thì mỗi thiết bị một số.')),
        h('details', {}, h('summary', {}, tr('Thiết bị loại khác')), h('div', { className: 'pair' }, field(tr('Số thanh ghi'), register, tr('Xem trong tài liệu của thiết bị.')),
          field(tr('Bảng'), select([['', tr('Theo số thanh ghi')], ['holding', 'Holding (4x)'], ['input', 'Input (3x)'], ['discrete', 'Discrete (1x)'], ['coil', 'Coil (0x)']], '', v => { table = v; clear(); })))),
        h('div', { className: 'row' }, button('search', tr('Đọc thử'), e => run(e.currentTarget, async () => {
          if (!next.address) return name.focus();
          const one = register.value.trim();
          const list = await api('POST', `/api/nodes/${next.node}/numbers`, { address: next.address, path: `modbus:${station.value.trim()}${one && `/${table && `${table}/`}${one}`}` });
          if (!one) return found.replaceChildren(...choose(list, tr('Theo dõi số nào'), 0));
          const show = () => {
            const at = list.findIndex(n => n.field.split('/')[2] === kind);
            found.replaceChildren(...choose(list.map(n => (divide === 1 ? n : { ...n, field: `${n.field}/${1 / divide}`, value: n.value / divide })), tr('Số nào giống trên màn hình của thiết bị'), Math.max(0, at),
              table !== 'coil' && table !== 'discrete' && field(tr('Chia cho'), select([1, 10, 100, 1000].map(n => [String(n), String(n)]), String(divide), v => { divide = +v; kind = next.field.split('/')[2]; show(); }), tr('Nhiều máy gửi 2301 để nói 230,1.'))));
          };
          let kind = '';
          show();
        }))), found);
    };
    const find = async () => {
      const mine = ++turn;
      next.address = next.mac = '';
      const typed = h('input', { type: 'text', inputMode: 'decimal', spellcheck: false, placeholder: '192.168.1.50', oninput: e => { next.address = e.target.value.trim(); next.mac = ''; next.field = ''; measure(); } }), byHand = h('div', { hidden: true }, field(tr('Địa chỉ trong mạng đó'), typed));
      choosing = measure;
      which.replaceChildren(h('p', { className: 'loading', role: 'status' }, tr('Đang tìm thiết bị trong mạng, khoảng 10 giây')));
      measure();
      let list = [], problem;
      try { list = await api('GET', `/api/nodes/${next.node}/devices`); } catch (error) { problem = error.message; }
      if (mine !== turn) return;
      const pick = v => { const d = list[+v]; byHand.hidden = !!d; next.address = d?.address ?? typed.value.trim(); next.mac = d?.mac ?? ''; measure(); };
      const first = () => String(modbus ? Math.max(0, list.findIndex(d => d.modbus)) : 0);
      which.replaceChildren(...[problem && h('p', { className: 'failed' }, icon('triangle-alert'), h('span', {}, problem)),
        field(tr('Thiết bị nào'), select([...list.map((d, i) => [String(i), [d.camera || d.maker || tr('Chưa rõ hãng'), d.address, d.modbus && 'Modbus'].filter(Boolean).join(', ')]), ['hand', tr('Nhập địa chỉ')]], list.length ? first() : 'hand', pick), list.length ? tr`Thấy ${list.length} thiết bị. Thiết bị đổi địa chỉ thì app tự tìm lại.` : tr('Không thấy thiết bị nào. Bạn vẫn nhập được địa chỉ.')), byHand].filter(Boolean));
      pick(list.length ? first() : 'hand');
      choosing = () => { const to = which.querySelector('select'); if (modbus && list.some(d => d.modbus) && to.value !== 'hand' && !list[+to.value].modbus) pick(to.value = first()); else measure(); };
    };
    const el = dialog(tr('Thêm cảm biến'), h('form', { className: 'stack', onsubmit: e => {
      e.preventDefault();
      run(save, async () => { await api('POST', '/api/sensors', { ...next, name: name.value, unit: unit.value }); el.close(); changed(); }, tr('Đã thêm cảm biến'));
    } }, places.length > 1 && field(tr('Ở đâu'), select(places.map(n => [String(n.id), nameOf(n)]), String(next.node), v => { next.node = +v; find(); })), which,
    field(tr('Theo dõi gì'), select([['online', tr('Thiết bị còn hoạt động không')], ['number', tr('Một số đo, như nhiệt độ')], ['modbus', tr('Một số đo qua Modbus, như đồng hồ điện')]], next.kind, v => { modbus = v === 'modbus'; next.kind = modbus ? 'number' : v; choosing(); })), what, h('p', { className: 'info' }, tr('Cảm biến cửa, rò nước, khói và thiết bị Zigbee thì nối qua cổng thiết bị.'), ' ', h('a', { href: '#/settings/gadgets' }, tr('Mở cổng thiết bị'))), h('div', { className: 'row end' }, save)), () => { turn++; }, { guarded: true });
    find();
  }

  const sensorCard = (list, nodeID, changed) => h('section', { className: 'card' }, h('h2', {}, icon('activity'), tr('Cảm biến'), helpLink('sensors')),
    nodeID !== undefined && h('p', { className: 'muted' }, tr('Hub và Spoke tự theo dõi thiết bị trong mạng của mình: máy còn chạy không, kho lạnh bao nhiêu độ. Có chuyện thì quản trị viên nhận thông báo.')),
    list.length > 0 && (nodeID === undefined ? h('ul', { className: 'readings' }, list.map(x => h('li', {}, h('a', { href: `#/manage/${x.node}` }, icon(signOf(x)), h('span', {}, x.name), h('small', { className: `lamp ${mark(x)}` }, reading(x)))))) : h('ul', { className: 'people' }, list.map(x => sensorRow(x, changed)))),
    h('div', { className: 'row end' }, button('plus', tr('Thêm cảm biến'), () => addSensor(nodeID, changed))));

  /* ---------- one node ---------- */

  /* Whether the spoke there finds people by itself while it is cut off, see spoke/finder.go. */
  const WHY = { refused: tr('Bản tải về không đúng chữ ký hoặc cũ hơn bản đã có.'), fetch: tr('Chưa tải được từ Hub.'), run: tr('Phần nhận ra người không chạy được trên máy này.'), slow: tr('Máy này quá chậm, không trả lời trong một phút.') };
  const finding = (n, f, changed) => h('div', {}, ...f.state === 'ready' ? [f.seconds ? tr`Tự nhận ra người, ${figure(f.seconds, 1)} giây mỗi ảnh` : tr('Tự nhận ra người')]
    : f.state === 'fetching' ? [tr('Đang tải phần nhận ra người')] : f.state === 'unsupported' ? [tr('Máy này không tự nhận ra người được')]
    : [h('p', { className: 'failed', title: f.error }, icon('triangle-alert'), h('span', {}, tr('Chưa tự nhận ra người được.'), ' ', WHY[f.why])), button('refresh-cw', tr('Thử lại'), async e => { await run(e.currentTarget, () => api('POST', `/api/nodes/${n.id}/finder`), tr('Đang thử lại')); changed(); })], ' ', helpLink('alone'));

  function details(n, past, changed, pair) {
    const x = n.health, [text, sign] = LOOKS[n.state], given = { given: n.id ? n.setupAt && tr`Đã nhận ${when(n.setupAt)}` : tr('Nằm ở đây'), waiting: tr('Nhận khi nối lại'), failed: tr('Chưa nhận') }[n.setup];
    const rows = [...(n.online ? [n.id > 0 && [tr('Trả lời'), delay(n.delay)], [tr('Bộ xử lý'), percent(x?.cpu)], [tr('Bộ nhớ'), percent(x?.memory)], [tr('Ổ đĩa'), percent(x?.disk)], [tr('Nhiệt độ'), degrees(x?.temperature)]] : []),
      x?.uptime > 0 && [tr('Máy bật được'), long(x.uptime)], n.id > 0 && n.online && [tr('Gửi về Hub'), speed(n.traffic)], [tr('Camera'), String(n.cameras)], n.host && [tr('Máy'), n.host], n.networks.length > 0 && [tr('Mạng ở đó'), n.networks.join(', ')],
      n.id > 0 && [tr('Phiên bản'), VERSIONS[n.version]], n.system && [tr('Hệ điều hành'), `${VERSIONS[n.system.version]}, ${new Date(n.system.built * 1000).toLocaleDateString(locale)}`], n.id > 0 && n.alone && [tr('Khi mất mạng'), [n.alone.cameras ? tr`Tự nghe ${n.alone.cameras} camera, chạy ${n.alone.flows} luồng` : h('a', { href: '#/settings/rules' }, tr('Chưa tự làm gì')), n.finder && finding(n, n.finder, changed)].filter(Boolean)], [tr('Dữ liệu từ Hub'), given]].filter(Boolean);
    const list = sensorsOf(n), some = key => past?.points.some(p => p[key] !== null), chart = (title, points, series, unit) => h('section', {}, h('h3', {}, title), lines(points, past.from, past.until, series, unit), axis(past.from, past.until));
    const charts = past ? [
      (some('cpu') || some('memory')) && chart(tr('Bộ xử lý và bộ nhớ'), past.points, [{ key: 'cpu', name: 'one', text: tr('Bộ xử lý') }, { key: 'memory', name: 'two', text: tr('Bộ nhớ') }], percent),
      some('delay') && chart(tr('Thời gian trả lời'), past.points, [{ key: 'delay', name: 'one', text: tr('Trả lời') }], delay),
      some('temperature') && chart(tr('Nhiệt độ máy'), past.points, [{ key: 'temperature', name: 'one', text: tr('Nhiệt độ') }], degrees),
      some('traffic') && chart(tr('Gửi về Hub'), past.points, [{ key: 'traffic', name: 'one', text: tr('Gửi') }], speed),
      ...list.filter(s => s.kind !== 'online' && !yesNo(s) && past.sensors[s.id]?.some(p => p.value !== null)).map(s => chart(s.name, past.sensors[s.id], [{ key: 'value', name: 'one', text: s.name }], v => amount(v, s.unit)))].filter(Boolean) : [];
    return [h('section', { className: `card state-${n.state}` }, h('p', { className: 'who' }, icon(sign), h('strong', {}, n.reasons.join(', ') || text), n.id > 0 && n.joinedAt > 0 && helpLink('lock')),
      n.state === 'locked' && h('p', { className: 'info', role: 'status' }, tr`Khoá từ ${when(n.lockedAt)}.`, ' ', tr('Thiết bị ở đó không nối vào được, camera ở đó ngừng.'), ' ', tr('Mất hẳn thiết bị thì bấm Thay thiết bị, rồi đổi mật khẩu các camera ở đó.')),
      n.state === 'lost' && h('p', { className: 'info', role: 'status' }, tr`Lần cuối thấy ${when(n.lastSeen)}. Kiểm tra thiết bị ở đó còn điện và còn dây mạng không. Khi có mạng lại, nó tự nối trong vòng một phút.`),
      n.state === 'waiting' ? h('p', { className: 'info' }, tr('Chưa có thiết bị nào nối về. Bấm Cài thiết bị để tải thẻ nhớ cho Raspberry Pi.')) : h('div', { className: 'about' }, h('dl', {}, rows.map(([what, value]) => h('div', {}, h('dt', {}, what), h('dd', {}, value))))),
      n.online && !x && n.checked > 0 && h('p', { className: 'muted' }, tr('Spoke ở đây chạy bản cũ nên chưa báo sức khoẻ. Nó báo được sau khi cập nhật.')),
      n.version === 'failed' && h('p', { className: 'failed' }, icon('triangle-alert'), h('span', {}, whyNot(n))),
      n.system?.version === 'failed' && h('p', { className: 'failed' }, icon('triangle-alert'), h('span', {}, whyNoSystem(n))),
      n.id > 0 ? h('div', { className: 'row wrap end' }, links.actions(n, changed, () => { location.hash = '#/manage'; }), n.setup === 'failed' && button('refresh-cw', tr('Gửi lại'), async e => { await run(e.currentTarget, () => api('POST', `/api/nodes/${n.id}/setup`), tr('Spoke đã nhận dữ liệu')); changed(); }), updateButton(n, changed), systemButton(n, changed), links.main(n, changed))
        : h('div', { className: 'row end' }, h('a', { className: 'button', href: '#/settings/update' }, tr('Cập nhật máy chủ')))),
    !n.id && pair.el, n.state !== 'waiting' && sensorCard(list, n.id, changed), charts.length > 0 && h('section', { className: 'card' }, h('h2', {}, icon('history'), tr('Theo thời gian')), h('div', { className: 'charts' }, charts))].filter(Boolean);
  }

  /* ---------- the page ---------- */

  function page(main, id) {
    const box = h('div', { className: 'monitor' }, h('p', { className: 'loading' }, tr('Đang tải'))), one = id !== undefined && id !== '';
    let past, period = '1', asked = 0, measured = 0, turn = 0;
    const changed = () => reload(true), add = () => links.add(changed), star = !one && starOf(changed, add), cameras = !one && camerasOfAll(), rest = h('div', { className: 'monitor' }), pair = second();
    const draw = () => {
      const n = data.nodes.find(x => String(x.id) === id), spokes = data.nodes.slice(1);
      if (one && n) main.querySelector('h1').textContent = nameOf(n);
      if (one) return void keepFocus(box, () => box.replaceChildren(...n ? details(n, past, changed, pair) : [empty('router', tr('Không tìm thấy nơi này'), tr('Có thể nó đã bị gỡ.'), h('a', { className: 'button', href: '#/manage' }, tr('Về Quản trị')))]));
      if (!star.el.isConnected) box.replaceChildren(star.el, cameras.el, rest);
      star.update(data.nodes);
      cameras.draw();
      keepFocus(rest, () => rest.replaceChildren(pair.el, ...spokes.length ? [fit(h('div', {}, sensorCard(data.sensors, undefined, changed), versions(spokes, changed)), 320)] : [h('p', { className: 'muted' }, tr('Chưa có Spoke nào. Cắm một Raspberry Pi 4 ở nhà, văn phòng hoặc nhà xưởng khác, nó tự nối về đây.')), sensorCard(data.sensors, undefined, changed)]));
    };
    // The cameras are measured every half minute, and the map does not wait for them.
    const measure = async () => {
      if (one || Date.now() - measured < 29000) return;
      measured = Date.now();
      try { state.monitored = { period: '1', data: await api('GET', '/api/monitor?days=1') }; if (data && box.isConnected) draw(); } catch (error) { measured = 0; cameras.draw(error.message); } // the next tick tries again
    };
    const reload = async force => {
      if (!force && (document.querySelector('dialog[open]') || box.querySelector('.tip:not([hidden])'))) return;
      const mine = ++turn;
      asked = Date.now();
      measure();
      if (!+id) pair.load();
      try {
        const [, history] = await Promise.all([load(), one ? api('GET', `/api/nodes/${encodeURIComponent(id)}/history?days=${period}`) : undefined]);
        if (mine !== turn || !box.isConnected) return;
        past = history;
        draw();
      } catch (error) {
        if (mine === turn && !data) box.replaceChildren(empty('wifi-off', tr('Chưa tải được dữ liệu'), error.message, again(() => reload(true))));
      }
    };
    const pick = one && select([['1', tr('24 giờ qua')], ['7', tr('7 ngày qua')]], period, v => { period = v; reload(true); }, { 'aria-label': tr('Khoảng thời gian') });
    const top = one ? heading(tr('Quản trị'), pick) : heading([tr('Quản trị'), helpLink('manage')], button('plus', tr('Thêm nhà'), add, { className: 'primary' }));
    if (one) top.firstChild.replaceWith(h('div', { className: 'row' }, h('a', { className: 'button plain square', href: '#/manage', 'aria-label': tr('Về Quản trị'), title: tr('Về Quản trị') }, icon('arrow-left')), h('h1', {}, tr('Quản trị'))));
    main.replaceChildren(top, box);
    if (data) draw();
    reload(true);
    return { tick: () => { if (Date.now() - asked > 14000) reload(); } };
  }

  return { page, rings, abroadLine };
}
