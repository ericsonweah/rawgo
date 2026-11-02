
/* eslint-env es2020, browser */
/* -----------------------------------------------------------------------------
 * //resources/assets/js/reactive/libs/offline-queue.js (ESM + tiny IIFE/UMD footer)
 * RawNode‑Reactive: feature‑rich, non‑blocking offline queue with persistence.
 *
 * - Zero deps; build-free.
 * - Cooperative scheduler (microtask | raf | idle), ~7ms default slices.
 * - Priority lanes (high/normal/low) with aging to prevent starvation.
 * - Persistence adapters: memory (default), localStorage, IndexedDB.
 * - HTTP + WebSocket dispatchers with ALO acks/backoff/jitter.
 * - Crash-safe: attempts/backoff committed BEFORE dispatch.
 * - Dedupe & merge (by dedupeKey), TTL expiry, poison queue on maxAttempts.
 * - Signals (size, inFlight, isFlushing, backoffUntil, lastError) + events.
 * - Plugins/hooks: onItemEnqueue/Dispatch/Ack/Retry/Drop/Drain/Error.
 * - Cross-tab BroadcastChannel sync (best-effort).
 *
 * (c) 2025 RawNode contributors. MIT.
 * -------------------------------------------------------------------------- */

// UPDATED: imports aligned with project schedulers & DOM deferrals
import { signal, deferEffects } from "./effect-shim.js"; // coalesced flush waves
import { getDirectiveSchedulerPolicy } from "./directives.js"; // share mode/budget
// deferDOM is optional (browser-only); guard at runtime
let deferDomMod = null;
(async () => {
    try {
        deferDomMod = await import("./defer-dom.js");
    } catch {} // best-effort
})();

// Small env shims (no globals leaked)
const G = typeof globalThis !== "undefined" ? globalThis : typeof window !== "undefined" ? window : {};
const HAS_IDB = typeof indexedDB !== "undefined";
const HAS_LS = typeof localStorage !== "undefined";
const HAS_BC = typeof BroadcastChannel !== "undefined";
const HAS_RAF = typeof G.requestAnimationFrame === "function";
const HAS_RIC = typeof G.requestIdleCallback === "function";
const qMicro =
    typeof queueMicrotask === "function"
        ? queueMicrotask
        : (fn) =>
              Promise.resolve()
                  .then(fn)
                  .catch(() => {});

/** @typedef {'microtask'|'raf'|'idle'} ScheduleMode */
/** @typedef {'high'|'normal'|'low'} Priority */

/** ULID-lite (time + random) for idempotency/dedup safety (no deps). */
function uid() {
    const t = Date.now().toString(36);
    const r = Math.random().toString(36).slice(2, 10);
    return `${t}-${r}`;
}
function now() {
    return G.performance && typeof G.performance.now === "function" ? G.performance.now() : Date.now();
}
function isOnline() {
    try {
        if (typeof navigator !== "undefined" && "onLine" in navigator) return navigator.onLine;
    } catch {}
    return true; // SSR or unknown → assume online (dispatchers will tell us otherwise)
}
function clamp(n, lo, hi) {
    return n < lo ? lo : n > hi ? hi : n;
}
function sleep(ms) {
    return new Promise((r) => setTimeout(r, ms | 0));
}

// ----------------------------------------------------------------------------
// UPDATED: Policy sharing with directives/bindings/live (budget + mode)
// ----------------------------------------------------------------------------
const DIR_POLICY = typeof getDirectiveSchedulerPolicy === "function" ? getDirectiveSchedulerPolicy() : null;
let DEFAULT_SCHED_MODE = (DIR_POLICY && DIR_POLICY.mode) || "microtask";
let DEFAULT_SLICE_MS = (DIR_POLICY && DIR_POLICY.budgetMs) || 7;

/** cooperative yield once according to mode */
function _yieldOnce(mode) {
    if (mode === "raf" && HAS_RAF) return new Promise((r) => G.requestAnimationFrame(() => r()));
    if (mode === "idle" && HAS_RIC) return new Promise((r) => G.requestIdleCallback(() => r(), { timeout: Math.max(4, Math.min(50, DEFAULT_SLICE_MS)) }));
    return Promise.resolve(); // microtask
}

/** cooperative runner: drain in ~sliceMs windows; re-schedule between waves */
function createCooperativeScheduler(policy) {
    const sched = { mode: policy.mode || DEFAULT_SCHED_MODE, sliceMs: policy.sliceMs || DEFAULT_SLICE_MS };
    function set(p = {}) {
        if (p.mode && (p.mode === "microtask" || p.mode === "raf" || p.mode === "idle")) sched.mode = p.mode;
        if (typeof p.sliceMs === "number" && p.sliceMs > 0) sched.sliceMs = p.sliceMs | 0;
        // keep defer-dom policy in sync (optional, additive)
        try {
            if (deferDomMod && typeof deferDomMod.setDeferDomPolicy === "function") {
                deferDomMod.setDeferDomPolicy({ mode: sched.mode === "microtask" ? "sync" : sched.mode, budgetMs: sched.sliceMs });
            }
        } catch {}
    }
    async function runSlice(fn) {
        const endAt = now() + sched.sliceMs;
        while (now() < endAt) {
            const again = await fn();
            if (again !== true) break;
        }
    }
    async function loop(step) {
        await runSlice(step);
        await _yieldOnce(sched.mode);
        return;
    }
    return { get: () => ({ mode: sched.mode, sliceMs: sched.sliceMs }), set, loop };
}

// ----------------------------------------------------------------------------
// UPDATED: small plugin/hook bus (never throws)
// ----------------------------------------------------------------------------
function createPluginBus(list) {
    const plugs = Array.isArray(list) ? list.slice() : [];
    return {
        use(p) {
            if (p && typeof p === "object") plugs.push(p);
            return () => {
                const i = plugs.indexOf(p);
                if (i >= 0) plugs.splice(i, 1);
            };
        },
        call(name, ...args) {
            for (let i = 0; i < plugs.length; i++) {
                const fn = plugs[i] && plugs[i][name];
                if (typeof fn === "function") {
                    try {
                        const r = fn(...args);
                        if (r === false) return false;
                    } catch {}
                }
            }
            return true;
        },
    };
}

// ----------------------------------------------------------------------------
// Storage adapters (memory | localStorage | IndexedDB)
// ----------------------------------------------------------------------------
function createMemoryStore() {
    const map = new Map(); // id -> item
    return {
        async put(job) {
            map.set(job.id, job);
        },
        async update(id, patch) {
            const j = map.get(id);
            if (j) map.set(id, Object.assign({}, j, patch));
        },
        async del(id) {
            map.delete(id);
        },
        async all() {
            return Array.from(map.values());
        },
        async clear(filter) {
            if (!filter) return map.clear();
            for (const [id, j] of map) if (filter(j)) map.delete(id);
        },
    };
}
function createLocalStorageStore(ns) {
    const KEY = `rnr:offlineq:${ns}`;
    function readAll() {
        try {
            const s = localStorage.getItem(KEY);
            return s ? JSON.parse(s) : [];
        } catch {
            return [];
        }
    }
    function writeAll(list) {
        try {
            localStorage.setItem(KEY, JSON.stringify(list));
        } catch {}
    }
    return {
        async put(job) {
            const arr = readAll();
            arr.push(job);
            writeAll(arr);
        },
        async update(id, patch) {
            const arr = readAll();
            for (let i = 0; i < arr.length; i++)
                if (arr[i].id === id) {
                    arr[i] = Object.assign({}, arr[i], patch);
                    break;
                }
            writeAll(arr);
        },
        async del(id) {
            writeAll(readAll().filter((j) => j.id !== id));
        },
        async all() {
            return readAll();
        },
        async clear(filter) {
            if (!filter) {
                writeAll([]);
                return;
            }
            writeAll(readAll().filter((j) => !filter(j)));
        },
    };
}
function openIdb(ns) {
    return new Promise((resolve, reject) => {
        try {
            const req = indexedDB.open(`rnr_offlineq_${ns}`, 1);
            req.onupgradeneeded = (e) => {
                const db = e.target.result;
                if (!db.objectStoreNames.contains("jobs")) {
                    const s = db.createObjectStore("jobs", { keyPath: "id" });
                    try {
                        s.createIndex("nextAt", "meta.nextAt"); // scheduling
                        s.createIndex("priority", "meta.priority"); // lanes
                    } catch {}
                }
            };
            req.onsuccess = () => resolve(req.result);
            req.onerror = () => reject(req.error);
        } catch (e) {
            reject(e);
        }
    });
}
function createIdbStore(ns) {
    let dbPromise = null;
    function db() {
        return dbPromise || (dbPromise = openIdb(ns));
    }
    async function tx(mode, fn) {
        const d = await db();
        return new Promise((res, rej) => {
            const t = d.transaction("jobs", mode);
            const store = t.objectStore("jobs");
            t.oncomplete = () => res();
            t.onerror = () => rej(t.error);
            fn(store);
        });
    }
    return {
        async put(job) {
            await tx("readwrite", (s) => s.put(job));
        },
        async update(id, patch) {
            const d = await db();
            await new Promise((res) => {
                const t = d.transaction("jobs", "readwrite");
                const s = t.objectStore("jobs");
                const g = s.get(id);
                g.onsuccess = () => {
                    const v = g.result;
                    if (v) s.put(Object.assign({}, v, patch));
                    res();
                };
                g.onerror = () => res();
            });
        },
        async del(id) {
            await tx("readwrite", (s) => s.delete(id));
        },
        async all() {
            const d = await db();
            return new Promise((res) => {
                const out = [];
                const t = d.transaction("jobs", "readonly");
                const s = t.objectStore("jobs");
                const rq = s.openCursor();
                rq.onsuccess = (e) => {
                    const c = e.target.result;
                    if (c) {
                        out.push(c.value);
                        c.continue();
                    } else res(out);
                };
                rq.onerror = () => res([]);
            });
        },
        async clear(filter) {
            if (!filter) {
                await tx("readwrite", (s) => s.clear());
                return;
            }
            const list = await this.all();
            await tx("readwrite", (s) => {
                list.forEach((j) => {
                    if (filter(j)) s.delete(j.id);
                });
            });
        },
    };
}

// ----------------------------------------------------------------------------
// Bytes estimator (safe; no structured-clone)
// ----------------------------------------------------------------------------
function sizeOf(obj) {
    try {
        return JSON.stringify(obj).length;
    } catch {
        return 0;
    }
}

// ----------------------------------------------------------------------------
// UPDATED: Public factory
// ----------------------------------------------------------------------------
/**
 * @typedef {{ baseMs:number, factor:number, jitter:[number,number] }} Backoff
 * @typedef {{
 *   id:string,
 *   kind:'ws'|'http'|'custom',
 *   payload:any,
 *   meta:{
 *     priority:Priority,
 *     createdAt:number,
 *     expiresAt?:number,
 *     attempts:number,
 *     maxAttempts:number,
 *     backoff:Backoff,
 *     idempotencyKey?:string,
 *     dedupeKey?:string,
 *     tags?:string[],
 *     nextAt?:number,
 *     bytes?:number
 *   }
 * }} QueueItem
 */

/**
 * Create an offline queue.
 * @param {object} opts
 * @param {'memory'|'localstorage'|'indexeddb'} [opts.storage='memory']
 * @param {ScheduleMode} [opts.mode] - 'microtask'|'raf'|'idle'
 * @param {number} [opts.sliceMs=7]
 * @param {{high:{concurrency:number},normal:{concurrency:number},low:{concurrency:number}}} [opts.lanes]
 * @param {{maxItems?:number, maxBytes?:number}} [opts.caps]
 * @param {{perSec?:number, burst?:number}} [opts.rate] - token bucket
 * @param {{ dispatcher?:(item:QueueItem)=>Promise<any>, idempotencyHeader?:string }} [opts.http]
 * @param {{ dispatcher?:(item:QueueItem)=>Promise<any>, ackTimeoutMs?:number, maxRedeliveries?:number, jitter?:[number,number] }} [opts.ws]
 * @param {(existing:QueueItem,newItem:QueueItem)=>QueueItem|false} [opts.merge] - merge strategy for same dedupeKey
 * @param {Function[]} [opts.plugins] - small plugin objects with lifecycle hooks
 * @param {string} [opts.namespace='default'] - storage namespace
 */
export function createOfflineQueue(opts = {}) {
    // Defaults aligned with stack policies
    const cfg = Object.assign(
        {
            namespace: "default",
            storage: "memory",
            mode: DEFAULT_SCHED_MODE, // UPDATED
            sliceMs: DEFAULT_SLICE_MS, // UPDATED
            lanes: { high: { concurrency: 4 }, normal: { concurrency: 2 }, low: { concurrency: 1 } },
            caps: { maxItems: 1000, maxBytes: 8 * 1024 * 1024 },
            rate: { perSec: Infinity, burst: Infinity },
            http: { dispatcher: null, idempotencyHeader: "Idempotency-Key" },
            ws: { dispatcher: null, ackTimeoutMs: 1500, maxRedeliveries: 3, jitter: [30, 120] },
            merge: null,
            plugins: [],
        },
        opts || {}
    );

    const bus = createPluginBus(cfg.plugins);

    // Storage adapter
    const store = cfg.storage === "indexeddb" && HAS_IDB ? createIdbStore(cfg.namespace) : cfg.storage === "localstorage" && HAS_LS ? createLocalStorageStore(cfg.namespace) : createMemoryStore();

    // Priority lanes (0/1/2) with aging
    const L = { high: 0, normal: 1, low: 2 };
    /** @type {QueueItem[][]} */
    const lanes = [[], [], []];
    const inflight = new Map(); // id -> { item, lane, startedAt }
    const inLane = [0, 0, 0]; // in-flight counters per lane
    const scheduled = { value: false };
    const paused = { value: false };

    // Token bucket for rate limiting
    let tokens = Number.isFinite(cfg.rate.burst) ? cfg.rate.burst : Infinity;
    let lastRefillAt = Date.now();
    function refillTokens() {
        const perSec = cfg.rate.perSec;
        if (!Number.isFinite(perSec)) return;
        const nowMs = Date.now();
        const delta = Math.max(0, nowMs - lastRefillAt);
        const gain = (perSec / 1000) * delta;
        tokens = Math.min(cfg.rate.burst, tokens + gain);
        lastRefillAt = nowMs;
    }
    function takeToken() {
        refillTokens();
        if (!Number.isFinite(cfg.rate.perSec)) return true;
        if (tokens >= 1) {
            tokens -= 1;
            return true;
        }
        return false;
    }

    // Signals (bindable)
    const sizeSig = signal(0, { name: "offlineq:size" });
    const inFlightSig = signal(0, { name: "offlineq:inFlight" });
    const isFlushingSig = signal(false, { name: "offlineq:isFlushing" });
    const backoffUntilSig = signal(0, { name: "offlineq:backoffUntil" });
    const lastErrorSig = signal(null, { name: "offlineq:lastError" });

    // Stats (gauges/counters)
    const stats = {
        queuedTotal: 0,
        dropped: { ttl: 0, attempts: 0, capacity: 0, bytes: 0 },
        retries: 0,
        bytesQueued: 0,
        bytesAcked: 0,
        ackLatencyAvgMs: 0,
        _ackSum: 0,
        _ackN: 0,
    };

    // Cross-tab broadcast (best-effort)
    let bc = null;
    if (HAS_BC) {
        try {
            bc = new BroadcastChannel(`rnr:offlineq:${cfg.namespace}`);
            bc.onmessage = (ev) => {
                if (ev && ev.data && ev.data.type === "ping") {
                    bc.postMessage({ type: "pong", size: sizeSig(), inflight: inFlightSig(), online: isOnline() });
                } else if (ev && ev.data && ev.data.type === "wake") {
                    requestDrain();
                }
            };
        } catch {}
    }
    function broadcastWake() {
        try {
            bc && bc.postMessage({ type: "wake" });
        } catch {}
    }

    // Scheduler
    const scheduler = createCooperativeScheduler({ mode: cfg.mode, sliceMs: cfg.sliceMs });
    function setQueueScheduler({ mode, sliceMs } = {}) {
        scheduler.set({ mode, sliceMs });
    }

    // Helpers
    function toLane(priority) {
        return priority === "high" ? L.high : priority === "low" ? L.low : L.normal;
    }
    function hashKey(x) {
        try {
            return JSON.stringify(x);
        } catch {
            return String(x);
        }
    }
    const dedupe = new Map(); // dedupeKey -> id

    // Load persisted jobs (crash safe, resume)
    (async function bootstrap() {
        const list = await store.all();
        // Rebuild lanes & dedupe map
        for (let i = 0; i < list.length; i++) {
            const j = list[i];
            if (!j || !j.id || !j.meta) continue;
            if (j.meta.dedupeKey) dedupe.set(j.meta.dedupeKey, j.id);
            lanes[toLane(j.meta.priority || "normal")].push(j);
            stats.bytesQueued += j.meta.bytes | 0;
            stats.queuedTotal++;
        }
        normalizeLaneOrder();
        sizeSig.set(totalQueued());
        // initial backoff gauge
        backoffUntilSig.set(nextBackoffAt());
        requestDrain();
    })();

    function totalQueued() {
        return lanes[0].length + lanes[1].length + lanes[2].length;
    }
    function normalizeLaneOrder() {
        // oldest first within a lane (createdAt asc); promotes fairness with aging
        for (let i = 0; i < 3; i++) lanes[i].sort((a, b) => (a.meta.createdAt | 0) - (b.meta.createdAt | 0));
    }
    function nextBackoffAt() {
        let min = 0;
        for (let i = 0; i < 3; i++)
            for (let j = 0; j < lanes[i].length; j++) {
                const n = lanes[i][j].meta.nextAt | 0;
                if (n > 0 && (min === 0 || n < min)) min = n;
            }
        return min | 0;
    }

    // ----------------------------------------------------------------------------
    // Enqueue / dedupe / merge
    // ----------------------------------------------------------------------------
    /**
     * @param {Partial<QueueItem>} item
     * @returns {string} id
     */
    async function enqueue(item) {
        if (!item || !item.kind) return "";
        const nowMs = Date.now();
        const priority = item.meta && item.meta.priority ? item.meta.priority : "normal";
        const id = item.id || uid();

        const normalized = /** @type {QueueItem} */ ({
            id,
            kind: item.kind,
            payload: item.payload,
            meta: Object.assign(
                {
                    priority,
                    createdAt: nowMs,
                    attempts: (item.meta && item.meta.attempts | 0) || 0,
                    maxAttempts: (item.meta && item.meta.maxAttempts) || 5,
                    backoff: (item.meta && item.meta.backoff) || { baseMs: 500, factor: 2, jitter: [50, 200] },
                    dedupeKey: (item.meta && item.meta.dedupeKey) || null,
                    idempotencyKey: (item.meta && item.meta.idempotencyKey) || id,
                    tags: (item.meta && item.meta.tags) || [],
                    expiresAt: (item.meta && item.meta.expiresAt) || 0,
                    nextAt: (item.meta && item.meta.nextAt) || 0,
                    bytes: (item.meta && item.meta.bytes) || sizeOf(item.payload),
                },
                item.meta || {}
            ),
        });

        // Global caps (items/bytes) — evict low-lane oldest if needed
        const wouldBytes = stats.bytesQueued + (normalized.meta.bytes | 0);
        if (Number.isFinite(cfg.caps.maxBytes) && wouldBytes > cfg.caps.maxBytes) {
            // Drop oldest from low lane, then normal, else reject
            const evicted = evictOldestForBytes((wouldBytes - cfg.caps.maxBytes) | 0);
            if (!evicted) {
                stats.dropped.bytes++;
                bus.call("onItemDrop", normalized, { reason: "bytes" });
                return "";
            }
        }
        if (Number.isFinite(cfg.caps.maxItems) && totalQueued() >= cfg.caps.maxItems) {
            if (!evictOneOldest()) {
                stats.dropped.capacity++;
                bus.call("onItemDrop", normalized, { reason: "capacity" });
                return "";
            }
        }

        // Dedupe/merge
        if (normalized.meta.dedupeKey) {
            const existingId = dedupe.get(normalized.meta.dedupeKey);
            if (existingId) {
                // merge if strategy provided
                if (typeof cfg.merge === "function") {
                    const existing = findInLanes(existingId);
                    if (existing) {
                        const merged = cfg.merge(existing, normalized);
                        if (merged === false) {
                            // ignore new; keep existing
                            return existing.id;
                        }
                        // replace in lane & store (same id retained)
                        replaceInLanes(existing.id, merged);
                        await store.update(existing.id, merged);
                        bus.call("onItemEnqueue", merged);
                        requestDrain();
                        return existing.id;
                    }
                }
                // otherwise ignore duplicates
                return existingId;
            }
            dedupe.set(normalized.meta.dedupeKey, normalized.id);
        }

        // Push into lane + persist
        lanes[toLane(normalized.meta.priority || "normal")].push(normalized);
        normalizeLaneOrder();
        await store.put(normalized);

        stats.bytesQueued += normalized.meta.bytes | 0;
        stats.queuedTotal++;
        sizeSig.set(totalQueued());
        bus.call("onItemEnqueue", normalized);
        broadcastWake();
        requestDrain();
        return normalized.id;
    }

    function evictOneOldest() {
        for (let li = 2; li >= 0; li--) {
            if (lanes[li].length > 0) {
                const victim = lanes[li].shift();
                if (victim) {
                    store.del(victim.id);
                    if (victim.meta && victim.meta.dedupeKey) dedupe.delete(victim.meta.dedupeKey);
                    stats.dropped.capacity++;
                    sizeSig.set(totalQueued());
                    return true;
                }
            }
        }
        return false;
    }
    function evictOldestForBytes(extraBytes) {
        let freed = 0;
        for (let li = 2; li >= 0 && freed < extraBytes; li--) {
            while (lanes[li].length > 0 && freed < extraBytes) {
                const victim = lanes[li].shift();
                if (!victim) break;
                freed += victim.meta.bytes | 0;
                store.del(victim.id);
                if (victim.meta && victim.meta.dedupeKey) dedupe.delete(victim.meta.dedupeKey);
                stats.dropped.bytes++;
            }
        }
        sizeSig.set(totalQueued());
        return freed >= extraBytes;
    }
    function findInLanes(id) {
        for (let li = 0; li < 3; li++) {
            const idx = lanes[li].findIndex((j) => j.id === id);
            if (idx >= 0) return lanes[li][idx];
        }
        return null;
    }
    function replaceInLanes(id, job) {
        for (let li = 0; li < 3; li++) {
            const idx = lanes[li].findIndex((j) => j.id === id);
            if (idx >= 0) {
                lanes[li][idx] = job;
                return true;
            }
        }
        return false;
    }

    // ----------------------------------------------------------------------------
    // Drain loop (non-blocking, cooperative slices)
    // ----------------------------------------------------------------------------
    function requestDrain() {
        if (scheduled.value || paused.value) return;
        scheduled.value = true;
        // Coalesce triggers with deferEffects (keeps UI updates after drain in one wave)
        deferEffects(async () => {
            try {
                await scheduler.loop(stepSlice);
            } finally {
                scheduled.value = false;
            }
        }); // UPDATED: effect wave coalescing
    }

    function runnableNow(job) {
        const t = job.meta.nextAt | 0;
        if (t && Date.now() < t) return false;
        if (job.meta.expiresAt && Date.now() > job.meta.expiresAt) return false;
        return true;
    }
    function agingPromote(li, lane) {
        // Simple aging: if oldest waited > 2*slice, try to promote (except high)
        if (lane === L.high) return;
        const first = lanes[lane][0];
        if (!first) return;
        const waited = Date.now() - (first.meta.createdAt | 0);
        if (waited > Math.max(40, cfg.sliceMs * 2)) {
            // promote to next higher lane
            const j = lanes[lane].splice(li, 1)[0];
            lanes[lane - 1].push(j);
        }
    }

    async function stepSlice() {
        if (paused.value) return false;

        isFlushingSig.set(true);

        // Manually drop TTL expired (budget-friendly: small pass per slice)
        for (let lane = 0; lane < 3; lane++) {
            let i = 0;
            while (i < lanes[lane].length && now() < now() + 1) {
                // tiny guard
                const j = lanes[lane][i];
                if (j.meta.expiresAt && Date.now() > j.meta.expiresAt) {
                    lanes[lane].splice(i, 1);
                    stats.dropped.ttl++;
                    store.del(j.id);
                    if (j.meta.dedupeKey) dedupe.delete(j.meta.dedupeKey);
                    sizeSig.set(totalQueued());
                    bus.call("onItemDrop", j, { reason: "ttl" });
                    continue;
                }
                i++;
            }
        }

        // pick runnable by lanes with per-lane concurrency and rate tokens
        let dispatched = 0;
        const order = isOnline() ? [L.high, L.normal, L.low] : []; // if offline, we will pause below
        for (let k = 0; k < order.length; k++) {
            const lane = order[k];
            while (lanes[lane].length > 0 && inLane[lane] < (cfg.lanes[lane === 0 ? "high" : lane === 1 ? "normal" : "low"].concurrency | 0)) {
                const job = lanes[lane][0];
                if (!runnableNow(job)) {
                    agingPromote(0, lane);
                    break;
                }
                if (!takeToken()) break; // rate limited for this slice

                // Pop and dispatch
                lanes[lane].shift();

                // Crash-safe: pre-commit attempts & backoff deadline BEFORE dispatch
                job.meta.attempts = (job.meta.attempts | 0) + 1;
                const bf = job.meta.backoff || { baseMs: 500, factor: 2, jitter: [50, 200] };
                // nextAt will be set again only on failure (here we just persist attempts quickly)
                await store.update(job.id, job);

                // Start
                inLane[lane]++;
                inFlightSig.set(inFlightSig() + 1);
                inflight.set(job.id, { item: job, lane, startedAt: Date.now() });
                bus.call("onItemDispatch", job);

                // Dispatch (never block the slice: we attach continuations)
                dispatch(job).then(
                    (ok) => handleResult(job, lane, ok),
                    (err) => handleResult(job, lane, { ok: false, error: err })
                );

                dispatched++;
                if (dispatched >= 250) break; // hard bound per slice
            }
        }

        // backoff gauge for watchers
        backoffUntilSig.set(nextBackoffAt());

        // If offline or nothing dispatched and nothing inflight → stop this slice
        const moreWork = totalQueued() > 0 || inflight.size > 0;
        if (!moreWork) {
            isFlushingSig.set(false);
            bus.call("onDrain");
        }
        return moreWork;
    }

    function jittered(ms, j) {
        const a = (Array.isArray(j) && j[0]) | 0,
            b = (Array.isArray(j) && j[1]) | 0;
        const r = a + Math.random() * Math.max(0, b - a);
        return Math.max(0, ms + r);
    }

    async function handleResult(job, lane, res) {
        // ensure counters decrease
        const rec = inflight.get(job.id);
        inflight.delete(job.id);
        inLane[lane] = Math.max(0, (inLane[lane] | 0) - 1);
        inFlightSig.set(Math.max(0, inFlightSig() - 1));

        // Offline/online fast checks
        if (res && res.ok === true && res.acked !== false) {
            // success → delete + stats
            await store.del(job.id);
            if (job.meta && job.meta.dedupeKey) dedupe.delete(job.meta.dedupeKey);
            sizeSig.set(totalQueued());
            if (rec) {
                const lat = Date.now() - (job.meta.createdAt | 0);
                stats._ackSum += lat;
                stats._ackN++;
                stats.ackLatencyAvgMs = Math.round(stats._ackSum / stats._ackN);
                stats.bytesAcked += job.meta.bytes | 0;
            }
            bus.call("onItemAck", job, res);
        } else {
            // failure -> schedule retry or drop
            const attempts = job.meta.attempts | 0;
            if (attempts >= (job.meta.maxAttempts | 0)) {
                // poison queue
                await store.del(job.id);
                if (job.meta.dedupeKey) dedupe.delete(job.meta.dedupeKey);
                stats.dropped.attempts++;
                sizeSig.set(totalQueued());
                bus.call("onItemDrop", job, { reason: "attempts", error: res && res.error });
            } else {
                // compute backoff
                const bo = job.meta.backoff || { baseMs: 500, factor: 2, jitter: [50, 200] };
                const delayMs = jittered(bo.baseMs * Math.pow(bo.factor, Math.max(0, attempts - 1)), bo.jitter);
                const retryAt = Date.now() + delayMs;
                job.meta.nextAt = retryAt;
                await store.update(job.id, job);
                stats.retries++;
                // push back into same lane (will be picked after nextAt)
                lanes[lane].push(job);
                normalizeLaneOrder();
                sizeSig.set(totalQueued());
                bus.call("onItemRetry", job, { retryAt, error: res && res.error });
            }
        }

        // report errors for DX
        if (res && res.ok === false && res.error) {
            lastErrorSig.set({ item: { id: job.id, kind: job.kind }, error: String(res.error) });
            bus.call("onError", res.error, job);
        }

        // wake next wave quickly
        requestDrain();
    }

    // ----------------------------------------------------------------------------
    // Dispatchers (HTTP / WS / custom)
    // ----------------------------------------------------------------------------
    async function dispatch(job) {
        if (paused.value === true) return { ok: false, error: "paused" };
        if (!isOnline()) return { ok: false, error: "offline" };

        if (job.kind === "http") {
            const fn = typeof cfg.http.dispatcher === "function" ? cfg.http.dispatcher : defaultHttpDispatcher;
            return fn(job, cfg.http);
        }
        if (job.kind === "ws") {
            const fn = typeof cfg.ws.dispatcher === "function" ? cfg.ws.dispatcher : defaultWsDispatcher;
            return fn(job, cfg.ws);
        }
        // custom-kind plugin
        const ok = bus.call("onCustomDispatch", job);
        return ok === false ? { ok: false, error: "custom_dispatch_veto" } : { ok: true, acked: true };
    }

    // HTTP default (best-effort idempotency header)
    async function defaultHttpDispatcher(job, httpCfg) {
        try {
            const p = job.payload || {};
            const url = p.url || p.href;
            if (!url) return { ok: false, error: "no_url" };
            const headers = Object.assign({}, p.headers || {});
            if (httpCfg && httpCfg.idempotencyHeader) {
                headers[httpCfg.idempotencyHeader] = String(job.meta.idempotencyKey || job.id);
            }
            const method = (p.method || "POST").toUpperCase();
            const body = p.body != null ? (typeof p.body === "string" ? p.body : JSON.stringify(p.body)) : undefined;
            const res = await fetch(url, { method, headers, body, credentials: p.credentials || "same-origin" });
            if (res.status >= 200 && res.status < 300) return { ok: true, acked: true };
            if (res.status === 409 || res.status === 412) return { ok: true, acked: true }; // idempotent replay
            if (res.status === 429 || res.status >= 500) return { ok: false, error: `http_${res.status}` };
            return { ok: false, error: `http_${res.status}` };
        } catch (e) {
            return { ok: false, error: e };
        }
    }

    // WS default: RawNode WS client preferred (emitALO / emitAck); native WS fallback
    async function defaultWsDispatcher(job, wsCfg) {
        try {
            const p = job.payload || {};
            const ws = p.ws || G.__rawnodeWS || null; // let callers pass ws or attach one globally
            const event = p.event || p.name || p.topic; // simple field normalization
            const data = p.data;

            if (!ws || !event) return { ok: false, error: "no_ws_or_event" };

            // Prefer ALO path if client exposes it (matches Live runtime)  :contentReference[oaicite:7]{index=7}
            if (typeof ws.emitALO === "function") {
                await ws.emitALO(event, data, { topic: event, deadlineMs: wsCfg.ackTimeoutMs | 0 || 1500 });
                return { ok: true, acked: true };
            }
            // Legacy ack variant
            if (typeof ws.emitAck === "function") {
                const ok = await ws.emitAck(event, data, wsCfg.ackTimeoutMs | 0 || 1500);
                return { ok: !!ok, acked: !!ok };
            }
            // Fire-and-forget (AMO) fallback
            if (typeof ws.emit === "function") {
                try {
                    ws.emit(event, data);
                    return { ok: true, acked: true };
                } catch {}
            }
            // Native WebSocket (send JSON frame compatible with server adaptor)   :contentReference[oaicite:8]{index=8}
            if (typeof ws.send === "function") {
                const pkt = { t: "e", n: String(event), d: data, id: job.meta.idempotencyKey || job.id };
                ws.send(JSON.stringify(pkt));
                // Best-effort system ack bridge (optional): POST @@sys/ack?id=...     :contentReference[oaicite:9]{index=9}
                if (wsCfg && wsCfg.ackBridgeUrl) {
                    try {
                        fetch(wsCfg.ackBridgeUrl, { method: "POST", headers: { "content-type": "application/json" }, body: JSON.stringify({ id: pkt.id }) });
                    } catch {}
                }
                return { ok: true, acked: true };
            }
            return { ok: false, error: "ws_unsupported" };
        } catch (e) {
            return { ok: false, error: e };
        }
    }

    // ----------------------------------------------------------------------------
    // Controls
    // ----------------------------------------------------------------------------
    function pause() {
        paused.value = true;
    }
    function resume() {
        if (paused.value === true) {
            paused.value = false;
            requestDrain();
        }
    }

    async function flush(opts = { untilIdle: true }) {
        // Opportunistic aggressive drain while honoring time slices.
        const untilIdle = !!(opts && opts.untilIdle);
        do {
            const more = await scheduler.loop(stepSlice);
            if (!untilIdle || more !== true) break;
        } while (totalQueued() > 0 || inflight.size > 0);
    }

    async function clear({ filter } = {}) {
        // Remove queued (not in-flight) items by predicate
        for (let li = 0; li < 3; li++) {
            const keep = [];
            for (let i = 0; i < lanes[li].length; i++) {
                const j = lanes[li][i];
                if (typeof filter === "function" && filter(j) !== true) {
                    keep.push(j);
                    continue;
                }
                await store.del(j.id);
                if (j.meta && j.meta.dedupeKey) dedupe.delete(j.meta.dedupeKey);
            }
            lanes[li] = keep;
        }
        sizeSig.set(totalQueued());
    }

    // Browser connectivity
    if (typeof addEventListener === "function") {
        addEventListener("online", () => requestDrain());
    }

    // Optional DOM gate helper: wraps a function in deferDOM’s pause/resume
    async function withDomGate(fn) {
        if (!deferDomMod || typeof deferDomMod.deferMorph !== "function") return fn();
        return deferDomMod.deferMorph(fn); // pauses observers and resumes safely  :contentReference[oaicite:10]{index=10}
    }

    // Events (tiny)
    const listeners = new Map();
    function on(name, fn) {
        if (!listeners.has(name)) listeners.set(name, new Set());
        listeners.get(name).add(fn);
        return api;
    }
    function off(name, fn) {
        const s = listeners.get(name);
        if (s) s.delete(fn);
        return api;
    }
    function emit(name, payload) {
        const s = listeners.get(name);
        if (!s) return;
        s.forEach((fn) => {
            try {
                fn(payload);
            } catch {}
        });
    }

    // Bridge plugin lifecycle to events for developer DX
    bus.use({
        onItemEnqueue(j) {
            emit("enqueue", j);
        },
        onItemDispatch(j) {
            emit("dispatch", j);
        },
        onItemAck(j) {
            emit("ack", j);
            emit("progress", { size: sizeSig(), inFlight: inFlightSig() });
        },
        onItemRetry(j, info) {
            emit("retry", { item: j, info });
        },
        onItemDrop(j, info) {
            emit("drop", { item: j, info });
        },
        onDrain() {
            emit("drain");
        },
        onError(err, j) {
            emit("error", { err, item: j });
        },
    });

    // Public API
    const api = {
        // queue ops
        enqueue,
        pause,
        resume,
        flush,
        clear,
        // hooks/events
        on,
        off,
        use: (p) => bus.use(p),
        // signals for bindings
        signals: { size: sizeSig, inFlight: inFlightSig, isFlushing: isFlushingSig, backoffUntil: backoffUntilSig, lastError: lastErrorSig },
        // config at runtime
        setQueueScheduler,
        // info/stats
        info: () => ({
            online: isOnline(),
            storage: cfg.storage,
            lanes: { high: lanes[0].length, normal: lanes[1].length, low: lanes[2].length },
            inFlight: inflight.size,
            scheduler: scheduler.get(),
        }),
        stats: () => Object.assign({}, stats),
        // DOM integration helper
        withDomGate,
    };

    return api;
}

// ----------------------------------------------------------------------------
// Tiny IIFE/UMD wrapper (kept consistent with repo pattern)
// ----------------------------------------------------------------------------
(function (root, factory) {
    if (typeof define === "function" && define.amd) define([], factory);
    else if (typeof module === "object" && module.exports) module.exports = { createOfflineQueue: factory().createOfflineQueue };
    else {
        const api = factory();
        root.RawNodeReactive = root.RawNodeReactive || {};
        root.RawNodeReactive.OfflineQueue = api;
    }
})(typeof globalThis !== "undefined" ? globalThis : typeof window !== "undefined" ? window : this, function () {
    return { createOfflineQueue };
});
