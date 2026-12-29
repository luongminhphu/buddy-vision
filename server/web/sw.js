// Shows notifications while the page is closed. It keeps no copies: camera pictures must stay on the server.
addEventListener('install', () => skipWaiting());
addEventListener('activate', e => e.waitUntil(clients.claim()));
addEventListener('push', e => {
  const { title, body, camera, from, flow, skip, link } = e.data?.json() ?? { title: 'Buddy Vision', body: 'Có việc mới trong nhà. Something new at home.' };
  e.waitUntil(registration.showNotification(title, { body, icon: 'app-icon-192.png', data: { to: link ?? (camera && `/#/camera/${encodeURIComponent(camera)}${from ? `?with=${encodeURIComponent(from)}` : ''}`), flow, link },
    actions: flow ? [{ action: 'skip', title: skip }] : [] }));
});
addEventListener('notificationclick', e => {
  e.notification.close();
  const { to: page, flow, link } = e.notification.data ?? {}, to = e.action === 'skip' ? `/#/skip/${flow}` : page ?? '/';
  e.waitUntil(clients.matchAll({ type: 'window' }).then(async ([open]) => {
    if (!open || link) return clients.openWindow(to);
    await open.focus();
    if (to !== '/') open.postMessage({ open: to.slice(1) });
  }));
});
