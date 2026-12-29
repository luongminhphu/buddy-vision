import { execSync } from 'node:child_process';
import { writeFileSync, readFileSync } from 'node:fs';
const get = src => { src = src.replaceAll('\r', ''); const i = src.indexOf('function connectCommand'), f = src.slice(i, src.indexOf('\n}\n', i) + 2), c = src.match(/^const FIND_CLAUDE = .*$/m)?.[0] ?? ''; return new Function(`${c}\n${f}\nreturn connectCommand(${JSON.stringify(process.argv[2] ?? 'windows')}, {url:'http://127.0.0.1:18080/mcp', key:'bvd_TESTKEY'})`)(); };
writeFileSync('old.ps1', get(execSync('git show d2372f9:server/web/app.js', { maxBuffer: 1e8 }).toString()));
writeFileSync('new.ps1', get(readFileSync('server/web/app.js', 'utf8')));
