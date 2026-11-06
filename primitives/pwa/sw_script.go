package pwa

import (
	"encoding/json"
	"fmt"
)

// ActivationPolicy controls when a newly installed Service Worker activates.
type ActivationPolicy string

const (
	// ActivationPrompt (default) holds the new worker in the "waiting" state while existing clients
	// remain active, notifying the user/application so unsaved form state is protected before reload.
	ActivationPrompt ActivationPolicy = "prompt"

	// ActivationImmediate calls skipWaiting() during install so the new worker activates immediately.
	// Use only when coordinated client asset compatibility is guaranteed.
	ActivationImmediate ActivationPolicy = "immediate"
)

// ServiceWorkerRuntimeConfig is serialized as canonical JSON at the top of the generated Service Worker script.
type ServiceWorkerRuntimeConfig struct {
	Namespace             string           `json:"namespace"`
	AppVersion            string           `json:"app_version"`
	BuildHash             string           `json:"build_hash"`
	Scope                 string           `json:"scope"`
	Endpoint              string           `json:"endpoint"`
	OfflineFallbackURL    string           `json:"offline_fallback_url"`
	DefaultIconURL        string           `json:"default_icon_url"`
	ActivationPolicy      ActivationPolicy `json:"activation_policy"`
	ClaimClients          bool             `json:"claim_clients"`
	SensitiveExclusions   []string         `json:"sensitive_exclusions"`
	Precache              []PrecacheEntry  `json:"precache"`
	Rules                 []CacheRule      `json:"rules"`
	Budget                CacheBudget      `json:"budget"`
	OutboxEnabled         bool             `json:"outbox_enabled"`
	PushEnabled           bool             `json:"push_enabled"`
}

// RenderRecoveryWorkerJS returns a self-cleaning kill-switch Service Worker script that
// immediately takes control, deletes all caches owned by namespace, notifies active tabs,
// and unregisters itself.
func RenderRecoveryWorkerJS(namespace, version string) ([]byte, error) {
	nsJSON, err := json.Marshal(namespace)
	if err != nil {
		return nil, err
	}
	verJSON, err := json.Marshal(version)
	if err != nil {
		return nil, err
	}
	script := fmt.Sprintf(`/* rawgo-pwa-worker:true mode:recovery namespace:%s version:%s */
'use strict';
const NAMESPACE = %s;
const VERSION = %s;

self.addEventListener('install', (event) => {
  event.waitUntil(self.skipWaiting());
});

self.addEventListener('activate', (event) => {
  event.waitUntil((async () => {
    try {
      const keys = await caches.keys();
      const prefix = NAMESPACE + '-';
      await Promise.all(
        keys.filter((k) => k.startsWith(prefix)).map((k) => caches.delete(k))
      );
    } catch (_) {}
    try {
      await self.clients.claim();
      const allClients = await self.clients.matchAll({ type: 'window', includeUncontrolled: true });
      for (const client of allClients) {
        client.postMessage({
          type: 'RAWGO_PWA_RECOVERED',
          namespace: NAMESPACE,
          version: VERSION
        });
      }
    } catch (_) {}
    try {
      await self.registration.unregister();
    } catch (_) {}
  })());
});
`, namespace, version, string(nsJSON), string(verJSON))
	return []byte(script), nil
}

// RenderServiceWorkerJS generates the complete, self-contained vanilla JavaScript Service Worker
// configured by cfg.
func RenderServiceWorkerJS(cfg ServiceWorkerRuntimeConfig) ([]byte, error) {
	cfgJSON, err := json.Marshal(cfg)
	if err != nil {
		return nil, err
	}
	script := fmt.Sprintf(`/* rawgo-pwa-worker:true namespace:%s version:%s build:%s */
'use strict';

const CONFIG = Object.freeze(%s);
const CACHE_PREFIX = CONFIG.namespace + '-v';
const ACTIVE_CACHE_PREFIX = CACHE_PREFIX + CONFIG.build_hash + ':';
const PRECACHE_NAME = ACTIVE_CACHE_PREFIX + 'precache';
const PRIVATE_CACHE_PREFIX = CONFIG.namespace + '-private-';
const IDB_NAME = CONFIG.namespace + '-db';
const IDB_VERSION = 1;

let activeIdentityEpoch = 'guest';

const broadcastToClients = async (msg) => {
  try {
    const list = await self.clients.matchAll({ type: 'window', includeUncontrolled: false });
    for (const c of list) {
      c.postMessage({ ...msg, namespace: CONFIG.namespace, version: CONFIG.app_version, buildHash: CONFIG.build_hash });
    }
  } catch (_) {}
};

const isSameOriginUrl = (rawUrl) => {
  try {
    const u = new URL(rawUrl, self.location.origin);
    return u.origin === self.location.origin && (u.protocol === 'https:' || u.protocol === 'http:');
  } catch (_) {
    return false;
  }
};

const isWithinScope = (pathname) => {
  const scope = CONFIG.scope || '/';
  if (scope === '/') return pathname.startsWith('/');
  if (pathname === scope) return true;
  const prefix = scope.endsWith('/') ? scope : scope + '/';
  return pathname.startsWith(prefix);
};

const isSensitiveExcluded = (pathname) => {
  const lower = pathname.toLowerCase();
  if (lower.startsWith(CONFIG.endpoint.toLowerCase() + '/')) {
    if (!lower.startsWith(CONFIG.endpoint.toLowerCase() + '/icons/') &&
        !lower.endsWith('/offline.html') &&
        !lower.endsWith('/client.js') &&
        !lower.endsWith('/client.css') &&
        !lower.endsWith('/manifest.webmanifest')) {
      return true;
    }
  }
  for (const ex of (CONFIG.sensitive_exclusions || [])) {
    if (lower === ex.toLowerCase() || lower.startsWith(ex.toLowerCase())) {
      return true;
    }
  }
  return false;
};

const classifyRequest = (req, url) => {
  if (req.headers.get('X-RawGo-SPA') === '1' ||
      req.headers.get('X-RawNode-SPA') === '1' ||
      req.headers.get('X-RawGo-Fragment') ||
      req.headers.get('X-RawGo-Live')) {
    return 'partial';
  }
  const accept = (req.headers.get('Accept') || '').toLowerCase();
  if (req.mode === 'navigate' || (accept.includes('text/html') && req.destination !== 'script' && req.destination !== 'style')) {
    return 'document';
  }
  if (url.pathname.startsWith('/api/') || accept.includes('application/json')) {
    return 'api';
  }
  if (['style', 'script', 'image', 'font'].includes(req.destination) ||
      /\.(?:css|js|mjs|png|svg|jpg|jpeg|webp|ico|woff2?)$/i.test(url.pathname)) {
    return 'asset';
  }
  return 'any';
};

const matchRule = (pathname, resClass) => {
  if (isSensitiveExcluded(pathname)) {
    return { name: 'sensitive-exclusion', strategy: 'network-only', resource_class: resClass };
  }
  for (const rule of (CONFIG.rules || [])) {
    if (!pathname.startsWith(rule.path_prefix)) continue;
    if (rule.resource_class && rule.resource_class !== 'any' && rule.resource_class !== resClass) continue;
    return rule;
  }
  return { name: 'default-network-only', strategy: 'network-only', resource_class: resClass };
};

// Composite Cache Key: separates full HTML documents, SDSPA partial fragments (with layout + outlets + epoch),
// static assets, and API responses so representations never collide.
const buildCacheKeyURL = (req, url, rule, resClass) => {
  const keyUrl = new URL(url.origin + url.pathname);
  if (rule.include_query && url.search) {
    keyUrl.search = url.search;
  }
  keyUrl.searchParams.set('__rg_cls', resClass);
  keyUrl.searchParams.set('__rg_ver', CONFIG.build_hash);
  if (resClass === 'partial') {
    const layout = req.headers.get('X-RawGo-SPA-Layout') || 'default';
    const outlets = req.headers.get('X-RawGo-SPA-Outlets') || req.headers.get('X-RawGo-Fragment') || 'main';
    const epoch = req.headers.get('X-RawGo-SPA-Epoch') || activeIdentityEpoch || 'guest';
    keyUrl.searchParams.set('__rg_layout', layout);
    keyUrl.searchParams.set('__rg_outlets', outlets);
    keyUrl.searchParams.set('__rg_epoch', epoch);
  } else if (rule.allow_private) {
    const epoch = req.headers.get('X-RawGo-SPA-Epoch') || activeIdentityEpoch || 'guest';
    keyUrl.searchParams.set('__rg_epoch', epoch);
  }
  return keyUrl.toString();
};

const selectCacheName = (rule) => {
  if (rule.allow_private) {
    const safeEpoch = String(activeIdentityEpoch || 'guest').replace(/[^a-zA-Z0-9_-]/g, '_');
    return PRIVATE_CACHE_PREFIX + safeEpoch + ':' + (rule.name || 'private');
  }
  return ACTIVE_CACHE_PREFIX + (rule.name || 'runtime');
};

// Validates whether a network Response is safe to store in Cache Storage.
// Cache Storage does NOT automatically enforce HTTP Cache-Control headers, so we inspect them explicitly.
const validateResponseForCache = (resp, rule, resClass, expectedMimePrefix) => {
  if (!resp || resp.status !== 200) return { ok: false, reason: 'non_200_status' };
  if (resp.type !== 'basic' && resp.type !== 'default') return { ok: false, reason: 'opaque_or_cors_response' };
  if (resp.redirected) return { ok: false, reason: 'redirected_response' };

  const cc = (resp.headers.get('Cache-Control') || '').toLowerCase();
  const pragma = (resp.headers.get('Pragma') || '').toLowerCase();
  const spaCache = (resp.headers.get('X-RawGo-SPA-Cache') || '').toLowerCase();
  if (cc.includes('no-store') || spaCache === 'no-store' || pragma.includes('no-cache')) {
    return { ok: false, reason: 'no_store_directive' };
  }
  if ((cc.includes('private') || resp.headers.get('Set-Cookie')) && !rule.allow_private) {
    return { ok: false, reason: 'private_response_excluded' };
  }

  const ct = (resp.headers.get('Content-Type') || '').toLowerCase();
  if (expectedMimePrefix && !ct.includes(expectedMimePrefix.toLowerCase())) {
    return { ok: false, reason: 'unexpected_content_type' };
  }
  if (resClass === 'document' && !ct.includes('text/html')) {
    return { ok: false, reason: 'document_not_html' };
  }
  if (resClass === 'api' && !ct.includes('application/json')) {
    return { ok: false, reason: 'api_not_json' };
  }
  if (resClass === 'asset' && ct.includes('text/html')) {
    return { ok: false, reason: 'asset_returned_html_fallback' };
  }

  const cl = parseInt(resp.headers.get('Content-Length') || '0', 10);
  const maxBytes = rule.max_response_bytes || (CONFIG.budget && CONFIG.budget.default_max_response_bytes) || 524288;
  if (cl > 0 && cl > maxBytes) {
    return { ok: false, reason: 'exceeds_max_response_bytes' };
  }
  return { ok: true, maxBytes };
};

const stampAndStoreInCache = async (cacheName, cacheKey, resp, rule) => {
  try {
    const check = validateResponseForCache(resp, rule, rule.resource_class || 'any', '');
    if (!check.ok) return false;

    const clone = resp.clone();
    const buf = await clone.arrayBuffer();
    if (buf.byteLength > check.maxBytes) {
      return false;
    }

    const headers = new Headers(resp.headers);
    headers.set('X-RawGo-Cached-At', String(Date.now()));
    headers.set('X-RawGo-Cached-Bytes', String(buf.byteLength));
    const wrapped = new Response(buf, {
      status: resp.status,
      statusText: resp.statusText,
      headers
    });

    const cache = await caches.open(cacheName);
    await cache.put(cacheKey, wrapped);
    await enforceCacheBounds(cache, rule.max_entries || 32, rule.max_age_seconds || 3600);
    return true;
  } catch (err) {
    if (err && (err.name === 'QuotaExceededError' || String(err).includes('QuotaExceeded'))) {
      await handleQuotaExceeded();
    }
    return false;
  }
};

const isCachedResponseFresh = (resp, maxAgeSeconds) => {
  if (!resp) return false;
  if (!maxAgeSeconds || maxAgeSeconds <= 0) return true;
  const cachedAt = parseInt(resp.headers.get('X-RawGo-Cached-At') || '0', 10);
  if (!cachedAt) return true;
  return (Date.now() - cachedAt) <= (maxAgeSeconds * 1000);
};

const enforceCacheBounds = async (cache, maxEntries, maxAgeSeconds) => {
  try {
    const keys = await cache.keys();
    if (keys.length <= maxEntries) return;
    const now = Date.now();
    const entries = [];
    for (const req of keys) {
      const r = await cache.match(req);
      const ts = r ? parseInt(r.headers.get('X-RawGo-Cached-At') || '0', 10) : 0;
      if (maxAgeSeconds > 0 && ts > 0 && (now - ts) > maxAgeSeconds * 1000) {
        await cache.delete(req);
      } else {
        entries.push({ req, ts });
      }
    }
    entries.sort((a, b) => a.ts - b.ts);
    while (entries.length > maxEntries) {
      const oldest = entries.shift();
      if (oldest) await cache.delete(oldest.req);
    }
  } catch (_) {}
};

const handleQuotaExceeded = async () => {
  try {
    const keys = await caches.keys();
    for (const k of keys) {
      if (k.startsWith(CACHE_PREFIX) && k !== PRECACHE_NAME) {
        await caches.delete(k);
      }
    }
    await broadcastToClients({ type: 'RAWGO_PWA_DIAGNOSTIC', category: 'storage', event: 'quota_eviction_executed' });
  } catch (_) {}
};

const purgePrivateCaches = async () => {
  try {
    const keys = await caches.keys();
    await Promise.all(
      keys.filter((k) => k.startsWith(PRIVATE_CACHE_PREFIX)).map((k) => caches.delete(k))
    );
    await broadcastToClients({ type: 'RAWGO_PWA_DIAGNOSTIC', category: 'cache', event: 'private_caches_purged' });
  } catch (_) {}
};

const fetchWithTimeout = async (req, timeoutMs) => {
  if (!timeoutMs || timeoutMs <= 0) {
    return fetch(req);
  }
  const controller = new AbortController();
  const timer = setTimeout(() => controller.abort(), timeoutMs);
  try {
    return await fetch(req, { signal: controller.signal });
  } finally {
    clearTimeout(timer);
  }
};

const offlineFallbackForClass = async (resClass) => {
  if (resClass === 'api') {
    return new Response(
      JSON.stringify({ error: 'offline', offline: true, retryable: true, message: 'Network unavailable; API request could not be completed.' }),
      {
        status: 503,
        statusText: 'Service Unavailable (Offline)',
        headers: {
          'Content-Type': 'application/json; charset=utf-8',
          'Cache-Control': 'no-store',
          'X-RawGo-PWA-Offline': '1'
        }
      }
    );
  }
  if (resClass === 'partial') {
    return new Response(
      JSON.stringify({ error: 'offline_partial', offline: true, class: 'partial', message: 'Offline: requested view is not in local cache.' }),
      {
        status: 503,
        statusText: 'Service Unavailable (Offline)',
        headers: {
          'Content-Type': 'application/json; charset=utf-8',
          'Cache-Control': 'no-store',
          'X-RawGo-PWA-Offline': '1'
        }
      }
    );
  }
  if (resClass === 'document') {
    try {
      const precache = await caches.open(PRECACHE_NAME);
      const fallback = await precache.match(CONFIG.offline_fallback_url);
      if (fallback) {
        const headers = new Headers(fallback.headers);
        headers.set('X-RawGo-PWA-Offline', '1');
        return new Response(await fallback.arrayBuffer(), {
          status: 503,
          statusText: 'Offline',
          headers
        });
      }
    } catch (_) {}
    return new Response(
      '<!DOCTYPE html><html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><title>Offline</title></head><body><main><h1>You are offline</h1><p>This page is not available offline. Reconnect and try again.</p></main></body></html>',
      {
        status: 503,
        headers: { 'Content-Type': 'text/html; charset=utf-8', 'X-RawGo-PWA-Offline': '1' }
      }
    );
  }
  return Response.error();
};

// Transactional Precache Installation:
// Validates every required entry before admitting. If any required asset fails or returns a redirect/error,
// the new versioned precache is deleted and installation aborts cleanly so the existing worker stays intact.
self.addEventListener('install', (event) => {
  event.waitUntil((async () => {
    const entries = Array.isArray(CONFIG.precache) ? CONFIG.precache : [];
    const cache = await caches.open(PRECACHE_NAME);
    try {
      const maxConc = Math.max(1, Math.min(8, (CONFIG.budget && CONFIG.budget.max_concurrent_prefetch) || 4));
      let idx = 0;
      const workerFn = async () => {
        while (idx < entries.length) {
          const item = entries[idx++];
          if (!item || !item.url || !isSameOriginUrl(item.url)) continue;
          try {
            const resp = await fetch(item.url, { credentials: 'same-origin', cache: 'reload' });
            const check = validateResponseForCache(
              resp,
              { allow_private: false, max_response_bytes: 2 * 1024 * 1024 },
              'any',
              item.expected_type || ''
            );
            if (!check.ok) {
              throw new Error('precache validation failed for ' + item.url + ': ' + check.reason);
            }
            const headers = new Headers(resp.headers);
            headers.set('X-RawGo-Cached-At', String(Date.now()));
            await cache.put(item.url, new Response(await resp.arrayBuffer(), {
              status: resp.status,
              statusText: resp.statusText,
              headers
            }));
          } catch (err) {
            if (!item.optional) {
              throw err;
            }
          }
        }
      };
      const workers = [];
      for (let i = 0; i < Math.min(maxConc, entries.length); i++) {
        workers.push(workerFn());
      }
      await Promise.all(workers);

      if (CONFIG.activation_policy === 'immediate') {
        await self.skipWaiting();
      } else {
        await broadcastToClients({ type: 'RAWGO_PWA_UPDATE_WAITING' });
      }
    } catch (installErr) {
      await caches.delete(PRECACHE_NAME);
      await broadcastToClients({
        type: 'RAWGO_PWA_DIAGNOSTIC',
        category: 'lifecycle',
        event: 'precache_install_failed',
        detail: String(installErr && installErr.message ? installErr.message : installErr)
      });
      throw installErr;
    }
  })());
});

self.addEventListener('activate', (event) => {
  event.waitUntil((async () => {
    try {
      const keys = await caches.keys();
      await Promise.all(
        keys.map((k) => {
          if (k.startsWith(CACHE_PREFIX) && !k.startsWith(ACTIVE_CACHE_PREFIX)) {
            return caches.delete(k);
          }
          return Promise.resolve(false);
        })
      );
      if (CONFIG.claim_clients || CONFIG.activation_policy === 'immediate') {
        await self.clients.claim();
      }
      await broadcastToClients({ type: 'RAWGO_PWA_ACTIVATED' });
    } catch (_) {}
  })());
});

self.addEventListener('fetch', (event) => {
  const req = event.request;
  if (!req || (req.method !== 'GET' && req.method !== 'HEAD')) {
    return;
  }
  let url;
  try {
    url = new URL(req.url);
  } catch (_) {
    return;
  }
  if (url.origin !== self.location.origin) return;
  if (!isWithinScope(url.pathname) && !url.pathname.startsWith('/assets/')) return;

  const reqEpoch = req.headers.get('X-RawGo-SPA-Epoch') || req.headers.get('X-RawGo-PWA-Epoch');
  if (reqEpoch && reqEpoch !== activeIdentityEpoch) {
    activeIdentityEpoch = reqEpoch;
  }

  const resClass = classifyRequest(req, url);
  const rule = matchRule(url.pathname, resClass);

  if (!rule || rule.strategy === 'network-only') {
    event.respondWith((async () => {
      try {
        return await fetch(req);
      } catch (_) {
        return offlineFallbackForClass(resClass);
      }
    })());
    return;
  }

  const cacheName = selectCacheName(rule);
  const cacheKey = buildCacheKeyURL(req, url, rule, resClass);

  if (rule.strategy === 'cache-first') {
    event.respondWith((async () => {
      try {
        const precache = await caches.open(PRECACHE_NAME);
        const preHit = await precache.match(url.pathname);
        if (preHit) return preHit;

        const cache = await caches.open(cacheName);
        const cached = await cache.match(cacheKey);
        if (cached && isCachedResponseFresh(cached, rule.max_age_seconds)) {
          return cached;
        }
        const netResp = await fetch(req);
        const respEpoch = netResp.headers.get('X-RawGo-SPA-Epoch') || netResp.headers.get('X-RawGo-PWA-Epoch');
        if (respEpoch && respEpoch !== activeIdentityEpoch) {
          activeIdentityEpoch = respEpoch;
          if (respEpoch === 'guest') await purgePrivateCaches();
        }
        await stampAndStoreInCache(cacheName, cacheKey, netResp, { ...rule, resource_class: resClass });
        return netResp;
      } catch (_) {
        const cache = await caches.open(cacheName);
        const stale = await cache.match(cacheKey);
        if (stale) return stale;
        return offlineFallbackForClass(resClass);
      }
    })());
    return;
  }

  if (rule.strategy === 'stale-while-revalidate') {
    event.respondWith((async () => {
      const cache = await caches.open(cacheName);
      const cached = await cache.match(cacheKey);
      const netPromise = fetch(req).then(async (netResp) => {
        await stampAndStoreInCache(cacheName, cacheKey, netResp, { ...rule, resource_class: resClass });
        return netResp;
      }).catch(() => null);

      if (cached && isCachedResponseFresh(cached, rule.max_age_seconds)) {
        event.waitUntil(netPromise);
        return cached;
      }
      const netResp = await netPromise;
      if (netResp) return netResp;
      if (cached) return cached;
      return offlineFallbackForClass(resClass);
    })());
    return;
  }

  // Default: network-first with bounded timeout
  event.respondWith((async () => {
    try {
      const netResp = await fetchWithTimeout(req, rule.network_timeout_ms || 3000);
      const respEpoch = netResp.headers.get('X-RawGo-SPA-Epoch') || netResp.headers.get('X-RawGo-PWA-Epoch');
      if (respEpoch && respEpoch !== activeIdentityEpoch) {
        activeIdentityEpoch = respEpoch;
        if (respEpoch === 'guest') await purgePrivateCaches();
      }
      if (netResp.status === 401 || netResp.status === 403) {
        await purgePrivateCaches();
      } else {
        await stampAndStoreInCache(cacheName, cacheKey, netResp, { ...rule, resource_class: resClass });
      }
      return netResp;
    } catch (_) {
      const cache = await caches.open(cacheName);
      const cached = await cache.match(cacheKey);
      if (cached && isCachedResponseFresh(cached, rule.max_age_seconds)) {
        const headers = new Headers(cached.headers);
        headers.set('X-RawGo-PWA-Offline', 'cached');
        return new Response(await cached.arrayBuffer(), {
          status: cached.status,
          statusText: cached.statusText,
          headers
        });
      }
      const precache = await caches.open(PRECACHE_NAME);
      const preHit = await precache.match(url.pathname);
      if (preHit) return preHit;
      return offlineFallbackForClass(resClass);
    }
  })());
});

// Background Sync listener: notifies controlled windows or replays pending outbox operations directly from IndexedDB.
self.addEventListener('sync', (event) => {
  if (!CONFIG.outbox_enabled || !event || event.tag !== 'rawgo-pwa-outbox') return;
  event.waitUntil((async () => {
    const windowClients = await self.clients.matchAll({ type: 'window', includeUncontrolled: false });
    if (windowClients.length > 0) {
      for (const client of windowClients) {
        client.postMessage({
          type: 'RAWGO_PWA_SYNC_REQUESTED',
          namespace: CONFIG.namespace
        });
      }
      return;
    }
    await replayPendingFromWorkerIDB();
  })());
});

const openWorkerIDB = () => new Promise((resolve, reject) => {
  if (typeof indexedDB === 'undefined') return reject(new Error('indexedDB unavailable'));
  const req = indexedDB.open(IDB_NAME, IDB_VERSION);
  req.onupgradeneeded = () => {
    const db = req.result;
    if (!db.objectStoreNames.contains('outbox')) {
      const store = db.createObjectStore('outbox', { keyPath: 'id' });
      store.createIndex('by_seq', 'seq', { unique: false });
    }
  };
  req.onsuccess = () => resolve(req.result);
  req.onerror = () => reject(req.error);
});

const replayPendingFromWorkerIDB = async () => {
  let db;
  try {
    db = await openWorkerIDB();
    const items = await new Promise((resolve, reject) => {
      const tx = db.transaction('outbox', 'readonly');
      const req = tx.objectStore('outbox').getAll();
      req.onsuccess = () => resolve(req.result || []);
      req.onerror = () => reject(req.error);
    });
    items.sort((a, b) => (a.seq || 0) - (b.seq || 0));
    const now = Date.now();
    for (const item of items) {
      if (!item || (item.status !== 'pending' && item.status !== 'uncertain')) continue;
      if (item.expiresAt && now > item.expiresAt) continue;
      if (item.leaseExpiresAt && now < item.leaseExpiresAt) continue;
      if (!isSameOriginUrl(item.url)) continue;

      // Reconcile uncertain outcome first via /outbox/status
      if (item.status === 'uncertain') {
        try {
          const stResp = await fetch(CONFIG.endpoint + '/outbox/status?ids=' + encodeURIComponent(item.id), {
            credentials: 'same-origin',
            headers: { 'Accept': 'application/json' }
          });
          if (stResp.ok) {
            const stData = await stResp.json();
            const opInfo = stData && stData.operations && stData.operations[item.id];
            if (opInfo && opInfo.known && opInfo.status === 'confirmed') {
              await updateWorkerIDBItem(db, { ...item, status: 'confirmed', confirmedAt: Date.now() });
              continue;
            }
          }
        } catch (_) {
          continue;
        }
      }

      // Acquire worker lease and mark sending
      const leased = {
        ...item,
        status: 'sending',
        leaseOwner: 'sw',
        leaseExpiresAt: Date.now() + 15000,
        attempts: (item.attempts || 0) + 1
      };
      await updateWorkerIDBItem(db, leased);

      try {
        const headers = new Headers(item.headers || {});
        headers.set('X-RawGo-Outbox-ID', item.id);
        headers.set('X-RawGo-Idempotency-Key', item.id);
        if (item.operation) headers.set('X-RawGo-Outbox-Operation', item.operation);
        if (item.baseVersion) headers.set('X-RawGo-Base-Version', item.baseVersion);

        const resp = await fetch(item.url, {
          method: item.method || 'POST',
          headers,
          body: item.body,
          credentials: 'same-origin'
        });
        if (resp.status >= 200 && resp.status < 300) {
          await updateWorkerIDBItem(db, { ...leased, status: 'confirmed', leaseExpiresAt: 0, confirmedAt: Date.now() });
        } else if (resp.status === 409 || resp.status === 412) {
          let conflictData = null;
          try { conflictData = await resp.json(); } catch (_) {}
          await updateWorkerIDBItem(db, {
            ...leased,
            status: 'conflicted',
            leaseExpiresAt: 0,
            conflict: (conflictData && conflictData.conflict) || conflictData
          });
        } else if (resp.status === 401 || resp.status === 403) {
          await updateWorkerIDBItem(db, { ...leased, status: 'pending', leaseExpiresAt: 0, requiresReauth: true });
          break;
        } else if (resp.status >= 400 && resp.status < 500 && resp.status !== 429) {
          await updateWorkerIDBItem(db, { ...leased, status: 'failed', leaseExpiresAt: 0, lastError: 'HTTP ' + resp.status });
        } else {
          await updateWorkerIDBItem(db, { ...leased, status: 'uncertain', leaseExpiresAt: 0, lastError: 'HTTP ' + resp.status });
        }
      } catch (netErr) {
        await updateWorkerIDBItem(db, {
          ...leased,
          status: 'uncertain',
          leaseExpiresAt: 0,
          lastError: String(netErr && netErr.message ? netErr.message : netErr)
        });
      }
    }
  } catch (_) {
  } finally {
    if (db) try { db.close(); } catch (_) {}
  }
};

const updateWorkerIDBItem = (db, item) => new Promise((resolve) => {
  try {
    const tx = db.transaction('outbox', 'readwrite');
    tx.objectStore('outbox').put(item);
    tx.oncomplete = () => resolve(true);
    tx.onerror = () => resolve(false);
  } catch (_) {
    resolve(false);
  }
});

// Web Push event handling
self.addEventListener('push', (event) => {
  if (!CONFIG.push_enabled) return;
  let payload = { title: 'Notification', body: '', url: CONFIG.scope || '/' };
  if (event.data) {
    try {
      const parsed = event.data.json();
      if (parsed && typeof parsed === 'object') {
        payload = {
          title: String(parsed.title || 'Notification'),
          body: String(parsed.body || ''),
          icon: String(parsed.icon || CONFIG.default_icon_url || ''),
          badge: String(parsed.badge || CONFIG.default_icon_url || ''),
          tag: String(parsed.tag || 'rawgo-pwa-push'),
          url: String(parsed.url || CONFIG.scope || '/'),
          requireInteraction: Boolean(parsed.requireInteraction),
          renotify: Boolean(parsed.renotify),
          silent: Boolean(parsed.silent),
          actions: Array.isArray(parsed.actions) ? parsed.actions : [],
          data: (parsed.data && typeof parsed.data === 'object') ? parsed.data : {}
        };
      }
    } catch (_) {
      payload.body = String(event.data.text() || '');
    }
  }

  let safeUrl = CONFIG.scope || '/';
  if (payload.url && isSameOriginUrl(payload.url)) {
    try {
      const u = new URL(payload.url, self.location.origin);
      if (isWithinScope(u.pathname)) {
        safeUrl = u.pathname + u.search + u.hash;
      }
    } catch (_) {}
  }

  const options = {
    body: payload.body,
    icon: payload.icon || CONFIG.default_icon_url,
    badge: payload.badge || CONFIG.default_icon_url,
    tag: payload.tag,
    requireInteraction: payload.requireInteraction,
    renotify: payload.renotify,
    silent: payload.silent,
    actions: payload.actions,
    data: { ...payload.data, url: safeUrl }
  };

  event.waitUntil((async () => {
    try {
      await self.registration.showNotification(payload.title, options);
    } catch (_) {}
    await broadcastToClients({
      type: 'RAWGO_PWA_PUSH_DISPLAYED',
      title: payload.title,
      tag: payload.tag,
      url: safeUrl
    });
  })());
});

self.addEventListener('notificationclick', (event) => {
  event.notification.close();
  const rawTarget = (event.notification.data && event.notification.data.url) || CONFIG.scope || '/';
  let targetUrl = new URL(CONFIG.scope || '/', self.location.origin).href;
  if (isSameOriginUrl(rawTarget)) {
    const u = new URL(rawTarget, self.location.origin);
    if (isWithinScope(u.pathname)) {
      targetUrl = u.href;
    }
  }

  event.waitUntil((async () => {
    const windowClients = await self.clients.matchAll({ type: 'window', includeUncontrolled: true });
    for (const client of windowClients) {
      if (client.url === targetUrl && 'focus' in client) {
        return client.focus();
      }
    }
    if (windowClients.length > 0 && 'focus' in windowClients[0]) {
      const c = windowClients[0];
      if ('navigate' in c) {
        try { await c.navigate(targetUrl); } catch (_) {}
      }
      return c.focus();
    }
    if (self.clients.openWindow) {
      return self.clients.openWindow(targetUrl);
    }
  })());
});

// Validated Client -> Service Worker control messages
self.addEventListener('message', (event) => {
  const data = event.data;
  if (!data || typeof data !== 'object' || typeof data.type !== 'string') {
    return;
  }
  if (event.origin && event.origin !== self.location.origin) {
    return;
  }

  switch (data.type) {
    case 'PING_IDENTITY':
      if (event.source && typeof event.source.postMessage === 'function') {
        event.source.postMessage({
          type: 'RAWGO_PWA_IDENTITY',
          namespace: CONFIG.namespace,
          version: CONFIG.app_version,
          buildHash: CONFIG.build_hash,
          scope: CONFIG.scope
        });
      }
      break;

    case 'SKIP_WAITING':
      event.waitUntil((async () => {
        await self.skipWaiting();
        await self.clients.claim();
        await broadcastToClients({ type: 'RAWGO_PWA_ACTIVATED', activatedByPrompt: true });
      })());
      break;

    case 'SET_IDENTITY_EPOCH': {
      const nextEpoch = String(data.epoch || 'guest').slice(0, 128);
      if (nextEpoch !== activeIdentityEpoch) {
        const prev = activeIdentityEpoch;
        activeIdentityEpoch = nextEpoch;
        if (prev !== 'guest') {
          event.waitUntil(purgePrivateCaches());
        }
      }
      break;
    }

    case 'CLEAR_PRIVATE_CACHE':
      activeIdentityEpoch = 'guest';
      event.waitUntil(purgePrivateCaches());
      break;

    case 'CLEAR_OWNED_CACHES':
      event.waitUntil((async () => {
        const keys = await caches.keys();
        const pfx = CONFIG.namespace + '-';
        await Promise.all(keys.filter((k) => k.startsWith(pfx)).map((k) => caches.delete(k)));
        await broadcastToClients({ type: 'RAWGO_PWA_CACHES_CLEARED' });
      })());
      break;

    case 'TRIGGER_OUTBOX_SYNC':
      event.waitUntil(replayPendingFromWorkerIDB());
      break;

    default:
      break;
  }
});
`, cfg.Namespace, cfg.AppVersion, cfg.BuildHash, string(cfgJSON))
	return []byte(script), nil
}
