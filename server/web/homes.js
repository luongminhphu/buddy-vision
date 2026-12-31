// Several homes under one server: how each is doing, the rules they follow, lights and sirens, and hoạt động thường nhật.
// The way a home gets connected is another file. The parts of the page come from app.js, which hands them over once.
import { icon } from './icons.js';
import { tr } from './i18n.js';

const GADGETS = { light: [tr('Đèn'), 'lightbulb'], siren: [tr('Còi'), 'siren'], lock: [tr('Khoá cửa'), 'lock'], curtain: [tr('Rèm'), 'blinds'] };
// A later version's kind is shown by its name, with nothing to press.
const kindOf = g => GADGETS[g.kind] ?? [tr('Thiết bị'), 'plug'];
// The slider order that still waits, by gadget: whatever is pressed next replaces it.
const waiting = new Map();
const KINDS = { person: tr('Người'), vehicle: tr('Xe'), pet: tr('Vật nuôi'), motion: tr('Chuyển động') };

export default function homesOf({ h, button, iconButton, field, select, empty, api, run, section, confirm, dialog, when, fit, state, can, helpLink, cameraHref, cameraName, sortedCameras, condition, heading, clock, phone, keepFocus }) {
  const nameOf = home => home.id === 0 ? tr('Nhà có máy chủ') : home.name;
  const far = () => state.homes.homes.some(x => x.id !== 0);
  const length = s => (s < 60 ? tr`${s} giây` : s < 3600 ? tr`${s / 60} phút` : s === 3600 ? tr('1 giờ') : tr`${s / 3600} giờ`);

  /** Everything the page shows. One part that fails leaves the others as they were. */
  async function load() {
    await Promise.all(['homes', 'gadgets', 'rhythm'].map(async x => { state[x] = await api('GET', `/api/${x}`); }));
    state.homesAt = Date.now();
  }
  /** Anybody with something to see there gets the page. */
  const worth = () => can('admin') || far() || state.gadgets.length > 0 || !!state.rhythm.mine || state.rhythm.shared.length > 0;

  /* ---------- Hoạt động thường nhật ---------- */

  const MOODS = { started: 'on', waiting: 'wait', late: 'bad', learning: 'wait', unknown: 'off' };
  const mood = r => ({
    started: tr`Đã bắt đầu ngày mới, thấy có người từ ${clock(r.at)}`, waiting: tr`Chưa thấy ai, vẫn trong giờ thường lệ`, late: tr`Hôm nay khác mọi ngày: chưa thấy ai`,
    learning: tr`Đang làm quen, mới có ${r.days} trên ${r.needs} ngày`, unknown: tr`Không biết: camera không nhìn thấy trọn buổi sáng`,
  })[r.state];
  const rhythmRow = r => h('li', {}, icon('sun'), h('div', {}, h('strong', {}, r.name ? tr`Nhà của ${r.name}` : tr('Nhà của bạn')), h('small', {}, h('span', { className: `lamp ${MOODS[r.state]}` }, mood(r), '.'), r.usual && [' ', tr`Thường từ khoảng ${r.usual}.`])));

  function chooseRhythm(done) {
    const mine = state.rhythm.mine ?? { cameras: [], people: [] }, next = { cameras: new Set(mine.cameras), people: new Set(mine.people) };
    const save = h('button', { className: 'primary' }, state.rhythm.mine ? tr('Lưu') : tr('Tôi đồng ý bật'));
    const hint = h('p', { className: 'muted', id: 'rhythm-hint', role: 'status' });
    save.setAttribute('aria-describedby', hint.id);
    const check = () => { save.disabled = !next.cameras.size; hint.textContent = save.disabled ? tr('Hãy chọn ít nhất một camera ở trên.') : ''; };
    const list = (set, items) => h('div', { className: 'checks' }, items.map(([id, name, sign]) => h('label', {}, h('input', { type: 'checkbox', checked: set.has(id), onchange: e => { set[e.target.checked ? 'add' : 'delete'](id); check(); } }), icon(sign), h('span', {}, name))));
    check();
    const el = dialog(tr('Hoạt động thường nhật của tôi'), h('form', { onsubmit: e => {
      e.preventDefault();
      run(save, async () => { await api('PUT', '/api/rhythm', { cameras: [...next.cameras], people: [...next.people] }); el.close(); await done(); }, tr('Đã lưu hoạt động thường nhật'));
    } }, h('div', { className: 'stack' },
      h('p', {}, tr('Bạn và người bạn chọn chỉ thấy một dòng: nhà đã bắt đầu ngày mới, chưa, hay app không biết. Hoạt động thường nhật không gửi hình và không cho biết ai làm gì.')),
      h('section', {}, h('h3', {}, tr('Camera nơi bạn hay đi qua buổi sáng')), list(next.cameras, sortedCameras().map(c => [c.id, c.name, 'cctv'])), h('small', {}, tr('Camera phải tự nhận ra người. Phòng khách hoặc bếp là hợp nhất.'))),
      h('section', {}, h('h3', {}, tr('Cho ai khác xem, không bắt buộc')), state.rhythm.people.length ? list(next.people, state.rhythm.people.map(p => [p.id, p.name, 'user'])) : h('p', { className: 'muted' }, tr('Bạn luôn xem được của mình. Người thân hiện ở đây sau khi được thêm và đăng nhập lần đầu.'), can('admin') && [' ', h('a', { href: '#/settings/users' }, tr('Thêm người'))])),
      hint, h('div', { className: 'row end' }, save))), undefined, { guarded: true });
  }

  const rhythm = box => section(box, tr('Hoạt động thường nhật của tôi'), async () => { state.rhythm = await api('GET', '/api/rhythm'); }, () => {
    const { mine, now } = state.rhythm, reload = () => rhythm(box);
    box.replaceChildren(...[h('h2', {}, icon('sun'), tr('Hoạt động thường nhật của tôi'), helpLink('rhythm')),
      h('p', { className: 'muted' }, tr('Mỗi sáng người thân biết nhà bạn đã bắt đầu ngày mới, không cần xem camera. Bật được ở nhà này và ở nhà từ xa. Mỗi người tự bật trên tài khoản của mình, không ai bật thay, kể cả quản trị viên.')),
      mine ? [h('dl', {}, condition('on', tr('Đang bật')), h('dt', {}, tr('Hôm nay')), h('dd', {}, mood(now)), h('dt', {}, tr('Ai được xem')), h('dd', {}, state.rhythm.people.filter(p => mine.people.includes(p.id)).map(p => p.name).join(', ') || tr('Chỉ mình bạn')), h('dt', {}, 'Camera'), h('dd', {}, mine.cameras.map(cameraName).join(', ') || tr('Không còn camera nào'))),
        h('p', { className: 'info' }, tr('App cần 7 ngày để làm quen. Chưa có thông báo đẩy, hãy xem ở trang Địa điểm.')),
        h('div', { className: 'row pairs' }, button('pencil', tr('Đổi lựa chọn'), () => chooseRhythm(reload)),
          button('x', tr('Tắt'), e => run(e.currentTarget, async () => { await api('DELETE', '/api/rhythm'); await reload(); }, tr('Đã tắt. Không ai còn thấy hoạt động thường nhật của bạn.')), { className: 'plain risky' }))]
        : [h('dl', {}, condition('off', tr('Đang tắt'))), state.cameras.length ? h('div', { className: 'row end' }, button('sun', tr('Bật hoạt động thường nhật'), () => chooseRhythm(reload))) : h('p', { className: 'muted' }, tr('Bạn chưa được xem camera nào.'))]].flat());
  });

  /* ---------- lights, sirens, curtains and locks ---------- */

  const homeName = id => nameOf(state.homes.homes.find(x => x.id === id) ?? { id });
  const beside = g => (g.cameraId ? cameraName(g.cameraId) : far() ? homeName(g.node) : tr('Cổng thiết bị'));

  const gadgetState = g => g.problem || (g.isOn ? g.offAt ? tr`Đang bật, tự tắt lúc ${clock(g.offAt)}` : tr('Đang bật') : g.switchedAt ? g.kind === 'lock' ? tr`Mở gần nhất ${when(g.switchedAt)}` : tr`Đã tắt ${when(g.switchedAt)}` : tr('Chưa bấm lần nào'));
  const curtainState = g => g.problem || (g.level === null ? tr('Chưa rõ đang mở bao nhiêu') : g.level <= 0 ? tr('Đã đóng') : g.level >= 100 ? tr('Đã mở hết') : tr`Đang để mở ${Math.round(g.level)}%`);

  function gadgetRow(g, reload) {
    const curtain = g.kind === 'curtain', state_ = h('small', { className: g.problem ? 'failed' : '', role: 'status' }, curtain ? curtainState(g) : gadgetState(g));
    const send = (control, body, done) => {
      state_.textContent = tr('Đang gửi…');
      return run(control, async () => {
        try { await api('POST', `/api/gadgets/${g.id}/switch`, body); } finally { await reload(); }
        if (curtain) setTimeout(() => reload().catch(() => {}), 8000); // it is on its way for a while
      }, done);
    };
    const press = (body, done, ask) => async e => {
      const b = e.currentTarget;
      if (ask && !await confirm(ask, tr('Bật'))) return;
      clearTimeout(waiting.get(g.id));
      await send(b, body, done);
    };
    // The order goes when the slider is let go; the arrow keys tell each step, so it waits for the last one.
    const slide = (name, help, min, body) => {
      const at = g.level === null ? null : Math.max(min, Math.round(g.level)), out = h('output', {}, at === null ? '' : `${at}%`);
      const input = h('input', { type: 'range', min, max: 100, step: 1, 'aria-label': `${name} ${g.name}`, oninput: () => { out.textContent = `${input.value}%`; },
        onchange: () => { clearTimeout(waiting.get(g.id)); waiting.set(g.id, setTimeout(() => send(input, body(+input.value), curtain ? tr`${g.name} đang chạy` : tr`Đã chỉnh ${g.name}`), 600)); } });
      input.value = at ?? min;
      return h('div', { className: 'range' }, h('span', {}, name, helpLink(help)), out, input); // a label would pass a tap on its words to the "?"
    };
    const may = can(g.kind === 'lock' ? 'admin' : 'operator');
    const act = (text, body, done, ask) => button('', text, press(body, done, ask), { 'aria-label': `${text} ${g.name}` });
    if (!GADGETS[g.kind]) return h('li', {}, icon(kindOf(g)[1]), h('div', {}, h('strong', {}, g.name)));
    return h('li', { className: 'switching' }, icon(kindOf(g)[1]), h('div', {}, h('strong', {}, g.name), state_),
      may && (g.kind === 'lock' ? act(tr('Mở'), { on: true }, tr`Đã bật ${g.name}`, tr`Mở ${g.name}? Khoá tự đóng lại sau 10 giây.`)
        : curtain ? [h('span', { className: 'acts' }, act(tr('Mở'), { on: true }, tr`Đang mở ${g.name}`), g.stops && act(tr('Dừng'), { stop: true }, tr`Đã dừng ${g.name}`), act(tr('Đóng'), { on: false }, tr`Đang đóng ${g.name}`)),
          slide(tr('Độ mở'), 'curtain', 0, level => ({ level }))]
        : [!g.isOn && act(tr('Bật'), { on: true }, tr`Đã bật ${g.name}`, g.kind === 'siren' && tr`Bật ${g.name}? Còi tự tắt sau 1 phút.`), (g.isOn || g.problem) && act(tr('Tắt'), { on: false }, tr`Đã tắt ${g.name}`),
          g.dims && slide(tr('Độ sáng'), 'dim', 1, level => ({ on: true, level }))]));
  }

  function editGadget(g, done) {
    const next = { ...g, kind: g.kind || 'light', name: g.id ? g.name : '' }, save = h('button', { className: 'primary' }, tr('Lưu'));
    const name = h('input', { type: 'text', value: next.name, required: true, maxLength: 60, placeholder: tr('Đèn sân') });
    const hint = h('small', {}), say = () => { hint.textContent = { curtain: tr('Người vận hành mở đóng được, Tự động hoá cũng vậy.'), light: tr('Người vận hành bấm được, lời nhắc tự bật được.'), siren: tr('Tự tắt sau nhiều nhất 5 phút.'), lock: tr('Chỉ quản trị viên bấm được. Lời nhắc không bao giờ tự mở khoá.') }[next.kind]; };
    say();
    const el = dialog(g.id ? tr('Sửa thiết bị') : tr('Thêm thiết bị'), h('form', { onsubmit: e => {
      e.preventDefault();
      run(save, async () => { await api(g.id ? 'PUT' : 'POST', g.id ? `/api/gadgets/${g.id}` : '/api/gadgets', { ...next, name: name.value }); el.close(); await done(); }, tr('Đã lưu thiết bị'));
    } }, h('div', { className: 'stack' }, g.cameraId && h('p', { className: 'muted' }, tr`Nối với camera ${cameraName(g.cameraId)}. Camera không cho biết dây này nối tới gì, nên bạn hãy chọn.`),
      h('div', { className: 'pair' }, field(tr('Đây là'), select(Object.entries(GADGETS).filter(([k]) => (k === 'curtain') === (g.kind === 'curtain') && (k !== 'lock' || g.cameraId)).map(([k, [text]]) => [k, text]), next.kind, v => { next.kind = v; say(); })), field(tr('Tên gọi'), name)), hint, h('div', { className: 'row end' }, save))), undefined, { guarded: true });
    name.focus();
  }

  const gadgets = box => section(box, tr('Thiết bị thông minh'), async () => { state.gadgets = await api('GET', '/api/gadgets'); }, () => {
    const list = state.gadgets, reload = () => gadgets(box), offer = h('div', { className: 'stack' });
    const find = button('search', tr('Tìm trên camera'), e => run(e.currentTarget, async () => {
      const { found, silent } = await api('GET', '/api/gadgets/found');
      offer.replaceChildren(...[found.length ? h('ul', { className: 'people' }, found.map(g => h('li', {}, icon('plug'), h('div', {}, h('strong', {}, cameraName(g.cameraId)), h('small', {}, g.option.startsWith('relay/') ? tr`Ngõ ra ${g.name}` : tr`Lệnh ${g.name}`)), button('plus', tr('Thêm'), () => editGadget(g, reload), { 'aria-label': tr`Thêm ${g.name} của ${cameraName(g.cameraId)}` }))))
        : h('p', { className: 'info' }, tr('Không camera nào có thêm ngõ ra hoặc lệnh bật tắt.')), silent.length > 0 && h('p', { className: 'told failed' }, icon('triangle-alert'), h('span', {}, tr`Chưa hỏi được: ${silent.map(cameraName).join(', ')}`))].filter(Boolean));
    }));
    box.replaceChildren(...[h('h2', {}, icon('lightbulb'), tr('Thiết bị thông minh'), helpLink('gadgets')), h('p', { className: 'muted' }, tr('Đèn, còi, khoá, rèm nối vào camera hoặc cổng thiết bị bên dưới. Lời nhắc và Tự động hoá bật được đèn và còi, kể cả khi camera thấy người ở nhà khác.')),
      h('ul', { className: 'people' }, list.map(g => h('li', {}, icon(kindOf(g)[1]), h('div', {}, h('strong', {}, g.name), h('small', {}, `${kindOf(g)[0]}, ${beside(g)}`)), GADGETS[g.kind] && iconButton('pencil', tr`Sửa ${g.name}`, () => editGadget(g, reload)),
        iconButton('trash-2', tr`Gỡ ${g.name}`, async e => { const c = e.currentTarget; if (await confirm(tr`Gỡ ${g.name}? Lời nhắc sẽ không bật thiết bị này nữa.`, tr('Gỡ'))) { await run(c, () => api('DELETE', `/api/gadgets/${g.id}`), tr('Đã gỡ thiết bị')); reload(); } })))),
      !list.length && h('p', {}, tr('Chưa có thiết bị nào.')), h('div', { className: 'row end' }, find), offer].filter(Boolean));
  });

  /** In a reminder: what it switches on besides telling the family. */
  function switching(watch) {
    const usable = state.gadgets.filter(g => g.kind === 'light' || g.kind === 'siren');
    if (!usable.length) return undefined;
    watch.switches ??= [];
    const box = h('div', { className: 'pair' }), draw = () => {
      const x = watch.switches[0], g = usable.find(y => y.id === x?.gadget), times = [30, 60, 300, 900, 3600].filter(s => g?.kind !== 'siren' || s <= 300);
      if (x && !times.includes(x.seconds)) times.push(x.seconds);
      box.replaceChildren(...[field(tr('Bật thêm'), select([['', tr('Không bật gì')], ...usable.map(y => [String(y.id), y.name])], g ? String(g.id) : '', v => { watch.switches = v ? [{ gadget: +v, seconds: 60 }, ...watch.switches.slice(1)] : []; draw(); })),
        g && field(tr('Rồi tắt sau'), select(times.map(s => [String(s), length(s)]), String(x.seconds), v => { x.seconds = +v; }))].filter(Boolean));
    };
    draw();
    return box;
  }
  const switched = w => (w.switches ?? []).map(x => state.gadgets.find(g => g.id === x.gadget)?.name).filter(Boolean).map(name => tr`, bật ${name}`).join('');

  /* ---------- rules for every home ---------- */

  function rulesForm(rules, path, done, extra) {
    const next = structuredClone(rules), save = h('button', { className: 'primary' }, tr('Lưu quy tắc'));
    const toggle = (key, text) => h('label', { className: 'line' }, h('span', {}, text), h('input', { type: 'checkbox', className: 'switch', checked: next[key], onchange: e => { next[key] = e.target.checked; } }));
    const minutes = [2, 5, 15, 60];
    if (!minutes.includes(next.lostMinutes)) minutes.push(next.lostMinutes);
    const days = [3, 7, 14, 30];
    if (!days.includes(next.days)) days.push(next.days);
    return h('form', { className: 'stack', onsubmit: e => { e.preventDefault(); run(save, async () => { await api('PUT', path, next); await done(); }, tr('Đã lưu quy tắc')); } },
      h('section', {}, h('h3', {}, tr('Khi cả nhà mất kết nối')), toggle('tellLost', tr('Báo cho gia đình')), h('label', { className: 'line' }, h('span', {}, tr('Báo sau khi mất')), select(minutes.map(m => [String(m), length(m * 60)]), String(next.lostMinutes), v => { next.lostMinutes = +v; }))),
      h('section', {}, h('h3', {}, tr('Khi mất mạng'), helpLink('alone')), toggle('keep', tr('Spoke tự làm việc')),
        h('p', { className: 'muted' }, tr('Spoke nghe camera ở đó, giữ lại sự kiện, và bật đèn, còi theo Tự động hoá. Có mạng lại thì gửi bù về đây.')), h('label', { className: 'line' }, h('span', {}, tr('Giữ tại Spoke')), select(days.map(d => [String(d), tr`${d} ngày`]), String(next.days), v => { next.days = +v; })),
        h('fieldset', { className: 'picks' }, h('legend', {}, tr('Ghi nhận')), Object.entries(KINDS).map(([k, text]) => h('label', { className: 'row tick' }, h('input', { type: 'checkbox', checked: next.kinds.includes(k), onchange: e => { next.kinds = e.target.checked ? [...next.kinds, k] : next.kinds.filter(x => x !== k); } }), h('span', {}, text)))),
        h('p', { className: 'info' }, tr('Khi bật, Spoke giữ tài khoản của các camera ở đó, đã mã hoá. Nếu Spoke bị lấy mất, hãy đổi mật khẩu các camera ấy.'))),
      h('div', { className: 'row end' }, extra, save));
  }

  function rules() {
    const box = h('div', { className: 'pages' });
    const draw = () => section(box, tr('Quy tắc'), async () => { state.homes = await api('GET', '/api/homes'); }, () => {
      const homes = state.homes.homes.filter(x => x.id !== 0), open = new Set([...box.querySelectorAll('details[open]')].map(d => d.dataset.home));
      box.replaceChildren(h('section', { className: 'card' }, h('h2', {}, icon('shield-check'), tr('Quy tắc chung'), helpLink('rules')), h('p', { className: 'muted' }, tr('Đặt một lần, mọi nhà từ xa đều theo, kể cả nhà thêm sau này.')), rulesForm(state.homes.rules, '/api/homes/rules', draw)),
        h('section', { className: 'card' }, h('h2', {}, icon('house'), tr('Từng nhà')), homes.length ? homes.map(x => {
          const path = `/api/homes/${x.id}/rules`;
          return h('details', { open: open.has(String(x.id)), 'data-home': x.id }, h('summary', {}, x.name, h('small', {}, x.own ? tr('Quy tắc riêng') : tr('Theo quy tắc chung'))),
            rulesForm(x.rules, path, draw, x.own && button('undo-2', tr('Theo quy tắc chung'), e => run(e.currentTarget, async () => { await api('DELETE', path); await draw(); }, tr`${x.name} đã theo quy tắc chung`))));
        }) : h('p', { className: 'muted' }, tr('Chưa có nhà nào khác. Khi bạn nối thêm nhà, nhà đó hiện ở đây.'))));
    });
    draw();
    return box;
  }

  /* ---------- the page for every day ---------- */

  const online = x => (x.waiting ? condition('wait', tr('Chờ nối lần đầu')) : x.locked ? condition('off', tr('Đã khoá')) : x.online ? condition('on', tr('Đang kết nối')) : condition('bad', tr`Mất kết nối từ ${when(x.lastSeen)}`));
  function homeCard(x, reload) {
    const cameras = state.cameras.filter(c => x.cameras.includes(c.id)), lost = cameras.filter(c => c.offline), last = state.events.find(e => x.cameras.includes(e.cameraId)), mine = state.gadgets.filter(g => (g.cameraId ? x.cameras.includes(g.cameraId) : g.node === x.id));
    return h('section', { className: 'card' }, h('h2', {}, icon('house'), nameOf(x)),
      h('dl', {}, online(x), h('dt', {}, 'Camera'), h('dd', {}, !cameras.length ? tr('Chưa có') : x.online ? (lost.length ? tr`${cameras.length} camera, ${lost.length} mất kết nối` : tr`${cameras.length} camera, đều đang chạy`) : tr`${cameras.length} camera, chưa rõ còn chạy không`),
        last && [h('dt', {}, tr('Vừa xảy ra')), h('dd', {}, h('a', { href: cameraHref(last.cameraId) }, last.cameraName), `, ${when(last.at)}`)]),
      mine.length > 0 && h('ul', { className: 'people' }, mine.map(g => gadgetRow(g, reload))));
  }

  function page(main) {
    const body = h('div', { className: 'stack' });
    const draw = () => {
      const { shared: theirs, now } = state.rhythm, shared = now ? [{ ...now, name: '' }, ...theirs] : theirs, homes = state.homes.homes.filter(x => can('admin') || x.cameras.length > 0);
      keepFocus(body, () => body.replaceChildren(...[h('section', { className: 'card' }, h('h2', {}, icon('sun'), tr('Hoạt động thường nhật'), helpLink('rhythm'), h('a', { href: '#/settings/rhythm' }, state.rhythm.mine ? tr('Của tôi') : tr('Bật cho nhà tôi'))),
        shared.length ? h('ul', { className: 'people' }, shared.map(rhythmRow)) : h('p', { className: 'muted' }, tr('Chưa ai chia sẻ hoạt động thường nhật với bạn. Người sống ở đó tự bật trong Cài đặt của họ.'))),
      homes.length ? fit(h('div', {}, homes.map(x => homeCard(x, reload))), 340) : empty('house', tr('Chưa có nhà nào'), tr('Bạn chưa được xem camera ở nhà nào.')),
      can('admin') && !far() && h('p', { className: 'info' }, tr('Nối thêm nhà khác bằng một thiết bị nhỏ luôn bật ở đó, như Raspberry Pi 4.'), ' ', h('a', { href: '#/manage' }, tr('Thêm nhà')))].filter(Boolean)));
    };
    const reload = async () => { await load(); if (!body.querySelector('input[type=range]:active')) draw(); };
    draw();
    reload().catch(() => {}); // what is shown stays; the bar on top tells about a lost connection
    main.replaceChildren(heading(tr('Địa điểm'), can('admin') && phone.matches && h('a', { className: 'button', href: '#/manage' }, icon('network'), tr('Quản trị')), can('admin') && h('a', { className: 'button', href: '#/settings/rules' }, icon('settings'), tr('Quy tắc'))), body);
    return { tick: () => { if (Date.now() - state.homesAt > 30000) { state.homesAt = Date.now(); reload().catch(() => {}); } } };
  }

  /** On the first screen, only when there is news from another home or from a loved one. */
  function strip() {
    const away = state.homes.homes.filter(x => x.id !== 0 && !x.waiting && !x.locked && !x.online);
    const words = [...state.rhythm.shared.map(r => [MOODS[r.state], `${r.name}: ${mood(r)}`]), ...away.map(x => ['bad', tr`${x.name} mất kết nối từ ${when(x.lastSeen)}`])];
    if (!words.length && phone.matches && worth()) words.push(['on', far() ? tr('Mọi nhà đang kết nối') : tr('Địa điểm')]); // on a phone nothing else leads there
    return words.length ? [h('a', { className: 'card homes', href: '#/homes' }, icon('house'), h('span', {}, words.map(([mark, text]) => h('span', { className: `lamp ${mark}` }, text))), icon('chevron-right'))] : [];
  }

  return { load, worth, page, strip, rules, rhythm, gadgets, switching, switched };
}
