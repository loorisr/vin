// __VERSION__ est remplacé par le serveur : il change avec les fichiers du front.
const SHELL = 'shell-__VERSION__';
const DATA = 'data';
const FILES = [
  '/', '/style.css', '/app.js', '/format.js', '/scanner.js', '/stats.js', '/appellations.json', '/manifest.webmanifest',
  '/icons/icon.svg', '/icons/icon-192.png',
  '/vendor/zxing/reader.js', '/vendor/zxing/zxing_reader.wasm',
];

self.addEventListener('install', (e) => {
  e.waitUntil((async () => {
    const cache = await caches.open(SHELL);
    await cache.addAll(FILES.map((url) => new Request(url, { cache: 'reload' })));
    await self.skipWaiting();
  })());
});

self.addEventListener('activate', (e) => {
  e.waitUntil((async () => {
    for (const name of await caches.keys()) {
      if (name !== SHELL && name !== DATA) await caches.delete(name);
    }
    await self.clients.claim();
  })());
});

self.addEventListener('fetch', (e) => {
  const url = new URL(e.request.url);
  if (e.request.method !== 'GET' || url.origin !== location.origin) return;
  if (['/api/wines', '/api/stats'].includes(url.pathname)) e.respondWith(networkFirst(e, url.pathname));
  else if (!url.pathname.startsWith('/api/') && url.pathname !== '/healthz') e.respondWith(cacheFirst(e.request));
});

async function cacheFirst(request) {
  const cache = await caches.open(SHELL);
  return await cache.match(request.mode === 'navigate' ? '/' : request) ?? fetch(request);
}

// Réseau d'abord ; hors ligne (une cave capte mal), la dernière réponse connue,
// signalée par X-Offline.
async function networkFirst(e, path) {
  const cache = await caches.open(DATA);
  try {
    const res = await fetch(e.request, { signal: AbortSignal.timeout(5000) });
    if (res.ok) e.waitUntil(cache.put(path, res.clone()));
    return res;
  } catch (err) {
    const saved = await cache.match(path);
    if (!saved) throw err;
    const headers = new Headers(saved.headers);
    headers.set('X-Offline', '1');
    return new Response(saved.body, { headers });
  }
}
