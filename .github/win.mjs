import { execSync } from 'node:child_process';
import { writeFileSync, readFileSync } from 'node:fs';
const get = (src, name) => { const i = src.indexOf('function connectCommand'); const f = src.slice(i, src.indexOf('\n}\n', i) + 2); const c = src.match(/^const FIND_CLAUDE = .*$/m)?.[0] ?? ''; return new Function(`${c}\n${f}\nreturn connectCommand('windows', {url:'http://127.0.0.1:18080/mcp', key:'bvd_TESTKEY'})`)(); };
writeFileSync('old.ps1', get(execSync('git show d2372f9:server/web/app.js', { maxBuffer: 1e8 }).toString()));
writeFileSync('new.ps1', get(readFileSync('server/web/app.js', 'utf8')));
