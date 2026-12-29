// The second hub: a machine that keeps a copy of everything and can lead instead. A card for Quản trị; app.js lends its
// helpers in `kit`. What happens behind it is in server/pair.go.
import { icon } from './icons.js';
import { tr } from './i18n.js';

/** For each state: how it looks, its sign, and what it means. */
const LOOKS = {
  none: ['waiting', 'plus', () => tr('Thêm một máy giữ bản sao luôn mới. Hub này hỏng thì máy đó thay.')],
  waiting: ['waiting', 'history', () => tr('Đang chờ máy mới nối về.')],
  copying: ['trouble', 'file-down', s => s.percent ? tr`Đang chép dữ liệu, ${s.percent}%.` : tr('Đang chép dữ liệu.')],
  behind: ['trouble', 'history', () => tr('Đang đuổi theo dữ liệu mới.')],
  ready: ['good', 'check', () => tr('Sẵn sàng thay. Dữ liệu ở hai máy giống nhau.')],
  returning: ['trouble', 'history', () => tr('Đang chờ máy cũ nối lại để làm Hub phụ.')], // right after a change
  away: ['lost', 'wifi-off', () => tr('Hub phụ mất kết nối. Hub này vẫn chạy bình thường.')],
};

export function secondHub(kit) {
  const { h, api, run, button, iconButton, dialog, confirm, field, copyButton, helpLink, when, toast } = kit;

  return () => {
    const el = h('section', { className: 'card overview', hidden: true });
    let s, timer, moving = '';

    const machine = (name, address, look, sign) => h('div', { className: `machine state-${look}` }, h('i', {}, icon('server'), sign && h('b', {}, icon(sign))), h('strong', {}, name), h('small', {}, address));

    function draw() {
      const [look, sign, say] = LOOKS[s.state === 'away' && !s.seen ? 'returning' : s.state], there = !['none', 'waiting'].includes(s.state);
      el.hidden = !s.possible;
      const focused = el.contains(document.activeElement) && document.activeElement.textContent;
      el.replaceChildren(h('h2', {}, icon('server'), tr('Hub phụ'), helpLink('second')),
        h('div', { className: `two-hubs state-${moving ? 'trouble' : look}` }, machine(tr('Đang chạy'), s.machine, 'good'), h('span', { className: moving || there && s.state !== 'away' ? 'flows' : '' }), machine(there ? s.host || tr('Hub phụ') : tr('Hub phụ'), there ? s.at : tr('Chưa có'), look, sign)),
        h('p', { role: 'status' }, moving || say(s), s.state === 'away' && s.seen > 0 && ` ${tr`Lần cuối thấy ${when(s.seen)}.`}`),
        moving ? '' : h('div', { className: 'row wrap end' },
          there && iconButton('trash-2', tr('Gỡ Hub phụ'), remove),
          s.state === 'ready' && button('arrow-left-right', tr('Chuyển sang Hub phụ'), change),
          s.state === 'none' && button('plus', tr('Thêm Hub phụ'), add),
          s.state === 'waiting' && button('refresh-cw', tr('Tạo lệnh mới'), add)));
      if (focused) [...el.querySelectorAll('button')].find(x => x.textContent === focused)?.focus();
    }

    async function load() {
      clearTimeout(timer);
      if (moving) return;
      try { s = await api('GET', '/api/second'); draw(); } catch { if (!s) return; } // the page says it when the server is away
      if (!['none', 'ready'].includes(s.state)) timer = setTimeout(() => el.isConnected && load(), 4000);
    }

    async function remove(e) {
      const c = e.currentTarget;
      if (await confirm(tr('Gỡ Hub phụ?'), tr('Gỡ'), tr('Máy đó không nhận dữ liệu mới nữa và không thay được Hub này. Muốn có lại thì phải cài lại.'))) await run(c, async () => { s = await api('DELETE', '/api/second'); draw(); }, tr('Đã gỡ Hub phụ'));
    }

    async function change(e) {
      const c = e.currentTarget, from = s.machine;
      if (!await confirm(tr('Chuyển sang Hub phụ?'), tr('Chuyển'), tr('Camera và thông báo ngắt khoảng nửa phút. Không mất dữ liệu. Máy này trở thành Hub phụ, và bạn chuyển ngược lại được.'), false)) return;
      await run(c, async () => {
        await api('POST', '/api/second/switch');
        moving = tr('Đang chuyển. Trang này tự nối lại.');
        draw();
        for (const start = Date.now(); ; ) {
          await new Promise(done => setTimeout(done, 2000));
          const now = await api('GET', '/api/second').catch(() => undefined);
          if (now?.machine !== undefined && (now.machine !== from || Date.now() - start > 9e4)) { // it comes back here only when the other one did not take over
            s = now;
            break;
          }
          if (Date.now() - start > 18e4) break;
        }
        moving = '';
        if (el.isConnected) draw();
        toast(s.machine === from ? tr('Chưa chuyển được, Hub cũ vẫn chạy.') : tr('Đã chuyển sang Hub phụ'), s.machine === from);
        load();
      });
    }

    function add() {
      const shared = h('input', { type: 'text', inputMode: 'decimal', spellcheck: false, required: true, value: s.address || s.suggest }), go = h('button', { className: 'primary' }, tr('Tạo lệnh cài'));
      const box = dialog(tr('Thêm Hub phụ'), h('form', { className: 'stack', onsubmit: e => {
        e.preventDefault();
        run(go, async () => { s = await api('POST', '/api/second', { address: shared.value }); box.close(); draw(); install(); });
      } }, h('p', {}, tr('Cần một máy cùng loại với Hub này, ví dụ Raspberry Pi 4 bản 64-bit, cắm dây vào cùng router và luôn bật.')),
      field(tr('Địa chỉ dùng chung'), shared, tr('Hub nào đang chạy thì giữ địa chỉ này, nên chuyển Hub không phải sửa router. Chọn số mà router không cấp cho máy khác.')), h('div', { className: 'row end' }, go)));
    }

    function install() {
      const live = h('div', {}, h('p', { className: 'loading', role: 'status' }, tr('Đang chờ máy mới nối về.')));
      let turn;
      const box = dialog(tr('Cài Hub phụ'), h('div', { className: 'stack' }, h('ol', { className: 'big-steps' },
        h('li', {}, h('strong', {}, tr('Đổi trong router')), h('p', {}, tr`Ở mục mở cổng, đổi địa chỉ nhận cổng ${s.port} từ ${s.machine} thành địa chỉ này. Chỉ làm một lần.`), h('code', { className: 'command' }, s.address), copyButton(tr('Sao chép địa chỉ'), s.address)),
        h('li', {}, h('strong', {}, tr('Dán lệnh vào máy mới')), h('p', {}, tr('Lệnh mang khoá của máy chủ, dùng một lần trong 1 giờ. Đừng gửi cho ai.')), h('code', { className: 'command' }, s.command), copyButton(tr('Sao chép lệnh'), s.command)),
        h('li', {}, h('strong', {}, tr('Chờ chép xong')), h('p', {}, tr('Có thể đóng cửa sổ này, việc chép vẫn chạy tiếp.')))), live), () => { clearTimeout(turn); load(); });
      const look = async () => {
        const now = await api('GET', '/api/second').catch(() => undefined);
        if (!box.isConnected) return;
        if (now && now.state !== 'waiting' && now.state !== 'none') {
          s = now;
          live.replaceChildren(now.state === 'ready' ? h('p', { className: 'told ok', role: 'status' }, icon('check'), h('span', {}, tr('Hub phụ đã sẵn sàng.'))) : h('p', { className: 'loading', role: 'status' }, LOOKS[now.state][2](now)));
          if (now.state === 'ready') return;
        }
        turn = setTimeout(look, 3000);
      };
      turn = setTimeout(look, 3000);
    }

    return { el, load };
  };
}
