/**
 * Plays the server's near-real-time stream: one answer that never ends, with every frame the moment it arrives.
 * It stays as close to the camera as the network allows, and says so when the network does not.
 */
const Source = globalThis.ManagedMediaSource ?? globalThis.MediaSource; // the first is Safari on an iPhone
export const supported = !!Source;

const CLOSE = 0.12, STEADY = 0.5, FAR = 1; // seconds kept in hand: at best, for small pictures, and on an uneven network

/**
 * `lost` is told once why the stream ended: 'unknown' (this browser does not know the format), 'type' (it cannot decode it), 'slow' (the network cannot) or 'ended'.
 * A recording (`begins` is given) plays from its first picture instead of chasing the newest, and to its last, after
 * which the video itself says 'ended'. begins(seconds) tells where in the video the recording starts.
 * `steady` is for small pictures, often many at once: light profiles send few frames a second, so one that comes late
 * stops the picture. They stay a little further behind, and what they once needed in hand they keep.
 */
export function playNow(video, url, lost, begins, steady) {
  const page = video.ownerDocument, clock = page.defaultView; // the floating window's own, awake while the app's page is out of sight
  const stop = new AbortController(), media = new Source(), address = URL.createObjectURL(media);
  let over = false, hand = steady ? STEADY : CLOSE, base = Infinity, late = 0, calm = performance.now(), buffer, queue = [], whole = false;
  const destroy = () => {
    if (over) return;
    over = true;
    stop.abort();
    clock.clearInterval(timer);
    video.removeEventListener('waiting', waiting);
    video.playbackRate = 1;
    URL.revokeObjectURL(address);
  };
  const end = why => { if (over) return; destroy(); lost(why); };
  const newest = () => (video.buffered.length ? video.buffered.end(video.buffered.length - 1) : 0);

  const waiting = () => { // the frames came unevenly: keep a little more in hand
    if (video.currentTime && !page.hidden) [hand, calm] = [Math.min(FAR, hand * 1.5), performance.now()];
  };
  const steer = () => {
    const last = newest();
    if (!last || video.paused) return;
    const ahead = last - video.currentTime, first = video.buffered.start(video.buffered.length - 1);
    if (begins) { if (video.currentTime < video.buffered.start(0)) video.currentTime = video.buffered.start(0); return; }
    if (ahead > hand + 1 || video.currentTime < first) video.currentTime = Math.max(first, last - hand);
    else if (ahead > hand * 1.5 + 0.05) video.playbackRate = 1.1;
    else if (steady) video.playbackRate = ahead < hand / 3 ? 0.5 : ahead < hand * 0.8 ? 0.9 : 1; // fills up soon after the start, instead of stopping
    else video.playbackRate = ahead < hand / 3 ? 0.95 : 1;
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
      else if (whole && media.readyState === 'open') media.endOfStream();
    } catch { end(video.error?.code === 3 ? 'type' : 'ended'); } // 3: it could not be decoded
  };
  const timer = clock.setInterval(() => {
    const now = performance.now() / 1000, last = newest();
    if (begins || !last || page.hidden || video.paused) return;
    // The network's own delay grows when it cannot keep up. The two clocks drift apart a little, hence the small step.
    base = Math.min(base + 0.0001, now - last);
    late = now - last - base > 1.5 ? late + 1 : 0;
    if (late > 3) return end('slow');
    if (!steady && performance.now() - calm > 20000) [hand, calm] = [Math.max(CLOSE, hand * 0.8), performance.now()];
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
    if (!Source.isTypeSupported(type)) return end('unknown');
    await open;
    if (over) return;
    media.duration = Infinity;
    begins?.(+answer.headers.get('X-Begins-At'));
    buffer = media.addSourceBuffer(type);
    buffer.onupdateend = () => { if (!over) { steer(); feed(); } };
    buffer.onerror = () => end('type');
    for (const reader = answer.body.getReader(); ;) {
      while (begins && !over && newest() - video.currentTime > 30) await new Promise(next => setTimeout(next, 500)); // paused: do not fill the memory
      const { value, done } = await reader.read();
      if (done && begins) { whole = true; return feed(); }
      if (done) return end('ended');
      queue.push(value);
      feed();
    }
  })().catch(() => end('ended'));
  return { destroy, now: true };
}
