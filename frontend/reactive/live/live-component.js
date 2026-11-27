
/* eslint-env browser */
"use strict";
// resources/assets/js/reactive/live/live-component.js
/**
 * rawnode-reactive — Live Component runtime (ESM + global attach)
 * - Zero deps; build-free. Imports other RawNode‑Reactive modules.
 * - Keeps legacy ClientLiveComponent API while adding a new fluent ESM facade.
 *
 * UPDATED: non-blocking DOM pipeline, QoS/ALO, backpressure-aware send loop,
 *          presence signals, plugins, hooks, resumability.
 */

// ───────────────────────────────────────────────────────────────────────────────
// Imports (all in-repo, zero-deps)
// ───────────────────────────────────────────────────────────────────────────────
import { signal, computed, effect, batch, deferEffects } from "../libs/effect-shim.js"; // UPDATED sched + lanes
import { createLiveDomAdapter } from "../libs/liveDomAdapter.js"; // morph + (re)bootstrap
import { compileAll } from "../directives/compile-all.js"; // directive re-scan if enabled
import { getDirectiveSchedulerPolicy } from "../directives/directives.js"; // share mode/budget
// optional HTTP helper (kept back-compat; will be undefined if not loaded)
import { span as __pSpan, mark as __pMark } from '../libs/profile.js'; // UPDATED

const RawFetch = typeof globalThis !== "undefined" ? globalThis.RawFetch : undefined;
const HTTPClientCtor = RawFetch && RawFetch.HTTPClient ? RawFetch.HTTPClient : null; // UPDATED: single source of truth

var _root = typeof window !== "undefined" ? window : typeof globalThis !== "undefined" ? globalThis : {};
_root.RAWNODE_LIVE_CONFIG = _root.RAWNODE_LIVE_CONFIG || { showErrors: true };

// ───────────────────────────────────────────────────────────────────────────────
// Small environment shims (no globals leaked)  // UPDATED
// ───────────────────────────────────────────────────────────────────────────────
const G = typeof globalThis !== "undefined" ? globalThis : typeof window !== "undefined" ? window : {};
const HAS_RAF = typeof G.requestAnimationFrame === "function";
const HAS_RIC = typeof G.requestIdleCallback === "function";
const qMicro =
    typeof queueMicrotask === "function"
        ? queueMicrotask
        : (fn) =>
              Promise.resolve()
                  .then(fn)
                  .catch(() => {});

// const now = G.performance && typeof G.performance.now === "function" ? () => G.performance.now() : () => Date.now();
const WS_OPEN = (typeof WebSocket !== "undefined" && WebSocket.OPEN) || 1; // UPDATED: single declaration
// UPDATED: nextTick helper for legacy class (shares microtask lane)
// const nextTick = (fn) => qMicro(fn);

// Align non-blocking lanes with directive policy
const DIR_POLICY = getDirectiveSchedulerPolicy && getDirectiveSchedulerPolicy();
const SCHED = { mode: (DIR_POLICY && DIR_POLICY.mode) || "microtask", sliceMs: (DIR_POLICY && DIR_POLICY.budgetMs) || 7 };

// ───────────────────────────────────────────────────────────────────────────────
// Utilities
// ───────────────────────────────────────────────────────────────────────────────
// const isFn = (v) => typeof v === "function";
// const isObj = (v) => v != null && typeof v === "object";
// const asStr = (v) => (v == null ? "" : String(v));
// const clamp = (n, lo, hi) => (n < lo ? lo : n > hi ? hi : n);

const asStr = (v) => (v == null ? "" : String(v));
const clamp = (n, lo, hi) => (n < lo ? lo : n > hi ? hi : n); // UPDATED: fix truncated ternary
// UPDATED: cooperative slice scheduler used by inbound pipeline
function scheduleSlice(fn, mode = SCHED.mode) {
    if (mode === "raf" && HAS_RAF) return G.requestAnimationFrame(() => fn());
    if (mode === "idle" && HAS_RIC) return G.requestIdleCallback(() => fn(), { timeout: Math.max(4, Math.min(50, SCHED.sliceMs)) });
    qMicro(fn);
}
// function scheduleSlice(fn, mode = SCHED.mode) {
//     if (mode === "raf" && HAS_RAF) return G.requestAnimationFrame(() => fn());
//     if (mode === "idle" && HAS_RIC) return G.requestIdleCallback(() => fn(), { timeout: clamp(SCHED.sliceMs, 4, 50) });
//     qMicro(fn);
// }
function classifyBackpressure(ws, cfg) {
    // Native WS: use bufferedAmount; RawSocket client exposes state().backpressure too.
    try {
        if (ws && isFn(ws.state)) {
            const s = ws.state();
            return (s && s.backpressure) || "ok";
        }
    } catch {}
    let amt = 0;
    try {
        amt = (ws && ws.bufferedAmount) || 0;
    } catch {}
    const warm = (cfg && cfg.warmBytes) || 256 * 1024;
    const hot = (cfg && cfg.hotBytes) || 1024 * 1024;
    return amt >= hot ? "hot" : amt >= warm ? "warm" : "ok";
}
function toPlainJSON(x) {
    try {
        return JSON.parse(JSON.stringify(x));
    } catch {
        return x;
    }
}

// Dedup window for at-least-once deliveries (client-side idempotency)
function createDedup(windowMs = 60000, cap = 4096) {
    const map = new Map(); // id -> ts
    const order = [];
    return {
        seen(id) {
            if (id == null) return false;
            const ts = Date.now();
            if (map.has(id)) return true;
            map.set(id, ts);
            order.push(id);
            if (order.length > cap) {
                const victim = order.shift();
                map.delete(victim);
            }
            // evict by age
            while (order.length && ts - (map.get(order[0]) || 0) > windowMs) {
                map.delete(order.shift());
            }
            return false;
        },
    };
}

// ───────────────────────────────────────────────────────────────────────────────
// Plugin bus (errors are never thrown)  // UPDATED
// ───────────────────────────────────────────────────────────────────────────────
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
        // UPDATED: proper rest args

        call(name, ...args) {
            // UPDATED: proper rest args
            for (let i = 0; i < plugs.length; i++) {
                const h = plugs[i] && plugs[i][name];
                if (!isFn(h)) continue;
                try {
                    const r = h(...args); // UPDATED
                    if (r === false) return false;
                } catch {
                    /*swallow*/
                }
            }
            return true;
        },
        map(name, v) {
            let out = v;
            for (let i = 0; i < plugs.length; i++) {
                const h = plugs[i] && plugs[i][name];
                if (isFn(h)) {
                    try {
                        out = h(out);
                    } catch {}
                }
            }
            return out;
        },
    };
}

// ───────────────────────────────────────────────────────────────────────────────
// Core: Live runtime  // UPDATED
// ───────────────────────────────────────────────────────────────────────────────

/**
 * @typedef {'microtask'|'raf'|'idle'} Schedule
 * @typedef {'none'|'per-topic'} Ordering
 * @typedef {'at-most-once'|'at-least-once'} QoS
 */

/**
 * Create a Live Component bound to a root element and a transport.
 * The transport is ideally a RawSocket client; native WebSocket is supported.
 *
 * Non-blocking, backpressure-aware, idempotent inbound, fine-grained morphs.
 */
export function createLiveComponent(opts) {
    const cfg = Object.assign(
        {
            // wire
            ws: null, // RawSocket or native WebSocket
            url: "", // optional if ws not provided (lazy connect via Raw WS client installed globally)
            namespace: "/app",
            channel: null, // default channel name
            params: null, // object | () => object (evaluated on (re)connect)
            qos: "at-least-once", // QoS for emit()/patch acks
            ordering: "per-topic", // default outbound ordering
            schedule: (DIR_POLICY && DIR_POLICY.mode) || "microtask",
            rebootstrap: true, // compile directives on morphed subtrees
            // dom
            root: null, // HTMLElement root container
            // hooks
            onConnect: () => {},
            onDisconnect: () => {},
            onBeforePatch: () => {},
            onAfterPatch: () => {},
            onBackpressure: () => {},
            onMessage: () => {},
            onError: () => {},
            plugins: [], // { onWireSend?, onWireRecv?, onPatch?, onError? }
        },
        opts || {}
    );

    if (!cfg.root) throw new Error("[live] root element is required");

    // ── signals (bindable)  // UPDATED
    const connected = signal(false);
    const backpressure = signal("ok");
    const errorSig = signal(null);
    const presenceSig = signal({}); // room -> Set<string> (as plain)
    const paramsSig = signal(isFn(cfg.params) ? cfg.params() : cfg.params || {});

    // Public context bag for directives/templates mounted inside root
    const context = Object.create(null);

    // dev overlay toggle
    const DEBUG = typeof location !== "undefined" && /\bdebug\b/.test(location.search);
    let overlay = null;

    // ── plugin bus
    const plugins = createPluginBus(cfg.plugins || []);

    // ── HTTP client (optional)
    const http = HTTPClientCtor ? new HTTPClientCtor("/api") : null;

    // ── Live DOM adapter (morph + hydrate)
    const adapter = createLiveDomAdapter({ schedule: cfg.schedule, rebootstrap: cfg.rebootstrap });

    // ── QoS/dedup/ordering
    const dedup = createDedup(60000, 4096);

    // ── transport wiring
    let ws = cfg.ws || null;
    let chan = null;

    // Build a frame (compact shape)
    function makeEventFrame(ev, data, id) {
        const pkt = { t: "e", n: String(ev), d: data };
        if (id != null) pkt.id = id;
        return pkt;
    }
    function sendJSON(pkt) {
        try {
            const framed = plugins.map("onWireSend", pkt) || pkt;
            const s = JSON.stringify(framed);
            if (ws && isFn(ws.send)) {
                ws.send(s);
                return true;
            }
            if (ws && isFn(ws._sendRaw)) {
                ws._sendRaw(s);
                return true;
            }
        } catch (e) {}
        return false;
    }

    // Low-level emit honoring QoS and ordering; never blocks hot path.
    function doEmit(event, data, opts = {}) {
        const qos = String(opts.qos || cfg.qos || "at-least-once");
        const deadlineMs = opts.deadline | 0;
        // Prefer RawSocket ALO path when available
        if (ws && isFn(ws.emitALO) && qos.startsWith("at-least")) {
            return ws.emitALO(event, data, { topic: event, deadlineMs }).catch((e) => {
                plugins.call("onError", e);
                cfg.onError && cfg.onError(e, { phase: "emit" });
                throw e;
            });
        }
        // Legacy: emitAck on RawSocket
        if (ws && isFn(ws.emitAck) && qos.startsWith("at-least")) {
            return ws.emitAck(event, data, 1500);
        }
        // AMO fallback
        if (ws && isFn(ws.emit)) {
            try {
                ws.emit(event, data);
            } catch {}
            return Promise.resolve();
        }
        // native WS fallback
        sendJSON(makeEventFrame(event, data));
        return Promise.resolve();
    }

    // ── backpressure probe & notify
    function updateBackpressure() {
        const lvl = classifyBackpressure(ws, { warmBytes: 256 * 1024, hotBytes: 1024 * 1024 });
        if (lvl !== backpressure()) {
            backpressure.set(lvl);
            try {
                cfg.onBackpressure && cfg.onBackpressure(lvl);
            } catch {}
        }
    }

    // ── inbound hot handler (never async)  // UPDATED: idempotent + non-blocking apply
    function handleFrame(obj) {
        // Plugins may map/observe inbound frames (must be sync)
        try {
            obj = plugins.map("onWireRecv", obj) || obj;
        } catch {}
        // ACK frame → RawSocket client handles; nothing to do here.
        if (obj && obj.t === "a" && obj.id != null) return;

        // Compact event
        if (obj && obj.t === "e" && typeof obj.n === "string") {
            const id = obj.id;
            const route = obj.n;
            const payload = obj.d;

            // UPDATED: native‑WS at‑least‑once → ack immediately (no await on hot path)
            if (id != null) {
                try {
                    sendJSON({ t: "a", id });
                } catch {}
            }

            // Dedup for ALO deliveries
            if (id != null && dedup.seen(id) === true) return;

            // Patch pipeline: { n:'patch', d:{ html:string|Node, ctx?, meta? } }
            if (route === "patch" || route === "html:patch") {
                scheduleSlice(() => applyPatch(payload), cfg.schedule);
                return;
            }

            // Presence snapshots/diffs (optional server routes)
            if (route === "presence:state") {
                presenceSig.set(Object.assign({}, presenceSig(), payload || {}));
                return;
            }
            if (route === "presence:diff") {
                const cur = Object.assign({}, presenceSig());
                for (const room in (payload && payload.joins) || {}) {
                    cur[room] = new Set([...(cur[room] || new Set()), ...payload.joins[room]]);
                }
                for (const room2 in (payload && payload.leaves) || {}) {
                    const s = cur[room2] || new Set();
                    (payload.leaves[room2] || []).forEach((id) => s.delete(id));
                    cur[room2] = s;
                }
                // normalize Set → array for serialization safety
                const out = {};
                for (const k in cur) out[k] = Array.from(cur[k] instanceof Set ? cur[k] : new Set(cur[k] || []));
                presenceSig.set(out);
                return;
            }

            // Userland route
            try {
                cfg.onMessage && cfg.onMessage({ event: route, payload });
            } catch {}
            return;
        }

        // Verbose event
        if (obj && typeof obj.event === "string") {
            scheduleSlice(() => {
                try {
                    cfg.onMessage && cfg.onMessage(obj);
                } catch {}
            }, cfg.schedule);
            return;
        }

        // Fallback
        try {
            cfg.onMessage && cfg.onMessage(obj);
        } catch {}
    }

    // ── DOM patch apply (cooperative)  // UPDATED: pause observers + deferEffects + (re)bootstrap
    function applyPatch(p) {
        if (!p) return;
        try {
            cfg.onBeforePatch && cfg.onBeforePatch(p.meta || {});
        } catch {}
        const html = p.html != null ? p.html : "";
        const target = cfg.root;

         const __h = __pSpan && __pSpan('live:applyPatch');
     try {
        // existing deferEffects + adapter.morph
         deferEffects(() => {
            adapter
                .morph(target, html, {
                    schedule: cfg.schedule,
                    ctx: context,
                    on: {
                        afterMorph() {
                            try {
                                cfg.onAfterPatch && cfg.onAfterPatch(p.meta || {});
                            } catch {}
                        },
                    },
                })
                .catch((e) => {
                    // morph error is reported asynchronously via adapter; surface here too
                    errorSig.set(e);
                    plugins.call("onError", e);
                    try {
                        cfg.onError && cfg.onError(e, { phase: "patch" });
                    } catch {}
                });
        });
      } catch (e) { errorSig.set(e); }
       finally { __h && __h.end(); }
    }

    // ── connect / wire listeners / resume  // UPDATED
    function attachSocket(s) {
        if (!s) return;
        ws = s;

        // RawSocket (preferred) – event emitter surface
        const isRaw = isFn(ws.on) && isFn(ws.off);
        if (isRaw) {
            ws.on("connect", () => {
                connected.set(true);
                updateBackpressure();
                try {
                    cfg.onConnect && cfg.onConnect({ protocol: ws.protocol || null });
                } catch {}
                // auto-join default channel
                if (cfg.channel) {
                    try {
                        chan = ws.channel(cfg.channel);
                    } catch {}
                }
            });
            ws.on("disconnect", (e) => {
                connected.set(false);
                try {
                    cfg.onDisconnect && cfg.onDisconnect(e);
                } catch {}
            });
            ws.on("error", (e) => {
                errorSig.set(e);
                try {
                    cfg.onError && cfg.onError(e, { phase: "socket" });
                } catch {}
            });
            // generic message stream if server emits compact frames here
            ws.on("message", (m) => {
                try {
                    const obj = typeof m === "string" ? JSON.parse(m) : m;
                    handleFrame(obj);
                } catch {
                    /* swallow */
                }
            });
            // also tap RawSocket internal _onMessage when available (without async)
            const prev = ws._onMessage && ws._onMessage.bind(ws);
            if (prev) {
                ws._onMessage = function (e) {
                    try {
                        const data = e && e.data != null ? e.data : e;
                        const obj = typeof data === "string" ? JSON.parse(data) : data;
                        handleFrame(obj);
                    } catch {}
                    return prev(e);
                };
            }
        } else {
            // native WebSocket
            const add = isFn(ws.addEventListener) ? ws.addEventListener.bind(ws) : null;
            const rem = isFn(ws.removeEventListener) ? ws.removeEventListener.bind(ws) : null;
            const onOpen = () => {
                connected.set(true);
                updateBackpressure();
                try {
                    cfg.onConnect && cfg.onConnect({ protocol: ws.protocol || null });
                } catch {}
            };
            const onClose = (e) => {
                connected.set(false);
                try {
                    cfg.onDisconnect && cfg.onDisconnect(e);
                } catch {}
            };
            const onErr = (e) => {
                errorSig.set(e);
                try {
                    cfg.onError && cfg.onError(e, { phase: "socket" });
                } catch {}
            };
            const onMsg = (e) => {
                let data = e && e.data != null ? e.data : e;
                if (typeof data === "string") {
                    try {
                        handleFrame(JSON.parse(data));
                    } catch {
                        /* ignore */
                    }
                }
            };
            if (add) {
                add("open", onOpen);
                add("close", onClose);
                add("error", onErr);
                add("message", onMsg);
            } else {
                ws.onopen = onOpen;
                ws.onclose = onClose;
                ws.onerror = onErr;
                ws.onmessage = onMsg;
            }
        }
    }

    // If ws not provided, try to create from global RawSocket client
    if (!ws && typeof G.createWSClient === "function" && cfg.url) {
        const client = G.createWSClient({
            url: cfg.url,
            qos: { ordering: cfg.ordering, ackTimeoutMs: 1500 },
            hooks: {
                onBackpressure: (level) => {
                    backpressure.set(level);
                    try {
                        cfg.onBackpressure && cfg.onBackpressure(level);
                    } catch {}
                },
            },
        });
        attachSocket(client);
        // auto-connect is true by default in client
    } else {
        attachSocket(ws);
    }

    // Dev overlay (minimal)
    function mountOverlay() {
        if (!DEBUG) return;
        overlay = document.createElement("div");
        overlay.style.cssText = "position:fixed;right:8px;bottom:8px;padding:.35rem .5rem;background:#111;color:#fafafa;font:12px/1.2 system-ui,ui-sans-serif;border-radius:6px;opacity:.85;z-index:99999";
        cfg.root.ownerDocument.body.appendChild(overlay);
        effect(() => {
            const s = ws && isFn(ws.state) ? ws.state() : { bufferedBytes: (ws && ws.bufferedAmount) || 0 };
            overlay.textContent = `live: ${connected() ? "connected" : "disconnected"} · bp:${backpressure()} · queued:${s.queued || 0} · inflight:${s.inFlight || 0}`;
        });
    }
    mountOverlay();

    // periodic backpressure sampling while connected
    const bpTimer = setInterval(updateBackpressure, 500);

    // ── public fluent API  // UPDATED
    function join(name, params) {
        if (!name) return Promise.resolve({ ok: false, error: "name_required" });
        try {
            if (ws && isFn(ws.channel)) {
                return ws.channel(String(name)).join(params || {});
            }
            // generic route
            return doEmit("channel:subscribe", { name: String(name), params: params || {} });
        } catch (e) {
            errorSig.set(e);
            return Promise.resolve({ ok: false, error: String((e && e.message) || e) });
        }
    }
    function leave(name, reason) {
        try {
            if (ws && isFn(ws.channel)) return ws.channel(String(name)).leave(reason || "client");
            return doEmit("channel:unsubscribe", { name: String(name), reason: reason || "client" });
        } catch (e) {
            errorSig.set(e);
            return Promise.resolve({ ok: false, error: String((e && e.message) || e) });
        }
    }
    function emit(event, payload, opt) {
        return doEmit(String(event), payload, opt || {});
    }
    function to(room) {
        // keep it tiny: annotate room tag into headers/tags; server can use.
        return {
            emit(ev, data, opt) {
                return emit(ev, data, Object.assign({ tags: ["room:" + String(room)] }, opt));
            },
        };
    }
    function destroy() {
        try {
            clearInterval(bpTimer);
        } catch {}
        if (overlay && overlay.parentNode)
            try {
                overlay.parentNode.removeChild(overlay);
            } catch {}
        // no assumption about ws lifecycle here; user controls ws close/reconnect
    }

    // SSR/hydration helper
    async function hydrate(ctx = {}) {
        Object.assign(context, ctx || {});
        await adapter.hydrate(cfg.root, context, { schedule: cfg.schedule });
    }

    return {
        // signals (subscribe/bind in templates)
        connected,
        backpressure,
        error: errorSig,
        presence: presenceSig,
        params: paramsSig,
        // DOM helpers
        hydrate,
        // wire
        join,
        leave,
        emit,
        to,
        // context plumb
        provide(key, value) {
            context[key] = value;
            return this;
        },
        getContext() {
            return context;
        },
        // plugin surface
        use: (p) => plugins.use(p),
        // http (optional)
        http,
        // misc
        destroy,
    };
}

// ───────────────────────────────────────────────────────────────────────────────
// Legacy class kept for back-compat  // UPDATED (now delegates to createLiveComponent)
// ───────────────────────────────────────────────────────────────────────────────
/* ------------------------------------------------------------------ *
 *  Environment guards (no external deps)
 * ------------------------------------------------------------------ */

/* ------------------------------------------------------------------ *
 *  Small utilities
 * ------------------------------------------------------------------ */
function now() {
    return Date.now ? Date.now() : new Date().getTime();
}
function isFn(v) {
    return typeof v === "function";
}
function isObj(v) {
    return v != null && typeof v === "object";
}
function nextTick(fn) {
    Promise.resolve()
        .then(fn)
        .catch(function () {
            /* swallow */
        });
}

function isRawSocket(ws) {
    // Our RawSocket exposes on/off/once/emit, optional emitAck, and channel()
    return !!(ws && isFn(ws.on) && isFn(ws.off) && isFn(ws.emit));
}
function isNativeWS(ws) {
    return !!(ws && isFn(ws.send) && "readyState" in ws);
}

// Compose an ACK reply sender for native WS packets
function buildAckSender(sendJSON, id) {
    return function reply(payload) {
        try {
            sendJSON({ t: "a", id: id, d: payload });
        } catch (_e) {}
    };
}

/* ------------------------------------------------------------------ *
 *  ClientLiveComponent
 * ------------------------------------------------------------------ */
export class ClientLiveComponent {
    /**
     * @param {RawSocket|WebSocket} ws - transport (RawSocket preferred)
     * @param {HTMLElement} root - container element
     * @param {object} [httpClient] - optional HTTP client (RawFetch.HTTPClient)
     */
    constructor(ws, root, httpClient) {
        if (!ws || !root) throw new Error("A WebSocket/RawSocket instance and a root element are required.");

        /** @type {any} transport (RawSocket or native WebSocket) */
        this.ws = ws;
        /** @type {HTMLElement} */
        this.root = root;
        /** @type {object|null} */
        this.http = httpClient || (HTTPClientCtor ? new HTTPClientCtor("/api") : null);

        // state & scheduling
        this.state = {};
        this.isMounted = false;
        this._pendingState = null;
        this._renderScheduled = false;

        // internals for cleanup
        this._unsubs = []; // generic disposer functions
        this._domUnsubs = []; // DOM listener disposers
        this._routeUnsubs = []; // socket route disposers
        this._effects = new Set(); // registered effects (each returns a disposer)

        // transport capability snapshot
        this._isRaw = isRawSocket(this.ws);
        this._isNative = !this._isRaw && isNativeWS(this.ws);
        this._selectedProto = null; // set on connect when available
    }

    /* ------------------------------- configuration ------------------------------- */

    get _shouldShowErrors() {
        return !!(_root.RAWNODE_LIVE_CONFIG && _root.RAWNODE_LIVE_CONFIG.showErrors);
    }

    /* ------------------------------- lifecycle (to override) ------------------------------- */

    async beforeMount(params) {}
    async mount(params) {}
    async afterMount() {}

    async shouldUpdate(prevState, nextState) {
        return true;
    }
    async beforeUpdate(prevState, nextState) {}
    async afterUpdate(prevState, currentState) {}

    async onConnect() {}
    async onDisconnect() {}
    async onError(err) {
        console.error("[ClientLiveComponent] WebSocket Error:", err);
    }

    async onAuthenticate(req) {}
    async onAuthorize(req) {}
    async onSessionEstablished(data) {}
    async onSessionResumed(data) {}

    async onPing() {}
    async onPong() {}
    async onRateLimitExceeded(info) {}
    async onSubscribe(room) {}
    async onUnsubscribe(room) {}
    async onJoinRoom(room) {}
    async onLeaveRoom(room) {}

    async onBufferMessage(msg) {}
    async onFlushBuffered(info) {}
    async onBeforeRoute(route, req) {}
    async onAfterRoute(route, res) {}

    /**
     * Default generic message handler (subclasses may override).
     * If payload contains { content: { html } } it injects into root.
     */
    async onMessage(msg) {
        if (msg && msg.content && typeof msg.content.html === "string") {
            this.root.innerHTML = msg.content.html;
        }
        if (msg && msg.flash && typeof _root.showFlash === "function") {
            _root.showFlash(msg.flash.message, msg.flash.type || "success", msg.flash.timeout || 2000);
        }
    }

    /**
     * Optional template rendering (string). If implemented, `render()` will
     * write `this.template()` into `this.root.innerHTML` by default.
     */
    template() {
        return "";
    }

    /**
     * Perform actual rendering. Default uses `template()`.
     */
    async render() {
        if (isFn(this.template)) {
            var html = this.template();
            if (typeof html === "string") {
                this.root.innerHTML = html;
            }
        }
    }

    /* ------------------------------- lifecycle orchestrators ------------------------------- */

    /**
     * Wire socket listeners + routes and run mount lifecycle.
     * Idempotent: calling twice re-wires listeners safely.
     */
    // async attach(params) {
    //     if (this.isMounted) return this;

    //     await this.safeInvoke("beforeMount", params);
    //     this._wireTransport();
    //     await this.safeInvoke("mount", params);
    //     await this.safeInvoke("afterMount");
    //     this.isMounted = true;
    //     return this;
    // }

    // UPDATED: inside ClientLiveComponent
    async attach(params) {
        if (this.isMounted) return this;

        // Legacy hook order preserved
        if (typeof this.beforeMount === "function") await this.beforeMount(params);

        // 1) Build route table once (preserve legacy 'routes()' contract)
        const defs = typeof this.routes === "function" ? this.routes() || {} : {};
        this._routeTable = Object.create(null);
        Object.keys(defs).forEach((ev) => {
            const ref = defs[ev];
            const h = typeof ref === "function" ? ref : typeof this[ref] === "function" ? this[ref].bind(this) : null;
            if (h) this._routeTable[ev] = h;
        });

        // 2) Share directive scheduler policy (keeps lanes/budget unified with directives)
        const pol = (typeof getDirectiveSchedulerPolicy === "function" && getDirectiveSchedulerPolicy()) || { mode: "microtask" };

        // 3) Dev overlay toggle (?debug) via effect-shim – zero-cost if absent
        try {
            if (typeof location !== "undefined" && /\bdebug\b/i.test(location.search + location.hash)) {
                if (globalThis.rawnodeReactiveEffect && typeof globalThis.rawnodeReactiveEffect.enableDebugOverlay === "function") {
                    globalThis.rawnodeReactiveEffect.enableDebugOverlay(true); // tiny counters overlay
                }
            }
        } catch {}

        // 4) Message → routes bridge (compact & verbose shapes + chan envelope). Never await here.
        const onMessageBridge = (msg) => {
            const tryDispatch = (route, payload, id) => {
                const handler = this._routeTable && this._routeTable[route];
                if (typeof handler !== "function") {
                    // Fallback to user onMessage if provided
                    try {
                        typeof this.onMessage === "function" && this.onMessage(msg);
                    } catch {}
                    return;
                }
                try {
                    typeof this.onBeforeRoute === "function" && this.onBeforeRoute(route, payload);
                } catch {}
                // microtask slice keeps hot path synchronous
                (typeof queueMicrotask === "function" ? queueMicrotask : (f) => Promise.resolve().then(f))(() => {
                    const reply =
                        id != null
                            ? (d) => {
                                  try {
                                      if (this._isNative && this.ws && this.ws.readyState === 1) {
                                          this.ws.send(JSON.stringify({ t: "a", id, d }));
                                      } else if (this._isRaw && this.ws && typeof this.ws.emit === "function") {
                                          // semantic fallback; server may ignore if unused
                                          this.ws.emit("@@client/ack", { id, d });
                                      }
                                  } catch {}
                              }
                            : undefined;
                    Promise.resolve(handler(payload, reply))
                        .then(() => {
                            try {
                                typeof this.onAfterRoute === "function" && this.onAfterRoute(route, { ok: true });
                            } catch {}
                        })
                        .catch((err) => {
                            try {
                                typeof this.onAfterRoute === "function" && this.onAfterRoute(route, { ok: false, err });
                            } catch {}
                        });
                });
            };

            if (msg && msg.t === "e" && typeof msg.n === "string") return tryDispatch(msg.n, msg.d, msg.id);
            if (msg && typeof msg.event === "string") return tryDispatch(msg.event, msg.data, msg.id);
            if (msg && typeof msg.chan === "string" && typeof msg.event === "string") {
                return tryDispatch(msg.chan + ":" + msg.event, msg.data, null);
            }
            try {
                typeof this.onMessage === "function" && this.onMessage(msg);
            } catch {}
        };

        // 5) Delegate to the modern live runtime (non-blocking DOM/morph pipeline)
        this._live = createLiveComponent({
            ws: this.ws,
            root: this.root,
            channel: null,
            schedule: pol.mode,
            rebootstrap: true,

            onConnect: (...a) => this.onConnect && this.onConnect(...a), // UPDATED
            onDisconnect: (...a) => this.onDisconnect && this.onDisconnect(...a), // UPDATED
            onBeforePatch: (...a) => this.onBeforePatch && this.onBeforePatch(...a), // UPDATED
            onAfterPatch: (...a) => this.onAfterPatch && this.onAfterPatch(...a), // UPDATED
            onBackpressure: (...a) => this.onBackpressure && this.onBackpressure(...a), // UPDATED
            onMessage: onMessageBridge,

            onError: (...a) => this.onError && this.onError(...a), // UPDATED
            plugins: [],
        });

        // 6) Preserve legacy RawSocket named-event handlers (no double message parsing)
        if (this._isRaw && this.ws && typeof this.ws.on === "function" && this._routeTable) {
            Object.keys(this._routeTable).forEach((ev) => {
                // Skip "chan:event" keys — those are dispatched from onMessageBridge
                if (ev.indexOf(":") !== -1) return;
                const handler = this._routeTable[ev];
                const bound = (payload, reply) => {
                    try {
                        typeof this.onBeforeRoute === "function" && this.onBeforeRoute(ev, payload);
                    } catch {}
                    Promise.resolve(handler(payload, reply))
                        .then(() => {
                            try {
                                typeof this.onAfterRoute === "function" && this.onAfterRoute(ev, { ok: true });
                            } catch {}
                        })
                        .catch((err) => {
                            try {
                                typeof this.onAfterRoute === "function" && this.onAfterRoute(ev, { ok: false, err });
                            } catch {}
                        });
                };
                try {
                    this.ws.on(ev, bound);
                    this._routeUnsubs.push(() => {
                        try {
                            this.ws.off(ev, bound);
                        } catch {}
                    });
                } catch {}
            });
        }

        if (typeof this.mount === "function") await this.mount(params);
        if (typeof this.afterMount === "function") await this.afterMount();
        this.isMounted = true;
        return this;
    }

    /**
     * Unwire socket listeners, DOM listeners, and effects.
     */
    async unmount() {
        if (!this.isMounted) return;
        this.isMounted = false;
        try {
            this._live && typeof this._live.destroy === "function" && this._live.destroy();
        } catch {}
        try {
            if (globalThis.rawnodeReactiveEffect && typeof globalThis.rawnodeReactiveEffect.enableDebugOverlay === "function") globalThis.rawnodeReactiveEffect.enableDebugOverlay(false);
        } catch {}

        // effects
        try {
            for (const dispose of this._effects) {
                try {
                    isFn(dispose) && dispose();
                } catch (_e) {}
            }
        } finally {
            this._effects.clear();
        }

        // routes
        try {
            for (const f of this._routeUnsubs) {
                try {
                    f();
                } catch (_e) {}
            }
        } finally {
            this._routeUnsubs = [];
        }

        // dom
        try {
            for (const f of this._domUnsubs) {
                try {
                    f();
                } catch (_e) {}
            }
        } finally {
            this._domUnsubs = [];
        }

        // generic
        try {
            for (const f of this._unsubs) {
                try {
                    f();
                } catch (_e) {}
            }
        } finally {
            this._unsubs = [];
        }
    }

    /**
     * Alias for unmount()
     */
    destroy() {
        return this.unmount();
    }

    /* ------------------------------- state & render ------------------------------- */

    /**
     * setState(next) – merges and batches updates (microtask).
     * next may be an object or a function (prevState => partial).
     */
    async setState(next) {
        var prev = this.state;
        var partial = isFn(next) ? next(prev) : next;
        if (!isObj(partial)) return;

        // Merge into pending state snapshot
        this._pendingState = Object.assign({}, this._pendingState || this.state, partial);

        if (this._renderScheduled) return;
        this._renderScheduled = true;

        nextTick(async () => {
            const prevState = this.state;
            const nextState = this._pendingState || this.state;

            this._pendingState = null;
            this._renderScheduled = false;

            if (!(await this.safeInvoke("shouldUpdate", prevState, nextState))) return;
            await this.safeInvoke("beforeUpdate", prevState, nextState);

            this.state = nextState;
            await this.safeInvoke("render");
            await this.safeInvoke("afterUpdate", prevState, this.state);
        });
    }

    /**
     * Force a render without changing state.
     */
    async forceRender() {
        const prev = this.state;
        if (!(await this.safeInvoke("shouldUpdate", prev, prev))) return;
        await this.safeInvoke("beforeUpdate", prev, prev);
        await this.safeInvoke("render");
        await this.safeInvoke("afterUpdate", prev, this.state);
    }

    /**
     * Register an effect: fn may return a disposer. Disposed on unmount().
     * @param {() => void|(() => void)} fn
     */
    effect(fn) {
        if (!isFn(fn)) return () => {};
        const dispose = fn() || null;
        const wrapped = () => {
            try {
                isFn(dispose) && dispose();
            } catch (_e) {}
        };
        this._effects.add(wrapped);
        return () => {
            if (this._effects.has(wrapped)) {
                try {
                    wrapped();
                } finally {
                    this._effects.delete(wrapped);
                }
            }
        };
    }

    /* ------------------------------- transport wiring ------------------------------- */

    _wireTransport() {
        // clear previous routes/listeners if re-attaching
        for (const f of this._routeUnsubs) {
            try {
                f();
            } catch (_e) {}
        }
        this._routeUnsubs = [];

        if (this._isRaw) {
            this._wireRawSocket();
        } else if (this._isNative) {
            this._wireNativeWS();
        } else {
            // Best-effort fallback: treat as EventEmitter-like (on/off) if possible
            this._wireFallback();
        }

        // Auto-bind declared routes (if any)
        this._wireRoutes();
    }

    _wireRawSocket() {
        const ws = this.ws;
        // open/close/error
        const onConnect = () => {
            try {
                this._selectedProto = ws.protocol || null;
            } catch (_e) {}
            this.safeInvoke("onConnect");
        };
        const onDisconnect = (e) => this.safeInvoke("onDisconnect", e);
        const onError = (e) => this.safeInvoke("onError", e);

        ws.on("connect", onConnect);
        ws.on("disconnect", onDisconnect);
        ws.on("error", onError);

        this._routeUnsubs.push(() => ws.off("connect", onConnect));
        this._routeUnsubs.push(() => ws.off("disconnect", onDisconnect));
        this._routeUnsubs.push(() => ws.off("error", onError));

        // fallback generic message stream (RawSocket fires named events separately)
        ws.on("message", (m) => this.safeInvoke("onMessage", m));
        this._routeUnsubs.push(() => ws.off("message", this.onMessage));
    }

    _wireNativeWS() {
        const ws = this.ws;
        const add = isFn(ws.addEventListener) ? ws.addEventListener.bind(ws) : null;
        const rem = isFn(ws.removeEventListener) ? ws.removeEventListener.bind(ws) : null;

        const onOpen = () => {
            try {
                this._selectedProto = ws.protocol || null;
            } catch (_e) {}
            this.safeInvoke("onConnect");
        };
        const onClose = (e) => this.safeInvoke("onDisconnect", e);
        const onError = (e) => this.safeInvoke("onError", e);
        const onMessage = (e) => this._handleIncomingNative(e);

        if (add) {
            add("open", onOpen, { once: false });
            add("close", onClose, { once: false });
            add("error", onError, { once: false });
            add("message", onMessage, { once: false });

            this._routeUnsubs.push(() => rem("open", onOpen));
            this._routeUnsubs.push(() => rem("close", onClose));
            this._routeUnsubs.push(() => rem("error", onError));
            this._routeUnsubs.push(() => rem("message", onMessage));
        } else {
            // very old ws libs
            ws.onopen = onOpen;
            ws.onclose = onClose;
            ws.onerror = onError;
            ws.onmessage = onMessage;
            this._routeUnsubs.push(() => {
                ws.onopen = ws.onclose = ws.onerror = ws.onmessage = null;
            });
        }
    }

    _wireFallback() {
        // Last-resort: if the object supports 'on'/'off' like EventEmitter, use those.
        const ws = this.ws;
        if (isFn(ws.on) && isFn(ws.off)) {
            const onOpen = () => this.safeInvoke("onConnect");
            const onClose = (e) => this.safeInvoke("onDisconnect", e);
            const onError = (e) => this.safeInvoke("onError", e);
            const onMessage = (e) => this._handleIncomingNative({ data: e });

            ws.on("open", onOpen);
            ws.on("close", onClose);
            ws.on("error", onError);
            ws.on("message", onMessage);

            this._routeUnsubs.push(() => ws.off("open", onOpen));
            this._routeUnsubs.push(() => ws.off("close", onClose));
            this._routeUnsubs.push(() => ws.off("error", onError));
            this._routeUnsubs.push(() => ws.off("message", onMessage));
        }
    }

    _wireRoutes() {
        const defs = isFn(this.routes) ? this.routes() || {} : {};
        const keys = Object.keys(defs);
        if (keys.length === 0) return;

        if (this._isRaw) {
            // Named event handlers (RawSocket)
            for (const ev of keys) {
                const ref = defs[ev];
                const handler = isFn(ref) ? ref : isFn(this[ref]) ? this[ref].bind(this) : null;
                if (!handler) continue;

                const bound = (payload, reply) => {
                    this.safeInvoke("onBeforeRoute", ev, payload);
                    Promise.resolve(handler(payload, reply)).finally(() => {
                        this.safeInvoke("onAfterRoute", ev, { ok: true });
                    });
                };

                this.ws.on(ev, bound);
                this._routeUnsubs.push(() => this.ws.off(ev, bound));
            }
        } else {
            // For native WS: we already parse every message in _handleIncomingNative
            // Here we just store a lookup table for fast dispatch
            this._routeTable = Object.create(null);
            for (const ev of keys) {
                const ref = defs[ev];
                const handler = isFn(ref) ? ref : isFn(this[ref]) ? this[ref].bind(this) : null;
                if (handler) this._routeTable[ev] = handler;
            }
        }
    }

    /* ------------------------------- inbound for native WS ------------------------------- */

    _handleIncomingNative(evt) {
        var raw = evt && (evt.data != null ? evt.data : evt);
        var obj = null;

        if (typeof raw === "string") {
            try {
                obj = JSON.parse(raw);
            } catch (_e) {
                // Not JSON → treat as generic message
                this.safeInvoke("onMessage", raw);
                return;
            }
        } else if (raw && (raw.byteLength != null || raw.size != null)) {
            // ArrayBuffer / Blob
            this.safeInvoke("onMessage", raw);
            return;
        } else if (isObj(raw)) {
            obj = raw;
        } else {
            this.safeInvoke("onMessage", raw);
            return;
        }

        // 1) Channel envelope: { chan, event, data }
        if (obj && typeof obj.chan === "string" && typeof obj.event === "string") {
            return this._dispatchChannel(obj);
        }

        // 2) ACK payload (compact): { t:'a', id:number, d:any }
        if (obj && obj.t === "a" && obj.id != null) {
            // No local ACK registry in this component (the RawSocket manages acks).
            // If needed, subclasses can override to react on server‑initiated ACKs.
            return;
        }

        // 3) Compact event: { t:'e', n:'name', d:payload, id? }
        if (obj && obj.t === "e" && typeof obj.n === "string") {
            const route = obj.n;
            const payload = obj.d;
            const reply = obj.id != null ? buildAckSender((msg) => this._sendJSON(msg), obj.id) : null;
            this._dispatchRoute(route, payload, reply);
            return;
        }

        // 4) Verbose event: { event:'name', data:payload, id? }
        if (obj && typeof obj.event === "string") {
            const route = obj.event;
            const payload = obj.data;
            const reply = obj.id != null ? buildAckSender((msg) => this._sendJSON(msg), obj.id) : null;
            this._dispatchRoute(route, payload, reply);
            return;
        }

        // Fallback
        this.safeInvoke("onMessage", obj);
    }

    _dispatchRoute(eventName, payload, reply) {
        this.safeInvoke("onBeforeRoute", eventName, payload);
        const handler = this._routeTable && this._routeTable[eventName];
        if (isFn(handler)) {
            Promise.resolve(handler(payload, reply))
                .then(() => this.safeInvoke("onAfterRoute", eventName, { ok: true }))
                .catch((err) => this.safeInvoke("onAfterRoute", eventName, { ok: false, err }));
        } else {
            // No explicit route → call generic onMessage
            this.safeInvoke("onMessage", { event: eventName, payload: payload });
        }
    }

    _dispatchChannel(msg) {
        // Subclasses can override; by default, try to route "chan:event" → handler
        const name = String(msg.chan);
        const ev = String(msg.event);
        const routeKey = name + ":" + ev;
        const handler = this._routeTable && this._routeTable[routeKey];
        if (isFn(handler)) return handler(msg.data);
        // else fallback to generic onMessage
        return this.safeInvoke("onMessage", msg);
    }

    /* ------------------------------- outbounds ------------------------------- */

    /**
     * Transport‑agnostic emit. If RawSocket, uses ws.emit;
     * if native WS, sends compact RawWS packet {t:'e', n, d}.
     */
    send(event, data, ackCb) {
        if (this._isRaw) {
            if (isFn(ackCb)) {
                // RawSocket supports ack via trailing callback
                try {
                    this.ws.emit(String(event), data, ackCb);
                } catch (_e) {}
            } else {
                try {
                    this.ws.emit(String(event), data);
                } catch (_e) {}
            }
            return true;
        }
        // native → compact packet
        const pkt = isFn(ackCb) ? { t: "e", n: String(event), d: data, id: ++this._cid | 0 } : { t: "e", n: String(event), d: data };
        if (isFn(ackCb)) {
            // Fire and forget; the server may reply with {t:'a', id, d}
            // Subclasses can implement ack tracking if required.
        }
        return this._sendJSON(pkt);
    }

    /**
     * Promise‑based request/ack helper (when RawSocket present).
     */
    emitAck(event, data, timeoutMs) {
        if (this._isRaw && isFn(this.ws.emitAck)) {
            return this.ws.emitAck(String(event), data, timeoutMs);
        }
        // native fallback: best effort (no local ack tracking here)
        return Promise.reject(new Error("emitAck is only available with RawSocket client."));
    }

    /**
     * Subscribe to an event; auto‑unsubscribed on unmount().
     * Works on RawSocket; on native WS, just stores a route table handler.
     */
    subscribe(event, handler) {
        if (!isFn(handler)) return () => {};
        if (this._isRaw) {
            this.ws.on(String(event), handler);
            const off = () => {
                try {
                    this.ws.off(String(event), handler);
                } catch (_e) {}
            };
            this._unsubs.push(off);
            return off;
        } else {
            // For native WS, ensure route table and let _handleIncomingNative dispatch it
            this._routeTable = this._routeTable || Object.create(null);
            this._routeTable[String(event)] = handler;
            const off = () => {
                if (this._routeTable && this._routeTable[String(event)] === handler) delete this._routeTable[String(event)];
            };
            this._unsubs.push(off);
            return off;
        }
    }

    join(room) {
        room = String(room);
        if (this._isRaw && isFn(this.ws.join)) {
            try {
                this.ws.join(room);
            } catch (_e) {}
            return this;
        }
        // fallback: emit a semantic event
        this.send("room:join", room);
        return this;
    }

    leave(room) {
        room = String(room);
        if (this._isRaw && isFn(this.ws.leave)) {
            try {
                this.ws.leave(room);
            } catch (_e) {}
            return this;
        }
        this.send("room:leave", room);
        return this;
    }

    /**
     * Channel facade – uses RawSocket.channel when available, else a JSON envelope.
     */
    channel(name) {
        const chan = String(name);
        if (this._isRaw && isFn(this.ws.channel)) {
            return this.ws.channel(chan);
        }
        // Fallback facade on native WS
        const self = this;
        return {
            emit: function (event, data) {
                self._sendJSON({ chan: chan, event: String(event), data: data });
                return this;
            },
            on: function (event, fn) {
                const key = chan + ":" + String(event);
                self._routeTable = self._routeTable || Object.create(null);
                self._routeTable[key] = isFn(fn) ? fn : null;
                const off = () => {
                    if (self._routeTable[key] === fn) delete self._routeTable[key];
                };
                self._unsubs.push(off);
                return this;
            },
            once: function (event, fn) {
                const that = this;
                function wrap() {
                    try {
                        fn.apply(null, arguments);
                    } finally {
                        that.off(event, wrap);
                    }
                }
                return this.on(event, wrap);
            },
            off: function (event, fn) {
                const key = chan + ":" + String(event);
                if (self._routeTable && self._routeTable[key] === fn) delete self._routeTable[key];
                return this;
            },
        };
    }

    /* ------------------------------- DOM helpers ------------------------------- */

    /**
     * Add a DOM event listener; auto‑removed on unmount().
     */
    onDom(el, type, handler, options) {
        if (!el || !isFn(handler) || !type) return () => {};
        const add = el.addEventListener ? el.addEventListener.bind(el) : null;
        const rem = el.removeEventListener ? el.removeEventListener.bind(el) : null;
        if (add && rem) {
            add(type, handler, options);
            const off = () => {
                try {
                    rem(type, handler, options);
                } catch (_e) {}
            };
            this._domUnsubs.push(off);
            return off;
        }
        return () => {};
    }

    /* ------------------------------- HTTP helpers ------------------------------- */

    get(path, params, opts) {
        return this.http ? this.http.get(path, params, opts) : Promise.reject(new Error("HTTP client unavailable"));
    }
    post(path, data, opts) {
        return this.http ? this.http.post(path, data, opts) : Promise.reject(new Error("HTTP client unavailable"));
    }
    put(path, data, opts) {
        return this.http ? this.http.put(path, data, opts) : Promise.reject(new Error("HTTP client unavailable"));
    }
    patch(path, data, opts) {
        return this.http ? this.http.patch(path, data, opts) : Promise.reject(new Error("HTTP client unavailable"));
    }
    delete(path, data, opts) {
        return this.http ? this.http.delete(path, data, opts) : Promise.reject(new Error("HTTP client unavailable"));
    }

    /* ------------------------------- error boundary ------------------------------- */

    async safeInvoke(hookName, ...args) {
        try {
            if (isFn(this[hookName])) {
                return await this[hookName](...args);
            }
        } catch (err) {
            try {
                await this.onErrorBoundary(err, hookName);
            } catch (boundaryErr) {
                console.error("[ClientLiveComponent] FATAL in onErrorBoundary while handling", hookName, boundaryErr);
                console.error("Original error:", err);
            }
        }
        return undefined;
    }

    async onErrorBoundary(err, hookName) {
        const payload = this._createErrorPayload(err, hookName);
        console.error("[ClientLiveComponent] Error in hook '" + hookName + "':", err);

        await Promise.all([this._reportErrorViaHttp(payload), this._sendWsErrorMetric(payload)]);

        this._displayErrorUI(err, hookName);
    }

    _createErrorPayload(err, hookName) {
        return {
            component: this.constructor.name,
            hook: hookName,
            message: err && err.message,
            stack: err && err.stack,
            url: typeof location !== "undefined" && location.href ? location.href : "",
            timestamp: new Date().toISOString(),
        };
    }

    async _reportErrorViaHttp(payload) {
        if (!this.http) return;
        try {
            await this.http.post("/client-errors", payload);
        } catch (e) {
            /* swallow */
        }
    }

    async _sendWsErrorMetric(payload) {
        try {
            if (!this.ws) return;
            if (this._isRaw) {
                // Send a semantic event; your server can route it
                try {
                    this.ws.emit("@@client/error", payload);
                } catch (_e) {}
                return;
            }
            if (this._isNative && this.ws.readyState === WS_OPEN) {
                this._sendJSON({ path: "/metrics/error", content: payload });
            }
        } catch (_e) {
            /* swallow */
        }
    }

    _displayErrorUI(err, hookName) {
        if (!this._shouldShowErrors) return;
        var html =
            '<div class="error-banner" style="padding:1em;background:#ffdddd;border:1px solid #ff0000;color:#d8000c;">' +
            "<strong>Error:</strong> A problem occurred in <em>" +
            this.constructor.name +
            "</em> during <em>" +
            hookName +
            "</em>." +
            '<p style="margin-top:0.5em;font-family:monospace;font-size:0.9em;">' +
            (err && err.message ? String(err.message) : "Unknown") +
            "</p>" +
            "</div>";
        try {
            this.root.innerHTML = html;
        } catch (_e) {}
    }

    /* ------------------------------- low‑level send helpers ------------------------------- */

    _sendJSON(obj) {
        var s = null;
        try {
            s = JSON.stringify(obj);
        } catch (_e) {
            return false;
        }
        return this._sendRaw(s);
    }

    _sendRaw(data) {
        if (!this.ws) return false;
        try {
            if (this._isRaw) {
                // RawSocket transport can accept plain strings via ._sendJSON internally,
                // but public API is emit(). For arbitrary payload pass as text:
                if (isFn(this.ws._sendJSON)) {
                    this.ws._sendJSON(data);
                    return true;
                }
                if (isFn(this.ws.send)) {
                    this.ws.send(data);
                    return true;
                }
                // As a fallback: treat as generic 'message' event
                this.ws.emit("message", data);
                return true;
            }
            if (this._isNative && this.ws.readyState === WS_OPEN) {
                this.ws.send(data);
                return true;
            }
        } catch (_e) {}
        return false;
    }

    /* ------------------------------- routes API (optional override) ------------------------------- */

    /**
     * Subclasses can override and return an object of:
     *  { 'eventName': 'methodName' | (payload, reply?) => any, ... }
     * Handlers are wired automatically on attach().
     */
    routes() {
        return {};
    }
}

// ───────────────────────────────────────────────────────────────────────────────
// Global attach for IIFE usage (no bundlers)  // UPDATED
// ───────────────────────────────────────────────────────────────────────────────
if (typeof window !== "undefined") {
    window.RawNodeReactive = window.RawNodeReactive || {};
    window.RawNodeReactive.createLiveComponent = createLiveComponent;
    window.RawNodeReactive.ClientLiveComponent = ClientLiveComponent;
}
