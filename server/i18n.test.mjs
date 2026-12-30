// Every text in the page goes through tr, and every tr has an English version.
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { test } from 'node:test';

const english = JSON.parse(readFileSync(new URL('./web/en.json', import.meta.url)));
const vietnamese = /[ăâđêôơưà-ýạ-ỹ]/i, own = new Set(['Tiếng Việt', 'Ngôn ngữ, Language']); // the names of the languages

/** Lists the strings of a script with what stands before each. It knows comments, quotes and nested templates. */
function strings(code) {
  const found = [];
  let i = 0;
  function script(end) {
    for (; i < code.length && code[i] !== end; i++) {
      if (code.startsWith('//', i) && code[i - 1] !== ':') i = code.indexOf('\n', i);
      else if (code.startsWith('/*', i)) i = code.indexOf('*/', i) + 1;
      else if (code[i] === '{') { i++; script('}'); }
      else if ('\'"'.includes(code[i])) {
        const quote = code[i], from = i++;
        while (code[i] !== quote) i += code[i] === '\\' ? 2 : 1;
        found.push([code.slice(from + 1, i), /\btr\($/.test(code.slice(0, from).slice(-4))]);
      } else if (code[i] === '`') {
        const wrapped = /\btr$/.test(code.slice(i - 3, i));
        let text = '', n = 0;
        for (i++; code[i] !== '`'; i++) {
          if (code.startsWith('${', i)) { text += `{${n++}}`; i += 2; script('}'); } else text += code[i];
        }
        found.push([text, wrapped]);
      }
    }
  }
  script();
  return found;
}

test('every text has an English version', () => {
  let checked = 0;
  for (const file of ['app.js', 'house.js', 'scan.js', 'room.js', 'guide.js', 'homes.js', 'spokes.js', 'second.js', 'children.js', 'automations.js', 'faces.js', 'people.js', 'floating.js', 'manage.js', 'things.js', 'label.js', 'qr.js']) {
    for (const [text, wrapped] of strings(readFileSync(new URL(`./web/${file}`, import.meta.url), 'utf8'))) {
      if (wrapped) { checked++; assert.ok(text in english, `${file}: no English for "${text}"`); }
      else assert.ok(!vietnamese.test(text) || own.has(text), `${file}: "${text}" is not wrapped in tr`);
    }
  }
  assert.ok(checked > 700, `only ${checked} texts were found`);
  for (const [key, value] of Object.entries(english)) {
    for (const form of value.split('|')) assert.deepEqual(form.match(/\{\d\}/g)?.toSorted() ?? [], key.match(/\{\d\}/g)?.toSorted() ?? [], key);
  }
});
