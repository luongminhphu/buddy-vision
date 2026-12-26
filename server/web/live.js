/**
 * Plays the server's near-real-time stream: one answer that never ends, with every frame the moment it arrives.
 * It stays as close to the camera as the network allows, and says so when the network does not.
 */
const Source = globalThis.ManagedMediaSource ?? globalThis.MediaSource; // the first is Safari on an iPhone
export const supported = !!Source;

const CLOSE = 0.12, FAR = 1; // seconds kept in hand: at best, and on an uneven network

/** `lost` is told once why the stream ended: 'type' (this browser cannot), 'slow' (the network cannot) or 'ended'. */
export function playNow(video, url, lost) {
  const stop = new AbortController(), media = new Source(), address = URL.createObjectURL(media);
  let over = false, hand = CLOSE, base = Infinity, late = 0, calm = performance.now(), buffer, queue = [];
  const destroy = () => {
    if (over) return;
    over = true;
    stop.abort();
    clearInterval(timer);
    video.removeEventListener('waiting', waiting);
    video.playbackRate = 1;
    URL.revokeObjectURL(address);
  };
  const end = why => { if (over) return; destroy(); lost(why); };
  const newest = () => (video.buffered.length ? video.buffered.end(video.buffered.length - 1) : 0);

  const waiting = () => { // the frames came unevenly: keep a little more in hand
    if (video.currentTime && !document.hidden) [hand, calm] = [Math.min(FAR, hand * 1.5), performance.now()];
  };
  const steer = () => {
    const last = newest();
    if (!last || video.paused) return;
    const ahead = last - video.currentTime, first = video.buffered.start(video.buffered.length - 1);
    if (ahead > hand + 1 || video.currentTime < first) video.currentTime = Math.max(first, last - hand);
    else video.playbackRate = ahead > hand * 1.5 + 0.05 ? 1.1 : ahead < hand / 3 ? 0.95 : 1;
  };
  const feed = () => {
    if (over || !buffer || buffer.updating) return;
    try {
      if (queue.length) {
        const all = new Uint8Array(queue.reduce((n, x) => n + x.length, 0));
        let at = 0;
        for (const x of queue) { all.set(x, at); at += x.length; }
        queue = [];
        buffer.appendBuffer(all);
      } else if (video.buffered.length && video.currentTime - video.buffered.start(0) > 20) buffer.remove(0, video.currentTime - 5);
    } catch { end('ended'); }
  };
  const timer = setInterval(() => {
    const now = performance.now() / 1000, last = newest();
    if (!last || document.hidden || video.paused) return;
    // The network's own delay grows when it cannot keep up. The two clocks drift apart a little, hence the small step.
    base = Math.min(base + 0.0001, now - last);
    late = now - last - base > 1.5 ? late + 1 : 0;
    if (late > 3) return end('slow');
    if (performance.now() - calm > 20000) [hand, calm] = [Math.max(CLOSE, hand * 0.8), performance.now()];
    steer();
  }, 500);

  video.addEventListener('waiting', waiting);
  video.disableRemotePlayback = true; // Safari asks for this
  const open = new Promise(done => { media.onsourceopen = done; });
  video.src = address;
  (async () => {
    const answer = await fetch(url, { signal: stop.signal });
    if (!answer.ok) return end('ended');
    const type = answer.headers.get('Content-Type');
    if (!Source.isTypeSupported(type)) return end('type');
    await open;
    if (over) return;
    media.duration = Infinity;
    buffer = media.addSourceBuffer(type);
    buffer.onupdateend = () => { if (!over) { steer(); feed(); } };
    buffer.onerror = () => end('type');
    for (const reader = answer.body.getReader(); ;) {
      const { value, done } = await reader.read();
      if (done) return end('ended');
      queue.push(value);
      feed();
    }
  })().catch(() => end('ended'));
  return { destroy, now: true };
}
