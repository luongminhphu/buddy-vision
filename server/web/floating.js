// The floating window: up to four cameras, over whatever else is on the screen. Chrome and Edge on a computer can open one.
import { tr } from './i18n.js';

// shortcut: every picture is an open connection, and HTTP/1.1 has six for a page; Caddy speaks HTTP/2. Join them if a proxy cannot.
const MOST = 4, KEPT = 'bv.floating';
export const canFloat = 'documentPictureInPicture' in window;

export default function floatingOf({ h, button, iconButton, toast, poll, state, livePlayer, sortedCameras, cameraHref }) {
  let win, tiles, grid, add;
  const known = ids => ids.filter(id => state.cameras.some(c => c.id === id)).slice(0, MOST);
  const kept = () => { try { return known(JSON.parse(localStorage.getItem(KEPT)) ?? []); } catch { return []; } }; // a browser may refuse storage

  function changed() {
    try { localStorage.setItem(KEPT, JSON.stringify([...tiles.keys()])); } catch {}
    draw();
  }
  function draw() {
    const rest = sortedCameras().filter(c => !tiles.has(c.id));
    add.replaceChildren(h('option', { value: '' }, tr('Thêm camera')), ...rest.map(c => h('option', { value: c.id }, c.name)));
    add.hidden = tiles.size === MOST || !rest.length;
    grid.dataset.count = tiles.size;
  }
  function put(id) {
    const { name } = state.cameras.find(c => c.id === id), player = livePlayer(`/api/cameras/${encodeURIComponent(id)}`, () => '', true, id, win);
    player.el.append(button('', name, () => { location.hash = cameraHref(id); focus(); }, { className: 'swap', 'aria-label': tr`Mở ${name}`, title: tr`Mở ${name}` }),
      iconButton('x', tr`Đóng ${name}`, () => { drop(id); if (tiles.size) changed(); else win.close(); }));
    tiles.set(id, player);
    add.before(player.el);
  }
  function drop(id) {
    tiles.get(id).stop();
    tiles.get(id).el.remove();
    tiles.delete(id);
  }

  /** Told whenever the state was asked for: covers, cameras that came back or are gone, and the look. */
  function tick() {
    if (!win) return;
    Object.assign(win.document.documentElement.dataset, { accent: state.layout.accent, theme: state.layout.theme });
    const before = tiles.size;
    for (const [id, player] of tiles) {
      const cam = state.cameras.find(c => c.id === id);
      if (!cam) { drop(id); continue; }
      player.cover();
      const gone = state.offline || !!cam.offline;
      if (player.away && !gone) player.wake();
      player.away = gone;
    }
    if (!tiles.size) win.close(); else if (tiles.size !== before) draw();
  }

  async function open(ids) {
    try { win = await documentPictureInPicture.requestWindow({ width: 640, height: 360 }); } catch { return toast(tr('Trình duyệt chưa mở được cửa sổ nổi. Hãy bấm lại.'), true); }
    const mine = win, page = win.document;
    tiles = new Map();
    add = h('select', { 'aria-label': tr('Thêm camera'), onchange: () => { if (add.value && tiles.size < MOST) { put(add.value); changed(); } } });
    grid = h('main', { className: 'four' }, add);
    page.documentElement.lang = document.documentElement.lang;
    page.title = 'Buddy Vision';
    page.head.append(...[...document.querySelectorAll('link[rel=stylesheet]')].map(l => h('link', { rel: 'stylesheet', href: l.href })));
    page.body.className = 'floating';
    page.body.append(grid);
    ids.forEach(put);
    changed();
    tick();
    // The app's own page sleeps while it is out of sight; this window does not, so its clock keeps covers and sign-outs known.
    win.setInterval(async () => { if (document.hidden) await poll(); tick(); }, 5000);
    win.addEventListener('pagehide', () => {
      if (win !== mine) return;
      tiles.forEach(p => p.stop());
      win = undefined;
      dispatchEvent(new Event('floated'));
    });
    dispatchEvent(new Event('floated'));
  }

  return {
    tick,
    on: () => !!win,
    close: () => win?.close(),
    /** With the cameras of last time, or else the first ones that can be seen now. */
    start() { const last = kept(); return open(last.length ? last : known(sortedCameras().toSorted((a, b) => !!(a.offline || a.private) - !!(b.offline || b.private)).map(c => c.id))); },
    /** These cameras, beside those that float already. */
    show(ids) {
      if (!win) return open(known(ids));
      const fresh = ids.filter(id => !tiles.has(id));
      fresh.slice(0, MOST - tiles.size).forEach(put);
      changed();
      if (fresh.some(id => !tiles.has(id))) toast(tr('Cửa sổ nổi đã đủ 4 camera. Hãy đóng bớt một camera trong đó.'));
    },
  };
}
