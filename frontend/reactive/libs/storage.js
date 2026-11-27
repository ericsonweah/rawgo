
/* eslint-env browser, es2020 */
// resources/assets/js/reactive/libs/storage.js
// Back-compatible IndexedDB adapter + new, feature-rich IDB persistence driver.
// Build‑free, zero‑dependency. ESM primary; tiny UMD footer at bottom.

// ───────────────────────────────────────────────────────────────────────────────
// Environment guards & small shims (no globals leaked)                         // UPDATED:
// ───────────────────────────────────────────────────────────────────────────────
const G = typeof globalThis !== "undefined" ? globalThis
        : typeof window !== "undefined" ? window
        : typeof self !== "undefined" ? self
        : {};
const HAS_IDB = typeof indexedDB !== "undefined" && !!indexedDB;
const HAS_BC  = typeof BroadcastChannel === "function";
const HAS_RAF = typeof G.requestAnimationFrame === "function";
const HAS_RIC = typeof G.requestIdleCallback === "function";
const HAS_CRYPTO = typeof crypto !== "undefined" && !!crypto.subtle;
const HAS_COMPRESSION = typeof CompressionStream === "function" && typeof DecompressionStream === "function";
const MONO = (G.performance && typeof G.performance.now === "function") ? () => G.performance.now() : () => Date.now();

let __warnedSSR = false;

// ───────────────────────────────────────────────────────────────────────────────
// Scheduler (shared for this module only)                                      // UPDATED:
// ───────────────────────────────────────────────────────────────────────────────
/** @typedef {'microtask'|'raf'|'idle'} ScheduleMode */
let __SCHED = { mode: "microtask", sliceMs: 7 };

/**
 * Configure non-blocking policy for this module (global).
 * @param {{ mode?: 'microtask'|'raf'|'idle', sliceMs?: number }} policy
 */
export function configureIDBScheduler(policy = {}) {            // UPDATED:
  if (!policy) return;
  if (policy.mode && (policy.mode === "microtask" || policy.mode === "raf" || policy.mode === "idle")) __SCHED.mode = policy.mode;
  if (typeof policy.sliceMs === "number" && policy.sliceMs > 0) __SCHED.sliceMs = policy.sliceMs | 0;
}

function _yieldOnce(mode) {
  if (mode === "raf" && HAS_RAF) return new Promise(r => G.requestAnimationFrame(() => r()));
  if (mode === "idle" && HAS_RIC) return new Promise(r => G.requestIdleCallback(() => r(), { timeout: Math.max(4, Math.min(50, __SCHED.sliceMs)) }));
  return Promise.resolve();
}
async function _sliceLoop(count, fn, policy = __SCHED) {
  let i = 0;
  while (i < count) {
    const endAt = MONO() + (policy.sliceMs | 0 || 7);
    do {
      await fn(i++);
    } while (i < count && MONO() < endAt);
    if (i < count) await _yieldOnce(policy.mode);
  }
}

// ───────────────────────────────────────────────────────────────────────────────
// Utilities                                                                    // UPDATED:
// ───────────────────────────────────────────────────────────────────────────────
const _textEncoder = typeof TextEncoder === "function" ? new TextEncoder() : null;
const _textDecoder = typeof TextDecoder === "function" ? new TextDecoder() : null;
const _strToU8 = (s) => (_textEncoder ? _textEncoder.encode(s) : new Uint8Array(Array.from(String(s)).map(c => c.charCodeAt(0))));
const _u8ToStr = (u) => (_textDecoder ? _textDecoder.decode(u) : String.fromCharCode.apply(null, Array.from(u)));

function _randId() { return Math.random().toString(36).slice(2) + Date.now().toString(36); }
function _clamp(n, lo, hi) { return n < lo ? lo : n > hi ? hi : n; }

function adler32(u8) {                                                // UPDATED: tiny checksum
  let a = 1, b = 0;
  for (let i=0; i<u8.length; i++) { a = (a + u8[i]) % 65521; b = (b + a) % 65521; }
  return ((b << 16) | a) >>> 0;
}
function toBase64(u8) {
  if (typeof btoa === "function") return btoa(String.fromCharCode(...u8));
  try { return Buffer.from(u8).toString("base64"); } catch { return ""; }
}
function fromBase64(s) {
  if (typeof atob === "function") return new Uint8Array([...atob(String(s))].map(c => c.charCodeAt(0)));
  try { return new Uint8Array(Buffer.from(String(s), "base64")); } catch { return new Uint8Array(); }
}

/** JSON codec by default (caller may override) */
const DEFAULT_CODEC = {
  serialize: (v) => JSON.stringify(v),
  deserialize: (s) => JSON.parse(String(s))
};

// ───────────────────────────────────────────────────────────────────────────────
// Legacy tiny driver (kept for back‑compat).                                   // IMPORTANT: Back compatible path
// ───────────────────────────────────────────────────────────────────────────────
/**
 * Legacy minimal driver used by older code to persist a single snapshot under one store.
 * @param {{ dbName?:string, storeName?:string }} [cfg]
 * @returns {{ save(key:string, value:any):Promise<boolean>, load(key:string):Promise<any|null> }}
 */
export function createIDBDriver({ dbName = "rnr-cache", storeName = "reactiveMap" } = {}) {
  if (!HAS_IDB) {
    if (!__warnedSSR && typeof console !== "undefined") { __warnedSSR = true; try { console.warn("[idb] IndexedDB not available – using in‑memory stub"); } catch {} }
    const mem = new Map();
    return {
      async save(key, value) { mem.set(key, value); return true; },
      async load(key) { return mem.has(key) ? mem.get(key) : null; }
    };
  }

  let db = null;
  function open() {
    if (db) return Promise.resolve(db);
    return new Promise((resolve, reject) => {
      const req = indexedDB.open(dbName, 1);
      req.onupgradeneeded = () => {
        const d = req.result;
        if (!d.objectStoreNames.contains(storeName)) d.createObjectStore(storeName);
      };
      req.onsuccess = () => resolve(req.result);
      req.onerror = () => reject(req.error);
    }).then((d) => {
      db = d;
      db.onversionchange = () => { try { db.close(); } catch {} db = null; };
      return db;
    });
  }

  async function save(key, value) {
    const d = await open();
    return new Promise((resolve, reject) => {
      const tx = d.transaction(storeName, "readwrite");
      tx.oncomplete = () => resolve(true);
      tx.onerror = () => reject(tx.error);
      tx.objectStore(storeName).put(value, key);
    });
  }
  async function load(key) {
    const d = await open();
    return new Promise((resolve, reject) => {
      const tx = d.transaction(storeName, "readonly");
      tx.onerror = () => reject(tx.error);
      const req = tx.objectStore(storeName).get(key);
      req.onsuccess = () => resolve(req.result || null);
      req.onerror = () => reject(req.error);
    });
  }
  return { save, load };
}

// Keep default export for legacy imports.
export default createIDBDriver;

// ───────────────────────────────────────────────────────────────────────────────
// New: IDB persistence driver (feature‑complete)                                // UPDATED:
// ───────────────────────────────────────────────────────────────────────────────

/**
 * @typedef {object} IDBOptions
 * @property {string} [dbName]                // default: 'rawnode-reactive-cache'
 * @property {number} [version]               // default: 1 (bump for schema changes)
 * @property {string} [store]                 // default: 'kv'
 * @property {string[]} [extraStores]         // optional additional stores
 * @property {(db:IDBDatabase, oldV:number, newV:number)=>void} [upgrade] // onupgradeneeded hook (additive)
 * @property {{ ttlIndex?: boolean, tagIndex?: boolean }} [indexes]
 * @property {{ maxChunkBytes?: number, useCompression?: boolean, useEncryption?: boolean }} [payload]
 * @property {{ serialize?:(v:any)=>string, deserialize?:(s:string)=>any }} [codec] // default JSON
 * @property {{ deriveKey?:(passphrase:string)=>Promise<CryptoKey>, key?:CryptoKey, ivBytes?:number }} [crypto] // AES-GCM
 * @property {{ mode?:'microtask'|'raf'|'idle', sliceMs?:number }} [scheduler]
 * @property {string} [channel]               // BroadcastChannel name, default: 'rnr-idb'
 * @property {(e:any)=>void} [onError]        // error sink
 */

/**
 * @typedef {object} IDBDriver
 * @property {(key:string)=>Promise<any|null>} get
 * @property {(key:string, value:any, meta?:{ ttl?:number, tags?:string[], compress?:boolean })=>Promise<void>} set
 * @property {(key:string)=>Promise<boolean>} has
 * @property {(key:string)=>Promise<void>} del
 * @property {(prefix?:string)=>Promise<void>} clear
 * @property {(keys:string[])=>Promise<Array<any|null>>} mget
 * @property {(entries:Array<[string, any, object?]>)=>Promise<void>} mset
 * @property {(opts:{ prefix?:string, index?:'ttl'|'tag', range?:any, limit?:number, reverse?:boolean,
 *                    onChunk?:(rows:Array<{key:string, value:any}>)=>void })=>Promise<void>} scan
 * @property {(now?:number)=>Promise<number>} sweep
 * @property {() => Promise<void>} close
 * @property {() => boolean} available
 * @property {(fn:(tx:IDBTransaction)=>Promise<any>|any, mode?:'readonly'|'readwrite')=>Promise<any>} withTxn
 */

/**
 * Create a feature‑rich IndexedDB persistence driver for cache/resource.
 * Non‑blocking by design; sliced operations; schema migrations; TTL/SWR; tag index; chunking; cross‑tab broadcast.
 * @param {IDBOptions} opts
 * @returns {IDBDriver}
 */
export function idbPersistence(opts = {}) {                                    // UPDATED:
  if (!HAS_IDB) return _memoryPersistence(opts);

  const cfg = Object.assign({
    dbName: "rawnode-reactive-cache",
    version: 1,
    store: "kv",
    extraStores: [],
    indexes: { ttlIndex: true, tagIndex: true },
    payload: { maxChunkBytes: 512 * 1024, useCompression: false, useEncryption: false },
    codec: DEFAULT_CODEC,
    crypto: { key: null, ivBytes: 12 },
    scheduler: { mode: __SCHED.mode, sliceMs: __SCHED.sliceMs },
    channel: "rnr-idb",
    onError: (e) => { try { console.warn("[idb]", e?.name || "Error", e?.message || e); } catch {} }
  }, opts || {});

  // keep this driver’s scheduling independent but aligned to module defaults
  const POLICY = {
    mode: (cfg.scheduler && cfg.scheduler.mode) || __SCHED.mode,
    sliceMs: (cfg.scheduler && cfg.scheduler.sliceMs) | 0 || __SCHED.sliceMs
  };

  // DB connection management (single live connection per dbName)
  /** @type {IDBDatabase|null} */ let _db = null;
  /** @type {Promise<IDBDatabase>|null} */ let _openP = null;
  /** @type {Promise<void>|null} */ let _closeP = null;

  // Broadcast channel (best-effort)
  let _bc = null;
  function _openChannel() {
    if (!_bc && HAS_BC && cfg.channel) {
      try { _bc = new BroadcastChannel(String(cfg.channel)); } catch {}
    }
  }
  _openChannel();
  const _emit = (msg) => { try { _bc && _bc.postMessage(Object.assign({ db: cfg.dbName, t: Date.now() }, msg)); } catch {} };

  function _open() {
    if (_closeP) return _closeP.then(() => _open());
    _openChannel();
    if (_db) return Promise.resolve(_db);
    if (_openP) return _openP;
    _openP = new Promise((resolve, reject) => {
      let req = null;
      try { req = indexedDB.open(cfg.dbName, cfg.version | 0 || 1); } catch (e) { reject(e); return; }

      req.onupgradeneeded = (e) => {
        const db = req.result;
        // Ensure stores
        ensureStore(db, cfg.store, { keyPath: "key" });
        for (const s of (cfg.extraStores || [])) if (!db.objectStoreNames.contains(s)) db.createObjectStore(String(s));

        // Default auxiliary stores
        ensureStore(db, "meta", { keyPath: "key" });
        ensureStore(db, "chunks", { keyPath: "ck" });
        ensureStore(db, "tags", { keyPath: "tk" });

        // Indexes
        try {
          if (cfg.indexes && cfg.indexes.ttlIndex) {
            const s = req.transaction.objectStore(cfg.store);
            if (!s.indexNames.contains("by_expiresAt")) s.createIndex("by_expiresAt", "expiresAt", { unique: false });
          }
        } catch {}
        try {
          if (cfg.indexes && cfg.indexes.tagIndex) {
            const m = req.transaction.objectStore("meta");
            if (!m.indexNames.contains("by_tag")) m.createIndex("by_tag", "tags", { multiEntry: true });
            const t = req.transaction.objectStore("tags");
            if (!t.indexNames.contains("by_tag")) t.createIndex("by_tag", "tag", { unique: false });
          }
        } catch {}

        // User migration hook
        try { typeof cfg.upgrade === "function" && cfg.upgrade(db, e.oldVersion | 0, db.version | 0); } catch (er) { cfg.onError(er); }
      };

      req.onsuccess = () => {
        const db = req.result;
        _db = db;
        db.onversionchange = () => { try { db.close(); } catch {}; if (_db === db) { _db = null; _openP = null; } };
        _openP = null;
        resolve(_db);
      };
      req.onerror = () => { const err = req.error; _openP = null; reject(err); };
      req.onblocked = () => { /* best-effort: app can close other tabs to proceed */ };
    });
    return _openP;
  }
  function ensureStore(db, name, opts) {
    if (!db.objectStoreNames.contains(name)) db.createObjectStore(name, opts || undefined);
  }

  // ── helpers: encode/decode payload (serialize → [compress] → [encrypt])       // UPDATED:
  async function encodeValue(value, { compress, encrypt }) {
    const s = cfg.codec.serialize(value);
    let u8 = _strToU8(s);
    let cmp = null, enc = null;

    if (compress === true && cfg.payload.useCompression === true && HAS_COMPRESSION && u8.length > 64) {
      try {
        const cs = new CompressionStream("gzip");
        const out = await new Response(new Blob([u8]).stream().pipeThrough(cs)).arrayBuffer();
        u8 = new Uint8Array(out);
        cmp = "gzip";
      } catch {}
    }
    if (encrypt === true && cfg.payload.useEncryption === true && (cfg.crypto && (cfg.crypto.key || cfg.crypto.deriveKey))) {
      try {
        const key = cfg.crypto.key || (cfg.crypto.deriveKey ? await cfg.crypto.deriveKey("") : null);
        const iv = crypto.getRandomValues(new Uint8Array(_clamp(cfg.crypto.ivBytes | 0 || 12, 12, 16)));
        const ct = await crypto.subtle.encrypt({ name: "AES-GCM", iv }, key, u8);
        u8 = new Uint8Array(ct);
        enc = { alg: "AES-GCM", iv: toBase64(iv) };
      } catch {}
    }
    const checksum = adler32(u8);
    return { u8, cmp, enc, checksum };
  }
  async function decodeValue(buf, meta) {
    let u8 = buf instanceof Uint8Array ? buf : new Uint8Array(buf || []);
    try {
      if (meta && meta.enc && meta.enc.alg === "AES-GCM" && HAS_CRYPTO && (cfg.crypto && (cfg.crypto.key || cfg.crypto.deriveKey))) {
        const key = cfg.crypto.key || (cfg.crypto.deriveKey ? await cfg.crypto.deriveKey("") : null);
        const iv = fromBase64(meta.enc.iv);
        const pt = await crypto.subtle.decrypt({ name: "AES-GCM", iv }, key, u8);
        u8 = new Uint8Array(pt);
      }
    } catch {}
    try {
      if (meta && meta.cmp === "gzip" && HAS_COMPRESSION) {
        const ds = new DecompressionStream("gzip");
        const out = await new Response(new Blob([u8]).stream().pipeThrough(ds)).arrayBuffer();
        u8 = new Uint8Array(out);
      }
    } catch {}
    if (meta && meta.checksum != null) {
      const got = adler32(u8);
      if (got !== meta.checksum) throw new Error("checksum_mismatch");
    }
    return cfg.codec.deserialize(_u8ToStr(u8));
  }

  async function withTxn(fn, mode = "readonly", stores = [cfg.store]) {        // UPDATED:
    const d = await _open();
    return new Promise((resolve, reject) => {
      const tx = d.transaction(stores, mode);
      let done = false;
      tx.oncomplete = () => { if (!done) { done = true; resolve(); } };
      tx.onerror = () => { if (!done) { done = true; reject(tx.error); } };
      try {
        const r = fn(tx);
        if (r && typeof r.then === "function") {
          r.then((v) => { /* value ignored; commit is automatic */ }).catch((e) => reject(e));
        }
      } catch (e) { reject(e); }
    });
  }

  // ── Public driver methods                                                     // UPDATED:

  async function get(key) {
    const d = await _open();
    return new Promise((resolve, reject) => {
      const tx = d.transaction([cfg.store, "chunks"], "readonly");
      const txDone = new Promise((res) => { tx.oncomplete = () => res(); });
      const s = tx.objectStore(cfg.store);
      const req = s.get(key);
      tx.onerror = () => reject(tx.error);
      req.onsuccess = async () => {
        const rec = req.result;
        if (!rec) { await txDone; resolve(null); return; }
        // TTL soft-evict
        if (rec.expiresAt && Date.now() >= rec.expiresAt) {
          // schedule delete (background)
          withTxn((t) => t.objectStore(cfg.store).delete(key), "readwrite").catch(() => {});
          await txDone;
          resolve(null);
          return;
        }
        try {
          if (!rec.chunks || rec.chunks.length === 0) {
            // inline: value may be string or ArrayBuffer
            const buf = typeof rec.value === "string" ? _strToU8(rec.value) : new Uint8Array(rec.value || []);
            const v = await decodeValue(buf, rec);
            await txDone;
            resolve(v);
          } else {
            // chunked: reassemble under budget
            const chunks = rec.chunks.slice();
            const vals = [];
            // We cannot open further requests outside tx; re-open a read txn for reliability:
            await withTxn(async (t2) => {
              await _sliceLoop(chunks.length, (i) => new Promise((r) => {
                const g = t2.objectStore("chunks").get(chunks[i]);
                g.onsuccess = () => { vals[i] = g.result ? (g.result.data || g.result) : new Uint8Array(); r(); };
                g.onerror = () => { vals[i] = new Uint8Array(); r(); };
              }), POLICY);
            }, "readonly", ["chunks"]);
            const total = vals.reduce((n, u) => n + (u && u.byteLength || 0), 0);
            const joined = new Uint8Array(total);
            let off = 0; for (let i=0;i<vals.length;i++) { const u=vals[i]||new Uint8Array(); joined.set(u, off); off += u.byteLength; }
            const v = await decodeValue(joined, rec);
            await txDone;
            resolve(v);
          }
        } catch (e) {
          cfg.onError(e);
          await txDone;
          resolve(null);
        }
      };
    });
  }

  async function has(key) {
    const d = await _open();
    return new Promise((resolve, reject) => {
      const tx = d.transaction(cfg.store, "readonly");
      const txDone = new Promise((res) => { tx.oncomplete = () => res(); });
      const req = tx.objectStore(cfg.store).getKey(key);
      tx.onerror = () => reject(tx.error);
      req.onsuccess = async () => { const found = req.result != null; await txDone; resolve(found); };
    });
  }

  async function set(key, value, meta = {}) {
    const ttl = meta && meta.ttl ? Math.max(0, meta.ttl | 0) : 0;
    const expiresAt = ttl > 0 ? (Date.now() + ttl) : 0;
    const compress = meta && meta.compress === true;
    const encrypt = cfg.payload.useEncryption === true;

    // encode
    let enc;
    try { enc = await encodeValue(value, { compress, encrypt }); }
    catch (e) { cfg.onError(e); enc = { u8: _strToU8(cfg.codec.serialize(value)) }; }

    const maxBytes = Math.max(0, cfg.payload.maxChunkBytes | 0 || 0);
    const chunked = maxBytes > 0 && enc.u8.length > maxBytes;

    return withTxn(async (tx) => {
      const kv = tx.objectStore(cfg.store);
      const metaS = tx.objectStore("meta");
      const tagS  = tx.objectStore("tags");
      const chunkS = tx.objectStore("chunks");

      let rec = { key, expiresAt, size: enc.u8.length };
      if (!chunked) {
        rec.value = enc.u8.buffer.slice(enc.u8.byteOffset, enc.u8.byteOffset + enc.u8.byteLength);
      } else {
        const n = Math.ceil(enc.u8.length / maxBytes);
        rec.chunks = [];
        await _sliceLoop(n, (i) => new Promise((r) => {
          const ck = "ck:" + key + ":" + i + ":" + _randId();
          rec.chunks.push(ck);
          const start = i * maxBytes;
          const end = Math.min(enc.u8.length, start + maxBytes);
          const part = enc.u8.subarray(start, end);
          const put = chunkS.put({ ck, data: part.buffer.slice(part.byteOffset, part.byteOffset + part.byteLength) });
          put.onsuccess = () => r();
          put.onerror   = () => r();
        }), POLICY);
      }
      if (enc.cmp) rec.cmp = enc.cmp;
      if (enc.enc) rec.enc = enc.enc;
      if (enc.checksum != null) rec.checksum = enc.checksum;

      kv.put(rec);

      // meta + tags
      const tags = Array.isArray(meta.tags) ? meta.tags.filter(Boolean).map(String) : [];
      metaS.put({ key, savedAt: Date.now(), size: enc.u8.length, tags });
      if (tags.length) {
        await _sliceLoop(tags.length, (i) => new Promise((r) => {
          const tag = tags[i];
          tagS.put({ tk: tag + "::" + key, key, tag }).onsuccess = () => r();
        }), POLICY);
      }
    }, "readwrite", [cfg.store, "meta", "tags", "chunks"]).then(() => {
      _emit({ type: "set", key });
    }).catch(async (e) => {
      // Best-effort quota handling
      if (e && (e.name === "QuotaExceededError" || e.message?.includes("Quota"))) {
        try {
          await _progressiveCompaction();
          // retry once
          return set(key, value, meta);
        } catch {}
      }
      cfg.onError(e);
    });
  }

  async function del(key) {
    await withTxn((tx) => {
      tx.objectStore(cfg.store).delete(key);
      // clean tag rows (best-effort)
      const m = tx.objectStore("meta");
      const g = m.get(key);
      g.onsuccess = () => {
        const rec = g.result;
        if (rec && Array.isArray(rec.tags) && rec.tags.length) {
          const t = tx.objectStore("tags");
          rec.tags.forEach((tag) => { try { t.delete(tag + "::" + key); } catch {} });
        }
        try { m.delete(key); } catch {}
      };
    }, "readwrite", [cfg.store, "meta", "tags"]).catch((e) => cfg.onError(e));
    _emit({ type: "del", key });
  }

  async function clear(prefix) {
    if (!prefix) {
      await withTxn((tx) => {
        tx.objectStore(cfg.store).clear();
        try { tx.objectStore("meta").clear(); } catch {}
        try { tx.objectStore("tags").clear(); } catch {}
        try { tx.objectStore("chunks").clear(); } catch {}
      }, "readwrite", [cfg.store, "meta", "tags", "chunks"]);
      _emit({ type: "clear" });
      return;
    }
    // prefix-only: sliced cursor delete
    const range = IDBKeyRange.bound(prefix, prefix + "\uffff");
    const d = await _open();
    await new Promise((resolve) => {
      const tx = d.transaction([cfg.store, "meta", "tags"], "readwrite");
      const s = tx.objectStore(cfg.store).openCursor(range);
      s.onsuccess = (e) => {
        const c = e.target.result;
        if (c) {
          const k = c.key;
          c.delete();
          try { tx.objectStore("meta").delete(k); } catch {}
          // tags best-effort: meta has tags; if missing we skip
          c.continue();
        } else resolve();
      };
      s.onerror = () => resolve();
    });
    _emit({ type: "clear", prefix });
  }

  async function mget(keys) {
    const out = new Array(keys.length);
    await _sliceLoop(keys.length, async (i) => {
      out[i] = await get(keys[i]);
    }, POLICY);
    return out;
  }

  async function mset(entries) {
    const len = Array.isArray(entries) ? entries.length : 0;
    if (!len) return;
    let i = 0;
    while (i < len) {
      const endAt = MONO() + (POLICY.sliceMs | 0 || 7);
      do {
        const [k, v, m] = entries[i++];
        // eslint-disable-next-line no-await-in-loop
        await set(String(k), v, m || {});
      } while (i < len && MONO() < endAt);
      if (i < len) await _yieldOnce(POLICY.mode);
    }
  }

  async function scan({ prefix, index, range, limit, reverse, onChunk } = {}) {
    const d = await _open();
    const items = [];
    function pushRow(k, v) {
      items.push({ key: k, value: v });
    }
    const budget = POLICY.sliceMs | 0 || 7;
    const onFlush = async () => {
      if (items.length && typeof onChunk === "function") {
        try { onChunk(items.splice(0, items.length)); } catch {}
        await _yieldOnce(POLICY.mode);
      }
    };

    const doGet = async (k, tx) => {
      const rec = await new Promise((res) => {
        const g = tx.objectStore(cfg.store).get(k);
        g.onsuccess = () => res(g.result || null);
        g.onerror = () => res(null);
      });
      if (!rec) return null;
      if (rec.expiresAt && Date.now() >= rec.expiresAt) { // soft-evict
        try { tx.objectStore(cfg.store).delete(k); } catch {}
        return null;
      }
      if (!rec.chunks || rec.chunks.length === 0) {
        const buf = typeof rec.value === "string" ? _strToU8(rec.value) : new Uint8Array(rec.value || []);
        return decodeValue(buf, rec);
      }
      // chunked → reassemble with a separate read-only txn
      const vals = [];
      await withTxn(async (t2) => {
        for (let i=0;i<rec.chunks.length;i++) {
          await new Promise((r) => {
            const g = t2.objectStore("chunks").get(rec.chunks[i]);
            g.onsuccess = () => { vals[i] = g.result ? (g.result.data || g.result) : new Uint8Array(); r(); };
            g.onerror = () => { vals[i] = new Uint8Array(); r(); };
          });
        }
      }, "readonly", ["chunks"]);
      const total = vals.reduce((n, u) => n + (u && u.byteLength || 0), 0);
      const joined = new Uint8Array(total);
      let off = 0; for (let i=0;i<vals.length;i++) { const u=vals[i]||new Uint8Array(); joined.set(u, off); off += u.byteLength; }
      return decodeValue(joined, rec);
    };

    await new Promise((resolve) => {
      const tx = d.transaction([cfg.store, "meta", "tags"], "readonly");
      let source;
      if (index === "ttl") {
        try { source = tx.objectStore(cfg.store).index("by_expiresAt"); } catch { source = tx.objectStore(cfg.store); }
      } else if (index === "tag") {
        try {
          const i = tx.objectStore("tags").index("by_tag");
          const rk = range != null ? IDBKeyRange.only(String(range)) : undefined;
          const rq = i.openCursor(rk, reverse ? "prev" : "next");
          let count = 0;
          rq.onsuccess = async (e) => {
            const c = e.target.result;
            if (c) {
              const key = c.value.key;
              const v = await doGet(key, tx);
              if (v != null) pushRow(key, v);
              count++;
              if (limit && count >= limit) { resolve(); return; }
              if (MONO() % 1 === 0 && MONO() - (tx.__sliceStart || (tx.__sliceStart = MONO())) > budget) {
                tx.__sliceStart = MONO();
                await onFlush();
              }
              c.continue();
            } else { resolve(); }
          };
          rq.onerror = () => resolve();
          return;
        } catch { /* fall through to prefix */ }
      } else {
        source = tx.objectStore(cfg.store);
      }

      let kr = undefined;
      if (prefix != null) kr = IDBKeyRange.bound(String(prefix), String(prefix) + "\uffff");
      const rq = (source && source.openCursor(kr, reverse ? "prev" : "next")) || null;
      let count = 0;
      if (!rq) { resolve(); return; }
      rq.onsuccess = async (e) => {
        const c = e.target.result;
        if (c) {
          const key = c.key;
          const v = await doGet(key, tx);
          if (v != null) pushRow(key, v);
          count++;
          if (limit && count >= limit) { resolve(); return; }
          // budgeted flush
          if (MONO() - (tx.__sliceStart || (tx.__sliceStart = MONO())) > budget) {
            tx.__sliceStart = MONO();
            await onFlush();
          }
          c.continue();
        } else { resolve(); }
      };
      rq.onerror = () => resolve();
    });

    await onFlush(); // final
  }

  async function sweep(now = Date.now()) {
    // Remove by ttl index when present; fall back to full scan.
    let removed = 0;
    const d = await _open();
    await new Promise((resolve) => {
      const tx = d.transaction(cfg.store, "readwrite");
      let source = tx.objectStore(cfg.store);
      try { if (source.indexNames.contains && source.indexNames.contains("by_expiresAt")) source = source.index("by_expiresAt"); } catch {}
      const rk = IDBKeyRange.upperBound(now);
      const rq = (source.openCursor && source.openCursor(rk)) || null;
      if (!rq) { resolve(); return; }
      rq.onsuccess = (e) => {
        const c = e.target.result;
        if (c) {
          const rec = c.value || {};
          if (rec.expiresAt && rec.expiresAt <= now) { c.delete(); removed++; }
          c.continue();
        } else resolve();
      };
      rq.onerror = () => resolve();
    });
    if (removed) _emit({ type: "sweep", removed });
    return removed;
  }

  function close() {
    if (_closeP) return _closeP;
    const db = _db; const opening = _openP;
    try { _bc?.close(); } catch {} _bc = null;
    _closeP = Promise.resolve(db || opening).then((d) => {
      try { d?.close(); } catch {}
      if (_db === d) _db = null;
    }, () => {}).finally(() => { _openP = null; _closeP = null; });
    return _closeP;
  }

  function available() { return HAS_IDB; }

  // Helpers for compaction/quota
  async function _progressiveCompaction() {
    // 1) remove expired
    try { await sweep(Date.now()); } catch {}
    // 2) prune tag rows without meta
    const d = await _open();
    await new Promise((resolve) => {
      const tx = d.transaction(["tags", "meta"], "readwrite");
      const rq = tx.objectStore("tags").openCursor();
      rq.onsuccess = (e) => {
        const c = e.target.result;
        if (c) {
          const key = c.value.key;
          const get = tx.objectStore("meta").getKey(key);
          get.onsuccess = () => { if (!get.result) try { c.delete(); } catch {} c.continue(); };
          get.onerror = () => { c.continue(); };
        } else resolve();
      };
      rq.onerror = () => resolve();
    });
    // 3) prune orphan chunks
    const inUse = new Set();
    await new Promise((resolve) => {
      const tx = d.transaction(cfg.store, "readonly");
      tx.objectStore(cfg.store).openCursor().onsuccess = (e) => {
        const c = e.target.result; if (!c) { resolve(); return; }
        const rec = c.value || {};
        if (rec && Array.isArray(rec.chunks)) rec.chunks.forEach((ck) => inUse.add(ck));
        c.continue();
      };
    });
    await new Promise((resolve) => {
      const tx = d.transaction("chunks", "readwrite");
      tx.objectStore("chunks").openCursor().onsuccess = (e) => {
        const c = e.target.result; if (!c) { resolve(); return; }
        if (!inUse.has(c.key)) try { c.delete(); } catch {}
        c.continue();
      };
    });
  }

  return {
    get, set, has, del, clear, mget, mset, scan, sweep,
    close, available,
    withTxn: (fn, mode = "readonly") => withTxn(fn, mode, [cfg.store, "meta", "tags", "chunks"])
  };
}

// ───────────────────────────────────────────────────────────────────────────────
// SSR/memory fallback for idbPersistence                                       // UPDATED:
// ───────────────────────────────────────────────────────────────────────────────
function _memoryPersistence(userOpts = {}) {
  if (!__warnedSSR && typeof console !== "undefined") { __warnedSSR = true; try { console.warn("[idb] IndexedDB not available – memory driver is active"); } catch {} }
  const m = new Map();
  const tags = new Map(); // tag -> Set(key)
  const expiries = new Map(); // key -> expiresAt
  function now() { return Date.now(); }
  return {
    async get(k){ const e = expiries.get(k); if (e && now() >= e) { await this.del(k); return null; } return m.has(k) ? m.get(k) : null; },
    async set(k,v,meta){ if (meta && meta.ttl>0) expiries.set(k, now()+ (meta.ttl|0)); if (meta && Array.isArray(meta.tags)) meta.tags.forEach(t=>{ if(!tags.has(t)) tags.set(t,new Set()); tags.get(t).add(k); }); m.set(k,v); },
    async has(k){ return m.has(k); },
    async del(k){ m.delete(k); expiries.delete(k); tags.forEach(set=>set.delete(k)); },
    async clear(prefix){ if (!prefix) { m.clear(); expiries.clear(); tags.clear(); return; } for (const k of Array.from(m.keys())) if (String(k).startsWith(prefix)) { m.delete(k); expiries.delete(k); tags.forEach(s=>s.delete(k)); } },
    async mget(keys){ return Promise.all(keys.map(k => this.get(k))); },
    async mset(entries){ for (const [k,v,meta] of entries) await this.set(k,v,meta); },
    async scan({ prefix, onChunk } = {}){ const rows = []; for (const [k,v] of m) if (!prefix || String(k).startsWith(prefix)) rows.push({key:k, value:v}); if (typeof onChunk === "function") onChunk(rows); },
    async sweep(nowTs){ let r=0; for (const [k,e] of expiries) if ((nowTs||now()) >= e) { await this.del(k); r++; } return r; },
    async close(){}, available(){ return false; }, withTxn(fn){ return Promise.resolve(fn(null)); }
  };
}

// ───────────────────────────────────────────────────────────────────────────────
// Maintenance & introspection helpers (free functions)                          // UPDATED:
// ───────────────────────────────────────────────────────────────────────────────

/** Estimate usage/quota for the origin (best‑effort). */
export async function estimateIDBUsage(/*dbName*/) {
  try {
    if (navigator && navigator.storage && typeof navigator.storage.estimate === "function") {
      const { usage, quota } = await navigator.storage.estimate();
      return { usage: usage | 0 || 0, quota };
    }
  } catch {}
  return { usage: 0, quota: undefined };
}

/** Compact: prune orphan chunks + stale tag rows. */
export async function compactIDB(dbName = "rawnode-reactive-cache", opts = {}) {
  if (!HAS_IDB) return { freed: 0 };
  const freed = { bytes: 0 };
  await _withDb(dbName, async (db) => {
    // collect in-use chunks
    const inUse = new Set();
    await _scanStore(db, "kv", (rec) => { if (rec && Array.isArray(rec.chunks)) rec.chunks.forEach((ck) => inUse.add(ck)); }, opts);
    // delete orphans
    await _mutateStore(db, "chunks", "readwrite", (s, budget) => s.openCursor().onsuccess = function (e) {
      const c = e.target.result; if (!c) return;
      if (!inUse.has(c.key)) { try { freed.bytes += (c.value && c.value.data && c.value.data.byteLength) || 0; c.delete(); } catch {} }
      c.continue();
    });
    // prune tags with no meta
    await _mutateStores(db, ["tags", "meta"], "readwrite", (t) => {
      const ti = t.objectStore("tags"); const mi = t.objectStore("meta");
      ti.openCursor().onsuccess = function (e) {
        const c = e.target.result; if (!c) return;
        const key = c.value && c.value.key;
        const g = mi.getKey(key);
        g.onsuccess = () => { if (!g.result) try { c.delete(); } catch {} c.continue(); };
        g.onerror = () => c.continue();
      };
    });
  });
  return { freed: freed.bytes | 0 };
}

/** Remove expired records cooperatively. */
export async function sweepExpired(dbName = "rawnode-reactive-cache", opts = {}) {
  if (!HAS_IDB) return { removed: 0 };
  let removed = 0;
  const now = opts && opts.now ? opts.now : Date.now();
  await _withDb(dbName, async (db) => {
    const run = (s) => {
      let source = s;
      try { if (s.indexNames && s.indexNames.contains("by_expiresAt")) source = s.index("by_expiresAt"); } catch {}
      const rq = source.openCursor(IDBKeyRange.upperBound(now));
      rq.onsuccess = function (e) {
        const c = e.target.result; if (!c) return;
        const rec = c.value || {};
        if (rec.expiresAt && rec.expiresAt <= now) { try { c.delete(); removed++; } catch {} }
        c.continue();
      };
    };
    await _mutateStore(db, "kv", "readwrite", (s) => run(s));
  });
  return { removed };
}

/** List keys by store/prefix. */
export async function listIDBKeys(dbName = "rawnode-reactive-cache", opts = {}) {
  if (!HAS_IDB) return [];
  const { store = "kv", prefix = "", limit = Infinity } = opts || {};
  const keys = [];
  await _withDb(dbName, async (db) => {
    await _scanStore(db, store, (rec, key) => {
      if (!prefix || String(key).startsWith(prefix)) keys.push(String(key));
      return keys.length < limit;
    }, { budgetMs: (opts && opts.budgetMs) || __SCHED.sliceMs });
  });
  return keys;
}

/** Export a JSON snapshot (decoded values) filtered by prefix and size budget. */
export async function exportIDBSnapshot(dbName = "rawnode-reactive-cache", opts = {}) {
  const limitBytes = Math.max(0, (opts && opts.limitBytes) | 0 || Infinity);
  const prefix = (opts && opts.prefix) || "";
  const rows = [];
  let size = 0;
  if (!HAS_IDB) return JSON.stringify(rows);
  await _withDb(dbName, async (db) => {
    const d = { mode: __SCHED.mode, sliceMs: __SCHED.sliceMs };
    const s = db.transaction(["kv", "chunks"], "readonly").objectStore("kv");
    await new Promise((resolve) => {
      const rq = s.openCursor(prefix ? IDBKeyRange.bound(prefix, prefix + "\uffff") : null);
      rq.onsuccess = async (e) => {
        const c = e.target.result; if (!c) { resolve(); return; }
        const rec = c.value || {};
        if (rec.expiresAt && Date.now() >= rec.expiresAt) { c.continue(); return; }
        let val = null;
        try {
          if (!rec.chunks || rec.chunks.length === 0) {
            const buf = typeof rec.value === "string" ? _strToU8(rec.value) : new Uint8Array(rec.value || []);
            val = await (async () => {
              try { return await (async () => DEFAULT_CODEC.deserialize(_u8ToStr(buf)))(); } catch { return await (async () => decodeValue(buf, rec))(); }
            })();
          } else {
            const vals = [];
            await _mutateStore(db, "chunks", "readonly", (cs) => {
              let i = 0;
              const cq = cs.openCursor();
              // We’ll just read individually to stay small
            });
            // simpler: read chunks one by one
            for (let i=0;i<rec.chunks.length;i++) {
              const ab = await new Promise((res) => {
                const tx = db.transaction("chunks", "readonly"); const g = tx.objectStore("chunks").get(rec.chunks[i]);
                g.onsuccess = () => res(g.result ? (g.result.data || g.result) : new ArrayBuffer(0));
                g.onerror = () => res(new ArrayBuffer(0));
              });
              vals.push(new Uint8Array(ab));
            }
            const total = vals.reduce((n,u)=>n + (u && u.byteLength || 0),0);
            const joined = new Uint8Array(total); let off=0; for (const u of vals) { joined.set(u,off); off+=u.byteLength; }
            val = await decodeValue(joined, rec);
          }
        } catch { /* skip row on decode error */ }
        const entry = { key: c.key, value: val };
        const inc = JSON.stringify(entry).length;
        if (size + inc <= limitBytes) { rows.push(entry); size += inc; }
        c.continue();
      };
      rq.onerror = () => resolve();
    });
  });
  return JSON.stringify(rows);
}

/** Import a snapshot previously produced by exportIDBSnapshot(). */
export async function importIDBSnapshot(dbName, payload, opts = {}) {
  if (!HAS_IDB) return;
  let rows = [];
  try { rows = JSON.parse(String(payload)) || []; } catch { rows = []; }
  const driver = idbPersistence({ dbName, scheduler: { mode: __SCHED.mode, sliceMs: __SCHED.sliceMs } });
  await driver.mset(rows.map(({ key, value }) => [key, value]));
}

/** Cross‑tab broadcast subscription (best‑effort). */
export function onIDBBroadcast(dbName, handler) {
  if (!HAS_BC) return () => {};
  const bc = new BroadcastChannel("rnr-idb");
  const h = (event) => { const message = event?.data; if (message && message.db === dbName) try { handler(message); } catch {} };
  bc.addEventListener("message", h);
  return () => { try { bc.removeEventListener("message", h); bc.close(); } catch {} };
}

// ───────────────────────────────────────────────────────────────────────────────
// Internal DB helpers used by maintenance fns                                  // UPDATED:
// ───────────────────────────────────────────────────────────────────────────────
async function _withDb(dbName, fn) {
  const db = await new Promise((resolve, reject) => {
    let req = null;
    try { req = indexedDB.open(dbName); } catch (e) { reject(e); return; }
    req.onsuccess = () => resolve(req.result);
    req.onerror = () => reject(req.error);
  });
  try {
    await fn(db);
  } finally {
    try { db.close(); } catch {}
  }
}
async function _scanStore(db, store, onRow, opts = {}) {
  await new Promise((resolve) => {
    const tx = db.transaction(store, "readonly");
    const s = tx.objectStore(store);
    const rq = s.openCursor();
    rq.onsuccess = async (e) => {
      const c = e.target.result; if (!c) { resolve(); return; }
      const cont = onRow(c.value, c.key);
      if (cont === false) { resolve(); return; }
      c.continue();
    };
    rq.onerror = () => resolve();
  });
}
async function _mutateStore(db, store, mode, body) {
  await new Promise((resolve) => {
    const tx = db.transaction(store, mode);
    const s = tx.objectStore(store);
    tx.oncomplete = () => resolve();
    tx.onerror = () => resolve();
    try { body(s, __SCHED.sliceMs); } catch { resolve(); }
  });
}
async function _mutateStores(db, stores, mode, body) {
  await new Promise((resolve) => {
    const tx = db.transaction(stores, mode);
    tx.oncomplete = () => resolve();
    tx.onerror = () => resolve();
    try { body(tx); } catch { resolve(); }
  });
}


// ───────────────────────────────────────────────────────────────────────────────
// Test utilities (pure, Node-friendly)                                         // UPDATED:
// ───────────────────────────────────────────────────────────────────────────────
/** @private — exposed for tests only */
export const __test = { adler32 };
