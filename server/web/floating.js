// The floating window: up to four cameras, over whatever else is on the screen. Chrome and Edge on a computer can open one.
import { tr } from './i18n.js';

// shortcut: every picture is an open connection, and HTTP/1.1 has six for a page; Caddy speaks HTTP/2. Join them if a proxy cannot.
const MOST = 4, KEPT = 'bv.floating', LAYOUT = 'bv.floating.layout', BAR = 40, GAP = 2;
const LAYOUTS = { '2x2': [2, 2], '4x1': [4, 1], '1x4': [1, 4] }; // columns, rows
export const canFloat = 'documentPictureInPicture' in window;

export default function floatingOf({ h, button, iconButton, toast, poll, state, livePlayer, sortedCameras, cameraHref }) {
  let win, tiles, grid, add, choices;
  const known = ids => ids.filter(id => state.cameras.some(c => c.id === id)).slice(0, MOST);
  const kept = () => { try { return known(JSON.parse(localStorage.getItem(KEPT)) ?? []); } catch { return []; } }; // a browser may refuse storage

  const layout = () => { try { return Object.hasOwn(LAYOUTS, localStorage.getItem(LAYOUT)) ? localStorage.getItem(LAYOUT) : ''; } catch { return ''; } };

  /** Columns, rows and the width of a picture for so many cameras: in the layout that was chosen, or until then in the one with the largest pictures. */
  function shape(count, chosen = layout()) {
    const list = chosen ? [LAYOUTS[chosen]] : Object.values(LAYOUTS);
    return list.flatMap(([across, down]) => {
      const cols = Math.min(across, count), rows = Math.min(down, count);
      return cols * rows <= count ? [[cols, rows]] : count === 2 ? [[2, 1], [1, 2]] : [[cols, rows]]; // two in 2 × 2 stand whichever way is larger
    }).map(([cols, rows]) => ({ cols, rows, width: Math.max(1, Math.floor(Math.min((win.innerWidth - (cols - 1) * GAP) / cols, (win.innerHeight - BAR - (rows - 1) * GAP) / rows * 16 / 9))) }))
      .reduce((best, x) => (x.width > best.width ? x : best));
  }
  function place() {
    const { cols, width } = shape(tiles.size);
    grid.style.gridTemplateColumns = `repeat(${cols}, ${width}px)`;
    for (const [key, el] of choices) el.setAttribute('aria-pressed', key === layout());
  }
  /** The window takes the shape of the layout, so that no black is left around the pictures. A browser may refuse. */
  function choose(key) {
    const { width } = shape(tiles.size);
    try { localStorage.setItem(LAYOUT, key); } catch {}
    const { cols, rows } = shape(tiles.size), frame = [win.outerWidth - win.innerWidth, win.outerHeight - win.innerHeight], { availWidth, availHeight } = win.screen;
    const w = Math.floor(Math.min(Math.max(width, 240), (availWidth * 0.9 - frame[0]) / cols, (availHeight * 0.9 - frame[1] - BAR) / rows * 16 / 9));
    try { win.resizeTo(w * cols + (cols - 1) * GAP + frame[0], Math.ceil(w * 9 / 16) * rows + (rows - 1) * GAP + BAR + frame[1]); } catch {}
    place();
  }

  function changed() {
    try { localStorage.setItem(KEPT, JSON.stringify([...tiles.keys()])); } catch {}
    draw();
  }
  function draw() {
    const rest = sortedCameras().filter(c => !tiles.has(c.id));
    add.replaceChildren(h('option', { value: '' }, tr('Thêm camera')), ...rest.map(c => h('option', { value: c.id }, c.name)));
    add.hidden = tiles.size === MOST || !rest.length;
    place();
  }
  function put(id) {
    const { name } = state.cameras.find(c => c.id === id), player = livePlayer(`/api/cameras/${encodeURIComponent(id)}`, () => '', true, id, win);
    player.el.append(button('', name, () => { location.hash = cameraHref(id); focus(); }, { className: 'swap', 'aria-label': tr`Mở ${name}`, title: tr`Mở ${name}` }),
      iconButton('x', tr`Đóng ${name}`, () => { drop(id); if (tiles.size) changed(); else win.close(); }));
    tiles.set(id, player);
    grid.append(player.el);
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
    try { win = await documentPictureInPicture.requestWindow({ width: 642, height: 402 }); } catch { return toast(tr('Trình duyệt chưa mở được cửa sổ nổi. Hãy bấm lại.'), true); }
    const mine = win, page = win.document;
    tiles = new Map();
    add = h('select', { 'aria-label': tr('Thêm camera'), onchange: () => { if (add.value && tiles.size < MOST) { put(add.value); changed(); } } });
    grid = h('div', { className: 'four' });
    choices = Object.keys(LAYOUTS).map(key => {
      const [cols, rows] = LAYOUTS[key], name = { '2x2': tr('Bố cục 2 × 2'), '4x1': tr('Bố cục 4 × 1, một hàng ngang'), '1x4': tr('Bố cục 1 × 4, một cột dọc') }[key];
      return [key, button('', `${cols} × ${rows}`, () => choose(key), { 'aria-label': name, title: name })];
    });
    page.documentElement.lang = document.documentElement.lang;
    page.title = 'Buddy Vision';
    page.head.append(...[...document.querySelectorAll('link[rel=stylesheet]')].map(l => h('link', { rel: 'stylesheet', href: l.href })));
    page.body.className = 'floating';
    page.body.append(grid, h('div', { className: 'bar' }, add, choices.map(([, el]) => el)));
    win.addEventListener('resize', place);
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
