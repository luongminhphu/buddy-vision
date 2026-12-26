import { test } from 'node:test';
import assert from 'node:assert/strict';
import { readFile } from 'node:fs/promises';

// A function of ours called `history` once hid the browser's own, and pages failed.
test('app.js hides no global that it uses', async () => {
  const code = await readFile(new URL('web/app.js', import.meta.url), 'utf8');
  const ours = [...code.matchAll(/^(?:export )?(?:async )?(?:function\*?|const|let|class) (\w+)/gm)].map(m => m[1]);
  assert.ok(ours.length > 100);
  assert.deepEqual(ours.filter(name => ['history', 'location', 'navigator', 'screen', 'event', 'status', 'open', 'close', 'print', 'stop', 'focus', 'fetch'].includes(name)), []);
});
