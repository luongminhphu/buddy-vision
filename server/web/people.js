// Who the cameras saw lately. The server puts the pictures of one person together, somebody gives them a name, and from then on
// the app knows them: by the clothes of that day, or for longer by the face, when they agreed to it. How they looked on
// earlier days only suggests a name.
import { icon } from './icons.js';
import { locale, tr } from './i18n.js';

export default function peopleOf({ h, button, iconButton, api, run, confirm, dialog, when, state, can, helpLink, cameraName, sortedCameras, subjectForm, takeFaces }) {
  let got, all = false;
  const load = async () => { [got, state.subjects] = await Promise.all([api('GET', '/api/people'), api('GET', '/api/subjects')]); };
  const picture = (id, props) => h('img', { src: `/api/people/pictures/${id}`, loading: 'lazy', onerror: e => e.target.replaceWith(icon('user')), ...props });

  /** The face of somebody in the household. */
  function face(s, done, kid = false) {
    const child = kid || state.children.children.some(c => c.id === s.id);
    const guardian = ['guardian', tr`${s.name} là trẻ em. Tôi là bố mẹ hoặc người giám hộ và đồng ý cho app nhớ khuôn mặt của bé.`];
    takeFaces({ who: s, url: `/api/subjects/${s.id}/faces`, seen: s.faceSeen ?? [], done, consents: child ? [guardian] : [['self', tr`${s.name} là người lớn và đã đồng ý cho app nhớ khuôn mặt.`], guardian],
      notes: [h('div', { className: 'row' }, h('small', {}, tr('App chỉ giữ dãy số mô tả khuôn mặt, đã mã hoá, trên máy chủ này. Không gửi đi đâu.')), helpLink('people'))],
      loses: tr('Từ ngày mai app không tự nhận ra người này nữa. Tên trên các sự kiện cũ vẫn còn.') });
  }

  /** Tells which name is an admin: the one who looks at it, or another. */
  const mark = id => { const admin = state.subjects.find(s => s.id === id)?.adminId; return admin ? h('span', { className: 'badge ok' }, admin === state.user.id ? tr('Tôi') : tr('Quản trị viên')) : ''; };

  /** An admin says which name is their own, so that no alert is sent about them. */
  function me(s, done) {
    const mine = s.adminId === state.user.id, clothes = h('input', { type: 'checkbox', className: 'switch', checked: mine && s.meByClothes, 'aria-label': tr('Nhận theo quần áo cả ngày') });
    const keep = button('', mine ? tr('Lưu') : tr('Đánh dấu là Tôi'), () => run(keep, async () => { await api('PUT', `/api/subjects/${s.id}/me`, { meByClothes: clothes.checked }); d.close(); await done(); if (!s.faces) face(state.subjects.find(x => x.id === s.id) ?? s, done); }, tr('Đã lưu')), { className: 'primary' });
    const gone = mine && button('x', tr('Bỏ đánh dấu Tôi'), () => run(gone, async () => { await api('DELETE', `/api/subjects/${s.id}/me`); d.close(); await done(); }, tr('Đã bỏ đánh dấu Tôi')));
    const d = dialog(tr`${s.name} là tôi`, h('div', { className: 'stack' }, h('div', { className: 'row' }, h('p', {}, tr('Khi chắc chắn chỉ có bạn trước camera, app không gửi cảnh báo có người. Sự kiện vẫn được lưu.')), helpLink('me')),
      h('p', { className: 'info' }, tr('Có người khác đi cùng, hoặc app chưa chắc, thì vẫn cảnh báo. An toàn cho bé không thay đổi. Cảnh báo có người tới chậm hơn vài giây, lâu nhất khoảng 20 giây.')),
      h('label', { className: 'line' }, h('span', {}, tr('Nhận theo quần áo cả ngày'), h('small', {}, tr('Tắt: sau khi thấy rõ mặt, quần áo chỉ có giá trị trong 30 phút. Bật khi camera ở xa, nhưng người mặc giống bạn cũng bị bỏ qua.'))), clothes),
      h('div', { className: 'row end wrap' }, gone, keep)));
  }

  const rate = s => Math.round(s.right / s.all * 100);
  const ENOUGH = 10; // answers; fewer say nothing

  /** How often the guesses about one person were right, and whether that is getting better. */
  function progress({ recent, before }) {
    if (!recent?.all) return '';
    if (recent.all < ENOUGH) return tr`Mới có ${recent.all} lần trả lời trong 30 ngày qua, cần ${ENOUGH} lần để tính %`;
    const change = before.all >= ENOUGH ? rate(recent) - rate(before) : null;
    return `${tr`Đoán đúng ${rate(recent)}% trong 30 ngày qua`}${change === null ? '' : change >= 5 ? tr`, tốt lên từ ${rate(before)}%` : change <= -5 ? tr`, kém đi từ ${rate(before)}%` : tr`, như 30 ngày trước đó`}`;
  }

  /** The share of right guesses, week by week. */
  function score() {
    const weeks = got.weeks, week = weeks.at(-1), before = weeks.at(-2), some = weeks.filter(w => w.all).length;
    const day = w => new Date(w.at * 1000).toLocaleDateString(locale, { day: 'numeric', month: 'numeric' });
    const bar = w => { const words = w.all ? tr`7 ngày từ ${day(w)}: đúng ${rate(w)}%, ${w.right} trong ${w.all} lần` : tr`7 ngày từ ${day(w)}: chưa có câu trả lời`; const el = h('li', { title: words, tabIndex: 0, 'aria-label': words, className: w === week ? 'now' : '' }, h('small', {}, w.all ? `${rate(w)}%` : '–'), h('span', { className: 'share' }), h('small', {}, day(w))); el.style.setProperty('--part', w.all ? w.right / w.all : 0); return el; };
    return h('div', { className: 'score' }, h('div', { className: 'row' }, h('p', {}, h('strong', {}, week.all ? tr`Đoán đúng ${rate(week)}% trong 7 ngày qua` : tr('Tỉ lệ đoán đúng')), h('small', {}, week.all ? [tr`${week.right} trong ${week.all} lần bạn trả lời.`, ' ', before.all > 0 && tr`7 ngày trước đó ${rate(before)}%.`] : tr('Bấm Đúng hoặc Không phải khi app đoán tên, tỉ lệ sẽ hiện ở đây.')), week.all > 0 && got.needed > 0 && h('small', {}, tr`Cần thêm ${got.needed} lần trả lời để hiện % cạnh mỗi tên.`)), helpLink('learning')),
      some > 1 && h('ul', { className: 'weeks', 'aria-label': tr('Tỉ lệ đoán đúng từng tuần') }, weeks.slice(weeks.findIndex(w => w.all)).map(bar)));
  }

  /** What the known page shows on top. changed tells it that the names are new. */
  function section(changed) {
    const box = h('div', { className: 'spotted' }), more = h('div', {}), told = h('div', { className: 'stack' }), el = h('section', { className: 'card' }, h('h2', {}, icon('scan-face'), tr('Camera vừa thấy ai'), helpLink('people')), told, box, more);
    const fresh = async () => { await load(); draw(); changed(); };
    const put = (g, id) => api('PUT', `/api/people/${g.id}`, { subjectId: id });

    function name(g) {
      const pick = async s => {
        d.close();
        await run(undefined, async () => { await put(g, s.id); await fresh(); }, tr`Đã ghi là ${s.name}`);
        const now = state.subjects.find(x => x.id === s.id);
        if (now && !now.faces) face(now, fresh);
      };
      const known = state.subjects.filter(s => s.kind === 'person' && (can('admin') || !s.adminId));
      const d = dialog(tr('Đây là ai?'), h('div', { className: 'stack' }, h('div', { className: 'strip faces' }, g.pictures.map(id => picture(id, { alt: '' }))),
        known.length > 0 && h('div', { className: 'row wrap' }, known.map(s => button('user', s.name, () => pick(s)))),
        subjectForm({ kind: 'person', name: '', note: '', auto: false }, ['person'], pick, known.length ? tr('Hoặc thêm tên mới') : '')));
    }

    const card = g => {
      const who = g.subjectId || g.maybeId, called = g.name || g.maybe, known = who > 0, text = known ? g.sure ? called : tr`Có thể là ${called}` : tr('Chưa rõ là ai');
      const why = known && !g.sure && (g.maybeId ? tr('giống những lần trước, chờ bạn xác nhận') : g.face ? tr('nhận ra khuôn mặt') : tr('giống quần áo hôm nay'));
      return h('article', { className: known ? '' : 'unknown' }, h('div', { className: 'who' }, g.pictures.length ? picture(g.pictures[0], { alt: text }) : icon('user')),
        h('div', {}, h('strong', {}, text, ' ', mark(who)), why && h('small', {}, why, g.percent > 0 && [', ', h('b', {}, tr`đúng khoảng ${g.percent}%`)]), h('small', {}, g.count > 1 ? tr`${g.count} lần, gần nhất ${when(g.at)}` : when(g.at)), h('small', {}, g.cameras.map(cameraName).join(', '))),
        can('operator') && h('div', { className: 'row wrap' }, ...(known && !g.sure ? [(can('admin') || !state.subjects.find(s => s.id === who)?.adminId) && button('check', tr('Đúng'), e => run(e.currentTarget, async () => { await put(g, who); await fresh(); }, tr`Đã ghi là ${called}`), { 'aria-label': tr`Đúng là ${called}` }), button('x', tr('Không phải'), e => run(e.currentTarget, async () => { await put(g, 0); await fresh(); }, tr('Đã bỏ tên')), { 'aria-label': tr`Không phải ${called}` })]
          : [button(known ? 'pencil' : 'tag', known ? tr('Đổi tên') : tr('Đặt tên'), () => name(g))]),
        iconButton('trash-2', tr('Xoá ảnh này'), async e => { const b = e.currentTarget; if (await confirm(tr('Xoá ảnh của người này?'), tr('Xoá'), tr('App quên các ảnh đã gom của lần này. Sự kiện vẫn còn.'), true)) await run(b, async () => { await api('DELETE', `/api/people/${g.id}`); await fresh(); }, tr('Đã xoá')); })));
    };

    const save = (on, off) => api('PUT', '/api/people', { on, off });
    function cameras() {
      const off = [...got.off], keep = button('', tr('Lưu'), () => run(keep, async () => { await save(got.on, off); await fresh(); d.close(); }, tr('Đã lưu')), { className: 'primary' });
      const d = dialog(tr('Tìm người ở camera nào'), h('div', { className: 'stack' }, h('div', { className: 'checks' }, sortedCameras().map(c => h('label', {}, h('input', { type: 'checkbox', checked: !off.includes(c.id), onchange: e => { if (e.target.checked) off.splice(off.indexOf(c.id), 1); else off.push(c.id); } }), icon('cctv'), h('span', {}, c.name)))),
        h('p', { className: 'muted' }, tr('Bỏ chọn phòng riêng, hoặc camera nhìn ra đường đông người.')), h('div', { className: 'row end' }, keep)));
    }
    function draw() {
      const on = h('input', { type: 'checkbox', className: 'switch', checked: got.on, 'aria-label': tr('Tự tìm và nhận ra người'), onchange: () => run(on, async () => { try { await save(on.checked, got.off); } catch (error) { on.checked = !on.checked; throw error; } await fresh(); }) });
      const problem = !got.ready ? can('admin') ? tr('Bản máy chủ này chưa có phần tìm người. Hãy bấm Cập nhật trong Cài đặt.') : tr('Máy chủ chưa có phần tìm người. Hãy nhờ quản trị viên cập nhật.') : got.failed ? tr('Lần tìm người gần nhất bị lỗi. Máy chủ tự thử lại khi camera thấy chuyển động.') : got.leftOut ? tr`Hôm nay máy chủ bận nên bỏ qua ${got.leftOut} lượt. Hãy bớt camera cần tìm người.` : '';
      told.replaceChildren(...[can('admin') && got.ready && h('label', { className: 'line' }, h('span', {}, tr('Tự tìm và nhận ra người'), got.tookMs > 0 && got.on && h('small', {}, tr`Máy chủ mất ${(got.tookMs / 1000).toLocaleString(locale, { maximumFractionDigits: 1 })} giây cho mỗi ảnh.`)), on),
        can('admin') && got.ready && got.on && h('div', {}, button('cctv', tr`Chọn camera, đang dùng ${state.cameras.length - got.off.length}/${state.cameras.length}`, cameras, { className: 'plain' })),
        problem && h('p', { className: 'told' }, icon('triangle-alert'), h('span', {}, problem, !got.ready && can('admin') && [' ', h('a', { href: '#/settings/update' }, tr('Mở Cập nhật'))])),
        got.on && got.ready && score(),
        !got.on && !can('admin') && h('p', { className: 'muted' }, tr('Quản trị viên đang tắt phần này.')),
        got.on && got.ready && !got.groups.length && h('p', { className: 'muted' }, tr('Chưa thấy ai trong 3 ngày qua. Khi camera thấy chuyển động, app tự tìm người và gom ảnh vào đây.'))].filter(Boolean));
      const some = all ? got.groups : got.groups.slice(0, 6), rest = got.groups.length - some.length;
      box.replaceChildren(...some.map(card));
      more.replaceChildren(...(rest ? [button('chevron-down', tr`Xem thêm ${rest} người`, () => { all = true; draw(); }, { className: 'plain' })] : []));
      box.hidden = !got.groups.length;
    }
    const start = () => fresh().catch(error => told.replaceChildren(h('p', { className: 'muted' }, error.message)));
    return { el, start };
  }

  return { section, face, me, mark, progress };
}
