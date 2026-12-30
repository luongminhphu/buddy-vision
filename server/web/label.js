// Adding cameras by the QR code on their labels. The picture stays on the device; only the text of the code goes to the server.
import { icon } from './icons.js';
import { tr } from './i18n.js';
import { readQR } from './qr.js';

const SIDE = 900; // points of the picture that is searched: enough for a label, and quick on a phone

/** `kit` are the parts of app.js that this needs. */
export const labels = ({ h, api, run, button, field, helpLink }) => () => {
  const video = h('video', { muted: true, playsInline: true, autoplay: true }), stage = h('div', { className: 'stage', hidden: true }, video, h('span', { className: 'aim', 'aria-hidden': 'true' }));
  const say = h('p', { role: 'status' }), lamp = button('lightbulb', tr('Bật đèn'), light, { hidden: true }), done = h('div', { className: 'found' });
  const file = h('input', { type: 'file', accept: 'image/*', hidden: true, onchange: () => { const [f] = file.files; file.value = ''; if (f) run(pick, () => photo(f)); } }), pick = button('camera', tr('Dùng ảnh tem'), () => file.click());
  const el = h('div', { className: 'stack capture by-label', hidden: true }, stage, say, h('div', { className: 'row' }, lamp, pick, file, helpLink('label')), done);
  const seen = new Set(), canvas = document.createElement('canvas'), pen = canvas.getContext('2d', { willReadFrequently: true });
  const HINT = tr('Đưa mã QR trên tem vào khung. Quét xong một camera thì quét tiếp camera khác.');
  let stream, detector, turn = 0, lit = false;

  /** Searches a square part of a picture. */
  function look(source, x, y, side) {
    canvas.width = canvas.height = Math.min(SIDE, Math.round(side));
    pen.drawImage(source, x, y, side, side, 0, 0, canvas.width, canvas.height);
    return readQR(pen.getImageData(0, 0, canvas.width, canvas.height));
  }

  async function start() {
    const mine = ++turn;
    el.hidden = false;
    say.textContent = tr('Đang mở camera của thiết bị này.');
    let got;
    try {
      got = await navigator.mediaDevices.getUserMedia({ audio: false, video: { facingMode: { ideal: 'environment' }, width: { ideal: 2560 }, height: { ideal: 1440 } } });
    } catch {
      if (mine === turn) say.textContent = tr('Không mở được camera. Hãy cho phép trong cài đặt trình duyệt, hoặc bấm Dùng ảnh tem để chụp.');
      return;
    }
    if (mine !== turn) return got.getTracks().forEach(t => t.stop());
    stream = got;
    const [track] = stream.getVideoTracks(), able = track.getCapabilities?.() ?? {};
    if (able.zoom?.max > 1) track.applyConstraints({ advanced: [{ zoom: Math.min(2, able.zoom.max) }] }).catch(() => {}); // a small code is sharp only from further away
    lamp.hidden = !able.torch;
    stage.hidden = false;
    say.textContent = HINT;
    video.srcObject = stream;
    await video.play().catch(() => {});
    detector = await window.BarcodeDetector?.getSupportedFormats().then(all => all.includes('qr_code') && new BarcodeDetector({ formats: ['qr_code'] })).catch(() => undefined);
    for (let n = 0; mine === turn; n++) {
      const text = video.videoWidth && !document.hidden && await read(n);
      if (mine !== turn) return;
      if (text) take(text);
      await new Promise(next => setTimeout(next, 120)); // leaves the page time to answer
    }
  }

  async function read(n) {
    if (detector) {
      try { return (await detector.detect(video))[0]?.rawValue; } catch { detector = undefined; } // some phones have it in name only
    }
    const w = video.videoWidth, hh = video.videoHeight, side = Math.min(w, hh) * (n & 1 ? 1 : .55); // the middle in full detail, then all of it
    return look(video, (w - side) / 2, (hh - side) / 2, side);
  }

  function stop() {
    turn++;
    stream?.getTracks().forEach(t => t.stop());
    stream = undefined;
    lit = false;
    el.hidden = stage.hidden = lamp.hidden = true;
  }

  async function light() {
    lit = !lit;
    await stream?.getVideoTracks()[0].applyConstraints({ advanced: [{ torch: lit }] }).catch(() => { lit = false; });
    lamp.lastChild.textContent = lit ? tr('Tắt đèn') : tr('Bật đèn');
  }

  async function photo(f) {
    let picture;
    try { picture = await createImageBitmap(f); } catch { say.textContent = tr('Không mở được ảnh này. Hãy chọn ảnh khác.'); return; }
    const { width: w, height: hh } = picture, short = Math.min(w, hh), long = Math.max(w, hh);
    let text;
    for (const side of [short, short / 2, short / 3]) for (let at = 0; !text && at < 25; at++) { // squares that overlap by half, from the whole picture to its parts
      const across = Math.ceil((w - side) / side * 2) + 1, down = Math.ceil((hh - side) / side * 2) + 1;
      if (at >= across * down) break;
      text = look(picture, Math.min(at % across * side / 2, w - side), Math.min(Math.floor(at / across) * side / 2, hh - side), side);
    }
    picture.close();
    if (!text) { say.textContent = long < 300 ? tr('Ảnh này quá nhỏ. Hãy chọn ảnh khác.') : tr('Chưa đọc được mã trong ảnh. Hãy chụp gần, rõ và đủ sáng hơn.'); return; }
    seen.delete(text); // chosen on purpose, also when it is the same again
    take(text);
  }

  /** One label, from its first reading until the camera is here. */
  function take(text) {
    if (seen.has(text)) return;
    seen.add(text);
    navigator.vibrate?.(40);
    const item = h('div', { className: 'item of-label' });
    let last = {};
    async function send(control, more) {
      if (!control) item.replaceChildren(h('p', { className: 'loading', role: 'status' }, tr('Đã đọc tem. Đang tìm camera trong mạng.')));
      let failed;
      const got = await run(control, async () => {
        try { return await api('POST', '/api/cameras/label', { text, url: last.url ?? '', ...more }); } catch (error) { failed = error.message; }
      });
      if (got?.state === 'unknown') { item.remove(); say.textContent = got.message; return; }
      if (got) last = got;
      say.textContent = stream ? HINT : '';
      draw(failed);
    }
    function draw(failed) {
      const ok = !failed && ['added', 'here'].includes(last.state), again = button('refresh-cw', tr('Thử lại'), () => { last = {}; send(); });
      const key = !failed && last.ask && h('input', { type: last.state === 'new' ? 'text' : 'password', autocomplete: 'off', autocapitalize: 'none', spellcheck: false, required: true });
      item.replaceChildren(h('p', { className: ok ? 'told ok' : 'told', role: failed ? 'alert' : 'status' }, icon(ok ? 'check' : failed ? 'triangle-alert' : 'cctv'), h('span', {}, last.name && h('strong', {}, last.name), ' ', failed ?? last.message)));
      if (ok) return;
      if (failed || ['away', 'closed'].includes(last.state)) item.append(h('div', { className: 'row' }, again));
      else if (last.state === 'choose') item.append(h('ul', { className: 'ways' }, last.choices.map(c => h('li', {}, h('button', { type: 'button', onclick: e => { last.url = c.url; send(e.currentTarget); } }, icon('cctv'), h('span', {}, h('strong', {}, c.name || c.host), h('small', {}, c.host)))))));
      else item.append(h('form', { className: 'stack', onsubmit: e => { e.preventDefault(); send(e.submitter, { password: key ? key.value : '', new: last.state === 'new' }); } },
        key && field(last.state === 'new' ? tr('Mật khẩu mới') : tr('Mật khẩu'), key), h('div', { className: 'row end' }, h('button', { className: 'primary' }, last.state === 'new' ? tr('Đặt mật khẩu và thêm') : tr('Thêm camera')))));
    }
    done.prepend(item);
    send();
  }

  return { el, start, stop };
};
