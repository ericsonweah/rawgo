



/* eslint-env es2020, browser */
/* /raw-fetch.js
   RawFetch — zero-deps, build-free HTTP/SSE/WS client with cache hooks, retries,
   circuit breaker, concurrency pools, singleflight, SWR-friendly resource(), etc.
   ESM-first (named exports) + safe global fallback (globalThis.RawFetch = {...})
*/


'use strict';

// resources/assets/js/reactive/libs/utils/raw-fetch.js

const G = typeof globalThis !== "undefined" ? globalThis : typeof window !== "undefined" ? window : typeof global !== "undefined" ? global : {};

// ────────────────────────────────────────────────────────────────────────────
// Small helpers
// ────────────────────────────────────────────────────────────────────────────
const hasRAF = typeof G.requestAnimationFrame === "function";
const hasRIC = typeof G.requestIdleCallback === "function";
const now = G.performance && typeof G.performance.now === "function" ? () => G.performance.now() : () => Date.now();

function sleep(ms) {
    return new Promise((r) => setTimeout(r, ms | 0));
}
function withJitter(ms) {
    const j = Math.random() * 0.25 + 0.875; // ±12.5%
    return Math.max(0, Math.floor(ms * j));
}
function buildQuery(params, prefix = "") {
    const pairs = [];
    for (const key in params || {}) {
        const value = params[key];
        const k = prefix ? `${prefix}[${encodeURIComponent(key)}]` : encodeURIComponent(key);
        if (value != null && typeof value === "object" && !Array.isArray(value)) {
            // FIX: flatten nested object query
            pairs.push(...buildQuery(value, k));
        } else if (Array.isArray(value)) {
            for (let i = 0; i < value.length; i++) pairs.push(`${k}[]=${encodeURIComponent(value[i])}`);
        } else {
            pairs.push(`${k}=${encodeURIComponent(value)}`);
        }
    }
    return pairs.join("&");
}
function stableKey(method, url, body) {
    let b = "";
    if (body == null) b = "";
    else if (typeof body === "string") b = body;
    else if (typeof body === "object") {
        try {
            b = JSON.stringify(body);
        } catch {
            b = String(body);
        }
    } else b = String(body);
    return `${method} ${url} ${b}`;
}

// ────────────────────────────────────────────────────────────────────────────
// Tiny reactive signals (used by .store and resource())
// ────────────────────────────────────────────────────────────────────────────
function signalLike(initial) {
    let v = initial;
    const subs = new Set();
    function read() {
        return v;
    }
    read.set = (next) => {
        v = typeof next === "function" ? next(v) : next;
        // cooperative notify (tiny slices)
        if (!subs.size) return;
        const start = now();
        let n = 0;
        subs.forEach((fn) => {
            try {
                fn(v);
            } catch {}
            n++;
            if (n % 250 === 0 && now() - start > 6) {
                /* yield between big sets if needed */
            }
        });
    };
    read.subscribe = (fn) => {
        subs.add(fn);
        try {
            fn(v);
        } catch {}
        return () => subs.delete(fn);
    };
    return read;
}

// ────────────────────────────────────────────────────────────────────────────
// Errors + wrappers
// ────────────────────────────────────────────────────────────────────────────
export class HTTPError extends Error {
    constructor(response, data) {
        super(`${response.status} ${response.statusText}`);
        this.name = "HTTPError";
        this.response = response;
        this.data = data;
    }
}
export class CircuitOpenError extends Error {
    constructor(path) {
        super(`Circuit is open for ${path}`);
        this.name = "CircuitOpenError";
    }
}
class ResponseWrapper {
    constructor(response, controller) {
        this._response = response;
        this._controller = controller;
    }
    get ok() {
        return this._response.ok;
    }
    get status() {
        return this._response.status;
    }
    get headers() {
        return this._response.headers;
    }
    clone() {
        return new ResponseWrapper(this._response.clone(), this._controller);
    }
    json() {
        return this._response.json();
    }
    text() {
        return this._response.text();
    }
    blob() {
        return this._response.blob ? this._response.blob() : Promise.reject(new Error("blob() not supported"));
    }
    formData() {
        return this._response.formData ? this._response.formData() : Promise.reject(new Error("formData() not supported"));
    }
    abort() {
        try {
            this._controller && this._controller.abort();
        } catch {}
    }
    get raw() {
        return this._response;
    }
}

// LRU and concurrency pool (tiny; zero-deps)
function createLRU(max = 256) {
    const map = new Map(); // k -> { v, ts, ttl, etag, lm }
    return {
        get(k) {
            if (!map.has(k)) return null;
            const rec = map.get(k);
            map.delete(k);
            map.set(k, rec);
            if (rec.ttl > 0 && Date.now() - rec.ts > rec.ttl) {
                map.delete(k);
                return null;
            }
            return rec;
        },
        set(k, v, ttl = 0, meta = {}) {
            if (map.has(k)) map.delete(k);
            map.set(k, { v, ts: Date.now(), ttl, etag: meta.etag || null, lm: meta.lm || null });
            if (map.size > max) {
                const oldest = map.keys().next().value;
                map.delete(oldest);
            }
        },
        del(k) {
            map.delete(k);
        },
        info(k) {
            const rec = map.get(k);
            return rec ? { age: Date.now() - rec.ts, ttl: rec.ttl } : null;
        },
    };
}
function createPool(limit = 6) {
    let active = 0;
    const q = [];
    async function run(fn) {
        if (limit <= 0) return fn();
        if (active >= limit) await new Promise((r) => q.push(r));
        active++;
        try {
            return await fn();
        } finally {
            active--;
            const next = q.shift();
            if (next) next();
        }
    }
    return { run };
}

// Plugin bus
function createPluginBus() {
    const plugs = new Set();
    return {
        use(p) {
            if (p && typeof p === "object") plugs.add(p);
            return () => plugs.delete(p);
        },
        call(name, payload) {
            plugs.forEach((p) => {
                try {
                    typeof p[name] === "function" && p[name](payload);
                } catch {}
            });
        },
    };
}

// ────────────────────────────────────────────────────────────────────────────
// Core client
// ────────────────────────────────────────────────────────────────────────────
export function createClient(options = {}) {
    const defaults = Object.assign(
        {
            baseURL: "",
            headers: {},
            timeout: 0,
            retries: 0,
            backoff: { strategy: "exponential", factor: 2, jitter: true, base: 500 },
            idempotentMethods: ["GET", "HEAD", "PUT", "DELETE", "OPTIONS"],
            metricsEnabled: !!(options.on && typeof options.on.metrics === "function"),
            cache: { ttl: 0, max: 256, storage: "memory" }, // 'memory' | 'memory+ls'
            swr: 0,
            circuitBreaker: { enabled: false, failureThreshold: 5, recoveryTimeout: 60000 },
            concurrency: { perOrigin: 6 },
            dedupeWindow: 50,
        },
        options || {}
    );

    // Interceptors surface (back-compat)
    const interceptors = {
        request: options.interceptors?.request ? options.interceptors.request.slice() : [],
        response: options.interceptors?.response ? options.interceptors.response.slice() : [],
        error: options.interceptors?.error ? options.interceptors.error.slice() : [],
        timeout: options.interceptors?.timeout ? options.interceptors.timeout.slice() : [],
    };

    // Observability (optional)
    const listeners = { metrics: options.on?.metrics ? [options.on.metrics] : [] };
    function emitMetric(e) {
        if (!defaults.metricsEnabled) return;
        for (const fn of listeners.metrics) {
            try {
                fn(e);
            } catch {}
        }
        plugins.call("onMetrics", e);
    }

    // Plugins
    const plugins = createPluginBus();
    if (Array.isArray(options.use)) options.use.forEach((p) => plugins.use(p));

    // Circuit breaker
    const cbState = new Map(); // origin -> state
    function getCircuit(origin) {
        if (!cbState.has(origin)) cbState.set(origin, { state: "CLOSED", failureCount: 0, lastFailureTime: 0 });
        return cbState.get(origin);
    }

    // Cache (in-memory + optional LS write-through)
    const lru = createLRU(defaults.cache.max);
    function cacheKey(url) {
        return "rf:" + encodeURIComponent(url);
    }
    function lsGet(k) {
        if (!defaults.cache.storage.includes("ls")) return null;
        try {
            const raw = localStorage.getItem(k);
            return raw ? JSON.parse(raw) : null;
        } catch {
            return null;
        }
    }
    function lsSet(k, rec) {
        if (!defaults.cache.storage.includes("ls")) return;
        try {
            localStorage.setItem(k, JSON.stringify(rec));
        } catch {}
    }
    async function maybeCacheGet(url) {
        const key = cacheKey(url);
        const rec = lru.get(key) || lsGet(key);
        if (!rec) return null;
        const age = Date.now() - rec.ts;
        if (rec.ttl > 0 && age < rec.ttl) {
            emitMetric({ event: "cache_hit", url, age });
            return rec;
        }
        if (defaults.swr > 0 && age < rec.ttl + defaults.swr) {
            emitMetric({ event: "cache_stale", url, age });
            return rec;
        }
        emitMetric({ event: "cache_expired", url, age });
        return null;
    }
    function cachePut(url, body, ttl, meta = {}) {
        const key = cacheKey(url);
        const rec = { body, etag: meta.etag || null, lm: meta.lm || null, ts: Date.now(), ttl: ttl | 0 };
        lru.set(key, rec, ttl | 0, { etag: rec.etag, lm: rec.lm });
        lsSet(key, rec);
        emitMetric({ event: "cache_put", url, ttl });
    }

    // Singleflight + concurrency per origin
    const inflight = new Map(); // stableKey -> { promise, ts }
    const pools = new Map();
    function poolFor(origin) {
        if (!pools.has(origin)) pools.set(origin, createPool(defaults.concurrency.perOrigin));
        return pools.get(origin);
    }

    // Public signal store
    const store = { pending: signalLike(0), lastResponse: signalLike(null), errors: signalLike([]) };

    // Core request
    async function coreRequest(method, path, data, opts = {}) {
        store.pending.set((n) => n + 1);
        const startedAt = Date.now();
        try {
            // URL
            let url = (defaults.baseURL || "") + path;
            if (opts.params) {
                const qs = buildQuery(opts.params);
                if (qs) url += (url.includes("?") ? "&" : "?") + qs;
            }

            // Cache fast-path (GET)
            const cacheTtl = opts.cache && opts.cache.ttl != null ? opts.cache.ttl | 0 : defaults.cache.ttl;
            let cached = null;
            if (method === "GET" && cacheTtl > 0) {
                cached = await maybeCacheGet(url);
                if (cached && (!opts || opts.mode !== "network-only")) {
                    const resp = new Response(new Blob([JSON.stringify(cached.body)], { type: "application/json" }), { status: 200, headers: { "Content-Type": "application/json" } });
                    emitMetric({ event: "request_cache_hit", url });
                    return new ResponseWrapper(resp, { abort() {} });
                }
            }

            // Origin + circuit
            const origin = (() => {
                try {
                    return new URL(url, G.location && G.location.href).origin;
                } catch {
                    return "";
                }
            })();
            const cb = defaults.circuitBreaker || {};
            const circuit = getCircuit(origin);
            if (cb.enabled && circuit.state === "OPEN") {
                if (Date.now() - circuit.lastFailureTime < cb.recoveryTimeout) {
                    const err = new CircuitOpenError(path);
                    emitMetric({ event: "circuit_open", url, error: err });
                    plugins.call("onCircuitOpen", { url, path });
                    throw err;
                } else {
                    circuit.state = "HALF_OPEN";
                    emitMetric({ event: "circuit_half_open", url });
                    plugins.call("onCircuitHalfOpen", { url });
                }
            }

            // Request options
            const headers = Object.assign({ "Content-Type": "application/json" }, defaults.headers, opts.headers || {});
            const idempotent = defaults.idempotentMethods.includes(method) || opts.idempotent === true;
            let body = null;
            if (data != null) {
                if (headers["Content-Type"] && headers["Content-Type"].includes("application/json") && !(data instanceof FormData) && !(data instanceof Blob)) {
                    body = typeof data === "string" ? data : JSON.stringify(data);
                } else {
                    body = data;
                }
            }

            // Interceptors: request
            let req = { url, options: { method, headers, body } };
            for (const fn of interceptors.request) {
                try {
                    req = (await fn(req)) || req;
                } catch {}
            }

            // Conditional on cache
            if (cached?.etag) req.options.headers["If-None-Match"] = cached.etag;
            if (cached?.lm) req.options.headers["If-Modified-Since"] = cached.lm;

            plugins.call("onRequest", { client, req, cache: lru, inflight, emit: (e) => emitMetric(e) });

            // Singleflight coalescing
            const key = stableKey(req.options.method, req.url, req.options.body);
            const nowMs = Date.now();
            const existing = inflight.get(key);
            if (existing && nowMs - existing.ts < (opts.dedupeWindow || defaults.dedupeWindow)) {
                // join existing; neutralize pending++ we did on entry
                emitMetric({ event: "dedupe_join", method, url: req.url, key });
                store.pending.set((n) => n - 1);
                return existing.promise;
            }

            // Retry loop (via pool)
            const timeoutMs = (opts.timeout != null ? opts.timeout : defaults.timeout) | 0;
            const retries = (opts.retries != null ? opts.retries : defaults.retries) | 0;
            const backoff = Object.assign({}, defaults.backoff, opts.backoff || {});
            let attempt = 0;
            const pool = poolFor(origin);

            const promise = pool.run(async () => {
                while (true) {
                    const controller = new AbortController();
                    const timer = timeoutMs > 0 ? setTimeout(() => controller.abort(), timeoutMs) : null;
                    req.options.signal = controller.signal;

                    let response;
                    try {
                        emitMetric({ event: "request_start", method, url: req.url, attempt });
                        plugins.call("onRequest", { method, url: req.url, attempt, options: req.options });

                        // Optional auth hook
                        if (options.auth && typeof options.auth.getToken === "function") {
                            const token = await options.auth.getToken();
                            if (token) req.options.headers["Authorization"] = `Bearer ${token}`;
                        }

                        response = await fetch(req.url, req.options);
                        if (timer) clearTimeout(timer);
                    } catch (err) {
                        if (timer) clearTimeout(timer);
                        if (err?.name === "AbortError") {
                            interceptors.timeout.forEach((fn) => {
                                try {
                                    fn(err, { url: req.url, attempt });
                                } catch {}
                            });
                            plugins.call("onTimeout", { url: req.url, attempt, error: err });
                        }
                        interceptors.error.forEach((fn) => {
                            try {
                                fn(err);
                            } catch {}
                        });
                        emitMetric({ event: "request_error", url: req.url, attempt, error: String(err?.message || err) });
                        plugins.call("onError", { req, error: err, attempt, client });
                        if (attempt < retries && (idempotent || opts.retryNonIdempotent === true)) {
                            attempt++;
                            const base = backoff.base || 500;
                            const delay = backoff.strategy === "exponential" ? base * Math.pow(backoff.factor || 2, attempt - 1) : base * attempt;
                            const wait = backoff.jitter ? withJitter(delay) : delay;
                            emitMetric({ event: "retry", url: req.url, attempt, delay: wait });
                            plugins.call("onRetry", { url: req.url, attempt, delay: wait });
                            await sleep(wait);
                            continue;
                        }
                        throw err;
                    }

                    const wrapper = new ResponseWrapper(response, controller);

                    // 304 → serve cache
                    if (wrapper.status === 304 && cached) {
                        const resp = new Response(new Blob([JSON.stringify(cached.body)], { type: "application/json" }), { status: 200, headers: { "Content-Type": "application/json" } });
                        const out = new ResponseWrapper(resp, controller);
                        emitMetric({ event: "http_304_cache", url: req.url });
                        store.lastResponse.set(out);
                        return out;
                    }

                    if (!wrapper.ok) {
                        const errData = await wrapper.text().catch(() => null);
                        const httpErr = new HTTPError(response, errData);
                        interceptors.error.forEach((fn) => {
                            try {
                                fn(httpErr, wrapper);
                            } catch {}
                        });
                        emitMetric({ event: "http_error", url: req.url, attempt, status: wrapper.status });
                        plugins.call("onError", { req, error: httpErr, attempt, client });

                        // circuit breaker
                        const cb = defaults.circuitBreaker || {};
                        const circuit = getCircuit(origin);
                        if (cb.enabled) {
                            circuit.failureCount++;
                            if (circuit.failureCount >= cb.failureThreshold) {
                                circuit.state = "OPEN";
                                circuit.lastFailureTime = Date.now();
                                emitMetric({ event: "circuit_trip", url: req.url });
                                plugins.call("onCircuitOpen", { url: req.url, state: "OPEN" });
                            }
                        }

                        const retryable = wrapper.status >= 500 || wrapper.status === 429;
                        if (retryable && attempt < retries && (idempotent || opts.retryNonIdempotent === true)) {
                            attempt++;
                            const base = backoff.base || 500;
                            const retryAfter = Number(wrapper.headers?.get?.("Retry-After")) || 0;
                            const back = backoff.strategy === "exponential" ? base * Math.pow(backoff.factor || 2, attempt - 1) : base * attempt;
                            const delay = Math.max(back, retryAfter * 1000);
                            const wait = backoff.jitter ? withJitter(delay) : delay;
                            emitMetric({ event: "retry", url: req.url, attempt, delay: wait, status: wrapper.status });
                            plugins.call("onRetry", { url: req.url, attempt, delay: wait, status: wrapper.status });
                            await sleep(wait);
                            continue;
                        }
                        throw httpErr;
                    }

                    // Circuit close after HALF_OPEN
                    const cb = defaults.circuitBreaker || {};
                    const circuit = getCircuit(origin);
                    if (cb.enabled && circuit.state === "HALF_OPEN") {
                        circuit.state = "CLOSED";
                        circuit.failureCount = 0;
                        circuit.lastFailureTime = 0;
                        emitMetric({ event: "circuit_reset", url: req.url });
                        plugins.call("onCircuitClose", { url: req.url, state: "CLOSED" });
                    }

                    // Response interceptors
                    let res = wrapper;
                    for (const fn of interceptors.response) {
                        try {
                            res = (await fn(res)) || res;
                        } catch {}
                    }
                    emitMetric({ event: "request_success", url: req.url, status: res.status, dt: Date.now() - startedAt });
                    store.lastResponse.set(res);
                    plugins.call("onResponse", { req, res, client, emit: (e) => emitMetric(e) });

                    // Cache JSON GET
                    if (method === "GET" && cacheTtl > 0) {
                        try {
                            const ct = res.headers?.get?.("Content-Type");
                            if (ct && ct.includes("application/json")) {
                                const bodyJson = await res.clone().json();
                                const etag = res.headers?.get?.("ETag");
                                const lm = res.headers?.get?.("Last-Modified");
                                cachePut(url, bodyJson, cacheTtl, { etag, lm });
                            }
                        } catch {}
                    }

                    return res;
                }
            });

            inflight.set(key, { promise, ts: nowMs });
            const out = await promise.finally(() => {
                setTimeout(() => inflight.delete(key), defaults.dedupeWindow);
            });
            return out;
        } catch (err) {
            store.errors.set((arr) => {
                const a = arr.slice();
                a.push(err);
                return a;
            });
            throw err;
        } finally {
            store.pending.set((n) => n - 1);
        }
    }

    // Verbs
    function get(path, params = {}, opts) {
        const qs = params && Object.keys(params).length ? "?" + buildQuery(params) : "";
        return coreRequest("GET", path + qs, null, opts);
    }
    function post(path, data, opts) {
        return coreRequest("POST", path, data, opts);
    }
    function put(path, data, opts) {
        return coreRequest("PUT", path, data, opts);
    }
    function patch(path, data, opts) {
        return coreRequest("PATCH", path, data, opts);
    }
    function del(path, data, opts) {
        return coreRequest("DELETE", path, data, opts);
    }

    // Streaming (SSE/NDJSON/lines)
    function stream(path, opts = {}) {
        const mode = (opts.mode || "").toLowerCase() || "auto";
        let stopped = false;
        let controller = null;
        const url = (defaults.baseURL || "") + path;

        async function* run() {
            controller = new AbortController();
            let resp;
            try {
                resp = await fetch(url, { method: "GET", headers: opts.headers || {}, signal: controller.signal });
            } catch (e) {
                emitMetric({ event: "stream_error", url, error: String(e?.message || e) });
                plugins.call("onStreamError", { url, error: e });
                throw e;
            }
            if (!resp.ok || !resp.body) throw new Error("stream() response not OK or body missing");
            const reader = resp.body.getReader();
            const decoder = new TextDecoder("utf-8");
            let buf = "";

            // SSE state
            let evt = { event: "message", data: [], id: null };

            while (!stopped) {
                const { value, done } = await reader.read();
                if (done) break;
                const chunk = decoder.decode(value, { stream: true });
                emitMetric({ event: "stream_chunk", url, bytes: (value && value.length) || chunk.length });
                plugins.call("onStreamChunk", { url, bytes: (value && value.length) || chunk.length });
                buf += chunk;

                if (mode === "sse" || (mode === "auto" && (resp.headers.get("Content-Type") || "").includes("text/event-stream"))) {
                    let idx;
                    while ((idx = buf.indexOf("\n")) >= 0) {
                        const line = buf.slice(0, idx).replace(/\r$/, "");
                        buf = buf.slice(idx + 1);
                        if (!line) {
                            const data = evt.data.join("\n");
                            const out = { event: evt.event || "message", id: evt.id, data };
                            yield out;
                            try {
                                typeof opts.onMessage === "function" && opts.onMessage(out);
                            } catch {}
                            evt = { event: "message", data: [], id: null };
                            continue;
                        }
                        if (line.startsWith(":")) continue;
                        const p = line.indexOf(":");
                        const field = (p >= 0 ? line.slice(0, p) : line).trim();
                        const val = p >= 0 ? line.slice(p + 1).replace(/^ /, "") : "";
                        if (field === "event") evt.event = val;
                        else if (field === "data") evt.data.push(val);
                        else if (field === "id") evt.id = val;
                    }
                } else {
                    let idx;
                    while ((idx = buf.indexOf("\n")) >= 0) {
                        const line = buf.slice(0, idx).trim();
                        buf = buf.slice(idx + 1);
                        if (!line) continue;
                        let out = line;
                        if (mode === "ndjson" || (mode === "auto" && (resp.headers.get("Content-Type") || "").includes("ndjson"))) {
                            try {
                                out = JSON.parse(line);
                            } catch {}
                        }
                        yield out;
                        try {
                            typeof opts.onMessage === "function" && opts.onMessage(out);
                        } catch {}
                    }
                }

                if (hasRIC) await new Promise((r) => G.requestIdleCallback(() => r(), { timeout: 8 }));
                else await Promise.resolve();
            }
            try {
                await reader.cancel();
            } catch {}
        }

        return {
            [Symbol.asyncIterator]: run,
            abort() {
                try {
                    controller && controller.abort();
                } catch {}
            },
        };
    }

    // WebSocket facade
    function ws(path, opts = {}) {
        const url = ((defaults.baseURL || "") + path).replace(/^http/, "ws").replace(/^https/, "wss");
        if (typeof opts.create === "function") return opts.create(url, opts);
        const RawWS = G.RawWebSocketClient || G.rawnodeWebsocketClient || null;
        let client;
        if (RawWS) {
            client = new RawWS(url, opts.protocols || [], Object.assign({ metricsEnabled: defaults.metricsEnabled }, opts));
            try {
                typeof client.connect === "function" && client.connect();
            } catch {}
            plugins.call("onWSConnect", { url });
            return client;
        }
        const ws = new WebSocket(url, opts.protocols || []);
        ws.binaryType = "arraybuffer";
        emitMetric({ event: "ws_open", url });
        ws.addEventListener("open", () => plugins.call("onWSConnect", { url }));
        ws.addEventListener("error", (e) => {
            emitMetric({ event: "ws_error", url, error: e?.message });
            plugins.call("onWSError", { url, error: e });
        });
        return ws;
    }

    // SWR-style resource helper (lightweight)
    function resource(fetcher, cfg = {}) {
        const key = String(cfg.key || Math.random().toString(36).slice(2));
        const state = { data: signalLike(undefined), error: signalLike(null), loading: signalLike(false), ts: 0 };
        let inFlight = null;

        async function revalidate(hard = false) {
            if (inFlight) return inFlight;
            state.loading.set(true);
            const doFetch = async () => {
                try {
                    const out = await fetcher(client);
                    state.data.set(out);
                    state.error.set(null);
                    state.loading.set(false);
                    state.ts = Date.now();
                    // (cache write-through handled via interceptors if desired)
                    return out;
                } catch (e) {
                    state.error.set(e);
                    state.loading.set(false);
                    throw e;
                }
            };
            inFlight = doFetch().finally(() => {
                inFlight = null;
            });
            return inFlight;
        }

        const api = Object.assign(
            function read() {
                return state.data();
            },
            {
                get data() {
                    return state.data();
                },
                get loading() {
                    return state.loading();
                },
                get error() {
                    return state.error();
                },
                refresh: () => revalidate(true),
                revalidate: () => revalidate(false),
                dispose: () => {},
            }
        );
        revalidate(false).catch(() => {});
        return api;
    }

    const client = {
        get,
        post,
        put,
        patch,
        delete: del,
        request: coreRequest,
        stream,
        ws,
        resource,
        interceptors,
        on: {
            metrics(fn) {
                if (typeof fn === "function") listeners.metrics.push(fn);
                return client;
            },
        },
        use(plugin) {
            plugins.use(plugin);
            return client;
        },
        store,
        clearCache(path) {
            try {
                const key = cacheKey((defaults.baseURL || "") + path);
                lru.del(key);
                localStorage.removeItem(key);
            } catch {}
            return client;
        },
    };

    return client;
}

// Thin wrapper (back-compat OO)
export class HTTPClient {
    constructor(baseURL = "", defaultOptions = {}) {
        this.baseURL = baseURL; // FIX: set baseURL for stream helpers
        this._client = createClient(Object.assign({}, defaultOptions, { baseURL }));
        this.store = this._client.store;
        this.interceptors = this._client.interceptors;
        this.request = this._client.request;
        this.get = this._client.get;
        this.post = this._client.post;
        this.put = this._client.put;
        this.patch = this._client.patch;
        this.delete = this._client.delete;
        this.stream = this._client.stream;
        this.ws = this._client.ws;
        this.resource = this._client.resource;
        this.on = this._client.on;
        this.use = this._client.use;
        this.clearCache = this._client.clearCache;
    }
    async streamSSE(path, { onEvent, signal } = {}) {
        const res = await fetch(this.baseURL + path, { headers: { Accept: "text/event-stream" }, signal });
        const reader = res.body.getReader();
        const dec = new TextDecoder();
        let buf = "";
        const yieldTick = () => (hasRIC ? new Promise((r) => G.requestIdleCallback(r, { timeout: 50 })) : Promise.resolve());

        while (true) {
            const { value, done } = await reader.read();
            if (done) break;
            buf += dec.decode(value, { stream: true });
            let idx;
            while ((idx = buf.indexOf("\n\n")) !== -1) {
                const raw = buf.slice(0, idx);
                buf = buf.slice(idx + 2);
                const evt = {};
                raw.split("\n").forEach((line) => {
                    const m = line.match(/^(\w+):\s?(.*)$/);
                    if (!m) return;
                    const [, k, v] = m;
                    if (k === "event") evt.type = v;
                    else if (k === "data") (evt.data || (evt.data = [])).push(v);
                });
                if (evt.data) evt.data = evt.data.join("\n");
                try {
                    onEvent && onEvent(evt);
                } catch {}
            }
            await yieldTick();
        }
    }
    upload(path, fileOrFormData, { headers = {}, onUploadProgress } = {}) {
        if (typeof onUploadProgress !== "function") return this.post(path, fileOrFormData, { headers });
        const url = this.baseURL + path;
        const xhr = new XMLHttpRequest();
        const p = new Promise((resolve, reject) => {
            xhr.open("POST", url, true);
            for (const k in headers) xhr.setRequestHeader(k, headers[k]);
            xhr.upload.onprogress = (e) => {
                if (e.lengthComputable) onUploadProgress({ loaded: e.loaded, total: e.total, pct: e.total ? (e.loaded / e.total) * 100 : 0 });
            };
            xhr.onreadystatechange = () => {
                if (xhr.readyState === 4) {
                    const ok = xhr.status >= 200 && xhr.status < 300;
                    const resp = new Response(new Blob([xhr.response]), { status: xhr.status, headers: new Headers(xhr.getAllResponseHeaders()) });
                    const wrap = new ResponseWrapper(resp, {
                        abort() {
                            try {
                                xhr.abort();
                            } catch {}
                        },
                    });
                    ok ? resolve(wrap) : reject(new HTTPError(resp, xhr.responseText));
                }
            };
            xhr.onerror = () => reject(new Error("network error"));
        });
        xhr.send(fileOrFormData);
        return p;
    }
    async streamNDJSON(path, { onItem, signal } = {}) {
        const res = await fetch(this.baseURL + path, { headers: { Accept: "application/x-ndjson" }, signal });
        const reader = res.body.getReader();
        const dec = new TextDecoder();
        let buf = "";
        const yieldTick = () => (hasRIC ? new Promise((r) => G.requestIdleCallback(r, { timeout: 50 })) : Promise.resolve());
        while (true) {
            const { value, done } = await reader.read();
            if (done) break;
            buf += dec.decode(value, { stream: true });
            let nl;
            while ((nl = buf.indexOf("\n")) >= 0) {
                const line = buf.slice(0, nl);
                buf = buf.slice(nl + 1);
                if (!line.trim()) continue;
                try {
                    onItem && onItem(JSON.parse(line));
                } catch {}
            }
            await yieldTick();
        }
    }
}

// Minimal WS class (global/native fallback)
export class WebSocketClient {
    constructor(url, protocols, opts = {}) {
        this.url = url;
        this.protocols = protocols;
        this.opts = opts || {};
        this._client = null;
        this._handlers = {};
    }
    connect() {
        const RawWS = G.RawWebSocketClient || G.rawnodeWebsocketClient || null;
        if (RawWS) {
            this._client = new RawWS(this.url, this.protocols || [], Object.assign({ metricsEnabled: !!this.opts.metricsEnabled }, this.opts));
            if (typeof this._client.connect === "function") this._client.connect();
            return this;
        }
        const ws = new WebSocket(this.url, this.protocols || []);
        ws.binaryType = "arraybuffer";
        this._client = ws;
        const forward = (name) => (e) => {
            const h = this._handlers[name];
            if (typeof h === "function") {
                try {
                    h(e.data != null ? e.data : e);
                } catch {}
            }
        };
        ws.addEventListener("open", forward("open"));
        ws.addEventListener("message", forward("message"));
        ws.addEventListener("error", forward("error"));
        ws.addEventListener("close", forward("close"));
        return this;
    }
    on(event, fn) {
        this._handlers[event] = fn;
        return this;
    }
    send(msg) {
        const c = this._client;
        if (!c) throw new Error("WebSocket not connected");
        const payload = typeof msg === "object" && !(msg instanceof ArrayBuffer) ? JSON.stringify(msg) : msg;
        if (typeof c.send === "function") return c.send(payload);
        if (typeof c.emit === "function") return c.emit("message", payload);
    }
}

// Default export + global fallback (for <script type="module"> convenience)
const RawFetch = { createClient, HTTPClient, WebSocketClient, HTTPError, CircuitOpenError };
export default RawFetch;

if (typeof G !== "undefined") {
    // do not clobber if app already placed a custom RawFetch
    G.RawFetch = G.RawFetch || RawFetch;
}

/* UMD / AMD / CJS fallbacks (harmless in ESM) */
if (typeof module === "object" && typeof module.exports !== "undefined") { module.exports = RawFetch; }
if (typeof define === "function" && define.amd) { try { define(() => RawFetch); } catch {} }
if (G && !G.RawFetch) { try { G.RawFetch = RawFetch; } catch {} }
