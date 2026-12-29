// Other homes: a small device there, the spoke, links their cameras to this server. app.js lends its helpers in `kit`.
import { icon } from './icons.js';
import { tr } from './i18n.js';

const KINDS = { camera: tr('Camera'), ptz: tr('Camera quay quét'), doorbell: tr('Chuông cửa'), recorder: tr('Đầu ghi') };

/** What a found device is, in one line: maker, kind, address. The name or model stands above it. */
export const whatIs = (f, brand, address) => [f.maker || brand || tr('Chưa rõ hãng'), KINDS[f.kind], address !== (f.name || f.model || address) && address].filter(Boolean).join(', ');

/** The address as people know it. Cameras in another home carry the number of their spoke behind it. */
export const localHost = host => host.replace(/\.s\d+\.spoke$/, '');

/** The same address, in that home. 0 is the server's own network. */
export function inHome(address, id) {
  if (!+id) return address;
  return address.replace(/^([a-z]+:\/\/)?(\d+\.\d+\.\d+\.\d+)(?=[:/]|$)/i, (_, scheme = '', ip) => `${scheme}${ip}.s${id}.spoke`);
}

export function spokes(kit) {
  const { h, api, run, button, iconButton, dialog, confirm, field, copyButton, addCameras } = kit;

  /** What can be done with the link to one home. `changed` draws the page around it again, `gone` leaves it. */
  const actions = (s, changed, gone) => [
    iconButton('trash-2', tr`Gỡ ${s.name}`, async e => {
      const c = e.currentTarget;
      if (await confirm(tr`Gỡ ${s.name}?`, tr('Gỡ'), s.cameras ? tr`${s.cameras} camera ở đó cũng bị xoá khỏi Buddy Vision, cùng sự kiện đã lưu. Muốn có lại thì phải cài từ đầu.` : tr('Thiết bị ở đó không nối được nữa. Muốn có lại thì phải cài từ đầu.'))) await run(c, async () => { await api('DELETE', `/api/spokes/${s.id}`); gone(); }, tr`Đã gỡ ${s.name}`);
    }),
    iconButton('pencil', tr`Đổi tên ${s.name}`, () => rename(s, changed)),
    s.joinedAt > 0 && button('refresh-cw', tr('Thay thiết bị'), async () => {
      if (await confirm(tr('Tạo thẻ nhớ cho thiết bị mới?'), tr('Tiếp tục'), s.lockedAt ? tr('Thiết bị đã khoá không nối lại được nữa. Camera giữ nguyên.') : tr('Thiết bị đang dùng vẫn chạy cho tới khi thiết bị mới được cắm. Camera giữ nguyên.'))) install(await api('POST', `/api/spokes/${s.id}/link`), changed);
    }),
    s.joinedAt > 0 && (s.lockedAt ? button('lock-open', tr('Mở khoá Spoke'), async e => {
      const c = e.currentTarget;
      if (await confirm(tr`Mở khoá Spoke ở ${s.name}?`, tr('Mở khoá Spoke'), tr('Chỉ mở khoá khi thiết bị đang ở trong tay bạn. Nó tự nối lại trong khoảng 10 phút.'))) { await run(c, () => api('DELETE', `/api/spokes/${s.id}/lock`), tr('Đã mở khoá. Thiết bị tự nối lại trong khoảng 10 phút.')); changed(); }
    }) : button('lock', tr('Khoá Spoke'), async e => {
      const c = e.currentTarget;
      if (await confirm(tr`Khoá Spoke ở ${s.name}?`, tr('Khoá Spoke'), tr('Thiết bị ở đó bị ngắt ngay và không nối lại được, camera ở đó ngừng. Camera, sự kiện và cài đặt vẫn giữ. Bạn mở khoá lại được bất cứ lúc nào.'))) { await run(c, () => api('POST', `/api/spokes/${s.id}/lock`), tr`Đã khoá Spoke ở ${s.name}`); changed(); }
    }))];

  /** The next step for that home. */
  const main = (s, changed) => (s.online ? button('plus', tr('Thêm camera ở đây'), () => addCameras(s.id), { className: 'primary' })
    : !s.joinedAt && button('hard-drive', tr('Cài thiết bị'), async e => { await run(e.currentTarget, async () => { install(await api('POST', `/api/spokes/${s.id}/link`), changed); }); }, { className: 'primary' }));

  function rename(s, changed) {
    const name = h('input', { type: 'text', value: s.name, required: true, maxLength: 60 }), save = h('button', { className: 'primary' }, tr('Lưu'));
    const el = dialog(tr('Đổi tên'), h('form', { className: 'stack', onsubmit: e => {
      e.preventDefault();
      run(save, async () => { await api('PUT', `/api/spokes/${s.id}`, { name: name.value }); el.close(); changed(); }, tr('Đã đổi tên'));
    } }, field(tr('Tên nhà'), name), h('div', { className: 'row end' }, save)));
  }

  function add(changed) {
    const name = h('input', { type: 'text', required: true, maxLength: 60, placeholder: tr('Nhà ba mẹ') }), go = h('button', { className: 'primary' }, tr('Tiếp tục'));
    const el = dialog(tr('Thêm nhà'), h('form', { className: 'stack', onsubmit: e => {
      e.preventDefault();
      run(go, async () => { const made = await api('POST', '/api/spokes', { name: name.value }); el.close(); install(made, changed); });
    } }, h('p', {}, tr('Cắm một Raspberry Pi 4 ở nhà đó. Nó tự tìm camera và nối về đây. Không phải chỉnh router.')), field(tr('Tên nhà'), name), h('div', { className: 'row end' }, go)));
  }

  /** From the link to a home that is there. It watches by itself, so nobody has to come back and press something. */
  function install(s, changed) {
    const path = new URL(s.link).pathname, before = s.joinedAt;
    const waiting = h('p', { className: 'loading', role: 'status' }, tr('Đang chờ thiết bị nối về. Có thể đóng cửa sổ này, trong 30 ngày cắm lúc nào cũng được.')), live = h('div', {}, waiting);
    const other = [h('p', {}, tr('Mở liên kết này trên máy Windows hoặc Linux luôn bật ở nhà đó, hoặc gửi cho người ở đó. Liên kết dùng được một lần, trong 30 ngày.')), h('code', { className: 'command' }, s.link), h('div', {}, copyButton(tr('Sao chép liên kết'), s.link))];
    let timer;
    const el = dialog(tr`Cài thiết bị cho ${s.name}`, h('div', { className: 'stack' },
      s.card ? [h('ol', { className: 'big-steps' },
        h('li', {}, h('strong', {}, tr('Tải ảnh thẻ nhớ')), h('p', {}, tr('File này đã mang sẵn địa chỉ và khoá cho nhà này. Đừng gửi cho người lạ.')), h('a', { className: 'button primary', href: `${path}/raspberry-pi`, download: '' }, icon('file-down'), tr('Tải về, khoảng 70 MB'))),
        h('li', {}, h('strong', {}, tr('Ghi vào thẻ nhớ')), h('p', {}, tr('Mở Raspberry Pi Imager, chọn Raspberry Pi 4, chọn Use custom rồi chọn file vừa tải. Thẻ từ 8 GB. Nếu Imager hỏi tuỳ chỉnh, chọn No.')), h('a', { href: 'https://www.raspberrypi.com/software/', target: '_blank', rel: 'noreferrer' }, tr('Tải Raspberry Pi Imager'))),
        h('li', {}, h('strong', {}, tr('Cắm ở nhà đó')), h('p', {}, tr('Lắp thẻ, cắm dây mạng vào router, cắm nguồn. Khoảng 2 phút sau là xong, không phải đặt gì thêm.')))),
      live, h('details', {}, h('summary', {}, tr('Không có Raspberry Pi')), h('div', { className: 'stack' }, other))] : [other, live]),
    () => { clearTimeout(timer); changed(); });
    const look = async () => {
      const now = await api('GET', '/api/spokes').then(list => list.find(x => x.id === s.id), () => undefined);
      if (!el.isConnected) return;
      if (now?.online && now.joinedAt > before) {
        live.replaceChildren(h('p', { className: 'told ok', role: 'status' }, icon('check'), h('span', {}, tr`${s.name} đã nối.`)), h('div', { className: 'row end' }, button('plus', tr('Thêm camera ở đây'), () => { el.close(); addCameras(s.id); }, { className: 'primary' })));
        return;
      }
      timer = setTimeout(look, 3000);
    };
    timer = setTimeout(look, 3000);
  }

  return { actions, main, add };
}
