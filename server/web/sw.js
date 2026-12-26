// Shows notifications while the page is closed. It keeps no copies: camera pictures must stay on the server.
addEventListener('install', () => skipWaiting());
addEventListener('activate', e => e.waitUntil(clients.claim()));
addEventListener('push', e => {
  const { title, body } = e.data?.json() ?? { title: 'Buddy Vision', body: 'Có việc mới trong nhà. Something new at home.' };
  e.waitUntil(registration.showNotification(title, { body, icon: 'icon-192.png' }));
});
addEventListener('notificationclick', e => {
  e.notification.close();
  e.waitUntil(clients.matchAll({ type: 'window' }).then(([open]) => (open ? open.focus() : clients.openWindow('/'))));
});
