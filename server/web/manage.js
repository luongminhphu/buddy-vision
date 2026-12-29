// Quản trị, for admins: this server (the hub), the devices in other homes (the spokes), and what they watch there.
// How a home gets connected is in spokes.js. The parts of the page come from app.js, which hands them over once.
import { icon } from './icons.js';
import { locale, tr } from './i18n.js';

const LOOKS = { lost: [tr('Mất kết nối'), 'wifi-off'], trouble: [tr('Cần xem'), 'triangle-alert'], waiting: [tr('Chờ cắm thiết bị'), 'history'], unknown: [tr('Chưa đo'), 'ellipsis'], good: [tr('Ổn định'), 'check'] };
const SENSED = { '': ['off', tr('Chưa đo')], ok: ['on', tr('Bình thường')], low: ['bad', tr('Thấp hơn mức')], high: ['bad', tr('Cao hơn mức')], silent: ['bad', tr('Không trả lời')] };
const UNITS = [[/(tC|temperature|temp)$/i, '°C'], [/(rh|humidity|percent)$/i, '%'], [/(apower|power)$/i, 'W'], [/voltage$/i, 'V'], [/current$/i, 'A'], [/pressure$/i, 'hPa']];
/** The unit that a device most likely means, from what it calls the number. */
export const unitOf = path => UNITS.find(([x]) => x.test(path))?.[1] ?? '';

const PLACES = [[/xưởng|nhà máy|factory|plant|workshop/i, 'factory'], [/(^|\s)kho(\s|$)|warehouse|depot/i, 'warehouse'], [/văn phòng|công ty|chi nhánh|cửa hàng|quán|office|branch|company|shop|store/i, 'building-2'], [/vườn|trang trại|garden|farm/i, 'trees']];
/** The picture for a place, from the name that people gave it. */
export const pictureOf = name => PLACES.find(([x]) => x.test(name.normalize()))?.[1] ?? 'house';

/**
 * A star: the hub in the middle and `count` spokes around it, in up to three rings so that they never touch.
 * Every spot is the middle of a circle `size` wide, `angle` is where it stands seen from the hub.
 */
export function around(count, width, height) {
  const narrow = width < 600, rings = [[1], [1, .64], [1, .76, .52]][count <= 8 ? 0 : count <= 18 ? 1 : 2], size = (narrow ? [54, 38, 30] : [70, 52, 44])[rings.length - 1], hub = size * 1.1 + 24;
  const x = width / 2, y = height / 2 - 14, across = Math.min(x - size / 2 - (narrow ? 20 : 48), height * .75), up = y - size / 2 - (narrow ? 30 : 32);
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

export default function manageOf({ h, button, iconButton, field, select, empty, api, run, section, confirm, dialog, when, fit, state, helpLink, heading, again, keepFocus, lines, axis, delay, speed, figure, links }) {
  let data; // the last answer, so that going to one node and back shows something at once
  const nameOf = n => (n.id === 0 ? 'Hub' : n.name);
  const percent = v => (v === null || v === undefined ? tr('Chưa rõ') : `${figure(v, 0)}%`), degrees = v => (v === null || v === undefined ? tr('Chưa rõ') : `${figure(v, 0)} °C`);
  const amount = (v, unit) => (v === null ? tr('Chưa rõ') : [figure(v, 1), unit].join(unit === '%' ? '' : ' ').trim());
  const sensorsOf = n => data.sensors.filter(x => x.node === n.id);
  const long = s => (s >= 172800 ? tr`${Math.floor(s / 86400)} ngày` : s >= 7200 ? tr`${Math.floor(s / 3600)} giờ` : tr`${Math.max(1, Math.floor(s / 60))} phút`);
  const load = async () => { data = await api('GET', '/api/nodes'); };

  /* ---------- the map ---------- */

  const says = n => n.reasons.join(', ') || (n.state === 'lost' ? tr`Mất kết nối từ ${when(n.lastSeen)}` : LOOKS[n.state][0]);
  const wrongSensor = n => sensorsOf(n).some(x => ['low', 'high', 'silent'].includes(x.state));

  /** What is measured there: a picture, a name, the value, how full its ring is, and if it is too much. */
  function measures(n) {
    const x = n.health, spokes = data.nodes.slice(1), there = spokes.filter(s => s.online).length;
    if (!n.online) return [];
    return [...x ? [['cpu', tr('Bộ xử lý'), x.cpu, percent, 90], ['memory-stick', tr('Bộ nhớ'), x.memory, percent, 90], ['hard-drive', tr('Ổ đĩa'), x.disk, percent, 90], ['thermometer', tr('Nhiệt độ'), x.temperature, degrees, 80]].filter(m => m[2] !== null && m[2] !== undefined).map(([sign, name, v, text, limit]) => [sign, name, text(v), v, v >= limit]) : [],
      ...n.id ? [n.delay !== null && ['gauge', tr('Trả lời'), delay(n.delay), n.delay / 5, n.delay >= 500]] : [spokes.length > 0 && ['activity', tr('Đang nhận'), speed(spokes.reduce((sum, s) => sum + (s.traffic ?? 0), 0)), 100], spokes.length > 0 && ['router', tr('Đang nối'), `${there}/${spokes.length}`, there / spokes.length * 100]],
      ['cctv', 'Camera', String(n.cameras), 100]].filter(Boolean);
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
      const sign = ['lost', 'trouble'].includes(n.state) ? LOOKS[n.state][1] : n.version === 'failed' || n.system?.version === 'failed' ? 'refresh-cw' : wrongSensor(n) ? 'activity' : n.version === 'waiting' || n.version === 'updating' || systemBehind(n) ? 'arrow-down' : '';
      return sign && h('i', { className: `flag${sign === 'arrow-down' ? ' fresh' : n.state === 'lost' ? '' : ' look'}` }, icon(sign));
    };
    const brief = (n, to) => {
      const list = measures(n).filter(([sign]) => ['cpu', 'thermometer', n.id ? 'gauge' : 'activity'].includes(sign)), at = to.getBoundingClientRect(), box = stage.getBoundingClientRect();
      tip.replaceChildren(h('strong', {}, nameOf(n)), h('small', { className: `state-${n.state}` }, icon(LOOKS[n.state][1]), says(n)), ...list.length ? [h('p', {}, list.map(([sign, , text]) => h('span', {}, icon(sign), text)))] : []);
      tip.hidden = false;
      const over = at.top - box.top - tip.offsetHeight - 8;
      tip.style.left = `${Math.max(8, Math.min(box.width - tip.offsetWidth - 8, at.left - box.left + at.width / 2 - tip.offsetWidth / 2))}px`;
      tip.style.top = `${over < 4 ? at.bottom - box.top + 8 : over}px`;
    };
    const spot = (n, at, size, crowded) => {
      const show = e => { if (open === null && (e.type === 'focus' ? e.target.matches(':focus-visible') : e.pointerType === 'mouse')) brief(n, e.currentTarget); }, hide = () => { tip.hidden = true; };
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
      const spokes = nodes.slice(1), star = around(Math.max(1, spokes.length), width, height), looks = JSON.stringify([width, height, open, only, nodes.map(n => [n.id, n.name, n.state, n.reasons, n.version, n.system?.version, wrongSensor(n)])]);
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
      figures.replaceChildren(...list.map(([sign, name, text, part, wrong], i) => {
        const a = i / list.length * 2 * Math.PI - Math.PI / 2;
        return h('div', { className: `${wrong ? 'wrong' : ''}${text.length > 7 ? ' long' : ''}`, style: `left:${Math.cos(a) * far}px;top:${Math.sin(a) * far}px;animation-delay:${i * 45}ms` }, h('dt', {}, name), h('dd', {}, svg('svg', { viewBox: '-39 -39 78 78', 'aria-hidden': 'true' }, svg('circle', { r: 36 }), svg('circle', { r: 36, pathLength: 100, 'stroke-dasharray': `${Math.max(1, Math.min(100, part))} 101`, transform: 'rotate(-90)' })), icon(sign), text));
      }));
      keepFocus(card, () => card.replaceChildren(...node ? about(node) : []));
      card.hidden = !node;
      keepFocus(tally, () => tally.replaceChildren(...Object.keys(LOOKS).toReversed().map(s => { const count = nodes.filter(n => n.state === s).length; return count > 0 && h('button', { type: 'button', className: `state-${s}`, title: LOOKS[s][0], 'aria-label': `${LOOKS[s][0]}: ${count}`, 'aria-pressed': String(only === s), onclick: () => { [only, open] = [only === s ? '' : s, null]; draw(); } }, icon(LOOKS[s][1]), h('b', {}, count)); }).filter(Boolean)));
    }

    const about = n => {
      const list = sensorsOf(n), hint = n.state === 'lost' ? tr('Kiểm tra điện và dây mạng ở đó. Có mạng là nó tự nối lại.') : n.state === 'waiting' ? tr('Chưa có thiết bị nào nối về. Bấm Cài thiết bị để tải thẻ nhớ cho Raspberry Pi.') : n.version === 'failed' ? whyNot(n) : n.system?.version === 'failed' ? whyNoSystem(n) : n.online && !n.health && n.checked > 0 ? tr('Spoke ở đây chạy bản cũ nên chưa báo sức khoẻ. Nó báo được sau khi cập nhật.') : '';
      return [h('header', {}, h('div', {}, h('h2', { tabIndex: -1 }, nameOf(n)), h('small', { className: `state-${n.state}` }, icon(LOOKS[n.state][1]), says(n))), iconButton('x', tr('Đóng'), () => choose(open))),
        hint && h('p', {}, hint), list.length > 0 && h('ul', {}, list.map(x => h('li', {}, icon(x.kind === 'online' ? 'plug' : 'activity'), x.name, h('span', { className: `lamp ${mark(x)}` }, reading(x))))),
        h('div', { className: 'row wrap' }, n.state === 'waiting' ? links.main(n, changed) : [updateButton(n, changed) || systemButton(n, changed), h('a', { className: 'button', href: `#/manage/${n.id}` }, tr('Xem chi tiết'))])].filter(Boolean);
    };

    new ResizeObserver(() => { tip.hidden = true; draw(); }).observe(stage); // ends with the stage
    return { el: h('div', { className: 'overview' }, tally, el), update: list => { nodes = list; draw(); } };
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
    const on = h('input', { type: 'checkbox', className: 'switch', checked: data.byItself, onchange: async () => { await run(on, () => api('PUT', '/api/nodes/updates', { byItself: on.checked })); changed(); } }), joined = spokes.filter(n => n.joinedAt > 0), behind = joined.filter(n => n.version !== 'current' || systemBehind(n)).length;
    return h('section', { className: 'card' }, h('h2', {}, icon('refresh-cw'), tr('Cập nhật Spoke')),
      h('label', { className: 'line' }, h('span', {}, tr('Tự cập nhật')), on),
      joined.length > 0 && h('p', { className: `told${behind ? '' : ' ok'}` }, icon(behind ? 'arrow-down' : 'check'), h('span', {}, behind ? tr`${behind} nơi chờ bản mới. Một nhà cập nhật trước, chạy ổn thì các nhà khác mới theo.` : tr('Mọi Spoke đang chạy bản mới nhất.'))));
  }

  /* ---------- sensors ---------- */

  const old = x => x.at > 0 && Date.now() / 1000 - x.at > 900, mark = x => (old(x) ? 'off' : SENSED[x.state][0]);
  function reading(x) {
    const text = SENSED[x.state][1], value = x.kind === 'online' ? (x.state === 'ok' ? tr('Đang hoạt động') : text) : x.state === 'silent' || !x.state ? text : `${amount(x.value, x.unit)}${x.state === 'ok' ? '' : `, ${text.toLowerCase()}`}`;
    return old(x) ? tr`${value}, đo ${when(x.at)}` : value;
  }

  function sensorRow(x, changed) {
    return h('li', {}, icon(x.kind === 'online' ? 'plug' : 'activity'), h('div', {}, h('strong', {}, x.name), h('small', {}, h('span', { className: `lamp ${mark(x)}` }, reading(x)))),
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
    } }, x.kind === 'number' ? [h('div', { className: 'pair' }, field(tr('Tên gọi'), name), field(tr('Đơn vị'), unit)), limits(next)] : field(tr('Tên gọi'), name), h('div', { className: 'row end' }, save)), undefined, { guarded: true });
  }

  /** Where, which device, what of it. The device is chosen from those found there, so nobody has to know an address. */
  function addSensor(nodeID, changed) {
    const places = data.nodes.filter(n => n.online), next = { node: nodeID ?? 0, kind: 'online', mac: '', address: '', path: '', field: '', low: null, high: null };
    const name = h('input', { type: 'text', required: true, maxLength: 60, placeholder: tr('Kho lạnh') }), unit = h('input', { type: 'text', maxLength: 12, placeholder: '°C' });
    const which = h('div', { className: 'stack' }), what = h('div', { className: 'stack' }), save = h('button', { className: 'primary', disabled: true }, tr('Lưu'));
    let turn = 0;
    const ready = () => { save.disabled = !next.address || (next.kind === 'number' && !next.field); };
    const measure = () => {
      if (next.kind === 'online') { what.replaceChildren(field(tr('Tên gọi'), name)); return ready(); }
      const path = h('input', { type: 'text', spellcheck: false, placeholder: '/rpc/Shelly.GetStatus', maxLength: 300 }), found = h('div', { className: 'stack' }), clear = () => { next.field = ''; found.replaceChildren(); ready(); };
      path.oninput = clear;
      clear();
      what.replaceChildren(h('p', { className: 'muted' }, tr('Dùng được với thiết bị trả lời JSON qua HTTP trong mạng, như Shelly và Tasmota.')),
        h('details', {}, h('summary', {}, tr('Thiết bị loại khác')), field(tr('Đường dẫn tới số đo'), path, tr('Để trống với Shelly và Tasmota.'))),
        h('div', { className: 'row' }, button('search', tr('Đọc thử'), e => run(e.currentTarget, async () => {
          if (!next.address) return name.focus();
          const list = await api('POST', `/api/nodes/${next.node}/numbers`, { address: next.address, path: path.value.trim() });
          const pick = i => { const n = list[i]; next.field = n?.field ?? ''; next.path = n?.path ?? ''; unit.value = unitOf(next.field); ready(); }, likely = list.findIndex(n => unitOf(n.field));
          pick(Math.max(0, likely));
          found.replaceChildren(field(tr('Theo dõi số nào'), select(list.map((n, i) => [String(i), `${n.field}: ${figure(n.value, 2)}`]), String(Math.max(0, likely)), v => pick(+v))), h('div', { className: 'pair' }, field(tr('Tên gọi'), name), field(tr('Đơn vị'), unit)), limits(next));
        }))), found);
    };
    const find = async () => {
      const mine = ++turn;
      next.address = next.mac = '';
      const typed = h('input', { type: 'text', inputMode: 'decimal', spellcheck: false, placeholder: '192.168.1.50', oninput: e => { next.address = e.target.value.trim(); next.mac = ''; next.field = ''; measure(); } }), byHand = h('div', { hidden: true }, field(tr('Địa chỉ trong mạng đó'), typed));
      which.replaceChildren(h('p', { className: 'loading', role: 'status' }, tr('Đang tìm thiết bị trong mạng, khoảng 10 giây')));
      measure();
      let list = [], problem;
      try { list = await api('GET', `/api/nodes/${next.node}/devices`); } catch (error) { problem = error.message; }
      if (mine !== turn) return;
      const pick = v => { const d = list[+v]; byHand.hidden = !!d; next.address = d?.address ?? typed.value.trim(); next.mac = d?.mac ?? ''; measure(); };
      which.replaceChildren(...[problem && h('p', { className: 'failed' }, icon('triangle-alert'), h('span', {}, problem)),
        field(tr('Thiết bị nào'), select([...list.map((d, i) => [String(i), [d.camera || d.maker || tr('Chưa rõ hãng'), d.address].join(', ')]), ['hand', tr('Nhập địa chỉ')]], list.length ? '0' : 'hand', pick), list.length ? tr`Thấy ${list.length} thiết bị. Thiết bị đổi địa chỉ thì app tự tìm lại.` : tr('Không thấy thiết bị nào. Bạn vẫn nhập được địa chỉ.')), byHand].filter(Boolean));
      pick(list.length ? '0' : 'hand');
    };
    const el = dialog(tr('Thêm cảm biến'), h('form', { className: 'stack', onsubmit: e => {
      e.preventDefault();
      run(save, async () => { await api('POST', '/api/sensors', { ...next, name: name.value, unit: unit.value }); el.close(); changed(); }, tr('Đã thêm cảm biến'));
    } }, places.length > 1 && field(tr('Ở đâu'), select(places.map(n => [String(n.id), nameOf(n)]), String(next.node), v => { next.node = +v; find(); })), which,
    field(tr('Theo dõi gì'), select([['online', tr('Thiết bị còn hoạt động không')], ['number', tr('Một số đo, như nhiệt độ')]], next.kind, v => { next.kind = v; measure(); })), what, h('div', { className: 'row end' }, save)), () => { turn++; }, { guarded: true });
    find();
  }

  const sensorCard = (list, nodeID, changed) => h('section', { className: 'card' }, h('h2', {}, icon('activity'), tr('Cảm biến'), helpLink('sensors')),
    nodeID !== undefined && h('p', { className: 'muted' }, tr('Hub và Spoke tự theo dõi thiết bị trong mạng của mình: máy còn chạy không, kho lạnh bao nhiêu độ. Có chuyện thì quản trị viên nhận thông báo.')),
    list.length > 0 && (nodeID === undefined ? h('ul', { className: 'readings' }, list.map(x => h('li', {}, h('a', { href: `#/manage/${x.node}` }, icon(x.kind === 'online' ? 'plug' : 'activity'), h('span', {}, x.name), h('small', { className: `lamp ${mark(x)}` }, reading(x)))))) : h('ul', { className: 'people' }, list.map(x => sensorRow(x, changed)))),
    h('div', { className: 'row end' }, button('plus', tr('Thêm cảm biến'), () => addSensor(nodeID, changed))));

  /* ---------- one node ---------- */

  function details(n, past, changed) {
    const x = n.health, [text, sign] = LOOKS[n.state], given = { given: n.id ? n.setupAt && tr`Đã nhận ${when(n.setupAt)}` : tr('Nằm ở đây'), waiting: tr('Nhận khi nối lại'), failed: tr('Chưa nhận') }[n.setup];
    const rows = [...(n.online ? [n.id > 0 && [tr('Trả lời'), delay(n.delay)], [tr('Bộ xử lý'), percent(x?.cpu)], [tr('Bộ nhớ'), percent(x?.memory)], [tr('Ổ đĩa'), percent(x?.disk)], [tr('Nhiệt độ'), degrees(x?.temperature)]] : []),
      x?.uptime > 0 && [tr('Máy bật được'), long(x.uptime)], n.id > 0 && n.online && [tr('Gửi về Hub'), speed(n.traffic)], [tr('Camera'), String(n.cameras)], n.host && [tr('Máy'), n.host], n.networks.length > 0 && [tr('Mạng ở đó'), n.networks.join(', ')],
      n.id > 0 && [tr('Phiên bản'), VERSIONS[n.version]], n.system && [tr('Hệ điều hành'), `${VERSIONS[n.system.version]}, ${new Date(n.system.built * 1000).toLocaleDateString(locale)}`], n.id > 0 && n.alone && [tr('Khi mất mạng'), n.alone.cameras ? tr`Tự nghe ${n.alone.cameras} camera, chạy ${n.alone.flows} luồng` : h('a', { href: '#/settings/rules' }, tr('Chưa tự làm gì'))], [tr('Dữ liệu từ Hub'), given]].filter(Boolean);
    const list = sensorsOf(n), some = key => past?.points.some(p => p[key] !== null), chart = (title, points, series, unit) => h('section', {}, h('h3', {}, title), lines(points, past.from, past.until, series, unit), axis(past.from, past.until));
    const charts = past ? [
      (some('cpu') || some('memory')) && chart(tr('Bộ xử lý và bộ nhớ'), past.points, [{ key: 'cpu', name: 'one', text: tr('Bộ xử lý') }, { key: 'memory', name: 'two', text: tr('Bộ nhớ') }], percent),
      some('delay') && chart(tr('Thời gian trả lời'), past.points, [{ key: 'delay', name: 'one', text: tr('Trả lời') }], delay),
      some('temperature') && chart(tr('Nhiệt độ máy'), past.points, [{ key: 'temperature', name: 'one', text: tr('Nhiệt độ') }], degrees),
      some('traffic') && chart(tr('Gửi về Hub'), past.points, [{ key: 'traffic', name: 'one', text: tr('Gửi') }], speed),
      ...list.filter(s => s.kind === 'number' && past.sensors[s.id]?.some(p => p.value !== null)).map(s => chart(s.name, past.sensors[s.id], [{ key: 'value', name: 'one', text: s.name }], v => amount(v, s.unit)))].filter(Boolean) : [];
    return [h('section', { className: `card state-${n.state}` }, h('p', { className: 'who' }, icon(sign), h('strong', {}, n.reasons.join(', ') || text)),
      n.state === 'lost' && h('p', { className: 'info', role: 'status' }, tr`Lần cuối thấy ${when(n.lastSeen)}. Kiểm tra thiết bị ở đó còn điện và còn dây mạng không. Khi có mạng lại, nó tự nối trong vòng một phút.`),
      n.state === 'waiting' ? h('p', { className: 'info' }, tr('Chưa có thiết bị nào nối về. Bấm Cài thiết bị để tải thẻ nhớ cho Raspberry Pi.')) : h('div', { className: 'about' }, h('dl', {}, rows.map(([what, value]) => h('div', {}, h('dt', {}, what), h('dd', {}, value))))),
      n.online && !x && n.checked > 0 && h('p', { className: 'muted' }, tr('Spoke ở đây chạy bản cũ nên chưa báo sức khoẻ. Nó báo được sau khi cập nhật.')),
      n.version === 'failed' && h('p', { className: 'failed' }, icon('triangle-alert'), h('span', {}, whyNot(n))),
      n.system?.version === 'failed' && h('p', { className: 'failed' }, icon('triangle-alert'), h('span', {}, whyNoSystem(n))),
      n.id > 0 ? h('div', { className: 'row wrap end' }, links.actions(n, changed, () => { location.hash = '#/manage'; }), n.setup === 'failed' && button('refresh-cw', tr('Gửi lại'), async e => { await run(e.currentTarget, () => api('POST', `/api/nodes/${n.id}/setup`), tr('Spoke đã nhận dữ liệu')); changed(); }), updateButton(n, changed), systemButton(n, changed), links.main(n, changed))
        : h('div', { className: 'row end' }, h('a', { className: 'button', href: '#/settings/update' }, tr('Cập nhật máy chủ')))),
    n.state !== 'waiting' && sensorCard(list, n.id, changed), charts.length > 0 && h('section', { className: 'card' }, h('h2', {}, icon('history'), tr('Theo thời gian')), h('div', { className: 'charts' }, charts))].filter(Boolean);
  }

  /* ---------- the page ---------- */

  function page(main, id) {
    const box = h('div', { className: 'monitor' }, h('p', { className: 'loading' }, tr('Đang tải'))), one = id !== undefined && id !== '';
    let past, period = '1', asked = 0, turn = 0;
    const changed = () => reload(true), add = () => links.add(changed), star = !one && starOf(changed, add), rest = h('div', { className: 'monitor' });
    const draw = () => {
      const n = data.nodes.find(x => String(x.id) === id), spokes = data.nodes.slice(1);
      if (one && n) main.querySelector('h1').textContent = nameOf(n);
      if (one) return void keepFocus(box, () => box.replaceChildren(...n ? details(n, past, changed) : [empty('router', tr('Không tìm thấy nơi này'), tr('Có thể nó đã bị gỡ.'), h('a', { className: 'button', href: '#/manage' }, tr('Về Quản trị')))]));
      if (!star.el.isConnected) box.replaceChildren(star.el, rest);
      star.update(data.nodes);
      keepFocus(rest, () => rest.replaceChildren(...spokes.length ? [fit(h('div', {}, sensorCard(data.sensors, undefined, changed), versions(spokes, changed)), 320)] : [h('p', { className: 'muted' }, tr('Chưa có Spoke nào. Cắm một Raspberry Pi 4 ở nhà, văn phòng hoặc nhà xưởng khác, nó tự nối về đây.')), sensorCard(data.sensors, undefined, changed)]));
    };
    const reload = async force => {
      if (!force && (document.querySelector('dialog[open]') || box.querySelector('.tip:not([hidden])'))) return;
      const mine = ++turn;
      asked = Date.now();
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

  return { page };
}
