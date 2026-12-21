/* Linoa service worker — app-shell precache + offline navigation fallback. */
const BUILD_ID = '__BUILD_ID__';
const CACHE_NAME = `linoa-shell-${BUILD_ID}`;
const PRECACHE_ASSETS = "__PRECACHE_ASSETS__";

const CORE_ASSETS = [
  '/',
  '/index.html',
  '/manifest.webmanifest',
  '/icons/icon-32.png',
  '/icons/icon-192.png',
  '/icons/icon-512.png',
  '/icons/icon-maskable-512.png',
  '/icons/apple-touch-icon.png',
  ...PRECACHE_ASSETS,
];

self.addEventListener('install', (event) => {
  event.waitUntil(
    (async () => {
      const cache = await caches.open(CACHE_NAME);
      await Promise.all(
        CORE_ASSETS.map(async (url) => {
          try {
            const res = await fetch(new Request(url, { cache: 'reload' }));
            if (res && res.ok) await cache.put(url, res);
          } catch {
            // A single missing asset must not block the service worker install.
          }
        }),
      );
      await self.skipWaiting();
    })(),
  );
});

self.addEventListener('activate', (event) => {
  event.waitUntil(
    (async () => {
      const keys = await caches.keys();
      await Promise.all(
        keys.filter((key) => key.startsWith('linoa-shell-') && key !== CACHE_NAME).map((key) => caches.delete(key)),
      );
      await self.clients.claim();
    })(),
  );
});

const NETWORK_ONLY_PREFIXES = ['/api/', '/federation/', '/.well-known/', '/gateway/'];

self.addEventListener('fetch', (event) => {
  const req = event.request;
  if (req.method !== 'GET') return;

  const url = new URL(req.url);
  if (url.origin !== self.location.origin) return;
  if (url.pathname === '/healthz' || NETWORK_ONLY_PREFIXES.some((prefix) => url.pathname.startsWith(prefix))) {
    return;
  }

  // Navigations: network first so online users get the latest shell, with the
  // cached app shell as an offline fallback. Keeps SPA routes like /admin working offline.
  if (req.mode === 'navigate') {
    event.respondWith(
      (async () => {
        try {
          const res = await fetch(req);
          if (res && res.ok) {
            const cache = await caches.open(CACHE_NAME);
            await cache.put('/index.html', res.clone());
          }
          return res;
        } catch {
          const cache = await caches.open(CACHE_NAME);
          const cached = (await cache.match('/index.html')) || (await cache.match('/'));
          return cached || Response.error();
        }
      })(),
    );
    return;
  }

  // Static hashed assets and PWA metadata: cache first, populate on demand.
  if (
    url.pathname.startsWith('/assets/') ||
    url.pathname.startsWith('/icons/') ||
    url.pathname === '/manifest.webmanifest'
  ) {
    event.respondWith(
      (async () => {
        const cache = await caches.open(CACHE_NAME);
        const cached = await cache.match(req);
        if (cached) return cached;
        const res = await fetch(req);
        if (res && res.ok) await cache.put(req, res.clone());
        return res;
      })(),
    );
  }
});

// Web Push wake-up (payload is content-free; the client discovers changes by syncing).
self.addEventListener('push', (event) => {
  const lang = (self.navigator && self.navigator.language) || 'en';
  const ja = String(lang).toLowerCase().startsWith('ja');
  const title = 'Linoa';
  const body = ja ? '新着メッセージがあります。タップして開いてください。' : 'You have new messages. Tap to open Linoa.';
  event.waitUntil(
    self.registration.showNotification(title, {
      body,
      icon: '/icons/icon-192.png',
      badge: '/icons/icon-192.png',
      tag: 'linoa-wake',
      data: { url: '/' },
    }),
  );
});

self.addEventListener('notificationclick', (event) => {
  event.notification.close();
  event.waitUntil(
    (async () => {
      const windows = await clients.matchAll({ type: 'window', includeUncontrolled: true });
      for (const client of windows) {
        if ('focus' in client) {
          await client.focus();
          return;
        }
      }
      await clients.openWindow('/');
    })(),
  );
});
