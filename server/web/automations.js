// Tự động hoá: when the cameras see something, if it fits, then something is done. The household makes these flows itself.
// The parts of the page come from app.js, which hands them over once. The server decides everything; this draws and asks.
import { icon } from './icons.js';
import { tr } from './i18n.js';
import { offered, signOf, sort, turns } from './things.js';

const SEES = { person: tr('Người'), vehicle: tr('Xe'), pet: tr('Vật nuôi'), motion: tr('Chuyển động') };
const GROUPS = { child: [tr('An toàn cho bé'), 'baby'], family: [tr('Gia đình'), 'house'], cafe: [tr('Quán cà phê'), 'coffee'], shop: [tr('Cửa hàng'), 'store'], warehouse: [tr('Kho'), 'warehouse'], school: [tr('Trường học'), 'graduation-cap'] };
const ALERTS = { child_avoid: tr('Tới khu vực cần tránh'), child_stranger: tr('Đi cùng người lạ'), child_unseen: tr('Lâu không thấy'), child_bedtime: tr('Rời phòng trong giờ ngủ') };
const ARRIVALS = { home_seen: tr('Thấy bé về, kèm ai đi cùng'), home_late: tr('Hết giờ mà chưa thấy bé, hoặc không biết') };
const NO_AI = ['child', 'arrival', 'checkin'];
const DAYS = [[1, tr('T2')], [2, tr('T3')], [3, tr('T4')], [4, tr('T5')], [5, tr('T6')], [6, tr('T7')], [0, tr('CN')]];
/** The blocks of each lane: what it is called, its sign, and how it starts. */
const BLOCKS = {
  when: { seen: [tr('Camera thấy'), 'cctv', { sees: ['person'], cameras: [], places: [] }], recognised: [tr('Nhận ra ai, cái gì'), 'user-check', { subjects: [], cameras: [], places: [], sure: false }], stranger: [tr('Thấy người chưa quen'), 'user-x', { cameras: [], places: [], sure: true, around: '', stays: 0 }], child: [tr('An toàn cho bé báo'), 'baby', { child: 0, alerts: [] }], arrival: [tr('Bé đi học về'), 'house', { child: 0, cameras: [], subjects: [], alerts: [], from: '15:30', to: '17:30', days: [1, 2, 3, 4, 5] }],
    sensor: [tr('Cảm biến báo'), 'activity', { sensors: [], becomes: 'high' }], weather: [tr('Nắng mưa'), 'cloud-rain', { becomes: 'rain', spots: [] }], checkin: [tr('Khách quen tới quầy'), 'coffee', { cameras: [] }], time: [tr('Tới giờ'), 'calendar-clock', { at: '08:00', days: [] }] },
  ifs: { hours: [tr('Trong khung giờ'), 'clock', { from: '22:00', to: '06:00', days: [] }], gap: [tr('Không lặp lại'), 'timer', { minutes: 10 }], who: [tr('Ai vừa được thấy'), 'users', { subjects: [], minutes: 30, not: false, here: false }], ask: [tr('AI nhìn và trả lời có'), 'sparkles', { text: '' }] },
  thens: { notify: [tr('Gửi cảnh báo'), 'bell', { text: '' }], screen: [tr('Hiện lên màn hình quầy'), 'monitor', { text: '', minutes: 10 }], switch: [tr('Điều khiển thiết bị'), 'lightbulb', { gadget: 0, seconds: 300 }], webhook: [tr('Gửi sang phần mềm khác'), 'webhook', { url: '' }] },
};
/** What the weather does at a place. Rain is only looked for while washing hangs there. */
const WEATHER = { rain: tr('Có vẻ mưa mà đồ còn phơi'), sun: tr('Bắt đầu có nắng'), shade: tr('Hết nắng') };
const AROUND = { indoor: tr('Mọi camera trong nhà'), outdoor: tr('Mọi camera ngoài trời') };
const LANES = { when: [tr('Khi'), tr('Chọn một việc làm luồng bắt đầu.')], ifs: [tr('Nếu'), tr('Không bắt buộc. Có nhiều điều kiện thì phải đúng tất cả.')], thens: [tr('Thì'), tr('Chọn ít nhất một việc cần làm.')] };
/** What a message can hold. The server knows the short names, people see words in their language. */
const FILLS = [['{name}', tr('{tên}'), tr('Tên')], ['{note}', tr('{ghi chú}'), tr('Ghi chú')], ['{camera}', tr('{camera}'), tr('Camera')], ['{time}', tr('{giờ}'), tr('Giờ')]];
const shownText = text => FILLS.reduce((t, [k, word]) => t.replaceAll(k, word), text), sentText = text => FILLS.reduce((t, [k, word]) => t.replaceAll(word, k), text);

export default function automationsOf({ h, main, button, iconButton, field, select, empty, again, api, run, confirm, dialog, when, clock, fit, state, can, heading, drawNav, helpLink, cameraName, sortedCameras, tree, place, rare, phone, eventPicture, plain, slash, takeFaces, faceAtHome, subjectForm }) {
  const length = s => (s < 60 ? tr`${s} giây` : s < 3600 ? tr`${s / 60} phút` : s === 3600 ? tr('1 giờ') : tr`${s / 3600} giờ`);
  const list = items => items.length > 2 ? tr`${items.slice(0, 2).join(', ')} và ${items.length - 2} nơi khác` : items.join(', ');
  const where = w => list([...(w.places ?? []).map(id => place(id)?.name ?? tr('khu vực đã xoá')), ...(w.cameras ?? []).map(cameraName)]);
  const onDays = days => !days?.length || days.length === 7 ? '' : tr`, ${DAYS.filter(([d]) => days.includes(d)).map(([, t]) => t).join(' ')}`;
  const withMe = s => (s.adminId === state.user.id ? tr`${s.name} (Tôi)` : s.name);
  const subjectName = id => { const s = state.subjects.find(s => s.id === id); return s ? withMe(s) : tr('tên đã xoá'); };

  const switchWords = x => {
    const g = state.gadgets.find(g => g.id === x.gadget), name = g?.name ?? '...';
    if (g?.kind === 'curtain') return x.level === 0 ? tr`đóng ${name}` : (x.level ?? 100) === 100 ? tr`mở ${name}` : tr`mở ${name} ${x.level}%`;
    return x.level ? tr`bật ${name}, độ sáng ${x.level}%` : tr`bật ${name}`;
  };

  /** One block in words. */
  const says = {
    when: w => ({ seen: () => tr`Camera thấy ${(w.sees ?? []).map(s => SEES[s].toLowerCase()).join(', ')} ở ${where(w) || '...'}${w.me === 'run' ? tr(', kể cả khi chỉ có Tôi') : ''}`,
      recognised: () => tr`Nhận ra ${w.subjects?.length ? w.subjects.map(subjectName).join(', ') : tr('bất kỳ ai đã đặt tên')}${w.me === 'skip' ? tr(' trừ Tôi') : ''}${where(w) ? tr` ở ${where(w)}` : ''}`,
      stranger: () => `${tr('Thấy người app không nhận ra')}${[AROUND[w.around]?.toLowerCase(), where(w)].filter(Boolean).map(t => tr` ở ${t}`).join('')}${w.stays ? tr`, quanh quẩn từ ${length(w.stays * 60)}` : ''}`,
      child: () => tr`An toàn cho bé báo: ${(w.alerts?.length ? w.alerts : Object.keys(ALERTS)).map(k => ALERTS[k].toLowerCase()).join(', ')}`,
      arrival: () => tr`Chờ ${w.child ? subjectName(w.child) : tr('bé')} về từ ${w.from} đến ${w.to}${onDays(w.days)}`,
      checkin: () => (where(w) ? tr`Khách quen tới quầy, nhận khuôn mặt ở ${where(w)}` : tr('Khách quen tới quầy')), time: () => tr`Tới ${w.at}${onDays(w.days)}`,
      weather: () => tr`${WEATHER[w.becomes]} ở ${list(w.spots.map(id => spots.find(s => s.id === id)?.name ?? tr('chỗ đã xoá'))) || '...'}`,
      sensor: () => { const chosen = sensors.filter(s => w.sensors.includes(s.id)); return `${list(chosen.map(s => s.name)) || '...'} ${chosen.length ? turns(...chosen).find(([k]) => k === w.becomes)?.[1] ?? '...' : ''}`.trim(); } })[w.kind](),
    ifs: x => ({ hours: () => tr`từ ${x.from} đến ${x.to}${onDays(x.days)}`, gap: () => tr`cách nhau ít nhất ${length(x.minutes * 60)}`, who: () => { const names = x.subjects?.length ? x.subjects.map(subjectName).join(', ') : tr('ai trong nhà'), time = length(x.minutes * 60); return x.not ? tr`${time} qua không thấy ${names}` : x.here ? tr`${time} qua có thấy ${names} ở cùng camera` : tr`${time} qua có thấy ${names}`; }, ask: () => tr`AI thấy đúng: ${x.text}` })[x.kind](),
    thens: x => ({ notify: () => tr('gửi cảnh báo'), screen: () => tr('hiện lên màn hình quầy'), switch: () => switchWords(x), webhook: () => tr`gửi tới ${x.host || tr('phần mềm khác')}` })[x.kind](),
  };
  const sentence = a => `${[says.when(a.when), ...a.ifs.map(says.ifs)].join(', ')}. ${tr`Thì ${a.thens.map(says.thens).join(', ')}.`}`;

  /* ---------- what each camera can do ---------- */

  let able = []; // from the server, one for each camera
  let sensors = [], spots = []; // of every place; spots are where rain or sun is known
  let unwatched = [], recognises = true; // cameras where nobody is looked for, and whether anybody is
  /** The abilities that make a camera tell of this. The server counts line crossing, zones and faces as a person too. */
  const TELLS = { person: ['person', 'line', 'area', 'face'], vehicle: ['vehicle'], motion: ['motion'], pet: [] };
  /** good: it works. off: it has it, switched off. no: it can't. unknown: nobody can tell yet. */
  const ability = c => c.has !== 'yes' ? c.has : c.on === false && !['light', 'siren'].includes(c.id) ? 'off' : 'good'; // a lamp that is off is only waiting
  function suits(camera, sees) {
    const can = able.find(x => x.cameraId === camera)?.can ?? [], found = TELLS[sees].map(id => can.find(c => c.id === id)).filter(Boolean);
    for (const state of ['good', 'off']) { const c = found.find(x => ability(x) === state); if (c) return { state, label: c.label }; }
    return { state: found[0]?.has === 'no' ? 'no' : 'unknown' };
  }
  const SUITS = { good: [tr('Dùng được'), 'check'], off: [tr('Cần bật thêm'), 'triangle-alert'], no: [tr('Không hỗ trợ'), 'x'], unknown: [tr('Chưa rõ'), 'circle-help'] };
  const RANK = Object.keys(SUITS);
  /** How well a camera fits all that a block looks for: as well as the worst of them. */
  const suitsAll = (camera, sees) => sees.map(s => suits(camera, s)).sort((x, y) => RANK.indexOf(y.state) - RANK.indexOf(x.state))[0] ?? { state: 'unknown' };
  const camerasIn = id => { const kids = state.places.filter(p => p.parentId === id); return [...sortedCameras().filter(c => c.placeId === id), ...kids.flatMap(p => camerasIn(p.id))]; };
  const mark = (state, text = SUITS[state][0]) => h('small', { className: `suits ${state}` }, icon(SUITS[state][1]), text);
  const markCamera = (id, sees) => { const s = suitsAll(id, sees); return mark(s.state, s.state === 'off' ? tr`Cần bật ${s.label}` : undefined); };
  const markPlace = (id, sees) => {
    const all = camerasIn(id), good = all.filter(c => suitsAll(c.id, sees).state === 'good').length;
    return !all.length ? mark('no', tr('Chưa có camera')) : good ? mark('good', tr`Dùng được ${good}/${all.length} camera`) : mark(all.some(c => suitsAll(c.id, sees).state === 'off') ? 'off' : all.every(c => suitsAll(c.id, sees).state === 'no') ? 'no' : 'unknown');
  };

  /** Every area and camera, with what it can do. Cameras that were never read are read now. */
  function abilities() {
    const box = h('div', { className: 'stack' });
    const el = dialog(tr('Camera làm được gì'), box);
    const camera = c => {
      const x = able.find(y => y.cameraId === c.id), by = Object.groupBy(x?.can ?? [], ability), names = k => (by[k] ?? []).map(y => y.label).join(', ');
      return h('li', {}, icon('cctv'), h('div', {}, h('strong', {}, c.name), ...RANK.filter(k => by[k]).map(k => h('small', { className: `suits ${k}` }, icon(SUITS[k][1]), h('span', {}, h('b', {}, SUITS[k][0]), `: ${names(k)}`)))),
        by.off && h('a', { className: 'button', href: `#/camera/${encodeURIComponent(c.id)}?tab=advanced`, 'aria-label': tr`Mở Nâng cao của ${c.name}` }, icon('settings'), h('span', {}, tr('Mở để bật'))));
    };
    const area = (title, cameras, depth = 0) => {
      const good = cameras.some(c => suits(c.id, 'person').state === 'good');
      const part = h('section', { className: 'area' }, h('h3', {}, icon('map-pin'), title), !cameras.length ? h('p', { className: 'muted' }, tr('Chưa có camera, nên chưa có luồng nào nhìn được ở đây.')) : !good && h('p', { className: 'needs' }, icon('triangle-alert'), h('span', {}, tr('Chưa có camera nào ở đây chắc chắn báo được khi có người.'))), cameras.length > 0 && h('ul', { className: 'people' }, cameras.map(camera)));
      part.style.setProperty('--depth', depth);
      return part;
    };
    const draw = reading => {
      const loose = sortedCameras().filter(c => !place(c.placeId));
      box.replaceChildren(h('p', { className: 'muted' }, tr('Chưa rõ nghĩa là camera không nói. Tính năng đó vẫn có thể chạy, hãy bấm Chạy thử để biết.')), ...(reading ? [h('p', { className: 'loading' }, tr`Đang đọc camera ${reading}`)] : []),
        ...tree().filter(p => state.cameras.some(c => c.placeId === p.id) || !camerasIn(p.id).length && !state.places.some(q => q.parentId === p.id)).map(p => area(p.name, sortedCameras().filter(c => c.placeId === p.id), p.depth)),
        ...(loose.length ? [area(tr('Chưa xếp khu vực'), loose)] : []));
      if (!state.cameras.length) box.replaceChildren(empty('cctv', tr('Chưa có camera nào'), '', h('a', { className: 'button', href: '#/cameras' }, tr('Thêm camera'))));
    };
    (async () => {
      draw(able.length ? '' : '…');
      for (const x of able.filter(y => !y.readAt)) {
        if (!el.isConnected) return;
        draw(cameraName(x.cameraId));
        await api('GET', `/api/cameras/${encodeURIComponent(x.cameraId)}/options`).catch(() => {}); // one that is away stays unknown
      }
      try { able = await api('GET', '/api/capabilities'); draw(); } catch (error) { box.replaceChildren(empty('wifi-off', tr('Chưa đọc được camera làm được gì'), error.message)); }
    })();
  }

  /** On a ready-made flow: the cameras it would work with. */
  function reach(x) {
    if (x?.when.kind !== 'seen' || !able.length) return;
    const of = state => sortedCameras().filter(c => suitsAll(c.id, x.when.sees).state === state).map(c => c.name), good = of('good'), off = of('off');
    return h('p', { className: 'reach' }, good.length ? mark('good', tr`Dùng được ở ${list(good)}`) : off.length ? '' : mark(of('unknown').length ? 'unknown' : 'no', of('unknown').length ? tr('Chưa rõ camera nào hỗ trợ') : tr('Chưa camera nào hỗ trợ')), off.length > 0 && mark('off', tr`Cần bật thêm ở ${list(off)}`));
  }

  /* ---------- the editor ---------- */

  /** Which child a flow is about: anybody with a name, or a new name. An toàn cho bé isn't needed for that. */
  function pickChild(then) {
    const picked = s => { el.close(); then(s.id); }, known = state.subjects.filter(s => s.kind === 'person' && !s.adminId);
    const el = dialog(tr('Bé nào?'), h('div', { className: 'stack' }, h('div', { className: 'row' }, h('p', {}, tr('Không cần bật An toàn cho bé. App nhận ra bé bằng khuôn mặt, ngay trên máy chủ của bạn.')), helpLink('child-flows')),
      known.length > 0 && h('div', { className: 'row wrap' }, known.map(s => button('user', s.name, () => picked(s)))),
      subjectForm({ kind: 'person', name: '', note: '', auto: false }, ['person'], picked, known.length ? tr('Hoặc thêm tên mới') : '')));
  }
  const about = (automation, child) => {
    const x = structuredClone(automation);
    if (x.when.kind === 'arrival') x.when.child = child;
    if (x.when.kind === 'recognised') x.when.subjects = [child];
    for (const c of x.ifs) if (c.kind === 'who') c.subjects = [child];
    return x;
  };

  function edit(automation, done, notes = [], child = 0) {
    const next = structuredClone(automation), fresh = !next.id, out = h('div', { className: 'trial', role: 'status' });
    const name = h('input', { type: 'text', value: next.name, required: true, maxLength: 60, placeholder: tr('Có người ngoài cổng ban đêm'), oninput: () => { next.name = name.value; } });
    const save = h('button', { className: 'primary' }, fresh ? tr('Lưu và bật') : tr('Lưu'));
    const sorted = new WeakMap(); // which sort of sensor is being chosen from
    const marks = [], faces = [], lanes = h('div', { className: 'lanes' }), palette = h('div', { className: 'palette' });
    let el;
    const changed = () => { out.replaceChildren(); faces.forEach(f => f()); el?.dispatchEvent(new Event('input')); }; // an old trial says nothing about the new flow

    const put = (lane, kind) => {
      const block = { kind, ...structuredClone(BLOCKS[lane][kind][2]) };
      if (block.cameras && kind !== 'checkin' && state.cameras.length === 1) block.cameras = [state.cameras[0].id];
      if (kind === 'switch') block.gadget = (state.gadgets.find(g => g.kind === 'light') ?? state.gadgets.find(g => g.kind !== 'lock'))?.id ?? 0;
      if (kind === 'notify' && next.when?.kind === 'arrival') block.text = '{note}';
      if (lane === 'when') { next.when = block; if (kind === 'arrival') next.ifs = []; else if (NO_AI.includes(kind)) next.ifs = next.ifs.filter(x => x.kind !== 'ask'); } else next[lane].push(block);
      changed();
      draw();
      [...lanes.querySelectorAll(`[data-lane=${lane}] .block`)].at(-1)?.querySelector('input, select, button')?.focus();
    };
    const kinds = lane => Object.keys(BLOCKS[lane]).filter(k => (k !== 'child' || state.children.children.length || next.when?.kind === k) && !(lane === 'ifs' && next.when?.kind === 'arrival') && !(k === 'ask' && NO_AI.includes(next.when?.kind)));
    const piece = (lane, k) => {
      const [text, sign] = BLOCKS[lane][k], el = button(sign, text, () => put(lane, k), { className: 'piece', draggable: true, disabled: lane === 'ifs' && next.ifs.some(x => x.kind === k), ondragstart: e => { e.dataTransfer.setData(`text/${lane}`, k); e.dataTransfer.effectAllowed = 'copy'; lanes.dataset.drop = lane; }, ondragend: () => { delete lanes.dataset.drop; } });
      return el;
    };
    const pieces = lane => kinds(lane).map(k => piece(lane, k));

    const checks = (label, items) => h('fieldset', { className: 'choose' }, h('legend', {}, label), h('div', { className: 'checks' }, items.map(([id, text, sign, set, depth = 0, more]) => {
      const label = h('label', {}, h('input', { type: 'checkbox', checked: set.includes(id), onchange: e => { if (e.target.checked) set.push(id); else set.splice(set.indexOf(id), 1); changed(); } }), icon(sign), h('span', {}, text), more);
      label.style.setProperty('--depth', depth);
      return label;
    })));
    const places = (x, label, sees = ['person']) => {
      const marked = (id, of) => { const el = h('small', { className: 'fits' }); marks.push(() => el.replaceChildren(able.length && sees.length ? of(id, sees) : '')); marks.at(-1)(); return el; };
      return [checks(label, [...tree().map(p => [p.id, p.name, 'map-pin', x.places, p.depth, marked(p.id, markPlace)]), ...sortedCameras().map(c => [c.id, c.name, 'cctv', x.cameras, 0, marked(c.id, markCamera)])]), h('div', {}, button('cctv', tr('Camera làm được gì'), abilities, { className: 'plain' }))];
    };
    /** Which cameras an "every camera" stands for today, and which are left out and why. */
    const guarded = x => {
      const home = tree().filter(p => !p.depth), side = c => c.environment || c.environmentGuess, all = sortedCameras().filter(c => side(c) === x.around), off = all.filter(c => unwatched.includes(c.id)), on = all.filter(c => !off.includes(c)), unsorted = sortedCameras().filter(c => !side(c));
      const names = cameras => cameras.map(c => c.name).join(', ');
      return h('div', { className: 'stack' }, on.length > 0 ? mark('good', tr`Đang có: ${names(on)}`) : mark('no', tr('Chưa có camera nào')), off.length > 0 && h('div', {}, mark('off', tr`Đang tắt tìm người nên không canh: ${names(off)}`), ' ', h('a', { href: '#/known' }, tr('Mở Nhận diện'))),
        unsorted.length > 0 && h('div', {}, mark('unknown', tr`Chưa rõ trong nhà hay ngoài trời: ${names(unsorted)}`), ' ', h('a', { href: '#/cameras' }, tr('Xếp ở trang Camera'))),
        home.length > 1 && checks(tr('Chỉ ở khu vực này. Để trống là mọi nơi'), home.map(p => [p.id, p.name, 'map-pin', x.places])));
    };
    const days = x => h('fieldset', { className: 'choose' }, h('legend', {}, tr('Ngày, để trống là mọi ngày')), h('div', { className: 'weekdays' }, DAYS.map(([d, text]) => button('', text, e => { x.days = x.days.includes(d) ? x.days.filter(y => y !== d) : [...x.days, d]; e.currentTarget.setAttribute('aria-pressed', x.days.includes(d)); changed(); }, { 'aria-pressed': String((x.days ??= []).includes(d)) }))));
    const time = (x, key) => h('input', { type: 'time', value: x[key], required: true, onchange: e => { x[key] = e.target.value; changed(); } });
    const pick = (x, key, values, words) => { const all = values.includes(x[key]) ? values : [...values, x[key]]; return select(all.map(v => [String(v), words(v)]), String(x[key]), v => { x[key] = +v; changed(); }); };
    const message = (x, hint) => {
      const text = h('input', { type: 'text', value: shownText(x.text), maxLength: 200, required: true, placeholder: hint, oninput: () => { x.text = sentText(text.value); changed(); } });
      return h('div', { className: 'message' }, field(tr('Lời nhắn'), text), h('div', { className: 'row wrap' }, h('small', {}, tr('Chèn:')), FILLS.filter(([k]) => !['{name}', '{note}'].includes(k) || ['recognised', 'sensor', ...NO_AI].includes(next.when?.kind) || k === '{name}' && next.when?.kind === 'weather').map(([, word, label]) => button('plus', label, () => { text.setRangeText(word, text.selectionStart, text.selectionEnd, 'end'); x.text = sentText(text.value); changed(); text.focus(); }, { className: 'fill', 'aria-label': tr`Chèn ${label}` }))),
        next.when?.kind === 'sensor' && h('small', {}, tr('Tên là tên cảm biến. Ghi chú là số đo, nếu cảm biến đo bằng số.')),
        next.when?.kind === 'arrival' && h('small', {}, tr('Ghi chú là cả bản tin: bé đã về cùng ai, chưa thấy bé về, hoặc app không biết.')));
    };
    /** Who of these the app can't recognise yet, with the way to change that right here. ids is asked again after every change. */
    const unknownFaces = ids => {
      const box = h('div', { className: 'stack faceless' });
      const show = () => {
        const all = ids().map(id => state.subjects.find(s => s.id === id)).filter(s => s?.kind === 'person' && !s.auto), missing = all.filter(s => !s.faces);
        box.replaceChildren(...(!all.length ? [] : !recognises ? [h('p', { className: 'needs' }, icon('triangle-alert'), h('span', {}, tr('Tự nhận ra người đang tắt.'), ' ', h('a', { href: '#/known' }, tr('Mở Nhận diện'))))]
          : missing.map(s => h('div', { className: 'needs' }, icon('triangle-alert'), h('span', {}, tr`App chưa nhớ khuôn mặt của ${s.name}, nên chưa tự nhận ra.`), button('scan-face', tr('Nhớ khuôn mặt'), () => faceAtHome(s, async () => { state.subjects = await api('GET', '/api/subjects'); show(); }, s.id === child || s.id === next.when?.child), { 'aria-label': tr`Nhớ khuôn mặt của ${s.name}` })))));
        box.hidden = !box.children.length;
      };
      faces.push(show);
      show();
      return box;
    };
    const followed = id => state.children.children.some(c => c.id === id && c.enabled);
    const which = x => state.children.children.length > 1 && field(tr('Bé nào'), select([['0', tr('Mọi bé')], ...state.children.children.map(c => [String(c.id), c.name])], String(x.child), v => { x.child = +v; changed(); draw(); }));
    /** What to do about the admins who marked themselves; shown once there is one. usual is what "" means. */
    const forMe = (x, usual) => {
      const mes = state.subjects.filter(s => s.adminId);
      return (mes.length > 0 || x.me) && field(tr('Khi chỉ có Tôi'), select([['skip', tr('Bỏ qua, không chạy')], ['run', tr('Vẫn chạy')]], x.me || usual, v => { x.me = v; changed(); }), mes.length > 0 && tr`Tôi là ${mes.map(s => s.name).join(', ')}. App chưa chắc hoặc có người khác thì luồng vẫn chạy.`);
    };
    /** What there is to choose in a block. */
    const inside = {
      when: x => ({
        seen: () => [h('fieldset', { className: 'choose' }, h('legend', {}, tr('Thấy gì')), h('div', { className: 'picks' }, Object.entries(SEES).map(([k, text]) => h('label', { className: 'row tick' }, h('input', { type: 'checkbox', checked: x.sees.includes(k), onchange: e => { if (e.target.checked) x.sees.push(k); else x.sees.splice(x.sees.indexOf(k), 1); marks.forEach(m => m()); changed(); } }), h('span', {}, text))))), places(x, tr('Ở đâu'), x.sees), x.sees.some(k => ['person', 'motion'].includes(k)) && forMe(x, 'skip')],
        recognised: () => [state.subjects.length ? checks(tr('Ai, cái gì. Để trống là mọi tên'), state.subjects.map(s => [s.id, withMe(s), { person: 'user', vehicle: 'car', pet: 'paw-print', object: 'package' }[s.kind], x.subjects])) : h('p', { className: 'info' }, tr('Chưa có ai được đặt tên.'), ' ', h('a', { href: '#/known' }, tr('Đặt tên cho người camera thấy'))),
          unknownFaces(() => x.subjects), places(x, tr('Ở đâu. Để trống là mọi camera')), field(tr('Tính cả tên app đoán'), select([['', tr('Có, và ghi rõ là app đoán')], ['x', tr('Không, chỉ tên người nhà đã xác nhận')]], x.sure ? 'x' : '', v => { x.sure = !!v; changed(); })), !x.subjects.length && forMe(x, 'run')],
        stranger: () => [field(tr('Canh ở đâu'), select([...Object.entries(AROUND), ['', tr('Camera tôi chọn')]], x.around, v => { x.around = v; x.cameras = []; x.places = []; changed(); draw(); })), x.around ? guarded(x) : places(x, tr('Ở đâu. Để trống là mọi camera')),
          field(tr('Báo khi nào'), pick(x, 'stays', [0, 5, 10, 15, 20, 30, 60], v => (v ? tr`Quanh quẩn từ ${length(v * 60)}` : tr('Thấy là báo ngay')))), field(tr('Khi không thấy rõ mặt'), select([['x', tr('Không báo')], ['', tr('Vẫn báo, dễ nhầm người nhà quay lưng')]], x.sure ? 'x' : '', v => { x.sure = !!v; changed(); })),
          h('p', { className: 'info' }, tr('App so với khuôn mặt người nhà đã đăng ký, rồi quên ngay mặt người lạ. Người nhà chưa đăng ký khuôn mặt cũng tính là chưa quen.'), ' ', h('a', { href: '#/known' }, tr('Xem ai đã đăng ký')))],
        child: () => [which(x), checks(tr('Loại cảnh báo. Để trống là mọi loại'), Object.entries(ALERTS).map(([k, text]) => [k, text, 'shield-alert', x.alerts])),
          h('p', { className: 'info' }, tr('Cảnh báo của An toàn cho bé vẫn gửi như cũ. Luồng này làm thêm việc bạn chọn ở dưới, không thay người trông trẻ.'))],
        arrival: () => {
          const people = state.subjects.filter(s => s.kind === 'person' && !s.adminId), known = state.subjects.filter(s => s.kind === 'person' && s.id !== x.child && !state.children.children.some(c => c.id === s.id));
          const watched = () => state.children.children.some(c => c.id === x.child && c.enabled && Object.keys(c.cameras).some(id => !x.cameras.length || x.cameras.includes(id)));
          return [h('div', { className: 'row fields' }, people.length > 0 && field(tr('Bé nào'), select([['0', state.children.children.length ? tr('Mọi bé trong An toàn cho bé') : tr('Chọn bé')], ...people.map(s => [String(s.id), s.name])], String(x.child), v => { x.child = +v; x.subjects = x.subjects.filter(id => id !== x.child); changed(); draw(); })),
            button('plus', tr('Thêm tên'), () => pickChild(id => { x.child = id; changed(); draw(); }))),
            unknownFaces(() => (x.child && !watched() ? [x.child] : [])), h('div', { className: 'pair' }, field(tr('Bé về từ'), time(x, 'from')), field(tr('Đến'), time(x, 'to'))), days(x),
            checks(tr('Thấy bé ở camera nào thì tính là đã về. Để trống là mọi camera'), sortedCameras().map(c => [c.id, c.name, 'cctv', x.cameras, 0, able.length > 0 && h('small', { className: 'fits' }, markCamera(c.id, ['person']))])),
            known.length > 0 && checks(tr('Ai thường đưa bé về'), known.map(s => [s.id, s.name, 'user', x.subjects])),
            checks(tr('Báo khi nào. Để trống là cả hai'), Object.entries(ARRIVALS).map(([k, text]) => [k, text, 'bell', x.alerts])),
            h('p', { className: 'info' }, tr('Người đưa bé hiện là chưa nhận ra cho tới khi app nhớ khuôn mặt họ, hoặc bạn bấm tên họ trong ngày. Hôm nào bạn tự đón, bấm Bỏ qua ở luồng này.'))];
        },
        checkin: () => [h('p', { className: 'muted' }, tr('Chạy khi nhân viên nhập mã của khách hoặc bấm tên khách ở màn hình quầy. Khách phải đăng ký và đồng ý trước.')),
          checks(tr('Camera nhận ra khuôn mặt khách. Để trống thì chỉ dùng mã'), sortedCameras().map(c => [c.id, c.name, 'cctv', x.cameras ??= []])),
          h('p', { className: 'info' }, tr('Chọn camera nhìn thẳng mặt khách ở quầy. App so mặt mọi người tới đó với khách đã đồng ý, rồi quên ngay người khác. Hãy đặt thông báo ở quầy cho khách biết.'))],
        weather: () => {
          const these = spots.filter(s => (s.kind === 'rain') === (x.becomes === 'rain')), rain = x.becomes === 'rain';
          if (these.length === 1 && !x.spots.length) x.spots = [these[0].id];
          return [field(tr('Khi nào'), select(Object.entries(WEATHER), x.becomes, v => { if ((v === 'rain') !== rain) x.spots = []; x.becomes = v; changed(); draw(); })),
            these.length > 0 && checks(tr('Ở chỗ nào'), these.map(s => [s.id, s.name === cameraName(s.cameraId) ? s.name : `${s.name}, ${cameraName(s.cameraId)}`, rain ? 'cloud-rain' : 'sun', x.spots])),
            h('p', { className: 'info' }, !these.length ? (rain ? tr('Chưa có chỗ phơi nào được canh mưa.') : tr('Chưa vẽ chỗ nào để xem nắng.')) : rain ? tr('Lời nhắc mưa vẫn báo cả nhà như cũ. Luồng này làm thêm việc bạn chọn ở dưới. Mưa lúc không phơi đồ thì app không biết.') : tr('App cần ít nhất 3 ngày nắng để học, và báo chậm khoảng 10 phút. Trời nhiều mây thì app coi là không biết.'), ' ', h('a', { href: '#/settings/weather' }, tr('Mở Thời tiết hôm nay')))];
        },
        time: () => [field(tr('Lúc'), time(x, 'at')), days(x)],
        sensor: () => {
          const door = h('a', { href: '#/settings/gadgets' }, tr('Nối cảm biến'));
          if (!sensors.length) return [h('p', { className: 'info' }, tr('Chưa có cảm biến nào. Cảm biến cửa, rò nước, khói nối qua cổng thiết bị.'), ' ', door)];
          const sorts = [...new Set(sensors.map(sort))], mine = sorted.get(x) ?? sort(sensors.find(s => x.sensors.includes(s.id)) ?? sensors[0]), these = offered(sensors, mine, x.sensors);
          const words = turns(...these).filter(([k]) => !['low', 'high'].includes(k) || these.some(s => s[k] !== null) || k === x.becomes);
          if (!words.some(([k]) => k === x.becomes)) x.becomes = words[0][0];
          x.sensors = x.sensors.filter(id => these.some(s => s.id === id));
          if (these.length === 1) x.sensors = [these[0].id];
          return [sorts.length > 1 && field(tr('Loại cảm biến'), select(sorts.map(s => [s, s]), mine, v => { sorted.set(x, v); x.sensors = []; changed(); draw(); })),
            checks(tr('Cảm biến nào'), these.map(s => [s.id, s.name, signOf(s), x.sensors])), field(tr('Khi nó'), select(words, x.becomes, v => { x.becomes = v; changed(); })),
            !these.some(s => s.low !== null || s.high !== null) && !words.some(([k]) => k === 'high') && these[0].kind !== 'online' && h('p', { className: 'info' }, tr('Muốn chạy khi số đo vượt mức, hãy đặt mức cao hoặc thấp cho cảm biến trước.'), ' ', h('a', { href: '#/manage' }, tr('Mở Quản trị')))];
        },
      })[x.kind](),
      ifs: x => ({
        hours: () => [h('div', { className: 'pair' }, field(tr('Từ'), time(x, 'from')), field(tr('Đến'), time(x, 'to'))), days(x)],
        gap: () => [field(tr('Nghỉ giữa hai lần chạy'), pick(x, 'minutes', [1, 2, 5, 10, 30, 60, 240], v => length(v * 60)), tr('Tính riêng cho từng người, từng khách.'))],
        who: () => [field(tr('Trong nhà'), select([['', tr('Vừa thấy người trong số này')], ['x', tr('Không thấy ai trong số này')]], x.not ? 'x' : '', v => { x.not = !!v; changed(); draw(); })),
          checks(tr('Ai. Để trống là bất kỳ ai đã đặt tên'), state.subjects.filter(s => s.kind === 'person').map(s => [s.id, withMe(s), 'user', x.subjects])), unknownFaces(() => x.subjects.filter(id => !followed(id))),
          !x.not && ['seen', 'recognised', 'stranger'].includes(next.when?.kind) && field(tr('Thấy ở đâu'), select([['', tr('Camera nào cũng được')], ['x', tr('Cùng camera với ô Khi')]], x.here ? 'x' : '', v => { x.here = !!v; changed(); })), field(tr('Trong khoảng'), pick(x, 'minutes', [2, 5, 10, 30, 60, 240, 480], v => length(v * 60))),
          x.not && h('p', { className: 'info' }, tr('Không thấy chưa chắc là vắng nhà: có thể họ ở chỗ không có camera. Có camera đang che riêng tư thì app coi là không biết và không chạy luồng.'))],
        ask: () => { const text = h('input', { type: 'text', value: x.text, maxLength: 200, required: true, placeholder: tr('Có hơn ba người đang đứng chờ không?'), oninput: () => { x.text = text.value; changed(); } }); return [['time', 'sensor'].includes(next.when?.kind) && field(tr('Nhìn từ camera'), select(sortedCameras().map(c => [c.id, c.name]), x.cameraId ||= sortedCameras()[0]?.id, v => { x.cameraId = v; changed(); })), field(tr('Câu hỏi có hoặc không'), text, state.questions.enabled ? tr('Ảnh hiện tại được gửi tới dịch vụ AI, nhiều nhất 3 phút một lần. AI có thể nhầm.') : tr('AI đang tắt trên máy chủ.'))]; },
      })[x.kind](),
      thens: x => ({
        notify: () => [message(x, tr('Có người ở {camera} lúc {giờ}'))],
        screen: () => [message(x, tr('{tên}: {ghi chú}')), field(tr('Giữ trên màn hình'), pick(x, 'minutes', [2, 5, 10, 30, 60], v => length(v * 60)))],
        switch: () => {
          const usable = state.gadgets.filter(g => ['light', 'siren', 'curtain'].includes(g.kind)), g = usable.find(y => y.id === x.gadget) ?? usable[0];
          if (!g) return [h('p', { className: 'info' }, tr('Chưa có đèn, còi hay rèm nào nối với app.'), ' ', h('a', { href: '#/settings/gadgets' }, tr('Tìm thiết bị')))];
          x.gadget = g.id;
          const device = field(tr('Thiết bị', 1), select(usable.map(y => [String(y.id), y.name]), String(g.id), v => { x.gadget = +v; x.level = null; x.seconds ||= 300; changed(); draw(); }));
          if (g.kind === 'curtain') {
            x.level ??= 100;
            return [h('div', { className: 'pair' }, device, field(tr('Làm gì'), pick(x, 'level', [100, 75, 50, 25, 0], v => (v === 100 ? tr('Mở hết') : v === 0 ? tr('Đóng') : tr`Mở ${v}%`))))];
          }
          x.seconds ||= 300;
          x.level ??= null; // sent as null: left out, the server keeps the level the action had
          if (g.kind === 'siren' && x.seconds > 300) x.seconds = 60;
          const levels = [...new Set([25, 50, 75, 100, x.level].filter(Boolean))].sort((a, b) => a - b);
          return [h('div', { className: 'pair' }, device, field(tr('Rồi tắt sau'), pick(x, 'seconds', [30, 60, 300, 900, 3600].filter(s => g.kind !== 'siren' || s <= 300), length))),
            g.kind === 'light' && (g.dims || x.level) && field(tr('Độ sáng'), select([['', tr('Như lần trước')], ...levels.map(v => [String(v), `${v}%`])], String(x.level ?? ''), v => { if (v) x.level = +v; else x.level = null; changed(); }))].filter(Boolean);
        },
        webhook: () => { const url = h('input', { type: 'url', value: x.url ?? '', required: !x.host, maxLength: 500, autocomplete: 'off', spellcheck: false, placeholder: x.host ? tr`Đang dùng ${x.host}. Dán vào đây để đổi` : 'https://', oninput: () => { x.url = url.value; changed(); } }); return [field(tr('Địa chỉ webhook'), url, tr('Dán địa chỉ https của phần mềm nhận, như máy bán hàng, Zapier hay Make. Địa chỉ được mã hoá và không hiện lại.'))]; },
      })[x.kind](),
    };
    const block = (lane, x, i) => h('div', { className: 'block' }, h('header', {}, icon(BLOCKS[lane][x.kind][1]), h('strong', {}, BLOCKS[lane][x.kind][0]), x.kind === 'arrival' && helpLink('way-home'), x.kind === 'checkin' && helpLink('faces'), x.kind === 'stranger' && helpLink('strangers'),
      iconButton('x', tr`Bỏ ${BLOCKS[lane][x.kind][0]}`, () => { if (lane === 'when') next.when = undefined; else next[lane].splice(i, 1); changed(); draw(); lanes.querySelector(`[data-lane=${lane}] button`)?.focus(); })), inside[lane](x));

    function draw() {
      marks.length = faces.length = 0;
      const lane = id => {
        const blocks = id === 'when' ? next.when ? [next.when] : [] : next[id], [title, usual] = LANES[id], hint = id === 'ifs' && next.when?.kind === 'arrival' ? tr('Không cần. Bé đi học về đã có khung giờ và ngày riêng.') : usual;
        return h('section', { className: 'lane', 'data-lane': id, ondragover: e => { if (e.dataTransfer.types.includes(`text/${id}`)) e.preventDefault(); }, ondrop: e => { const k = e.dataTransfer.getData(`text/${id}`); if (k && !(id === 'ifs' && next.ifs.some(x => x.kind === k))) { e.preventDefault(); put(id, k); } } },
          h('h3', {}, title), h('div', { className: 'blocks' }, blocks.map((x, i) => block(id, x, i)), !blocks.length && h('p', { className: 'slot' }, hint),
            phone.matches && (id !== 'when' || !next.when) && h('div', { className: 'pieces' }, pieces(id))));
      };
      lanes.replaceChildren(...Object.keys(LANES).map(lane));
      palette.replaceChildren(h('h3', {}, tr('Khối')), h('small', {}, tr('Kéo vào ô bên phải, hoặc bấm để thêm.')), ...Object.keys(LANES).filter(id => kinds(id).length).map(id => h('div', { className: 'pieces' }, h('strong', {}, LANES[id][0]), pieces(id))));
      palette.hidden = phone.matches;
    }
    draw();

    const whole = () => { if (next.when && next.thens.length) return true; out.replaceChildren(h('p', { className: 'told failed' }, icon('triangle-alert'), h('span', {}, next.when ? tr('Hãy thêm ít nhất một việc vào ô Thì.') : tr('Hãy thêm một khối vào ô Khi.')))); return false; };
    const test = button('flask-conical', tr('Chạy thử trên 7 ngày qua'), e => whole() && run(e.currentTarget, async () => out.replaceChildren(...trial(await api('POST', '/api/automations/try', next)))));
    el = dialog(fresh ? tr('Luồng mới') : tr`Sửa ${next.name}`, h('form', { onsubmit: e => {
      e.preventDefault();
      if (whole()) run(save, async () => { await api(fresh ? 'POST' : 'PUT', fresh ? '/api/automations' : `/api/automations/${next.id}`, { ...next, enabled: fresh || next.enabled }); el.close(); await done(); }, fresh ? tr('Đã lưu và bật luồng') : tr('Đã lưu luồng'));
    } }, h('div', { className: 'stack' }, notes.length > 0 && h('div', { className: 'info' }, h('strong', {}, tr('AI đã dựng bản nháp này. Hãy xem lại trước khi lưu.')), notes.map(n => h('span', {}, n))),
      field(tr('Tên luồng'), name), h('label', { className: 'line' }, h('span', {}, tr('Hiện ở menu chính')), h('input', { type: 'checkbox', className: 'switch', checked: !!next.menu, onchange: e => { next.menu = e.target.checked; changed(); } })), h('div', { className: 'flow' }, palette, lanes), out), h('footer', {}, h('div', { className: 'row end wrap' }, test, save))), undefined, { guarded: true });
    el.classList.add('wide');
  }

  /** What a flow would have done on what the cameras saw. Nothing was sent. */
  function trial({ total, times, note, upcoming }) {
    return [h('h3', {}, upcoming ? tr('Luồng sẽ làm như sau') : total ? tr`Luồng sẽ chạy ${total} lần trong 7 ngày qua` : tr('Luồng sẽ không chạy lần nào trong 7 ngày qua')), note && h('p', { className: 'muted' }, note),
      times.length > 0 && h('ul', { className: 'times' }, times.map(t => h('li', {}, h('span', { className: 'thumb' }, t.event ? eventPicture(t.event, { alt: '' }) : icon('clock')), h('div', {}, h('strong', {}, t.text || t.camera), h('small', {}, [when(t.at), t.text && t.camera].filter(Boolean).join(', ')))))),
      total > times.length && h('small', {}, tr`Chỉ hiện ${times.length} lần gần nhất.`)].filter(Boolean);
  }

  /* ---------- leaving out ---------- */

  const nowS = () => Date.now() / 1000, midnight = days => { const d = new Date(); d.setHours(24 * (days + 1), 0, 0, 0); return d.getTime() / 1000; };
  const skipping = a => a.skips.find(s => s.from <= nowS() && nowS() < s.until);
  const spanned = s => (s.until === midnight(0) && s.from < midnight(0) ? tr('hết hôm nay') : tr`từ ${when(s.from)} đến ${when(s.until)}`);
  const skipText = s => [spanned(s), s.why, s.by && tr`${s.by} đặt`].filter(Boolean).join(', ');
  /** Leaves a flow out today, or for some hours or days. It comes back by itself. */
  function skipFlow(a, done) {
    const why = h('input', { type: 'text', maxLength: 100, placeholder: tr('Hôm nay ba mẹ tự đón') });
    const local = s => { const d = new Date(s * 1000); return new Date(d - d.getTimezoneOffset() * 60000).toISOString().slice(0, 16); };
    const from = h('input', { type: 'datetime-local', required: true, value: local(midnight(0)) }), until = h('input', { type: 'datetime-local', required: true, value: local(midnight(1) - 60) });
    const at = input => Math.floor(new Date(input.value).getTime() / 1000), add = h('button', {}, icon('calendar-off'), h('span', {}, tr('Bỏ qua khoảng này')));
    const put = (control, skips, told) => run(control, async () => { a.skips = await api('PUT', `/api/automations/${a.id}/skips`, skips); el.close(); await done(); }, told);
    const el = dialog(tr`Bỏ qua "${a.name}"`, h('div', { className: 'stack' },
      a.skips.length > 0 && h('ul', { className: 'people flows' }, a.skips.map(s => h('li', {}, icon('calendar-off'), h('div', {}, h('strong', {}, tr`Bỏ qua ${spanned(s)}`), h('small', {}, [s.why, s.by && tr`${s.by} đặt`].filter(Boolean).join(', '))), button('rotate-ccw', tr('Chạy lại'), e => put(e.currentTarget, a.skips.filter(x => x !== s), tr('Đã bỏ lần bỏ qua này')))))),
      h('p', { className: 'muted' }, tr('Trong lúc bỏ qua, luồng này không báo gì. Hết giờ thì tự chạy lại.')),
      field(tr('Lý do, không bắt buộc'), why),
      !skipping(a) && button('calendar-off', tr('Bỏ qua hôm nay'), e => put(e.currentTarget, [...a.skips, { from: Math.floor(nowS()), until: midnight(0), why: why.value }], tr('Đã bỏ qua hôm nay')), { className: 'primary' }),
      h('details', {}, h('summary', {}, tr('Chọn ngày giờ khác')), h('form', { className: 'stack', onsubmit: e => { e.preventDefault(); put(add, [...a.skips, { from: at(from), until: at(until) + 60, why: why.value }], tr('Đã đặt lần bỏ qua')); } }, h('div', { className: 'pair' }, field(tr('Từ'), from), field(tr('Đến hết'), until)), h('div', { className: 'row end' }, add)))));
  }

  /* ---------- in the main menu ---------- */

  /** What the flows in the menu are doing. */
  function menu() {
    const box = h('div', { className: 'pages' });
    let drawn;
    const reload = async () => { await load(); draw(); };
    const draw = () => {
      if (drawn === (drawn = JSON.stringify(flows.pinned))) return;
      box.replaceChildren(...flows.pinned.map(a => {
        const off = skipping(a);
        return h('section', { className: 'card' }, h('h2', {}, icon(SIGN[a.kind]), a.name),
          h('p', { className: a.problem ? 'failed' : 'muted' }, a.problem || (!a.enabled ? tr('Luồng đang tắt') : off ? tr`Đang bỏ qua ${skipText(off)}` : tr('Đang chạy'))),
          h('h3', {}, tr('Gần đây')), a.runs.length ? h('ul', { className: 'people' }, a.runs.map(r => h('li', {}, icon(r.failed ? 'triangle-alert' : 'check'), h('div', {}, h('strong', {}, [r.test && tr('Gửi thử'), r.about].filter(Boolean).join(': ') || when(r.at)), h('small', {}, [when(r.at), r.late && tr('Gửi bù sau khi mất mạng')].filter(Boolean).join(', ')), r.failed && h('small', { className: 'failed' }, r.failed))))) : h('p', { className: 'muted' }, tr('Chưa chạy lần nào')),
          h('div', { className: 'row end wrap' }, can('admin') && h('a', { className: 'button', href: '#/settings/automations' }, icon('pencil'), h('span', {}, tr('Sửa trong Cài đặt'))), a.maySkip && a.enabled && button('calendar-off', off ? tr('Đổi', 1) : tr('Bỏ qua'), () => skipFlow(a, reload), { 'aria-label': tr`Bỏ qua ${a.name}` })));
      }));
      if (!flows.pinned.length) box.replaceChildren(empty('workflow', tr('Chưa có luồng nào ở menu'), can('admin') ? tr('Mở một luồng trong Cài đặt rồi gạt Hiện ở menu chính.') : tr('Quản trị viên chọn luồng nào hiện ở đây.')));
    };
    draw();
    let asked = 0;
    const tick = () => { if (Date.now() - asked > 9000) { asked = Date.now(); reload().catch(() => {}); } };
    tick();
    main().replaceChildren(heading(tr('Tự động hoá')), box);
    return { tick, title: tr('Tự động hoá') };
  }

  /** On the page of the child: how today went, and the button to leave it out. */
  const waysHome = (c, done) => c.home.map(a => {
    const off = skipping(a), today = !a.days.length || a.days.includes(new Date().getDay()), hm = new Date().toTimeString().slice(0, 5);
    return h('div', { className: 'way' }, icon(off ? 'calendar-off' : a.state === 'late' ? 'triangle-alert' : 'house'), h('div', {}, h('small', {}, `${a.name}, ${a.from} – ${a.to}`),
      h('strong', { className: a.state === 'late' && !off ? 'failed' : '' }, off ? tr`Đang bỏ qua ${skipText(off)}` : a.today || (!today ? tr('Hôm nay không chờ') : hm < a.from ? tr`Bắt đầu chờ từ ${a.from}` : hm < a.to ? tr('Đang chờ bé về') : tr('Hôm nay chưa có tin'))),
      a.skips.filter(s => s !== off).map(s => h('small', {}, tr`Sẽ bỏ qua ${skipText(s)}`))),
      can('operator') && button(off ? 'rotate-ccw' : 'calendar-off', off ? tr('Đổi', 1) : tr('Bỏ qua'), () => skipFlow(a, done), { 'aria-label': off ? tr`Đổi lần bỏ qua ${a.name}` : tr`Bỏ qua ${a.name}` }), helpLink('way-home'));
  });

  /* ---------- the page ---------- */

  /** What the cameras of a way home saw on one day, so that a miss can be understood and put right. */
  async function arrivalDay(a, at) {
    const box = h('div', { className: 'stack' }, h('p', { className: 'loading' }, tr('Đang tải')));
    dialog(tr`${a.name}, ${a.when.from} đến ${a.when.to}`, box);
    const draw = async () => {
      const day = await api('GET', `/api/automations/${a.id}/seen?at=${at}`), { groups } = await api('GET', `/api/people?from=${day.from}&to=${day.to}`);
      const kid = day.children.length === 1 && day.children[0];
      const words = c => !c.events ? tr('Camera không báo có chuyển động nào. Hãy chọn camera khác nhìn thấy lối vào.') : !c.people ? tr`${c.events} lần có chuyển động, nhưng app không thấy rõ người nào. Có thể người ở quá xa hoặc bị khuất.`
        : c.child ? tr`Thấy ${c.people} người, có nhận ra bé.` : !c.faces ? tr`Thấy ${c.people} người, không rõ mặt ai. Nên chọn thêm camera ngang tầm mặt, gần lối vào.` : tr`Thấy ${c.people} người, rõ mặt ${c.faces} người, không nhận ra bé.`;
      const shown = groups.filter(g => day.cameras.some(c => c.groups.includes(g.id)) && g.pictures.length);
      box.replaceChildren(h('ul', { className: 'people' }, day.cameras.map(c => h('li', {}, icon(c.child ? 'check' : 'cctv'), h('div', {}, h('strong', {}, cameraName(c.cameraId)), h('small', {}, words(c)))))),
        ...(shown.length ? [h('h3', {}, tr('Người camera đã thấy')), kid ? h('p', { className: 'muted' }, tr`Thấy ${kid.name} thì bấm Đây là ${kid.name}. App nhớ thêm để lần sau nhận ra.`) : '',
          h('ul', { className: 'people' }, shown.map(g => h('li', {}, h('span', { className: 'thumb face' }, h('img', { src: `/api/people/pictures/${g.pictures[0]}`, alt: '' })), h('div', {}, h('strong', {}, g.name || tr('Chưa rõ là ai')), h('small', {}, `${when(g.at)}, ${g.cameras.map(cameraName).join(', ')}`)),
            kid && g.subjectId !== kid.id && button('check', tr`Đây là ${kid.name}`, e => run(e.currentTarget, async () => { await api('PUT', `/api/people/${g.id}`, { subjectId: kid.id }); await draw(); }, tr`Đã ghi là ${kid.name}`)))))]
          : [h('p', { className: 'muted' }, tr('Không còn ảnh người nào trong khung giờ này. Ảnh chỉ được giữ 3 ngày.'))]));
    };
    await draw().catch(error => box.replaceChildren(h('p', { className: 'failed' }, error.message)));
  }

  async function past(a) {
    const box = h('div', { className: 'stack' }, h('p', { className: 'loading' }, tr('Đang tải')));
    dialog(tr`Lịch sử: ${a.name}`, box);
    try {
      const runs = await api('GET', `/api/automations/${a.id}/runs`);
      box.replaceChildren(runs.length ? h('ul', { className: 'people' }, runs.map(r => h('li', {}, icon(r.failed ? 'triangle-alert' : 'check'), h('div', {}, h('strong', {}, [r.test && tr('Gửi thử'), r.about].filter(Boolean).join(': ') || when(r.at)), h('small', {}, [when(r.at), r.late && tr('Gửi bù sau khi mất mạng')].filter(Boolean).join(', ')), r.failed && h('small', { className: 'failed' }, r.failed)), a.when.kind === 'arrival' && !r.test && button('eye', tr('Xem app đã thấy gì'), () => arrivalDay(a, r.at)))))
        : empty('history', tr('Chưa chạy lần nào'), tr('Mỗi lần luồng chạy được ghi ở đây trong 30 ngày.')));
    } catch (error) { box.replaceChildren(h('p', { className: 'failed' }, error.message)); }
  }

  const SIGN = Object.fromEntries(Object.entries(BLOCKS.when).map(([k, [, sign]]) => [k, sign]));
  const row = (a, reload) => {
    const path = `/api/automations/${a.id}`;
    const on = h('input', { type: 'checkbox', className: 'switch', checked: a.enabled, 'aria-label': tr`Bật luồng ${a.name}`, onchange: async () => { await run(on, () => api('PUT', path, { ...a, enabled: on.checked }), on.checked ? tr`Đã bật ${a.name}` : tr`Đã tắt ${a.name}`); await reload(); } });
    return h('li', {}, icon(SIGN[a.when.kind]), h('div', {}, h('strong', {}, a.name), h('small', {}, sentence(a)), a.problem ? h('small', { className: 'failed' }, a.problem) : skipping(a) ? h('small', { className: 'off' }, icon('calendar-off'), tr`Đang bỏ qua ${skipText(skipping(a))}`) : h('small', {}, a.lastAt ? tr`Chạy gần nhất ${when(a.lastAt)}` : tr('Chưa chạy lần nào')), a.alone && !a.problem && h('small', { className: 'off' }, icon('wifi-off'), tr('Đèn, còi vẫn chạy khi mất mạng'))),
      a.enabled && button('calendar-off', skipping(a) ? tr('Đổi', 1) : tr('Bỏ qua'), () => skipFlow(a, reload), { 'aria-label': tr`Bỏ qua ${a.name}` }),
      rare(a, button('pencil', tr('Sửa'), () => edit(a, reload)), button('send', tr('Gửi thử ngay'), async e => {
        const c = e.currentTarget;
        if (await confirm(tr`Gửi thử "${a.name}"?`, tr('Gửi thử'), tr('Các việc trong ô Thì được làm thật một lần với dữ liệu mẫu: cả nhà nhận cảnh báo, đèn hoặc còi bật lên.'))) { await run(c, async () => { const { done } = await api('POST', `${path}/run`); dialog(tr('Kết quả gửi thử'), h('ul', { className: 'people' }, done.map(d => h('li', {}, icon(d.failed ? 'triangle-alert' : 'check'), h('div', {}, h('strong', {}, BLOCKS.thens[d.kind][0]), h('small', { className: d.failed ? 'failed' : '' }, d.failed || tr('Đã làm xong'))))))); }); await reload(); }
      }), button('history', tr('Lịch sử'), () => past(a)), button('trash-2', tr('Xoá'), async e => { const c = e.currentTarget; if (await confirm(tr`Xoá luồng "${a.name}"?`, tr('Xoá'), tr('Lịch sử chạy của luồng này cũng bị xoá.'), true)) { await run(c, () => api('DELETE', path), tr('Đã xoá luồng')); await reload(); } }, { className: 'risky' })), on);
  };

  function all() {
    let skip = +new URLSearchParams(location.hash.split('?')[1]).get('skip');
    const out = h('div', { className: 'pages' });
    let group = 'child';
    const changed = () => Promise.all([redraw(), load()]); // the menu too
    const redraw = async () => {
      let got;
      try { [got, able] = await Promise.all([api('GET', '/api/automations'), api('GET', '/api/capabilities').catch(() => able)]); } catch (error) { return void (out.dataset.drawn ?? out.replaceChildren(empty('wifi-off', tr('Chưa tải được các luồng'), error.message, again(redraw)))); }
      out.dataset.drawn = '';
      const { automations, templates, ai } = got;
      ({ unwatched, sensors, spots, people: recognises } = got);
      const words = h('input', { type: 'text', required: true, maxLength: 500, 'aria-label': tr('Mô tả luồng bằng lời'), placeholder: tr('Có người ở cổng sau 22 giờ thì bật đèn sân và báo cả nhà') }), send = h('button', { className: 'primary' }, icon('sparkles'), h('span', {}, tr('Dựng luồng')));
      const blank = { name: '', enabled: true, ifs: [], thens: [] }, shelf = h('div', { className: 'shelf' }), chips = h('div', { className: 'kinds', role: 'group', 'aria-label': tr('Nhóm mẫu') });
      const showShelf = () => {
        chips.replaceChildren(...Object.entries(GROUPS).filter(([k]) => templates.some(t => t.group === k)).map(([k, [text, sign]]) => button(sign, text, () => { group = k; showShelf(); chips.querySelector('[aria-pressed=true]').focus(); }, { 'aria-pressed': String(k === group) })));
        shelf.replaceChildren(...templates.filter(t => t.group === group).map(t => h('article', { className: 'card template' }, h('h3', {}, t.name), h('p', { className: 'muted' }, t.about), !t.missing && reach(t.automation), (t.missing || t.note) && h('p', { className: 'needs' }, icon('triangle-alert'), h('span', {}, t.missing || t.note)),
          t.href ? h('a', { className: 'button', href: t.href }, t.missing ? tr('Thiết lập trước') : t.group === 'child' ? tr('Mở trang của bé') : tr('Mở Thời tiết hôm nay')) : button('plus', tr('Dùng mẫu này'), () => t.child ? pickChild(id => edit(about(t.automation, id), changed, [], id)) : edit(structuredClone(t.automation), changed)))));
      };
      showShelf();
      out.replaceChildren(
        h('section', { className: 'card' }, h('h2', {}, icon('workflow'), tr('Tự động hoá'), helpLink('automations')), h('p', { className: 'muted' }, tr('Khi camera thấy một điều, nếu đúng lúc, thì app tự làm việc bạn chọn.')),
          automations.length ? h('ul', { className: 'people flows' }, automations.map(a => row(a, changed))) : h('p', { className: 'muted' }, tr('Chưa có luồng nào. Chọn một mẫu ở dưới, viết bằng lời, hoặc tự ghép từ khối trống.')),
          h('div', { className: 'row end wrap' }, h('a', { className: 'button', href: '#/counter' }, icon('monitor'), h('span', {}, tr('Màn hình quầy'))), button('cctv', tr('Camera làm được gì'), abilities), button('plus', tr('Tạo luồng'), () => edit(blank, changed), { className: 'primary' }))),
        h('section', { className: 'card' }, h('h2', {}, icon('sparkles'), tr('Viết bằng lời')), ai ? h('form', { className: 'row words', onsubmit: e => { e.preventDefault(); run(send, async () => { const { automation, notes } = await api('POST', '/api/automations/draft', { text: words.value }); edit(automation, changed, notes); }); } }, words, send)
          : h('p', { className: 'muted' }, tr('Cần bật dịch vụ AI để viết luồng bằng lời.'), ' ', h('a', { href: '#/settings/ai' }, tr('Mở Dịch vụ AI')))),
        h('section', { className: 'stack' }, h('h2', {}, icon('layers'), tr('Mẫu làm sẵn')), chips, shelf),
        h('p', { className: 'muted' }, tr('Nhắc cửa mở quá lâu hay đèn còn sáng nằm ở'), ' ', h('a', { href: '#/settings/reminders' }, tr('Lời nhắc')), '.'));
      fit(shelf, 270, false);
      const one = automations.find(a => a.id === skip); // from the button on a notification
      skip = 0;
      if (one) { history.replaceState(null, '', '#/settings/automations'); skipFlow(one, changed); }
    };
    out.replaceChildren(h('p', { className: 'loading' }, tr('Đang tải')));
    redraw();
    flows.fresh = redraw;
    return out;
  }

  /* ---------- the counter ---------- */

  function editCustomer(c, done) {
    const next = { ...c }, save = h('button', { className: 'primary' }, tr('Lưu'));
    const name = h('input', { type: 'text', value: c.name, required: true, maxLength: 60, placeholder: tr('Chị Lan'), oninput: () => { next.name = name.value; } }), note = h('input', { type: 'text', value: c.note, maxLength: 200, placeholder: tr('Cà phê sữa ít đường'), oninput: () => { next.note = note.value; } });
    const el = dialog(c.id ? tr`Sửa ${c.name}` : tr('Thêm khách quen'), h('form', { onsubmit: e => { e.preventDefault(); run(save, async () => { const saved = await api(c.id ? 'PUT' : 'POST', c.id ? `/api/customers/${c.id}` : '/api/customers', next); el.close(); await done(); if (!c.id) dialog(tr`Mã của ${saved.name}`, h('div', { className: 'stack' }, h('p', { className: 'code' }, saved.code), h('p', {}, tr('Đưa mã này cho khách. Lần sau khách chỉ cần đọc mã ở quầy.')))); }); } },
      h('div', { className: 'stack' }, field(tr('Tên khách muốn được gọi'), name), field(tr('Món quen, ghi chú'), note), !c.id && h('label', { className: 'row agree' }, h('input', { type: 'checkbox', required: true, onchange: e => { next.agreed = e.target.checked; } }), h('span', {}, tr('Khách đồng ý cho quán lưu tên và món quen để phục vụ nhanh hơn. Khách đòi xoá lúc nào cũng được.'))), h('div', { className: 'row end' }, save))), undefined, { guarded: true });
    name.focus();
  }

  /** The face of a regular: kept only when they agree to that too. */
  const faceOf = (c, cameras, done) => takeFaces({ who: c, url: `/api/customers/${c.id}/faces`, done,
    consents: [['1', tr('Khách đồng ý cho quán dùng khuôn mặt để nhận ra mình khi tới. App chỉ giữ dãy số mô tả khuôn mặt, không giữ ảnh, và xoá khi khách yêu cầu. Không đồng ý thì vẫn dùng mã.')]],
    notes: [h('div', { className: 'row' }, h('small', {}, tr('Không đăng ký cho trẻ em.')), helpLink('faces')), !cameras && h('p', { className: 'info' }, tr('Chưa có camera nào được chọn để nhận khuôn mặt.'), ' ', can('admin') ? h('a', { href: '#/settings/automations' }, tr('Chọn trong luồng Khách quen tới quầy')) : tr('Hãy nhờ quản trị viên chọn trong luồng Khách quen tới quầy.'))],
    loses: tr('Khách vẫn dùng được mã. Muốn nhận khuôn mặt lại thì phải hỏi và chụp lại.') });

  function counter() {
    const cards = h('div', { className: 'orders', 'aria-live': 'polite' }), people = h('div', { className: 'regulars' }), code = h('input', { type: 'text', inputMode: 'numeric', autocomplete: 'off', pattern: '[0-9]{6}', maxLength: 6, required: true, placeholder: '000000', 'aria-label': tr('Mã khách 6 số') }), go = h('button', { className: 'primary' }, tr('Nhập'));
    const find = h('input', { type: 'search', placeholder: slash(tr('Tìm khách')), 'aria-label': tr('Tìm khách'), oninput: () => draw() }), told = h('p', { className: 'info', hidden: true }, tr('Chưa bật luồng nào cho khách quen, nên bấm Đã tới chưa có tác dụng.'), ' ', can('admin') ? h('a', { href: '#/settings/automations' }, tr('Bật mẫu Khách quen tới quầy')) : tr('Hãy nhờ quản trị viên bật mẫu Khách quen tới quầy.'));
    let got;
    const tick = async () => { try { got = await api('GET', '/api/counter'); draw(); } catch (error) { if (!got) cards.replaceChildren(empty('wifi-off', tr('Chưa tải được màn hình quầy'), error.message, again(tick))); } };
    const checkin = (control, body) => run(control, async () => { await api('POST', '/api/counter/checkin', body); code.value = ''; await tick(); });
    const old = new Map();
    function draw() {
      const live = new Set(got.cards.map(c => c.id));
      for (const [id, el] of old) if (!live.has(id)) { el.remove(); old.delete(id); }
      cards.querySelector('.empty')?.remove();
      for (const c of got.cards) if (!old.has(c.id)) { // a card that stands keeps its place and the keyboard's
        const el = h('article', { className: 'card order' }, h('small', {}, c.flow, ', ', clock(c.at)), h('strong', {}, c.text), c.guess && h('small', { className: 'failed' }, tr('App đoán tên này, chưa ai xác nhận.')), button('check', tr('Xong'), e => run(e.currentTarget, async () => { await api('POST', `/api/counter/${c.id}/done`); await tick(); }), { className: 'primary', 'aria-label': tr`Xong: ${c.text}` }));
        old.set(c.id, el);
        cards.prepend(el);
      }
      if (!got.cards.length) cards.append(empty('monitor', tr('Chưa có gì cần chuẩn bị'), tr('Thẻ hiện ở đây khi khách quen tới quầy hoặc một luồng gửi lên.')));
      told.hidden = got.checkin;
      const asked = plain(find.value.trim()), shown = got.customers.filter(c => plain(`${c.name} ${c.note}`).includes(asked));
      find.hidden = got.customers.length < 9;
      const reload = tick;
      people.replaceChildren(shown.length ? h('ul', { className: 'people' }, shown.map(c => h('li', {}, icon('user'), h('div', {}, h('strong', {}, c.name), h('small', {}, [c.note, tr`mã ${c.code}`, c.faces > 0 && tr('đã đăng ký khuôn mặt')].filter(Boolean).join(', '))), button('user-check', tr('Đã tới'), e => checkin(e.currentTarget, { id: c.id }), { 'aria-label': tr`${c.name} đã tới` }),
        rare(c, button('pencil', tr('Sửa'), () => editCustomer(c, reload)), button('scan-face', tr('Khuôn mặt'), () => faceOf(c, got.faces, reload)), button('trash-2', tr('Xoá'), async e => { const b = e.currentTarget; if (await confirm(tr`Xoá ${c.name}?`, tr('Xoá'), tr('Tên, món quen, mã, khuôn mặt và lịch sử của khách bị xoá hẳn.'), true)) { await run(b, () => api('DELETE', `/api/customers/${c.id}`), tr('Đã xoá khách')); await reload(); } }, { className: 'risky' })))))
        : h('p', { className: 'muted' }, got.customers.length ? tr('Không có khách nào khớp.') : tr('Chưa có khách quen nào. Thêm khách khi họ đồng ý.')));
    }
    const m = main();
    m.replaceChildren(h('header', { className: 'top' }, h('div', { className: 'row' }, can('admin') && h('a', { className: 'button plain square', href: '#/settings/automations', 'aria-label': tr('Về Cài đặt'), title: tr('Về Cài đặt') }, icon('arrow-left')), h('h1', {}, tr('Màn hình quầy'))), h('div', { className: 'row' }, button('plus', tr('Thêm khách'), () => editCustomer({ name: '', note: '' }, tick)))),
      h('div', { className: 'counter' }, cards, h('section', { className: 'card' }, h('h2', {}, icon('user-check'), tr('Khách tới quầy'), helpLink('counter')), h('form', { className: 'row', onsubmit: e => { e.preventDefault(); checkin(go, { code: code.value }); } }, code, go), told, find, people)));
    cards.replaceChildren(h('p', { className: 'loading' }, tr('Đang tải')));
    tick().then(() => cards.querySelector('.loading')?.remove());
    return { tick, title: tr('Màn hình quầy') };
  }

  /** In the settings: everything for an admin, the way to the counter for an operator. */
  const part = () => can('admin') ? all() : h('section', { className: 'card' }, h('h2', {}, icon('monitor'), tr('Màn hình quầy'), helpLink('counter')), h('p', { className: 'muted' }, tr('Khách quen tới thì tên và món quen hiện ở đây.')),
    h('div', { className: 'row end' }, h('a', { className: 'button primary', href: '#/counter' }, icon('monitor'), h('span', {}, tr('Mở Màn hình quầy')))));

  /** For the menu: the flows that were put there, and the counter for somebody who uses only that. */
  const load = async () => {
    flows.pinned = await api('GET', '/api/menu');
    drawNav();
    if (can('operator') && !can('admin')) ({ used: flows.used } = await api('GET', '/api/counter'));
  };
  const flows = { counter, menu, part, load, waysHome, skipFlow, pinned: [], used: false, fresh: () => {} };

  return flows;
}
