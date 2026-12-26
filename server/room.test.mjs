// The measuring behind "Quét phòng" in web/room.js: aiming a phone at the corners must give back the room.
import assert from 'node:assert/strict';
import test from 'node:test';
import { forward, outline, pose, targets } from './web/room.js';

const height = 1.4, ceiling = 2.7, arm = 0.3, deg = 180 / Math.PI;
/** The sensor values of an upright phone that points from the middle of the room at (x, y, z). */
const at = (x, y, z) => pose({ alpha: Math.atan2(-x, -z) * deg, beta: 90 + Math.atan2(y - height, Math.hypot(x, z) - arm) * deg, gamma: 0 });

test('the phone points where it is held', () => {
  const near = (v, x, y, z) => assert.ok(Math.hypot(v.x - x, v.y - y, v.z - z) < 1e-9, JSON.stringify(v));
  near(forward(pose({ alpha: 0, beta: 90, gamma: 0 })), 0, 0, -1);
  near(forward(pose({ alpha: 90, beta: 90, gamma: 0 })), -1, 0, 0);
  near(forward(pose({ alpha: 0, beta: 0, gamma: 0 })), 0, -1, 0);
});

test('corners in any order, one of them by its ceiling, give the room', () => {
  const room = [[-1.7, -2.6], [2.3, -2.6], [2.3, 2.4], [-1.7, 2.4]], order = [2, 0, 3, 1];
  const corners = order.map((n, i) => ({ q: at(room[n][0], i === 2 ? ceiling : 0, room[n][1]), up: i === 2 }));
  const got = outline({ height, corners, top: at(room[2][0], ceiling, room[2][1]) });
  assert.ok(Math.abs(got.ceiling - ceiling) < 1e-6);
  assert.deepEqual(got.points.map(p => p.map(v => +v.toFixed(6))), room);
});

test('corners on one side only are no room', () => {
  const corners = [[1, -1], [2, 0], [1, 1]].map(([x, z]) => ({ q: at(x, 0, z), up: false }));
  assert.equal(outline({ height, corners, top: at(1, ceiling, -1) }), null);
});

test('the photos go all the way around', () => {
  const level = targets(960, 1280, 1).filter(d => d.y > 0).map(d => Math.atan2(d.x, -d.z)).sort((a, b) => a - b);
  assert.ok(level.length >= 9 && level.every((a, i) => !i || a - level[i - 1] < 41 / deg));
});
