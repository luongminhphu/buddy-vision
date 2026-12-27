import { test } from 'node:test';
import assert from 'node:assert/strict';
import { readFile, readdir } from 'node:fs/promises';
import { spawnSync } from 'node:child_process';

// A function of ours called `history` once hid the browser's own, and pages failed.
test('app.js hides no global that it uses', async () => {
  const code = await readFile(new URL('web/app.js', import.meta.url), 'utf8');
  const ours = [...code.matchAll(/^(?:export )?(?:async )?(?:function\*?|const|let|class) (\w+)/gm)].map(m => m[1]);
  assert.ok(ours.length > 100);
  assert.deepEqual(ours.filter(name => ['history', 'location', 'navigator', 'screen', 'event', 'status', 'open', 'close', 'print', 'stop', 'focus', 'fetch'].includes(name)), []);
});

// One bracket too many leaves an empty page, and no other test would notice.
test('every file of the page can be read by a browser', async () => {
  const dir = new URL('web/', import.meta.url);
  for (const file of (await readdir(dir)).filter(f => f.endsWith('.js'))) {
    const { status, stderr } = spawnSync(process.execPath, ['--input-type=module', '--check'], { input: await readFile(new URL(file, dir)) });
    assert.equal(status, 0, `${file}: ${stderr}`);
  }
});
