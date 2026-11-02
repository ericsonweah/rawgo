
'use strict';

// resources/assets/js/reactive/libs/raw-fetch.js
/**
 * Raw-Fetch: Advanced HTTP and WebSocket Client Library
 * -----------------------------------------------------
 * Provides HTTPClient and WebSocketClient with features like interceptors,
 * retries, circuit breaker, caching, metrics, and more.
 */

/**
 * Tiny reactive store (similar to Svelte/Zustand)
 */
function createStore(initialValue) {
    let value = initialValue;
    const subs = new Set();

    return {

        subscribe(fn) {
            subs.add(fn);
            fn(value);
            return () => subs.delete(fn);
        },
        set(newVal) {
            if (Object.is(value, newVal)) return;
            value = newVal;
            subs.forEach(fn => fn(value));
        },
        update(updater) {
            this.set(updater(value));
        },
        get() {
            return value;
        },
    };
}

/**
 * Persisted version using localStorage
 */
function createPersistedStore(key, initialValue) {
    let stored = initialValue;
    try {
        const raw = localStorage.getItem(key);
        if (raw !== null) {
            stored = JSON.parse(raw);
        }
    } catch {
        // ignore parse errors
    }

    const store = createStore(stored);

    store.subscribe(val => {
        try {
            localStorage.setItem(key, JSON.stringify(val));
        } catch {
            // ignore quota errors
        }
    });

    return store;
}

/**
 * Custom HTTP error with response data
 */
class HTTPError extends Error {
    constructor(response, data) {
        super(`${response.status} ${response.statusText}`);
        this.name = "HTTPError";
        this.response = response;
        this.data = data;
    }
}

/**
 * Circuit breaker open error
 */
class CircuitOpenError extends Error {
    constructor(path) {
        super(`Circuit is open for ${path}`);
        this.name = "CircuitOpenError";
    }
}

/**
 * Build nested query string (supports objects and arrays)
 */
function buildQuery(params, prefix = "") {
    const pairs = [];

    for (const key in params) {
        if (!Object.prototype.hasOwnProperty.call(params, key)) continue;
        const value = params[key];
        const encodedKey = prefix
            ? `${prefix}[${encodeURIComponent(key)}]`
            : encodeURIComponent(key);

        if (value === null || value === undefined) {
            pairs.push(`${encodedKey}=`);
        } else if (Array.isArray(value)) {
            value.forEach((item, i) => {
                pairs.push(...buildQuery({ [i]: item }, encodedKey));
            });
        } else if (typeof value === "object") {
            pairs.push(...buildQuery(value, encodedKey));
        } else {
            pairs.push(`${encodedKey}=${encodeURIComponent(value)}`);
        }
    }

    return pairs;
}

const DEFAULT_OPTIONS = {
    headers: {},
    retries: 0,
    retryDelay: 1000,
    timeout: 0,
    backoffStrategy: "exponential",
    backoffFactor: 2,
    circuitBreaker: { enabled: false, failureThreshold: 5, recoveryTimeout: 60000 },
    metricsEnabled: false,
};

/**
 * Wrapper around fetch Response with abort support
 */
class ResponseWrapper {
    constructor(response, controller) {
        this._response = response;
        this._controller = controller;
    }

    get ok() { return this._response.ok; }
    get status() { return this._response.status; }
    get headers() { return this._response.headers; }

    clone() {
        return new ResponseWrapper(this._response.clone(), this._controller);
    }

    json() { return this._response.json(); }
    text() { return this._response.text(); }
    blob() { return this._response.blob(); }
    formData() { return this._response.formData(); }

    abort() {
        this._controller.abort();
    }
}

/**
 * Advanced WebSocket client with queuing, reconnection, metrics, interceptors
 */
class WebSocketClient {
    constructor(url, protocols = [], {
        metricsEnabled = false,
        metricsHandlers = [],
        requestInterceptors = [],
        responseInterceptors = []
    } = {}) {
        this.url = url;
        this.protocols = protocols;
        this.metricsEnabled = metricsEnabled;
        this.metricsHandlers = metricsHandlers;
        this.requestInterceptors = requestInterceptors;
        this.responseInterceptors = responseInterceptors;

        this.shouldReconnect = true;
        this.reconnectInterval = 2000;
        this.maxReconnectAttempts = 10;
        this.currentReconnectAttempts = 0;

        this.maxRetriesPerMessage = 3;
        this.baseRetryDelay = 500;
        this.flushDebounceDelay = 300;
        this.flushRateLimit = 10;

        this.messageQueue = [];
        this.maxQueueLength = 100;
        this.queueTTL = 60000;
        this.queueSuspended = false;
        this.persistQueue = false;

        this.eventHandlers = {};
        this.queueEventHandlers = {};
        this.interceptors = {
            send: { handlers: [] },
            receive: { handlers: [] },
            queue: { handlers: [] },
        };

        // Fluent interceptor registration
        this.interceptors.send.use = fn => (this.interceptors.send.handlers.push(fn), this);
        this.interceptors.receive.use = fn => (this.interceptors.receive.handlers.push(fn), this);
        this.interceptors.queue.use = fn => (this.interceptors.queue.handlers.push(fn), this);
    }

    connect() {
        this.loadQueueFromStorage();

        let url = this.url;
        for (const fn of this.requestInterceptors) {
            const result = fn(url);
            if (result) url = result;
        }

        this.ws = new WebSocket(url, this.protocols);
        this.ws.binaryType = "arraybuffer";

        this.ws.onopen = (e) => {
            this.currentReconnectAttempts = 0;
            this._emitMetric({ event: "ws_open" });
            this.triggerEvent("open", e);
            this.flushMessageQueueDebounced();
        };

        this.ws.onmessage = (e) => {
            let data = e.data;
            let parsed = data;

            if (data instanceof ArrayBuffer) {
                try {
                    const text = new TextDecoder().decode(data);
                    parsed = JSON.parse(text);
                } catch {}
                this._emitMetric({ event: "ws_message_binary", rawSize: data.byteLength });
            } else {
                try {
                    parsed = JSON.parse(data);
                } catch {}
                this._emitMetric({ event: "ws_message", data: parsed });
            }

            for (const fn of this.interceptors.receive.handlers) {
                parsed = fn(parsed) ?? parsed;
            }

            this.triggerEvent("message", parsed, e.data);
        };

        this.ws.onerror = (e) => {
            this._emitMetric({ event: "ws_error", error: e });
            this.triggerEvent("error", e);
        };

        this.ws.onclose = (e) => {
            this._emitMetric({ event: "ws_close", code: e.code });
            this.triggerEvent("close", e);
            if (this.shouldReconnect && this.currentReconnectAttempts < this.maxReconnectAttempts) {
                this.currentReconnectAttempts++;
                setTimeout(() => this.connect(), this.reconnectInterval);
            }
        };
    }

    on(event, fn) {
        this.eventHandlers[event] = fn;
        return this;
    }

    triggerEvent(event, ...args) {
        this.eventHandlers[event]?.(...args);
    }

    send(message) {
        let msg = message;
        for (const fn of this.interceptors.send.handlers) {
            msg = fn(msg) ?? msg;
        }

        if (this.ws?.readyState === WebSocket.OPEN) {
            const payload = typeof msg === "object" ? JSON.stringify(msg) : msg;
            this.ws.send(payload);
            this._emitMetric({ event: "ws_send" });
            this.triggerEvent("messageSent", msg);
        } else {
            this.queueMessage(msg);
        }
    }

    queueMessage(message, priority = 0) {
        if (this.messageQueue.length >= this.maxQueueLength) {
            this.triggerQueueEvent("queue_full", { message });
            return;
        }

        const item = {
            message,
            priority,
            timestamp: Date.now(),
            retries: 0
        };

        // Insert by priority (higher first)
        let inserted = false;
        for (let i = 0; i < this.messageQueue.length; i++) {
            if (priority > this.messageQueue[i].priority) {
                this.messageQueue.splice(i, 0, item);
                inserted = true;
                break;
            }
        }
        if (!inserted) this.messageQueue.push(item);

        this.triggerQueueEvent("messageQueued", item);
        this.persistQueueToStorage();
        this.flushMessageQueueDebounced();
    }

    flushMessageQueueDebounced() {
        clearTimeout(this._flushTimer);
        this._flushTimer = setTimeout(() => this.flushMessageQueue(), this.flushDebounceDelay);
    }

    flushMessageQueue() {
        if (this.queueSuspended || this.ws?.readyState !== WebSocket.OPEN) return;

        const now = Date.now();
        this.messageQueue = this.messageQueue.filter(item => now - item.timestamp < this.queueTTL);

        const batch = this.messageQueue.splice(0, this.flushRateLimit);
        batch.forEach(item => {
            try {
                this.send(item.message);
                this.triggerQueueEvent("messageSent", item);
            } catch (err) {
                if (item.retries < this.maxRetriesPerMessage) {
                    item.retries++;
                    const delay = this.baseRetryDelay * (2 ** (item.retries - 1));
                    setTimeout(() => this.queueMessage(item.message, item.priority), delay);
                } else {
                    this.triggerQueueEvent("messageDropped", item);
                }
            }
        });

        this.persistQueueToStorage();
    }

    suspendQueue() { this.queueSuspended = true; }
    resumeQueue() { this.queueSuspended = false; this.flushMessageQueue(); }

    persistQueueToStorage() {
        if (!this.persistQueue) return;
        try {
            localStorage.setItem("rawfetch:wsQueue", JSON.stringify(this.messageQueue));
        } catch {}
    }

    loadQueueFromStorage() {
        if (!this.persistQueue) return;
        try {
            const raw = localStorage.getItem("rawfetch:wsQueue");
            if (raw) this.messageQueue = JSON.parse(raw);
        } catch {}
    }

    onQueue(event, fn) {
        this.queueEventHandlers[event] = fn;
    }

    triggerQueueEvent(event, payload) {
        this.queueEventHandlers[event]?.(payload);
        this._emitMetric({ event: `ws_queue_${event}`, payload });
    }

    _emitMetric(payload) {
        if (!this.metricsEnabled) return;
        this.metricsHandlers.forEach(fn => {
            try { fn({ ...payload, url: this.url }); } catch {}
        });
    }
}

/**
 * Powerful HTTP client with interceptors, retry, circuit breaker, cache, metrics
 */
class HTTPClient {
    constructor(baseURL = "", defaultOptions = {}) {
        this.baseURL = baseURL.endsWith("/") ? baseURL.slice(0, -1) : baseURL;
        this.defaultOptions = { ...DEFAULT_OPTIONS, ...defaultOptions };

        this.interceptors = {
            request: { handlers: [] },
            response: { handlers: [], errorHandlers: [] },
            timeout: { handlers: [] },
            metrics: { handlers: [] },
        };

        // Fluent API
        this.interceptors.request.use = fn => (this.interceptors.request.handlers.push(fn), this);
        this.interceptors.response.use = (fn, errFn) => {
            this.interceptors.response.handlers.push(fn);
            if (errFn) this.interceptors.response.errorHandlers.push(errFn);
            return this;
        };
        this.interceptors.timeout.use = fn => (this.interceptors.timeout.handlers.push(fn), this);
        this.interceptors.metrics.use = fn => (this.interceptors.metrics.handlers.push(fn), this);

        this._circuit = { state: "CLOSED", failureCount: 0, lastFailureTime: 0 };

        this.store = {
            pending: createPersistedStore("rawfetch:pending", 0),
            lastResponse: createPersistedStore("rawfetch:lastResponse", null),
            errors: createPersistedStore("rawfetch:errors", []),
        };

        this.cacheDefaults = { prefix: "rawfetch:cache:", ttl: 0 };
    }

    addStore(name, initialValue, { persist = false } = {}) {
        const key = `rawfetch:${name}`;
        const store = persist ? createPersistedStore(key, initialValue) : createStore(initialValue);
        this.store[name] = store;
        return store;
    }

    withCache({ prefix = this.cacheDefaults.prefix, ttl = 0 } = {}) {
        this.cacheDefaults = { prefix, ttl };
        return this;
    }

    clearCache(path) {
        try {
            localStorage.removeItem(this.cacheDefaults.prefix + encodeURIComponent(path));
        } catch {}
    }

    async request(method, path, data = null, opts = {}) {
        this.store.pending.update(n => n + 1);

        try {
            const cacheOpts = { ...this.cacheDefaults, ...(opts.cache || {}) };
            const fullUrl = this.baseURL + path;

            // Cache hit?
            if (method === "GET" && cacheOpts.ttl > 0) {
                const key = cacheOpts.prefix + encodeURIComponent(path);
                try {
                    const raw = localStorage.getItem(key);
                    if (raw) {
                        const { timestamp, body } = JSON.parse(raw);
                        if (Date.now() - timestamp < cacheOpts.ttl) {
                            return new ResponseWrapper({
                                ok: true,
                                status: 200,
                                headers: new Headers({ "Content-Type": "application/json" }),
                                json: async () => body,
                                text: async () => JSON.stringify(body),
                                clone: () => this,
                            }, { abort() {} });
                        }
                    }
                } catch {}
            }

            let url = fullUrl;
            let options = { ...this.defaultOptions, ...opts, method };

            // Circuit breaker
            const cb = options.circuitBreaker;
            if (cb?.enabled && this._circuit.state === "OPEN") {
                if (Date.now() - this._circuit.lastFailureTime < cb.recoveryTimeout) {
                    throw new CircuitOpenError(path);
                }
                this._circuit.state = "HALF_OPEN";
            }

            options.headers = { "Content-Type": "application/json", ...options.headers };
            if (data != null) {
                options.body = JSON.stringify(data);
            }

            // Request interceptors
            let req = { url, options };
            for (const fn of this.interceptors.request.handlers) {
                const result = await fn(req);
                if (result) req = result;
            }

            // Retry loop
            let attempt = 0;
            const maxAttempts = 1 + options.retries;

            while (attempt < maxAttempts) {
                const controller = new AbortController();
                const timeoutId = options.timeout > 0
                    ? setTimeout(() => controller.abort(), options.timeout)
                    : null;

                options.signal = controller.signal;

                let response;
                try {
                    response = await fetch(req.url, req.options);
                    clearTimeout(timeoutId);
                } catch (err) {
                    clearTimeout(timeoutId);
                    if (err.name === "AbortError") {
                        this.interceptors.timeout.handlers.forEach(fn => fn(err));
                    }
                    throw err;
                }

                const wrapper = new ResponseWrapper(response, controller);

                if (!wrapper.ok) {
                    const text = await wrapper.text().catch(() => "");
                    const httpErr = new HTTPError(response, text);

                    this.interceptors.response.errorHandlers.forEach(fn => fn(httpErr, wrapper));

                    if (cb?.enabled) {
                        this._circuit.failureCount++;
                        if (this._circuit.failureCount >= cb.failureThreshold) {
                            this._circuit.state = "OPEN";
                            this._circuit.lastFailureTime = Date.now();
                        }
                    }

                    if (attempt < options.retries) {
                        attempt++;
                        const delay = options.backoffStrategy === "exponential"
                            ? options.retryDelay * (options.backoffFactor ** (attempt - 1))
                            : options.retryDelay * attempt;
                        await new Promise(r => setTimeout(r, delay));
                        continue;
                    }

                    throw httpErr;
                }

                // Success → reset circuit if half-open
                if (cb?.enabled && this._circuit.state === "HALF_OPEN") {
                    this._circuit = { state: "CLOSED", failureCount: 0, lastFailureTime: 0 };
                }

                // Response interceptors
                let finalRes = wrapper;
                for (const fn of this.interceptors.response.handlers) {
                    finalRes = (await fn(finalRes)) || finalRes;
                }

                this.store.lastResponse.set(finalRes);

                // Cache write
                if (method === "GET" && cacheOpts.ttl > 0) {
                    try {
                        const cloned = finalRes.clone();
                        const body = await cloned.json();
                        const key = cacheOpts.prefix + encodeURIComponent(path);
                        localStorage.setItem(key, JSON.stringify({ timestamp: Date.now(), body }));
                    } catch {}
                }

                return finalRes;
            }
        } catch (err) {
            this.store.errors.update(arr => [...arr, err]);
            throw err;
        } finally {
            this.store.pending.update(n => n - 1);
        }
    }

    get(path, params = {}, opts = {}) {
        const qs = Object.keys(params).length ? "?" + buildQuery(params).join("&") : "";
        return this.request("GET", path + qs, null, opts);
    }

    post(path, data, opts = {}) { return this.request("POST", path, data, opts); }
    put(path, data, opts = {}) { return this.request("PUT", path, data, opts); }
    patch(path, data, opts = {}) { return this.request("PATCH", path, data, opts); }
    delete(path, data = null, opts = {}) { return this.request("DELETE", path, data, opts); }

    ws(path, protocols = []) {
        const wsUrl = this.baseURL.replace(/^https?/, protocol => protocol === "https" ? "wss" : "ws") + path;
        return new WebSocketClient(wsUrl, protocols, {
            metricsEnabled: this.defaultOptions.metricsEnabled,
            metricsHandlers: this.interceptors.metrics.handlers,
        });
    }

    _emitMetric(payload) {
        if (!this.defaultOptions.metricsEnabled) return;
        this.interceptors.metrics.handlers.forEach(fn => {
            try { fn(payload); } catch {}
        });
    }
}

// Export everything
export {
    HTTPClient,
    WebSocketClient,
    createStore,
    createPersistedStore,
    HTTPError,
    CircuitOpenError,
};

// Optional: default export
export default {
    HTTPClient,
    WebSocketClient,
    createStore,
    createPersistedStore,
    HTTPError,
    CircuitOpenError,
};
