// Everything the app explains: the short tips behind each "?" and the pictures of Trợ giúp.
// The pictures are drawn here from a few parts, so they follow the language, the accent colour and dark mode, and show nobody's home.
import { paths } from './icons.js';
import { tr } from './i18n.js';

/* ---------- parts of a picture, 240 by 150 ---------- */

const ink = 'var(--ink)', muted = 'var(--muted)', line = 'var(--line)', paper = 'var(--surface)', blue = 'var(--accent)', gold = 'var(--alert)', bad = 'var(--danger)', soft = 'var(--sunken)', onBlue = 'var(--on-accent)';
const safe = s => String(s).replace(/&/g, '&amp;').replace(/</g, '&lt;');
const text = (x, y, s, { size = 10, bold, fill = ink, at = 'start' } = {}) => `<text x="${x}" y="${y}" font-size="${size}" font-weight="${bold ? 650 : 500}" fill="${fill}" text-anchor="${at}">${safe(s)}</text>`;
const mid = (x, y, s, more) => text(x, y, s, { at: 'middle', ...more });
const box = (x, y, w, hh, fill = paper, r = 8, more = '') => `<rect x="${x}" y="${y}" width="${w}" height="${hh}" rx="${r}" fill="${fill}" ${more}/>`;
const card = (x, y, w, hh, r = 10) => box(x, y, w, hh, paper, r, `stroke="${line}"`);
const dot = (x, y, r, fill, more = '') => `<circle cx="${x}" cy="${y}" r="${r}" fill="${fill}" ${more}/>`;
/** An icon around its middle. */
const sign = (name, x, y, size = 16, color = blue, fill = 'none') => `<g transform="translate(${x - size / 2} ${y - size / 2}) scale(${size / 24})" fill="${fill}" color="${color}" stroke="${color}" stroke-width="2" stroke-linecap="round" stroke-linejoin="round">${paths[name]}</g>`;
const disc = (name, x, y, r = 16, fill = blue, color = onBlue) => dot(x, y, r, fill) + sign(name, x, y, r * 1.1, color);
const words = (x, y, w, fill = line) => box(x, y, w, 5, fill, 2.5);
/** A button around its middle, as wide as its words. */
const press = (x, y, s, { main, name, tapped, w = s.length * 5.8 + 20 + (name ? 14 : 0) } = {}) => box(x - w / 2, y - 11, w, 22, main ? blue : paper, 7, main ? '' : `stroke="var(--control)"`)
  + (name ? sign(name, x - w / 2 + 14, y, 11, main ? onBlue : ink) : '') + mid(x + (name ? 8 : 0), y + 3.6, s, { bold: true, fill: main ? onBlue : ink }) + (tapped ? tap(x + w / 2 - 5, y + 10) : '');
const tap = (x, y) => dot(x, y, 10, gold, 'fill-opacity=".45"') + `<g transform="translate(${x - 2} ${y - 2}) scale(.85)" fill="${ink}" stroke="${paper}" stroke-width="2" stroke-linejoin="round">${paths['mouse-pointer-2']}</g>`;
const flip = (x, y, on = true) => box(x, y, 26, 15, on ? blue : 'var(--control)', 7.5) + dot(on ? x + 18.5 : x + 7.5, y + 7.5, 5.5, paper);
const yes = (x, y, r = 8) => dot(x, y, r, 'var(--ok)') + sign('check', x, y, r * 1.25, '#fff');
const no = (x, y, r = 8) => dot(x, y, r, bad) + sign('x', x, y, r * 1.25, paper);
const step = (d, color = blue, dash = '4 4') => `<path d="${d}" fill="none" stroke="${color}" stroke-width="2.5" stroke-linecap="round" stroke-dasharray="${dash}"/>`;
const arrow = (x1, y1, x2, y2, color = blue) => { const a = Math.atan2(y2 - y1, x2 - x1), end = d => `${(x2 - 6 * Math.cos(a + d)).toFixed(1)} ${(y2 - 6 * Math.sin(a + d)).toFixed(1)}`; return step(`M${x1} ${y1}L${x2} ${y2}`, color) + `<path d="M${end(.6)}L${x2} ${y2}L${end(-.6)}" fill="none" stroke="${color}" stroke-width="2.5" stroke-linecap="round" stroke-linejoin="round"/>`; };
/** A page of the app with its title. */
const page = (title, inside, { x = 20, y = 15, w = 200, hh = 120 } = {}) => card(x, y, w, hh) + text(x + 12, y + 19, title, { bold: true, size: 11 }) + inside;
const phone = (x, y, w, hh, inside) => box(x, y, w, hh, ink, 11) + box(x + 3.5, y + 3.5, w - 7, hh - 7, paper, 8) + box(x + w / 2 - 8, y + 6, 16, 3.5, ink, 2) + inside;
const typed = (x, y, w, s) => box(x, y, w, 20, paper, 6, `stroke="var(--control)"`) + text(x + 8, y + 13.5, s, { size: 9.5 });
const pill = (x, y, s, fill = `color-mix(in oklab, ${gold} 35%, ${paper})`, color = ink) => { const w = s.length * 4.9 + 14; return box(x - w / 2, y - 8, w, 16, fill, 8) + mid(x, y + 3.2, s, { size: 9, bold: true, fill: color }); };
const person = (x, y, s = 1, color = '#305390') => `<g transform="translate(${x} ${y}) scale(${s})"><circle cx="0" cy="-19" r="5.5" fill="#e3b993"/><path d="M-8 0v-6a8 7 0 0 1 16 0v6z" fill="${color}"/></g>`;
/** The camera itself, looking right. */
const device = (x, y, s = 1, color = '#f6f7fa') => `<g transform="translate(${x} ${y}) scale(${s})"><path d="M-20 14v-20" stroke="var(--control)" stroke-width="4" stroke-linecap="round"/><path d="M-20 4L-6 -2" stroke="var(--control)" stroke-width="4"/><rect x="-16" y="-14" width="34" height="17" rx="6" fill="${color}" stroke="var(--control)" stroke-width="1.5"/><circle cx="13" cy="-5.5" r="6.5" fill="#1f2a40"/><circle cx="13" cy="-5.5" r="2.8" fill="#6f93d6"/></g>`;

let views = 0;
/** What a camera sees: a front yard, always the colours of a photo. `more` is drawn on its 160 by 90. */
function seen(x, y, w, more = '', { dark, wall = '#f4ecdc' } = {}) {
  const id = `seen${views++}`, hh = w * 9 / 16;
  return `<clipPath id="${id}"><rect x="${x}" y="${y}" width="${w}" height="${hh}" rx="6"/></clipPath><g clip-path="url(#${id})"><g transform="translate(${x} ${y}) scale(${w / 160})">
    <rect width="160" height="90" fill="#c3d8ec"/><circle cx="118" cy="44" r="16" fill="#8fae86"/><circle cx="140" cy="40" r="20" fill="#7d9f77"/><circle cx="98" cy="50" r="11" fill="#9dba92"/>
    <rect y="60" width="160" height="30" fill="#d9cfbd"/><path d="M0 66h70v24H0z" fill="#cbbfa9"/>
    <rect x="8" y="26" width="58" height="40" fill="${wall}"/><path d="M2 28L37 8l35 20z" fill="#9b5f4a"/><rect x="42" y="42" width="15" height="24" rx="1" fill="#6f4f3a"/><rect x="15" y="38" width="17" height="13" rx="1" fill="#7fa3c7"/><path d="M23.5 38v13M15 44.500h17" stroke="#fff" stroke-width="1.5"/>
    <path d="M86 46v22M94 46v22M102 46v22M110 46v22M118 46v22M126 46v22M134 46v22M142 46v22M150 46v22M82 51h78M82 63h78" stroke="#40587f" stroke-width="2"/>${more}${dark ? '<rect width="160" height="90" fill="#0e1830" fill-opacity=".55"/>' : ''}</g></g>`;
}
const frame = (x, y, w, hh, color = '#ecc077', dash = '') => `<rect x="${x}" y="${y}" width="${w}" height="${hh}" rx="3" fill="${color}" fill-opacity=".2" stroke="${color}" stroke-width="2.5" stroke-dasharray="${dash}"/>`;
const pot = (x, y) => `<path d="M${x - 6} ${y - 10}h12l-2 10h-8z" fill="#b5653f"/><path d="M${x} ${y - 10}c-9-3-9-10-7-13 5 1 7 5 7 13 0-8 3-13 8-13 1 6-2 11-8 13" fill="#4f7f52"/>`;
const clothes = '<path d="M84 30Q120 36 158 28" stroke="#5b6375" stroke-width="1.5" fill="none"/><path d="M92 32h15v20H92zM112 33h13v14h-13zM131 32h17v22h-17z" fill="#fff"/><path d="M92 32h15v6H92zM131 32h17v6h-17z" fill="#d98c7a"/>';
const rain = '<path d="M20 4l-4 12M44 10l-4 12M70 2l-4 12M94 8l-4 12M120 3l-4 12M146 9l-4 12M30 34l-4 12M80 36l-4 12M110 56l-4 12M150 40l-4 12M58 62l-4 12M130 68l-4 12" stroke="#f4f8ff" stroke-width="2" stroke-linecap="round"/>';
/** The bar of a day with what was recorded; gold is where something happened. */
const track = (x, y, w, at) => box(x, y, w, 16, soft, 4) + box(x, y, w * .42, 16, `color-mix(in oklab, ${blue} 40%, ${paper})`, 4) + box(x + w * .52, y, w * .48, 16, `color-mix(in oklab, ${blue} 40%, ${paper})`, 4)
  + [.12, .3, .62, .85].map(p => box(x + w * p, y, 4, 16, gold, 1)).join('') + (at ? box(x + w * at - 1.25, y - 5, 2.5, 26, ink, 1) : '');
const row = (x, y, w, name, s, more = '') => box(x, y, w, 24, soft, 7) + sign(name, x + 14, y + 12, 12) + text(x + 26, y + 15.5, s, { size: 9.5 }) + more;
const home = (x, y, r = 17) => box(x - r, y - r, r * 2, r * 2, blue, 9) + sign('house', x, y, r * 1.1, onBlue);

/* ---------- questions and answers ---------- */

const settings = (id, name, role) => ({ to: `#/settings/${id}`, open: tr`Mở ${name}`, role });

/**
 * Trợ giúp, grouped the way people look for things. A topic has the id of its address, a question, a tip for the "?" beside the thing itself,
 * and pictures with a short line under each. `name` is the tip's title where the question would sound like a fault. `plain` ones stand side by side and are not steps. `also` are words people search with.
 */
export const HELP = [
  [tr('Camera'), 'cctv', [
    { id: 'add', q: tr('Thêm camera'), tip: tr('Chọn để Buddy Vision tự tìm, hoặc tự nhập địa chỉ. Bạn chỉ cần tài khoản của camera.'), also: 'hang brand quet scan ip', to: '#/cameras', open: tr('Mở Camera'), cover: 2, shots: [
      [tr('Ở trang Camera, bấm Thêm camera.'), () => page(tr('Camera'), press(155, 32, tr('Thêm camera'), { main: true, name: 'plus', tapped: true }) + seen(32, 52, 84) + seen(124, 52, 84, person(80, 80, 1.1)) + words(32, 111, 50) + words(124, 111, 38))],
      [tr('Chọn Tự tìm trong mạng, hoặc Tự nhập địa chỉ nếu đã biết.'), () => page(tr('Thêm camera'), row(32, 46, 176, 'search', tr('Tự tìm trong mạng'), tap(190, 60)) + row(32, 80, 176, 'pencil', tr('Tự nhập địa chỉ')))],
      [tr('Chọn camera vừa tìm thấy.'), () => [54, 38, 22].map((r, i) => dot(62, 75, r, blue, `fill-opacity="${.08 + i * .07}"`)).join('') + home(62, 75, 15) + [['Hikvision', 20], ['TP-Link', 60], ['Dahua', 100]].map(([s, y], i) => card(126, y, 98, 32, 9) + device(150, y + 21, .55) + text(168, y + 20, s, { size: 9.5, bold: true }) + (i < 2 ? yes(224, y + 3, 7) : '')).join('')],
      [tr('Nhập tài khoản của camera. Chưa rõ thì mở Hướng dẫn theo hãng.'), () => page('Hikvision', typed(32, 44, 176, 'admin') + typed(32, 70, 176, '••••••••') + press(120, 114, tr('Thêm camera'), { main: true }) + sign('lock', 196, 80, 11, muted))],
    ] },
    { id: 'xiaomi', q: tr('Thêm camera Xiaomi'), tip: tr('Đăng nhập tài khoản Xiaomi Home, rồi chọn camera.'), also: 'imilab mijia go2rtc', to: '#/cameras', open: tr('Mở Camera'), note: tr('Xem hình và hỏi Trợ lý nhà được. Không báo sự kiện, không quay quét. Một số mẫu chưa được hỗ trợ.'), shots: [
      [tr('Mở Thêm camera, chọn Thêm camera Xiaomi, IMILAB.'), () => page(tr('Thêm camera'), row(32, 46, 176, 'cctv', tr('Cổng'), yes(196, 58, 7)) + row(32, 80, 176, 'plus', 'Xiaomi, IMILAB', tap(190, 94)))],
      [tr('Đăng nhập như trong app Xiaomi Home. Xiaomi có thể gửi một mã xác nhận.'), () => page('Xiaomi', typed(32, 44, 176, 'name@example.com') + typed(32, 70, 176, '••••••••') + pill(120, 112, '123456'))],
      [tr('Bấm Thêm cạnh từng camera.'), () => page('Xiaomi', row(32, 46, 176, 'cctv', tr('Sân')) + press(178, 58, tr('Thêm'), { main: true, tapped: true }) + row(32, 84, 176, 'cctv', tr('Cổng'), yes(196, 96, 7)))],
    ] },
    { id: 'homes', name: tr('Nhà từ xa'), q: tr('Xem camera ở nhà khác'), tip: tr('Cắm một Raspberry Pi ở nhà đó. Nó tự nối về đây, không phải chỉnh router.'), also: 'spoke hub nha ba me tu xa raspberry pi cau noi', note: tr('Nhà đó mất mạng thì tạm không xem được. Có mạng lại, thiết bị tự nối.'), to: '#/manage', open: tr('Mở Quản trị'), role: 'admin', shots: [
      [tr('Ở Quản trị, bấm Thêm nhà, đặt tên rồi tải ảnh thẻ nhớ.'), () => page(tr('Thêm nhà'), typed(32, 44, 176, tr('Nhà ba mẹ')) + press(120, 96, tr('Tải ảnh thẻ nhớ'), { main: true, name: 'file-down', tapped: true }))],
      [tr('Ghi file vào thẻ nhớ bằng Raspberry Pi Imager.'), () => page('Raspberry Pi Imager', row(32, 44, 176, 'server', 'Raspberry Pi 4', yes(196, 56, 7)) + row(32, 73, 176, 'file-down', 'Use custom', yes(196, 85, 7)) + press(120, 117, 'Write', { main: true, w: 60, tapped: true }))],
      [tr('Ở nhà đó: lắp thẻ, cắm dây mạng và nguồn. Khoảng 2 phút là nối xong.'), () => disc('router', 48, 74, 22) + step('M70 74H98', blue, '0') + card(98, 48, 78, 52) + sign('server', 137, 70, 22) + mid(137, 93, 'Raspberry Pi', { size: 8.5, bold: true }) + step('M176 74H198', muted, '0') + disc('plug', 212, 74, 14, gold, '#1f2a40') + yes(176, 48, 9)],
      [tr('Bấm vào nhà đó, rồi Thêm camera ở đây. Camera nhà đó hiện chung với camera của bạn.'), () => home(40, 40) + device(40, 100, .8) + arrow(66, 100, 98, 84) + arrow(66, 42, 98, 60) + card(106, 22, 118, 106) + seen(116, 32, 98, '') + words(116, 98, 60) + pill(190, 114, tr('Nhà ba mẹ'))],
    ] },
    { id: 'onvif', q: tr('ONVIF là gì'), tip: tr('ONVIF là tiếng nói chung giúp một app dùng được camera nhiều hãng.'), plain: true, shots: [
      [tr('Một app xem được camera của nhiều hãng.'), () => [['Hikvision', 28], ['Dahua', 75], ['TP-Link', 122]].map(([s, y]) => card(14, y - 17, 92, 34, 9) + device(38, y + 5, .55) + text(56, y + 3.5, s, { size: 9.5, bold: true }) + arrow(112, y, 160, 75 + (y - 75) / 3)).join('') + home(192, 75, 24)],
      [tr('Không tìm thấy camera? Bật ONVIF trong trang của camera.'), () => page(tr('Trang của camera'), row(32, 48, 176, 'globe', tr('Mạng')) + row(32, 80, 176, 'cctv', 'ONVIF', flip(174, 84.5)) + tap(200, 98))],
    ] },
    { id: 'areas', q: tr('Chia camera theo khu vực'), tip: tr('Gom camera theo nhà, tầng, phòng hoặc sân, để dễ tìm và dễ chia quyền xem.'), also: 'tang phong san vuon', to: '#/cameras', open: tr('Mở Camera'), cover: 1, shots: [
      [tr('Ở trang Camera, bấm Khác, Khu vực rồi thêm nhà, tầng, phòng, sân.'), () => page(tr('Khu vực'), row(32, 42, 176, 'building-2', tr('Nhà chính')) + row(48, 71, 160, 'layers', tr('Tầng 1')) + row(64, 100, 144, 'door-closed', tr('Phòng khách')))],
      [tr('Đánh dấu một hay nhiều camera rồi chọn khu vực.'), () => card(14, 14, 102, 122) + card(124, 14, 102, 122) + sign('door-closed', 30, 30, 13) + text(42, 33.5, tr('Phòng khách'), { size: 9.5, bold: true }) + sign('trees', 140, 30, 13) + text(152, 33.5, tr('Sân'), { size: 9.5, bold: true }) + seen(24, 48, 82, '', { dark: true }) + seen(134, 48, 82, person(80, 82)) + device(65, 122, .6) + device(175, 122, .6)],
    ] },
    { id: 'environment', q: tr('Camera trong nhà và ngoài trời'), tip: tr('Camera trong nhà không hiện phần nắng mưa. App gợi ý theo tên và khu vực.'), also: 'indoor outdoor phan loai nang mua', to: '#/cameras', open: tr('Mở Camera'), role: 'admin', note: tr('Chuyển vào trong nhà thì lời nhắc mưa của camera đó tắt. Vùng nắng đã vẽ được giữ lại.'), shots: [
      [tr('Ở trang Camera, bấm Khác, Khu vực, đánh dấu camera rồi chọn loại, hoặc dùng gợi ý.'), () => page(tr('Trong nhà hay ngoài trời'), row(32, 44, 176, 'house', tr('Phòng khách'), text(200, 59.5, tr('Trong nhà'), { at: 'end', size: 9.5, bold: true })) + row(32, 74, 176, 'trees', tr('Sân'), text(200, 89.5, tr('Ngoài trời'), { at: 'end', size: 9.5, bold: true })) + press(120, 118, tr('Dùng gợi ý'), { main: true, name: 'check', tapped: true }))],
      [tr('Chỉ camera ngoài trời có phần Thời tiết hôm nay.'), () => seen(14, 42, 102, '', { dark: true }) + seen(124, 42, 102, clothes) + disc('house', 65, 26, 12) + disc('trees', 175, 26, 12) + no(116, 42) + yes(226, 42) + sign('sun', 163, 118, 18, 'var(--gold)') + sign('cloud-rain', 187, 118, 18)],
    ] },
    { id: 'camera-lost', q: tr('Camera mất kết nối'), tip: tr('Thường do mất điện, khác mạng với máy chủ hoặc sai mật khẩu.'), also: 'mat khau password wifi mat mang offline', to: '#/cameras', open: tr('Mở Camera'), note: tr('Router đổi địa chỉ của camera? Máy chủ thường tự tìm lại trong vài phút.'), shots: [
      [tr('Xem camera có điện không.'), () => device(86, 62, 1.7) + step('M52 88V116H150', muted, '0') + disc('plug', 172, 116, 18, gold, '#1f2a40') + no(118, 28, 11)],
      [tr('Camera và máy chủ phải cùng một mạng.'), () => device(48, 60, 1.1) + disc('router', 120, 72, 22) + disc('server', 198, 72, 18, paper, blue) + arrow(74, 66, 92, 70) + arrow(148, 72, 174, 72) + mid(48, 106, tr('Camera'), { bold: true }) + mid(120, 118, 'Router', { bold: true }) + mid(198, 106, tr('Máy chủ'), { bold: true })],
      [tr('Mở camera, bấm Khác, chọn Sửa kết nối rồi nhập lại mật khẩu.'), () => page(tr('Sửa kết nối'), typed(32, 44, 176, '192.168.1.21') + typed(32, 70, 176, '••••••••') + press(120, 114, tr('Lưu'), { main: true, w: 70, tapped: true }))],
    ] },
    { id: 'no-events', q: tr('Camera không báo sự kiện'), tip: tr('Vẫn xem được hình nhưng không báo khi có người, thường do tài khoản camera.'), also: 'chuyen dong', note: tr('Vài camera không báo sự kiện được. Bạn vẫn xem trực tiếp như thường.'), to: '#/cameras', open: tr('Mở Camera'), shots: [
      [tr('Có người mà không báo: sai mật khẩu, hoặc tài khoản chưa có quyền dùng ONVIF.'), () => seen(24, 22, 150, person(96, 82, 1.4)) + frame(98, 32, 34, 72) + disc('bell-off', 188, 60, 22, bad, paper)],
      [tr('Mở camera, bấm Khác, chọn Sửa kết nối rồi nhập lại.'), () => page(tr('Sửa kết nối'), typed(32, 44, 176, 'admin') + typed(32, 70, 176, '••••••••') + press(120, 114, tr('Lưu'), { main: true, w: 70, tapped: true }))],
    ] },
    { id: 'advanced', q: tr('Các tuỳ chọn Nâng cao'), tip: tr('Chỉ hiện những gì camera này hỗ trợ. Đổi nhầm thì bấm Hoàn tác.'), also: 'wdr nguoc sang fps bitrate chat luong hinh', plain: true, shots: [
      [tr('Chống ngược sáng (WDR): thấy rõ cả chỗ tối và chỗ nắng.'), () => seen(14, 42, 102, '<rect width="160" height="90" fill="#fff" fill-opacity=".65"/><path d="M0 0h80v90H0z" fill="#0e1830" fill-opacity=".8"/>') + seen(124, 42, 102) + no(116, 42) + yes(226, 42)],
      [tr('Khung hình mỗi giây: càng cao càng mượt. Nhà ở chỉ cần 15.'), () => [0, 1, 2, 3].map(i => `<g opacity="${.3 + i * .23}">${person(42 + i * 26, 76, 1.5)}</g>`).join('') + box(24, 104, 192, 5, line, 2.5) + box(24, 104, 96, 5, blue, 2.5) + dot(120, 106.5, 8, blue) + mid(120, 130, '15', { bold: true, size: 13 }) + mid(188, 74, '15 fps', { bold: true, size: 14 })],
      [tr('Chất lượng: càng nét thì thẻ nhớ càng mau đầy.'), () => seen(20, 26, 124, person(80, 80, 1.3)) + card(164, 24, 52, 92, 8) + box(172, 48, 36, 60, soft, 4) + box(172, 66, 36, 42, gold, 4) + mid(190, 40, 'SD', { bold: true }) + arrow(147, 61, 159, 61)],
      [tr('Ngõ ra: chỗ nối còi hoặc cổng điện vào camera.'), () => device(62, 72, 1.5) + arrow(98, 66, 140, 46) + arrow(98, 74, 140, 98) + disc('siren', 168, 44, 20, gold, '#1f2a40') + disc('fence', 168, 102, 20)],
      [tr('Vị trí gốc: hướng camera quay về sau khi bạn điều khiển.'), () => `<path d="M88 66L206 16V116z" fill="${gold}" fill-opacity=".35"/>` + device(70, 74, 1.4) + disc('house', 176, 66, 16)],
      [tr('Đổi nhầm? Bấm Hoàn tác trong thông báo vừa hiện.'), () => page(tr('Hình ảnh'), words(32, 48, 90) + words(32, 64, 60) + flip(178, 46)) + box(28, 90, 184, 32, ink, 10) + text(40, 110, tr('Đã gửi tới camera'), { fill: paper }) + text(200, 110, tr('Hoàn tác'), { bold: true, fill: gold, at: 'end' }) + tap(200, 118)],
    ] },
    { id: 'tapo', q: tr('Điều khiển camera Tapo'), tip: tr('Nhập mật khẩu TP-Link một lần để bật tắt AI, còi và che ống kính.'), also: 'tp-link tapo nguoi human person coi siren che ong kinh privacy', plain: true, note: tr('Nhập sai nhiều lần, camera tự khoá đăng nhập một lúc. Firmware mới của Tapo có thể đổi cách đăng nhập, khi đó app sẽ báo.'), shots: [
      [tr('Mở Nâng cao của camera Tapo, bấm Nhập mật khẩu TP-Link.'), () => page(tr('AI trên camera'), text(32, 62, tr('Camera Tapo'), { size: 9.5 }) + press(120, 96, tr('Nhập mật khẩu TP-Link'), { main: true, tapped: true }))],
      [tr('Điền mật khẩu của app Tapo, bấm Thử và lưu.'), () => page(tr('Mật khẩu TP-Link'), typed(32, 54, 176, '••••••••••') + press(120, 104, tr('Thử và lưu'), { main: true, tapped: true }))],
      [tr('Bật tắt nhận diện người, che ống kính ngay tại đây.'), () => page(tr('Nâng cao'), row(32, 46, 176, 'user', tr('Nhận diện người'), flip(174, 50.5) + tap(192, 62)) + row(32, 78, 176, 'eye-off', tr('Che ống kính'), flip(174, 82.5, false)))],
    ] },
    { id: 'target', q: tr('Chỉ báo khi thấy người hoặc xe'), tip: tr('Camera Hikvision và Annke đời mới bỏ qua cây lay, mưa và ánh đèn.'), also: 'hikvision annke acusense nguoi xe human vehicle loc chuyen dong', plain: true, note: tr('Chỉ hiện với camera tự phân biệt được người và xe. Vùng cần canh thì vẽ trong trang của camera.'), shots: [
      [tr('Trong Nâng cao, bật Phát hiện chuyển động.'), () => page(tr('AI trên camera'), row(32, 50, 176, 'activity', tr('Phát hiện chuyển động'), flip(174, 54.5) + tap(192, 66)))],
      [tr('Ở Chỉ báo chuyển động của, chọn Người.'), () => page(tr('AI trên camera'), text(32, 60, tr('Chỉ báo chuyển động của'), { size: 9.5 }) + typed(32, 68, 176, tr('Người')) + tap(188, 80))],
    ] },
    { id: 'imou', q: tr('Kết nối camera Imou'), tip: tr('Kết nối Imou một lần để bật tắt nhận diện người và xem lại bản ghi ngay trong app.'), also: 'imou life lechange nguoi human person app id secret xem lai the nho playback', ...settings('imou', 'Imou', 'admin'), note: tr('Cần Internet, vì lệnh và bản ghi xem lại đi qua máy chủ của Imou. Imou giới hạn số lượt gọi và lưu lượng miễn phí. Mẫu nào Imou không cho phép thì app nói rõ.'), shots: [
      [tr('Ở trang của Imou, chép App ID và App Secret.'), () => page('App Information', text(32, 58, 'App ID', { size: 9.5 }) + typed(32, 63, 140, 'lc1a2b3c4d') + text(32, 100, 'App Secret', { size: 9.5 }) + typed(32, 105, 140, '••••••••••') + sign('copy', 190, 73, 14) + sign('copy', 190, 115, 14))],
      [tr('Dán vào Cài đặt, bấm Thử và kết nối.'), () => page('Imou', typed(32, 46, 176, 'lc1a2b3c4d') + typed(32, 74, 176, '••••••••••') + press(120, 116, tr('Thử và kết nối'), { main: true, tapped: true }))],
      [tr('Mở Nâng cao của camera để bật tắt nhận diện người.'), () => page(tr('AI trên camera'), row(32, 50, 176, 'user', tr('Nhận diện người'), flip(174, 54.5) + tap(192, 66)))],
      [tr('Bấm Xem lại để xem bản ghi trên thẻ nhớ của camera.'), () => page(tr('Phòng khách'), seen(32, 44, 100, person(80, 82, 1.1)) + press(178, 64, tr('Xem lại'), { name: 'history', main: true, w: 76, tapped: true }))],
    ] },
    { id: 'firmware', q: tr('Nâng cấp firmware camera'), tip: tr('Bản mới sửa lỗi và vá bảo mật. Quản trị viên xác nhận từng camera.'), also: 'cap nhat phien ban', ...settings('firmware', 'Firmware', 'admin'), shots: [
      [tr('Có bản mới thì app báo ngay ở Firmware.'), () => page('Firmware', row(32, 46, 176, 'cctv', tr('Cổng'), pill(204 - tr('Bản mới').length * 2.45 - 7, 58, tr('Bản mới'))) + row(32, 78, 176, 'cctv', tr('Sân'), yes(196, 90, 7)))],
      [tr('Không hỏi được hãng? Tải file từ trang của hãng: đúng model, đúng phiên bản phần cứng, đúng vùng bán.'), () => card(24, 28, 84, 94) + disc('file-down', 66, 62, 20) + mid(66, 102, 'DS-2CD2143', { size: 9.5, bold: true }) + device(170, 74, 1.4) + mid(172, 116, 'DS-2CD2143', { size: 9.5, bold: true }) + yes(122, 70, 11)],
      [tr('Bấm Tải file lên, rồi xác nhận từng camera.'), () => page(tr('Cổng'), box(32, 56, 176, 8, line, 4) + box(32, 56, 118, 8, blue, 4) + text(32, 82, '5.7.15  →  5.7.18', { bold: true, size: 11 }) + press(120, 112, tr('Xác nhận nâng cấp'), { main: true }))],
    ] },
  ]],
  [tr('Xem'), 'history', [
    { id: 'privacy', name: tr('Riêng tư'), q: tr('Che camera khi cần riêng tư'), tip: tr('Bấm con mắt để che camera: cả nhà không ai xem được. Bấm lần nữa để mở lại.'), also: 'privacy con mat che cam tat camera an hinh rieng tu len mask', cover: 0, to: '#/cameras', open: tr('Mở Camera'), note: tr('App chỉ chặn phần xem trong app, nên camera hoặc đầu ghi có thể vẫn ghi hình. Camera Dahua, Imou nào tự che được ống kính thì app bảo nó che luôn. Trong lúc che, An toàn cho bé, Hoạt động thường nhật và Tự động hoá không biết gì từ camera đó. Người xem không bấm được con mắt.'), shots: [
      [tr('Bấm con mắt ở góc hình để che camera.'), () => seen(24, 20, 192, person(80, 82, 1.2)) + disc('eye', 196, 108, 14, 'rgb(0 0 0 / .6)', '#fff') + tap(202, 116)],
      [tr('Hình tắt với cả nhà. Bấm lần nữa để mở lại.'), () => card(24, 20, 192, 108, 7) + sign('eye-off', 120, 64, 34, muted) + mid(120, 100, tr('Riêng tư'), { bold: true }) + disc('eye-off', 196, 108, 14) + tap(202, 116)],
      [tr('Muốn camera tự mở lại, vào camera đó và chọn sau bao lâu.'), () => page(tr('Riêng tư'), text(32, 56, tr('Tự mở lại'), { bold: true }) + typed(32, 64, 176, tr('Sau 1 giờ')) + sign('chevron-down', 196, 74, 12, muted) + tap(190, 84) + words(32, 102, 150) + words(32, 113, 110))],
      [tr('Trong lúc che, app không gửi hình cho AI và không ghi sự kiện.'), () => [['sparkles', 46, 'AI'], ['bell', 120, tr('Sự kiện')], ['cctv', 194, tr('Hình')]].map(([n, x, s]) => disc(n, x, 66, 24, soft, muted) + no(x + 18, 50, 9) + mid(x, 112, s, { bold: true })).join('')],
      [tr('Đoạn đã che cũng không xem lại được trong app.'), () => card(14, 34, 212, 80) + track(26, 54, 188) + box(142, 54, 40, 16, muted, 2) + sign('eye-off', 162, 62, 12, paper) + text(26, 98, tr('Xem lại'), { bold: true })],
    ] },
    { id: 'play-all', name: tr('Phát tất cả'), q: tr('Xem toàn cảnh mọi camera'), tip: tr('Phát hình trực tiếp của mọi camera trên một màn hình, bằng hình nhẹ nhất của từng camera.'), also: 'play all toan canh tat ca camera luoi do phan giai thap grid wall', cover: 1, to: '#/cameras', open: tr('Mở Camera'), note: tr('Hình nhẹ nên không nét bằng khi mở riêng một camera, và không có tiếng. Camera mất kết nối hoặc đang che riêng tư thì không phát. Nhiều camera cùng phát tốn nhiều dữ liệu hơn khi dùng 4G.'), shots: [
      [tr('Ở trang Camera, bấm Phát tất cả.'), () => page(tr('Camera'), press(160, 32, tr('Phát tất cả'), { main: true, name: 'play', tapped: true }) + seen(32, 56, 84) + seen(124, 56, 84, person(80, 80, 1.1)))],
      [tr('Mọi camera cùng phát, xếp vừa một màn hình.'), () => box(14, 14, 212, 122, '#000', 7) + [0, 1, 2, 3, 4, 5, 6, 7, 8].map(i => seen(18 + i % 3 * 69, 18 + Math.floor(i / 3) * 39, 66, i % 4 === 1 ? person(80, 82, 1.6) : '', { dark: i % 5 === 3 })).join('')],
      [tr('Bấm một hình để xem nét. Quay lại thì mọi camera phát tiếp.'), () => seen(14, 47, 66) + seen(14, 87, 66, person(80, 82, 1.6)) + tap(58, 112) + arrow(86, 75, 104, 75) + seen(110, 41, 116, person(80, 82, 1.3))],
    ] },
    { id: 'several', name: tr('Xem nhiều camera'), q: tr('Xem nhiều camera cùng lúc'), tip: tr('Chọn camera ở Thêm khung nhỏ để đặt tới 3 khung lên hình lớn. Bấm Cửa sổ nổi để xem 4 camera khi đang dùng ứng dụng khác.'), also: 'picture in picture pip hinh trong hinh cua so noi hai camera bon camera 2x2', plain: true, cover: 2, to: '#/cameras', open: tr('Mở Camera'), note: tr('Điện thoại đặt được 2 khung nhỏ. Cửa sổ nổi cần Chrome hoặc Edge trên máy tính, mỗi lần một cửa sổ, không có tiếng, và đóng theo khi bạn đóng Buddy Vision.'), shots: [
      [tr('Mở một camera, bấm Thêm khung nhỏ rồi chọn camera.'), () => page(tr('Cổng'), seen(32, 44, 84, person(72, 82, 1.1)) + words(32, 112, 84) + typed(122, 54, 92, tr('Thêm khung nhỏ')) + tap(198, 68))],
      [tr('Bấm khung nhỏ để đổi lên hình lớn, bấm dấu x để đóng.'), () => seen(24, 20, 192, person(40, 82, 1.2)) + [26, 58, 90].map((y, i) => box(161, y - 1.5, 51, 30, paper, 5) + seen(162.5, y, 48, i === 1 ? person(80, 82, 1.6) : '', { dark: i === 2 })).join('') + tap(188, 76)],
      [tr('Cửa sổ nổi luôn nằm trên ứng dụng khác, tới 4 camera.'), () => card(14, 12, 212, 126) + words(28, 28, 90) + words(28, 40, 150) + words(28, 52, 70) + words(28, 64, 54) + words(28, 76, 62) + box(100, 60, 118, 70, '#000', 6) + [[102, 62], [160, 62], [102, 96], [160, 96]].map(([x, y], i) => seen(x, y, 56, i % 3 ? '' : person(80, 82, 1.5), { dark: i === 2 })).join('')],
      [tr('Trong cửa sổ nổi, bấm một hình để mở camera đó trong app.'), () => box(24, 20, 192, 110, '#000', 7) + [[26, 22], [121, 22], [26, 77], [121, 77]].map(([x, y], i) => seen(x, y, 93, i === 1 ? person(80, 82, 1.5) : '', { dark: i === 2 })).join('') + tap(170, 52)],
      [tr('Bấm 2 × 2, 4 × 1 hoặc 1 × 4 ở góc dưới để đổi cách xếp.'), () => [[14, 24, 2, 2, 34, '2 × 2'], [92, 34, 4, 1, 22, '4 × 1'], [194, 12, 1, 4, 32, '1 × 4']].map(([x, y, cols, rows, w, s]) => { const down = w * 9 / 16; return box(x - 2, y - 2, cols * (w + 2) + 2, rows * (down + 2) + 2, '#000', 4) + [0, 1, 2, 3].map(i => seen(x + i % cols * (w + 2), y + Math.floor(i / cols) * (down + 2), w, '', { dark: i === 2 })).join('') + mid(x + cols * (w + 2) / 2 - 1, 118, s, { bold: true }); }).join('') + tap(140, 128)],
    ] },
    { id: 'replay', q: tr('Xem lại hình đã ghi'), tip: tr('Phát hình đã ghi trên thẻ nhớ của camera hoặc đầu ghi.'), also: 'playback the nho ban ghi', cover: 1, note: tr('Hình nằm trên thẻ nhớ hoặc đầu ghi. Máy chủ không giữ bản sao.'), to: '#/cameras', open: tr('Mở Camera'), shots: [
      [tr('Mở camera, bấm Xem lại.'), () => page(tr('Cổng'), seen(32, 44, 100, person(80, 82, 1.1)) + words(32, 112, 100) + words(32, 122, 60) + press(178, 64, tr('Xem lại'), { name: 'history', main: true, w: 76, tapped: true }))],
      [tr('Chọn ngày, rồi bấm vào thanh thời gian. Vạch vàng là lúc có sự kiện.'), () => seen(52, 10, 136, person(90, 82, 1.2)) + disc('play', 120, 48, 14, 'rgb(0 0 0 / .6)', '#fff') + card(14, 94, 212, 46) + track(26, 104, 188, .62) + text(26, 133, '00:00', { size: 8.5, fill: muted }) + text(214, 133, '24:00', { size: 8.5, fill: muted, at: 'end' }) + tap(143, 116)],
    ] },
    { id: 'rewind', q: tr('Rewind khác Xem lại thế nào'), tip: tr('Rewind tìm lúc một chỗ trên hình thay đổi, khi bạn chưa biết chuyện xảy ra lúc nào.'), also: 'checkpoint tim', plain: true, cover: 1, shots: [
      [tr('Xem lại: bạn đã biết lúc cần xem.'), () => seen(60, 14, 120) + card(14, 94, 212, 38) + track(26, 105, 188, .3) + tap(83, 116)],
      [tr('Rewind: khoanh chỗ cần tìm, như chậu cây.'), () => seen(24, 20, 192, pot(76, 80)) + frame(94, 80, 42, 44, '#ecc077', '5 4') + tap(134, 122)],
      [tr('Rewind tìm ra lúc chỗ đó đổi.'), () => seen(12, 26, 104, pot(80, 82)) + seen(124, 26, 104) + mid(64, 104, tr('Trước'), { bold: true }) + mid(176, 104, tr('Sau'), { bold: true }) + pill(120, 126, '14:32')],
    ] },
    { id: 'no-recordings', q: tr('Không có bản ghi'), tip: tr('Camera cần thẻ nhớ hoặc đầu ghi, và đang bật ghi hình.'), also: 'the nho sd dau ghi', note: tr('Một số camera không cho app khác đọc bản ghi.'), shots: [
      [tr('Gắn thẻ nhớ hoặc nối đầu ghi, rồi bật ghi hình trên camera.'), () => device(64, 62, 1.5) + `<path d="M50 96h24l8 8v26H50z" fill="${gold}"/><path d="M56 101v7M62 101v7M68 101v7" stroke="#1f2a40" stroke-width="2"/>` + arrow(66, 92, 66, 74) + mid(126, 80, tr('hoặc'), { fill: muted }) + disc('hard-drive', 184, 74, 26) + mid(184, 120, tr('Đầu ghi'), { bold: true })],
      [tr('Vào app hoặc trang của hãng, xem thẻ còn tốt không.'), () => page(tr('Trang của camera'), row(32, 48, 176, 'hard-drive', tr('Thẻ nhớ'), yes(196, 60, 7)) + row(32, 80, 176, 'radio', tr('Ghi hình'), flip(174, 84.5)))],
    ] },
    { id: 'map', name: tr('Bản đồ nhà'), q: tr('Đọc bản đồ nhà'), tip: tr('Vùng vàng là nơi camera vừa phát hiện. Kéo hoặc vuốt để xoay.'), also: '3d mo hinh', plain: true, note: tr('Bản đồ cho biết khu vực, không phải vị trí chính xác.'), shots: [
      [tr('Vùng vàng: camera vừa phát hiện ở đó.'), () => plan(`<path d="M38 88L120 48l40 20-82 40z" fill="${gold}" fill-opacity=".75"/>`) + disc('cctv', 44, 60, 11) + person(98, 84, .9)],
      [tr('Chấm vàng: có người đi từ camera này sang camera khác.'), () => plan('') + `<path d="M66 82L118 74L172 80" stroke="${gold}" stroke-width="5" stroke-linecap="round" stroke-dasharray="0 10" fill="none"/>` + disc('cctv', 52, 66, 11) + disc('cctv', 190, 66, 11) + person(178, 92, .9)],
      [tr('Kéo hoặc vuốt để xoay. Trên máy tính, giữ Ctrl và cuộn để phóng to.'), () => plan('') + `<path d="M62 124A74 20 0 0 0 178 124" fill="none" stroke="${blue}" stroke-width="3" stroke-linecap="round"/><path d="M170 122l9 1-2 9M70 122l-9 1 2 9" fill="none" stroke="${blue}" stroke-width="3" stroke-linecap="round" stroke-linejoin="round"/>` + tap(120, 80)],
    ] },
    { id: 'names', q: tr('Đặt tên cho người, xe, vật nuôi'), tip: tr('Đặt tên để sự kiện ghi rõ là ai, thay vì chỉ có người.'), also: 'doi ten nguoi quen', to: '#/known', open: tr('Mở Nhận diện'), note: tr('App nhận ra người theo quần áo trong ngày, những ngày sau chỉ gợi ý tên. Muốn nhận ra chắc hơn thì cho app nhớ khuôn mặt.'), shots: [
      [tr('Mở một sự kiện có ảnh, bấm Đặt tên.'), () => seen(20, 16, 150, person(90, 82, 1.4)) + frame(88, 28, 34, 70) + press(166, 122, tr('Đặt tên'), { main: true, name: 'tag', tapped: true })],
      [tr('Bật AI gợi ý, lần sau app đoán tên và chờ bạn xác nhận.'), () => seen(20, 16, 120, person(80, 82, 1.4)) + card(96, 74, 130, 62) + sign('sparkles', 112, 92, 13) + text(124, 95.5, tr('Có thể là Ba'), { bold: true }) + press(129, 118, tr('Đúng'), { main: true, w: 44 }) + press(188, 118, tr('Không phải'), { w: 66 })],
    ] },
    { id: 'people', name: tr('Nhận ra người'), q: tr('App tự nhận ra ai đang ở trước camera'), tip: tr('App gom ảnh của cùng một người. Bạn đặt tên một lần, lần sau app tự nhận ra.'), also: 'nhan dien nguoi khuon mat face human detection identity danh tinh nguoi la nguoi nha tre em dong y', to: '#/known', open: tr('Mở Nhận diện'), cover: 1, note: tr('App có thể nhầm, nên tên app đoán luôn chờ bạn xác nhận. Không thấy rõ mặt thì chỉ nhận ra theo quần áo trong ngày. Những ngày sau app chỉ gợi ý tên theo dáng và quần áo đã thấy, nên người mặc đồ mới có thể không được gợi ý. Gợi ý này không tắt cảnh báo và không chạy luồng nào. Khuôn mặt chỉ được nhớ khi người đó đồng ý, trẻ em thì bố mẹ đồng ý. Đừng dùng để mở cửa hay thay người trông trẻ.'), shots: [
      [tr('Camera thấy chuyển động, máy chủ tự tìm người trong ảnh. Camera không cần có tính năng này.'), () => seen(20, 16, 200, person(62, 82, 1.4) + person(112, 80, 1.2, '#9b5f4a') + frame(48, 42, 28, 42) + frame(100, 46, 24, 36))],
      [tr('Ở Nhận diện, bấm Đặt tên cho người chưa rõ là ai.'), () => page(tr('Camera vừa thấy ai'), box(32, 44, 40, 58, soft, 6) + person(52, 96, 1.6) + text(82, 60, tr('Chưa rõ là ai'), { bold: true }) + text(82, 76, tr('4 lần, Cổng'), { fill: muted, size: 9 }) + press(112, 104, tr('Đặt tên'), { main: true, name: 'tag', tapped: true }))],
      [tr('Muốn nhận ra cả những ngày sau, bấm Khuôn mặt, đánh dấu đồng ý rồi chụp 3 ảnh.'), () => [0, 1, 2].map(i => card(16 + i * 72, 34, 64, 74) + sign('scan-face', 48 + i * 72, 68, 34, blue) + yes(48 + i * 72, 98, 6)).join('')],
      [tr('Camera đã thấy rõ mặt thì không cần chụp. Bấm Nhớ khuôn mặt, xem lại ảnh rồi đánh dấu đồng ý.'), () => [0, 1, 2].map(i => box(22 + i * 68, 26, 60, 62, soft, 6) + person(52 + i * 68, 82, 1.5, i === 2 ? '#9b5f4a' : undefined) + (i < 2 ? yes(74 + i * 68, 34, 6) : '')).join('') + press(120, 112, tr('Nhớ từ ảnh này'), { main: true, name: 'check', tapped: true })],
      [tr('App đoán đúng thì bấm Đúng. Sai thì bấm Không phải.'), () => card(30, 26, 180, 98) + sign('scan-face', 58, 58, 32) + text(84, 55, tr('Có thể là Ba'), { bold: true }) + text(84, 70, tr('nhận ra khuôn mặt'), { fill: muted, size: 9 }) + press(82, 102, tr('Đúng'), { main: true, w: 50, tapped: true }) + press(158, 102, tr('Không phải'), { w: 74 })],
      [tr('Dùng tên trong Tự động hoá: khi nhận ra ai, khi có người chưa quen, hoặc khi không thấy ai ở nhà.'), () => [['user-x', tr('Người chưa quen')], ['users', tr('Không thấy ai ở nhà')], ['bell', tr('Gửi cảnh báo')]].map(([name, words], i) => row(40, 20 + i * 40, 160, name, words) + (i < 2 ? arrow(120, 46 + i * 40, 120, 58 + i * 40) : '')).join('')],
    ] },
    { id: 'strangers', name: tr('Người lạ ban đêm'), q: tr('Báo khi có người lạ trong nhà hoặc quanh nhà lúc đêm'), tip: tr('Vào Cài đặt, Tự động hoá, nhóm Gia đình, rồi bấm Dùng mẫu này. Đổi được giờ và số phút.'), also: 'nguoi la dem trom dot nhap lang vang quanh quan rinh stranger night burglar loitering intruder', ...settings('automations', tr('Tự động hoá'), 'admin'), note: tr('Ban đêm hình tối, app có thể không nhìn ra người nhà và vẫn báo. Người nhà nên nhớ khuôn mặt, hoặc được đặt tên từ ảnh đêm đó. App chỉ canh camera đang bật tìm người và không che riêng tư. Ngoài trời, người ở quá xa hoặc quá tối thì app có thể không đếm được thời gian. Đây không phải hệ thống báo trộm.'), shots: [
      [tr('Trong nhà: thấy ai không phải người nhà từ 0 giờ đến 6 giờ là báo ngay.'), () => card(20, 22, 92, 106) + person(66, 106, 2.4, '#5b6375') + frame(44, 48, 44, 62) + pill(66, 36, '02:14') + arrow(118, 75, 138, 75) + phone(150, 18, 66, 114, disc('bell', 183, 58, 14, gold, '#1f2a40') + mid(183, 92, tr('Có người lạ'), { bold: true, size: 9 }))],
      [tr('Ngoài trời: người lạ quanh quẩn từ 20 phút mới báo. Người đi ngang qua thì không.'), () => seen(20, 16, 200, person(92, 84, 1.3, '#5b6375') + frame(78, 48, 28, 40) + step('M60 86Q92 76 124 86', '#ecc077'), { dark: true }) + pill(135, 34, tr('20 phút'))],
      [tr('Chọn một trong hai mẫu ở nhóm Gia đình, rồi Lưu và bật.'), () => page(tr('Mẫu làm sẵn'), row(32, 42, 176, 'house', tr('Trong nhà ban đêm')) + row(32, 70, 176, 'cctv', tr('Ngoài nhà ban đêm')) + press(120, 114, tr('Dùng mẫu'), { main: true, name: 'plus', tapped: true }))],
      [tr('Là người nhà thì đặt tên ở Nhận diện, để đêm đó app nhớ.'), () => page(tr('Camera vừa thấy ai'), box(32, 44, 40, 58, soft, 6) + person(52, 96, 1.6, '#5b6375') + text(82, 60, tr('Chưa rõ là ai'), { bold: true }) + text(82, 76, '02:14', { fill: muted, size: 9 }) + press(112, 104, tr('Đặt tên'), { main: true, name: 'tag', tapped: true }))],
    ] },
    { id: 'learning', name: tr('Tự học'), q: tr('App nhận ra người nhà chính xác dần'), tip: tr('Mỗi lần bạn bấm Đúng hoặc Không phải, app học thêm. Không cần làm gì khác.'), also: 'tu hoc hoc dan do chinh xac ai learning accuracy engine thong minh', to: '#/known', open: tr('Mở Nhận diện'), cover: 3, note: tr('App chỉ học khuôn mặt của người đã đồng ý. Ảnh và đặc điểm của người chưa đặt tên bị xoá sau 3 ngày. Số % chỉ hiện khi có ít nhất 10 lần trả lời. Tỉ lệ đoán đúng chỉ tính những lần bạn trả lời, nên có tuần tăng, có tuần giảm. Anh chị em giống nhau thì app có lúc chưa chắc và hỏi lại. Camera xa, tối hoặc không thấy mặt thì học thêm cũng khó đúng.'), shots: [
      [tr('App đoán tên. Bấm Đúng thì app nhớ thêm khuôn mặt ở góc đó, ánh sáng đó. Đặt tên ở danh sách sự kiện cũng vậy.'), () => card(30, 26, 180, 98) + sign('scan-face', 58, 58, 32) + text(84, 62, tr('Có thể là Ba'), { bold: true }) + press(82, 102, tr('Đúng'), { main: true, w: 50, tapped: true }) + press(158, 102, tr('Không phải'), { w: 74 })],
      [tr('Bấm Không phải thì app quên điều vừa học sai.'), () => card(30, 26, 180, 98) + sign('scan-face', 58, 58, 32, muted) + text(84, 62, tr('Có thể là Ba'), { bold: true, fill: muted }) + press(82, 102, tr('Đúng'), { w: 50 }) + press(158, 102, tr('Không phải'), { main: true, w: 74, tapped: true })],
      [tr('Khi nhận ra rất chắc, app tự nhớ thêm, nhiều nhất 2 ảnh mỗi ngày cho một người.'), () => [0, 1, 2].map(i => card(16 + i * 72, 34, 64, 74) + sign('scan-face', 48 + i * 72, 66, 32, blue) + (i ? sign('sparkles', 48 + i * 72, 97, 13, gold) : yes(48, 97, 6))).join('')],
      [tr('Số % cạnh tên là app hay đúng bao nhiêu với lần đoán như vậy. Cột bên dưới là tỉ lệ từng tuần.'), () => [[46, '70%'], [62, '82%'], [76, '91%']].map(([t, s], i) => box(48 + i * 52, 118 - t, 36, t, i === 2 ? blue : muted, 5) + text(66 + i * 52, 111 - t, s, { bold: i === 2, at: 'middle' })).join('')],
    ] },
    { id: 'me', name: tr('Tôi'), q: tr('App không cảnh báo khi chỉ có tôi'), tip: tr('Đánh dấu tên của bạn là Tôi. App nhận ra chắc chắn chỉ có bạn thì không báo.'), also: 'toi admin quan tri vien loai tru bo qua canh bao nham myself exclude', to: '#/known', open: tr('Mở Nhận diện'), role: 'admin', cover: 2, note: tr('App chưa chắc, hoặc có người khác đi cùng, thì vẫn cảnh báo. An toàn cho bé không thay đổi. Cảnh báo có người tới chậm hơn vài giây. Lời nhắc có bật đèn thì đèn vẫn sáng khi bạn về.'), shots: [
      [tr('Ở Nhận diện, bấm Khác cạnh tên của bạn, rồi bấm Đây là tôi.'), () => page(tr('Nhận diện'), row(32, 48, 176, 'user', 'Ba') + press(120, 104, tr('Đây là tôi'), { main: true, name: 'user-check', tapped: true }))],
      [tr('Chụp 3 ảnh khuôn mặt để app nhận ra bạn chắc chắn.'), () => [0, 1, 2].map(i => card(16 + i * 72, 34, 64, 74) + sign('scan-face', 48 + i * 72, 68, 34, blue) + yes(48 + i * 72, 98, 6)).join('')],
      [tr('Chỉ có bạn thì app không báo. Có thêm người khác thì vẫn báo.'), () => [[16, 1], [126, 2]].map(([x, n]) => card(x, 28, 98, 94) + person(x + (n > 1 ? 34 : 49), 82, 1.2) + (n > 1 ? person(x + 64, 82, 1.2, '#9b5f4a') : '') + sign(n > 1 ? 'bell' : 'bell-off', x + 49, 104, 20, n > 1 ? gold : muted)).join('')],
      [tr('Trong Tự động hoá, mỗi luồng tự chọn bỏ qua Tôi hay vẫn chạy.'), () => page(tr('Khi chỉ có Tôi'), row(32, 50, 176, 'bell-off', tr('Bỏ qua, không chạy'), yes(192, 62, 6)) + row(32, 84, 176, 'play', tr('Vẫn chạy')))],
    ] },
  ]],
  [tr('Giám sát'), 'activity', [
    { id: 'manage', name: tr('Quản trị'), q: tr('Quản lý Hub và các Spoke'), tip: tr('Hub là máy chủ này. Spoke là thiết bị nhỏ ở nơi khác. Đường xanh là nối tốt, đường đứt là mất kết nối.'), also: 'management hub spoke ha tang so do mang suc khoe health zero touch cap nhat tu xa van phong nha xuong', cover: 0, to: '#/manage', open: tr('Mở Quản trị'), role: 'admin', note: tr('Spoke cài trên Windows chưa báo được bộ nhớ, ổ đĩa và nhiệt độ. Cập nhật hệ điều hành làm camera ở đó ngắt vài phút, và không thay phần khởi động có sẵn trong Raspberry Pi.'), shots: [
      [tr('Sơ đồ cho thấy nơi nào ổn, nơi nào cần xem.'), () => card(84, 14, 72, 38) + sign('server', 100, 33, 16) + text(114, 36.5, 'Hub', { bold: true }) + step('M120 52V68M44 86V68H196V86', 'var(--ok)', '0') + step('M120 68V86', bad, '5 5') + [[44, tr('Nhà')], [120, tr('Kho')], [196, tr('Xưởng')]].map(([x, s], i) => card(x - 32, 86, 64, 44) + sign('router', x, 100, 15) + mid(x, 122, s, { bold: true }) + (i === 1 ? no(x + 28, 88, 7) : yes(x + 28, 88, 7))).join('')],
      [tr('Bấm một ô để xem sức khoẻ máy, biểu đồ và cảm biến ở đó.'), () => page(tr('Kho'), [[tr('Bộ xử lý'), '12%'], [tr('Bộ nhớ'), '38%'], [tr('Nhiệt độ'), '51 °C']].map(([a, b], i) => text(32 + i * 62, 54, a, { size: 9, fill: muted }) + text(32 + i * 62, 68, b, { bold: true })).join('') + `<path d="M32 112L56 100L80 106L104 88L128 96L152 92L176 102L208 94" fill="none" stroke="${blue}" stroke-width="2.5" stroke-linejoin="round"/>`)],
      [tr('Bản mới tới một nơi trước. Nơi đó chạy ổn thì các nơi khác mới theo.'), () => [44, 120, 196].map((x, i) => card(x - 32, 44, 64, 56) + sign('router', x, 64, 20) + (i ? sign('history', x, 88, 13, muted) : yes(x, 88, 7))).join('') + arrow(78, 72, 86, 72) + arrow(154, 72, 162, 72)],
      [tr('Hệ điều hành mới được chạy thử. Không ổn thì Spoke tự quay lại bản cũ.'), () => card(16, 44, 88, 62) + sign('router', 60, 64, 20) + mid(60, 94, tr('Bản cũ'), { bold: true }) + yes(102, 46, 8) + card(136, 44, 88, 62) + sign('refresh-cw', 180, 64, 20) + mid(180, 94, tr('Bản mới'), { bold: true }) + no(222, 46, 8) + arrow(108, 66, 132, 66) + arrow(132, 86, 108, 86, blue)],
      [tr('Quy tắc và cảm biến được gửi tới từng Spoke, nên mất mạng nó vẫn tự làm việc.'), () => card(16, 48, 72, 54) + sign('server', 52, 68, 20) + mid(52, 94, 'Hub', { bold: true }) + arrow(94, 75, 142, 75, muted) + no(118, 75, 9) + card(150, 40, 74, 70) + sign('router', 187, 60, 20) + sign('shield-check', 172, 88, 15) + sign('activity', 202, 88, 15) + yes(222, 42, 8)],
    ] },
    { id: 'sensors', name: tr('Cảm biến'), q: tr('Theo dõi thiết bị và nhiệt độ ở mỗi nơi'), tip: tr('Hub và Spoke tự hỏi thiết bị trong mạng của mình mỗi 30 giây, và chỉ báo về khi có thay đổi.'), also: 'sensor kho lanh may in shelly tasmota nha thong minh van phong nha xuong nhiet do', cover: 1, to: '#/manage', open: tr('Mở Quản trị'), role: 'admin', note: tr('Đọc được số đo từ thiết bị trả lời JSON qua HTTP, như Shelly và Tasmota. Zigbee, Modbus và cảm biến cần mật khẩu thì chưa.'), shots: [
      [tr('Bấm Thêm cảm biến, chọn thiết bị app tìm thấy.'), () => page(tr('Thêm cảm biến'), row(32, 44, 176, 'plug', tr('Máy in'), '') + row(32, 73, 176, 'activity', 'Shelly', yes(196, 85, 7)) + tap(150, 92))],
      [tr('Theo dõi máy còn hoạt động không, hoặc một số đo như nhiệt độ.'), () => card(14, 34, 100, 82) + sign('plug', 64, 60, 26) + mid(64, 98, tr('Còn hoạt động'), { bold: true }) + card(126, 34, 100, 82) + mid(176, 68, '4 °C', { bold: true, size: 18, fill: blue }) + mid(176, 98, tr('Kho lạnh'), { bold: true })],
      [tr('Vượt mức bạn đặt hoặc thiết bị im lặng thì quản trị viên nhận thông báo.'), () => phone(82, 10, 76, 130, box(90, 40, 60, 46, soft, 8) + sign('bell', 102, 53, 12) + text(111, 56, tr('Kho lạnh'), { bold: true, size: 6.5 }) + text(96, 74, '9 °C', { bold: true, size: 11, fill: bad }))],
    ] },
    { id: 'monitor', name: tr('Giám sát'), q: tr('Camera có chạy ổn định không'), tip: tr('Camera nào hay mất kết nối, trả lời chậm hay gửi nhiều dữ liệu.'), also: 'bang thong luu luong snmp netflow', to: '#/monitor', open: tr('Mở Giám sát'), role: 'admin', note: tr('Số liệu giữ 7 ngày. Nhiều camera gia đình không có SNMP.'), shots: [
      [tr('Khoảng 30 giây một lần, máy chủ đo từng camera.'), () => page(tr('Giám sát'), text(32, 56, tr('Cổng')) + box(92, 48, 116, 10, blue, 3) + text(32, 76, tr('Sân')) + box(92, 68, 116, 10, blue, 3) + box(150, 68, 14, 10, bad, 1) + `<path d="M32 118l18-10 16 6 20-16 20 10 20-18 22 12 20-8 20 6 20-10" fill="none" stroke="${blue}" stroke-width="2.5" stroke-linejoin="round"/>`)],
      [tr('Muốn thấy tổng lưu lượng: bật SNMP trên camera, rồi bấm Thiết lập SNMP.'), () => page(tr('Trang của camera'), row(32, 46, 176, 'activity', 'SNMP 3', flip(174, 50.5)) + press(120, 104, tr('Thiết lập SNMP'), { main: true, tapped: true }))],
      [tr('Nhà dùng UniFi: kết nối ở Cài đặt, Router để thấy lưu lượng mọi camera.'), () => disc('router', 120, 74, 26) + [[40, 34], [40, 114], [200, 34], [200, 114]].map(([x, y]) => device(x, y, .8) + arrow(x + (x < 120 ? 24 : -26), y + (y < 74 ? 4 : -8), 120 + (x < 120 ? -30 : 30), 74 + (y < 74 ? -12 : 12))).join('')],
    ] },
    { id: 'unifi', name: tr('Kết nối UniFi'), q: tr('UniFi không kết nối được'), tip: tr('Nối UniFi bằng tài khoản chỉ xem, để biết lưu lượng của từng camera.'), also: 'router ubiquiti', ...settings('router', 'Router', 'admin'), note: tr('Thiếu camera trong danh sách? Có thể nó cắm vào switch không phải của UniFi.'), shots: [
      [tr('Nhập địa chỉ trang UniFi trong mạng nhà, ví dụ 192.168.0.1.'), () => page(tr('Kết nối UniFi'), typed(32, 46, 176, '192.168.0.1') + disc('router', 80, 104, 18) + arrow(106, 104, 138, 104) + home(162, 104, 15))],
      [tr('Tạo trong UniFi một admin riêng chỉ xem, bật Restrict to Local Access Only, không bật xác thực hai lớp.'), () => page('UniFi admin', row(32, 44, 176, 'lock', 'Local Access Only', flip(174, 48.5)) + row(32, 73, 176, 'eye', 'View Only', yes(196, 85, 7)) + row(32, 102, 176, 'smartphone', '2FA', flip(174, 106.5, false)))],
      [tr('Nhập sai nhiều lần thì UniFi khoá tạm. Chờ 15 phút, rồi bấm Kiểm tra lại.'), () => sign('clock', 70, 72, 64, 'var(--gold)') + mid(70, 126, tr('15 phút'), { bold: true, size: 12 }) + press(168, 72, tr('Kiểm tra lại'), { main: true, name: 'refresh-cw', tapped: true })],
    ] },
    { id: 'abroad', q: tr('Camera gửi dữ liệu tới nước nào'), tip: tr('Router báo cho máy chủ biết mỗi camera nói chuyện với nước nào.'), also: 'netflow ipfix sflow nuoc ngoai trung quoc ip', ...settings('router', 'Router', 'admin'), cover: 1, note: tr('Gửi ra nước ngoài chưa chắc có hại: nhiều hãng đặt máy chủ xem từ xa ở nước khác.'), shots: [
      [tr('Ở Cài đặt, Router, bật nhận dữ liệu rồi làm theo các bước cho hãng router của bạn.'), () => disc('router', 66, 66, 26) + arrow(100, 66, 146, 66) + home(178, 66, 24) + mid(66, 116, 'Router', { bold: true }) + mid(178, 116, tr('Máy chủ'), { bold: true })],
      [tr('Vài phút sau, mỗi camera hiện các nước nó gửi tới.'), () => device(46, 78, 1.1) + sign('globe', 164, 75, 96, `color-mix(in oklab, ${blue} 35%, ${paper})`, paper) + step('M72 70Q110 24 148 54', gold) + step('M72 74Q120 100 178 92', gold) + pill(148, 50, 'VN', blue, onBlue) + pill(182, 94, 'SG', blue, onBlue)],
      [tr('Chưa thấy gì? Xem lại địa chỉ nhận và cổng trong router, rồi tường lửa của máy chủ.'), () => disc('router', 40, 75, 20) + arrow(68, 75, 100, 75, bad) + [0, 1, 2, 3].map(r => [0, 1].map(c => box(108 + c * 17 - (r % 2) * 5, 38 + r * 19, 15, 17, '#b5653f', 2)).join('')).join('') + no(124, 75, 11) + home(196, 75, 20)],
    ] },
  ]],
  [tr('Thông báo'), 'bell', [
    { id: 'no-notifications', name: tr('Thông báo'), q: tr('Không nhận được thông báo'), tip: tr('Mỗi điện thoại hoặc trình duyệt cần bật riêng.'), also: 'canh bao chuong im lang', ...settings('notifications', tr('Thông báo')), shots: [
      [tr('Mở Cài đặt, Thông báo rồi bật trên từng thiết bị.'), () => page(tr('Thông báo'), row(32, 52, 176, 'bell', tr('Báo cho tôi'), flip(178, 56.5)) + tap(204, 70) + sign('smartphone', 84, 106, 26, muted) + sign('laptop', 140, 106, 30, muted))],
      [tr('Xem máy có chặn thông báo hoặc đang ở chế độ không làm phiền không.'), () => phone(84, 8, 72, 134, disc('moon', 120, 58, 18, '#4a4f9c', '#fff') + mid(120, 94, '22:10', { bold: true, size: 13 }) + words(102, 108, 36)) + no(156, 26, 11)],
      [tr('Trên iPhone: bấm Chia sẻ, chọn Thêm vào MH chính, rồi mở từ biểu tượng mới.'), () => phone(28, 8, 72, 134, words(42, 34, 44) + words(42, 46, 30) + disc('share', 64, 112, 14)) + arrow(108, 76, 134, 76) + phone(142, 8, 72, 134, [0, 1, 2, 3].map(i => box(154 + (i % 2) * 26, 32 + (i >> 1) * 28, 20, 20, i === 2 ? blue : soft, 6)).join('') + sign('house', 164, 70, 13, onBlue))],
    ] },
    { id: 'reminders', q: tr('Nhắc cửa, đèn và giao hàng'), tip: tr('Nhắc cả nhà khi cửa mở quá lâu, đèn còn sáng hoặc có người giao hàng.'), also: 'cong cua cuon', ...settings('reminders', tr('Lời nhắc')), cover: 1, shots: [
      [tr('Quản trị viên chọn camera nhìn rõ cửa hoặc đèn, rồi đặt thời gian.'), () => page(tr('Lời nhắc'), row(32, 44, 176, 'door-open', tr('Cổng'), text(200, 59.5, tr('10 phút'), { at: 'end', size: 9.5, bold: true })) + row(32, 74, 176, 'lightbulb', tr('Đèn sân'), text(200, 89.5, tr('30 phút'), { at: 'end', size: 9.5, bold: true })) + row(32, 104, 176, 'package', tr('Giao hàng')))],
      [tr('Có việc thì điện thoại cả nhà cùng báo.'), () => [30, 94, 158].map((x, i) => phone(x, 24, 54, 104, box(x + 7, 44, 40, 34, `color-mix(in oklab, ${gold} 35%, ${paper})`, 6) + sign(['door-open', 'door-open', 'door-open'][i], x + 17, 61, 12) + words(x + 27, 54, 15, ink) + words(x + 27, 63, 12))).join('') + dot(148, 28, 8, bad) + dot(84, 28, 8, bad) + dot(212, 28, 8, bad)],
      [tr('Ai bấm Để tôi lo thì cả nhà biết đã có người lo.'), () => card(24, 26, 192, 98) + sign('door-open', 44, 48, 18, 'var(--gold)') + text(60, 52, tr('Cổng mở hơn 10 phút'), { bold: true, size: 11 }) + press(120, 92, tr('Để tôi lo'), { main: true, name: 'hand', tapped: true })],
    ] },
    { id: 'channels', q: tr('Gửi cảnh báo vào email, Teams, Discord'), tip: tr('Gửi thêm cảnh báo của nhà tới email, Teams hoặc Discord.'), also: 'webhook', ...settings('channels', tr('Kênh cảnh báo'), 'admin'), note: tr('Ai đọc được kênh sẽ thấy cảnh báo của mọi camera. Hãy chọn kênh riêng của nhà.'), shots: [
      [tr('Quản trị viên nhập nơi nhận.'), () => home(46, 75, 22) + [['mail', 'Email', 28], ['users', 'Teams', 75], ['message-circle', 'Discord', 122]].map(([n, s, y]) => arrow(76, 75 + (y - 75) / 4, 122, y) + card(130, y - 17, 94, 34, 9) + sign(n, 148, y, 15) + text(164, y + 3.5, s, { bold: true })).join('')],
      [tr('Bấm Gửi thử, rồi mở kênh xem tin đã tới chưa.'), () => page('Discord', box(32, 46, 176, 32, soft, 8) + disc('bell', 48, 62, 9) + words(64, 55, 100, ink) + words(64, 66, 70, muted) + press(120, 108, tr('Gửi thử'), { main: true, name: 'send', tapped: true }))],
    ] },
    { id: 'mailbox', q: tr('Thiết lập hộp thư gửi'), tip: tr('Địa chỉ máy chủ dùng để gửi cảnh báo và mã đăng nhập, khác với nơi nhận.'), also: 'smtp gmail icloud yahoo zoho mat khau ung dung', ...settings('channels', tr('Kênh cảnh báo'), 'admin'), note: tr('Gmail, iCloud và Yahoo không nhận mật khẩu thường ngày, Zoho cũng vậy khi bật xác minh 2 bước. Chưa thấy thư thì xem mục thư rác.'), shots: [
      [tr('Chọn dịch vụ thư, nhập địa chỉ email đầy đủ và mật khẩu ứng dụng.'), () => page(tr('Hộp thư gửi'), typed(32, 44, 176, 'nha@example.com') + typed(32, 70, 176, '•••• •••• •••• ••••') + sign('key-round', 196, 80, 12, 'var(--gold)') + text(32, 106, tr('Mật khẩu ứng dụng'), { size: 9.5, fill: muted }))],
      [tr('Máy chủ gửi một thư thử, và chỉ lưu khi thư đi được.'), () => home(50, 75, 22) + arrow(80, 75, 138, 75) + card(148, 48, 72, 54, 8) + `<path d="M150 52l34 26 34-26" fill="none" stroke="${blue}" stroke-width="2.5"/>` + yes(220, 48, 11)],
    ] },
  ]],
  [tr('Tự động hoá'), 'workflow', [
    { id: 'automations', name: tr('Tự động hoá'), q: tr('Tự tạo luồng Khi, Nếu, Thì'), tip: tr('Nằm ở Cài đặt, mục Tự động hoá. Chọn một mẫu hoặc tả bằng lời, thử rồi mới bật.'), also: 'automation flow kich ban quy tac cafe cua hang kho truong hoc webhook luong mau', ...settings('automations', tr('Tự động hoá'), 'admin'), cover: 1, note: tr('Luồng không bao giờ mở khoá cửa, và chỉ nhận khuôn mặt của người đã đồng ý. Camera có thể nhầm, nên đừng để luồng thay người trông trẻ hay chuông báo cháy.'), shots: [
      [tr('Chọn một luồng mẫu. An toàn cho bé nằm đầu danh sách.'), () => page(tr('Mẫu làm sẵn'), row(32, 44, 176, 'baby', tr('An toàn cho bé'), tap(190, 58)) + row(32, 74, 176, 'coffee', tr('Quán cà phê')) + row(32, 104, 176, 'store', tr('Cửa hàng')))],
      [tr('Bấm Camera làm được gì để biết khu vực nào dùng được, camera nào cần bật thêm.'), () => page(tr('Camera làm được gì'), row(32, 40, 176, 'cctv', tr('Cổng'), yes(192, 52, 6)) + row(32, 70, 176, 'cctv', tr('Bếp'), pill(172, 82, tr('Cần bật'))) + row(32, 100, 176, 'map-pin', tr('Sân sau')) + text(200, 115.5, tr('Chưa rõ'), { at: 'end', fill: muted, size: 9 }))],
      [tr('Ghép ba phần: Khi có việc gì, Nếu đúng điều kiện, Thì làm gì.'), () => [['cctv', tr('Khi'), tr('Thấy người')], ['clock', tr('Nếu'), '22:00 – 06:00'], ['bell', tr('Thì'), tr('Báo cả nhà')]].map(([n, a, b], i) => card(10 + i * 78, 34, 64, 82) + text(18 + i * 78, 50, a, { bold: true, fill: blue }) + disc(n, 42 + i * 78, 74, 14, i === 2 ? gold : blue, i === 2 ? '#1f2a40' : onBlue) + mid(42 + i * 78, 106, b, { size: 8.5 }) + (i < 2 ? arrow(76 + i * 78, 75, 86 + i * 78, 75) : '')).join('')],
      [tr('Hoặc viết một câu rồi bấm Dựng luồng. AI ghép giúp, bạn xem lại rồi mới lưu.'), () => page(tr('Viết bằng lời'), box(32, 44, 176, 40, soft, 7) + text(40, 60, tr('Sau 22 giờ có người ở sân')) + text(40, 75, tr('thì bật đèn sân')) + press(120, 110, tr('Dựng luồng'), { main: true, name: 'sparkles', tapped: true }))],
      [tr('Bấm Chạy thử để biết 7 ngày qua luồng sẽ chạy mấy lần. Không ai bị báo.'), () => page(tr('Chạy thử trên 7 ngày qua'), [16, 34, 10, 26, 44, 20, 30].map((hh, i) => box(38 + i * 24, 104 - hh, 16, hh, i === 4 ? gold : blue, 3)).join('') + box(32, 104, 176, 1.5, line, 0) + mid(120, 122, tr('Sẽ chạy 12 lần'), { bold: true }))],
      [tr('Bật luồng. Gạt Hiện ở menu chính nếu muốn mở nhanh hằng ngày.'), () => page(tr('Tự động hoá'), row(32, 46, 176, 'lightbulb', tr('Đèn sân'), flip(176, 50.5)) + tap(200, 64) + text(32, 95.5, tr('Hiện ở menu chính')) + flip(176, 84) + yes(39, 114, 6) + text(52, 117.5, tr('Đã bật đèn')) + text(202, 117.5, '22:14', { at: 'end', fill: muted, size: 9 }))],
    ] },
    { id: 'gadgets', name: tr('Thiết bị thông minh'), q: tr('Tự bật đèn, còi khi có người'), tip: tr('Camera thấy người thì đèn hoặc còi tự bật, ở cùng nhà hay nhà khác. Khoá cửa không bao giờ tự mở.'), also: 'nha thong minh relay ngo ra tu dong', ...settings('gadgets', tr('Thiết bị thông minh'), 'admin'), note: tr('Camera không báo lại đèn có sáng thật không. App ghi lệnh bật tắt gần nhất nó đã gửi.'), shots: [
      [tr('Bấm Tìm thiết bị, rồi chọn đây là đèn, còi hay khoá.'), () => page(tr('Thiết bị thông minh'), row(32, 46, 176, 'lightbulb', tr('Đèn sân')) + press(120, 106, tr('Tìm thiết bị'), { main: true, name: 'search', tapped: true }))],
      [tr('Mở một lời nhắc, chọn thiết bị ở ô Bật thêm.'), () => page(tr('Sửa lời nhắc'), text(32, 54, tr('Bật thêm'), { bold: true }) + typed(32, 60, 176, tr('Đèn sân')) + press(120, 112, tr('Lưu'), { main: true, w: 70 }))],
      [tr('Camera thấy người, đèn bật rồi tự tắt.'), () => seen(14, 44, 104, person(90, 82, 1.4), { dark: true }) + arrow(126, 74, 156, 74) + disc('lightbulb', 190, 74, 26, gold, '#1f2a40')],
    ] },
    { id: 'rules', name: tr('Quy tắc'), q: tr('Đặt quy tắc cho nhiều nhà'), tip: tr('Đặt một lần cho mọi nhà từ xa. Nhà nào cần khác thì đặt riêng.'), also: 'hub spoke nha tu xa chi nhanh cua hang', ...settings('rules', tr('Quy tắc'), 'admin'), shots: [
      [tr('Quy tắc chung áp cho mọi nhà, kể cả nhà thêm sau.'), () => disc('shield-check', 120, 36, 18) + arrow(106, 54, 60, 86) + arrow(120, 58, 120, 86) + arrow(134, 54, 180, 86) + home(54, 108) + home(120, 108) + home(186, 108)],
      [tr('Mở tên một nhà để đặt riêng cho nhà đó.'), () => page(tr('Từng nhà'), row(32, 46, 176, 'house', tr('Nhà chính')) + row(32, 78, 176, 'house', tr('Nhà ba mẹ'), pill(184, 90, tr('Riêng'))))],
      [tr('Cả nhà mất kết nối thì gia đình nhận một thông báo, không phải mỗi camera một cái.'), () => home(56, 74, 22) + no(76, 54, 10) + arrow(88, 74, 138, 74) + disc('bell', 176, 74, 24, gold, '#1f2a40')],
    ] },
    { id: 'children', name: tr('An toàn cho bé'), q: tr('An toàn cho bé báo những gì'), tip: tr('App báo khi bé tới khu vực cần tránh, đi cùng người lạ, rời phòng trong giờ ngủ hoặc lâu không thấy. Không thay người trông bé.'), also: 'tre em con nho child safety nguoi la ra ngoai cua di lac', ...settings('children', tr('An toàn cho bé'), 'admin'), cover: 2, note: tr('Camera có góc khuất và AI có thể nhầm. Không thấy bé thì app nói không biết, không nói là an toàn.'), shots: [
      [tr('Quản trị viên bấm Thêm bé, tả bé vài chữ. Phần này không so khuôn mặt.'), () => page(tr('Thêm bé'), typed(32, 44, 176, tr('Bi')) + typed(32, 70, 176, tr('3 tuổi, cao ngang bàn ăn')) + press(120, 114, tr('Bắt đầu theo dõi'), { main: true, tapped: true }))],
      [tr('Chọn camera, và nơi nào là khu vực cần tránh.'), () => page(tr('Camera'), row(32, 44, 176, 'cctv', tr('Phòng khách'), pill(176, 56, tr('Theo dõi'), soft)) + row(32, 74, 176, 'fence', tr('Cổng'), pill(176, 86, tr('Cần tránh'))) + row(32, 104, 176, 'fence', tr('Cầu thang'), pill(176, 116, tr('Cần tránh'))))],
      [tr('Bé tới khu vực cần tránh một mình: cả nhà nhận thông báo.'), () => seen(14, 34, 132, person(100, 82, .95, '#cc9942')) + frame(84, 77, 26, 28) + arrow(152, 71, 172, 71) + phone(178, 24, 50, 100, disc('bell', 203, 62, 14, gold, '#1f2a40') + words(188, 86, 30, ink) + words(188, 96, 20))],
      [tr('Người app chưa nhận ra bế, dắt hoặc ở cạnh bé: app báo ngay.'), () => seen(14, 34, 132, person(92, 84, 1.7, '#5b6375') + person(110, 84, .95, '#cc9942')) + disc('user-x', 186, 70, 26, bad, paper)],
      [tr('Bật báo giờ ngủ: bé ra khỏi phòng trong giờ đó thì app báo.'), () => seen(14, 34, 132, person(100, 82, .95, '#cc9942'), { dark: true }) + disc('moon', 186, 58, 22, '#4a4f9c', '#fff') + mid(186, 100, '21:00 – 06:00', { bold: true })],
      [tr('Bật báo lâu không thấy: quá thời gian đó mà chưa camera nào thấy bé thì app nhắc.'), () => [40, 120, 200].map(x => device(x, 46, .9)).join('') + disc('eye-off', 120, 92, 18, soft, muted) + pill(120, 128, tr('60 phút'))],
    ] },
    { id: 'child-people', name: tr('Người quen của bé'), q: tr('Chỉ cho app ai là người nhà'), tip: tr('App nhận người theo quần áo trong ngày. Mỗi ngày bấm tên một lần khi họ ở cạnh bé.'), also: 'an toan cho be nguoi la ba me ong ba giup viec', to: '#/children', open: tr('Mở An toàn cho bé'), note: tr('Bấm tên rồi thì cảnh báo người lạ của lần đó tự tắt. Sang ngày mới, app cần nhìn lại quần áo mới.'), shots: [
      [tr('Ở An toàn cho bé, mở lần thấy có người ở cạnh.'), () => page(tr('Hành trình hôm nay'), [[tr('Phòng khách'), '10:02'], [tr('Cầu thang'), '09:40']].map(([s, t], i) => box(32, 44 + i * 40, 176, 34, soft, 8) + seen(37, 48 + i * 40, 46, person(80, 84, 1.7) + person(100, 84, 1, '#cc9942')) + text(92, 64.5 + i * 40, s, { bold: true }) + text(200, 64.5 + i * 40, t, { at: 'end', fill: muted, size: 9 })).join('') + tap(150, 74))],
      [tr('Bấm tên của người đó.'), () => seen(16, 22, 124, person(80, 84, 1.7) + person(100, 84, 1, '#cc9942')) + press(186, 40, tr('Mẹ'), { name: 'user', main: true, w: 78, tapped: true }) + press(186, 72, tr('Bà'), { name: 'user', w: 78 }) + mid(78, 116, tr('Ai đang ở cạnh bé?'), { bold: true })],
      [tr('Tới hết ngày, app biết bé đang ở cùng người nhà.'), () => seen(14, 30, 150, person(80, 84, 1.7) + person(100, 84, 1, '#cc9942')) + yes(164, 30, 11) + pill(89, 132, tr('cùng Mẹ'), soft) + disc('bell-off', 200, 78, 18, soft, muted)],
    ] },
    { id: 'child-flows', name: tr('Mẫu cho bé'), q: tr('Tạo luồng cho bé khi không bật An toàn cho bé'), tip: tr('Chọn bé từ người đã đặt tên, rồi cho app nhớ khuôn mặt bé. Luồng chỉ báo trong giờ và ngày bạn chọn.'), also: 'be di hoc ca ngay bao nham false alarm mau tu dong hoa khong can bat child template school', ...settings('automations', tr('Tự động hoá'), 'admin'), cover: 1, note: tr('App chỉ nhận ra bé khi thấy rõ mặt. Bé quay lưng, ở xa hoặc trong phòng tối thì app có thể bỏ sót. Giáo viên hay khách chưa được nhớ khuôn mặt cũng tính là chưa nhận ra. Bé đang ở đâu và Hành trình trong ngày vẫn cần An toàn cho bé, vì app phải nhìn camera liên tục bằng dịch vụ AI.'), shots: [
      [tr('Bấm Dùng mẫu này rồi chọn bé. Chưa có tên thì thêm ngay tại đó.'), () => page(tr('Bé nào?'), row(32, 46, 176, 'user', tr('Bi'), tap(190, 58)) + press(120, 104, tr('Thêm tên'), { name: 'plus' }))],
      [tr('Bấm Nhớ khuôn mặt. Bố mẹ đánh dấu đồng ý, chụp 3 ảnh. Khuôn mặt chỉ nằm trên máy chủ của bạn.'), () => [0, 1, 2].map(i => card(16 + i * 72, 34, 64, 74) + sign('scan-face', 48 + i * 72, 68, 34, blue) + yes(48 + i * 72, 98, 6)).join('')],
      [tr('Chọn giờ và ngày. Ngoài lúc đó app không báo, nên bé đi học cả ngày không sao.'), () => page(tr('Trong khung giờ'), typed(32, 44, 82, '19:00') + typed(126, 44, 82, '21:00') + ['T2', 'T3', 'T4', 'T5', 'T6'].map((d, i) => box(32 + i * 36, 78, 32, 20, blue, 6) + mid(48 + i * 36, 91.5, tr(d), { bold: true, fill: onBlue, size: 9 })).join('') + mid(120, 122, tr('Ngoài giờ này: không báo'), { fill: muted }))],
      [tr('Bấm Chạy thử để xem 7 ngày qua luồng sẽ báo mấy lần, rồi Lưu và bật.'), () => page(tr('Chạy thử trên 7 ngày qua'), [0, 0, 20, 0, 0, 34, 0].map((hh, i) => box(38 + i * 24, 104 - hh, 16, hh || 2, i === 5 ? gold : blue, 2)).join('') + box(32, 104, 176, 1.5, line, 0) + mid(120, 122, tr('Sẽ chạy 2 lần'), { bold: true }))],
    ] },
    { id: 'way-home', name: tr('Bé đi học về'), q: tr('Báo khi bé được đưa về nhà'), tip: tr('Trong khung giờ bạn đặt, app báo bé đã về cùng ai, hoặc hết giờ mà chưa thấy bé. Hôm nào bạn tự đón thì bấm Bỏ qua.'), also: 'don con di hoc ve co giao truong bo qua nghi phep skip school pickup', ...settings('automations', tr('Tự động hoá')), cover: 1, note: tr('Camera có thể bỏ sót hoặc nhầm. App cần nhớ khuôn mặt của bé, trừ khi đã bật An toàn cho bé. Người đưa bé chưa được nhớ khuôn mặt thì hiện là chưa nhận ra. Chưa thấy bé về thì hãy gọi điện, đừng chỉ dựa vào app.'), shots: [
      [tr('Trong Cài đặt, Tự động hoá, chọn mẫu Bé đi học về, chọn bé, rồi đặt giờ, ngày và camera ở cửa.'), () => page(tr('Bé đi học về'), typed(32, 44, 82, '15:30') + typed(126, 44, 82, '17:30') + ['T2', 'T3', 'T4', 'T5', 'T6'].map((s, i) => box(32 + i * 36, 72, 32, 20, blue, 6) + mid(48 + i * 36, 85.5, tr(s), { bold: true, fill: onBlue, size: 9 })).join('') + row(32, 102, 176, 'cctv', tr('Cửa trước'), yes(196, 114, 7)))],
      [tr('Camera thấy bé: điện thoại báo bé đã về, và ai đi cùng.'), () => seen(14, 34, 132, person(88, 84, 1.7, '#5b6375') + person(108, 84, .95, '#cc9942')) + arrow(152, 71, 172, 71) + phone(178, 24, 50, 100, disc('house', 203, 62, 14) + words(188, 86, 30, ink) + words(188, 96, 20))],
      [tr('Hết giờ mà chưa thấy bé, app báo ngay. Camera mất tín hiệu thì app nói là không biết.'), () => disc('clock', 60, 70, 26, soft, ink) + mid(60, 116, '17:30', { bold: true }) + arrow(94, 70, 134, 70) + phone(150, 16, 58, 118, disc('triangle-alert', 179, 58, 15, gold, '#1f2a40') + words(162, 86, 34, ink) + words(162, 96, 24))],
      [tr('Bé về rồi mà app không nhận ra: mở Lịch sử, bấm Xem app đã thấy gì, rồi bấm Đây là bé.'), () => page(tr('Người camera đã thấy'), box(32, 44, 40, 58, soft, 6) + person(52, 96, 1.1, '#cc9942') + text(82, 60, tr('Chưa rõ là ai'), { bold: true }) + text(82, 76, '16:12', { fill: muted, size: 9 }) + press(126, 104, tr('Đây là Bi'), { main: true, name: 'check', tapped: true }))],
      [tr('Người đưa nghỉ, ba mẹ tự đón: bấm Bỏ qua hôm nay, hoặc chọn ngày giờ khác. Hết hạn thì tự chạy lại.'), () => page(tr('Bỏ qua'), typed(32, 44, 176, tr('Ba mẹ tự đón')) + press(120, 84, tr('Bỏ qua hôm nay'), { main: true, name: 'calendar-off', tapped: true }) + mid(120, 122, tr('Chọn ngày giờ khác'), { fill: blue, bold: true }))],
    ] },
    { id: 'rhythm', name: tr('Hoạt động thường nhật'), q: tr('Hoạt động thường nhật cho người thân biết gì'), tip: tr('Người thân biết nhà đã bắt đầu ngày mới hay chưa, không thấy hình. Dùng được cho nhà này và nhà từ xa. Chỉ người sống ở đó bật được.'), also: 'ba me ong ba yen tam binh an', ...settings('rhythm', tr('Hoạt động thường nhật')), note: tr('Đây không phải báo động hay thiết bị y tế. Khi lo lắng, hãy gọi điện.'), shots: [
      [tr('Người sống ở đó tự bật trên tài khoản của mình, chọn camera. Người được xem chọn sau cũng được.'), () => page(tr('Hoạt động thường nhật'), row(32, 46, 176, 'cctv', tr('Phòng khách'), yes(196, 58, 7)) + row(32, 78, 176, 'user', tr('Con'), yes(196, 90, 7)) + tap(204, 102))],
      [tr('App cần 7 ngày để biết giờ thường lệ của nhà.'), () => [0, 1, 2, 3, 4, 5, 6].map(i => box(24 + i * 28, 44, 24, 50, soft, 6) + sign('sun', 36 + i * 28, 80 - [0, 4, 2, 6, 1, 3, 2][i], 14, gold)).join('') + mid(120, 122, '06:10', { bold: true, size: 14 })],
      [tr('Người thân thấy một dòng chữ. Camera không nhìn rõ thì app nói không biết.'), () => card(24, 20, 192, 48) + disc('sun', 48, 44, 13, gold, '#1f2a40') + text(70, 48, tr('Đã bắt đầu ngày mới'), { bold: true }) + card(24, 82, 192, 48) + disc('eye-off', 48, 106, 13, soft, muted) + text(70, 110, tr('Không biết'), { bold: true, fill: muted })],
    ] },
    { id: 'weather', q: tr('Thời tiết hôm nay'), tip: tr('Nhắc cất đồ khi mưa, và cho biết chỗ nào thường có nắng lúc nào.'), also: 'mua nang phoi do', plain: true, note: tr('Đây không phải dự báo. Khi nhiều mây, app nói chưa chắc thay vì đoán.'), shots: [
      [tr('Mưa: nhắc khi có vẻ đang mưa mà đồ còn phơi. Cần dịch vụ AI.'), () => seen(20, 16, 200, clothes + '<rect width="160" height="90" fill="#54657f" fill-opacity=".45"/>' + rain) + disc('bell', 212, 24, 13, gold, '#1f2a40')],
      [tr('Nắng: quản trị viên khoanh tối đa 3 vùng trên camera đứng yên.'), () => seen(20, 18, 200, clothes + '<path d="M90 60h60l10 30H78z" fill="#ffe9a8" fill-opacity=".7"/>') + frame(120, 48, 98, 42, '#ecc077', '5 4') + disc('sun', 40, 34, 13, gold, '#1f2a40')],
      [tr('Sau ít nhất 3 ngày nắng, app biết chỗ đó thường có nắng lúc nào.'), () => [0, 1, 2].map(i => card(28 + i * 64, 22, 56, 50, 9) + sign('sun', 56 + i * 64, 47, 24, 'var(--gold)')).join('') + box(28, 92, 184, 14, soft, 7) + box(84, 92, 66, 14, gold, 7) + mid(117, 124, '9:00 – 13:00', { bold: true })],
    ] },
    { id: 'assistant', name: tr('Trợ lý nhà'), q: tr('Trợ lý nhà nhìn thấy gì'), tip: tr('Hỏi về nhà bằng lời thường. AI trả lời từ một ảnh camera vừa chụp.'), also: 'ai claude hoi nha api key', ...settings('ai', tr('Dịch vụ AI')), note: tr('AI có thể nhầm. Đừng dùng thay cho báo động.'), shots: [
      [tr('Hỏi như nói chuyện.'), () => box(40, 40, 160, 34, blue, 14) + mid(120, 61.5, tr('Cổng đã đóng chưa?'), { fill: onBlue, bold: true, size: 11 }) + `<path d="M168 70l16 14v-14z" fill="${blue}"/>` + disc('user', 196, 104, 15, gold, '#1f2a40')],
      [tr('Máy chủ chụp một ảnh và gửi tới dịch vụ AI mà quản trị viên đã chọn.'), () => seen(14, 44, 104) + arrow(126, 74, 152, 74) + disc('sparkles', 188, 74, 28)],
      [tr('Bạn nhận câu trả lời.'), () => card(24, 24, 192, 102) + seen(36, 38, 76) + yes(132, 52, 9) + text(146, 56, tr('Đã đóng'), { bold: true, size: 12 }) + words(126, 72, 74) + words(36, 96, 164) + words(36, 108, 120)],
    ] },
    { id: 'counter', name: tr('Màn hình quầy'), q: tr('Báo món quen ra quầy'), tip: tr('Mở trang này trên máy tính bảng ở quầy. Khách quen đọc mã 6 số là hiện món quen.'), also: 'khach quen thanh vien cafe ma hoi vien counter regular', to: '#/counter', open: tr('Mở Màn hình quầy'), role: 'operator', note: tr('Muốn camera tự nhận ra khách thì khách phải đồng ý thêm. Chỉ lưu khách đã đồng ý, và xoá ngay khi họ yêu cầu.'), shots: [
      [tr('Thêm khách quen: tên gọi, món quen, và hỏi khách có đồng ý lưu không.'), () => page(tr('Thêm khách quen'), typed(32, 44, 176, tr('Chị Mai')) + typed(32, 70, 176, tr('Bạc xỉu ít đá')) + yes(42, 112, 7) + text(56, 115.5, tr('Khách đã đồng ý')))],
      [tr('Khách tới, đọc mã 6 số. Bạn gõ mã, hoặc bấm Đã tới cạnh tên khách.'), () => page(tr('Màn hình quầy'), typed(32, 46, 112, '482 160') + press(180, 56, tr('Nhập'), { main: true, w: 54 }) + row(32, 84, 176, 'user', tr('Chị Mai')) + press(172, 96, tr('Đã tới'), { name: 'user-check', w: 66, tapped: true }))],
      [tr('Món quen hiện lên quầy. Pha xong bấm Xong.'), () => card(24, 26, 192, 98) + disc('coffee', 50, 56, 16) + text(76, 53, tr('Chị Mai'), { bold: true, size: 12 }) + text(76, 69, tr('Bạc xỉu ít đá'), { size: 11 }) + press(120, 102, tr('Xong'), { main: true, name: 'check', tapped: true })],
    ] },
    { id: 'faces', name: tr('Nhận khách quen bằng khuôn mặt'), q: tr('Camera tự nhận ra khách quen'), tip: tr('Chỉ nhận khách đã đồng ý. App giữ dãy số mô tả khuôn mặt, không giữ ảnh, và không gửi đi đâu.'), also: 'khuon mat nhan dien face recognition khach quen quay cafe dong y', to: '#/counter', open: tr('Mở Màn hình quầy'), role: 'operator', note: tr('App có thể nhầm người giống nhau, nên hãy gọi tên khách để hỏi lại. Không nhận ra khi mặt nhỏ, tối, quay đi hoặc đeo khẩu trang. Đừng dùng cho trẻ em, và đừng dùng để mở cửa hay thanh toán. Bản sao lưu cũ vẫn còn khách đã xoá cho tới khi bản đó hết hạn.'), shots: [
      [tr('Ở tên khách, bấm Khuôn mặt. Hỏi khách, họ đồng ý thì mới đánh dấu.'), () => page(tr('Khuôn mặt của chị Mai'), yes(42, 56, 7) + text(56, 59.5, tr('Khách đã đồng ý')) + press(120, 100, tr('Chụp khuôn mặt'), { main: true, name: 'camera', tapped: true }))],
      [tr('Chụp 3 ảnh: nhìn thẳng, hơi nghiêng trái, hơi nghiêng phải. Chụp xong app bỏ ảnh đi.'), () => [0, 1, 2].map(i => card(16 + i * 72, 34, 64, 74) + sign('scan-face', 48 + i * 72, 68, 34, blue) + yes(48 + i * 72, 98, 6)).join('')],
      [tr('Quản trị viên chọn camera ở quầy trong luồng Khách quen tới quầy.'), () => page(tr('Khách quen tới quầy'), row(32, 46, 176, 'cctv', tr('Quầy'), yes(192, 58, 6) + tap(192, 58)) + row(32, 80, 176, 'cctv', tr('Cửa ra vào')))],
      [tr('Khách bước tới, nhìn về phía camera. Món quen hiện lên quầy.'), () => card(14, 36, 108, 70) + sign('cctv', 32, 52, 15) + sign('scan-face', 72, 74, 36, blue) + arrow(129, 71, 143, 71) + card(147, 36, 84, 70) + disc('coffee', 165, 56, 10) + text(180, 60, tr('Chị Mai'), { bold: true, size: 9.5 }) + text(156, 84, tr('Bạc xỉu ít đá'), { size: 9.5 })],
    ] },
  ]],
  [tr('Tài khoản'), 'users', [
    { id: 'roles', name: tr('Vai trò'), q: tr('Ba vai trò khác nhau ra sao'), tip: tr('Người xem chỉ xem. Người vận hành điều khiển camera. Quản trị viên làm được mọi việc.'), also: 'phan quyen admin', plain: true, shots: [
      [tr('Người xem: xem camera, sự kiện và nhận việc khi có cảnh báo.'), () => role(['eye', 'bell', 'hand'], '#5f7fae')],
      [tr('Người vận hành: thêm quay camera, chỉnh hình, đặt tên và hỏi Trợ lý nhà.'), () => role(['eye', 'bell', 'hand', 'rotate-ccw', 'tag', 'sparkles'], '#cc9942')],
      [tr('Quản trị viên: thêm camera, bản đồ, lời nhắc và người dùng.'), () => role(['eye', 'bell', 'hand', 'rotate-ccw', 'tag', 'sparkles', 'cctv', 'box', 'users'], '#305390')],
    ] },
    { id: 'access', q: tr('Chỉ cho một người xem vài camera'), tip: tr('Chọn khu vực hoặc từng camera mà mỗi người được xem.'), also: 'phan quyen gioi han', ...settings('users', tr('Người dùng'), 'admin'), cover: 2, shots: [
      [tr('Ở dòng của người đó, bấm Chọn camera.'), () => page(tr('Người dùng'), box(32, 50, 176, 44, soft, 9) + disc('user', 52, 72, 12, gold, '#1f2a40') + text(70, 76, 'An', { bold: true, size: 11 }) + press(154, 72, tr('Chọn camera'), { name: 'cctv', tapped: true }))],
      [tr('Chọn cả khu vực hoặc từng camera.'), () => page(tr('Bà được xem'), [[tr('Sân'), 'trees', true], [tr('Cổng'), 'cctv', true], [tr('Phòng ngủ'), 'cctv', false]].map(([s, n, on], i) => row(32, 44 + i * 29, 176, n, s, flip(176, 48.5 + i * 29, on))).join(''))],
      [tr('Máy chủ chặn hẳn phần còn lại, không chỉ ẩn đi.'), () => seen(14, 34, 100, person(90, 82)) + box(126, 34, 100, 56.25, 'var(--control)', 6) + sign('lock', 176, 62, 24, '#fff') + yes(114, 34, 9) + no(226, 34, 9) + mid(64, 112, tr('Sân'), { bold: true }) + mid(176, 112, tr('Phòng ngủ'), { bold: true })],
    ] },
    { id: 'watching', name: tr('Đang đăng nhập'), q: tr('Ai đang xem camera nào'), tip: tr('Quản trị viên thấy ai đang đăng nhập, đang xem gì và lịch sử 90 ngày.'), also: 'lich su hoat dong nhat ky', ...settings('activity', tr('Nhật ký hoạt động'), 'admin'), plain: true, note: tr('Không ghi mật khẩu, mã, khoá hay câu hỏi gửi Trợ lý nhà. Xoá một người thì lịch sử của họ cũng bị xoá.'), shots: [
      [tr('Ai đang đăng nhập và đang xem camera nào.'), () => page(tr('Đang đăng nhập'), [['An', tr('Cổng'), gold], [tr('Bà'), '', '#8fae86']].map(([s, at, c], i) => box(32, 44 + i * 40, 176, 34, soft, 8) + dot(50, 61 + i * 40, 9, c) + dot(57, 67 + i * 40, 4, 'var(--ok)', `stroke="${paper}"`) + text(66, 64.5 + i * 40, s, { bold: true }) + (at ? sign('eye', 152, 61 + i * 40, 12) + text(164, 64.5 + i * 40, at) : '')).join(''))],
      [tr('Lịch sử đăng nhập, xem camera và thay đổi trong 90 ngày.'), () => page(tr('Lịch sử hoạt động'), `<path d="M44 52v68" stroke="${line}" stroke-width="2"/>` + ['key-round', 'eye', 'pencil'].map((n, i) => disc(n, 44, 54 + i * 30, 10) + words(64, 48 + i * 30, 90 - i * 14, muted) + words(64, 57 + i * 30, 54) + text(208, 57 + i * 30, ['08:10', '08:12', '09:30'][i], { at: 'end', size: 9, fill: muted })).join(''))],
    ] },
    { id: 'signin', q: tr('Bật đăng nhập Google hoặc Microsoft'), tip: tr('Tạo một mã ở Google hoặc Microsoft, dán vào app, rồi đăng nhập thử.'), also: 'entra id oauth client secret redirect uri azure', ...settings('signin', tr('Đăng nhập'), 'admin'), note: tr('Đăng nhập thử không được thì cài đặt cũ vẫn giữ nguyên.'), shots: [
      [tr('Sao chép địa chỉ trong app, rồi mở trang của Google hoặc Microsoft bằng nút có sẵn.'), () => page(tr('Thiết lập'), typed(32, 50, 146, 'https://.../callback') + sign('copy', 194, 60, 14) + press(120, 100, tr('Mở trang của Google'), { tapped: true }))],
      [tr('Dán địa chỉ vào đó, lấy Client ID và Client secret.'), () => page('Web application', text(32, 56, 'Redirect URI', { size: 9, fill: muted }) + typed(32, 62, 176, 'https://.../callback') + text(32, 98, 'Client ID', { size: 9, fill: muted }) + sign('key-round', 44, 114, 14, gold) + words(58, 111, 130))],
      [tr('Dán vào app và bấm Đăng nhập thử và lưu.'), () => page('Google', typed(32, 44, 176, 'Client ID') + typed(32, 70, 176, '••••••••') + press(120, 112, tr('Đăng nhập thử và lưu'), { main: true, tapped: true }))],
    ] },
    { id: 'passkey', name: 'Passkey', q: tr('Đăng nhập bằng khuôn mặt hoặc vân tay'), tip: tr('Passkey thay cả hai bước đăng nhập bằng khuôn mặt, vân tay hoặc mã PIN của máy.'), also: 'mat khau face id windows hello', ...settings('account', tr('Hồ sơ')), cover: 1, note: tr('Trên Windows, bật Windows Hello trước. Khuôn mặt và vân tay không rời khỏi máy.'), shots: [
      [tr('Mở Cài đặt, Tài khoản rồi bấm Thêm passkey.'), () => page('Passkey', typed(32, 48, 176, 'Laptop') + press(120, 100, tr('Thêm passkey'), { main: true, name: 'key-round', tapped: true }))],
      [tr('Lần sau, nhìn vào máy hoặc chạm vân tay là vào.'), () => box(44, 22, 152, 92, ink, 9) + box(50, 28, 140, 80, paper, 5) + box(28, 114, 184, 9, 'var(--control)', 4.5) + sign('scan-face', 94, 66, 40) + sign('fingerprint-pattern', 148, 66, 36, 'var(--gold)') + yes(190, 28, 10)],
    ] },
    { id: 'lost-phone', q: tr('Mất điện thoại tạo mã đăng nhập'), tip: tr('Quản trị viên đặt lại mã, rồi bạn quét mã QR mới.'), also: 'quen mat khau password otp ung dung xac thuc', ...settings('users', tr('Người dùng'), 'admin'), shots: [
      [tr('Nhờ quản trị viên mở Cài đặt, Người dùng.'), () => person(66, 116, 2.4, '#cc9942') + person(174, 116, 2.4) + sign('shield-check', 174, 108, 17, '#fff') + sign('smartphone', 108, 76, 26, muted) + no(120, 62, 8)],
      [tr('Ở dòng của bạn, bấm nút ba chấm, chọn Đặt lại mã đăng nhập.'), () => page(tr('Người dùng'), box(32, 44, 176, 32, soft, 8) + disc('user', 50, 60, 10, gold, '#1f2a40') + text(66, 63.5, 'An', { bold: true }) + sign('ellipsis', 194, 60, 15, ink)) + card(66, 82, 142, 30, 9) + sign('key-round', 82, 97, 13) + text(94, 100.5, tr('Đặt lại mã đăng nhập'), { bold: true, size: 9.5 }) + tap(200, 110)],
      [tr('Đăng nhập lại và quét mã QR mới. Passkey cũ cũng bị xoá, hãy thêm lại.'), () => card(24, 26, 98, 98) + sign('qr-code', 73, 75, 70, ink) + arrow(130, 75, 152, 75) + phone(162, 16, 58, 118, mid(191, 72, '482 915', { bold: true, size: 11 }) + words(174, 84, 34, blue))],
    ] },
    { id: 'personal', q: tr('Đổi giao diện và sắp xếp màn hình'), tip: tr('Chọn sáng tối, màu và logo, rồi xếp các mục theo ý bạn.'), also: 'mau logo ngon ngu nen toi an hien', ...settings('order', tr('Sắp xếp')), note: tr('Mỗi người một kiểu, giống nhau trên mọi thiết bị của người đó.'), plain: true, shots: [
      [tr('Mục Giao diện: ngôn ngữ, sáng tối, logo, cỡ ô camera và màu.'), () => box(24, 22, 94, 80, '#faf8f4', 10, `stroke="${line}"`) + box(122, 22, 94, 80, '#161a22', 10) + sign('sun', 71, 44, 20, '#a87622') + sign('moon', 169, 44, 20, '#ecc077') + words(44, 66, 54, '#dcd5c5') + words(44, 80, 36, '#305390') + words(142, 66, 54, '#363e4c') + words(142, 80, 36, '#a9c1ec') + ['#305390', '#55652f', '#964530', '#7a5238', '#45494f'].map((c, i) => dot(72 + i * 24, 124, 8, c)).join('')],
      [tr('Mục Sắp xếp: kéo để đổi thứ tự, bấm con mắt để ẩn.'), () => page(tr('Màn hình nhà'), row(32, 42, 176, 'box', tr('Bản đồ nhà'), sign('eye', 194, 54, 13, ink)) + row(32, 100, 176, 'sparkles', tr('Trợ lý nhà'), sign('eye-off', 194, 112, 13, muted)) + `<g transform="rotate(-3 120 83)">` + box(38, 71, 176, 24, paper, 7, `stroke="${blue}" stroke-width="2"`) + sign('cctv', 52, 83, 12) + text(64, 86.5, tr('Camera'), { size: 9.5 }) + '</g>' + tap(150, 84))],
    ] },
  ]],
  [tr('Máy chủ'), 'server', [
    { id: 'update', name: tr('Phiên bản'), q: tr('Cập nhật Buddy Vision'), tip: tr('Mỗi bản có một số và ghi chú phát hành. Một nút tải và cài bản mới, bản mới không chạy thì máy chủ tự quay lại bản cũ.'), also: 'phien ban moi nang cap may chu ghi chu phat hanh release notes so phien ban co gi moi', ...settings('update', tr('Cập nhật'), 'admin'), note: tr('Lúc khởi động lại, app mất kết nối khoảng một phút là bình thường. Dữ liệu được sao lưu trước mỗi lần cập nhật. Số giữa tăng khi có tính năng mới, số cuối tăng khi chỉ sửa và cải thiện.'), shots: [
      [tr('Lần đầu, chép lệnh trong mục Cập nhật và dán vào máy chủ. Chỉ làm một lần.'), () => box(24, 30, 192, 92, ink, 10) + text(38, 58, '$ sh updater.sh install', { fill: paper, bold: true }) + words(38, 72, 120, muted) + words(38, 86, 90, muted) + yes(196, 104, 9)],
      [tr('Đọc ghi chú để biết bản mới có gì. Bấm vào một số để xem bản đó.'), () => page(tr('Ghi chú phát hành'), box(28, 42, 184, 52, soft, 7) + text(38, 57, '1.17.0', { bold: true }) + words(80, 52, 90, muted) + dot(42, 70, 2, blue) + words(50, 67, 130) + dot(42, 82, 2, blue) + words(50, 79, 100) + text(38, 111, '1.16.0', { bold: true }) + words(80, 106, 70) + text(38, 127, '1.15.0', { bold: true }) + words(80, 122, 90) + tap(58, 60))],
      [tr('Từ đó, có bản mới thì bấm Cập nhật.'), () => page(tr('Phiên bản'), text(32, 62, tr('Có bản mới'), { bold: true }) + words(32, 72, 120) + words(32, 82, 90) + press(120, 112, tr('Cập nhật'), { main: true, tapped: true }))],
      [tr('Ba vạch cho biết máy chủ đang làm tới bước nào. Xong thì trang tự mở bản mới.'), () => page(tr('Đang cập nhật'), [tr('Sao lưu'), tr('Tải'), tr('Khởi động')].map((s, i) => box(32 + i * 60, 56, 54, 8, soft, 4) + (i < 2 ? box(32 + i * 60, 56, i ? 32 : 54, 8, i ? gold : blue, 4) : '') + text(32 + i * 60, 80, s, { size: 9, bold: i < 2, fill: i < 2 ? ink : muted })).join('') + words(32, 98, 150) + words(32, 110, 110))],
      [tr('Máy chủ sao lưu, cài, rồi tự kiểm tra. Có trục trặc thì quay lại bản cũ.'), () => disc('hard-drive', 50, 62) + arrow(72, 62, 98, 62) + disc('server', 120, 62) + arrow(142, 62, 168, 62) + yes(190, 62, 16) + step('M190 88C176 118 70 118 54 90', gold) + sign('undo-2', 120, 124, 16, gold)],
    ] },
    { id: 'backup', name: tr('Sao lưu'), q: tr('Sao lưu và khôi phục'), tip: tr('Máy chủ tự sao lưu theo lịch bạn chọn. Hãy gửi thêm lên cloud, phòng khi máy chủ hỏng.'), also: 'lich gio hang tuan so ban giu mat du lieu backup restore chuyen may chu o dia hong', ...settings('backup', tr('Sao lưu'), 'admin'), note: tr('Bản sao lưu không có hình quay từ camera và ảnh của sự kiện.'), shots: [
      [tr('Mỗi đêm có một bản mới, giữ 7 bản gần nhất. Đổi lịch và số bản ở mục Đổi lịch và số bản giữ lại.'), () => box(24, 28, 192, 94, '#1f2a40', 10) + sign('moon', 50, 54, 22, '#ecc077') + [0, 1, 2, 3, 4, 5, 6].map(i => box(38 + i * 24, 84, 18, 22, i === 6 ? '#ecc077' : '#6f93d6', 5)).join('')],
      [tr('Tải một bản về máy tính hoặc điện thoại, có mật khẩu của riêng bạn.'), () => disc('server', 56, 70, 20) + arrow(84, 70, 132, 70) + phone(150, 24, 56, 100, sign('file-down', 178, 66, 24) + sign('lock', 178, 96, 16, gold))],
      [tr('Bấm Khôi phục ở bản muốn quay về. Mọi người đăng nhập lại sau đó.'), () => page(tr('Sao lưu'), row(32, 46, 176, 'hard-drive', '27/12, 03:00') + row(32, 76, 176, 'hard-drive', '26/12, 03:00') + press(160, 88, tr('Khôi phục'), { tapped: true }))],
    ] },
    { id: 'cloud', name: tr('Sao lưu trên cloud'), q: tr('Tự gửi bản sao lưu lên Google Drive, OneDrive'), tip: tr('Máy chủ hỏng hẳn vẫn khôi phục được. Cần nhớ mật khẩu của bản sao.'), also: 'google drive onedrive s3 r2 backblaze cloud dam may may chu hong raspberry thay may moi', ...settings('backup', tr('Sao lưu'), 'admin'), note: tr('Bản sao được mã hoá trước khi rời máy chủ. Google hay Microsoft không đọc được.'), shots: [
      [tr('Bấm Kết nối ngay ở nơi bạn muốn lưu, rồi cho phép ở trang của họ.'), () => page(tr('Bản sao lưu trên cloud'), row(32, 46, 176, 'cloud', 'Google Drive') + press(166, 58, tr('Kết nối ngay'), { tapped: true }) + row(32, 84, 176, 'cloud', 'OneDrive'))],
      [tr('Đặt mật khẩu và ghi lại ở nơi khác. Quên thì không ai mở được.'), () => page(tr('Bước cuối: đặt mật khẩu'), typed(32, 46, 176, '••••••••••') + sign('key-round', 60, 96, 22, gold) + arrow(80, 96, 116, 96) + card(128, 78, 60, 40) + words(136, 88, 44) + words(136, 98, 34))],
      [tr('Theo lịch, máy chủ gửi bản mới lên. Không gửi được thì quản trị viên nhận thông báo.'), () => disc('server', 54, 74, 20) + sign('lock', 120, 56, 16, gold) + arrow(82, 74, 154, 74) + disc('cloud', 184, 74, 22) + yes(202, 96, 8)],
      [tr('Máy chủ hỏng? Cài máy mới, kết nối lại cùng tài khoản, bấm Khôi phục và nhập mật khẩu.'), () => disc('cloud', 54, 62, 20) + arrow(82, 62, 130, 62) + disc('server', 160, 62, 20) + sign('sparkles', 188, 42, 14, gold) + press(120, 116, tr('Khôi phục'), { main: true, tapped: true })],
    ] },
    { id: 'problems', name: tr('Nhật ký lỗi'), q: tr('App bị lỗi, gửi gì để nhờ sửa'), tip: tr('Mở Nhật ký lỗi, bấm Sao chép để gửi đi, rồi dán cho người sửa app.'), also: 'log loi hong su co bao loi', ...settings('problems', tr('Nhật ký lỗi'), 'admin'), note: tr('Bản sao chép đã che mật khẩu, địa chỉ, tên người và tên camera.'), shots: [
      [tr('Lỗi gần đây nằm ở Nhật ký lỗi, lỗi giống nhau được gộp lại.'), () => page(tr('Nhật ký lỗi'), row(32, 46, 176, 'triangle-alert', 'camera unreachable', pill(188, 58, 'x12')) + row(32, 80, 176, 'triangle-alert', 'alert not sent', pill(190, 92, 'x2')))],
      [tr('Bấm Sao chép để gửi đi. Thông tin riêng đã được che.'), () => press(120, 40, tr('Sao chép để gửi đi'), { main: true, name: 'copy', tapped: true }) + card(40, 70, 160, 60) + words(54, 84, 110) + box(54, 98, 50, 8, ink, 3) + words(110, 99, 60) + words(54, 114, 90)],
    ] },
  ]],
];

function plan(more) { // a floor with low walls, seen from a corner
  return `<path d="M30 84L120 40l90 44-90 44z" fill="${paper}" stroke="${line}"/>${more}<path d="M30 84V68L120 24V40zM210 84V68L120 24V40z" fill="var(--wall)"/><path d="M120 24v16" stroke="${paper}"/><path d="M78 107L122 85" stroke="var(--wall)" stroke-width="4"/>`;
}
function role(can, color) {
  return person(54, 118, 3, color) + can.map((n, i) => card(110 + i % 3 * 38, 24 + (i / 3 | 0) * 36, 32, 30, 8) + sign(n, 126 + i % 3 * 38, 39 + (i / 3 | 0) * 36, 16)).join('');
}

/** One picture. What it shows is said by the words beside it, so a screen reader skips it. */
export function draw(shot) {
  const svg = document.createElementNS('http://www.w3.org/2000/svg', 'svg');
  svg.setAttribute('viewBox', '0 0 240 150');
  svg.setAttribute('class', 'shot');
  svg.setAttribute('aria-hidden', 'true');
  svg.innerHTML = shot[1]();
  return svg;
}

export const topic = id => HELP.flatMap(g => g[2]).find(t => t.id === id);

/** What needs no page in Trợ giúp: [title, words, a topic that says more]. */
export const TIPS = {
  recent: [tr('Vừa xảy ra'), tr('Những lần camera thấy người, xe hoặc chuyển động gần đây. Bấm vào để xem ảnh.'), 'no-events'],
  seen: [tr('Sự kiện'), tr('Những lần camera thấy người, xe hoặc chuyển động gần đây. Bấm vào để xem ảnh.'), 'no-events'],
  cameras: [tr('Camera'), tr('Bấm một camera để xem trực tiếp. Đổi thứ tự ở Cài đặt, Sắp xếp.'), 'camera-lost'],
  pad: [tr('Quay quét'), tr('Giữ nút để quay hoặc phóng, thả ra là dừng.'), 'advanced'],
  stream: [tr('Luồng video'), tr('Luồng 1 thường là hình rõ nhất. Luồng 2 nhẹ hơn, để xem từ xa.'), 'advanced'],
  chip: [tr('AI trên camera'), tr('Camera tự nhận ra người, xe hoặc việc vượt hàng rào ảo, không cần dịch vụ AI.'), 'advanced'],
  info: [tr('Thông tin'), tr('Mẫu và số máy cần khi tìm firmware hoặc hỏi hãng.'), 'firmware'],
  tabs: [tr('Thanh điều hướng'), tr('Mục đầu tiên mở ra khi bạn vào ứng dụng.'), 'personal'],
  sort: [tr('Thứ tự camera'), tr('Dùng cho trang Nhà, trang Camera và mọi danh sách camera.'), 'personal'],
  account: [tr('Hồ sơ'), tr('Vai trò quyết định bạn làm được gì. Quản trị viên đổi vai trò ở mục Người dùng.'), 'roles'],
  key: [tr('Dịch vụ AI'), tr('API key là mã của dịch vụ AI, dùng để tính phí. Có key thì Trợ lý nhà mới chạy.'), 'assistant'],
  domain: [tr('Tên miền'), tr('Nhà mạng hay đổi IP. Bật mục này để tên miền luôn trỏ về nhà.')],
  diagnosis: [tr('Chẩn đoán'), tr('Cho Claude đọc số liệu của app để tìm lỗi. Claude chỉ đọc, không đổi được gì.')],
  past: [tr('Lịch sử hoạt động'), tr('Ai đã đăng nhập, xem camera hoặc đổi cài đặt trong 90 ngày.'), 'watching'],
  made: [tr('Phòng nhập tay'), tr('Nhập chiều rộng và chiều dài, app dựng phòng hộp đơn giản.')],
  pins: [tr('Camera trên bản đồ'), tr('Chọn camera, rồi đặt vào mô hình và xoay theo hướng nhìn thật.')],
};

/** Words that camera makers use and few people know, by the end of an option's id. */
const OPTIONS = [
  [/WideDynamicRange\.Mode$/, tr('Thấy rõ cả chỗ tối lẫn chỗ nắng. Hợp với cửa ra vào.')],
  [/BacklightCompensation\.Mode$/, tr('Làm sáng người hoặc vật đứng trước nguồn sáng mạnh.')],
  [/Exposure\.Mode$/, tr('Lượng ánh sáng vào hình. Nên để tự động.')],
  [/WhiteBalance\.Mode$/, tr('Giữ màu trắng không bị ngả vàng hoặc xanh. Nên để tự động.')],
  [/IrCutFilter$/, tr('Ban ngày có màu. Ban đêm dùng hồng ngoại, hình đen trắng. Nên để tự động.')],
  [/ColorSaturation$/, tr('Màu đậm hay nhạt. Về 0 là hình đen trắng.')],
  [/\/Resolution$/, tr('Càng lớn càng rõ, nhưng tốn mạng và thẻ nhớ hơn.')],
  [/FrameRateLimit$/, tr('Càng cao càng mượt và càng tốn mạng. Nhà ở chỉ cần 15.')],
  [/BitrateLimit$/, tr('Lượng dữ liệu mỗi giây. Cao thì nét hơn, thấp thì nhẹ mạng.')],
  [/GovLength$/, tr('Số nhỏ thì mở hình nhanh hơn nhưng tốn mạng hơn.')],
  [/\/Quality$/, tr('Càng cao càng nét, và thẻ nhớ càng mau đầy.')],
  [/^relay\//, tr('Chỗ nối còi, đèn hoặc cổng điện vào camera. Bật là có tác dụng ngay.')],
  [/^system\/ntp$/, tr('Camera tự lấy giờ đúng, để bản ghi và sự kiện không lệch giờ.')],
  [/^ptz\/set-home$/, tr('Lưu hướng đang nhìn, để sau này camera quay về đó.')],
  [/\/targetType$/, tr('Bỏ qua cây lay, mưa và ánh đèn. Chỉ báo khi camera nhận ra đúng loại đã chọn.')],
  [/LineDetection/, tr('Báo khi có ai đi qua một đường bạn vẽ trong trang của camera.')],
  [/FieldDetection/, tr('Báo khi có ai vào và ở lại trong vùng bạn vẽ trong trang của camera.')],
  [/SceneChangeDetection/, tr('Báo khi ai đó che hoặc xoay camera.')],
  [/powerLineFrequencyMode$/, tr('Chọn 50 Hz ở Việt Nam để hình không nhấp nháy dưới đèn.')],
  [/(NoiseReduce\/mode|noiseReduce.*mode)$/i, tr('Bớt hạt trên hình lúc tối. Mức cao có thể làm hình hơi mờ.')],
  [/supplementLightMode$/, tr('Đèn trắng cho hình có màu ban đêm. Hồng ngoại thì kín đáo hơn.')],
  [/^(dahua|imou|tapo)\/.*(Human|People|Person)/i, tr('Báo riêng khi thấy người, bớt báo nhầm vì cây lay hay ánh đèn. Trên một số camera phải bật cả Phát hiện chuyển động.')],
  [/SmartMotionDetect\[0\]\.Enable$/, tr('Công tắc chung cho nhận diện người và xe.')],
  [/LeLensMask|lens_mask$/, tr('Che ống kính để không ai xem được, kể cả bạn.')],
];
export const optionTip = id => OPTIONS.find(([end]) => end.test(id))?.[1];
