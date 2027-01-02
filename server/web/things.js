// What sensors at the device gateway measure, in words, and the card in Cài đặt where devices of any make connect.
// The parts of the page come from app.js, which hands them over once.
import { icon } from './icons.js';
import { tr } from './i18n.js';

/** Those that are either so or not: the name, a sign, how it is when so and when not, and how each begins. */
const YES_NO = {
  contact: [tr('Cửa'), 'door-open', tr('Đang mở', 1), tr('Đang đóng'), tr('mở ra'), tr('đóng lại')],
  occupancy: [tr('Có người', 1), 'person-standing', tr('Đang có người'), tr('Không có ai'), tr('thấy có người'), tr('không còn ai')],
  leak: [tr('Rò nước'), 'cloud-rain', tr('Đang rò nước'), tr('Khô ráo'), tr('báo rò nước'), tr('hết báo rò nước')],
  smoke: [tr('Khói'), 'siren', tr('Đang có khói'), tr('Không có khói'), tr('báo có khói'), tr('hết báo khói')],
  gas: [tr('Khí gas'), 'siren', tr('Đang có khí gas'), tr('Không có khí gas'), tr('báo có khí gas'), tr('hết báo khí gas')],
  vibration: [tr('Rung'), 'activity', tr('Đang rung'), tr('Đứng yên'), tr('bị rung'), tr('hết rung')],
  onOff: [tr('Bật tắt'), 'plug', tr('Đang bật'), tr('Đang tắt'), tr('được bật'), tr('được tắt')],
};
const NUMBERS = { temperature: [tr('Nhiệt độ'), 'thermometer'], humidity: [tr('Độ ẩm'), 'cloud-rain'], pressure: [tr('Áp suất'), 'gauge'], illuminance: [tr('Ánh sáng'), 'sun'], co2: ['CO₂', 'gauge'], pm25: [tr('Bụi mịn'), 'gauge'], power: [tr('Công suất'), 'activity'], energy: [tr('Điện đã dùng'), 'activity'], battery: [tr('Pin'), 'activity'], level: [tr('Độ sáng'), 'sun'], position: [tr('Độ mở'), 'gauge'], voltage: [tr('Điện áp'), 'activity'], current: [tr('Dòng điện'), 'activity'] };
const DANGER = ['leak', 'smoke', 'gas'];

export const yesNo = x => x.kind === 'device' && x.measures in YES_NO;
/** What a sensor is about, in a word or two. */
export const sort = x => (x.kind === 'online' ? tr('Thiết bị còn hoạt động') : x.kind === 'number' ? tr('Số đo') : (YES_NO[x.measures] ?? NUMBERS[x.measures])[0]);
export const signOf = x => (x.kind === 'online' ? 'plug' : (YES_NO[x.measures] ?? NUMBERS[x.measures])?.[1] ?? 'activity');
/** Of a yes or no: how it is now. Without a word when that isn't known. */
export const told = x => ({ high: YES_NO[x.measures][2], ok: YES_NO[x.measures][3] })[x.state];
/** An open door is no trouble, a leak is. */
export const alarming = x => x.state === 'silent' || (['low', 'high'].includes(x.state) && (!yesNo(x) || DANGER.includes(x.measures)));
/** Those to choose from: the ones of a sort, and what is chosen already, such as a flow for leaks, smoke and gas together. */
export const offered = (sensors, mine, chosen) => sensors.filter(s => sort(s) === mine || chosen.includes(s.id));
/** What a flow can wait for, as [state, words]. Sensors of several sorts share plainer words. */
export const turns = (x, ...more) => (more.some(s => sort(s) !== sort(x)) ? [['high', tr('báo có')], ['low', tr('xuống dưới mức thấp')], ['ok', tr('hết báo')]] : yesNo(x) ? [['high', YES_NO[x.measures][4]], ['ok', YES_NO[x.measures][5]]] : x.kind === 'online' ? [['ok', tr('hoạt động lại')]] : [['high', tr('vượt mức cao')], ['low', tr('xuống dưới mức thấp')], ['ok', tr('về mức bình thường')]]).concat([['silent', tr('không trả lời')]]);

// What can be done with a stick in use. A warning adds "try again" and takes nothing away.
export function stickActions(z, until) {
  // Trying again frees no room. The counter's warning goes before that one, see zigbee.go.
  const retry = z.phase === 'failed' || Boolean(z.warning) && !(z.full && !z.counter);
  return [retry && 'retry', z.phase === 'running' && !until && 'pair'].filter(Boolean);
}

export default function gatewayOf({ h, button, iconButton, field, select, api, run, toast, section, confirm, dialog, state, helpLink, copyButton, figure, keepFocus }) {
  const placeName = id => (id === 0 ? tr('Nhà có máy chủ') : state.homes.homes.find(x => x.id === id)?.name ?? tr('Nhà khác'));
  const now = p => (p.value === null ? '' : p.measures in YES_NO ? YES_NO[p.measures][p.value ? 2 : 3] : [figure(p.value, 1), p.unit].join(p.unit === '%' ? '' : ' ').trim());
  /** What is added as a gadget: a switch, or a curtain that may be moved. Everything else is only watched. */
  const operated = p => p.switch || p.measures === 'position' && (p.set || p.ask);
  /** Worth ticking from the start: what people buy the device for. */
  const usual = p => operated(p) && !p.ask || (p.measures in YES_NO && p.measures !== 'vibration') || ['temperature', 'humidity', 'co2', 'pm25'].includes(p.measures);
  let sensors = [];
  const passwords = new Map(), founds = new Map(); // by place, while this page is open
  const added = (g, t, p) => p.set && !!p.of || (operated(p) ? state.gadgets.some(x => x.device === t.id && x.option === p.id && x.node === g.node) : sensors.some(x => x.kind === 'device' && x.node === g.node && x.address === t.id && x.field === p.id)); // a brightness comes with its light

  function add(g, t, done) {
    const left = t.points.filter(p => !added(g, t, p)), chosen = new Set(left.filter(usual)), kinds = new Map(), save = h('button', { className: 'primary' }, tr('Thêm'));
    const name = h('input', { type: 'text', value: t.name, required: true, maxLength: 40 });
    const what = p => (p.switch ? tr('Bật tắt') : operated(p) ? tr('Rèm') : (YES_NO[p.measures] ?? NUMBERS[p.measures])[0]);
    const twins = p => t.points.filter(q => q.measures === p.measures && !!q.switch === !!p.switch), many = p => twins(p).length > 1; // a switch with two buttons
    const label = p => (many(p) ? `${what(p)} ${twins(p).indexOf(p) + 1}` : what(p));
    // what may as well be a gate or a door is added only once somebody says that it is a curtain
    const sure = new Set(), asked = left.filter(p => p.ask).map(p => [p, h('label', {}, h('input', { type: 'checkbox', onchange: e => { sure[e.target.checked ? 'add' : 'delete'](p); check(); } }),
      h('span', {}, many(p) ? `${label(p)}: ${tr('Đây là rèm, không phải cửa hay cổng')}` : tr('Đây là rèm, không phải cửa hay cổng')))]);
    const check = () => {
      for (const [p, row] of asked) row.hidden = !chosen.has(p);
      save.disabled = !chosen.size || [...chosen].some(p => p.ask && !sure.has(p));
    };
    check();
    const el = dialog(tr`Thêm ${t.name}`, h('form', { className: 'stack', onsubmit: e => {
      e.preventDefault();
      run(save, async () => {
        try {
          for (const p of chosen) {
            const called = chosen.size > 1 ? `${name.value.trim()}, ${label(p).toLowerCase()}` : name.value;
            if (operated(p)) await api('POST', '/api/gadgets', { node: g.node, device: t.id, option: p.id, kind: p.switch ? kinds.get(p) ?? 'light' : 'curtain', name: called, sure: sure.has(p) });
            else await api('POST', '/api/sensors', { node: g.node, kind: 'device', address: t.id, field: p.id, measures: p.measures, unit: p.unit, name: called, low: null, high: null });
          }
        } finally { await done(); }
        el.close();
      }, tr`Đã thêm ${name.value}`);
    } }, field(tr('Tên gọi'), name), h('fieldset', { className: 'choose' }, h('legend', {}, tr('Dùng những gì')), h('div', { className: 'checks' }, left.map(p => h('label', {}, h('input', { type: 'checkbox', checked: chosen.has(p), onchange: e => { chosen[e.target.checked ? 'add' : 'delete'](p); check(); } }), icon((YES_NO[p.measures] ?? NUMBERS[p.measures])[1]), h('span', {}, label(p)), h('small', {}, now(p)))))),
    asked.length > 0 && h('div', { className: 'checks' }, asked.map(([, row]) => row)),
    left.filter(p => p.switch).map(p => field(many(p) ? tr`${label(p)} là` : tr('Đây là'), select([['light', tr('Đèn hoặc ổ cắm')], ['siren', tr('Còi, tự tắt sau nhiều nhất 5 phút')]], p.id.startsWith('alarm') ? (kinds.set(p, 'siren'), 'siren') : 'light', v => kinds.set(p, v)))),
    h('div', { className: 'row end' }, save)), undefined, { guarded: true });
    name.focus();
  }

  /** How to point any other device or Zigbee2MQTT here. The password is known only right after it was made. */
  function connect(g, done) {
    const password = passwords.get(g.node);
    const line = (label, value) => h('div', { className: 'line' }, h('span', {}, label, h('small', {}, value)), copyButton(tr('Sao chép'), value, { 'aria-label': tr`Sao chép ${label}` }));
    const el = dialog(tr('Nối thiết bị khác'), h('div', { className: 'stack' }, h('p', { className: 'muted' }, tr('Dán các dòng này vào phần MQTT của Zigbee2MQTT hoặc của thiết bị. Chỉ dùng được trong mạng của nhà này.')),
      h('div', { className: 'stack' }, line(tr('Máy chủ MQTT'), `mqtt://${g.address}:${g.port}`), line(tr('Tên đăng nhập'), g.user), password && line(tr('Mật khẩu'), password)),
      password ? h('p', { className: 'info' }, tr('Mật khẩu chỉ hiện lần này. Shelly và Tasmota không cần dán, app tự cài.'))
        : h('div', { className: 'stack' }, h('p', { className: 'info' }, tr('Mật khẩu chỉ hiện lúc tạo. Không còn giữ thì tạo mật khẩu mới.')), h('div', { className: 'row end' }, button('key-round', tr('Tạo mật khẩu mới'), async e => {
          const b = e.currentTarget;
          if (g.things.length && !await confirm(tr('Tạo mật khẩu mới?'), tr('Tạo'), tr('Mọi thiết bị đang nối sẽ bị ngắt cho tới khi được cài lại với mật khẩu mới.'))) return;
          await run(b, async () => { const got = await api('PUT', `/api/nodes/${g.node}/gateway`, { on: true, renew: true }); passwords.set(g.node, got.password); el.close(); connect(g, done); done(); });
        })))));
  }

  /** Matter devices speak with the app itself: all it takes is the code. */
  function pair(g, done) {
    const code = h('input', { type: 'text', required: true, maxLength: 60, autocomplete: 'off', spellcheck: false, placeholder: '1234-567-8901', 'data-asked': '' });
    const wait = h('p', { className: 'info', role: 'status', hidden: true }, tr('Đang tìm và ghép, có thể mất tới một phút.')), save = h('button', { className: 'primary' }, tr('Ghép'));
    const el = dialog(tr('Ghép thiết bị Matter'), h('form', { className: 'stack', onsubmit: async e => {
      e.preventDefault();
      if (save.hasAttribute('aria-busy')) return;
      wait.hidden = false;
      await run(save, async () => { await api('POST', `/api/nodes/${g.node}/matter`, { code: code.value }); el.close(); await done(); }, tr('Đã ghép. Bấm Thêm để dùng thiết bị.'));
      wait.hidden = true;
    } }, h('p', { className: 'muted' }, tr('Thiết bị phải ở sẵn trong mạng của nhà này. Mở app đang dùng thiết bị, như Apple Home, Google Home hoặc app của hãng, chọn chia sẻ hoặc bật chế độ ghép nối để lấy mã 11 số.')),
    field(tr('Mã ghép nối'), code), wait, h('div', { className: 'row between' }, helpLink('matter'), save)));
    code.focus();
  }

  const JOIN = { here: tr('Đã nối vào đây'), locked: tr('Có mật khẩu riêng. Hãy nối bằng tay trong app của hãng.'), old: tr('Đời cũ, không nối được kiểu này') };
  /** Looks for devices that this app can set by itself. */
  function look(g, box, done) {
    return e => run(e.currentTarget, async () => {
      const list = await api('GET', `/api/nodes/${g.node}/gateway/found`);
      const row = d => {
        const said = h('small', {}, `${d.make}, ${d.address}. ${d.state === 'elsewhere' ? tr`Đang nối tới ${d.server}` : JOIN[d.state] ?? tr('Chưa nối')}`);
        const join = ['free', 'elsewhere'].includes(d.state) && button('plus', tr('Nối'), async e => {
          const b = e.currentTarget;
          if (d.state === 'elsewhere' && !await confirm(tr`Chuyển ${d.name} về đây?`, tr('Chuyển'), tr`Thiết bị đang nối tới ${d.server}. Phần mềm ở đó sẽ không còn thấy thiết bị này.`)) return;
          await run(b, async () => { await api('POST', `/api/nodes/${g.node}/gateway/join`, { address: d.address }); said.textContent = tr('Đã cài. Thiết bị khởi động lại và hiện trong danh sách sau ít giây.'); b.remove(); setTimeout(done, 12000); });
        }, { 'aria-label': tr`Nối ${d.name}` });
        return h('li', {}, icon('plug'), h('div', {}, h('strong', {}, d.name), said), join);
      };
      box.replaceChildren(list.length ? h('ul', { className: 'people' }, list.map(row)) : h('p', { className: 'info' }, tr('Không thấy Shelly hay Tasmota nào trong mạng này. Hãy kiểm tra thiết bị đã có điện và ở cùng mạng.')));
    });
  }

  const PHASES = { asked: tr('Đang chuẩn bị.'), fetching: tr('Đang tải phần mềm Zigbee, có thể mất vài phút.'), starting: tr('Đang khởi động Zigbee.'), gone: tr('Không thấy USB Zigbee. Hãy cắm lại vào máy chủ.') };
  const newcomers = g => (g.zigbee?.until > Date.now() / 1000 ? g.zigbee.until : 0);
  const changing = g => newcomers(g) > 0 || g.zigbee?.meeting || ['asked', 'fetching', 'starting'].includes(g.zigbee?.phase);

  const untried = () => h('p', { className: 'muted' }, tr('Zigbee trên Buddy OS mới chỉ thử với thiết bị giả lập, chưa thử với USB và thiết bị thật.'));

  /** The Zigbee stick in the server itself: use it, let devices in, stop using it. */
  function stick(g, turnOn, reload) {
    const z = g.zigbee;
    const put = body => api('PUT', '/api/zigbee', body).finally(reload);
    const row = (name, said, stop, action) => [h('ul', { className: 'people' }, h('li', {}, icon('usb'), h('div', {}, h('strong', {}, name), said), helpLink('zigbee'), stop)), action?.length !== 0 && action && h('div', { className: 'row end' }, action)];
    if (!z.on) {
      const use = (s, b, adapter) => run(b, async () => { if (!g.on) await turnOn(); await put({ on: true, port: s.port, adapter }); return true; }, tr('Đã nhận. App đang chuẩn bị Zigbee.'));
      const ask = s => {
        let chip = 'ember';
        const el = dialog(tr('Chọn loại chip'), h('div', { className: 'stack' }, h('p', { className: 'muted' }, tr('USB này không tự cho biết chip bên trong. Tên chip thường ghi trên hộp hoặc trang bán hàng.')),
          field(tr('Chip'), select([['ember', 'Silicon Labs (EFR32, MG21, MG24)'], ['zstack', 'Texas Instruments (CC2652, CC1352)']], chip, v => { chip = v; })),
          h('div', { className: 'row end' }, button('check', tr('Dùng'), async e => { if (await use(s, e.currentTarget, chip)) el.close(); }, { className: 'primary' }))));
      };
      // our own driver (Buddy OS) speaks with one kind of chip, so there is nothing to choose
      const other = s => z.own && s.adapter && s.adapter !== 'ember';
      const found = z.sticks.map(s => row(s.name, h('small', {}, !z.ready ? tr('Cần bộ cập nhật để tải phần mềm Zigbee.') : other(s) ? tr('Chưa dùng được loại USB này. Chỉ dùng được chip Silicon Labs.') : s.adapter ? tr('USB Zigbee, đang cắm vào máy chủ') : z.own ? tr('Có thể là USB Zigbee. Chỉ dùng được chip Silicon Labs.') : tr('Có thể là USB Zigbee, đang cắm vào máy chủ')), null,
        other(s) ? null : !z.ready ? h('a', { className: 'button', href: '#/settings/update' }, tr('Mở Cập nhật'))
          : button('', g.on ? tr('Dùng') : tr('Bật và dùng'), e => (s.adapter ? use(s, e.currentTarget) : z.own ? use(s, e.currentTarget, 'ember') : ask(s)), { 'aria-label': `${g.on ? tr('Dùng') : tr('Bật và dùng')} ${s.name}` })));
      return [...found, z.own && z.sticks.length > 0 && untried()];
    }
    if (!g.on) return null;
    const mine = z.sticks.find(s => s.port === z.port), until = newcomers(g), live = z.phase === 'running';
    const pair = on => e => run(e.currentTarget, () => api('PUT', '/api/zigbee/pairing', { on }).finally(reload));
    const stop = iconButton('x', tr('Ngừng dùng USB Zigbee'), async e => {
      const b = e.currentTarget;
      if (g.things.some(t => t.paired && !matter(t)) && !await confirm(tr('Ngừng dùng USB Zigbee?'), tr('Ngừng dùng'), tr('Thiết bị Zigbee ngừng báo cho tới khi bạn dùng lại USB này. Không cần ghép lại.'))) return;
      run(b, () => put({ on: false }), tr('Đã ngừng dùng USB Zigbee'));
    });
    const left = h('strong', {}), tick = () => { const s = Math.max(0, Math.round(until - Date.now() / 1000)); left.textContent = `${Math.floor(s / 60)}:${String(s % 60).padStart(2, '0')}`; };
    if (until) { tick(); const timer = setInterval(() => (left.isConnected ? tick() : clearInterval(timer)), 1000); }
    return [row(mine?.name ?? tr('USB Zigbee'), h('small', { className: ['gone', 'failed'].includes(z.phase) ? 'failed' : '' }, live ? tr('Zigbee đang chạy') : z.problem || PHASES[z.phase]), stop,
      stickActions(z, until).map((what, i, all) => (what === 'retry' ? button('refresh-cw', tr('Thử lại'), e => run(e.currentTarget, () => put({ on: true, port: z.port, adapter: z.adapter })))
        : button('plus', tr('Ghép thiết bị'), pair(true), all.length > 1 ? { className: 'primary' } : undefined)))),
    z.warning && h('p', { className: 'failed' }, z.warning),
    z.own && untried(),
    live && until > 0 && h('div', { className: 'info stack' }, h('p', {}, z.meeting ? tr('Đã thấy một thiết bị mới, đang hỏi thông tin. Để thiết bị gần máy chủ thêm một lát.') : tr('Giữ nút ghép trên thiết bị khoảng 5 giây, tới khi đèn nháy. Thiết bị mới tự hiện trong danh sách bên dưới.')),
      h('div', { className: 'row between' }, h('span', {}, tr('Còn nhận thiết bị mới'), ' ', left), button('', tr('Xong'), pair(false)))),
    live && z.failed && h('p', { className: 'failed' }, tr('Thiết bị vừa rồi chưa ghép xong. Đưa lại gần máy chủ, giữ nút ghép rồi thử lại.'))];
  }

  const matter = t => t.id.startsWith('matter/');
  const forget = (g, t, reload) => iconButton('trash-2', tr`Gỡ ${t.name}`, async e => {
    const b = e.currentTarget, done = tr`Đã gỡ ${t.name}`;
    const words = matter(t) ? tr('Thiết bị quên app này, các app khác vẫn dùng bình thường. Cảm biến và luồng đang dùng thiết bị này sẽ ngừng. Muốn dùng lại thì ghép lại.')
      : tr('Thiết bị rời mạng Zigbee. Cảm biến và luồng đang dùng thiết bị này sẽ ngừng. Muốn dùng lại thì ghép lại.');
    if (!await confirm(tr`Gỡ ${t.name}?`, tr('Gỡ'), words, true)) return;
    if (!matter(t)) return run(b, () => api('POST', '/api/zigbee/remove', { device: t.id }).finally(reload), done);
    const remove = lost => api('POST', `/api/nodes/${g.node}/matter/remove`, { device: t.id, lost });
    run(b, async () => {
      try { await remove(false); } catch (error) {
        if (error.code !== 'matter_away') throw error;
        if (!await confirm(tr`${t.name} không trả lời. Vẫn gỡ khỏi app?`, tr('Vẫn gỡ'), tr('Chỉ nên làm khi thiết bị đã hỏng hoặc không còn dùng. Thiết bị vẫn nhớ app này cho tới khi được đặt lại như mới.'), true)) return;
        await remove(true);
      }
      await reload();
      toast(done);
    });
  });
  /** What to say of a device that has nothing this app could use, and of a bridge, which only has others behind it. */
  const bare = (g, t) => { const n = g.things.filter(x => x.id.startsWith(`${t.id}/`)).length; return n ? tr`Cầu nối của ${n} thiết bị` : tr('App chưa dùng được loại thiết bị này'); };

  function place(g, only, reload) {
    const put = async on => { const got = await api('PUT', `/api/nodes/${g.node}/gateway`, { on }); if (got.password) passwords.set(g.node, got.password); await reload(); };
    const flip = h('input', { type: 'checkbox', className: 'switch', checked: g.on, disabled: !g.on && (!g.online || !!g.problem), onchange: async e => {
      const el = e.currentTarget, on = el.checked;
      if (!on && g.things.length && !await confirm(tr('Tắt cổng thiết bị?'), tr('Tắt'), tr('Cảm biến và đèn nối qua cổng này ngừng cho tới khi bật lại.'))) { el.checked = true; return; }
      run(el, async () => { try { await put(on); } catch (error) { el.checked = !on; throw error; } }, on ? tr('Đã bật cổng thiết bị') : tr('Đã tắt cổng thiết bị'));
    } });
    if (!founds.has(g.node)) founds.set(g.node, h('div', { className: 'stack' }));
    const found = founds.get(g.node), live = g.on && g.online && !g.problem;
    const status = !g.online ? tr('Nhà này đang mất kết nối.') : g.problem || (g.on && g.busy ? tr`Một phần mềm khác trên máy này đang dùng cổng ${g.port}. Hãy tắt phần mềm đó, app tự thử lại.` : g.on && !g.listening ? tr('Đang mở cổng.') : '');
    const values = t => t.points.filter(p => p.value !== null).sort((p, q) => (p.measures === 'battery') - (q.measures === 'battery')).slice(0, 4) // the battery is the least news
      .map((p, i) => { const s = p.measures in YES_NO ? now(p) : `${NUMBERS[p.measures][0]} ${now(p)}`; return i && p.measures in YES_NO ? s.toLowerCase() : s; }).join(', ');
    return h('section', { className: 'stack' }, h('label', { className: 'line' }, h('span', {}, only ? tr('Bật cổng thiết bị') : placeName(g.node)), flip), status && h('p', { className: g.on ? 'failed' : 'muted' }, status),
      g.zigbee && !g.problem && (!g.on || live) && stick(g, () => put(true), reload),
      live && g.things.length > 0 && h('ul', { className: 'people' }, g.things.map(t => {
        const free = t.points.some(p => !added(g, t, p)), some = t.points.some(p => added(g, t, p));
        return h('li', {}, icon(t.points.some(p => p.switch) ? 'plug' : !t.points.length && matter(t) ? 'router' : signOf({ measures: t.points.find(p => p.measures !== 'battery')?.measures })), h('div', {}, h('strong', {}, t.name), h('small', { className: t.online ? '' : 'failed' }, !t.online ? tr('Không trả lời') : !t.points.length && matter(t) ? bare(g, t) : values(t) || (t.model !== t.name && t.model) || tr('Chưa gửi số nào'))),
          free && (some ? iconButton('plus', tr`Thêm phần khác của ${t.name}`, () => add(g, t, reload)) : button('plus', tr('Thêm'), () => add(g, t, reload), { 'aria-label': tr`Thêm ${t.name}` })), !free && some && h('small', { className: 'suits good' }, icon('check'), tr('Đã thêm')), t.paired && (matter(t) || g.zigbee?.phase === 'running') && forget(g, t, reload));
      })),
      live && !g.things.length && h('p', { className: 'muted' }, tr('Chưa có thiết bị nào nối vào. Thiết bị Matter thì bấm Ghép và nhập mã. Shelly và Tasmota thì bấm Tìm trong mạng, app tự cài.'), ' ', g.zigbee && !g.zigbee.on && !g.zigbee.sticks.length && tr('Có thiết bị Zigbee thì cắm một USB Zigbee vào máy chủ, app tự nhận ra.')),
      live && h('div', { className: 'row end wrap' }, button('plus', tr('Ghép thiết bị Matter'), () => pair(g, reload)), button('webhook', tr('Nối thiết bị khác'), () => connect(g, reload)), button('search', tr('Tìm trong mạng'), look(g, found, reload))), found);
  }

  /** The card. It looks again by itself while devices are coming in. */
  const card = box => {
    let list;
    const get = async () => { [list, state.gadgets, sensors] = await Promise.all([api('GET', '/api/gateways'), api('GET', '/api/gadgets'), api('GET', '/api/nodes').then(x => x.sensors)]); };
    let shown;
    const draw = () => { if (shown !== (shown = JSON.stringify([list.map(g => ({ ...g, things: g.things.map(t => ({ ...t, heard: 0 })) })), state.gadgets, sensors]))) keepFocus(box, fill); };
    const fill = () => box.replaceChildren(h('h2', {}, icon('router'), tr('Cổng thiết bị'), helpLink('gateway')),
      h('p', { className: 'muted' }, tr('Cảm biến và ổ cắm Matter, Zigbee, Shelly, Tasmota nối vào đây, ngay trong mạng nhà. Thêm vào app rồi thì dùng được trong Tự động hoá.')),
      ...list.map(g => place(g, list.length === 1, reload)));
    const reload = async () => { await get(); draw(); };
    let ticks = 0;
    const timer = setInterval(() => { if (!box.isConnected) clearInterval(timer); else if (++ticks % 4 === 0 || list?.some(changing)) reload().catch(() => {}); }, 2000); // devices come in
    return section(box, tr('Cổng thiết bị'), get, draw);
  };
  return { card };
}
