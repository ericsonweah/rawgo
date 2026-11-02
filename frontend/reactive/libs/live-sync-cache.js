
'use strict';
// resources/assets/js/reactive/libs/live-sync-cache.js

/**
 * Cross-browser/device cache sync using RawNode.Live rooms.
 *
 * - Works with createCache() instances.
 * - Avoids echo/feedback loops using an originId.
 * - Supports allow/deny lists for keys.
 * - Uses cache.subscribeAll if available, otherwise falls back to cache.subscribe('*', ...).
 */
export function attachLiveSyncedCache(cache, opts = {}) {
  const live = globalThis.RawNode?.Live;

  if (!live || typeof live.room !== 'function') {
    console.warn('[live-sync-cache] RawNode.Live is not available; live sync disabled.');
    return { detach() {} };
  }

  const roomName = opts.room || 'state:default';
  const event = opts.event || 'cache:update';

  const allow = Array.isArray(opts.allowKeys) ? new Set(opts.allowKeys.map(String)) : null;
  const deny = Array.isArray(opts.denyKeys) ? new Set(opts.denyKeys.map(String)) : null;

  const shouldSync = (key) => {
    const k = String(key);
    if (allow && !allow.has(k)) return false;
    if (deny && deny.has(k)) return false;
    return true;
  };

  const originId = Math.random().toString(36).slice(2);
  const room = live.room(roomName);

  let applyingRemote = false;

  // 1) Apply remote patches
  const chan = room.on(event, (patch) => {
    if (!patch) return;
    if (patch.originId === originId) return;

    const { type, key, value, meta } = patch;

    if (!shouldSync(key)) return;

    applyingRemote = true;
    try {
      if (type === 'set') cache.set(key, value, meta || {});
      else if (type === 'delete') cache.del(key);
      else if (type === 'clear') cache.clear();
    } finally {
      applyingRemote = false;
    }
  });

  // 2) Publish local changes
  const publish = (evt) => {
    if (applyingRemote) return;
    if (!evt) return;

    const type = evt.type;
    const key = evt.key;

    // Some events (like clear) might not include a key
    if (key != null && !shouldSync(key)) return;

    room.emit(event, {
      originId,
      type,
      key,
      value: evt.value,
      meta: evt.meta,
      ts: Date.now(),
    });
  };

  const offCache =
    typeof cache.subscribeAll === 'function'
      ? cache.subscribeAll(publish)
      : cache.subscribe('*', publish);

  return {
    detach() {
      try { offCache && offCache(); } catch {}
      try { room.off(chan); } catch {}
    },
  };
}
