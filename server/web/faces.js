// Taking the pictures a face is remembered by. The counter does it for customers, Nhận diện for the household.
import { tr } from './i18n.js';

export default function facesOf({ h, button, api, run, confirm, dialog }) {
  /**
   * who: { name, faces }, url: where the faces are kept, consents: [value, words] of which one has to be ticked before the first picture,
   * seen: pictures of cameras that may do, once somebody looked at them, notes: more to say, loses: what taking it back means.
   */
  return ({ who, url, consents, seen = [], notes = [], loses, done }) => {
    let agreed = '';
    const picked = new Set(seen);
    const file = h('input', { type: 'file', accept: 'image/*', hidden: true, onchange: () => { if (file.files[0]) run(shoot, () => send(file.files[0])).finally(() => { file.value = ''; }); } });
    file.setAttribute('capture', 'user');
    const shoot = button('camera', tr('Chụp khuôn mặt'), () => file.click(), { className: seen.length ? '' : 'primary' }), use = seen.length > 0 && button('check', tr('Nhớ từ ảnh này'), () => run(use, () => keep(`pictures=${[...picked].join('+')}`)), { className: 'primary' });
    const choose = seen.length > 0 && h('div', { className: 'stack' }, h('p', {}, tr`Ảnh từ camera. Bỏ chọn ảnh không phải ${who.name} hoặc không thấy mặt.`), h('div', { className: 'pick' }, seen.map((id, i) => {
      const input = h('input', { type: 'checkbox', checked: true, 'aria-label': tr`Ảnh ${i + 1}`, onchange: () => { picked[input.checked ? 'add' : 'delete'](id); allow(); } });
      return h('label', {}, h('img', { src: `/api/people/pictures/${id}`, alt: '' }), input);
    })));
    const told = h('p', { role: 'status' }), box = h('div', { className: 'stack' });
    const allow = () => { for (const b of [shoot, use]) if (b) b.disabled = !who.faces && !agreed || b === use && !picked.size; };
    const keep = async (query, body) => {
      const put = other => api('POST', `${url}?${[query, !who.faces && `agreed=${agreed}`, other && 'other=1'].filter(Boolean).join('&')}`, body);
      const got = await put().catch(async error => {
        if (error.code !== 'looks_like' || !await confirm(tr`Đây đúng là ${who.name}?`, tr('Đúng, là người khác'), `${error.message} ${tr('Nếu là hai người khác nhau, app nhớ cả hai và hỏi lại khi chưa chắc.')}`)) throw error;
        return put(true);
      });
      who.faces = got.faces;
      draw();
      await done();
    };
    const send = async picture => {
      const bitmap = await createImageBitmap(picture).catch(() => { throw new Error(tr('Không đọc được ảnh này. Hãy chụp lại.')); }), scale = Math.min(1, 1600 / Math.max(bitmap.width, bitmap.height));
      const canvas = h('canvas', { width: Math.round(bitmap.width * scale), height: Math.round(bitmap.height * scale) });
      canvas.getContext('2d').drawImage(bitmap, 0, 0, canvas.width, canvas.height);
      await keep('', await new Promise(ready => canvas.toBlob(ready, 'image/jpeg', .9)));
    };
    const tick = ([value, words], i, all) => {
      const input = h('input', { type: all.length > 1 ? 'radio' : 'checkbox', name: 'agreed', checked: agreed === value, onchange: () => { agreed = input.checked ? value : ''; allow(); } });
      return h('label', { className: 'row agree' }, input, h('span', {}, words));
    };
    const remove = button('trash-2', tr('Xoá khuôn mặt'), async () => { if (await confirm(tr`Xoá khuôn mặt của ${who.name}?`, tr('Xoá'), loses, true)) await run(remove, async () => { await api('DELETE', url); who.faces = 0; agreed = ''; draw(); await done(); }, tr('Đã xoá khuôn mặt')); }, { className: 'risky' });
    const draw = () => {
      told.replaceChildren(who.faces ? tr`Đã có ${who.faces} ảnh. ${who.faces < 3 ? tr('Nên có 3 ảnh: nhìn thẳng, hơi nghiêng trái, hơi nghiêng phải.') : tr('Vậy là đủ.')}` : tr('Chưa đăng ký khuôn mặt.'));
      box.replaceChildren(told, ...[!who.faces && choose, !who.faces && h('div', { className: 'stack' }, consents.map(tick)), ...notes, h('div', { className: 'row end wrap' }, who.faces > 0 && remove, shoot, !who.faces && use, file)].flat().filter(Boolean));
      allow();
    };
    draw();
    return dialog(tr`Khuôn mặt của ${who.name}`, box);
  };
}
