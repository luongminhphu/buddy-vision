// Shows notifications while the page is closed. It keeps no copies: camera pictures must stay on the server.
addEventListener('install', () => skipWaiting());
addEventListener('activate', e => e.waitUntil(clients.claim()));
addEventListener('push', e => {
  const { title, body, camera, from } = e.data?.json() ?? { title: 'Buddy Vision', body: 'Có việc mới trong nhà. Something new at home.' };
  e.waitUntil(registration.showNotification(title, { body, icon: 'app-icon-192.png', data: camera && `/#/camera/${encodeURIComponent(camera)}${from ? `?with=${encodeURIComponent(from)}` : ''}` }));
});
addEventListener('notificationclick', e => {
  e.notification.close();
  const to = e.notification.data ?? '/';
  e.waitUntil(clients.matchAll({ type: 'window' }).then(async ([open]) => {
    if (!open) return clients.openWindow(to);
    await open.focus();
    if (to !== '/') open.postMessage({ open: to.slice(1) });
  }));
});
