// Quản trị, for admins: this server (the hub), the devices in other homes (the spokes), and what they watch there.
// How a home gets connected is in spokes.js. The parts of the page come from app.js, which hands them over once.
import { icon } from './icons.js';
import { locale, tr } from './i18n.js';

const LOOKS = { lost: [tr('Mất kết nối'), 'wifi-off'], trouble: [tr('Cần xem'), 'triangle-alert'], waiting: [tr('Chờ cắm thiết bị'), 'history'], unknown: [tr('Chưa đo'), 'ellipsis'], good: [tr('Ổn định'), 'check'] };
const SENSED = { '': ['off', tr('Chưa đo')], ok: ['on', tr('Bình thường')], low: ['bad', tr('Thấp hơn mức')], high: ['bad', tr('Cao hơn mức')], silent: ['bad', tr('Không trả lời')] };
const UNITS = [[/(tC|temperature|temp)$/i, '°C'], [/(rh|humidity|percent)$/i, '%'], [/(apower|power)$/i, 'W'], [/voltage$/i, 'V'], [/current$/i, 'A'], [/pressure$/i, 'hPa']];
/** The unit that a device most likely means, from what it calls the number. */
export const unitOf = path => UNITS.find(([x]) => x.test(path))?.[1] ?? '';

/**
 * The lines from the hub to every spoke, as corners. The first row hangs under the hub, later rows hang on a line at the
 * left edge, so no line runs across a card. One column hangs on that line altogether.
 */
export function wires(hub, tiles) {
  const first = tiles[0]?.top, single = tiles.length > 1 && tiles.every(t => t.left === tiles[0].left), x = hub.left + hub.width / 2, edge = single ? 6 : -12;
  return tiles.map(t => {
    const middle = t.left + t.width / 2, over = t.top - 10;
    if (single) return [[edge, hub.top + hub.height / 2], [edge, t.top + t.height / 2], [t.left, t.top + t.height / 2]];
    if (t.top === first) return [[x, hub.top + hub.height], [x, over], [middle, over], [middle, t.top]];
    return [[x, hub.top + hub.height], [x, first - 10], [edge, first - 10], [edge, over], [middle, over], [middle, t.top]];
  });
}

export default function manageOf({ h, button, iconButton, field, select, empty, api, run, section, confirm, dialog, when, fit, state, helpLink, heading, again, keepFocus, lines, axis, delay, speed, figure, links }) {
  let data; // the last answer, so that going to one node and back shows something at once
  const nameOf = n => (n.id === 0 ? 'Hub' : n.name);
  const percent = v => (v === null || v === undefined ? tr('Chưa rõ') : `${figure(v, 0)}%`), degrees = v => (v === null || v === undefined ? tr('Chưa rõ') : `${figure(v, 0)} °C`);
  const amount = (v, unit) => (v === null ? tr('Chưa rõ') : [figure(v, 1), unit].join(unit === '%' ? '' : ' ').trim());
  const sensorsOf = n => data.sensors.filter(x => x.node === n.id);
  const long = s => (s >= 172800 ? tr`${Math.floor(s / 86400)} ngày` : s >= 7200 ? tr`${Math.floor(s / 3600)} giờ` : tr`${Math.max(1, Math.floor(s / 60))} phút`);
  const load = async () => { data = await api('GET', '/api/nodes'); };

  /* ---------- the map ---------- */

  function tile(n) {
    const [text, sign] = LOOKS[n.state], x = n.health, watching = sensorsOf(n);
    const facts = n.online ? [n.delay !== null && [tr('Trả lời'), delay(n.delay), n.delay >= 500], x && [tr('Bộ xử lý'), percent(x.cpu), x.cpu >= 90], x && [tr('Bộ nhớ'), percent(x.memory), x.memory >= 90], x && [tr('Ổ đĩa'), percent(x.disk), x.disk >= 90]].filter(Boolean) : [];
    return h('a', { className: `card gauge node state-${n.state}`, href: `#/manage/${n.id}` },
      h('span', { className: 'who' }, icon(n.id ? 'router' : 'server'), h('strong', {}, nameOf(n)), h('small', {}, icon(sign), n.reasons.join(', ') || (n.state === 'lost' ? tr`Mất kết nối từ ${when(n.lastSeen)}` : text))),
      facts.length > 0 && h('dl', {}, facts.map(([what, value, wrong]) => h('div', { className: wrong ? 'wrong' : '' }, h('dt', {}, what), h('dd', {}, value)))),
      h('small', { className: 'has' }, h('span', {}, icon('cctv'), tr`${n.cameras} camera`), h('span', {}, icon('activity'), tr`${watching.length} cảm biến`)));
  }

  function network(nodes, add) {
    const [hub, ...spokes] = nodes, top = h('div', { className: 'hub' }, tile(hub));
    const first = !spokes.length && h('section', { className: 'card node to-come' }, h('p', {}, tr('Chưa có Spoke nào. Cắm một Raspberry Pi 4 ở nhà, văn phòng hoặc nhà xưởng khác, nó tự nối về đây.')), h('div', { className: 'row' }, button('plus', tr('Thêm nhà'), add)));
    const below = fit(h('div', {}, first || spokes.map(tile)), 230), svg = document.createElementNS('http://www.w3.org/2000/svg', 'svg');
    svg.setAttribute('aria-hidden', 'true');
    const box = h('div', { className: 'network' }, svg, top, below);
    const draw = () => {
      const at = box.getBoundingClientRect(), place = el => { const r = el.getBoundingClientRect(); return { left: Math.round(r.left - at.left), top: Math.round(r.top - at.top), width: r.width, height: r.height }; };
      svg.replaceChildren(...wires(place(top.firstChild), [...below.children].map(place)).map((corners, i) => {
        const path = document.createElementNS('http://www.w3.org/2000/svg', 'path');
        path.setAttribute('d', `M${corners.map(c => c.join(' ')).join('L')}`);
        path.setAttribute('class', spokes[i]?.state ?? 'waiting');
        return path;
      }));
    };
    new ResizeObserver(draw).observe(box); // ends with the box
    below.className += ' spokes';
    return box;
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

  function versions(spokes, changed) {
    const joined = spokes.filter(n => n.joinedAt > 0), behind = joined.filter(n => n.version !== 'current' || systemBehind(n)), on = h('input', { type: 'checkbox', className: 'switch', checked: data.byItself, onchange: async () => { await run(on, () => api('PUT', '/api/nodes/updates', { byItself: on.checked })); changed(); } });
    return h('section', { className: 'card' }, h('h2', {}, icon('refresh-cw'), tr('Cập nhật Spoke')),
      h('p', { className: 'muted' }, tr('Bản mới của Spoke đi kèm bản mới của máy chủ. Một nhà cập nhật trước, chạy ổn thì các nhà còn lại mới cập nhật theo. Hệ điều hành của Raspberry Pi chỉ tự cập nhật từ 2 giờ tới 5 giờ sáng.')),
      h('label', { className: 'line' }, h('span', {}, tr('Tự cập nhật')), on),
      !joined.length ? '' : !behind.length ? h('p', { className: 'told ok' }, icon('check'), h('span', {}, tr('Mọi Spoke đang chạy bản mới nhất.')))
        : h('ul', { className: 'people' }, behind.map(n => {
          const program = n.version !== 'current', failed = (program ? n.version : n.system.version) === 'failed';
          return h('li', {}, icon('router'), h('div', {}, h('strong', {}, n.name), h('small', { className: failed ? 'failed' : '' }, program ? (failed ? whyNot(n) : VERSIONS[n.version]) : failed ? whyNoSystem(n) : `${tr('Hệ điều hành')}: ${VERSIONS[n.system.version].toLowerCase()}`)), program ? updateButton(n, changed) : systemButton(n, changed, true));
        })));
  }

  /* ---------- sensors ---------- */

  function sensorRow(x, changed, place) {
    const [mark, text] = SENSED[x.state], node = data.nodes.find(n => n.id === x.node), old = x.at > 0 && Date.now() / 1000 - x.at > 900;
    const value = x.kind === 'online' ? (x.state === 'ok' ? tr('Đang hoạt động') : text) : x.state === 'silent' || !x.state ? text : `${amount(x.value, x.unit)}${x.state === 'ok' ? '' : `, ${text.toLowerCase()}`}`;
    return h('li', {}, icon(x.kind === 'online' ? 'plug' : 'activity'), h('div', {}, h('strong', {}, x.name), h('small', {}, h('span', { className: `lamp ${old ? 'off' : mark}` }, old ? tr`${value}, đo ${when(x.at)}` : value), place && node ? `. ${nameOf(node)}` : '')),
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
    h('p', { className: 'muted' }, tr('Hub và Spoke tự theo dõi thiết bị trong mạng của mình: máy còn chạy không, kho lạnh bao nhiêu độ. Có chuyện thì quản trị viên nhận thông báo.')),
    list.length > 0 && h('ul', { className: 'people' }, list.map(x => sensorRow(x, changed, nodeID === undefined))),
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
    const changed = () => reload(true), add = () => links.add(changed);
    const draw = () => {
      const n = data.nodes.find(x => String(x.id) === id), spokes = data.nodes.slice(1);
      if (one && n) main.querySelector('h1').textContent = nameOf(n);
      const order = Object.keys(LOOKS), nodes = [data.nodes[0], ...spokes.toSorted((a, b) => order.indexOf(a.state) - order.indexOf(b.state))], load = spokes.reduce((sum, x) => sum + (x.traffic ?? 0), 0);
      keepFocus(box, () => box.replaceChildren(...(one ? n ? details(n, past, changed) : [empty('router', tr('Không tìm thấy nơi này'), tr('Có thể nó đã bị gỡ.'), h('a', { className: 'button', href: '#/manage' }, tr('Về Quản trị')))]
        : [h('ul', { className: 'tally' }, order.map(s => { const count = data.nodes.filter(x => x.state === s).length; return count > 0 && h('li', { className: `state-${s}` }, icon(LOOKS[s][1]), h('b', {}, count), LOOKS[s][0]); }), spokes.length > 0 && h('li', {}, icon('activity'), h('b', {}, speed(load)), tr('Hub đang nhận'))),
          network(nodes, add), sensorCard(data.sensors, undefined, changed), versions(spokes, changed)])));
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
        if (mine === turn && !box.querySelector('.card')) box.replaceChildren(empty('wifi-off', tr('Chưa tải được dữ liệu'), error.message, again(() => reload(true))));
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
