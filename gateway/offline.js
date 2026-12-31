const CACHE = /*GATEWAY_CACHE*/"gateway-entry";
self.addEventListener('install', event => {
    event.waitUntil((async () => {
        const response = await fetch('/', {cache: 'no-store'});
        if (!response.ok || response.headers.get('X-Gateway-Entry') !== '1' || !response.headers.get('Content-Type')?.includes('text/html')) throw new Error('Entry unavailable');
        const cache = await caches.open(CACHE);
        await cache.put('/', response);
        await self.skipWaiting();
    })());
});
self.addEventListener('activate', event => {
    event.waitUntil((async () => {
        for (const name of await caches.keys()) {
            if (name.startsWith('gateway-entry-') && name !== CACHE) await caches.delete(name);
        }
        await self.clients.claim();
    })());
});
self.addEventListener('fetch', event => {
    const url = new URL(event.request.url);
    if (event.request.method !== 'GET' || event.request.mode !== 'navigate' || url.origin !== self.location.origin ||
        url.pathname.startsWith('/_gateway/') || ['/check', '/health', '/readyz', '/livez', '/log_fail'].includes(url.pathname)) return;
    // Only entry navigation is cached; API replies and verification tickets never are.
    const network = fetch(event.request).then(response => {
        if (!response.ok) throw new Error('Entry unavailable');
        return response;
    });
    event.waitUntil(network.then(async response => {
        if (response.headers.get('X-Gateway-Entry') !== '1' || !response.headers.get('Content-Type')?.includes('text/html')) return;
        const cache = await caches.open(CACHE);
        await cache.put('/', response.clone());
    }).catch(() => {}));
    event.respondWith((async () => {
        let timer;
        try {
            return await Promise.race([network, new Promise((_, reject) => {
                timer = setTimeout(() => reject(new Error('Entry timeout')), 1500);
            })]);
        } catch (_) {
            const cache = await caches.open(CACHE);
            return await cache.match('/') || await network.catch(() => Response.error());
        } finally {
            clearTimeout(timer);
        }
    })());
});
