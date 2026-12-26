import { readFileSync } from 'node:fs';
import { test } from 'node:test';
import assert from 'node:assert/strict';

const source = readFileSync(new URL('web/app.js', import.meta.url), 'utf8').match(/^function across\([\s\S]*?^}/m)[0];
const across = new Function(`${source}; return across;`)();

test('camera pictures fill the width without a hole when they can', () => {
  for (const [count, width, columns] of [[6, 1700, 6], [6, 1150, 3], [6, 300, 1], [2, 1700, 2], [1, 1700, 1], [7, 1000, 4], [3, 500, 2], [8, 1300, 4], [8, 1850, 4], [12, 1600, 6]]) assert.equal(across(count, width), columns, `${count} in ${width}`);
});
