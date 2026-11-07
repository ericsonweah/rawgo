// resources/assets/js/live.js

import { LiveClientTransport } from "./live/transport/LiveClientTransport.js";
import { LiveOperationJournal } from "./live/delivery/LiveOperationJournal.js";
import { LIVE_CLIENT_DELIVERY_STATE, createOperationId } from "./live/protocol/LiveProtocolClient.js";
import { clearLiveAutoDisabledTargets, setLiveTargetDisabled } from "./live/ui/LiveLoadingState.js";
import { LiveBrowserControlPlane, installLiveBrowserPublicApi } from "./live/browser/index.js";

/**
 * RAWNODE LIVE ENGINE v3.0 (Client)
 * ---------------------------------------------------------------------------
 * Goals:
 * - Strong protocol compatibility with your existing server:
 *   - send: ["live_action", payload], ["navigate", payload], ["dispatch_signal", payload], ["join"/"leave", channel]
 *   - receive: ["live_response", data], ["ack", data], broadcast events
 * - High-performance broadcast delivery (indexed listeners; no full DOM scan per event)
 * - Safe action parsing (supports modifiers + reliable param parsing without eval)
 * - Stable component identity across renders (data-rn-cid) so multiple inflight actions are safe
 * - Optional DOM morphing (uses global rawnodelivedom if available; falls back to replaceWith)
 * - SPA navigation hardened (respects modifier keys, external links, target="_blank", etc.)
 *
 * Zero dependencies.
 */

(() => {
    const G = typeof globalThis !== "undefined" ? globalThis : window;
    const LIVE_BOOT_KEY = Symbol.for("RawNode.Live.BootState");
    const existingBoot = G[LIVE_BOOT_KEY];

    if (existingBoot?.state === "booting") return;
    if (existingBoot?.engine || G.RawNode?.Live) {
        G[LIVE_BOOT_KEY] = existingBoot || {
            state: "running",
            engine: G.RawNode.Live,
            startedAt: Date.now(),
        };
        G.RawNodeInitialized = true;
        return;
    }

    const liveBoot = {
        state: "booting",
        engine: null,
        startedAt: Date.now(),
        stoppedAt: null,
    };
    G[LIVE_BOOT_KEY] = liveBoot;
    G.RawNodeInitialized = true;

    // live.js reads window.RawNode.live + window.RawNode.authToken (plus #rn-runtime-config.live fallback).
    // Enterprise rule: never clobber config injected before this script loads.
    window.RawNode = window.RawNode || {};
    let __rnRuntimeDocLive = {};
    try {
        const cfgNode = window.document?.getElementById?.("rn-runtime-config");
        if (cfgNode?.textContent) {
            const parsed = JSON.parse(cfgNode.textContent);
            if (parsed?.live && typeof parsed.live === "object") {
                __rnRuntimeDocLive = { ...parsed.live };
                const metaLivePath = window.document?.querySelector?.('meta[name="rawnode-live-path"]')?.content?.trim();
                if (metaLivePath && (__rnRuntimeDocLive.path == null || __rnRuntimeDocLive.path === "" || __rnRuntimeDocLive.path === "/")) {
                    __rnRuntimeDocLive.path = metaLivePath;
                }
            }
        }
    } catch {}
    const __rnExistingLiveConfig = {
        ...__rnRuntimeDocLive,
        ...(window.RawNode.live && typeof window.RawNode.live === "object" ? window.RawNode.live : {}),
    };
    window.RawNode.live = {
        host: window.location.hostname,
        port: window.location.port ? Number(window.location.port) : (window.location.protocol === "https:" ? 443 : 80),
        transportProtocol: window.location.protocol === "https:" ? "wss" : "ws",
        heartbeat: {
            enabled: true,
            intervalMs: 25000,
            timeoutMs: 75000,
        },
        queue: {
            maxPackets: 1000,
            maxBytes: 2 * 1024 * 1024,
            overflow: "drop-oldest",
        },
        protocol: {
            version: 3,
            envelope: false,
        },
        diagnostics: {
            enabled: true,
            maxEvents: 256,
            emitPerformanceMarks: false,
        },
        loading: {
            className: "rn-loading",
            attr: "aria-busy",
            disableTargets: true,
        },
        poll: {
            enabled: true,
            intervalMs: 2000,
            pauseWhenHidden: true,
        },
        intersect: {
            rootMargin: "120px",
            threshold: 0,
        },
        ...__rnExistingLiveConfig,
        heartbeat: {
            enabled: true,
            intervalMs: 25000,
            timeoutMs: 75000,
            ...(__rnExistingLiveConfig.heartbeat || {}),
        },
        queue: {
            maxPackets: 1000,
            maxBytes: 2 * 1024 * 1024,
            overflow: "drop-oldest",
            ...(__rnExistingLiveConfig.queue || {}),
        },
        transportProtocol:
            typeof __rnExistingLiveConfig.protocol === "string"
                ? __rnExistingLiveConfig.protocol
                : __rnExistingLiveConfig.transportProtocol || __rnExistingLiveConfig.wsProtocol || (window.location.protocol === "https:" ? "wss" : "ws"),
        protocol: {
            version: 3,
            envelope: false,
            ...(typeof __rnExistingLiveConfig.protocol === "object" && __rnExistingLiveConfig.protocol !== null ? __rnExistingLiveConfig.protocol : {}),
        },
        diagnostics: {
            enabled: true,
            maxEvents: 256,
            emitPerformanceMarks: false,
            ...(__rnExistingLiveConfig.diagnostics || {}),
        },
        loading: {
            className: "rn-loading",
            attr: "aria-busy",
            disableTargets: true,
            ...(__rnExistingLiveConfig.loading || {}),
        },
        poll: {
            enabled: true,
            intervalMs: 2000,
            pauseWhenHidden: true,
            ...(__rnExistingLiveConfig.poll || {}),
        },
        intersect: {
            rootMargin: "120px",
            threshold: 0,
            ...(__rnExistingLiveConfig.intersect || {}),
        },
    };
    if (window.RawNode.authToken == null) window.RawNode.authToken = "";

    /**
     * @param {any} RawNode
     * @returns {{
     *   debug: boolean,
     *   host: string,
     *   port: number,
     *   path: string,
     *   url: string,
     *   token: string,
     *   authMode: "cookie" | "token" | "both" | "none",
     *   actionTimeoutMs: number,
     *   clickLockMs: number,
     *   typing: { enabled: boolean, room: string, debounceMs: number, cooldownMs: number },
     *   notifications: { enabled: boolean, fallback: "alert" | "console" | "none" },
     *   spa: { enabled: boolean, selector: string },
     *   morph: { enabled: boolean, preserveScroll: boolean },
     *   heartbeat: { enabled: boolean, intervalMs: number, timeoutMs: number },
     *   reconnect: { maxAttempts: number, intervalMs: number }
     * }}
     */

    function normalizeConfig(RawNode) {
        const live = RawNode && RawNode.live ? RawNode.live : {};

        const debug = !!live.debug;

        // Transport scheme is intentionally separate from protocol.version/envelope.
        const protocol =
            typeof live.wsProtocol === "string"
                ? live.wsProtocol
                : typeof live.transportProtocol === "string"
                  ? live.transportProtocol
                  : typeof live.protocol === "string"
                    ? live.protocol
                    : G.location && G.location.protocol === "https:"
                      ? "wss"
                      : "ws";

        const host = live.host || (G.location ? G.location.hostname : "localhost") || "localhost";

        // Follow the page's origin, including standard reverse-proxy ports.
        const fallbackPort = G.location && G.location.port ? Number(G.location.port) : (protocol === "wss" ? 443 : 80);
        const port = Number.isFinite(Number(live.port)) ? Number(live.port) : fallbackPort;

        const path = typeof live.path === "string"
            ? live.path
            : G.document?.querySelector?.('meta[name="rawnode-live-path"]')?.content || "";
        const token =
            live.token != null ? String(live.token) : RawNode && RawNode.authToken ? String(RawNode.authToken) : "";

        const authMode =
            live.authMode === "cookie" ||
            live.authMode === "token" ||
            live.authMode === "both" ||
            live.authMode === "none"
                ? live.authMode
                : "cookie"; // keep current behavior by default

        // You can also set RawNode.live.url to override everything (useful for reverse proxies)
        const baseUrl =
            typeof live.url === "string" && live.url.trim()
                ? live.url.trim()
                : `${protocol}://${host}${port ? `:${port}` : ""}${path ? (path.startsWith("/") ? path : `/${path}`) : ""}`;

        // Credentials are carried by the canonical transport/auth handshake.
        // URL tokens are opt-in because they leak through logs and history.
        const tokenInUrl = live.security?.tokenInUrl === true;
        const url = token && tokenInUrl ? appendQuery(baseUrl, { token: encodeURIComponent(token) }) : baseUrl;

        return {
            debug,

            host,
            port,
            path,
            url,
            token,

            authMode,
            security: {
                tokenInUrl,
                includeCookiePayload: live.security?.includeCookiePayload === true,
            },

            actionTimeoutMs: Number.isFinite(Number(live.actionTimeoutMs)) ? Number(live.actionTimeoutMs) : 15000,
            clickLockMs: Number.isFinite(Number(live.clickLockMs)) ? Number(live.clickLockMs) : 300,

            typing: {
                enabled: live.typing?.enabled !== false,
                room: typeof live.typing?.room === "string" ? live.typing.room : "general",
                debounceMs: Number.isFinite(Number(live.typing?.debounceMs)) ? Number(live.typing.debounceMs) : 250,
                cooldownMs: Number.isFinite(Number(live.typing?.cooldownMs)) ? Number(live.typing.cooldownMs) : 1200,
            },

            notifications: {
                enabled: live.notifications?.enabled !== false,
                fallback:
                    live.notifications?.fallback === "alert" ||
                    live.notifications?.fallback === "console" ||
                    live.notifications?.fallback === "none"
                        ? live.notifications.fallback
                        : "alert",
            },

            spa: {
                enabled: live.spa?.enabled !== false,
                selector:
                    typeof live.spa?.selector === "string" ? live.spa.selector : "a[rawnode-link], a[rawpress-link]",
                timeoutMs: Number.isFinite(Number(live.spa?.timeoutMs)) ? Number(live.spa.timeoutMs) : 1500,
                cache: live.spa?.cache === true,
            },

            morph: {
                enabled: live.morph?.enabled !== false,
                preserveScroll: !!live.morph?.preserveScroll,
                preserveFocus: live.morph?.preserveFocus !== false,
            },

            // Optional heartbeat (OFF unless explicitly enabled)
            heartbeat: {
                enabled: live.heartbeat?.enabled === true,
                intervalMs: Number.isFinite(Number(live.heartbeat?.intervalMs))
                    ? Number(live.heartbeat.intervalMs)
                    : 25000,
                timeoutMs: Number.isFinite(Number(live.heartbeat?.timeoutMs))
                    ? Number(live.heartbeat.timeoutMs)
                    : 75000,
            },

            reconnect: {
                maxAttempts: Number.isFinite(Number(live.reconnect?.maxAttempts))
                    ? Number(live.reconnect.maxAttempts)
                    : 1_000_000,
                intervalMs: Number.isFinite(Number(live.reconnect?.intervalMs))
                    ? Number(live.reconnect.intervalMs)
                    : 2000,
            },

            queue: {
                maxPackets: Number.isFinite(Number(live.queue?.maxPackets)) ? Number(live.queue.maxPackets) : 1000,
                maxBytes: Number.isFinite(Number(live.queue?.maxBytes)) ? Number(live.queue.maxBytes) : 2 * 1024 * 1024,
                overflow:
                    live.queue?.overflow === "drop-new" ||
                    live.queue?.overflow === "drop-oldest" ||
                    live.queue?.overflow === "error"
                        ? live.queue.overflow
                        : "drop-oldest",
            },

            protocol: {
                version: Number.isFinite(Number(live.protocol?.version)) ? Number(live.protocol.version) : 3,
                envelope: live.protocol?.envelope === true,
                transport: protocol,
            },

            delivery: {
                maxEntries: Number.isFinite(Number(live.delivery?.maxEntries)) ? Number(live.delivery.maxEntries) : 512,
                ttlMs: Number.isFinite(Number(live.delivery?.ttlMs)) ? Number(live.delivery.ttlMs) : 30 * 60 * 1000,
                statusBeforeRetry: live.delivery?.statusBeforeRetry !== false,
            },

            diagnostics: {
                enabled: live.diagnostics?.enabled !== false,
                maxEvents: Number.isFinite(Number(live.diagnostics?.maxEvents)) ? Number(live.diagnostics.maxEvents) : 256,
                emitPerformanceMarks: live.diagnostics?.emitPerformanceMarks === true,
            },

            loading: {
                className: typeof live.loading?.className === "string" ? live.loading.className : "rn-loading",
                attr: typeof live.loading?.attr === "string" ? live.loading.attr : "aria-busy",
                disableTargets: live.loading?.disableTargets !== false,
            },

            poll: {
                enabled: live.poll?.enabled !== false,
                intervalMs: Number.isFinite(Number(live.poll?.intervalMs)) ? Number(live.poll.intervalMs) : 2000,
                pauseWhenHidden: live.poll?.pauseWhenHidden !== false,
            },

            intersect: {
                rootMargin: typeof live.intersect?.rootMargin === "string" ? live.intersect.rootMargin : "120px",
                threshold: Number.isFinite(Number(live.intersect?.threshold)) ? Number(live.intersect.threshold) : 0,
            },

            browser: live.browser && typeof live.browser === "object" ? live.browser : {},
        };
    }

    function appendQuery(url, kv) {
        try {
            const u = new URL(url, G.location ? G.location.href : undefined);
            Object.keys(kv).forEach((k) => u.searchParams.set(k, String(kv[k])));
            return u.toString();
        } catch {
            // fallback: minimal string concat
            const hasQ = url.includes("?");
            const q = Object.keys(kv)
                .map((k) => `${encodeURIComponent(k)}=${kv[k]}`)
                .join("&");
            return url + (hasQ ? "&" : "?") + q;
        }
    }

    function createLogger(config) {
        const prefix = "[RawNode Live]";
        const enabled = !!config.debug;

        const out = {
            debug: (...a) => enabled && console.log(prefix, ...a),
            info: (...a) => console.log(prefix, ...a),
            warn: (...a) => console.warn(prefix, ...a),
            error: (...a) => console.error(prefix, ...a),
        };

        return out;
    }

    class LiveEngine {
        /**
         * @param {{ RawNode: any, config: any, log: any }} opts
         */
        constructor({ RawNode, config, log }) {
            this.RawNode = RawNode;
            this.config = config;
            this.log = log;

            /** @type {LiveClientTransport | null} */
            this.ws = null;
            this.operations = new LiveOperationJournal({
                maxEntries: Number(config.delivery?.maxEntries || 512),
                ttlMs: Number(config.delivery?.ttlMs || 30 * 60 * 1000),
            });
            this._requestSequence = 0;

            // Compatibility-only queue. The canonical LiveClientTransport delegates
            // disconnected writes to RawSocketClient's single bounded queue.
            this._sendQueue = [];
            this._sendQueueBytes = 0;
            this._connectionState = "cold";
            this._droppedPackets = 0;

            // Channel registry
            /** @type {Map<string, Channel>} */
            this.channels = new Map();

            // Component listener indexing
            /** @type {Map<string, Set<HTMLElement>>} */
            this.listenerIndex = new Map(); // eventName -> Set(components)

            /** @type {WeakMap<HTMLElement, Record<string, string>>} */
            this.componentListeners = new WeakMap(); // component -> listeners object

            /** @type {WeakMap<HTMLElement, Set<string>>} */
            this.componentEventNames = new WeakMap(); // component -> Set(events)

            // Stable component id attribute (client-side instance id)
            this.CID_ATTR = "data-rn-cid";

            // Pending action ordering per component
            /** @type {Map<string, string[]>} */
            this.pendingOrder = new Map(); // cid -> [renderId...]

            /** @type {Map<string, any>} */
            this.pending = new Map(); // renderId -> pending info

            /** @type {Map<string, any>} */
            this.responseBuffer = new Map(); // renderId -> response

            /** @type {Map<string, number>} */
            this.loadingCount = new Map(); // cid -> count

            // Event delegation utilities
            this._clickLocks = new WeakMap(); // Element -> lastClickTs
            this._onceLocks = new WeakSet(); // Elements with .once already fired
            this._debouncers = new WeakMap(); // Element -> timeoutId
            this._throttles = new WeakMap(); // Element -> lastTs

            // Typing throttle per component id
            this._typingLastSent = new Map(); // cid -> ts
            this._typingTimer = null;

            // Optional heartbeat (app-level ping/pong)
            this._heartbeatTimer = null;
            this._lastPongAt = 0;

            // simple global event bus
            this._bus = new Map(); // eventName -> Set<fn>

            // Enterprise diagnostics + extension points
            this._stats = {
                startedAt: Date.now(),
                actionsSent: 0,
                responsesReceived: 0,
                broadcastsReceived: 0,
                componentUpdates: 0,
                spaNavigations: 0,
                queueFlushes: 0,
                errors: 0,
            };
            this._diagnosticEvents = [];
            this._plugins = [];
            this._actionMiddleware = [];
            this._pollers = new WeakMap();
            this._pollerTimers = new Set();
            this._intersections = new WeakMap();
            this._intersectionObservers = new Set();
            this._listenerRecords = [];
            this._destroyed = false;
            this._visibilityState = document.visibilityState || "visible";
            this._responseFlushes = new Map();
            this.Browser = null;

            // bootstrap indexing + event listeners
            this._indexComponents(document);
            this._bootDirectives(document);

            this._listen(document, "raw:updated", (event) => {
                const root = event?.detail?.component || document;
                this._indexComponents(root);
                this._bootDirectives(root);
            });

            // Unified click handler (SPA + rn:click)
            this._listen(document, "click", (event) => this._onDocumentClick(event), true);

            // Unified input/change/submit/keydown handlers
            this._listen(document, "input", (event) => this._onDocumentInput(event), true);
            this._listen(document, "compositionend", (event) => this._onDocumentInput(event), true);
            this._listen(document, "change", (event) => this._onDocumentChange(event), true);
            this._listen(document, "keydown", (event) => this._onDocumentKeydown(event), true);
            this._listen(document, "submit", (event) => this._onDocumentSubmit(event), true);

            this._listen(document, "visibilitychange", () => {
                this._visibilityState = document.visibilityState || "visible";
                this._emitLiveState("raw:live:visibility", { visibility: this._visibilityState });
            });

            // SPA popstate
            this._listen(window, "popstate", () => {
                if (!this._ownsSpaNavigation()) return;
                this.navigate(window.location.pathname + window.location.search + window.location.hash, {
                    pushState: false,
                });
            });

            this._listen(window, "pagehide", () => this.destroy("pagehide"), { once: true });

            // Notifications helper: do NOT request permission on load (browsers commonly block it)
            this.notifications = {
                requestPermission: async () => {
                    if (!("Notification" in window)) return "unsupported";
                    if (Notification.permission === "granted") return "granted";
                    try {
                        return await Notification.requestPermission();
                    } catch {
                        return "denied";
                    }
                },
            };

            // RawNode Live v5 browser control plane. It composes ownership,
            // keyed reconciliation, local Reactive state, commands, batching,
            // streams, optimistic/offline coordination, tabs, forms and uploads.
            // It never owns the physical socket or reconnect loop.
            try {
                this.Browser = new LiveBrowserControlPlane({
                    engine: this,
                    config: this.config.browser || {},
                }).start(document);
            } catch (error) {
                this._stats.errors++;
                this.log.error("RawNode Live browser control plane failed to start:", error);
            }
        }

        _listen(target, event, listener, options = undefined) {
            if (!target || typeof target.addEventListener !== "function") return listener;
            target.addEventListener(event, listener, options);
            this._listenerRecords.push([target, event, listener, options]);
            return listener;
        }

        connect() {
            if (this.ws) return this;
            const ws = new LiveClientTransport(this.config.url, {
                reconnect: true,
                reconnectDelay: this.config.reconnect.intervalMs,
                maxReconnectDelay: Math.max(this.config.reconnect.intervalMs, this.config.reconnect.intervalMs * 5),
                maxReconnectAttempts: this.config.reconnect.maxAttempts,
                queue: this.config.queue,
                heartbeat: this.config.heartbeat,
                token: this.config.token,
                authMode: this.config.authMode,
                debug: this.config.debug,
                clientVersion: "4.0.0",
                pendingOperationIds: () => this.operations.pending().map((operation) => operation.operationId),
            });

            ws.on("open", () => this._onOpen());
            ws.on("close", () => this._onClose());
            ws.on("error", (err) => this._onError(err));
            ws.on("message", (packet) => this._onMessage(packet));
            ws.on("negotiated", (manifest) => {
                this.config.protocol.version = Number(manifest?.protocolVersion || this.config.protocol.version || 1);
                this._emitLiveState("raw:live:negotiated", manifest || {});
            });
            ws.on("queued", (detail) => this._emitLiveState("raw:live:queued", detail || {}));
            ws.on("drain", (detail) => this._emitLiveState("raw:live:queue-flushed", detail || {}));
            ws.on("backpressure", (detail) => this._emitLiveState("raw:live:backpressure", detail || {}));

            this.ws = ws;
            ws.connect();
            return this;
        }

        disconnect() {
            const hadSocket = Boolean(this.ws) || this._connectionState !== "closed";
            try {
                this._stopHeartbeat();
            } catch {}

            const socket = this.ws;
            this.ws = null;
            try {
                if (socket && typeof socket.disconnect === "function") socket.disconnect();
                else if (socket && typeof socket.close === "function") socket.close();
                else if (socket?.ws && typeof socket.ws.close === "function") socket.ws.close();
            } catch {}
            this._connectionState = "closed";
            if (hadSocket) {
                this._dispatch("disconnected");
                try { document.dispatchEvent(new CustomEvent("raw:disconnected")); } catch {}
                this._emitLiveState("raw:live:disconnected", { reason: "manual-disconnect" });
                this._emitLiveState("raw:live:offline", { reason: "manual-disconnect" });
            }
            return this;
        }

        destroy(reason = "live-engine-destroyed") {
            if (this._destroyed) return this;
            this._destroyed = true;

            try { this.disconnect(); } catch {}
            try { if (this._spaNavTimer) clearTimeout(this._spaNavTimer); } catch {}
            try { if (this._typingTimer) clearTimeout(this._typingTimer); } catch {}
            try { if (window._typingClearTimer) clearTimeout(window._typingClearTimer); } catch {}
            this._spaNavTimer = null;
            this._typingTimer = null;

            for (const pending of this.pending.values()) {
                try { clearTimeout(pending.timer); } catch {}
                if (pending.loading) {
                    const component = this._resolvePendingComponent(pending);
                    if (component) this._setLoading(component, pending.target || null, false);
                    else this._releaseLoadingTarget(pending.target || null);
                    pending.loading = false;
                }
            }
            this.pending.clear();
            this.pendingOrder.clear();
            this.responseBuffer.clear();
            this.operations.prune();
            this.loadingCount.clear();

            for (const timer of this._pollerTimers) {
                try { clearInterval(timer); } catch {}
            }
            this._pollerTimers.clear();

            for (const observer of this._intersectionObservers) {
                try { observer.disconnect(); } catch {}
            }
            this._intersectionObservers.clear();

            for (const [target, event, listener, options] of this._listenerRecords.splice(0)) {
                try { target.removeEventListener(event, listener, options); } catch {}
            }

            this.channels.clear();
            this.listenerIndex.clear();
            this._bus.clear();
            this._plugins.length = 0;
            this._actionMiddleware.length = 0;
            this._sendQueue.length = 0;
            this._sendQueueBytes = 0;
            this._responseFlushes.clear();
            try { void this.Browser?.close?.(reason); } catch {}

            const RawNode = this.RawNode || G.RawNode;
            if (RawNode?.Live === this) RawNode.Live = null;
            if (G[LIVE_BOOT_KEY]?.engine === this) {
                G[LIVE_BOOT_KEY].state = "stopped";
                G[LIVE_BOOT_KEY].engine = null;
                G[LIVE_BOOT_KEY].stoppedAt = Date.now();
            }

            this._emitLiveState("raw:live:destroyed", { reason });
            return this;
        }

        isConnected() {
            // best-effort, depends on WebSocketClient implementation
            try {
                const inner = this.ws && this.ws.ws;
                return !!inner && inner.readyState === WebSocket.OPEN;
            } catch {
                return false;
            }
        }

        // -------- Public APIs --------

        join(channelName) {
            if (!channelName) return null;
            const key = String(channelName);

            if (this.channels.has(key)) return this.channels.get(key);

            const ch = new Channel(key, this);
            this.channels.set(key, ch);

            // join immediately (will queue if disconnected)
            this._send(["join", key]);

            return ch;
        }

        leave(channelName) {
            const key = String(channelName);
            const ch = this.channels.get(key);
            if (!ch) return;

            this._send(["leave", key]);
            ch._dispose();
            this.channels.delete(key);
        }

        /**
         * Broadcast an arbitrary event to a room (cross-browser realtime).
         * Server handles it via "dispatch_signal".
         */
        signal(room, event, data) {
            const r = String(room || "").trim();
            const ev = String(event || "").trim();
            if (!ev) return this;

            this._send([
                "dispatch_signal",
                {
                    room: r || undefined,
                    event: ev,
                    data,
                },
            ]);
            return this;
        }

        broadcast(event, data, room) {
            const targetRoom = String(room || this.config.typing?.room || "general").trim();
            return this.signal(targetRoom, event, data);
        }

        room(roomName) {
            const name = String(roomName || "").trim() || this.config.typing?.room || "general";
            const engine = this;
            return {
                name,
                join() {
                    return engine.join(name);
                },
                leave() {
                    engine.leave(name);
                    return true;
                },
                emit(event, data) {
                    engine.join(name);
                    engine.signal(name, event, data);
                    return true;
                },
                on(event, callback) {
                    const evtName = String(event || "").trim();
                    if (!evtName || typeof callback !== "function") return () => {};
                    const ch = engine.join(name);
                    const wrapped = (envelope) => {
                        if (
                            envelope
                            && typeof envelope === "object"
                            && Object.prototype.hasOwnProperty.call(envelope, "data")
                            && envelope.event === evtName
                        ) {
                            callback(envelope.data, envelope);
                        } else {
                            callback(envelope);
                        }
                    };
                    ch.listen(evtName, wrapped);
                    return () => ch.stopListening(evtName, wrapped);
                },
                off(tokenOrEvent, callback) {
                    if (typeof tokenOrEvent === "function") {
                        tokenOrEvent();
                        return true;
                    }
                    const ch = engine.channels.get(name);
                    if (ch) ch.stopListening(String(tokenOrEvent || ""), callback);
                    return true;
                },
            };
        }

        _ownsSpaNavigation() {
            const owner = G.__RAWNODE_NAVIGATION_OWNER__
                || document.documentElement?.dataset?.rnNavigationOwner;
            return this.config.spa.enabled && (!owner || owner === 'live');
        }

        navigate(url, opts = {}) {
            if (!url) return;
            const finalUrl = normalizeUrlForNavigate(url);

            // Track latest SPA navigation attempt
            this._spaNavUrl = finalUrl;
            this._stats.spaNavigations++;

            // ✅ If socket isn't connected, do a normal navigation
            if (!this.isConnected()) {
                hardNavigate(finalUrl);
                return;
            }

            if (opts.pushState !== false) {
                try {
                    history.pushState(null, "", finalUrl);
                } catch {}
            }

            // ✅ Watchdog: if server doesn't answer with dom:replace soon, do a full reload
            try {
                if (this._spaNavTimer) clearTimeout(this._spaNavTimer);
            } catch {}
            this._spaNavTimer = setTimeout(() => {
                if (this._spaNavUrl !== finalUrl) return;

                this.log.warn("⏳ [SPA] navigate timeout → full reload:", finalUrl);
                hardNavigate(finalUrl);
            }, this.config.spa.timeoutMs);

            this.log.debug("📤 [SPA] navigate:", finalUrl);

            const ok = this._send([
                "navigate",
                {
                    url: finalUrl,
                    ...this._buildAuthPayload(),
                },
            ]);

            // If send failed synchronously, never leave the click "dead"
            if (ok === false) {
                try {
                    if (this._spaNavTimer) clearTimeout(this._spaNavTimer);
                } catch {}
                this._spaNavTimer = null;
                this._spaNavUrl = null;

                hardNavigate(finalUrl);
            }
        }

        navigateOLD(url, opts = {}) {
            if (!url) return;
            const finalUrl = normalizeUrlForNavigate(url);

            // Track latest SPA navigation attempt (no need to pre-declare these props)
            this._spaNavUrl = finalUrl;

            // ✅ WS fallback: if not connected, do a normal navigation
            if (!this.isConnected()) {
                try {
                    window.location.href = finalUrl;
                } catch {
                    window.location.assign(finalUrl);
                }
                return;
            }

            if (opts.pushState !== false) {
                try {
                    history.pushState(null, "", finalUrl);
                } catch {}
            }

            // ✅ Watchdog: if server doesn't answer with dom:replace soon, do a full reload
            try {
                if (this._spaNavTimer) clearTimeout(this._spaNavTimer);
            } catch {}
            this._spaNavTimer = setTimeout(() => {
                // Only fall back if we are still waiting on the same URL
                if (this._spaNavUrl !== finalUrl) return;

                this.log.warn("⏳ [SPA] navigate timeout → full reload:", finalUrl);
                try {
                    window.location.href = finalUrl;
                } catch {
                    window.location.assign(finalUrl);
                }
            }, this.config.spa.timeoutMs);

            this.log.debug("📤 [SPA] navigate:", finalUrl);

            this._send([
                "navigate",
                {
                    url: finalUrl,
                    ...this._buildAuthPayload(),
                },
            ]);
        }

        emit(eventName, data) {
            // Broadcast to local channels + listener-indexed components (client-side only)
            this._processBroadcast(String(eventName), data);
        }

        on(eventName, fn) {
            const k = String(eventName);
            if (!this._bus.has(k)) this._bus.set(k, new Set());
            this._bus.get(k).add(fn);
            return () => this.off(k, fn);
        }

        off(eventName, fn) {
            const k = String(eventName);
            const set = this._bus.get(k);
            if (!set) return;
            set.delete(fn);
        }

        // -------- WebSocket plumbing --------

        connectionState() {
            return {
                state: this._connectionState,
                connected: this.isConnected(),
                queuedPackets: this._sendQueue.length,
                queuedBytes: this._sendQueueBytes,
                droppedPackets: this._droppedPackets,
                visibility: this._visibilityState,
                transport: typeof this.ws?.status === "function" ? this.ws.status() : null,
                stats: this.stats({ includeTransport: false }),
            };
        }

        stats(options = {}) {
            const includeTransport = options.includeTransport !== false;
            return {
                ...this._stats,
                uptimeMs: Date.now() - this._stats.startedAt,
                channels: this.channels.size,
                pending: this.pending.size,
                bufferedResponses: this.responseBuffer.size,
                listenerEvents: this.listenerIndex.size,
                diagnostics: this._diagnosticEvents.slice(-20),
                operations: this.operations.snapshot(),
                browser: this.Browser?.stats?.({ events: options.browserEvents === true }) || null,
                transport: includeTransport && typeof this.ws?.stats === "function" ? this.ws.stats() : null,
            };
        }

        scan(root = document) {
            this._indexComponents(root || document);
            this._bootDirectives(root || document);
            try {
                this.Browser?.ownership?.scan?.(root || document);
                this.Browser?.graph?.scan?.(root || document);
            } catch {}
            return this;
        }

        use(plugin) {
            if (!plugin) return this;
            if (this._plugins.includes(plugin)) return this;
            this._plugins.push(plugin);
            try {
                if (typeof plugin === "function") plugin(this);
                else if (plugin && typeof plugin.install === "function") plugin.install(this);
            } catch (error) {
                this._recordDiagnostic("plugin:error", { error: error?.message || String(error) });
                this.log.error("Live plugin failed:", error);
            }
            return this;
        }

        middleware(fn) {
            if (typeof fn === "function") this._actionMiddleware.push(fn);
            return this;
        }

        flushQueue() {
            this._flushQueue();
            return this;
        }

        reconnect() {
            if (this.ws && typeof this.ws.reconnect === "function") this.ws.reconnect();
            else {
                this.disconnect();
                this.connect();
            }
            return this;
        }

        setToken(token, options = {}) {
            this.config.token = token == null ? "" : String(token);
            if (this.RawNode) this.RawNode.authToken = this.config.token;
            try { this.ws?.setAuth?.(this.config.token); } catch {}
            if (options.reconnect === true) this.reconnect();
            return this;
        }

        call(componentOrSelector, action, params = [], options = {}) {
            const component = resolveComponentElement(componentOrSelector, this.CID_ATTR);
            if (!component) return false;
            return this._dispatchAction(component, null, { method: String(action || ""), params: Array.isArray(params) ? params : [params] }, {
                isInput: false,
                silent: options.silent === true,
                extraParams: [],
                operationId: options.operationId || null,
                offlinePolicy: options.offlinePolicy || null,
                idempotent: options.idempotent === true,
            });
        }

        async callHttp(componentOrSelector, action, params = [], options = {}) {
            const component = resolveComponentElement(componentOrSelector, this.CID_ATTR);
            if (!component) throw new Error("Live component element not found for callHttp().");
            const cid = this._ensureComponentId(component);
            const renderId = uid(10);
            const operationId = options.operationId || createOperationId("http-action");
            const serverData = safeJsonParse(component.getAttribute("raw-data")) || {};
            const snapshot = safeJsonParse(component.getAttribute("raw-snapshot")) || null;
            const signature = component.getAttribute("raw-signature") || null;
            const syncData = collectSyncData(component);
            const componentName = this._normalizeComponentName(component.getAttribute("raw-name") || "");
            const treePayload = this.Browser?.actionTreePayload?.(component) || Object.create(null);
            let room = component.getAttribute("raw-room");
            room = typeof room === "string" && room.trim() ? room.trim() : undefined;

            const payload = {
                protocol: this.config.protocol.version,
                protocolVersion: this.config.protocol.version,
                cid,
                componentId: cid,
                operationId,
                actionId: operationId,
                requestId: operationId,
                sequence: ++this._requestSequence,
                name: componentName,
                componentName,
                room,
                data: serverData,
                checksum: component.getAttribute("raw-checksum"),
                snapshot,
                signature,
                ...treePayload,
                rev: snapshot?.rev ?? serverData?.rev ?? null,
                baseRevision: snapshot?.rev ?? serverData?.rev ?? null,
                sync: syncData,
                action: String(action || ""),
                params: Array.isArray(params) ? params : [params],
                renderId,
                stream: options.stream !== false,
                ...this._buildAuthPayload(),
            };

            if (!this.pendingOrder.has(cid)) this.pendingOrder.set(cid, []);
            this.pendingOrder.get(cid).push(renderId);
            const timer = setTimeout(() => this._expirePending(renderId, "timeout"), this.config.actionTimeoutMs);
            this.pending.set(renderId, {
                cid,
                renderId,
                operationId,
                timer,
                startedAt: Date.now(),
                loading: options.silent !== true,
                component,
                target: null,
            });
            component.setAttribute("data-pending-id", renderId);
            if (options.silent !== true) this._setLoading(component, null, true);

            const endpoint = options.endpoint || this.config.httpActionUrl || "/__live/action";
            const useNdjson = options.stream !== false;
            const res = await fetch(endpoint, {
                method: "POST",
                credentials: "same-origin",
                headers: {
                    "Content-Type": "application/json",
                    Accept: useNdjson ? "application/x-ndjson, application/json" : "application/json",
                },
                body: JSON.stringify(payload),
                signal: options.signal || undefined,
            });

            const contentType = String(res.headers.get("content-type") || "").toLowerCase();
            if (contentType.includes("application/x-ndjson") && res.body?.getReader) {
                const reader = res.body.getReader();
                const decoder = new TextDecoder();
                let buffer = "";
                let finalResp = null;
                while (true) {
                    const { value, done } = await reader.read();
                    if (done) break;
                    buffer += decoder.decode(value, { stream: true });
                    let nl;
                    while ((nl = buffer.indexOf("\n")) !== -1) {
                        const line = buffer.slice(0, nl).trim();
                        buffer = buffer.slice(nl + 1);
                        if (!line) continue;
                        let tuple = null;
                        try { tuple = JSON.parse(line); } catch { tuple = null; }
                        if (!Array.isArray(tuple)) continue;
                        const [evt, data] = tuple;
                        if (evt === "ack") this._handleAck(data);
                        else if (evt === "live:stream") {
                            await this.Browser?.applyStreamFrame?.(data, { componentId: cid, root: component });
                            this._emitLiveState("raw:live:stream", data || {});
                        } else if (evt === "live_response") {
                            finalResp = data;
                            this._handleServerResponse(data);
                        }
                    }
                }
                const tail = (buffer + decoder.decode()).trim();
                if (tail) {
                    try {
                        const [evt, data] = JSON.parse(tail);
                        if (evt === "live:stream") {
                            await this.Browser?.applyStreamFrame?.(data, { componentId: cid, root: component });
                            this._emitLiveState("raw:live:stream", data || {});
                        } else if (evt === "live_response") {
                            finalResp = data;
                            this._handleServerResponse(data);
                        }
                    } catch {}
                }
                await (this._responseFlushes.get(cid) || Promise.resolve());
                return finalResp;
            }

            const json = await res.json();
            for (const ack of json?.acks || []) this._handleAck(ack);
            for (const streamFrame of json?.streams || []) {
                await this.Browser?.applyStreamFrame?.(streamFrame, { componentId: cid, root: component });
                this._emitLiveState("raw:live:stream", streamFrame || {});
            }
            if (json?.response) {
                this._handleServerResponse(json.response);
                await (this._responseFlushes.get(cid) || Promise.resolve());
            }
            return json?.response || json;
        }

        cancelAction(operationId) {
            const id = String(operationId || "").trim();
            if (!id) return false;
            return this._send(["live:cancel", { operationId: id }]);
        }

        actionStatus(operationId, options = {}) {
            const id = String(operationId || "").trim();
            if (!id) return false;
            return this._send(["live:action_status", {
                operationId: id,
                includeResult: options.includeResult === true,
            }]);
        }

        reconcilePending() {
            for (const operation of this.operations.pending().slice(0, 64)) {
                this.actionStatus(operation.operationId, { includeResult: true });
            }
            return this;
        }

        _packetBytes(message) {
            try {
                const raw = typeof message === "string" ? message : JSON.stringify(message);
                return new Blob([raw]).size;
            } catch {
                return 1024;
            }
        }

        _emitLiveState(name, detail = {}) {
            this._recordDiagnostic(name, detail);
            if (this.config.diagnostics?.emitPerformanceMarks && typeof performance !== "undefined" && performance.mark) {
                try { performance.mark(name); } catch {}
            }
            try {
                document.dispatchEvent(new CustomEvent(name, { detail: { ...detail, state: this.connectionState() } }));
            } catch {}
        }

        _recordDiagnostic(name, detail = {}) {
            if (!this.config.diagnostics?.enabled) return;
            const max = Math.max(10, Number(this.config.diagnostics.maxEvents || 256));
            this._diagnosticEvents.push({ t: Date.now(), name: String(name), detail: compactDiagnostic(detail) });
            while (this._diagnosticEvents.length > max) this._diagnosticEvents.shift();
        }

        _enqueue(message) {
            const cfg = this.config.queue || {};
            const maxPackets = Number.isFinite(Number(cfg.maxPackets)) ? Number(cfg.maxPackets) : 1000;
            const maxBytes = Number.isFinite(Number(cfg.maxBytes)) ? Number(cfg.maxBytes) : 2 * 1024 * 1024;
            const overflow = cfg.overflow || "drop-oldest";
            const bytes = this._packetBytes(message);

            if (maxPackets <= 0 || maxBytes <= 0 || bytes > maxBytes) return false;

            while ((this._sendQueue.length >= maxPackets || this._sendQueueBytes + bytes > maxBytes) && this._sendQueue.length) {
                if (overflow === "drop-new" || overflow === "error") {
                    this._droppedPackets++;
                    this._emitLiveState("raw:live:backpressure", { overflow, dropped: "new" });
                    return false;
                }
                const dropped = this._sendQueue.shift();
                this._sendQueueBytes -= dropped.bytes || 0;
                this._droppedPackets++;
                this._emitLiveState("raw:live:backpressure", { overflow, dropped: "oldest" });
            }

            this._sendQueue.push({ message, bytes, queuedAt: Date.now() });
            this._sendQueueBytes += bytes;
            this._emitLiveState("raw:live:queued", { bytes });
            return true;
        }

        _flushQueue() {
            if (!this.isConnected() || !this._sendQueue.length) return;
            const queue = this._sendQueue.splice(0);
            this._sendQueueBytes = 0;
            for (const entry of queue) this._send(entry.message, { bypassQueue: true });
            this._stats.queueFlushes++;
            this._emitLiveState("raw:live:queue-flushed", { count: queue.length });
        }

        _send(message, options = {}) {
            const ws = this.ws;
            if (!ws) {
                this._connectionState = "cold";
                return options.bypassQueue ? false : this._enqueue(message);
            }
            if (!this.isConnected()) {
                this._connectionState = "offline";
                if (!ws.ownsOfflineQueue && !options.bypassQueue) return this._enqueue(message);
            }

            try {
                // If message is the Live protocol tuple ["event", data], prefer event-emitter APIs
                if (Array.isArray(message) && typeof message[0] === "string") {
                    const ev = message[0];
                    const data = message[1];

                    // 1) emit(event, data)
                    if (typeof ws.emit === "function") {
                        const result = ws.emit(ev, data);
                        return result !== false;
                    }

                    // 2) send(event, data) style clients
                    if (typeof ws.send === "function" && ws.send.length >= 2) {
                        ws.send(ev, data);
                        return true;
                    }

                    // 3) rawSend(payloadString) or raw inner ws.send(payloadString)
                    const packet = JSON.stringify(message);

                    if (typeof ws.rawSend === "function") {
                        const r = ws.rawSend(packet);
                        return r !== false;
                    }

                    if (ws.ws && typeof ws.ws.send === "function") {
                        ws.ws.send(packet);
                        return true;
                    }

                    if (typeof ws.send === "function") {
                        ws.send(packet);
                        return true;
                    }

                    this.log.error("❌ ws.send failed: no send/emit/rawSend method found on WebSocketClient");
                    return false;
                }

                // Non-tuple payloads (rare in this engine) — send as string/binary
                const packet =
                    typeof message === "string" || message instanceof ArrayBuffer ? message : JSON.stringify(message);

                if (typeof ws.rawSend === "function") {
                    const r = ws.rawSend(packet);
                    return r !== false;
                }

                if (ws.ws && typeof ws.ws.send === "function") {
                    ws.ws.send(packet);
                    return true;
                }

                if (typeof ws.send === "function") {
                    ws.send(packet);
                    return true;
                }

                this.log.error("❌ ws.send failed: no send/rawSend method found on WebSocketClient");
                return false;
            } catch (e) {
                this.log.error("❌ ws.send failed:", e);
                return false;
            }
        }

        _onOpen() {
            this._connectionState = "hot";
            this.log.info("✅ Live Connected");

            // Re-join all channels
            for (const name of this.channels.keys()) {
                this._send(["join", name], { bypassQueue: true });
            }

            if (!this.ws?.ownsOfflineQueue) this._flushQueue();

            // The canonical transport owns the sole heartbeat timer.
            if (!this.ws?.ownsHeartbeat) this._startHeartbeat();

            this._dispatch("connected");
            document.dispatchEvent(new CustomEvent("raw:connected"));
            this._emitLiveState("raw:live:connected");
            this._emitLiveState("raw:live:recovered");
        }

        _onClose() {
            this._connectionState = "offline";
            this.log.warn("❌ Live Disconnected (auto-reconnect enabled)");

            // Heartbeat (optional)
            this._stopHeartbeat();

            this._dispatch("disconnected");
            document.dispatchEvent(new CustomEvent("raw:disconnected"));
            this._emitLiveState("raw:live:disconnected");
            this._emitLiveState("raw:live:offline");
        }

        _onError(err) {
            this._stats.errors++;
            this._recordDiagnostic("socket:error", { error: err?.message || String(err) });
            this.log.error("❌ Live Socket Error:", err);
            this._dispatch("error", err);
        }
        _startHeartbeat() {
            const hb = this.config.heartbeat;
            if (!hb || hb.enabled !== true) return;

            this._stopHeartbeat();

            const intervalMs = Math.max(5000, Number(hb.intervalMs || 25000));
            const timeoutMs = Math.max(intervalMs * 2, Number(hb.timeoutMs || 75000));

            // "last pong" starts now; if server never responds, timeout will fire
            this._lastPongAt = Date.now();

            this._heartbeatTimer = setInterval(() => {
                if (!this.isConnected()) return;

                const now = Date.now();

                // If we haven't seen a pong in too long, force-close to let reconnect take over
                if (timeoutMs && this._lastPongAt && now - this._lastPongAt > timeoutMs) {
                    this.log.warn("💓 Heartbeat timeout; closing socket to trigger reconnect");

                    try {
                        // IMPORTANT: close the *inner* WebSocket so rawFetch WebSocketClient will reconnect
                        if (this.ws && this.ws.ws && typeof this.ws.ws.close === "function") {
                            this.ws.ws.close();
                        } else if (this.ws && typeof this.ws.disconnect === "function") {
                            this.ws.disconnect();
                        } else if (this.ws && typeof this.ws.close === "function") {
                            // fallback (may disable reconnect for some clients)
                            this.ws.close();
                        }
                    } catch (_) {}

                    return;
                }

                // Send app-level ping
                this._send(["ping", { t: now }]);
            }, intervalMs);
        }

        _stopHeartbeat() {
            if (this._heartbeatTimer) {
                clearInterval(this._heartbeatTimer);
                this._heartbeatTimer = null;
            }
        }

        _onMessage(packet) {
            this._lastServerSeenAt = Date.now();
            // Supports:
            // - legacy array: [eventName, data]
            // - modern object: { t:'e', n:'name', d:data }
            const normalized = normalizeIncomingPacket(packet);
            if (!normalized) return;

            const { name, data } = normalized;

            // protocol negotiation / resume diagnostics
            if (name === "live:hello_ack" || name === "live:resume_result" || name === "live:action_status") {
                if ((name === "live:hello_ack" || name === "live:resume_result") && !data?.recovered) {
                    this.Browser?.patches?.resetSequences?.();
                }
                this._reconcileOperationStatuses(data || {}, name);
                this._emitLiveState(`raw:${name.replace(/:/g, "-")}`, data || {});
                return;
            }

            if (name === "live:stream" || name === "stream") {
                void this.Browser?.applyStreamFrame?.(data || {});
                this._emitLiveState("raw:live:stream", data || {});
                return;
            }

            // system events
            if (name === "live_response") {
                this._stats.responsesReceived++;
                this._handleServerResponse(data);
                return;
            }
            if (name === "pong") {
                this._lastPongAt = Date.now();
                return;
            }

            if (name === "ack") {
                this._handleAck(data);
                return;
            }

            // ignore server relay echo (optional)
            if (name === "channel:emit") return;

            this._processBroadcast(name, data);
        }

        _reconcileOperationStatuses(payload, source) {
            const operations = Array.isArray(payload?.operations)
                ? payload.operations
                : payload?.operation
                  ? [payload.operation]
                  : [];

            for (const operation of operations) {
                if (!operation?.operationId || !operation?.state) continue;
                const local = this.operations.get(operation.operationId);
                this.operations.transition(operation.operationId, operation.state, operation);

                if (operation.result && typeof operation.result === "object") {
                    this._handleServerResponse({
                        ...operation.result,
                        operationId: operation.operationId,
                        actionId: operation.operationId,
                    });
                    continue;
                }

                if (local && operation.state === LIVE_CLIENT_DELIVERY_STATE.ACKNOWLEDGED) {
                    this._emitLiveState("raw:live:rehydrate-required", {
                        reason: "acknowledged-result-not-replayed",
                        operationId: operation.operationId,
                        source,
                    });
                }
            }

            if (payload?.rehydrate === true) {
                this._emitLiveState("raw:live:rehydrate-required", {
                    reason: payload.reason || "resume-unavailable",
                    source,
                });
            }
        }

        // -------- Broadcast delivery --------

        _processBroadcast(eventName, payload) {
            const name = String(eventName);
            this._stats.broadcastsReceived++;

            // typing indicator special case
            if (name === "component.typing") {
                this._handleTypingIndicator(payload);
                return;
            }

            // notifications special case
            if (name === "notification") {
                this._handleNotification(payload);
                // allow continuing so components/channels can also react
            }

            this.log.debug(`📡 Broadcast: "${name}"`, payload);

            // Special broadcast: server-sent DOM update (html+data+checksum)
            if (name === "live:update") {
                this._applyBroadcastUpdate(payload);
                return;
            }

            if (name === "live:stream") {
                void this.Browser?.applyStreamFrame?.(payload || {});
                this._emitLiveState("raw:live:stream", payload || {});
                return;
            }

            // Channel listeners (room-isolated when envelope specifies room)
            const targetRoom = payload && typeof payload === "object" && typeof payload.room === "string" && payload.room.trim()
                ? payload.room.trim()
                : null;
            for (const ch of this.channels.values()) {
                if (targetRoom && ch.name !== targetRoom) continue;
                ch._emit(name, payload);
            }

            // Component listeners (indexed, no full DOM scan)
            this._emitToIndexedComponents(name, payload);

            this._dispatch("broadcast", { name, payload });
        }

        _emitToIndexedComponents(eventName, payload) {
            const set = this.listenerIndex.get(eventName);
            const star = this.listenerIndex.get("*");
            if (!set && !star) return;

            const runSet = (s) => {
                if (!s) return;
                for (const component of Array.from(s)) {
                    // garbage collect disconnected nodes
                    if (!component || !component.isConnected) {
                        s.delete(component);
                        continue;
                    }
                    if (component.closest("[raw-ignore]")) continue;

                    const listeners = this.componentListeners.get(component);
                    if (!listeners) continue;

                    const actionExpr = listeners[eventName] || listeners["*"];
                    if (!actionExpr) continue;

                    this.log.debug(
                        `   ↳ listener "${eventName}" -> ${actionExpr} on ${component.getAttribute("raw-name")}`
                    );

                    // Pass payload to the server method as an extra param (back-compat behavior)
                    this._dispatchAction(component, null, actionExpr, {
                        isInput: false,
                        silent: true,
                        extraParams: [payload],
                    });
                }
            };

            runSet(set);
            runSet(star);
        }

        _applyBroadcastUpdate(envelope) {
            // Server may send either:
            // 1) {room,event,data:{name,html,data,checksum}}
            // 2) {name,html,data,checksum}
            const upd =
                envelope && typeof envelope === "object" && envelope.event === "live:update" && envelope.data
                    ? envelope.data
                    : envelope;

            if (!upd || typeof upd !== "object") return;

            const name = typeof upd.name === "string" ? upd.name : "";
            if (!name) return;

            const html = upd.html;
            const hasHtml = typeof html === "string" && Boolean(html.trim());

            const data = upd.data && typeof upd.data === "object" ? upd.data : null;
            const checksum = upd.checksum;

            //const selector = `[raw-live][raw-name="${cssEscape(name)}"]`;
            const room = typeof upd.room === "string" && upd.room.trim() ? upd.room.trim() : null;

            const selector = room
                ? `[raw-live][raw-name="${cssEscape(name)}"][raw-room="${cssEscape(room)}"]`
                : `[raw-live][raw-name="${cssEscape(name)}"]`;

            const nodes = Array.from(document.querySelectorAll(selector));
            if (!nodes.length) return;

            for (const node of nodes) {
                const cid = node.getAttribute(this.CID_ATTR) || this._ensureComponentId(node);
                if (upd.originCid && cid === upd.originCid) continue;
                if (node.hasAttribute("data-rn-tree-id") || node.hasAttribute("raw-signature")) {
                    this._dispatchAction(node, null, { method: "live$refresh", params: [] }, {
                        isInput: false,
                        silent: true,
                        extraParams: [],
                    });
                    continue;
                }
                if (!hasHtml) continue;
                const resp = {
                    html,
                    data,
                    checksum,
                    snapshot: upd.snapshot ?? null,
                    signature: upd.signature ?? null,
                    revision: upd.revision ?? data?.rev ?? null,
                };
                if (this.Browser?.applyComponentResponse) {
                    void (async () => {
                        try {
                            document.dispatchEvent(new CustomEvent("raw:before-update", { detail: { component: node, response: resp, cid } }));
                            this._deindexComponent(node);
                            const updated = await this.Browser.applyComponentResponse(node, resp, cid) || node;
                            this._indexComponents(updated);
                            this._bootDirectives(updated);
                            this._stats.componentUpdates++;
                            document.dispatchEvent(new CustomEvent("raw:updated", { detail: { component: updated } }));
                            document.dispatchEvent(new CustomEvent("raw:after-update", { detail: { component: updated, response: resp, cid } }));
                        } catch {
                            this._applyComponentUpdate(node, resp, cid);
                        }
                    })();
                } else {
                    this._applyComponentUpdate(node, resp, cid);
                }
            }
        }

        _handleTypingIndicator(data) {
            const feedback = document.getElementById("global-typing-indicator");
            if (!feedback || !data) return;

            const componentName = data.component ? String(data.component) : "";
            if (!componentName) return;

            feedback.textContent = `Someone is typing in ${componentName}...`;
            feedback.style.opacity = "1";

            clearTimeout(window._typingClearTimer);
            window._typingClearTimer = setTimeout(() => {
                feedback.style.opacity = "0";
            }, 2000);
        }

        _handleNotification(payload) {
            if (!this.config.notifications.enabled) return;

            try {
                const title = payload?.title ? String(payload.title) : "Notification";
                const body = payload?.body ? String(payload.body) : "";
                const icon = payload?.icon ? String(payload.icon) : "/favicon.ico";

                if ("Notification" in window && Notification.permission === "granted") {
                    new Notification(title, { body, icon });
                    return;
                }

                // fallback
                if (this.config.notifications.fallback === "alert") {
                    alert(`${payload?.icon || "📢"} ${title}\n${body}`);
                } else if (this.config.notifications.fallback === "console") {
                    console.log("🔔 Notification:", { title, body });
                }
            } catch (e) {
                this.log.error("notification handler failed:", e);
            }
        }

        // -------- DOM event delegation --------

        _onDocumentClick(e) {
            // Respect raw-ignore containers
            const rawTarget = e.target;
            if (!rawTarget || (rawTarget.closest && rawTarget.closest("[raw-ignore]"))) return;

            // 1) SPA Interceptor (capture-phase)
            // 1) SPA Interceptor (capture-phase)
            if (this._ownsSpaNavigation()) {
                const link = rawTarget.closest && rawTarget.closest(this.config.spa.selector);
                if (link && this._shouldInterceptLink(e, link)) {
                    // ✅ WS fallback: if the socket isn't connected, do NOT intercept.
                    // Let the browser do a normal full navigation.
                    if (!this.isConnected()) return;

                    e.preventDefault();
                    e.stopPropagation();

                    const href = link.getAttribute("href") || link.href;
                    if (href) this.navigate(href, { pushState: true });
                    return;
                }
            }

            // 2) rn:click / rn-click / raw-click
            let clickable =
                (rawTarget.closest && rawTarget.closest("[rn\\:click], [rn-click], [raw-click]")) ||
                (rawTarget && rawTarget.hasAttribute &&
                    (rawTarget.hasAttribute("rn:click") || rawTarget.hasAttribute("rn-click") || rawTarget.hasAttribute("raw-click"))
                    ? rawTarget
                    : null);

            // Forms are intentionally excluded from click delegation. A click on
            // an input, label, textarea, select, or submit button must not invoke
            // the form action directly. The browser's canonical `submit` event
            // is handled exactly once by _onDocumentSubmit().

            if (!clickable) return;
            if (clickable.hasAttribute("disabled")) return;

            // Lock to prevent accidental double-fires
            const now = Date.now();
            const last = this._clickLocks.get(clickable) || 0;
            if (now - last < this.config.clickLockMs) {
                e.preventDefault();
                e.stopPropagation();
                return;
            }
            this._clickLocks.set(clickable, now);

            const expr = getFirstAttribute(clickable, ["rn:click", "rn-click", "raw-click", "rn:submit", "rn-submit", "raw-submit"]);
            if (!expr) return;

            const parsed = parseActionExpression(expr);
            if (!parsed) return;

            // Apply modifier semantics
            const mods = parsed.modifiers;

            if (mods.self && e.target !== clickable) return;

            const shouldPrevent = mods.prevent || defaultPreventForElement(clickable);
            if (shouldPrevent) e.preventDefault();
            if (mods.stop) e.stopPropagation();

            if (mods.once) {
                if (this._onceLocks.has(clickable)) return;
                this._onceLocks.add(clickable);
            }

            const component = clickable.closest && clickable.closest("[raw-live]");
            if (!component) return;

            const fire = () => {
                this._dispatchAction(
                    component,
                    clickable,
                    { method: parsed.method, params: parsed.params },
                    {
                        isInput: false,
                        silent: false,
                        extraParams: [],
                    }
                );
            };

            // debounce/throttle modifiers
            if (Number.isFinite(mods.debounceMs) && mods.debounceMs > 0) {
                clearTimeout(this._debouncers.get(clickable));
                const t = setTimeout(fire, mods.debounceMs);
                this._debouncers.set(clickable, t);
                return;
            }

            if (Number.isFinite(mods.throttleMs) && mods.throttleMs > 0) {
                const prev = this._throttles.get(clickable) || 0;
                if (now - prev < mods.throttleMs) return;
                this._throttles.set(clickable, now);
            }

            fire();
        }

        _onDocumentSubmit(e) {
            const form = e.target && e.target.closest && e.target.closest("form[rn\\:submit], form[rn-submit], form[raw-submit]");
            if (!form || form.closest("[raw-ignore]")) return;

            const expr = getFirstAttribute(form, ["rn:submit", "rn-submit", "raw-submit"]);
            if (!expr) return;

            const parsed = parseActionExpression(expr);
            if (!parsed) return;

            const mods = parsed.modifiers || {};
            // A Live form owns submission once it declares rn-submit. Native
            // navigation would race the realtime action and can tear down the
            // component before its acknowledgement or response arrives.
            e.preventDefault();
            if (mods.stop) e.stopPropagation();

            const component = form.closest && form.closest("[raw-live]");
            if (!component) return;

            this._dispatchAction(component, form, { method: parsed.method, params: parsed.params }, {
                isInput: false,
                silent: false,
                extraParams: [],
            });
        }

        _shouldInterceptLink(e, link) {
            // Only left click, no modifier keys
            if (e.defaultPrevented) return false;
            if (e.button !== 0) return false;
            if (e.metaKey || e.ctrlKey || e.shiftKey || e.altKey) return false;

            // Respect explicit opt-out
            if (link.hasAttribute("download")) return false;
            const target = link.getAttribute("target");
            if (target && target !== "_self") return false;

            const href = link.getAttribute("href") || "";
            if (!href || href.startsWith("#")) return false;

            // same-origin only (Origin API when available, URL fallback rejecting opaque "null" origins)
            try {
                const resolvedHref = new URL(link.href, window.location.href);
                if ("Origin" in globalThis && typeof globalThis.Origin?.from === "function") {
                    if (!globalThis.Origin.from(resolvedHref).isSameOrigin(globalThis.Origin.from(window.location.href))) {
                        return false;
                    }
                } else {
                    const from = new URL(window.location.href);
                    if (resolvedHref.origin === "null" || from.origin === "null" || resolvedHref.origin !== from.origin) {
                        return false;
                    }
                }
            } catch {
                // If URL parsing fails, be conservative
                return false;
            }

            return true;
        }

        _onDocumentInput(e) {
            if (e && (e.isComposing || e.keyCode === 229)) return;
            const target = e.target;
            if (!target || !target.closest) return;

            // Respect raw-ignore containers
            if (target.closest("[raw-ignore]")) return;

            const component = target.closest("[raw-live]");
            if (!component) return;

            // typing signal (throttled)
            if (this.config.typing.enabled) {
                this._scheduleTypingSignal(component, target);
            }

            // auto sync (skip lazy/defer)
            if (hasAnyAttribute(target, ["rn:model.lazy", "rn-model.lazy", "rn:model.defer", "rn-model.defer"])) return;

            const prop = getModelProp(target);
            if (!prop) return;

            const value = readInputValue(target);

            // Debounce sync per component
            clearTimeout(component._rnSyncTimer);
            component._rnSyncTimer = setTimeout(() => {
                this._dispatchAction(
                    component,
                    target,
                    { method: "syncInput", params: [prop, value] },
                    {
                        isInput: true,
                        silent: true,
                        extraParams: [],
                    }
                );
            }, 300);
        }

        _onDocumentChange(e) {
            const target = e.target;
            if (!target || !target.closest) return;

            // Respect raw-ignore containers
            if (target.closest("[raw-ignore]")) return;

            const component = target.closest("[raw-live]");
            if (!component) return;

            // lazy sync
            if (!hasAnyAttribute(target, ["rn:model.lazy", "rn-model.lazy"])) return;

            const prop = getFirstAttribute(target, ["rn:model.lazy", "rn-model.lazy"]);
            if (!prop) return;

            const value = readInputValue(target);

            this._dispatchAction(
                component,
                target,
                { method: "syncInput", params: [prop, value] },
                {
                    isInput: true,
                    silent: true,
                    extraParams: [],
                }
            );
        }

        _onDocumentKeydown(e) {
            if (!e || e.isComposing || e.keyCode === 229) return;
            const target = e.target;
            if (!target || !target.closest || target.closest("[raw-ignore]")) return;
            const component = target.closest("[raw-live]");
            if (!component) return;

            const keyLower = String(e.key || "").toLowerCase();
            const keySlug = keyLower === " " ? "space" : keyLower === "escape" ? "esc" : keyLower;
            const candidates = [
                `rn:keydown.${keySlug}`,
                `rn-keydown.${keySlug}`,
                `raw-keydown.${keySlug}`,
                ...(keySlug === "esc" ? ["rn:keydown.escape", "rn-keydown.escape", "raw-keydown.escape"] : []),
                "rn:keydown",
                "rn-keydown",
                "raw-keydown",
            ];
            const expr = getFirstAttribute(target, candidates);
            if (!expr) return;
            const parsed = parseActionExpression(expr);
            if (!parsed) return;
            const mods = parsed.modifiers || {};
            if (mods.prevent) e.preventDefault();
            if (mods.stop) e.stopPropagation();
            this._dispatchAction(component, target, { method: parsed.method, params: parsed.params }, {
                isInput: false,
                silent: false,
                extraParams: [],
            });
        }

        _scheduleTypingSignal(component, target) {
            const cid = this._ensureComponentId(component);

            const now = Date.now();
            const last = this._typingLastSent.get(cid) || 0;
            if (now - last < this.config.typing.cooldownMs) return;

            clearTimeout(this._typingTimer);

            this._typingTimer = setTimeout(() => {
                this._typingLastSent.set(cid, Date.now());

                const compName = component.getAttribute("raw-name") || "";
                const field = target.getAttribute("name") || getModelProp(target) || "";

                this._send([
                    "dispatch_signal",
                    {
                        room: this.config.typing.room,
                        event: "component.typing",
                        data: { component: compName, field },
                    },
                ]);
            }, this.config.typing.debounceMs);
        }

        // -------- Action dispatch + payload building --------

        _dispatchAction(component, target, actionExprOrParsed, opts) {
            const isInput = !!opts?.isInput;
            const silent = !!opts?.silent;
            const extraParams = Array.isArray(opts?.extraParams) ? opts.extraParams : [];

            const parsed =
                typeof actionExprOrParsed === "string" ? parseActionExpression(actionExprOrParsed) : actionExprOrParsed;

            if (!parsed) return;

            const method = parsed.method || parsed?.method;
            let params = Array.isArray(parsed.params) ? parsed.params : [];

            if (!method) return;

            const ctx = { engine: this, component, target, method, params, isInput, silent, extraParams };
            for (const mw of this._actionMiddleware) {
                try {
                    const next = mw(ctx);
                    if (next === false) return;
                    if (next && Array.isArray(next.params)) params = next.params;
                } catch (error) {
                    this._stats.errors++;
                    this.log.error("Live action middleware failed:", error);
                    return;
                }
            }

            const cid = this._ensureComponentId(component);
            const renderId = uid(10);

            // Gather server state snapshot from DOM.
            // v2 signed snapshots are preferred; raw-data/raw-checksum stays as legacy fallback.
            const serverData = safeJsonParse(component.getAttribute("raw-data")) || {};
            const snapshot = safeJsonParse(component.getAttribute("raw-snapshot")) || null;
            const signature = component.getAttribute("raw-signature") || null;
            const syncData = collectSyncData(component);

            const componentName = this._normalizeComponentName(component.getAttribute("raw-name") || "");

            // v5 server component trees remain stateless across requests by
            // carrying the signed descendant projections owned by this node.
            // Flat/v1/v2 components return an empty object and preserve the
            // historical packet shape.
            let treePayload = Object.create(null);
            try {
                treePayload = this.Browser?.actionTreePayload?.(component) || Object.create(null);
            } catch (error) {
                this._stats.errors++;
                this._recordDiagnostic("tree:snapshot:error", {
                    componentId: cid,
                    error: error?.message || String(error),
                    code: error?.code || "LIVE_TREE_SNAPSHOT_COLLECTION_FAILED",
                });
                this.log.error("Live descendant snapshot collection failed:", error);
                this._emitLiveState("raw:live:tree-error", {
                    componentId: cid,
                    code: error?.code || "LIVE_TREE_SNAPSHOT_COLLECTION_FAILED",
                    error: error?.message || String(error),
                });
                return { admitted: false, componentId: cid, action: method, error };
            }

            //const room = component.getAttribute("raw-room") || undefined;

            // Room (optional)
            let room = component.getAttribute("raw-room");
            room = typeof room === "string" && room.trim() ? room.trim() : undefined;

            const operationId = opts?.operationId || createOperationId("action");
            const actionId = operationId;
            const sequence = ++this._requestSequence;
            this.operations.admit({
                operationId,
                componentId: cid,
                componentName,
                action: method,
                renderId,
                sequence,
                retryPolicy: "status-before-retry",
                safeOffline: opts?.idempotent === true && !!opts?.offlinePolicy,
                offlinePolicy: opts?.offlinePolicy || "reject",
            });

            const payload = {
                protocol: this.config.protocol.version,
                protocolVersion: this.config.protocol.version,
                cid,
                componentId: cid,
                operationId,
                actionId,
                requestId: operationId,
                sequence,
                name: componentName,
                componentName,

                // ✅ send room to server (for persistScope="room" + room broadcasts)
                room,

                data: serverData,
                checksum: component.getAttribute("raw-checksum"),
                snapshot,
                signature,
                ...treePayload,
                rev: snapshot?.rev ?? serverData?.rev ?? null,
                baseRevision: snapshot?.rev ?? serverData?.rev ?? null,
                sync: syncData,

                // ✅ correct action variable in this file is `method`
                action: method,

                // ✅ keep existing params + extraParams behavior
                params: params.concat(extraParams),

                renderId,
                ...this._buildAuthPayload(),
            };

            // Track ordering per component (supports multiple inflight safely)
            if (!this.pendingOrder.has(cid)) this.pendingOrder.set(cid, []);
            this.pendingOrder.get(cid).push(renderId);

            const timer = setTimeout(() => {
                this._expirePending(renderId, "timeout");
            }, this.config.actionTimeoutMs);

            this.pending.set(renderId, {
                cid,
                renderId,
                operationId,
                timer,
                startedAt: Date.now(),
                loading: !isInput && !silent,

                // Keep the exact DOM ownership that entered loading state.
                // Timeout/ACK cleanup must not depend on rediscovering a target
                // after a morph, SDSPA swap, or selector change.
                component,
                target,
            });

            // Set dataset for back-compat lookup
            component.setAttribute("data-pending-id", renderId);

            // Loading UX
            if (!isInput && !silent) {
                this._setLoading(component, target, true);
            }

            this._stats.actionsSent++;
            const connected = this.isConnected();
            this.operations.transition(operationId, connected ? LIVE_CLIENT_DELIVERY_STATE.SENT : LIVE_CLIENT_DELIVERY_STATE.QUEUED);
            this._emitLiveState("raw:live:action", { cid, action: method, renderId, operationId });
            const admitted = this._send(["live_action", payload]);
            const transportState = this.ws?.lastDeliveryState;
            if (admitted) {
                this.operations.transition(
                    operationId,
                    transportState === "queued" ? LIVE_CLIENT_DELIVERY_STATE.QUEUED : LIVE_CLIENT_DELIVERY_STATE.WRITTEN,
                );
            } else {
                this.operations.transition(operationId, connected ? LIVE_CLIENT_DELIVERY_STATE.OUTCOME_UNKNOWN : LIVE_CLIENT_DELIVERY_STATE.NOT_ADMITTED, {
                    error: { code: "LIVE_SEND_REJECTED", message: "The transport did not admit the action." },
                });
            }

            return { operationId, renderId, componentId: cid, action: method, admitted, connected };
        }

        _expirePending(renderId, reason) {
            const p = this.pending.get(renderId);
            if (!p) return;

            clearTimeout(p.timer);
            this.pending.delete(renderId);
            this.responseBuffer.delete(renderId);

            // Remove from ordering queue
            const order = this.pendingOrder.get(p.cid);
            if (order) {
                const idx = order.indexOf(renderId);
                if (idx !== -1) order.splice(idx, 1);
                if (!order.length) this.pendingOrder.delete(p.cid);
            }

            // Release exactly the component/target pair that acquired loading.
            // A terminal ACK may already have released it, so never decrement a
            // second time when p.loading is false.
            const component = this._resolvePendingComponent(p);
            if (p.loading) {
                if (component) this._setLoading(component, p.target || null, false);
                else this._releaseLoadingTarget(p.target || null);
                p.loading = false;
            }

            if (p.operationId) this.operations.timeout(p.operationId);
            this.log.warn("⏱️ Pending action expired:", { renderId, operationId: p.operationId, reason });
        }

        _resolvePendingComponent(pending) {
            const retained = pending?.component;
            if (retained && retained.isConnected !== false) return retained;
            try {
                return document.querySelector(`[${this.CID_ATTR}="${cssEscape(pending?.cid)}"]`);
            } catch {
                return retained || null;
            }
        }

        _releaseLoadingTarget(target) {
            if (!target || typeof target.removeAttribute !== "function") return;
            try {
                target.classList?.remove?.(this.config.loading.className || "rn-loading");
                target.removeAttribute("aria-disabled");
                // Cleanup is ownership-based, so it remains safe even if the
                // loading configuration changed while the action was pending.
                setLiveTargetDisabled(target, false);
            } catch {}
        }

        _setLoading(component, target, on) {
            const cid = this._ensureComponentId(component);

            const current = this.loadingCount.get(cid) || 0;
            const next = on ? current + 1 : Math.max(0, current - 1);
            this.loadingCount.set(cid, next);

            const isLoading = next > 0;
            const crossedBoundary = (on && current === 0) || (!on && next === 0);
            if (crossedBoundary) applyLoadingDirectives(component, isLoading, this.config.loading);

            // Only toggle DOM when we cross 0<->1 boundary
            if (on && current === 0) {
                component.style.opacity = "0.6";
                component.style.pointerEvents = "none";
            }

            if (on && target) {
                target.classList.add(this.config.loading.className || "rn-loading");
                if (this.config.loading.disableTargets) setLiveTargetDisabled(target, true);
                if (typeof target.setAttribute === "function") target.setAttribute("aria-disabled", "true");
            }

            if (!on && target) this._releaseLoadingTarget(target);

            if (!on && next === 0) {
                this.loadingCount.delete(cid);
                component.style.opacity = "1";
                component.style.pointerEvents = "auto";
                component.removeAttribute("data-pending-id");

                // Cleanup any stale loading markers. Only controls claimed
                // by RawNode Live are re-enabled; application-disabled controls
                // remain untouched.
                clearLiveAutoDisabledTargets(component);
                try {
                    const className = this.config.loading.className || "rn-loading";
                    component.querySelectorAll("." + cssEscape(className)).forEach((btn) => {
                        btn.classList.remove(className);
                        btn.removeAttribute("aria-disabled");
                    });
                } catch {}
            }
        }

        _buildAuthPayload() {
            // NOTE: keeping your existing cookie behavior by default for server validation:
            // Your server can (and should) ignore it when not needed.
            const mode = this.config.authMode;

            if (mode === "none") return {};

            const out = {};

            if ((mode === "cookie" || mode === "both") && this.config.security?.includeCookiePayload === true) {
                // Legacy-only opt-in. Normal cookies remain browser-managed and
                // are supplied by the WebSocket handshake, not copied into packets.
                out.cookie = document.cookie;
            }

            if (mode === "token" || mode === "both") {
                if (this.config.token) out.token = this.config.token;
            }

            return out;
        }

        _normalizeComponentName(name) {
            let n = String(name || "");

            // If something stripped slashes and produced "AppHttpLiveCounter", recover alias.
            if (!n.includes("\\") && n.startsWith("AppHttpLive")) {
                n = n.slice("AppHttpLive".length);
            }

            return n;
        }

        _ensureComponentId(component) {
            let cid = component.getAttribute(this.CID_ATTR);
            if (cid) return cid;

            cid = uid(12);
            component.setAttribute(this.CID_ATTR, cid);
            return cid;
        }

        // -------- Server response handling --------

        _handleServerResponse(response) {
            if (!response) return;

            this.log.debug("⚡ live_response:", response);
            if (response.operationId || response.actionId) this.operations.complete(response);
            this._emitLiveState("raw:live:response", response);
            if (response.validationErrors || response.formErrors) {
                this._emitLiveState("raw:live:form-errors", {
                    cid: response.componentId || null,
                    componentId: response.componentId || null,
                    errors: response.validationErrors || {},
                    formErrors: response.formErrors || {},
                });
            }

            // 1) process engine-owned server events first (SPA / title / etc).
            // Browser-control-plane events are processed after the DOM commit so
            // commands, streams, optimistic state and child patches observe the
            // canonical post-render tree exactly once.
            this._processServerEvents(response);

            // 2) If response is not tied to a render, process it immediately.
            const renderId = response.renderId;
            if (!renderId) {
                try { void this.Browser?.processResponse?.(response); } catch {}
                return;
            }

            const pending = this.pending.get(renderId);

            // Fallback: if not tracked, try old behavior (attribute lookup)
            if (!pending) {
                const el = document.querySelector(`[data-pending-id="${cssEscape(renderId)}"]`);
                if (!el) {
                    try { void this.Browser?.processResponse?.(response); } catch {}
                    return;
                }
                const cid = el.getAttribute(this.CID_ATTR) || this._ensureComponentId(el);
                if (this.Browser?.applyComponentResponse && typeof response.html === "string") {
                    void this.Browser.applyComponentResponse(el, response, cid).catch((error) => {
                        this._stats.errors++;
                        this.log.warn("v5 fallback patch pipeline failed; using compatibility patch:", error);
                        this._applyComponentUpdate(el, response, cid);
                        try { void this.Browser?.processResponse?.(response, { componentId: cid, root: el }); } catch {}
                    });
                } else {
                    this._applyComponentUpdate(el, response, cid);
                    try { void this.Browser?.processResponse?.(response, { componentId: cid, root: el }); } catch {}
                }
                return;
            }

            this.responseBuffer.set(renderId, response);

            // Apply responses in the exact order actions were sent for that component
            this._scheduleOrderedResponseFlush(pending.cid);
        }

        _scheduleOrderedResponseFlush(cid) {
            if (this._responseFlushes.has(cid)) return this._responseFlushes.get(cid);
            const work = this._flushOrderedResponses(cid).finally(() => this._responseFlushes.delete(cid));
            this._responseFlushes.set(cid, work);
            return work;
        }

        async _flushOrderedResponses(cid) {
            const order = this.pendingOrder.get(cid);
            if (!order || !order.length) return;

            while (order.length) {
                const head = order[0];
                const resp = this.responseBuffer.get(head);
                if (!resp) break;

                this.responseBuffer.delete(head);
                order.shift();

                const p = this.pending.get(head);
                if (p) {
                    clearTimeout(p.timer);
                    this.pending.delete(head);
                }

                const component = document.querySelector(`[${this.CID_ATTR}="${cssEscape(cid)}"]`);
                if (!component) {
                    if (p?.loading) this._releaseLoadingTarget(p.target || null);
                    this.loadingCount.delete(cid);
                    try { await this.Browser?.processResponse?.(resp, { componentId: cid, root: null }); } catch {}
                    continue;
                }

                let updatedComponent = component;
                let browserProcessed = false;
                if (this.Browser?.applyComponentResponse && typeof resp.html === "string") {
                    try {
                        document.dispatchEvent(new CustomEvent("raw:before-update", { detail: { component, response: resp, cid } }));
                        this._deindexComponent(component);
                        updatedComponent = await this.Browser.applyComponentResponse(component, resp, cid) || component;
                        browserProcessed = true;
                        this._indexComponents(updatedComponent);
                        this._bootDirectives(updatedComponent);
                        this._stats.componentUpdates++;
                        document.dispatchEvent(new CustomEvent("raw:updated", { detail: { component: updatedComponent } }));
                        document.dispatchEvent(new CustomEvent("raw:after-update", { detail: { component: updatedComponent, response: resp, cid } }));
                    } catch (error) {
                        this._stats.errors++;
                        this.log.warn("v5 patch pipeline failed; using compatibility patch:", error);
                        updatedComponent = this._applyComponentUpdate(component, resp, cid) || component;
                    }
                } else {
                    updatedComponent = this._applyComponentUpdate(component, resp, cid) || component;
                }
                if (!browserProcessed) {
                    try { await this.Browser?.processResponse?.(resp, { componentId: cid, root: updatedComponent }); } catch {}
                }

                // Turn off loading for this action (if it enabled loading).
                // The target may belong to the pre-morph tree; releasing it is
                // still required because Live added its disabled marker there.
                if (p && p.loading) {
                    this._setLoading(updatedComponent, p.target || null, false);
                    p.loading = false;
                }
            }

            if (!order.length) this.pendingOrder.delete(cid);
        }

        _handleAck(payload) {
            if (!payload) return;
            this.operations.reconcileAck(payload);
            this._emitLiveState("raw:live:ack", payload);

            if (payload.error) this.log.error("Server Error:", payload.error);
            const renderId = payload.renderId || findRenderIdByOperation(this.pending, payload.operationId || payload.actionId);
            if (!renderId) return;

            // A queued acknowledgement is not completion. Loading remains until
            // accepted/rejected/response so the UI reflects honest delivery state.
            if (payload.status === "queued") return;
            const p = this.pending.get(renderId);
            if (!p) return;

            const component = this._resolvePendingComponent(p);
            if (p.loading) {
                if (component) this._setLoading(component, p.target || null, false);
                else this._releaseLoadingTarget(p.target || null);
                p.loading = false;
                this.pending.set(renderId, p);
            }
        }

        _processServerEvents(response) {
            const events = response.events;
            if (!Array.isArray(events)) return;

            for (const evt of events) {
                if (!evt || typeof evt !== "object") continue;

                // if (evt.event === "dom:replace") {
                //     const serverTargetSel = evt?.data?.target;
                //     const html = evt?.data?.html;

                //     if (!serverTargetSel || typeof html !== "string") continue;
                if (evt.event === "dom:replace") {
                    const serverTargetSel = evt?.data?.target;
                    const html = evt?.data?.html;

                    // Optional extra regions to patch (sidebar/nav/meta)
                    const regions = Array.isArray(evt?.data?.regions) ? evt.data.regions : [];

                    if (!serverTargetSel || typeof html !== "string") continue;

                    // ✅ cancel SPA watchdog as soon as we got a dom:replace response
                    const fallbackUrl = this._spaNavUrl;
                    this._spaNavUrl = null;

                    try {
                        if (this._spaNavTimer) clearTimeout(this._spaNavTimer);
                    } catch {}
                    this._spaNavTimer = null;

                    // // 0) Head (safe: only tags explicitly marked data-rn-head)
                    // applySpaHead(html);

                    // // 1) Assets (load-once external CSS/JS)
                    // hydrateFragmentAssets(html);
                     // 0) Head (safe: only tags explicitly marked data-rn-head)
                    applySpaHead(html);

                    // 1) Assets (load-once external CSS/JS)
                    const assetsReady = hydrateFragmentAssets(html);

                    // Decide target + layout switching
                    let targetSel = String(serverTargetSel);
                    let target = document.querySelector(targetSel);

                    const nextLayout =
                        typeof evt?.data?.layout === "string" && evt.data.layout.trim() ? evt.data.layout.trim() : null;

                    const layoutEl = document.querySelector("[data-rn-layout]") || document.getElementById("rn-layout");

                    const currentLayout = layoutEl
                        ? layoutEl.getAttribute("data-rn-layout") || layoutEl.getAttribute("data-layout") || null
                        : null;

                    // If layout changed, swap the entire layout boundary (not just #app)
                    if (nextLayout && layoutEl && currentLayout && nextLayout !== currentLayout) {
                        targetSel = "#" + layoutEl.id;
                        target = layoutEl;
                    }

                    // If the target container doesn't exist, fall back to full reload
                    if (!target) {
                        if (fallbackUrl) hardNavigate(String(fallbackUrl));
                        continue;
                    }

                    const useMorph = typeof evt?.data?.morph === "boolean" ? evt.data.morph : true;
                    const preserveScroll =
                        typeof evt?.data?.preserveScroll === "boolean"
                            ? evt.data.preserveScroll
                            : this.config.morph.preserveScroll;

                    const sx = window.scrollX;
                    const sy = window.scrollY;

                    // 2) Cleanup old components inside the swap boundary (prevents leaks)
                    this._deindexTree(target);

                    // 3) Replace/morph only the target contents
                    const extracted = extractSelectorHtml(html, targetSel);

                    if (useMorph) {
                        const morph = getMorphFn();
                        if (morph) {
                            try {
                                morph(target, extracted, {
                                    childrenOnly: true,
                                    preserveFocus: true,
                                    preserveScroll,
                                });
                            } catch {
                                target.innerHTML = extracted;
                            }
                        } else {
                            target.innerHTML = extracted;
                        }
                    } else {
                        target.innerHTML = extracted;
                    }

                    // If we performed a layout swap, update layout key attribute
                    if (nextLayout && layoutEl && target === layoutEl) {
                        try {
                            layoutEl.setAttribute("data-rn-layout", nextLayout);
                        } catch {}
                    }

                    // Optional: patch extra regions (sidebar/nav/meta) when provided by the server.
                    // Only do this when we did NOT swap the entire layout boundary.
                    const didLayoutSwap = !!(layoutEl && target === layoutEl);

                    if (!didLayoutSwap && Array.isArray(regions) && regions.length) {
                        const morph = useMorph ? getMorphFn() : null;

                        for (const sel of regions) {
                            const regionSelector = typeof sel === "string" ? sel.trim() : "";
                            if (!regionSelector) continue;

                            // Don't double-apply if region equals the main target selector
                            if (regionSelector === targetSel) continue;

                            const regionEl = document.querySelector(regionSelector);
                            if (!regionEl) continue;

                            // Only update if that selector exists in the server payload
                            const regionHtml = extractSelectorHtmlOrNull(html, regionSelector);
                            if (regionHtml == null) continue;

                            // Cleanup old live bindings in that region (prevents leaks)
                            this._deindexTree(regionEl);

                            if (morph) {
                                try {
                                    morph(regionEl, regionHtml, {
                                        childrenOnly: true,
                                        preserveFocus: true,
                                        preserveScroll: false,
                                    });
                                } catch {
                                    regionEl.innerHTML = regionHtml;
                                }
                            } else {
                                regionEl.innerHTML = regionHtml;
                            }

                            // Re-scan this updated region for live components/listeners
                            document.dispatchEvent(new CustomEvent("raw:updated", { detail: { component: regionEl } }));
                        }
                    }

                    // // 4) Re-scan for new components
                    // document.dispatchEvent(new CustomEvent("raw:updated", { detail: { component: target } }));

                    // // 5) Lifecycle hooks
                    // document.dispatchEvent(
                    //     new CustomEvent("raw:page", { detail: { url: window.location.href, container: target } })
                    // );

                    // if (preserveScroll) window.scrollTo(sx, sy);
                    // else window.scrollTo(0, 0);


                                        const finalizeNavigation = () => {
                        // 4) Re-scan for new components
                        document.dispatchEvent(new CustomEvent("raw:updated", { detail: { component: target } }));

                        // 5) Lifecycle hooks
                        document.dispatchEvent(
                            new CustomEvent("raw:page", { detail: { url: window.location.href, container: target } })
                        );

                        if (preserveScroll) window.scrollTo(sx, sy);
                        else window.scrollTo(0, 0);
                    };

                    if (assetsReady && typeof assetsReady.then === "function") {
                        assetsReady.finally(finalizeNavigation);
                    } else {
                        finalizeNavigation();
                    }
                }

                // NOTE: spa:redirect is handled below (with watchdog cleanup + early continue)

                if (evt.event === "spa:replace-url") {
                    const u = evt?.data?.url;
                    if (u) {
                        const nextUrl = normalizeUrlForNavigate(String(u));
                        try {
                            history.replaceState(null, "", nextUrl);
                        } catch {}

                        // keep watchdog in sync (redirects, canonical URLs)
                        this._spaNavUrl = nextUrl;
                    }
                }

                if (evt.event === "spa:redirect") {
                    // stop watchdog
                    try {
                        if (this._spaNavTimer) clearTimeout(this._spaNavTimer);
                    } catch {}
                    this._spaNavTimer = null;

                    const u = evt?.data?.url;
                    this._spaNavUrl = null;

                    if (u) hardNavigate(String(u));

                    // important: don't fall through to other handlers in this loop iteration
                    continue;
                }

                if (evt.event === "dom:update-title") {
                    if (evt?.data?.title) document.title = String(evt.data.title);
                }

                if (evt.event === "spa:error") {
                    // stop watchdog
                    try {
                        if (this._spaNavTimer) clearTimeout(this._spaNavTimer);
                    } catch {}
                    this._spaNavTimer = null;

                    const msg = evt?.data?.message || evt;
                    const u = evt?.data?.url || this._spaNavUrl;
                    this._spaNavUrl = null;

                    this.log.error("SPA Error:", msg);

                    // ✅ hard fallback so links never feel dead
                    if (u) hardNavigate(String(u));
                }
            }
        }

        _applyComponentUpdate(component, response, cid) {
            if (!response || typeof response.html !== "string") return component;
            document.dispatchEvent(new CustomEvent("raw:before-update", { detail: { component, response, cid } }));

            // Optional monotonic version gate (works when component state includes `rev`)
            try {
                const nextRev = Number(response?.data?.rev);
                if (Number.isFinite(nextRev)) {
                    let curRev = NaN;
                    const raw = component.getAttribute("raw-data");
                    if (raw) {
                        try {
                            curRev = Number(JSON.parse(raw)?.rev);
                        } catch (_) {}
                    }
                    if (Number.isFinite(curRev) && nextRev <= curRev) {
                        // stale update: ignore
                        return component;
                    }
                }
            } catch (_) {}

            const html = response.html.trim();
            if (!html) return component;

            // Parse response into a node
            const tpl = document.createElement("template");
            tpl.innerHTML = html;

            const next = tpl.content.firstElementChild;
            if (!next) return component;

            // Preserve key attrs from current component
            // (Back-compat: server may not return them consistently)
            // ["raw-live", "raw-name", "data-listeners"].forEach((attr) => {
            //     if (component.hasAttribute(attr)) next.setAttribute(attr, component.getAttribute(attr));
            // });

            ["raw-live", "raw-name", "raw-room"].forEach((attr) => {
                if (!next.hasAttribute(attr) && component.hasAttribute(attr)) next.setAttribute(attr, component.getAttribute(attr));
            });

            // Ensure stable client component id persists
            next.setAttribute(this.CID_ATTR, cid);

            // Apply raw-data/checksum from response
            try {
                next.setAttribute("raw-data", JSON.stringify(response.data ?? {}));
            } catch {
                next.setAttribute("raw-data", "{}");
            }
            if (response.checksum != null) next.setAttribute("raw-checksum", String(response.checksum));
            if (response.snapshot != null) {
                try { next.setAttribute("raw-snapshot", JSON.stringify(response.snapshot)); } catch {}
            }
            if (response.signature != null) next.setAttribute("raw-signature", String(response.signature));

            // Prefer morph if available
            const morph = getMorphFn();

            // Focus preservation (fallback)
            const active = document.activeElement;
            const activeId = active && active.id ? active.id : null;
            const selectionStart = active && typeof active.selectionStart === "number" ? active.selectionStart : null;

            // De-index old component listeners before DOM swap (avoid index leaks)
            this._deindexComponent(component);

            if (morph) {
                try {
                    morph(component, next, {
                        preserveFocus: true,
                        preserveScroll: this.config.morph.preserveScroll,
                        ignore: (node) => !!(node && node.closest && node.closest("[raw-ignore]")),
                    });

                    // Ensure component still carries cid (some morphers may re-create root)
                    const updated = document.querySelector(`[${this.CID_ATTR}="${cssEscape(cid)}"]`) || component;

                    // Re-index updated component
                    this._indexComponents(updated);

                    this._stats.componentUpdates++;
                    document.dispatchEvent(new CustomEvent("raw:updated", { detail: { component: updated } }));
                    document.dispatchEvent(new CustomEvent("raw:after-update", { detail: { component: updated, response, cid } }));
                    return updated;
                } catch (e) {
                    this.log.warn("morph failed, falling back to replaceWith:", e);
                }
            }

            // Fallback: replaceWith
            const old = component;
            old.replaceWith(next);

            // Restore focus if possible
            if (activeId) {
                const el = document.getElementById(activeId);
                if (el) {
                    el.focus();
                    if (selectionStart !== null && el.setSelectionRange) {
                        el.setSelectionRange(selectionStart, selectionStart);
                    }
                }
            }

            // Re-index new component
            this._indexComponents(next);
            this._stats.componentUpdates++;

            document.dispatchEvent(new CustomEvent("raw:updated", { detail: { component: next } }));
            document.dispatchEvent(new CustomEvent("raw:after-update", { detail: { component: next, response, cid } }));
            return next;
        }

        // -------- Directive bootstrapping --------

        _bootDirectives(root = document) {
            if (!root || !this.config) return;
            const nodes = [];
            try {
                if (root.nodeType === 1) nodes.push(root);
                root.querySelectorAll && root.querySelectorAll("[rn\\:poll], [rn-poll], [raw-poll], [rn\\:visible], [rn-visible], [rn\\:intersect], [rn-intersect], [raw-intersect]").forEach((el) => nodes.push(el));
            } catch {}

            for (const el of nodes) {
                if (!el || !el.getAttribute || (el.closest && el.closest("[raw-ignore]"))) continue;
                this._setupPollDirective(el);
                this._setupIntersectDirective(el);
            }
        }

        _setupPollDirective(el) {
            if (!this.config.poll?.enabled || this._pollers.has(el)) return;
            const dir = readDirective(el, "poll");
            if (!dir) return;

            const component = el.closest && el.closest("[raw-live]");
            if (!component) return;

            const action = String(dir.value || "__refresh").trim() || "__refresh";
            const parsed = parseActionExpression(action) || { method: action, params: [] };
            const intervalMs = directiveDuration(dir, this.config.poll.intervalMs);
            if (!Number.isFinite(intervalMs) || intervalMs <= 0) return;

            const timer = setInterval(() => {
                if (!el.isConnected) {
                    clearInterval(timer);
                    this._pollers.delete(el);
                    this._pollerTimers.delete(timer);
                    return;
                }
                if (this.config.poll.pauseWhenHidden && document.hidden) return;
                if (!this.isConnected()) return;
                this._dispatchAction(component, el, parsed, { isInput: false, silent: true, extraParams: [] });
            }, intervalMs);

            this._pollers.set(el, timer);
            this._pollerTimers.add(timer);
        }

        _setupIntersectDirective(el) {
            if (this._intersections.has(el)) return;
            const dir = readDirective(el, "visible") || readDirective(el, "intersect");
            if (!dir) return;

            const component = el.closest && el.closest("[raw-live]");
            if (!component) return;

            const action = String(dir.value || "__refresh").trim() || "__refresh";
            const parsed = parseActionExpression(action) || { method: action, params: [] };
            const once = !dir.modifiers.has("repeat");

            if (typeof IntersectionObserver === "undefined") {
                this._dispatchAction(component, el, parsed, { isInput: false, silent: true, extraParams: [] });
                this._intersections.set(el, true);
                return;
            }

            const observer = new IntersectionObserver((entries) => {
                for (const entry of entries) {
                    if (!entry.isIntersecting) continue;
                    this._dispatchAction(component, el, parsed, { isInput: false, silent: true, extraParams: [] });
                    if (once) {
                        observer.unobserve(el);
                        observer.disconnect();
                        this._intersectionObservers.delete(observer);
                    }
                }
            }, {
                rootMargin: this.config.intersect.rootMargin,
                threshold: this.config.intersect.threshold,
            });

            observer.observe(el);
            this._intersections.set(el, observer);
            this._intersectionObservers.add(observer);
        }

        // -------- Component listener indexing --------

        _indexComponents(root) {
            if (!root) return;

            // include root itself if it is a component
            const list = [];
            if (root.nodeType === 1 && root.matches && root.matches("[raw-live]")) list.push(root);

            // add all descendants
            try {
                root.querySelectorAll && root.querySelectorAll("[raw-live]").forEach((el) => list.push(el));
            } catch {}

            const rooms = new Set();

            for (const el of list) {
                if (!el || !el.getAttribute) continue;
                if (el.closest && el.closest("[raw-ignore]")) continue;

                this._indexComponent(el);

                const r = el.getAttribute("raw-room");
                if (r && typeof r === "string" && r.trim()) rooms.add(r.trim());
            }

            // ✅ auto-join any rooms used by live components in this subtree
            for (const r of rooms) {
                try {
                    this.join(r);
                } catch (_) {}
            }

            // for (const el of list) {
            //     if (!el || !el.getAttribute) continue;
            //     if (el.closest && el.closest("[raw-ignore]")) continue;
            //     this._indexComponent(el);
            // }
        }

        _deindexComponent(component) {
            const oldEvents = this.componentEventNames.get(component);
            if (!oldEvents) return;

            for (const evt of oldEvents) {
                const set = this.listenerIndex.get(evt);
                if (set) set.delete(component);
            }
        }

        _clearPendingForCid(cid) {
            const id = String(cid || "");
            if (!id) return;

            const order = this.pendingOrder.get(id);
            if (order && Array.isArray(order)) {
                for (const renderId of order) {
                    const p = this.pending.get(renderId);
                    if (p) {
                        try {
                            clearTimeout(p.timer);
                        } catch {}
                    }
                    this.pending.delete(renderId);
                    this.responseBuffer.delete(renderId);
                }
            }

            this.pendingOrder.delete(id);
            this.loadingCount.delete(id);
        }

        _deindexTree(root) {
            if (!root || typeof root.querySelectorAll !== "function") return;

            const nodes = [];

            try {
                if (root.nodeType === 1 && root.hasAttribute && root.hasAttribute("raw-live")) nodes.push(root);
            } catch {}

            try {
                root.querySelectorAll("[raw-live]").forEach((el) => nodes.push(el));
            } catch {}

            for (const el of nodes) {
                try {
                    const cid = el.getAttribute(this.CID_ATTR);
                    if (cid) this._clearPendingForCid(cid);
                } catch {}

                try {
                    this._deindexComponent(el);
                } catch {}
            }
        }

        _indexComponent(component) {
            // stable id for this component instance
            this._ensureComponentId(component);

            const raw = component.getAttribute("data-listeners");
            if (!raw) return;

            let listeners = null;
            try {
                listeners = JSON.parse(raw);
            } catch {
                return;
            }

            if (!listeners || typeof listeners !== "object") return;

            // remove old index entries first
            this._deindexComponent(component);

            const events = new Set();

            for (const evtName of Object.keys(listeners)) {
                const name = String(evtName);
                events.add(name);
                if (!this.listenerIndex.has(name)) this.listenerIndex.set(name, new Set());
                this.listenerIndex.get(name).add(component);
            }

            this.componentListeners.set(component, listeners);
            this.componentEventNames.set(component, events);
        }

        // -------- internal bus --------

        _dispatch(eventName, payload) {
            const set = this._bus.get(eventName);
            if (!set) return;
            for (const fn of set) {
                try {
                    fn(payload);
                } catch (e) {
                    this.log.error("bus handler failed:", e);
                }
            }
        }
    }

    class Channel {
        /**
         * @param {string} name
         * @param {LiveEngine} engine
         */
        constructor(name, engine) {
            this.name = String(name);
            this.engine = engine;

            /** @type {Record<string, Set<Function>>} */
            this.listeners = {}; // event -> Set(callback)
        }

        listen(event, callback) {
            const evt = String(event);
            if (!this.listeners[evt]) this.listeners[evt] = new Set();
            this.listeners[evt].add(callback);
            return this;
        }

        stopListening(event, callback) {
            const evt = String(event);
            const set = this.listeners[evt];
            if (!set) return this;

            if (callback) set.delete(callback);
            else set.clear();

            return this;
        }

        _emit(event, data) {
            const evt = String(event);
            const set = this.listeners[evt];
            if (!set || !set.size) return;

            for (const cb of set) {
                try {
                    cb(data);
                } catch (e) {
                    // never crash the engine due to a listener
                    console.error("[RawNode Live][Channel listener error]", e);
                }
            }
        }

        _dispose() {
            this.listeners = {};
        }
    }

    // ---------------- Utilities ----------------

    function normalizeIncomingPacket(packet) {
        // legacy: [eventName, data]
        if (Array.isArray(packet) && packet.length === 2) {
            const [name, data] = packet;
            if (!name) return null;
            return { name: String(name), data };
        }

        // v2 envelope: { v, type, payload } or { v, type, data }
        if (packet && typeof packet === "object" && packet.type) {
            return { name: String(packet.type), data: Object.prototype.hasOwnProperty.call(packet, "payload") ? packet.payload : packet.data };
        }

        // modern compact: { t:'e', n:'name', d:data }
        if (packet && typeof packet === "object" && packet.t === "e" && packet.n) {
            return { name: String(packet.n), data: packet.d };
        }

        return null;
    }

    function safeJsonParse(str) {
        try {
            if (!str) return null;
            return JSON.parse(str);
        } catch {
            return null;
        }
    }

    function uid(len = 10) {
        // fast+safe-ish unique id for request correlation
        try {
            const a = new Uint8Array(len);
            crypto.getRandomValues(a);
            let out = "";
            for (let i = 0; i < a.length; i++) out += (a[i] % 36).toString(36);
            return out;
        } catch {
            return Math.random()
                .toString(36)
                .slice(2, 2 + len);
        }
    }

    function cssEscape(s) {
        // minimal escape for attribute selectors
        return String(s).replace(/["\\]/g, "\\$&");
    }

    function normalizeUrlForNavigate(url) {
        try {
            // keep same-origin absolute path
            const u = new URL(url, window.location.href);
            return u.pathname + u.search + u.hash;
        } catch {
            return String(url);
        }
    }

    function hardNavigate(url) {
        const finalUrl = normalizeUrlForNavigate(url);

        try {
            const cur = window.location.pathname + window.location.search + window.location.hash;

            // If pushState already moved us there, force a reload so we don't "do nothing".
            if (cur === finalUrl) {
                window.location.reload();
                return;
            }

            window.location.href = finalUrl;
        } catch {
            try {
                window.location.assign(finalUrl);
            } catch {}
        }
    }

    function getFirstAttribute(el, names) {
        if (!el || !el.getAttribute) return null;
        for (const name of names) {
            try {
                if (el.hasAttribute(name)) return el.getAttribute(name);
            } catch {}
        }
        return null;
    }

    function hasAnyAttribute(el, names) {
        if (!el || !el.hasAttribute) return false;
        for (const name of names) {
            try { if (el.hasAttribute(name)) return true; } catch {}
        }
        return false;
    }

    function readDirective(el, base) {
        if (!el || !el.attributes) return null;
        const prefixes = [`rn:${base}`, `rn-${base}`, `raw-${base}`];
        for (const attr of Array.from(el.attributes)) {
            const name = String(attr.name || "");
            for (const prefix of prefixes) {
                if (name === prefix || name.startsWith(prefix + ".")) {
                    const tail = name.slice(prefix.length);
                    const modifiers = new Set(tail.split(".").map((x) => x.trim()).filter(Boolean));
                    return { name, prefix, value: attr.value, modifiers };
                }
            }
        }
        return null;
    }

    function directiveDuration(dir, fallback) {
        if (!dir) return fallback;
        for (const mod of dir.modifiers || []) {
            const ms = parseDurationToken(mod);
            if (Number.isFinite(ms)) return ms;
        }
        const fromValue = parseDurationToken(dir.value);
        return Number.isFinite(fromValue) ? fromValue : fallback;
    }

    function parseDurationToken(value) {
        const s = String(value || "").trim().toLowerCase();
        if (!s) return NaN;
        const match = s.match(/^(\d+(?:\.\d+)?)(ms|s|m)?$/);
        if (!match) return NaN;
        const n = Number(match[1]);
        const unit = match[2] || "ms";
        if (!Number.isFinite(n)) return NaN;
        if (unit === "m") return Math.trunc(n * 60_000);
        if (unit === "s") return Math.trunc(n * 1000);
        return Math.trunc(n);
    }

    function compactDiagnostic(value) {
        try {
            if (value == null || typeof value !== "object") return value;
            const out = {};
            for (const [key, item] of Object.entries(value)) {
                if (key === "state" || key === "engine" || key === "component" || key === "target") continue;
                if (typeof item === "function") continue;
                out[key] = item;
            }
            return out;
        } catch {
            return null;
        }
    }

    function resolveComponentElement(input, cidAttr) {
        if (!input) return null;
        if (input.nodeType === 1) return input.closest && input.closest("[raw-live]") ? input.closest("[raw-live]") : input;
        const s = String(input);
        try {
            return document.querySelector(s) || document.querySelector(`[${cidAttr}="${cssEscape(s)}"]`) || document.querySelector(`[raw-name="${cssEscape(s)}"]`);
        } catch {
            return document.querySelector(`[${cidAttr}="${cssEscape(s)}"]`);
        }
    }

    function applyLoadingDirectives(component, on, cfg = {}, target = null) {
        if (!component || !component.querySelectorAll) return;
        const className = cfg.className || "rn-loading";
        const attr = cfg.attr || "aria-busy";
        try {
            component.toggleAttribute("data-rn-loading", !!on);
            if (attr) component.setAttribute(attr, on ? "true" : "false");
        } catch {}
        try {
            component.querySelectorAll("[rn\\:loading], [rn-loading], [raw-loading]").forEach((el) => {
                el.hidden = !on;
            });
            component.querySelectorAll("[rn\\:loading\\.class], [rn-loading\\.class]").forEach((el) => {
                const c = getFirstAttribute(el, ["rn:loading.class", "rn-loading.class"]) || className;
                el.classList.toggle(c, !!on);
            });
            component.querySelectorAll("[rn\\:loading\\.attr], [rn-loading\\.attr]").forEach((el) => {
                const a = getFirstAttribute(el, ["rn:loading.attr", "rn-loading.attr"]) || "disabled";
                if (a === "disabled") setLiveTargetDisabled(el, on);
                else if (on) el.setAttribute(a, "true");
                else el.removeAttribute(a);
            });
        } catch {}
    }

    function collectSyncData(component) {
        const sync = {};
        try {
            component.querySelectorAll("[rn\\:model], [rn\\:model\\.lazy], [rn\\:model\\.defer], [rn-model], [rn-model\\.lazy], [rn-model\\.defer], [raw-model]").forEach((input) => {
                const prop = getFirstAttribute(input, [
                    "rn:model",
                    "rn:model.lazy",
                    "rn:model.defer",
                    "rn-model",
                    "rn-model.lazy",
                    "rn-model.defer",
                    "raw-model",
                ]);

                if (!prop) return;

                // Handle radios: only send checked value
                if (input.type === "radio") {
                    if (input.checked) sync[prop] = input.value;
                    return;
                }

                // Handle checkbox
                if (input.type === "checkbox") {
                    sync[prop] = !!input.checked;
                    return;
                }

                // Handle multi-select
                if (input.tagName === "SELECT" && input.multiple) {
                    sync[prop] = Array.from(input.options)
                        .filter((o) => o.selected)
                        .map((o) => o.value);
                    return;
                }

                // Skip file inputs for safety
                if (input.type === "file") return;

                sync[prop] = input.value;
            });
        } catch {}

        return sync;
    }

    function getModelProp(el) {
        // If directive is on the input itself
        const direct = getFirstAttribute(el, ["rn:model", "rn-model", "raw-model"]);
        if (direct) return direct;

        // Or it might be on a wrapper (legacy behavior in your current code)
        const wrapper = el.closest && el.closest("[rn\\:model], [rn-model], [raw-model]");
        if (wrapper) return getFirstAttribute(wrapper, ["rn:model", "rn-model", "raw-model"]);

        return null;
    }

    function readInputValue(input) {
        if (!input) return null;

        if (input.type === "checkbox") return !!input.checked;

        if (input.type === "radio") {
            return input.checked ? input.value : null;
        }

        if (input.tagName === "SELECT" && input.multiple) {
            return Array.from(input.options)
                .filter((o) => o.selected)
                .map((o) => o.value);
        }

        if (input.type === "file") return null;

        return input.value;
    }

    function defaultPreventForElement(el) {
        const tag = (el.tagName || "").toLowerCase();
        if (tag === "a" && el.getAttribute("href")) return true;

        if (tag === "button") {
            const type = (el.getAttribute("type") || "submit").toLowerCase();
            if (type === "submit") return true;
        }

        // inside a form submit path
        const form = el.closest && el.closest("form");
        if (form && (tag === "input" || tag === "button")) {
            const t = (el.getAttribute("type") || "").toLowerCase();
            if (t === "submit") return true;
        }

        return false;
    }

    function parseActionExpression(expr) {
        if (!expr || typeof expr !== "string") return null;

        // Split by "." outside parentheses/quotes so: "save(1,'a.b').stop.prevent"
        const parts = splitOutside(expr.trim(), ".");
        if (!parts.length) return null;

        const head = parts[0];
        const modParts = parts.slice(1);

        const headMatch = head.match(/^([_$a-zA-Z][_$a-zA-Z0-9]*)(?:\((.*)\))?$/s);
        if (!headMatch) return null;

        const method = headMatch[1];
        const paramsRaw = headMatch[2];

        const params = paramsRaw ? splitParams(paramsRaw).map(parseParam) : [];

        const modifiers = parseModifiers(modParts);

        return { method, params, modifiers };
    }

    function parseModifiers(modParts) {
        const mods = {
            stop: false,
            prevent: false,
            self: false,
            once: false,
            debounceMs: NaN,
            throttleMs: NaN,
        };

        for (const raw of modParts) {
            const p = String(raw || "").trim();
            if (!p) continue;

            if (p === "stop") mods.stop = true;
            else if (p === "prevent") mods.prevent = true;
            else if (p === "self") mods.self = true;
            else if (p === "once") mods.once = true;
            else if (p.startsWith("debounce")) {
                const n = extractNumberArg(p);
                if (Number.isFinite(n)) mods.debounceMs = n;
            } else if (p.startsWith("throttle")) {
                const n = extractNumberArg(p);
                if (Number.isFinite(n)) mods.throttleMs = n;
            }
        }

        return mods;
    }

    function extractNumberArg(token) {
        // supports debounce(300) or debounce:300
        const paren = token.match(/^[a-zA-Z_]+\((.*)\)$/);
        if (paren) return Number(parseParam(paren[1]));
        const colon = token.split(":");
        if (colon.length === 2) return Number(parseParam(colon[1]));
        return NaN;
    }

    function splitOutside(str, sepChar) {
        const out = [];
        let buf = "";
        let depth = 0;
        let quote = null;
        let esc = false;

        for (let i = 0; i < str.length; i++) {
            const ch = str[i];

            if (esc) {
                buf += ch;
                esc = false;
                continue;
            }

            if (quote) {
                if (ch === "\\") {
                    buf += ch;
                    esc = true;
                    continue;
                }
                if (ch === quote) quote = null;
                buf += ch;
                continue;
            }

            if (ch === "'" || ch === '"') {
                quote = ch;
                buf += ch;
                continue;
            }

            if (ch === "(") depth++;
            if (ch === ")" && depth > 0) depth--;

            if (ch === sepChar && depth === 0) {
                out.push(buf.trim());
                buf = "";
                continue;
            }

            buf += ch;
        }

        if (buf.trim()) out.push(buf.trim());
        return out;
    }

    function splitParams(paramsStr) {
        const out = [];
        let buf = "";
        let quote = null;
        let esc = false;
        let depthParen = 0;
        let depthObj = 0;
        let depthArr = 0;

        for (let i = 0; i < paramsStr.length; i++) {
            const ch = paramsStr[i];

            if (esc) {
                buf += ch;
                esc = false;
                continue;
            }

            if (quote) {
                if (ch === "\\") {
                    buf += ch;
                    esc = true;
                    continue;
                }
                if (ch === quote) quote = null;
                buf += ch;
                continue;
            }

            if (ch === "'" || ch === '"') {
                quote = ch;
                buf += ch;
                continue;
            }

            if (ch === "(") depthParen++;
            if (ch === ")" && depthParen > 0) depthParen--;

            if (ch === "{") depthObj++;
            if (ch === "}" && depthObj > 0) depthObj--;

            if (ch === "[") depthArr++;
            if (ch === "]" && depthArr > 0) depthArr--;

            if (ch === "," && depthParen === 0 && depthObj === 0 && depthArr === 0) {
                const t = buf.trim();
                if (t) out.push(t);
                buf = "";
                continue;
            }

            buf += ch;
        }

        const t = buf.trim();
        if (t) out.push(t);
        return out;
    }

    function parseParam(raw) {
        const s = String(raw ?? "").trim();
        if (!s) return "";

        // quoted string
        if ((s.startsWith('"') && s.endsWith('"')) || (s.startsWith("'") && s.endsWith("'"))) {
            const q = s[0];
            const inner = s.slice(1, -1);

            // cheap unescape
            return inner
                .replace(/\\\\/g, "\\")
                .replace(/\\n/g, "\n")
                .replace(/\\t/g, "\t")
                .replace(/\\r/g, "\r")
                .replace(new RegExp("\\\\" + q, "g"), q);
        }

        // booleans/null
        if (s === "true") return true;
        if (s === "false") return false;
        if (s === "null") return null;

        // number
        if (/^-?\d+(\.\d+)?$/.test(s)) return Number(s);

        // JSON object/array (must be valid JSON)
        if ((s.startsWith("{") && s.endsWith("}")) || (s.startsWith("[") && s.endsWith("]"))) {
            try {
                return JSON.parse(s);
            } catch {
                // keep raw string fallback
                return s;
            }
        }

        return s;
    }

    // function hydrateFragmentAssets(fragmentHtml) {
    //     if (typeof fragmentHtml !== "string" || fragmentHtml.trim() === "") return;

    //     const tpl = document.createElement("template");
    //     tpl.innerHTML = fragmentHtml;

    //     const root = tpl.content;

    //     // Stylesheets -> move to <head> (load-once by absolute URL)
    //     root.querySelectorAll('link[rel="stylesheet"][href]').forEach((link) => {
    //         const href = link.getAttribute("href");
    //         if (!href) return;

    //         const abs = new URL(href, document.baseURI).href;

    //         const exists = Array.from(document.querySelectorAll('link[rel="stylesheet"][href]')).some(
    //             (l) => new URL(l.getAttribute("href"), document.baseURI).href === abs
    //         );
    //         if (exists) return;

    //         const clone = link.cloneNode(true);
    //         clone.setAttribute("href", abs);
    //         clone.setAttribute("data-rn-spa", "injected");
    //         document.head.appendChild(clone);
    //     });

    //     // External scripts -> load once
    //     root.querySelectorAll("script[src]").forEach((script) => {
    //         const src = script.getAttribute("src");
    //         if (!src) return;

    //         const abs = new URL(src, document.baseURI).href;

    //         const exists = Array.from(document.querySelectorAll("script[src]")).some(
    //             (s) => new URL(s.getAttribute("src"), document.baseURI).href === abs
    //         );
    //         if (exists) return;

    //         const clone = document.createElement("script");
    //         Array.from(script.attributes).forEach((attr) => clone.setAttribute(attr.name, attr.value));
    //         clone.setAttribute("src", abs);
    //         clone.setAttribute("data-rn-spa", "injected");
    //         document.head.appendChild(clone);
    //     });

    //     // NOTE: we intentionally do NOT execute inline scripts for safety.
    //     // If you need inline execution, require an explicit opt-in attribute (e.g. data-rn-exec).
    // }

//     function hydrateFragmentAssets(fragmentHtml) {
//     if (typeof fragmentHtml !== "string" || fragmentHtml.trim() === "") return;

//     const tpl = document.createElement("template");
//     tpl.innerHTML = fragmentHtml;

//     const roots = [tpl.content];

//     // Also scan assets inside SPA head payload template, if present.
//     try {
//         const headTpl = tpl.content.querySelector("template#__RAWPRESS_SPA_HEAD__");
//         if (headTpl && headTpl.content) roots.push(headTpl.content);
//     } catch {}

//     const seenStyles = new Set();
//     const seenScripts = new Set();

//     for (const root of roots) {
//         root.querySelectorAll('link[rel="stylesheet"][href]').forEach((link) => {
//             const href = link.getAttribute("href");
//             if (!href) return;

//             const abs = new URL(href, document.baseURI).href;
//             if (seenStyles.has(abs)) return;
//             seenStyles.add(abs);

//             const exists = Array.from(document.querySelectorAll('link[rel="stylesheet"][href]')).some(
//                 (l) => new URL(l.getAttribute("href"), document.baseURI).href === abs
//             );
//             if (exists) return;

//             const clone = link.cloneNode(true);
//             clone.setAttribute("href", abs);
//             clone.setAttribute("data-rn-spa", "injected");
//             document.head.appendChild(clone);
//         });

//         root.querySelectorAll("script[src]").forEach((script) => {
//             const src = script.getAttribute("src");
//             if (!src) return;

//             const abs = new URL(src, document.baseURI).href;
//             if (seenScripts.has(abs)) return;
//             seenScripts.add(abs);

//             const exists = Array.from(document.querySelectorAll("script[src]")).some(
//                 (s) => new URL(s.getAttribute("src"), document.baseURI).href === abs
//             );
//             if (exists) return;

//             const clone = document.createElement("script");
//             Array.from(script.attributes).forEach((attr) => clone.setAttribute(attr.name, attr.value));
//             clone.setAttribute("src", abs);
//             clone.setAttribute("data-rn-spa", "injected");
//             document.head.appendChild(clone);
//         });
//     }

//     // NOTE: we intentionally do NOT execute inline scripts for safety.
// }


    function hydrateFragmentAssets(fragmentHtml) {
        if (typeof fragmentHtml !== "string" || fragmentHtml.trim() === "") {
            return Promise.resolve();
        }

        const tpl = document.createElement("template");
        tpl.innerHTML = fragmentHtml;

        const roots = [tpl.content];

        // Also scan assets inside SPA head payload template, if present.
        try {
            const headTpl = tpl.content.querySelector("template#__RAWPRESS_SPA_HEAD__");
            if (headTpl && headTpl.content) roots.push(headTpl.content);
        } catch {}

        const seenStyles = new Set();
        const seenScripts = new Set();
        const pending = [];

        const waitForNode = (node, timeoutMs = 4000) =>
            new Promise((resolve) => {
                let done = false;
                const finish = () => {
                    if (done) return;
                    done = true;
                    try { node.removeEventListener("load", finish); } catch {}
                    try { node.removeEventListener("error", finish); } catch {}
                    resolve();
                };

                try { node.addEventListener("load", finish, { once: true }); } catch {}
                try { node.addEventListener("error", finish, { once: true }); } catch {}
                setTimeout(finish, timeoutMs);
            });

        for (const root of roots) {
            root.querySelectorAll('link[rel="stylesheet"][href]').forEach((link) => {
                const href = link.getAttribute("href");
                if (!href) return;

                const abs = new URL(href, document.baseURI).href;
                if (seenStyles.has(abs)) return;
                seenStyles.add(abs);

                const exists = Array.from(document.querySelectorAll('link[rel="stylesheet"][href]')).some(
                    (l) => new URL(l.getAttribute("href"), document.baseURI).href === abs
                );
                if (exists) return;

                const clone = link.cloneNode(true);
                clone.setAttribute("href", abs);
                clone.setAttribute("data-rn-spa", "injected");
                pending.push(waitForNode(clone, 4000));
                document.head.appendChild(clone);
            });

            root.querySelectorAll("script[src]").forEach((script) => {
                const src = script.getAttribute("src");
                if (!src) return;

                const abs = new URL(src, document.baseURI).href;
                if (seenScripts.has(abs)) return;
                seenScripts.add(abs);

                const exists = Array.from(document.querySelectorAll("script[src]")).some(
                    (s) => new URL(s.getAttribute("src"), document.baseURI).href === abs
                );
                if (exists) return;

                const clone = document.createElement("script");
                Array.from(script.attributes).forEach((attr) => clone.setAttribute(attr.name, attr.value));
                clone.setAttribute("src", abs);
                clone.setAttribute("data-rn-spa", "injected");
                pending.push(waitForNode(clone, 5000));
                document.head.appendChild(clone);
            });
        }

        // NOTE: we intentionally do NOT execute inline scripts for safety.
        return Promise.all(pending).catch(() => {});
    }


    function applySpaHead(fragmentHtml) {
        try {
            const outer = document.createElement("template");
            outer.innerHTML = String(fragmentHtml || "");

            const headTpl = outer.content.querySelector("template#__RAWPRESS_SPA_HEAD__");
            if (!headTpl) return;

            const headHtml = String(headTpl.innerHTML || "").trim();
            if (!headHtml) return;

            const inner = document.createElement("template");
            inner.innerHTML = headHtml;

            // Update title if present (server strategy may also send dom:update-title)
            const t = inner.content.querySelector("title");
            if (t && typeof t.textContent === "string" && t.textContent.trim()) {
                document.title = t.textContent.trim();
            }

            // Only manage tags explicitly marked as dynamic
            const incoming = Array.from(inner.content.children).filter((el) => {
                try {
                    return (
                        el &&
                        el.nodeType === 1 &&
                        (el.hasAttribute("data-rn-head") || el.hasAttribute("data-rawnode-head"))
                    );
                } catch {
                    return false;
                }
            });

            if (!incoming.length) return;

            // Remove previously managed tags
            document.head.querySelectorAll('[data-rn-spa-head="1"]').forEach((n) => n.remove());

            // Insert new managed tags
            for (const el of incoming) {
                const clone = el.cloneNode(true);

                // Never execute inline scripts via head morphing
                if (clone.tagName && clone.tagName.toLowerCase() === "script" && !clone.getAttribute("src")) continue;

                clone.setAttribute("data-rn-spa-head", "1");
                document.head.appendChild(clone);
            }
        } catch {
            // never crash navigation due to head morphing
        }
    }

    function extractSelectorHtml(fragmentHtml, selector) {
        try {
            const tpl = document.createElement("template");
            tpl.innerHTML = fragmentHtml;

            const node = tpl.content.querySelector(selector);
            if (node) return node.innerHTML;

            // fallback: return full fragment
            return fragmentHtml;
        } catch {
            return fragmentHtml;
        }
    }

    // Like extractSelectorHtml(), but returns null when selector is missing.
    // This is important for optional "regions" updates (avoid injecting the whole fragment).
    function extractSelectorHtmlOrNull(fragmentHtml, selector) {
        try {
            const tpl = document.createElement("template");
            tpl.innerHTML = fragmentHtml;

            const node = tpl.content.querySelector(selector);
            if (!node) return null;

            return node.innerHTML;
        } catch {
            return null;
        }
    }

    function findRenderIdByOperation(pending, operationId) {
        if (!operationId) return null;
        for (const [renderId, record] of pending) {
            if (record?.operationId === operationId) return renderId;
        }
        return null;
    }

    function getMorphFn() {
        // Prefer global rawnodelivedom if present (UMD) or nested export
        const m = window.rawnodelivedom
            || window.RawNodeReactiveLiveDomAdapter?.liveDomAdapter?.()
            || window.RawNodeReactiveLiveDomAdapter?.liveDomAdapter;
        if (typeof m === "function") return m;
        if (m && typeof m.rawnodelivedom === "function") return m.rawnodelivedom;
        if (m && typeof m.rawnodelivedomLIS === "function") return m.rawnodelivedomLIS;
        return null;
    }

    bootstrap();

    function bootstrap() {
        const RawNode = (G.RawNode = G.RawNode || {});
        const config = normalizeConfig(RawNode);

        const log = createLogger(config);

        log.info("🚀 RawNode Live: Initializing Engine...", {
            host: config.host,
            port: config.port,
            url: config.url,
            spa: config.spa.enabled,
            debug: config.debug,
        });

        const engine = new LiveEngine({ RawNode, config, log });

        // Public API (Back-Compat + Upgraded)
        RawNode.Live = engine;
        liveBoot.state = "running";
        liveBoot.engine = engine;

        // Back-compat helpers
        RawNode.join = (channelName) => engine.join(channelName);
        RawNode.leave = (channelName) => engine.leave(channelName);
        RawNode.room = (channelName) => engine.room(channelName);
        RawNode.private = (channelName) => engine.join("private-" + channelName);

        // Optional convenience helpers
        RawNode.navigate = (url, opts) => engine.navigate(url, opts);
        RawNode.emit = (eventName, data) => engine.emit(eventName, data);
        RawNode.signal = (room, event, data) => engine.signal(room, event, data);
        RawNode.broadcast = (event, data) => engine.broadcast(event, data);
        RawNode.connectionState = () => engine.connectionState();
        RawNode.notifications = engine.notifications;
        RawNode.scan = (root) => engine.scan(root);
        RawNode.use = (plugin) => engine.use(plugin);
        RawNode.middleware = (fn) => engine.middleware(fn);
        RawNode.call = (componentOrSelector, action, params, options) => engine.call(componentOrSelector, action, params, options);
        RawNode.callHttp = (componentOrSelector, action, params, options) => engine.callHttp(componentOrSelector, action, params, options);
        RawNode.reconnect = () => engine.reconnect();
        RawNode.setToken = (token, options) => engine.setToken(token, options);
        RawNode.stats = (options) => engine.stats(options);
        RawNode.flushQueue = () => engine.flushQueue();
        RawNode.cancelAction = (operationId) => engine.cancelAction(operationId);
        RawNode.actionStatus = (operationId, options) => engine.actionStatus(operationId, options);
        RawNode.reconcileLive = () => engine.reconcilePending();
        RawNode.stopLive = (reason) => engine.destroy(reason || "manual-stop");
        installLiveBrowserPublicApi(RawNode, engine.Browser);

        engine.connect();
    }
})();
