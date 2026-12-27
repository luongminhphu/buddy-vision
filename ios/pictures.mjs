// Draws the pictures of Trợ giúp for the iPhone app from the web's own (server/web/guide.js), light and dark, in both languages.
// Run after a change there: node ios/pictures.mjs. It needs Playwright and, for smaller files, Pillow.
import { createServer } from 'node:http';
import { createRequire } from 'node:module';
import { mkdirSync, readFileSync, rmSync, writeFileSync } from 'node:fs';
import { execFileSync } from 'node:child_process';
const { chromium } = createRequire(import.meta.url)('playwright');
const web = new URL('../server/web/', import.meta.url), out = new URL('BuddyVision/Assets.xcassets/Guide/', import.meta.url).pathname;

/** Where the phone differs from the browser. Each must still be there, or the web has changed. */
const CHANGES = [
  ["press(155, 32, tr('Thêm camera'), { main: true, name: 'plus', tapped: true })", "disc('plus', 196, 33, 11) + tap(202, 42)"],
  ["tr('Chọn camera'), { name: 'cctv', tapped: true }", "tr('Được xem'), { name: 'cctv', tapped: true }"],
  ["sign('eye', 194, 54, 13, ink)", 'flip(178, 46.5)'],
  ["sign('eye-off', 194, 112, 13, muted)", 'flip(178, 104.5, false)'],
  ["tr('Hiện ở menu chính')", "(tr('Nhà') === 'Nhà' ? 'Hiện ở trang Nhà' : 'Show on Home')"],
  ["paths['mouse-pointer-2']}</g>`", "FINGER}</g>`"],
  // The longer name of the button fits its box.
  ["seen(32, 44, 100, person(80, 82, 1.1)) + words(32, 112, 100) + typed(138, 54, 78, tr('Thêm khung nhỏ')) + tap(198, 68)", "seen(32, 44, 84, person(80, 82, 1.1)) + words(32, 103, 84) + typed(122, 54, 92, tr('Thêm khung nhỏ')) + tap(204, 70)"],
  // Two small pictures at the left, and two cameras in the floating window.
  ["seen(24, 20, 192, person(40, 82, 1.2)) + [26, 58, 90].map((y, i) => box(161, y - 1.5, 51, 30, paper, 5) + seen(162.5, y, 48,", "seen(24, 20, 192, person(120, 82, 1.2)) + [58, 90].map((y, i) => box(28, y - 1.5, 51, 30, paper, 5) + seen(29.5, y, 48,"],
  ["tap(188, 76)", "tap(55, 108)"],
  ["box(100, 60, 118, 70, '#000', 6) + [[102, 62], [160, 62], [102, 96], [160, 96]]", "box(138, 44, 80, 90, '#000', 6) + [[140, 46], [140, 90]]"],
  ["seen(x, y, 56, i % 3 ? '' : person(80, 82, 1.5), { dark: i === 2 })", "seen(x, y, 76, i ? '' : person(80, 82, 1.5))"],
];
/** Only for the browser: undoing an option, adding the site to the Home Screen, and what is pressed inside the floating window. */
const SKIP = ['advanced-5', 'no-notifications-2', 'several-3', 'several-4'];
/** A pointing hand from Lucide, like the rest of the icons. */
const FINGER = 'const FINGER = `<path d="M18 11V9.500a2 2 0 0 0-4 0a2 2 0 0 0-4 0V4a2 2 0 0 0-4 0v10l-1.700-1.700a2 2 0 0 0-2.830 2.820l3.600 3.600C6.500 21.200 8.200 22 11 22h3a8 8 0 0 0 8-8v-3a2 2 0 0 0-4 0"/>`;\n';

let guide = readFileSync(new URL('guide.js', web), 'utf8');
for (const [from, to] of CHANGES) {
  if (!guide.includes(from)) throw Error(`guide.js no longer has: ${from}`);
  guide = guide.replace(from, to);
}
const page = '<!doctype html><link rel=stylesheet href=app.css><style>body{background:none}svg{width:960px!important;height:600px!important}</style><main></main>';
const server = createServer((q, a) => {
  const name = q.url.slice(1).split('?')[0];
  a.setHeader('Content-Type', name.endsWith('.js') ? 'text/javascript' : name.endsWith('.css') ? 'text/css' : name.endsWith('.json') ? 'application/json' : 'text/html; charset=utf-8');
  a.end(!name ? page : name === 'guide.js' ? FINGER + guide : name === 'favicon.ico' ? '' : readFileSync(new URL(name, web)));
}).listen(0);
const origin = `http://localhost:${server.address().port}/`;

rmSync(out, { recursive: true, force: true });
mkdirSync(out, { recursive: true });
writeFileSync(`${out}Contents.json`, '{"info": {"author": "xcode", "version": 1}}\n');
const browser = await chromium.launch(), drawn = {};
for (const lang of ['vi', 'en']) for (const theme of ['light', 'dark']) {
  const context = await browser.newContext({ colorScheme: theme, viewport: { width: 960, height: 600 } });
  await context.addCookies([{ name: 'bv_lang', value: lang, url: origin }]);
  const tab = await context.newPage();
  await tab.goto(origin);
  const ids = await tab.evaluate(async () => (window.guide = await import('./guide.js')).HELP.flatMap(g => g[2]).flatMap(t => t.shots.map((_, i) => [t.id, i])));
  for (const [id, i] of ids) {
    if (SKIP.includes(`${id}-${i}`)) continue;
    await tab.evaluate(([id, i]) => document.querySelector('main').replaceChildren(guide.draw(guide.topic(id).shots[i])), [id, i]);
    (drawn[`guide-${id}-${i}`] ??= {})[lang + theme] = await tab.locator('svg').screenshot();
  }
}
await browser.close();
server.close();

const save = (name, light, dark) => {
  mkdirSync(`${out}${name}.imageset`);
  writeFileSync(`${out}${name}.imageset/light.png`, light);
  writeFileSync(`${out}${name}.imageset/dark.png`, dark);
  writeFileSync(`${out}${name}.imageset/Contents.json`, JSON.stringify({ images: [{ idiom: 'universal', filename: 'light.png' }, { idiom: 'universal', filename: 'dark.png', appearances: [{ appearance: 'luminosity', value: 'dark' }] }], info: { author: 'xcode', version: 1 } }) + '\n');
};
for (const [name, all] of Object.entries(drawn)) {
  save(name, all.vilight, all.vidark);
  if (!all.vilight.equals(all.enlight)) save(`${name}-en`, all.enlight, all.endark); // most have no words in them
}
execFileSync('python3', ['-c', `import glob,sys
from PIL import Image
for f in glob.glob(sys.argv[1]+'*/*.png'): Image.open(f).convert('RGB').quantize(96, dither=Image.Dither.NONE).save(f, optimize=True)`, out]);
