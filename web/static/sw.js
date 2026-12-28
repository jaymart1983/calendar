const STATIC_CACHE = 'calendar-static-v1';
const SHARE_CACHE = 'calendar-share-target-v1';
const SHARE_CACHE_KEY = '/__shared-image__';

const NEVER_CACHE_PREFIXES = ['/auth/', '/api/', '/mcp', '/.well-known/', '/webhooks/'];

self.addEventListener('install', () => {
  self.skipWaiting();
});

self.addEventListener('activate', (event) => {
  event.waitUntil(
    caches
      .keys()
      .then((keys) =>
        Promise.all(
          keys
            .filter((k) => k !== STATIC_CACHE && k !== SHARE_CACHE)
            .map((k) => caches.delete(k))
        )
      )
      .then(() => self.clients.claim())
  );
});

self.addEventListener('fetch', (event) => {
  const url = new URL(event.request.url);
  if (url.origin !== self.location.origin) return;

  // Handle PWA Share Target (POST /share-target with image/*) cleanly on mobile.
  if (event.request.method === 'POST' && url.pathname === '/share-target') {
    event.respondWith(
      (async () => {
        try {
          const formData = await event.request.formData();
          const file = formData.get('image');
          if (file && typeof file !== 'string') {
            const cache = await caches.open(SHARE_CACHE);
            const headers = new Headers({
              'Content-Type': file.type || 'image/png',
              'X-Shared-Filename': encodeURIComponent(file.name || 'shared-screenshot.png')
            });
            await cache.put(SHARE_CACHE_KEY, new Response(file, { headers }));
          }
        } catch {
          // Fall through to import page where user can upload manually.
        }
        return Response.redirect('/import?shared=1', 303);
      })()
    );
    return;
  }

  if (event.request.method !== 'GET') return;

  // Strictly never intercept or cache auth, API, MCP, well-known, or webhook routes.
  for (const prefix of NEVER_CACHE_PREFIXES) {
    if (url.pathname === prefix || url.pathname.startsWith(prefix)) {
      return;
    }
  }

  event.respondWith(
    fetch(event.request)
      .then((resp) => {
        if (resp && resp.ok && resp.type === 'basic') {
          const clone = resp.clone();
          caches.open(STATIC_CACHE).then((c) => c.put(event.request, clone)).catch(() => {});
        }
        return resp;
      })
      .catch(() => caches.match(event.request))
  );
});
