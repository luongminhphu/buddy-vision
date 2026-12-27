// An toàn cho bé: where the cameras last saw a child, the way through the day, and what the parents want to hear about.
// It never says that a child is safe, only what was seen and when. The parts of the page come from app.js, which hands them over once.
import { icon } from './icons.js';
import { tr } from './i18n.js';

const ROLES = { inside: tr('Theo dõi'), avoid: tr('Khu vực cần tránh'), bedroom: tr('Phòng ngủ của bé') };
const HERE = 120; // seconds a sighting counts as now; the server looks every 30 seconds while a child is in view

export const CHILD_ALERTS = { child_stranger: 'user-x', child_avoid: 'fence', child_bedtime: 'moon', child_unseen: 'eye-off' };

export default function childrenOf({ h, button, iconButton, field, select, empty, api, run, section, confirm, dialog, when, clock, now, plain, refresh, state, can, helpLink, cameraHref, cameraName, sortedCameras, condition, heading, standing, alertCard, flows }) {
  const load = async () => { state.children = await api('GET', '/api/children'); state.childrenAt = Date.now(); };
  const list = () => state.children.children, on = () => list().filter(c => c.enabled);
  const worth = () => list().length > 0;

  /* ---------- what was seen ---------- */

  const company = s => (s.with === 'known' ? s.held ? tr`${s.adult} đang bế hoặc dắt` : tr`cùng ${s.adult}` : s.with === 'stranger' ? s.held ? tr('người chưa nhận ra đang bế hoặc dắt') : tr('cạnh người chưa nhận ra')
    : s.with === 'unclear' ? s.held ? tr('có người bế hoặc dắt, không rõ là ai') : tr('có người lớn ở gần') : tr('không thấy người lớn'));
  const odd = s => s.with === 'stranger' || s.with === 'unclear' && s.held;
  const isHere = c => c.enabled && !state.children.problem && !c.blind.some(b => b.cameraId === c.last?.cameraId) && !!c.last?.sure && now() - c.last.until < HERE;
  const span = s => (s.until - s.at < 60 ? clock(s.until) : `${clock(s.at)} – ${clock(s.until)}`);
  const photo = (s, props) => s.picture ? h('img', { src: `/api/sightings/${s.id}/picture?${s.until}`, onerror: e => e.target.replaceWith(icon('baby')), ...props }) : icon('baby');

  const SHORT = { no_ai: name => tr`${name}: chưa theo dõi được, dịch vụ AI đang tắt`, consent: name => tr`${name}: chưa theo dõi được, chưa ai cho phép gửi hình tới AI`, spent: name => tr`${name}: đã hết số lần nhìn hôm nay, theo dõi lại từ 0 giờ` };
  /** One line for the first screen. */
  const line = c => (!c.enabled ? tr`${c.name}: đang tắt theo dõi` : state.children.problem ? SHORT[state.children.problem]?.(c.name) ?? tr`${c.name}: app không theo dõi được lúc này` : isHere(c) ? tr`${c.name} đang ở ${c.last.cameraName}`
    : c.last ? tr`${c.name}: không rõ đang ở đâu, lần cuối ở ${c.last.cameraName} ${when(c.last.until)}` : tr`${c.name}: chưa thấy lần nào`);

  /** Who is this? The answer also shows the AI what that person wears today. */
  function show(c, s, done) {
    const say = (what, subjectId, told) => e => run(e.currentTarget, async () => { await api('POST', `/api/sightings/${s.id}`, { what, subjectId }); el.close(); await done(); }, told);
    const name = h('input', { type: 'text', maxLength: 60, required: true, placeholder: tr('Bà ngoại') }), add = h('button', {}, tr('Thêm người'));
    const el = dialog(tr`${c.name} ở ${s.cameraName}`, h('div', { className: 'stack' }, h('div', { className: 'picture' }, s.picture ? photo(s, { alt: tr`${c.name} ở ${s.cameraName}` }) : h('p', {}, tr('Ảnh chỉ giữ 1 ngày.'))),
      h('p', { className: odd(s) ? 'failed' : '' }, `${s.sure ? '' : `${tr('Chưa chắc là bé')}. `}${span(s)}, ${company(s)}.`),
      can('operator') && s.picture && h('section', {}, h('h3', {}, tr('Đây có phải bé không?')), h('div', { className: 'row wrap' }, button('check', tr`Đúng là ${c.name}`, say('child', 0, tr('Đã ghi nhận. App nhớ quần áo hôm nay của bé.'))), button('x', tr('Không phải bé'), say('mistake', 0, tr('Đã bỏ lần thấy này'))))),
      can('operator') && s.picture && s.with && h('section', {}, h('h3', {}, tr('Ai đang ở cạnh bé?')), h('div', { className: 'row wrap' }, state.children.adults.map(a => button('user', a.name, say('adult', a.id, tr`Đã ghi là ${a.name}. App nhớ quần áo hôm nay.`)))),
        h('form', { className: 'row bottom', onsubmit: e => { e.preventDefault(); run(add, async () => { const x = await api('POST', '/api/subjects', { kind: 'person', name: name.value, note: '', auto: false }); await api('POST', `/api/sightings/${s.id}`, { what: 'adult', subjectId: x.id }); state.subjects = await api('GET', '/api/subjects'); el.close(); await done(); }, tr('Đã thêm người quen')); } }, field(tr('Người khác'), name), add)),
      h('div', { className: 'row end' }, h('a', { className: 'button primary', href: cameraHref(s.cameraId) }, icon('cctv'), tr('Xem trực tiếp')))));
  }

  const WHY = { private: tr('đang che riêng tư'), offline: tr('mất kết nối'), failed: tr('không báo sự kiện'), none: tr('không có tính năng báo sự kiện') };
  const PROBLEMS = { no_ai: tr('Dịch vụ AI đang tắt, nên app không theo dõi được bé.'), consent: tr('Chưa quản trị viên nào cho phép gửi hình tới dịch vụ AI, nên app không theo dõi được bé.'), failed: tr('Dịch vụ AI không trả lời, nên app không theo dõi được bé lúc này.'), spent: tr('Đã hết số lần nhìn trong ngày. App theo dõi lại từ 0 giờ.') };
  const warn = (text, ...more) => h('p', { className: 'failed told' }, icon('triangle-alert'), h('span', {}, text, more));

  const blindness = c => c.blind.length > 0 && warn(tr`Không theo dõi được ở: ${c.blind.map(b => `${cameraName(b.cameraId)} (${WHY[b.why]})`).join(', ')}`);

  function childCard(c, done) {
    const here = isHere(c), last = c.last;
    return h('section', { className: 'card child' }, h('h2', {}, icon('baby'), c.name, helpLink('children')),
      h('div', { className: 'whereabouts' }, last && h('button', { type: 'button', className: 'thumb', 'aria-label': tr`Mở ảnh ${c.name} ở ${last.cameraName}`, onclick: () => show(c, last, done) }, photo(last, { alt: '' })),
        h('div', {}, h('small', {}, tr('Bé đang ở đâu')), h('strong', {}, !c.enabled ? tr('Đang tắt theo dõi') : here ? last.cameraName : last ? tr('Không biết') : tr('Chưa thấy lần nào')),
          last && h('span', { className: odd(last) ? 'failed' : '' }, here ? tr`Thấy ${when(last.until)}, ${company(last)}` : tr`Lần cuối ở ${last.cameraName}, ${when(last.until)}, ${company(last)}`))),
      c.enabled && blindness(c),
      flows().waysHome(c, done),
      h('h3', {}, tr('Hành trình hôm nay')),
      c.path.length ? h('ul', { className: 'events' }, c.path.map(s => h('li', {}, h('button', { type: 'button', 'data-id': s.id, onclick: () => show(c, s, done) }, h('span', { className: 'thumb' }, photo(s, { alt: '', loading: 'lazy' })),
        h('span', { className: 'what' }, h('strong', {}, s.cameraName), h('small', { className: odd(s) || c.cameras[s.cameraId] === 'avoid' && s.with !== 'known' ? 'failed' : '' }, `${s.sure ? '' : `${tr('Chưa chắc là bé')}, `}${company(s)}`)), h('time', {}, span(s)))))) : h('p', { className: 'muted' }, tr('Hôm nay chưa camera nào thấy bé.')));
  }

  function page(main, skip) {
    const alerts = h('ul', { className: 'alerts', 'aria-live': 'polite', 'aria-label': tr('Cảnh báo về bé') }), body = h('div', { className: 'stack' });
    const reload = async () => { await load(); draw(); };
    const draw = () => {
      const ours = standing().filter(a => a.kind in CHILD_ALERTS), { problem, adults } = state.children, unknown = adults.filter(a => !a.today);
      refresh(alerts, ours, () => ours.map(alertCard));
      refresh(body, [state.children, on().map(isHere)], () => (!worth() ? empty('baby', tr('Chưa theo dõi bé nào'), can('admin') ? tr('Tả bé vài chữ và chọn camera. App báo khi bé tới khu vực cần tránh, đi cùng người lạ, rời phòng trong giờ ngủ hoặc lâu không thấy.') : tr('Quản trị viên chưa thiết lập.'), can('admin') && button('plus', tr('Thêm bé'), () => edit(undefined, reload), { className: 'primary' }))
        : [problem && on().length > 0 && warn(PROBLEMS[problem], ' ', can('admin') && ['no_ai', 'consent', 'failed'].includes(problem) && h('a', { href: '#/settings/ai' }, tr('Mở Dịch vụ AI'))),
          list().map(c => childCard(c, reload)),
          can('operator') && unknown.length > 0 && on().length > 0 && h('p', { className: 'info' }, tr`Hôm nay chưa nhận ra được: ${unknown.map(a => a.name).join(', ')}. App nhận người theo quần áo trong ngày, nên khi họ ở cạnh bé lần đầu, hãy mở ảnh và bấm tên.`),
          h('p', { className: 'muted' }, tr('Camera có góc khuất và AI có thể nhầm. Tính năng này hỗ trợ bạn, không thay người trông bé.'))]));
    };
    draw();
    reload().then(() => { const c = list().find(c => c.home.some(a => a.id === skip)); if (c) flows().skipFlow(c.home.find(a => a.id === skip), reload); }).catch(() => {}); // what is shown stays; the bar on top tells about a lost connection
    main.replaceChildren(heading(tr('An toàn cho bé'), can('admin') && worth() && h('a', { className: 'button', href: '#/settings/children' }, icon('settings'), tr('Thiết lập'))), alerts, body);
    return { tick: () => { draw(); if (Date.now() - state.childrenAt > 9000) { state.childrenAt = Date.now(); reload().catch(() => {}); } } };
  }

  /** On the first screen: where each child is, and the way to the page. */
  const strip = () => (worth() ? [h('a', { className: 'card homes', href: '#/children' }, icon('baby'), h('span', {}, list().map(c => h('span', { className: `lamp ${!c.enabled ? 'off' : state.children.problem ? 'bad' : isHere(c) ? 'on' : 'off'}` }, line(c)))), icon('chevron-right'))] : []);

  /* ---------- settings ---------- */

  const said = cam => ` ${plain(cam.name).replace(/[^a-z]+/g, ' ')} `;
  const any = (cam, ...words) => words.some(w => said(cam).includes(` ${w} `));
  /** A first choice by the camera's name. Bedrooms and bathrooms stay out until a parent picks them. */
  const guess = cam => (cam.events === 'none' || any(cam, 'ngu', 'bedroom', 'tam', 'wc', 'toilet', 'bathroom') ? '' : any(cam, 'cong', 'cua', 'bep', 'cau thang', 'ban cong', 'ho boi', 'san thuong', 'gate', 'door', 'entrance', 'kitchen', 'stairs', 'balcony', 'pool') ? 'avoid' : cam.environment === 'indoor' ? 'inside' : '');
  const agreement = tr('Tôi là cha mẹ hoặc người giám hộ của bé. Tôi đồng ý gửi ảnh từ các camera đã chọn, trong đó có bé và người ở cạnh, tới dịch vụ AI mỗi khi có chuyển động.');

  function edit(c, done) {
    const next = structuredClone(c ?? { id: 0, name: '', note: '', enabled: true, cameras: Object.fromEntries(sortedCameras().map(x => [x.id, guess(x)]).filter(([, r]) => r)), unseenMinutes: 60, seenFrom: '07:00', seenTo: '20:00', sleepFrom: '21:00', sleepTo: '06:00' });
    const text = (key, props) => h('input', { type: 'text', value: next[key], required: true, oninput: e => { next[key] = e.target.value; }, ...props });
    const time = key => h('input', { type: 'time', value: next[key], required: true, onchange: e => { next[key] = e.target.value; } });
    const name = text('name', { maxLength: 60, placeholder: tr('Bi') }), note = text('note', { maxLength: 200, placeholder: tr('3 tuổi, cao ngang bàn ăn, tóc ngắn') });
    const people = state.subjects.filter(s => s.kind === 'person' && !list().some(x => x.id === s.id)), save = h('button', { className: 'primary' }, c ? tr('Lưu') : tr('Bắt đầu theo dõi')), sure = h('input', { type: 'checkbox', required: true });
    const minutes = [15, 30, 60, 120, 240];
    if (next.unseenMinutes && !minutes.includes(next.unseenMinutes)) minutes.push(next.unseenMinutes);
    const unseen = h('div', { className: 'stack' }), asleep = h('div', { className: 'stack' });
    const drawTimes = () => {
      unseen.replaceChildren(...[field(tr('Báo khi không camera nào thấy bé quá'), select([['0', tr('Không báo')], ...minutes.map(m => [String(m), m < 60 ? tr`${m} phút` : m === 60 ? tr('1 giờ') : tr`${m / 60} giờ`])], String(next.unseenMinutes), v => { next.unseenMinutes = +v; if (+v && !next.seenFrom) [next.seenFrom, next.seenTo] = ['07:00', '20:00']; drawTimes(); })),
        next.unseenMinutes > 0 && h('div', { className: 'pair' }, field(tr('Từ'), time('seenFrom')), field(tr('Đến'), time('seenTo')))].filter(Boolean));
      asleep.replaceChildren(...[h('label', { className: 'line' }, h('span', {}, tr('Báo khi bé rời phòng trong giờ ngủ')), h('input', { type: 'checkbox', className: 'switch', checked: next.sleepFrom !== '', onchange: e => { [next.sleepFrom, next.sleepTo] = e.target.checked ? ['21:00', '06:00'] : ['', '']; drawTimes(); } })),
        next.sleepFrom !== '' && h('div', { className: 'pair' }, field(tr('Từ'), time('sleepFrom')), field(tr('Đến'), time('sleepTo')))].filter(Boolean));
    };
    drawTimes();
    const el = dialog(c ? tr`Sửa theo dõi ${c.name}` : tr('Thêm bé'), h('form', { onsubmit: e => {
      e.preventDefault();
      run(save, async () => { await api('POST', '/api/children', { ...next, agreed: !c }); el.close(); await Promise.all([load(), api('GET', '/api/subjects').then(x => { state.subjects = x; })]); await done(); }, tr('Đã lưu An toàn cho bé'));
    } }, h('div', { className: 'stack' },
      !c && people.length > 0 && field(tr('Bé là'), select([['0', tr('Thêm tên mới')], ...people.map(s => [String(s.id), s.name])], '0', v => { const s = people.find(x => x.id === +v); next.id = s?.id ?? 0; name.value = next.name = s?.name ?? ''; note.value = next.note = s?.note ?? ''; })),
      h('div', { className: 'pair' }, field(tr('Tên bé'), name), field(tr('Bé trông thế nào'), note, tr('Tuổi, chiều cao, tóc. An toàn cho bé không so khuôn mặt.'))),
      h('section', {}, h('h3', {}, tr('Camera')), h('ul', { className: 'people roles' }, sortedCameras().map(cam => h('li', {}, icon('cctv'), h('div', {}, h('strong', {}, cam.name), cam.events === 'none' && h('small', { className: 'failed' }, tr('Không báo chuyển động, nên không dùng được'))),
        select([['', tr('Không dùng')], ...Object.entries(ROLES)], next.cameras[cam.id] ?? '', v => { if (v) next.cameras[cam.id] = v; else delete next.cameras[cam.id]; }, { 'aria-label': tr`Dùng camera ${cam.name} để`, disabled: cam.events === 'none' && !next.cameras[cam.id] })))),
        h('small', {}, tr('Khu vực cần tránh: báo ngay khi bé tới đó một mình, như cửa ra ngoài, bếp, cầu thang.'))),
      h('section', {}, h('h3', {}, tr('Lâu không thấy bé')), unseen), h('section', {}, h('h3', {}, tr('Giờ ngủ')), asleep),
      !c && h('label', { className: 'line sure' }, h('span', {}, agreement), sure),
      h('div', { className: 'row end' }, save))), undefined, { guarded: true });
    if (!c) name.focus();
  }

  let again = () => flows().fresh();
  /** What adds the first child from elsewhere on that page, when nothing else is needed before. */
  const adding = () => can('admin') && !worth() && state.questions.enabled && state.cameras.length > 0 && (() => edit(undefined, again));

  const settings = box => section(box, tr('An toàn cho bé'), load, () => {
    again = () => { settings(box); flows().fresh(); }; // the templates above ask for a child that is watched
    const { looks, maxLooks, problem } = state.children;
    const summary = c => { const n = Object.values(c.cameras), avoid = n.filter(r => r === 'avoid').length; return [tr`${n.length} camera, ${avoid} khu vực cần tránh`, c.unseenMinutes > 0 && tr`không thấy quá ${c.unseenMinutes} phút`, c.sleepFrom && tr`giờ ngủ ${c.sleepFrom} đến ${c.sleepTo}`].filter(Boolean).join(', '); };
    const add = button('plus', tr('Thêm bé'), () => edit(undefined, again), { className: 'primary' });
    box.replaceChildren(...[h('h2', {}, icon('baby'), tr('An toàn cho bé'), helpLink('children'), worth() && h('a', { href: '#/children' }, tr('Xem bé'))),
      h('p', { className: 'muted' }, tr('Báo khi bé tới khu vực cần tránh, đi cùng người lạ, rời phòng trong giờ ngủ hoặc lâu không camera nào thấy.')),
      !state.questions.enabled ? h('p', {}, tr('Cần dịch vụ AI để nhận ra bé.'), ' ', h('a', { href: '#/settings/ai' }, tr('Mở Dịch vụ AI'))) : !state.cameras.length ? h('p', {}, tr('Hãy thêm camera trước.')) : [
        h('ul', { className: 'people' }, list().map(c => {
          const toggle = h('input', { type: 'checkbox', className: 'switch', checked: c.enabled, 'aria-label': tr`Theo dõi ${c.name}`, onchange: async () => {
            const agreed = toggle.checked && await confirm(tr`Theo dõi ${c.name}?`, tr('Tôi đồng ý bật'), agreement);
            if (!toggle.checked || agreed) await run(toggle, () => api('POST', '/api/children', { ...c, enabled: toggle.checked, agreed }));
            again();
          } });
          return h('li', {}, icon('baby'), h('div', {}, h('strong', {}, c.name), h('small', {}, summary(c)), c.enabled && blindness(c)), iconButton('pencil', tr`Sửa ${c.name}`, () => edit(c, again)),
            iconButton('trash-2', tr`Xoá theo dõi ${c.name}`, async e => { const b = e.currentTarget; if (await confirm(tr`Xoá theo dõi ${c.name}?`, tr('Xoá'), tr('Lịch sử bé đã ở đâu và ảnh của bé trong mục này cũng bị xoá.'), true)) { await run(b, () => api('DELETE', `/api/children/${c.id}`), tr('Đã xoá')); again(); } }), toggle);
        })),
        worth() && h('dl', {}, condition(!on().length ? 'off' : problem ? 'bad' : 'on', !on().length ? tr('Đang tắt') : problem ? PROBLEMS[problem] : tr('Đang theo dõi')), h('dt', {}, tr('Số lần AI đã nhìn hôm nay')), h('dd', {}, tr`${looks} trên tối đa ${maxLooks}`)),
        h('div', { className: 'row end' }, add)],
      h('p', { className: 'info' }, tr('Mỗi lần nhìn gửi ảnh tới dịch vụ AI và tính vào chi phí AI của bạn. Ảnh giữ trên máy chủ 1 ngày, nơi bé đã ở giữ 7 ngày.'))].flat().filter(Boolean));
  });

  return { load, worth, page, strip, settings, adding };
}
