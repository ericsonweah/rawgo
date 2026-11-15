'use strict';

/**
 * Zero-dependency O(1) Resumable Island Controller & W3C View-Transition Navigator
 * (`@rawgo/frontend/nexos` v1.12.0).
 *
 * Pairs with Go `primitives/nexosjs` v0.2.0 (`ResumableSnapshotCodec`, `PlanSelectiveHydration`,
 * and `BuildViewTransitionManifest`) using native DOM, `IntersectionObserver`,
 * `requestIdleCallback`, `matchMedia`, `document.startViewTransition`, and WebCrypto HMAC-SHA256.
 */

import { renderingError } from './RenderContract.js';

export const MIME_NEXOS_RESUMABLE_SNAPSHOT = 'application/vnd.nexos.resumable+json';
export const RESUMABLE_COMPACT_PREFIX = 'nxrs1';
export const RESUMABLE_HMAC_DOMAIN = 'nexos-resumable-snapshot-v1';

export const HYDRATION_STRATEGIES = Object.freeze([
  'eager',
  'visible',
  'idle',
  'interaction',
  'media',
]);

const RESERVED_VIEW_TRANSITION_IDENTS = new Set([
  'none',
  'auto',
  'initial',
  'inherit',
  'unset',
  'revert',
  'revert-layer',
  'match-element',
]);

const DEFAULT_DELEGATED_EVENTS = Object.freeze(['click', 'input', 'submit']);

const textEncoder = new TextEncoder();
const textDecoder = new TextDecoder();

function createNexosError(code, message, details = {}) {
  const err = renderingError(code, message, details);
  err.code = code;
  return err;
}

function cloneScope(val) {
  if (val === null || typeof val !== 'object') return val;
  if (typeof globalThis.structuredClone === 'function') {
    try {
      return globalThis.structuredClone(val);
    } catch {
      // Fall back to JSON clone for non-cloneable host wrappers
    }
  }
  return JSON.parse(JSON.stringify(val));
}

export function normalizeCleanPath(rawPath) {
  let s = String(rawPath ?? '').trim();
  const qIdx = s.indexOf('?');
  if (qIdx >= 0) s = s.slice(0, qIdx);
  const hIdx = s.indexOf('#');
  if (hIdx >= 0) s = s.slice(0, hIdx);
  if (!s) return '/';
  if (!s.startsWith('/')) s = `/${s}`;
  s = s.replace(/\/{2,}/g, '/');
  if (s.length > 1 && s.endsWith('/')) {
    s = s.slice(0, -1);
  }
  return s || '/';
}

export function normalizeHydrationStrategy(rawStrategy) {
  const norm = String(rawStrategy ?? '').trim().toLowerCase();
  if (norm === '' || norm === 'interaction') return 'interaction';
  if (norm === 'immediate' || norm === 'eager') return 'eager';
  if (norm === 'visible' || norm === 'idle' || norm === 'media') return norm;
  throw createNexosError(
    'NEXOS_HYDRATION_STRATEGY_INVALID',
    `Unsupported hydration strategy "${rawStrategy}".`,
    { strategy: String(rawStrategy) },
  );
}

function normalizeEventList(rawEvents, fallbackForInteraction = false) {
  const list = Array.isArray(rawEvents)
    ? rawEvents
    : (typeof rawEvents === 'string' ? rawEvents.split(',') : []);
  const out = [];
  const seen = new Set();
  for (const item of list) {
    const ev = String(item ?? '').trim().toLowerCase();
    if (!ev || !/^[a-z0-9:_-]+$/.test(ev)) continue;
    if (!seen.has(ev)) {
      seen.add(ev);
      out.push(ev);
    }
  }
  if (fallbackForInteraction && out.length === 0) {
    out.push('click');
  }
  return out;
}

function decodeBase64URLStrict(str) {
  if (typeof str !== 'string' || str.length === 0 || !/^[A-Za-z0-9_-]+$/.test(str) || str.length % 4 === 1) {
    throw new Error('Invalid base64url');
  }
  if (typeof Buffer !== 'undefined') {
    const b64 = str.replace(/-/g, '+').replace(/_/g, '/');
    const pad = b64.length % 4 === 0 ? '' : '='.repeat(4 - (b64.length % 4));
    return new Uint8Array(Buffer.from(b64 + pad, 'base64'));
  }
  const b64 = str.replace(/-/g, '+').replace(/_/g, '/');
  const pad = b64.length % 4 === 0 ? '' : '='.repeat(4 - (b64.length % 4));
  const bin = atob(b64 + pad);
  const out = new Uint8Array(bin.length);
  for (let i = 0; i < bin.length; i++) out[i] = bin.charCodeAt(i);
  return out;
}

function toSecretBytes(secret) {
  if (secret instanceof Uint8Array) return secret;
  if (ArrayBuffer.isView(secret)) {
    return new Uint8Array(secret.buffer, secret.byteOffset, secret.byteLength);
  }
  if (secret instanceof ArrayBuffer) return new Uint8Array(secret);
  if (typeof secret === 'string') return textEncoder.encode(secret);
  return null;
}

/**
 * Verifies an HMAC-SHA256-sealed `nxrs1.<kid>.<payload>.<mac>` resumable snapshot
 * via WebCrypto `crypto.subtle`, matching Go `ResumableSnapshotCodec.VerifyAndUnmarshalResumableSnapshot`.
 */
export async function verifyResumableSnapshotSeal(sealed, keyOrKeyMap, options = {}) {
  const subtle = globalThis.crypto?.subtle;
  if (!subtle) {
    throw createNexosError('NEXOS_CRYPTO_UNAVAILABLE', 'WebCrypto crypto.subtle is required for snapshot verification.');
  }

  const trimmed = String(sealed ?? '').trim();
  const parts = trimmed.split('.');
  if (parts.length !== 4 || parts[0] !== RESUMABLE_COMPACT_PREFIX || !parts[1] || !parts[2] || !parts[3]) {
    throw createNexosError('NEXOS_RESUMABLE_FORMAT_INVALID', 'Malformed sealed resumable snapshot envelope.');
  }

  const kid = parts[1];
  const b64Payload = parts[2];
  let suppliedMAC;
  try {
    suppliedMAC = decodeBase64URLStrict(parts[3]);
  } catch {
    throw createNexosError('NEXOS_RESUMABLE_SIGNATURE_INVALID', 'Malformed resumable snapshot HMAC tag.');
  }
  if (suppliedMAC.length !== 32) {
    throw createNexosError('NEXOS_RESUMABLE_SIGNATURE_INVALID', 'Invalid resumable snapshot HMAC tag length.');
  }

  let secretBytes = null;
  if (keyOrKeyMap instanceof Map) {
    secretBytes = toSecretBytes(keyOrKeyMap.get(kid));
  } else if (
    keyOrKeyMap &&
    typeof keyOrKeyMap === 'object' &&
    !(keyOrKeyMap instanceof Uint8Array) &&
    !ArrayBuffer.isView(keyOrKeyMap) &&
    !(keyOrKeyMap instanceof ArrayBuffer)
  ) {
    secretBytes = toSecretBytes(keyOrKeyMap[kid]);
  } else {
    secretBytes = toSecretBytes(keyOrKeyMap);
  }

  if (!secretBytes || secretBytes.length < 16) {
    throw createNexosError('NEXOS_RESUMABLE_UNKNOWN_KID', `Unknown or revoked resumable key ID "${kid}".`, { kid });
  }

  let payload;
  try {
    const rawJSON = decodeBase64URLStrict(b64Payload);
    payload = JSON.parse(textDecoder.decode(rawJSON));
  } catch {
    throw createNexosError('NEXOS_RESUMABLE_FORMAT_INVALID', 'Malformed resumable snapshot JSON.');
  }

  if (!payload || payload.v !== 1 || payload.kid !== kid || !payload.islandId || !payload.routePath) {
    throw createNexosError('NEXOS_RESUMABLE_FORMAT_INVALID', 'Resumable snapshot metadata mismatch.');
  }

  const kidByteLen = textEncoder.encode(kid).length;
  const routeByteLen = textEncoder.encode(payload.routePath).length;
  const islandByteLen = textEncoder.encode(payload.islandId).length;
  const canonicalInput = textEncoder.encode(
    `${RESUMABLE_HMAC_DOMAIN}|${kidByteLen}:${kid}|${routeByteLen}:${payload.routePath}|${islandByteLen}:${payload.islandId}|${b64Payload}`,
  );

  const cryptoKey = await subtle.importKey(
    'raw',
    secretBytes,
    { name: 'HMAC', hash: 'SHA-256' },
    false,
    ['verify'],
  );
  const macValid = await subtle.verify('HMAC', cryptoKey, suppliedMAC, canonicalInput);
  if (!macValid) {
    throw createNexosError('NEXOS_RESUMABLE_SIGNATURE_INVALID', 'Resumable snapshot HMAC verification failed.');
  }

  if (options.expectedRoutePath !== undefined) {
    const cleanExpected = normalizeCleanPath(options.expectedRoutePath);
    if (payload.routePath !== cleanExpected) {
      throw createNexosError(
        'NEXOS_RESUMABLE_ROUTE_MISMATCH',
        `Snapshot bound to route "${payload.routePath}" cannot be resumed on "${cleanExpected}".`,
        { snapshotRoute: payload.routePath, expectedRoute: cleanExpected },
      );
    }
  }

  const nowSec = typeof options.nowSeconds === 'number'
    ? options.nowSeconds
    : Math.floor(Date.now() / 1000);
  if (typeof payload.exp !== 'number' || payload.exp <= 0 || nowSec > payload.exp) {
    throw createNexosError('NEXOS_RESUMABLE_SNAPSHOT_EXPIRED', 'Resumable closure snapshot has expired.');
  }

  return Object.freeze({
    valid: true,
    kid,
    payload: {
      ...payload,
      scope: payload.scope && typeof payload.scope === 'object' ? cloneScope(payload.scope) : {},
    },
  });
}

function readAttr(el, attrName) {
  if (!el || typeof el !== 'object') return '';
  if (typeof el.getAttribute === 'function') {
    const val = el.getAttribute(attrName);
    if (val !== null && val !== undefined && val !== '') return String(val);
  }
  if (el.attributes && typeof el.attributes === 'object' && attrName in el.attributes) {
    return String(el.attributes[attrName] ?? '');
  }
  if (el.dataset && attrName.startsWith('data-')) {
    const camel = attrName
      .slice(5)
      .replace(/-([a-z])/g, (_, ch) => ch.toUpperCase());
    if (camel in el.dataset) return String(el.dataset[camel] ?? '');
  }
  return '';
}

function findIslandAncestor(target, root) {
  let curr = target;
  while (curr && curr !== root) {
    const id = readAttr(curr, 'data-nexos-island') || readAttr(curr, 'data-nexos-resumable-root');
    if (id) {
      return { islandId: id, element: curr };
    }
    if (typeof curr.closest === 'function' && !curr.parentElement && !curr.parentNode) {
      const matched = curr.closest('[data-nexos-island], [data-nexos-resumable-root]');
      if (matched) {
        const matchedId = readAttr(matched, 'data-nexos-island') || readAttr(matched, 'data-nexos-resumable-root');
        if (matchedId) return { islandId: matchedId, element: matched };
      }
      break;
    }
    curr = curr.parentElement || curr.parentNode || null;
  }
  return null;
}

// ============================================================================
// 1. ResumableIslandController (O(1) Event Delegation + Lazy Observer/Idle Wake)
// ============================================================================

export class ResumableIslandController {
  #root;
  #win;
  #moduleLoader;
  #capture;
  #idleTimeoutMs;
  #observerOptions;
  #intersectionObserverFactory;
  #requestIdleFn;
  #cancelIdleFn;
  #matchMediaFn;
  #onError;
  #sealKeys;
  #expectedRoutePath;

  #islands = new Map();
  #inflightModules = new Map();
  #loadedModules = new Map();
  #resumedPromises = new Map();
  #resumedSet = new Set();

  #attachedEvents = new Set();
  #boundDelegatedHandler;

  #intersectionObserver = null;
  #observedElements = new Map();
  #idleHandles = new Map();
  #mediaCleanups = new Map();
  #disposed = false;

  #stats = {
    registered: 0,
    moduleLoads: 0,
    deduplicatedHits: 0,
    resumedCount: 0,
  };

  constructor(options = {}) {
    this.#win = options.window || globalThis.window || globalThis;
    this.#root = options.root || options.document || globalThis.document || null;
    this.#moduleLoader = typeof options.moduleLoader === 'function'
      ? options.moduleLoader
      : (moduleUrl) => import(moduleUrl);
    this.#capture = Boolean(options.capture);
    this.#idleTimeoutMs = Number(options.idleTimeoutMs) > 0 ? Number(options.idleTimeoutMs) : 1500;
    this.#observerOptions = {
      rootMargin: '200px 0px',
      threshold: 0,
      ...(options.observerOptions || {}),
    };
    this.#intersectionObserverFactory = options.intersectionObserverFactory || null;
    this.#requestIdleFn = options.requestIdleCallback
      || (typeof this.#win?.requestIdleCallback === 'function'
        ? this.#win.requestIdleCallback.bind(this.#win)
        : null);
    this.#cancelIdleFn = options.cancelIdleCallback
      || (typeof this.#win?.cancelIdleCallback === 'function'
        ? this.#win.cancelIdleCallback.bind(this.#win)
        : null);
    this.#matchMediaFn = options.matchMedia
      || (typeof this.#win?.matchMedia === 'function'
        ? this.#win.matchMedia.bind(this.#win)
        : null);
    this.#onError = typeof options.onError === 'function' ? options.onError : null;
    this.#sealKeys = options.sealKeys || null;
    this.#expectedRoutePath = options.expectedRoutePath;

    this.#boundDelegatedHandler = (event) => {
      void this.handleDelegatedEvent(event);
    };

    if (this.#root && options.autoAttach !== false) {
      this.attach(this.#root, options.delegatedEvents || DEFAULT_DELEGATED_EVENTS);
    }
  }

  /**
   * Attaches O(1) root-delegated listeners (`click`, `input`, `submit` by default) without
   * binding per-island listeners or eagerly loading island modules.
   */
  attach(root = this.#root, eventTypes = DEFAULT_DELEGATED_EVENTS) {
    if (this.#disposed) return this;
    if (root && root !== this.#root) {
      this.#detachAllListeners();
      this.#root = root;
    }
    if (!this.#root || typeof this.#root.addEventListener !== 'function') {
      return this;
    }
    for (const rawType of eventTypes) {
      const evType = String(rawType ?? '').trim().toLowerCase();
      if (!evType || this.#attachedEvents.has(evType)) continue;
      this.#root.addEventListener(evType, this.#boundDelegatedHandler, this.#capture);
      this.#attachedEvents.add(evType);
    }
    return this;
  }

  /**
   * Scans `root` for `<script type="application/vnd.nexos.resumable+json" data-nexos-resumable="...">`
   * snapshot descriptors emitted by Go `RenderResumableScriptTag` and registers each island.
   */
  discover(root = this.#root) {
    if (!root || typeof root.querySelectorAll !== 'function') {
      return [];
    }
    const scripts = root.querySelectorAll(
      `script[type="${MIME_NEXOS_RESUMABLE_SNAPSHOT}"], script[data-nexos-resumable]`,
    );
    const discoveredIds = [];
    for (const scriptEl of scripts) {
      const rawText = String(scriptEl.textContent ?? scriptEl.innerHTML ?? '').trim();
      let parsed = {};
      if (rawText) {
        parsed = JSON.parse(rawText);
      }
      const islandId = String(parsed.islandId || readAttr(scriptEl, 'data-nexos-resumable')).trim();
      const moduleUrl = String(parsed.moduleUrl || readAttr(scriptEl, 'data-nexos-module')).trim();
      if (!islandId || !moduleUrl) continue;

      const hostElement = this.#resolveIslandElement(islandId, root);
      this.registerSnapshot({
        islandId,
        moduleUrl,
        exportName: parsed.exportName || readAttr(scriptEl, 'data-nexos-export') || 'resume',
        routePath: parsed.routePath || '/',
        strategy: parsed.strategy || readAttr(scriptEl, 'data-nexos-strategy') || 'interaction',
        events: parsed.events || readAttr(scriptEl, 'data-nexos-events') || ['click'],
        mediaQuery: parsed.mediaQuery || readAttr(scriptEl, 'data-nexos-media') || '',
        kid: parsed.kid || '',
        exp: parsed.exp || 0,
        sealed: parsed.sealed || '',
        scope: parsed.scope || {},
      }, hostElement);
      discoveredIds.push(islandId);
    }
    return discoveredIds;
  }

  /**
   * Registers an island snapshot and schedules its wake strategy (`eager`, `visible`, `idle`,
   * `media`, or passive `interaction` event delegation).
   */
  registerSnapshot(descriptor, element = null) {
    if (this.#disposed) {
      throw createNexosError('NEXOS_CONTROLLER_DISPOSED', 'ResumableIslandController has been disposed.');
    }
    if (!descriptor || typeof descriptor !== 'object') {
      throw createNexosError('NEXOS_RESUMABLE_INVALID_INPUT', 'Snapshot descriptor must be an object.');
    }
    const islandId = String(descriptor.islandId ?? descriptor.id ?? '').trim();
    const moduleUrl = String(descriptor.moduleUrl ?? '').trim();
    if (!islandId || !moduleUrl) {
      throw createNexosError('NEXOS_RESUMABLE_INVALID_INPUT', 'Snapshot requires islandId and moduleUrl.');
    }

    const strategy = normalizeHydrationStrategy(descriptor.strategy);
    const events = normalizeEventList(descriptor.events, strategy === 'interaction');
    const resolvedElement = element || descriptor.element || this.#resolveIslandElement(islandId, this.#root);

    const record = {
      islandId,
      moduleUrl,
      exportName: String(descriptor.exportName || 'resume').trim() || 'resume',
      routePath: normalizeCleanPath(descriptor.routePath || '/'),
      strategy,
      events,
      mediaQuery: String(descriptor.mediaQuery || '').trim(),
      kid: String(descriptor.kid || ''),
      exp: Number(descriptor.exp || 0),
      sealed: String(descriptor.sealed || ''),
      scope: descriptor.scope && typeof descriptor.scope === 'object' ? cloneScope(descriptor.scope) : {},
      preventDefaultOnSubmit: descriptor.preventDefaultOnSubmit !== false,
      element: resolvedElement || null,
    };

    const isNew = !this.#islands.has(islandId);
    this.#islands.set(islandId, record);
    if (isNew) {
      this.#stats.registered += 1;
    }

    if (events.length > 0) {
      this.attach(this.#root, events);
    }

    if (strategy === 'eager') {
      void this.resumeIsland(islandId, { trigger: 'eager' });
    } else if (strategy === 'visible') {
      this.#scheduleVisibleWake(record);
    } else if (strategy === 'idle') {
      this.#scheduleIdleWake(record);
    } else if (strategy === 'media') {
      this.#scheduleMediaWake(record);
    }

    return record;
  }

  /**
   * Loads `moduleUrl` lazily while deduplicating concurrent inflight module imports
   * so simultaneous events or shared-module islands invoke `moduleLoader` only once.
   */
  async loadModule(moduleUrl) {
    const key = String(moduleUrl ?? '').trim();
    if (!key) {
      throw createNexosError('NEXOS_MODULE_URL_EMPTY', 'Island moduleUrl cannot be empty.');
    }
    if (this.#loadedModules.has(key)) {
      this.#stats.deduplicatedHits += 1;
      return this.#loadedModules.get(key);
    }
    if (this.#inflightModules.has(key)) {
      this.#stats.deduplicatedHits += 1;
      return this.#inflightModules.get(key);
    }

    this.#stats.moduleLoads += 1;
    const inflight = Promise.resolve()
      .then(() => this.#moduleLoader(key))
      .then((mod) => {
        this.#loadedModules.set(key, mod);
        return mod;
      })
      .finally(() => {
        this.#inflightModules.delete(key);
      });

    this.#inflightModules.set(key, inflight);
    return inflight;
  }

  /**
   * Handles a root-delegated browser event (`click`, `input`, `submit`, etc.) and wakes
   * the matching island in O(1) without eager hydration.
   */
  async handleDelegatedEvent(event) {
    if (this.#disposed || !event || !event.type) return null;
    const eventType = String(event.type).toLowerCase();
    const hit = findIslandAncestor(event.target, this.#root);
    if (!hit) return null;

    const record = this.#islands.get(hit.islandId);
    if (!record) return null;

    if (this.#resumedSet.has(record.islandId)) {
      return null;
    }

    if (record.events.length > 0 && !record.events.includes(eventType)) {
      return null;
    }

    if (eventType === 'submit' && record.preventDefaultOnSubmit && typeof event.preventDefault === 'function') {
      event.preventDefault();
    }

    record.element = record.element || hit.element;
    return this.resumeIsland(record.islandId, {
      trigger: 'interaction',
      event,
      element: hit.element,
    });
  }

  /**
   * Resumes `islandId` at most once, optionally verifying its HMAC seal if `sealKeys` was configured,
   * canceling pending idle/visible/media observers, importing its module (deduplicated), and invoking its export.
   */
  async resumeIsland(islandId, context = {}) {
    const id = String(islandId ?? '').trim();
    const record = this.#islands.get(id);
    if (!record) {
      throw createNexosError('NEXOS_ISLAND_NOT_FOUND', `Unknown resumable island "${id}".`, { islandId: id });
    }
    if (this.#resumedPromises.has(id)) {
      return this.#resumedPromises.get(id);
    }

    this.#cancelPendingWatchers(id);

    const task = (async () => {
      try {
        let verifiedScope = cloneScope(record.scope);
        if (this.#sealKeys && record.sealed) {
          const verified = await verifyResumableSnapshotSeal(record.sealed, this.#sealKeys, {
            expectedRoutePath: this.#expectedRoutePath ?? record.routePath,
          });
          verifiedScope = verified.payload.scope;
        }

        const mod = await this.loadModule(record.moduleUrl);
        const fn = mod?.[record.exportName]
          || mod?.default?.[record.exportName]
          || (typeof mod?.default === 'function' ? mod.default : null);
        if (typeof fn !== 'function') {
          throw createNexosError(
            'NEXOS_ISLAND_EXPORT_MISSING',
            `Module "${record.moduleUrl}" does not export function "${record.exportName}".`,
            { islandId: id, moduleUrl: record.moduleUrl, exportName: record.exportName },
          );
        }

        const hostEl = context.element || record.element || this.#resolveIslandElement(id, this.#root);
        record.element = hostEl || null;
        const trigger = context.trigger || record.strategy;

        const handlerResult = await fn({
          islandId: id,
          element: hostEl || null,
          scope: verifiedScope,
          sealed: record.sealed,
          routePath: record.routePath,
          strategy: record.strategy,
          trigger,
          event: context.event || null,
          deadline: context.deadline || null,
          entry: context.entry || null,
          controller: this,
        });

        this.#resumedSet.add(id);
        this.#stats.resumedCount += 1;
        if (hostEl && typeof hostEl.setAttribute === 'function') {
          hostEl.setAttribute('data-nexos-resumed', 'true');
        }

        return Object.freeze({
          islandId: id,
          resumed: true,
          trigger,
          moduleUrl: record.moduleUrl,
          result: handlerResult,
        });
      } catch (err) {
        this.#resumedPromises.delete(id);
        if (this.#onError) {
          this.#onError(err, { islandId: id, moduleUrl: record.moduleUrl });
        }
        throw err;
      }
    })();

    this.#resumedPromises.set(id, task);
    return task;
  }

  isResumed(islandId) {
    return this.#resumedSet.has(String(islandId ?? '').trim());
  }

  getSnapshot(islandId) {
    const rec = this.#islands.get(String(islandId ?? '').trim());
    if (!rec) return null;
    return Object.freeze({
      ...rec,
      events: Object.freeze([...rec.events]),
      scope: cloneScope(rec.scope),
    });
  }

  getStats() {
    return Object.freeze({
      ...this.#stats,
      inflightCount: this.#inflightModules.size,
    });
  }

  dispose() {
    if (this.#disposed) return;
    this.#disposed = true;
    this.#detachAllListeners();
    if (this.#intersectionObserver) {
      this.#intersectionObserver.disconnect?.();
      this.#intersectionObserver = null;
    }
    this.#observedElements.clear();

    for (const [, idleEntry] of this.#idleHandles) {
      if (idleEntry.viaTimeout) {
        clearTimeout(idleEntry.handle);
      } else if (this.#cancelIdleFn) {
        this.#cancelIdleFn(idleEntry.handle);
      }
    }
    this.#idleHandles.clear();

    for (const [, cleanup] of this.#mediaCleanups) {
      cleanup();
    }
    this.#mediaCleanups.clear();
  }

  #resolveIslandElement(islandId, root) {
    if (!root || typeof root.querySelector !== 'function') return null;
    return (
      root.querySelector(`[data-nexos-island="${islandId}"]`) ||
      root.querySelector(`[data-nexos-resumable-root="${islandId}"]`) ||
      null
    );
  }

  #ensureIntersectionObserver() {
    if (this.#intersectionObserver) return this.#intersectionObserver;
    const callback = (entries) => {
      for (const entry of entries) {
        if (!entry.isIntersecting && !(entry.intersectionRatio > 0)) continue;
        const ids = this.#observedElements.get(entry.target);
        if (!ids) continue;
        for (const islandId of [...ids]) {
          void this.resumeIsland(islandId, { trigger: 'visible', entry, element: entry.target });
        }
      }
    };

    if (typeof this.#intersectionObserverFactory === 'function') {
      this.#intersectionObserver = this.#intersectionObserverFactory(callback, this.#observerOptions);
    } else if (typeof this.#win?.IntersectionObserver === 'function') {
      this.#intersectionObserver = new this.#win.IntersectionObserver(callback, this.#observerOptions);
    }
    return this.#intersectionObserver;
  }

  #scheduleVisibleWake(record) {
    const el = record.element || this.#resolveIslandElement(record.islandId, this.#root);
    if (!el) return;
    record.element = el;
    const observer = this.#ensureIntersectionObserver();
    if (!observer || typeof observer.observe !== 'function') {
      // Fallback to idle schedule if IntersectionObserver is unavailable in environment
      this.#scheduleIdleWake(record);
      return;
    }
    let setForEl = this.#observedElements.get(el);
    if (!setForEl) {
      setForEl = new Set();
      this.#observedElements.set(el, setForEl);
      observer.observe(el);
    }
    setForEl.add(record.islandId);
  }

  #scheduleIdleWake(record) {
    const id = record.islandId;
    if (this.#idleHandles.has(id)) return;
    if (this.#requestIdleFn) {
      const handle = this.#requestIdleFn(
        (deadline) => {
          this.#idleHandles.delete(id);
          if (!this.#disposed && !this.#resumedSet.has(id)) {
            void this.resumeIsland(id, { trigger: 'idle', deadline });
          }
        },
        { timeout: this.#idleTimeoutMs },
      );
      this.#idleHandles.set(id, { handle, viaTimeout: false });
    } else {
      const handle = setTimeout(() => {
        this.#idleHandles.delete(id);
        if (!this.#disposed && !this.#resumedSet.has(id)) {
          void this.resumeIsland(id, {
            trigger: 'idle',
            deadline: { didTimeout: false, timeRemaining: () => 16 },
          });
        }
      }, 1);
      this.#idleHandles.set(id, { handle, viaTimeout: true });
    }
  }

  #scheduleMediaWake(record) {
    const id = record.islandId;
    if (!record.mediaQuery || !this.#matchMediaFn) return;
    const mql = this.#matchMediaFn(record.mediaQuery);
    if (!mql) return;
    if (mql.matches) {
      void this.resumeIsland(id, { trigger: 'media' });
      return;
    }
    const onChange = (ev) => {
      if (ev?.matches || mql.matches) {
        const cleanup = this.#mediaCleanups.get(id);
        if (cleanup) cleanup();
        this.#mediaCleanups.delete(id);
        if (!this.#disposed && !this.#resumedSet.has(id)) {
          void this.resumeIsland(id, { trigger: 'media' });
        }
      }
    };
    if (typeof mql.addEventListener === 'function') {
      mql.addEventListener('change', onChange);
      this.#mediaCleanups.set(id, () => mql.removeEventListener('change', onChange));
    } else if (typeof mql.addListener === 'function') {
      mql.addListener(onChange);
      this.#mediaCleanups.set(id, () => mql.removeListener(onChange));
    }
  }

  #cancelPendingWatchers(islandId) {
    const record = this.#islands.get(islandId);
    if (record?.element && this.#observedElements.has(record.element)) {
      const setForEl = this.#observedElements.get(record.element);
      setForEl.delete(islandId);
      if (setForEl.size === 0) {
        this.#observedElements.delete(record.element);
        this.#intersectionObserver?.unobserve?.(record.element);
      }
    }
    const idleEntry = this.#idleHandles.get(islandId);
    if (idleEntry) {
      if (idleEntry.viaTimeout) {
        clearTimeout(idleEntry.handle);
      } else if (this.#cancelIdleFn) {
        this.#cancelIdleFn(idleEntry.handle);
      }
      this.#idleHandles.delete(islandId);
    }
    const mediaCleanup = this.#mediaCleanups.get(islandId);
    if (mediaCleanup) {
      mediaCleanup();
      this.#mediaCleanups.delete(islandId);
    }
  }

  #detachAllListeners() {
    if (!this.#root || typeof this.#root.removeEventListener !== 'function') {
      this.#attachedEvents.clear();
      return;
    }
    for (const evType of this.#attachedEvents) {
      this.#root.removeEventListener(evType, this.#boundDelegatedHandler, this.#capture);
    }
    this.#attachedEvents.clear();
  }
}

// ============================================================================
// 2. ViewTransitionNavigator (W3C document.startViewTransition + Reduced Motion)
// ============================================================================

/**
 * Sanitizes an arbitrary identifier into a safe CSS `<custom-ident>` for `view-transition-name`,
 * matching Go `SanitizeViewTransitionName` character-for-character.
 */
export function sanitizeViewTransitionName(raw) {
  const trimmed = String(raw ?? '').trim();
  let buf = '';
  let prevDash = false;

  for (const ch of trimmed) {
    const code = ch.codePointAt(0);
    if ((code >= 97 && code <= 122) || (code >= 48 && code <= 57) || code === 95) {
      buf += ch;
      prevDash = false;
    } else if (code >= 65 && code <= 90) {
      buf += String.fromCharCode(code + 32);
      prevDash = false;
    } else if (ch === '-' || ch === ':' || ch === '/' || ch === '.' || ch === ' ') {
      if (buf.length > 0 && !prevDash) {
        buf += '-';
        prevDash = true;
      }
    }
    if (buf.length >= 64) {
      break;
    }
  }

  let ident = buf.replace(/^-+|-+$/g, '');
  if (!ident) {
    return 'nx-vt-el';
  }
  if ((ident[0] >= '0' && ident[0] <= '9') || ident.startsWith('--')) {
    ident = `nx-${ident.replace(/^-+/, '')}`;
  }
  if (RESERVED_VIEW_TRANSITION_IDENTS.has(ident)) {
    ident = `nx-vt-${ident}`;
  }
  return ident;
}

function validateSelectorToken(selector) {
  const trimmed = String(selector ?? '').trim();
  if (!trimmed || trimmed.length > 256 || /[{};\\<>@\r\n]/.test(trimmed)) {
    throw createNexosError(
      'NEXOS_VIEW_TRANSITION_SELECTOR_INVALID',
      `Invalid or unsafe CSS selector "${selector}".`,
    );
  }
  return trimmed;
}

export function validateDOMPatchOp(rawOp) {
  if (!rawOp || typeof rawOp !== 'object') {
    throw createNexosError('NEXOS_VIEW_TRANSITION_PATCH_INVALID', 'DOMPatchOp must be an object.');
  }
  const targetSelector = validateSelectorToken(rawOp.targetSelector);
  const op = String(rawOp.op ?? '').trim().toLowerCase();
  if (!['replace', 'update-text', 'set-attr', 'remove-attr', 'append', 'remove'].includes(op)) {
    throw createNexosError('NEXOS_VIEW_TRANSITION_PATCH_INVALID', `Unsupported DOMPatchOp "${rawOp.op}".`);
  }

  const clean = {
    op,
    targetSelector,
    html: rawOp.html ?? '',
    text: rawOp.text ?? '',
    attrName: String(rawOp.attrName ?? '').trim(),
    attrValue: rawOp.attrValue ?? '',
  };

  if (op === 'set-attr' || op === 'remove-attr') {
    const attrLower = clean.attrName.toLowerCase();
    if (!attrLower || /[\s="'>/]/.test(attrLower)) {
      throw createNexosError('NEXOS_VIEW_TRANSITION_PATCH_INVALID', 'Attribute name is empty or malformed.');
    }
    if (attrLower.startsWith('on')) {
      throw createNexosError(
        'NEXOS_VIEW_TRANSITION_UNSAFE_ATTR',
        `Inline event handler attribute "${clean.attrName}" is forbidden.`,
      );
    }
    if (
      op === 'set-attr' &&
      (attrLower === 'href' || attrLower === 'src' || attrLower === 'action' || attrLower === 'formaction' || attrLower === 'xlink:href')
    ) {
      const valNorm = String(clean.attrValue ?? '').trim().toLowerCase();
      if (valNorm.startsWith('javascript:') || valNorm.startsWith('vbscript:') || valNorm.startsWith('data:text/html')) {
        throw createNexosError('NEXOS_VIEW_TRANSITION_UNSAFE_URL', 'Dangerous URL scheme in DOMPatchOp attribute value.');
      }
    }
  }
  return clean;
}

export class ViewTransitionNavigator {
  #doc;
  #win;
  #matchMediaFn;
  #reducedMotionOverride;

  constructor(options = {}) {
    this.#doc = options.document || globalThis.document || null;
    this.#win = options.window || globalThis.window || globalThis;
    this.#matchMediaFn = options.matchMedia
      || (typeof this.#win?.matchMedia === 'function' ? this.#win.matchMedia.bind(this.#win) : null);
    this.#reducedMotionOverride = typeof options.reducedMotion === 'boolean' ? options.reducedMotion : null;
  }

  /**
   * Evaluates whether `prefers-reduced-motion: reduce` is active.
   */
  prefersReducedMotion(policy = null, override = null) {
    if (typeof override === 'boolean') return override;
    if (typeof this.#reducedMotionOverride === 'boolean') return this.#reducedMotionOverride;
    if (policy && policy.respectSystemPreference === false) return false;
    if (typeof this.#matchMediaFn !== 'function') return false;
    const query = policy?.mediaQuery || '(prefers-reduced-motion: reduce)';
    const mql = this.#matchMediaFn(query);
    return Boolean(mql?.matches);
  }

  /**
   * Validates all `patchOps` atomically up front and applies them in deterministic order.
   */
  applyDOMPatches(patchOps = [], root = this.#doc) {
    if (!Array.isArray(patchOps) || patchOps.length === 0) {
      return [];
    }
    if (!root || typeof root.querySelector !== 'function') {
      throw createNexosError('NEXOS_DOCUMENT_MISSING', 'ViewTransitionNavigator requires a document with querySelector.');
    }

    // Validate every operation before mutating any DOM node so invalid ops fail atomically.
    const validated = patchOps.map((op) => validateDOMPatchOp(op));
    const applied = [];

    for (const op of validated) {
      const target = root.querySelector(op.targetSelector);
      if (!target) {
        applied.push({ op: op.op, targetSelector: op.targetSelector, matched: false });
        continue;
      }

      switch (op.op) {
        case 'replace':
          target.innerHTML = String(op.html ?? '');
          break;
        case 'update-text':
          target.textContent = String(op.text ?? '');
          break;
        case 'set-attr':
          if (typeof target.setAttribute === 'function') {
            target.setAttribute(op.attrName, String(op.attrValue ?? ''));
          } else if (target.attributes) {
            target.attributes[op.attrName] = String(op.attrValue ?? '');
          }
          break;
        case 'remove-attr':
          if (typeof target.removeAttribute === 'function') {
            target.removeAttribute(op.attrName);
          } else if (target.attributes) {
            delete target.attributes[op.attrName];
          }
          break;
        case 'append':
          if (typeof target.insertAdjacentHTML === 'function') {
            target.insertAdjacentHTML('beforeend', String(op.html ?? ''));
          } else {
            target.innerHTML = `${target.innerHTML ?? ''}${String(op.html ?? '')}`;
          }
          break;
        case 'remove':
          target.remove?.();
          break;
      }
      applied.push({ op: op.op, targetSelector: op.targetSelector, matched: true });
    }

    return applied;
  }

  /**
   * Executes a W3C View Transition from a `ViewTransitionManifest` (generated by Go `BuildViewTransitionManifest`),
   * automatically bypassing `document.startViewTransition` when `prefers-reduced-motion: reduce` is active
   * or when the View Transitions API is unsupported, while still applying DOM patches deterministically.
   */
  async navigate(manifest = {}, options = {}) {
    const doc = options.document || this.#doc;
    if (!doc) {
      throw createNexosError('NEXOS_DOCUMENT_MISSING', 'ViewTransitionNavigator.navigate requires a document.');
    }

    const patchOps = Array.isArray(manifest.patchOps) ? manifest.patchOps : [];
    const validatedOps = patchOps.map((op) => validateDOMPatchOp(op));
    const sharedRaw = Array.isArray(manifest.sharedElements) ? manifest.sharedElements : [];

    const usedNames = new Map();
    const sharedBindings = sharedRaw.map((item) => {
      const fromSelector = validateSelectorToken(item.fromSelector);
      const toSelector = validateSelectorToken(item.toSelector);
      const candidate = sanitizeViewTransitionName(item.transitionName || item.name);
      const seenCount = usedNames.get(candidate) || 0;
      const transitionName = seenCount > 0 ? `${candidate}-${seenCount + 1}` : candidate;
      usedNames.set(candidate, seenCount + 1);
      return {
        transitionName,
        fromSelector,
        toSelector,
        classes: Array.isArray(item.classes) ? item.classes.map((c) => sanitizeViewTransitionName(c)) : [],
      };
    });

    const policy = manifest.reducedMotionFallback || null;
    const reducedMotion = this.prefersReducedMotion(policy, options.reducedMotion);
    const bypassForMotion = reducedMotion && (policy?.bypassStartViewTransition !== false);
    const canStartTransition = typeof doc.startViewTransition === 'function';

    if (bypassForMotion || !canStartTransition) {
      const appliedPatches = this.applyDOMPatches(validatedOps, doc);
      if (typeof options.updateDOM === 'function') {
        await options.updateDOM(doc);
      }
      return Object.freeze({
        ok: true,
        skippedTransition: true,
        reason: bypassForMotion ? 'prefers-reduced-motion' : 'unsupported',
        appliedPatches,
        sharedCount: 0,
        fromRoute: normalizeCleanPath(manifest.fromRoute || '/'),
        toRoute: normalizeCleanPath(manifest.toRoute || '/'),
        direction: manifest.direction || 'forward',
      });
    }

    let styleEl = null;
    if (manifest.cssRules && doc.head && typeof doc.createElement === 'function') {
      styleEl = doc.createElement('style');
      styleEl.setAttribute?.('data-nexos-vt-style', 'active');
      styleEl.textContent = String(manifest.cssRules);
      doc.head.appendChild?.(styleEl);
    }

    const oldTaggedElements = [];
    const newTaggedElements = [];
    for (const binding of sharedBindings) {
      const fromEl = doc.querySelector(binding.fromSelector);
      if (fromEl && fromEl.style) {
        fromEl.style.viewTransitionName = binding.transitionName;
        oldTaggedElements.push(fromEl);
      }
    }

    let appliedPatches = [];
    try {
      const transition = doc.startViewTransition(async () => {
        for (const oldEl of oldTaggedElements) {
          if (oldEl.style) oldEl.style.viewTransitionName = '';
        }
        appliedPatches = this.applyDOMPatches(validatedOps, doc);
        if (typeof options.updateDOM === 'function') {
          await options.updateDOM(doc);
        }
        for (const binding of sharedBindings) {
          const toEl = doc.querySelector(binding.toSelector);
          if (toEl && toEl.style) {
            toEl.style.viewTransitionName = binding.transitionName;
            newTaggedElements.push(toEl);
          }
        }
      });

      if (transition?.updateCallbackDone) {
        await transition.updateCallbackDone;
      }
      if (transition?.finished) {
        await transition.finished;
      }

      return Object.freeze({
        ok: true,
        skippedTransition: false,
        reason: 'completed',
        appliedPatches,
        sharedCount: sharedBindings.length,
        fromRoute: normalizeCleanPath(manifest.fromRoute || '/'),
        toRoute: normalizeCleanPath(manifest.toRoute || '/'),
        direction: manifest.direction || 'forward',
      });
    } finally {
      for (const oldEl of oldTaggedElements) {
        if (oldEl.style) oldEl.style.viewTransitionName = '';
      }
      for (const newEl of newTaggedElements) {
        if (newEl.style) newEl.style.viewTransitionName = '';
      }
      if (styleEl && options.cleanupStyles !== false) {
        styleEl.remove?.();
      }
    }
  }
}
