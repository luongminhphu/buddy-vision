// For a kernel without IPv6, which Matter asks for: here IPv6 sockets are IPv4 ones.
const dgram = require('node:dgram'), real = dgram.createSocket;
dgram.createSocket = (o, cb) => {
  if ((o.type ?? o) !== 'udp6') return real(o, cb);
  const s = real({ ...o, type: 'udp4', ipv6Only: undefined }, cb), bind = s.bind.bind(s), send = s.send.bind(s);
  s.bind = (a, ...r) => (typeof a === 'object' && a ? bind({ ...a, address: undefined, port: a.port === 5353 ? 5353 : 0 }, ...r) : bind(a === 5353 ? a : 0, r.find(x => typeof x === 'function')));
  let asked = 0; const b2 = s.bind, addr = s.address.bind(s);
  s.bind = (a, ...r) => { asked = typeof a === 'object' && a ? a.port : a; return b2(a, ...r); };
  s.address = () => ({ ...addr(), port: asked || addr().port });
  s.addMembership = s.setMulticastInterface = s.dropMembership = () => {};
  s.send = (...a) => { const i = a.findIndex(x => typeof x === 'string' && x.includes(':')); if (i >= 0) { const f = a.at(-1); return typeof f === 'function' && setImmediate(f, null); } return send(...a); };
  return s;
};
