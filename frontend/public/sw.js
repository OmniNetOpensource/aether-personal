// 本文件是 aether 的极简 Service Worker：只接收 Web Push 弹出系统通知并处理点击回跳，不拦截 fetch 或缓存静态资源。

self.addEventListener('install', () => {
  self.skipWaiting();
});

self.addEventListener('activate', (event) => {
  event.waitUntil(self.clients.claim());
});

// push 事件解析后端下发的通知载荷，并始终调用 showNotification 以遵守浏览器 userVisibleOnly 约束。
self.addEventListener('push', (event) => {
  let payload = {
    title: 'aether',
    body: 'aether 有新的动态',
    url: '/',
    tag: 'aether-reply',
  };

  if (event.data) {
    try {
      const parsed = event.data.json();
      if (parsed && typeof parsed === 'object') {
        payload = {
          title: typeof parsed.title === 'string' && parsed.title ? parsed.title : 'aether',
          body: typeof parsed.body === 'string' && parsed.body ? parsed.body : 'aether 有新的动态',
          url: typeof parsed.url === 'string' && parsed.url.startsWith('/') ? parsed.url : '/',
          tag: typeof parsed.tag === 'string' && parsed.tag ? parsed.tag : 'aether-reply',
        };
      }
    } catch {
      const text = event.data.text();
      if (text) payload.body = text;
    }
  }

  event.waitUntil(
    self.registration.showNotification(payload.title, {
      body: payload.body,
      icon: '/icons/icon-192.png',
      badge: '/icons/icon-192.png',
      tag: payload.tag,
      renotify: true,
      data: { url: payload.url },
    }),
  );
});

// notificationclick 关闭已点击通知，优先聚焦已有同源聊天窗口，否则打开新窗口进入目标路径。
self.addEventListener('notificationclick', (event) => {
  event.notification.close();
  const targetPath =
    event.notification.data &&
    typeof event.notification.data.url === 'string' &&
    event.notification.data.url.startsWith('/')
      ? event.notification.data.url
      : '/';
  const targetURL = new URL(targetPath, self.location.origin).href;

  event.waitUntil(
    self.clients.matchAll({ type: 'window', includeUncontrolled: true }).then((windowClients) => {
      for (const client of windowClients) {
        if (new URL(client.url).origin === self.location.origin && 'focus' in client) {
          return client.focus();
        }
      }
      if (self.clients.openWindow) {
        return self.clients.openWindow(targetURL);
      }
      return undefined;
    }),
  );
});
