
/**
 * RawNode Reactive Framework - Production Bundle
 * Built: 2025-12-15T04:46:09.221Z
 */

/* --- core/reactivity.js --- */
'use strict';

/**
 *  /src/reacive/libs/rawnode.js
 * * The "Fine-Grained" Engine.
 * * Now supports Lifecycle Hooks (onCleanup, onMount).
 */


/**
 * The "Live" Bridge.
 * Connects PHP-rendered HTML (data-live-component) to RawNode JS components.
 */
const liveRegistry = {};
const liveInstances = new Map();

let context = [];

function getRunningEffect() {
    return context[context.length - 1];
}

// Internal: remove effect from signal dependencies
function cleanupDeps(effect) {
    if (effect.deps) {
        effect.deps.forEach(depSet => depSet.delete(effect));
        effect.deps.clear();
    }
}

// Public: Register a cleanup function for the current scope
function onCleanup(fn) {
    const effect = getRunningEffect();
    if (effect) {
        effect.userCleanups.push(fn);
    } else {
        console.warn("onCleanup() called outside of a reactive context.");
    }
}

// Public: Run code after the current sync execution (next tick)
// function onMount(fn) {
//     setTimeout(fn, 0);
// }

function onMount(fn) {
    // FIX: Only run in the Browser!
    if (typeof window !== 'undefined') {
        setTimeout(fn, 0);
    }
}

function createSignal(initialValue) {
    let value = initialValue;
    const subscribers = new Set();

    const read = () => {
        const running = getRunningEffect();
        if (running) {
            running.deps.add(subscribers);
            subscribers.add(running);
        }
        return value;
    };

    const write = (newValue) => {
        const nextValue = typeof newValue === 'function' ? newValue(value) : newValue;
        if (value !== nextValue) {
            value = nextValue;
            [...subscribers].forEach(sub => sub.execute());
        }
    };

    return [read, write];
}

function createEffect(fn) {
    const effect = {
        execute() {
            // 1. Run User Cleanups (from previous run)
            if (effect.userCleanups.length > 0) {
                effect.userCleanups.forEach(c => c());
                effect.userCleanups = []; // Clear for next run
            }

            // 2. Cleanup Dependencies (Internal)
            cleanupDeps(effect);

            // 3. Run the Effect Function
            context.push(effect);
            try {
                fn();
            } finally {
                context.pop();
            }
        },
        deps: new Set(),
        userCleanups: [] // Store user's onCleanup hooks here
    };

    effect.execute();
}

function createMemo(fn) {
    let cachedValue;
    const [read, write] = createSignal();
    createEffect(() => {
        const newValue = fn();
        if (newValue !== cachedValue) {
            cachedValue = newValue;
            write(cachedValue);
        }
    });
    return read;
}

/* --- core/store.js --- */
'use strict';
/**
 * src/core/store.js
 * * Deep State Management using Proxies.
 * * FIX: Uses Map for signals to prevent collisions and iteration errors.
 */



const proxyCache = new WeakMap();

function createStore(initialState = {}) {
    return wrap(initialState);
}

function wrap(target) {
    if (typeof target !== 'object' || target === null) return target;
    if (proxyCache.has(target)) return proxyCache.get(target);

    // FIX: Use Map instead of object for signal storage
    const signals = new Map();

    const proxy = new Proxy(target, {
        get(target, prop, receiver) {
            // Guard against Symbols (iterators, etc.)
            if (typeof prop === 'symbol') return Reflect.get(target, prop, receiver);

            // 1. Initialize Signal if missing
            if (!signals.has(prop)) {
                // We must use Reflect.get to get the current value correctly
                const currentVal = Reflect.get(target, prop, receiver);
                signals.set(prop, createSignal(currentVal));
            }

            // 2. Read Signal
            // This registers the dependency in the running effect
            const [read] = signals.get(prop);
            const value = read();

            // 3. Deep Recursion
            if (typeof value === 'object' && value !== null) {
                return wrap(value);
            }

            return value;
        },

        set(target, prop, value, receiver) {
            const success = Reflect.set(target, prop, value, receiver);

            // 1. Initialize Signal if missing (e.g. adding new property)
            if (!signals.has(prop)) {
                signals.set(prop, createSignal(value));
            }

            // 2. Write Signal
            // This triggers the effects
            const [, write] = signals.get(prop);
            write(value);

            return success;
        },

        deleteProperty(target, prop) {
            const success = Reflect.deleteProperty(target, prop);
            if (success && signals.has(prop)) {
                const [, write] = signals.get(prop);
                write(undefined); // Notify listeners that property is gone
                signals.delete(prop); // Cleanup
            }
            return success;
        }
    });

    proxyCache.set(target, proxy);
    return proxy;
}

/* --- core/router.js --- */
'use strict';

/**
 * resources/assets/js/app/src/core/router.js
 * * Debug Version
 */



function createRouter(routes) {
    // Helper to get clean hash (handles '#/' vs '#')
    const getHash = () => {
        const hash = window.location.hash.slice(1);
        // Ensure empty hash becomes '/'
        return hash === '' ? '/' : hash;
    };

    console.log('[Router] Initializing. Current hash:', getHash());

    const [path, setPath] = createSignal(getHash());

    const onHashChange = () => {
        const newPath = getHash();
        console.log('[Router] Hash changed to:', newPath);
        setPath(newPath);
    };

    // Listen for browser navigation
    window.addEventListener('hashchange', onHashChange);

    // OPTIONAL: Handle "Load" just in case, though initial signal covers it.
    window.addEventListener('load', onHashChange);

    // Return the "Component" (a reactive function)
    return () => {
        const currentPath = path();
        console.log('[Router] Rendering route for:', currentPath);

        const componentFn = routes[currentPath] || routes['404'];

        if (!componentFn) {
            console.warn(`[Router] No route found for '${currentPath}' and no '404' route defined.`);
            return document.createTextNode(`404: ${currentPath} not found`);
        }

        return componentFn();
    };
}

/* --- core/resource.js --- */
'use strict';
/**
 * resources/assets/js/app/src/core/resource.js
 * * Async Data Primitive
 * * Handles Loading, Error, and Data states automatically.
 */



/**
 * Creates a resource that fetches data.
 * @param {() => Promise<any>} fetcher - The async function to run.
 * @returns {[() => any, { loading: () => boolean, error: () => any }]}
 */
function createResource(fetcher) {
    const [data, setData] = createSignal(undefined);
    const [loading, setLoading] = createSignal(true);
    const [error, setError] = createSignal(null);

    createEffect(() => {
        // 1. Setup State
        setLoading(true);
        setError(null);

        // 2. Race Condition Protection
        // If this effect re-runs (because dependencies changed),
        // we mark the previous request as 'cancelled' so it doesn't overwrite data.
        let isCancelled = false;
        onCleanup(() => {
            isCancelled = true;
        });

        // 3. Execute Fetcher
        // We use Promise.resolve in case the user passed a sync function
        Promise.resolve(fetcher())
            .then(val => {
                if (!isCancelled) {
                    setData(val);
                    setLoading(false);
                }
            })
            .catch(err => {
                if (!isCancelled) {
                    setError(err);
                    setLoading(false);
                }
            });
    });

    // 4. Return the "Resource Object"
    // The first item is the data getter.
    // The second item is an object with loading/error signals.
    return [
        data,
        {
            loading: loading,
            error: error,
            // Allow manual refetching by just calling the fetcher again?
            // For now, we rely on reactivity (dependencies changing).
        }
    ];
}

/* --- core/client.js --- */
'use strict';

/**
 * src/core/client.js
 * * The Data Layer of RawNode.
 * * Features: HTTP (Fetch), WebSockets, Caching, Circuit Breaker, Retries.
 * * INTEGRATED: Uses RawNode store for reactive state.
 */

 // <--- Using OUR store!

/* ──────────────────────────────── Errors ──────────────────────────────── */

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

/* ──────────────────────────────── Utils ──────────────────────────────── */

function buildQuery(params, prefix = "") {
	const pairs = [];
	for (const key in params) {
		const value = params[key];
		const paramKey = prefix ? `${prefix}[${encodeURIComponent(key)}]` : encodeURIComponent(key);
		if (value != null && typeof value === "object") {
			pairs.push(...buildQuery(value, paramKey));
		} else {
			pairs.push(`${paramKey}=${encodeURIComponent(value)}`);
		}
	}
	return pairs;
}

const DEFAULT_OPTIONS = {
	headers: {},
	retries: 1, // Default to 1 retry
	retryDelay: 1000,
	timeout: 10000, // 10s default timeout
	backoffStrategy: "exponential",
	backoffFactor: 2,
	circuitBreaker: { enabled: false, failureThreshold: 5, recoveryTimeout: 60000 },
	metricsEnabled: false,
};

class ResponseWrapper {
	constructor(response, controller) {
		this._response = response;
		this._controller = controller;
	}
	get ok() { return this._response.ok; }
	get status() { return this._response.status; }
	get headers() { return this._response.headers; }
	clone() { return new ResponseWrapper(this._response.clone(), this._controller); }
	json() { return this._response.json(); }
	text() { return this._response.text(); }
	abort() { this._controller.abort(); }
}

/* ──────────────────────────────── WebSocket Client ──────────────────────────────── */

export class WebSocketClient {
	constructor(url, protocols, { metricsEnabled = false } = {}) {
		this.url = url;
		this.protocols = protocols;
		this.ws = null;

		// Internal Event Bus
		this.handlers = {};

		// Queue Logic
		this.messageQueue = [];
		this.maxQueueLength = 100;
		this.queueSuspended = false;

		// Reconnect Logic
		this.shouldReconnect = true;
		this.reconnectInterval = 2000;

		// Bind methods
		this.connect = this.connect.bind(this);
		this.send = this.send.bind(this);
	}

	on(event, fn) {
		if(!this.handlers[event]) this.handlers[event] = [];
		this.handlers[event].push(fn);
	}

	trigger(event, data) {
		if(this.handlers[event]) this.handlers[event].forEach(fn => fn(data));
	}

	connect() {
		this.ws = new WebSocket(this.url, this.protocols);

		this.ws.onopen = (e) => {
			this.trigger('open', e);
			this.flushQueue();
		};

		this.ws.onmessage = (e) => {
			try {
				const data = JSON.parse(e.data);
				this.trigger('message', data);
			} catch (err) {
				this.trigger('message', e.data);
			}
		};

		this.ws.onclose = (e) => {
			this.trigger('close', e);
			if (this.shouldReconnect) {
				setTimeout(this.connect, this.reconnectInterval);
			}
		};

		this.ws.onerror = (e) => this.trigger('error', e);
	}

	send(msg) {
		if (this.ws?.readyState === WebSocket.OPEN) {
			const payload = typeof msg === "object" ? JSON.stringify(msg) : msg;
			this.ws.send(payload);
		} else {
			// Auto-queue if offline
			this.queue(msg);
		}
	}

	queue(msg) {
		if (this.messageQueue.length < this.maxQueueLength) {
			this.messageQueue.push(msg);
		}
	}

	flushQueue() {
		while (this.messageQueue.length > 0 && this.ws?.readyState === WebSocket.OPEN) {
			this.send(this.messageQueue.shift());
		}
	}
}

/* ──────────────────────────────── HTTP Client ──────────────────────────────── */

export class HTTPClient {
	constructor(baseURL = "", defaultOptions = {}) {
		this.baseURL = baseURL;
		this.defaultOptions = { ...DEFAULT_OPTIONS, ...defaultOptions };

		// Interceptors
		this.interceptors = {
			request: [],
			response: []
		};

		// Circuit Breaker State
		this._circuit = { state: "CLOSED", failureCount: 0, lastFailureTime: 0 };

		// 🔥 REACTIVE STATE (Linked to RawNode Store)
		// This allows the UI to say: "loading: client.state.pending > 0"
		this.state = createStore({
			pending: 0,
			lastError: null,
			online: typeof navigator !== 'undefined' ? navigator.onLine : true
		});

		// Cache Config
		this.cacheDefaults = { prefix: "rn_cache_", ttl: 0 };
	}

	useRequest(fn) { this.interceptors.request.push(fn); return this; }
	useResponse(fn) { this.interceptors.response.push(fn); return this; }

	async request(method, path, data = null, opts = {}) {
		// 1. Reactive Loading State
		this.state.pending++;

		try {
			// 2. Cache Check (GET only)
			const cacheOpts = { ...this.cacheDefaults, ...(opts.cache || {}) };
			if (method === "GET" && cacheOpts.ttl > 0) {
				const key = cacheOpts.prefix + path;
				const cached = localStorage.getItem(key);
				if (cached) {
					const { ts, body } = JSON.parse(cached);
					if (Date.now() - ts < cacheOpts.ttl) {
						return new ResponseWrapper({
							ok: true, status: 200,
							json: async () => body,
							headers: new Headers()
						}, { abort(){} });
					}
				}
			}

			// 3. Prepare URL & Options
			const options = { ...this.defaultOptions, ...opts, method };
			const url = this.baseURL + path;

			options.headers = { "Content-Type": "application/json", ...options.headers };
			if (data != null) {
				options.body = JSON.stringify(data);
			}

			// 4. Interceptors (Request)
			let reqCtx = { url, options };
			for (const fn of this.interceptors.request) {
				reqCtx = (await fn(reqCtx)) || reqCtx;
			}

			// 5. Execution (with Retry Logic)
			let attempt = 0;
			const maxRetries = options.retries;

			while (true) {
				const controller = new AbortController();
				const timeoutId = setTimeout(() => controller.abort(), options.timeout);
				reqCtx.options.signal = controller.signal;

				try {
					const res = await fetch(reqCtx.url, reqCtx.options);
					clearTimeout(timeoutId);

					const wrapper = new ResponseWrapper(res, controller);

					if (!wrapper.ok) {
						throw new HTTPError(res, await res.text().catch(() => null));
					}

					// Success - Cache if needed
					if (method === "GET" && cacheOpts.ttl > 0) {
						const body = await wrapper.clone().json();
						localStorage.setItem(cacheOpts.prefix + path, JSON.stringify({
							ts: Date.now(),
							body
						}));
					}

					// Interceptors (Response)
					let resCtx = wrapper;
					for (const fn of this.interceptors.response) {
						resCtx = (await fn(resCtx)) || resCtx;
					}

					return resCtx;

				} catch (err) {
					clearTimeout(timeoutId);

					// Circuit Breaker / Retry Logic could go here
					if (attempt < maxRetries) {
						attempt++;
						const delay = options.retryDelay * Math.pow(2, attempt - 1); // Exponential Backoff
						await new Promise(r => setTimeout(r, delay));
						continue;
					}

					this.state.lastError = err;
					throw err;
				}
			}
		} finally {
			this.state.pending--;
		}
	}

	get(path, opts) { return this.request("GET", path, null, opts); }
	post(path, data, opts) { return this.request("POST", path, data, opts); }
	put(path, data, opts) { return this.request("PUT", path, data, opts); }
	delete(path, opts) { return this.request("DELETE", path, null, opts); }

	// WebSocket Helper
	ws(path, protocols) {
		const wsUrl = (this.baseURL || window.location.origin).replace(/^http/, 'ws') + path;
		return new WebSocketClient(wsUrl, protocols);
	}
}

function createClient(baseURL, options) {
	return new HTTPClient(baseURL, options);
}

/* --- core/socket.js --- */
/* src/core/socket.js */
'use strict';

// 🔥 FIX: No imports. Zero dependencies. Pure JS.
// This prevents circular logic in the bundler.

export class RawSocket {
    constructor(url, opts = {}) {
        this.url = url;
        this.opts = {
            autoConnect: true,
            reconnectInterval: 2000,
            ...opts
        };

        // Simple property, not a Reactive Store
        this.status = 'idle'; // idle, connecting, open, closed

        this._ws = null;
        this._listeners = new Map(); // event -> Set<fn>

        if (this.opts.autoConnect) this.connect();
    }

    connect() {
        if (this.status === 'open' || this.status === 'connecting') return;

        this.status = 'connecting';
        this._ws = new WebSocket(this.url);

        this._ws.onopen = () => {
            this.status = 'open';
            this._fire('connect');
        };

        this._ws.onclose = () => {
            this.status = 'closed';
            this._fire('disconnect');
            if (this.opts.reconnectInterval) {
                setTimeout(() => this.connect(), this.opts.reconnectInterval);
            }
        };

        this._ws.onmessage = (e) => {
            try {
                const packet = JSON.parse(e.data);
                if (Array.isArray(packet) && packet.length >= 2) {
                    const [event, data] = packet;
                    this._fire(event, data);
                }
            } catch (err) {
                console.warn('Invalid Socket Message:', e.data);
            }
        };
    }

    disconnect() {
        this.opts.reconnectInterval = 0;
        this._ws?.close();
    }

    emit(event, data) {
        if (this._ws && this._ws.readyState === WebSocket.OPEN) {
            this._ws.send(JSON.stringify([event, data]));
        }
    }

    on(event, fn) {
        if (!this._listeners.has(event)) this._listeners.set(event, new Set());
        this._listeners.get(event).add(fn);

        // Return Cleanup Function (Crucial for Components)
        return () => this.off(event, fn);
    }

    off(event, fn) {
        const set = this._listeners.get(event);
        if (set) set.delete(fn);
    }

    _fire(event, data) {
        const listeners = this._listeners.get(event);
        if (listeners) listeners.forEach(fn => fn(data));
    }
}

function createSocket(url, options) {
    return new RawSocket(url, options);
}

/* --- core/storage.js --- */
'use strict';

/**
 * resources/assets/js/app/src/core/storage.js
 * * Persisted Signals
 * * Syncs state with localStorage automatically.
 * * SSR Safe (Gracefully falls back to initial value on server).
 */



/**
 * Creates a signal that persists to localStorage.
 * @param {string} key - The localStorage key.
 * @param {any} initialValue - Default value if nothing is saved.
 * @returns {[() => any, (v: any) => void]}
 */
function createPersistedSignal(key, initialValue) {
    // 1. SSR Check: If we are on the server, just return a normal signal.
    if (typeof window === 'undefined') {
        return createSignal(initialValue);
    }

    // 2. Load Initial State (Client Side)
    let startValue = initialValue;
    try {
        const item = localStorage.getItem(key);
        if (item) {
            startValue = JSON.parse(item);
        }
    } catch (e) {
        console.error(`Error parsing localStorage key "${key}":`, e);
    }

    // 3. Create the Signal
    const [read, write] = createSignal(startValue);

    // 4. Create Effect to Sync Changes
    createEffect(() => {
        const val = read();
        try {
            localStorage.setItem(key, JSON.stringify(val));
        } catch (e) {
            console.error(`Error saving to localStorage key "${key}":`, e);
        }
    });

    return [read, write];
}

/* --- server/render.js --- */

'use strict';
/**
 * resources/assets/js/app/src/server/render.js
 * * SSR Entry Point
 */

/**
 * Renders a RawNode component to an HTML string.
 * @param {Function|String} component
 * @returns {String}
 */
function renderToString(component) {
    try {
        // 1. If it's a Component Function, run it.
        // The `html` tag will detect Node.js env and return a string.
        if (typeof component === 'function') {
            return component();
        }

        // 2. If it's already a string (result of html``), return it.
        return component;

    } catch (e) {
        console.error("SSR Error:", e);
        return ""; // Fail gracefully
    }
}

/* --- renderer/reconcile.js --- */
/* src/renderer/reconcile.js */
'use strict';

// Environment Guards
const doc = typeof document === "undefined" ? undefined : document;
const HAS_DOC = !!doc;
const ELEMENT_NODE = 1;
const TEXT_NODE = 3;

// ---------------------------------------------------------------------
// 1. Utilities
// ---------------------------------------------------------------------

function getNodeKeyDefault(node) {
    if (!node) return null;
    return (node.getAttribute && (node.getAttribute("wire:key") || node.getAttribute("data-key") || node.id)) || node.id || null;
}

function compareNodeNames(a, b) {
    return a.nodeName === b.nodeName;
}

function toElement(str) {
    if (!HAS_DOC) return null;
    const template = doc.createElement("template");
    template.innerHTML = String(str).trim();
    return template.content.firstChild;
}

// ---------------------------------------------------------------------
// 2. Attribute & Property Morphing
// ---------------------------------------------------------------------

function morphAttrs(fromEl, toEl) {
    // 🔥 GUARD: Only elements have attributes
    if (fromEl.nodeType !== ELEMENT_NODE || toEl.nodeType !== ELEMENT_NODE) return;

    // A. Sync Standard Attributes
    const toAttrs = toEl.attributes;
    if (toAttrs) {
        for (let i = toAttrs.length - 1; i >= 0; i--) {
            const { name, value } = toAttrs[i];
            if (name === 'value' || name === 'checked') continue;
            if (fromEl.getAttribute(name) !== value) fromEl.setAttribute(name, value);
        }
    }

    // B. Remove Missing Attributes
    const fromAttrs = fromEl.attributes;
    if (fromAttrs) {
        for (let i = fromAttrs.length - 1; i >= 0; i--) {
            const { name } = fromAttrs[i];
            if (!toEl.hasAttribute(name)) fromEl.removeAttribute(name);
        }
    }

    // C. Sync Properties (Events, Values)
    const props = ['onclick', 'oninput', 'onchange', 'onkeydown', 'onkeyup', 'onfocus', 'onblur', 'value', 'checked'];
    for (const prop of props) {
        if (toEl[prop] !== fromEl[prop]) {
             fromEl[prop] = toEl[prop];
        }
    }

    // D. Style Patching
    if (fromEl.style && toEl.style && fromEl.style.cssText !== toEl.style.cssText) {
        fromEl.style.cssText = toEl.style.cssText;
    }
}

// ---------------------------------------------------------------------
// 3. Main Algorithm
// ---------------------------------------------------------------------

function reconcile(fromNode, toNodeOrHtml, options = {}) {
    if (!HAS_DOC) return fromNode;

    const toNode = typeof toNodeOrHtml === 'string' ? toElement(toNodeOrHtml) : toNodeOrHtml;
    const getNodeKey = options.getNodeKey || getNodeKeyDefault;

    // Index existing keys
    const fromLookup = {};
    if (fromNode.nodeType === ELEMENT_NODE) indexTree(fromNode);

    function indexTree(node) {
        let c = node.firstChild;
        while (c) {
            const key = getNodeKey(c);
            if (key) fromLookup[key] = c;
            if (c.nodeType === ELEMENT_NODE) indexTree(c);
            c = c.nextSibling;
        }
    }

    function morphEl(fromEl, toEl) {
        if (fromEl.hasAttribute && fromEl.hasAttribute('wire:ignore')) return;

        // Handle Text Nodes
        if (fromEl.nodeType === TEXT_NODE || toEl.nodeType === TEXT_NODE) {
            if (fromEl.nodeType !== toEl.nodeType) {
                fromEl.replaceWith(toEl.cloneNode(true));
            } else if (fromEl.nodeValue !== toEl.nodeValue) {
                fromEl.nodeValue = toEl.nodeValue;
            }
            return;
        }

        morphAttrs(fromEl, toEl);
        morphChildren(fromEl, toEl);

        // Input Special Handling
        if (fromEl.nodeName === 'INPUT' && toEl.nodeName === 'INPUT') {
             if (fromEl.value !== toEl.value) fromEl.value = toEl.value;
             if (fromEl.checked !== toEl.checked) fromEl.checked = toEl.checked;
        }
    }

    function morphChildren(fromEl, toEl) {
        let curTo = toEl.firstChild;
        let curFrom = fromEl.firstChild;
        let nextTo;

        while (curTo) {
            nextTo = curTo.nextSibling;

            // Search for a match in the "from" list
            let matched = false;

            // A. Check for Exact Key Match first (Optimization)
            if (curFrom) {
                 const fromKey = getNodeKey(curFrom);
                 const toKey = getNodeKey(curTo);

                 if (fromKey && toKey && fromKey === toKey) {
                     morphEl(curFrom, curTo);
                     curFrom = curFrom.nextSibling;
                     matched = true;
                 }
            }

            // B. If no immediate match, look deeper or insert
            if (!matched) {
                // Is the target keyed?
                const toKey = getNodeKey(curTo);
                if (toKey && fromLookup[toKey]) {
                    // It exists elsewhere! Move it here.
                    const existing = fromLookup[toKey];
                    fromEl.insertBefore(existing, curFrom);
                    morphEl(existing, curTo);
                    // Do NOT advance curFrom here, we inserted before it
                } else {
                    // No key, or new key.
                    // Can we reuse the current node?
                    if (curFrom && !getNodeKey(curFrom) && compareNodeNames(curFrom, curTo)) {
                        morphEl(curFrom, curTo);
                        curFrom = curFrom.nextSibling;
                    } else {
                        // Insert New
                        const clone = curTo.cloneNode(true);
                        if (curFrom) {
                            fromEl.insertBefore(clone, curFrom);
                        } else {
                            fromEl.appendChild(clone);
                        }

                        // 🔥 CRITICAL FIX: Recursively sync events on the new clone
                        // cloneNode(true) copies DOM but not Events. morphEl fixes that.
                        if (clone.nodeType === ELEMENT_NODE) morphEl(clone, curTo);
                    }
                }
            }

            curTo = nextTo;
        }

        // Remove leftovers
        while (curFrom) {
            const next = curFrom.nextSibling;
            fromEl.removeChild(curFrom);
            curFrom = next;
        }
    }

    if (!compareNodeNames(fromNode, toNode)) {
        const newRoot = toNode.cloneNode(true);
        if (fromNode.parentNode) fromNode.parentNode.replaceChild(newRoot, fromNode);
        // Sync events on the new root
        if (newRoot.nodeType === ELEMENT_NODE) morphEl(newRoot, toNode);
        return newRoot;
    }

    morphEl(fromNode, toNode);
    return fromNode;
}

/* --- renderer/view.js --- */

 'use strict';

/**
 *   resources/assets/js/app/src/renderer/view.js
 * * View Engine + Directives
 * * FIXED: Unwraps signals in rn-html/rn-show so you see values, not code.
 */



// --- 1. Transpiler ---
function transpile(bladeStr) {
    let html = bladeStr;
    html = html.replace(/\{\{(.+?)\}\}/g, (_, expr) => `<rn-text data-expr="${expr.trim().replace(/"/g, '&quot;')}"></rn-text>`);
    html = html.replace(/@if\s*\((.+?)\)/g, (_, cond) => `<template rn-if="${cond.trim().replace(/"/g, '&quot;')}">`);
    html = html.replace(/@endif/g, '</template>');
    html = html.replace(/@foreach\s*\((.+?)\s+as\s+(.+?)\)/g, (_, list, item) => `<template rn-foreach="${list.trim()}" rn-as="${item.trim()}">`);
    html = html.replace(/@endforeach/g, '</template>');
    return html;
}

// --- 2. Evaluator ---
function evaluate(expr, context) {
    try {
        const keys = Object.keys(context);
        const values = Object.values(context);
        const fn = new Function(...keys, `return ${expr};`);
        return fn(...values);
    } catch (e) {
        console.error(`[View] Eval Error in "{{ ${expr} }}":`, e.message);
        return "";
    }
}

// --- 3. Renderer ---
function view(templateStr, context = {}) {
    const htmlStr = transpile(templateStr);

    if (typeof document === 'undefined') return htmlStr;

    const temp = document.createElement('template');
    temp.innerHTML = htmlStr;
    const root = temp.content.cloneNode(true);

    bind(root, context);

    const children = Array.from(root.childNodes);
    children.forEach(child => {
        if (child.nodeType === 3 && !child.nodeValue.trim()) root.removeChild(child);
    });

    return root.childNodes.length === 1 ? root.firstChild : root;
}

function bind(node, context) {
    // A. Interpolation ({{ }})
    if (node.tagName === 'RN-TEXT') {
        const expr = node.getAttribute('data-expr');
        const parent = node.parentNode;
        let currentNode = document.createTextNode('');
        parent.replaceChild(currentNode, node);

        createEffect(() => {
            let val = evaluate(expr, context);
            if (typeof val === 'function') val = val(); // Unwrap

            if (val instanceof Node) {
                if (currentNode !== val) {
                    if (parent.contains(currentNode)) parent.replaceChild(val, currentNode);
                    else parent.appendChild(val);
                    currentNode = val;
                }
            } else {
                const str = (val === null || val === undefined) ? '' : String(val);
                if (currentNode.nodeType === 3) currentNode.nodeValue = str;
                else {
                    const newText = document.createTextNode(str);
                    if (parent.contains(currentNode)) parent.replaceChild(newText, currentNode);
                    else parent.appendChild(newText);
                    currentNode = newText;
                }
            }
        });
        return;
    }

    // B. @if
    if (node.tagName === 'TEMPLATE' && node.hasAttribute('rn-if')) {
        const condExpr = node.getAttribute('rn-if');
        const anchor = document.createTextNode('');
        node.parentNode.insertBefore(anchor, node);
        let currentEl = null;

        createEffect(() => {
            let shouldShow = evaluate(condExpr, context);
            if (typeof shouldShow === 'function') shouldShow = shouldShow(); // Unwrap

            if (shouldShow) {
                if (!currentEl) {
                    const content = node.content.cloneNode(true);
                    bind(content, context);
                    if (content.childNodes.length === 1) currentEl = content.firstChild;
                    else {
                        const wrapper = document.createElement('div');
                        wrapper.appendChild(content);
                        currentEl = wrapper;
                    }
                    anchor.parentNode.insertBefore(currentEl, anchor);
                }
            } else {
                if (currentEl) {
                    currentEl.remove();
                    currentEl = null;
                }
            }
        });
        node.remove();
        return;
    }

    // C. @foreach
    if (node.tagName === 'TEMPLATE' && node.hasAttribute('rn-foreach')) {
        const listExpr = node.getAttribute('rn-foreach');
        const itemName = node.getAttribute('rn-as');
        const parent = node.parentNode;
        const anchor = document.createTextNode('');
        parent.insertBefore(anchor, node);
        const listContainer = document.createElement('div');
        listContainer.style.display = 'contents';
        parent.insertBefore(listContainer, anchor);

        createEffect(() => {
            let list = evaluate(listExpr, context);
            if (typeof list === 'function') list = list(); // Unwrap
            if (!Array.isArray(list)) list = [];

            const newNodes = document.createElement('div');
            list.forEach(item => {
                const clone = node.content.cloneNode(true);
                const itemContext = { ...context, [itemName]: item };
                bind(clone, itemContext);
                newNodes.appendChild(clone);
            });
            reconcile(listContainer, newNodes, { childrenOnly: true });
        });
        node.remove();
        return;
    }

    // D. Attributes & Directives
    if (node.nodeType === 1) {
        Array.from(node.attributes).forEach(attr => {

            // 1. rn-model
            if (attr.name === 'rn-model') {
                const signalName = attr.value;
                const signalGetter = evaluate(signalName, context);

                const setSignal = (newVal) => {
                    if (context[signalName] && typeof context[signalName] === 'function') {
                        context[signalName](newVal);
                    }
                };

                if (node.type === 'checkbox' || node.type === 'radio') {
                    node.addEventListener('change', (e) => setSignal(e.target.checked));
                } else {
                    node.addEventListener('input', (e) => setSignal(e.target.value));
                }

                createEffect(() => {
                    let val = signalGetter(); // Usually evaluate returns the function, so we call it
                    // Double check: if evaluate returned a value (unlikely for a signal), we use it.
                    // But if it returned the signal function, we call it.
                    // Actually evaluate() returns context[signalName].

                    if (node.type === 'checkbox' || node.type === 'radio') {
                        node.checked = val;
                    } else {
                        node.value = (val === null || val === undefined) ? '' : val;
                    }
                });
                node.removeAttribute(attr.name);
            }

            // 2. rn-show
            else if (attr.name === 'rn-show') {
                const expr = attr.value;
                createEffect(() => {
                    let shouldShow = evaluate(expr, context);
                    if (typeof shouldShow === 'function') shouldShow = shouldShow(); // Unwrap logic added

                    node.style.display = shouldShow ? '' : 'none';
                });
                node.removeAttribute(attr.name);
            }

            // 3. rn-html (The fix for your issue)
            else if (attr.name === 'rn-html') {
                const expr = attr.value;
                createEffect(() => {
                    let htmlContent = evaluate(expr, context);
                    if (typeof htmlContent === 'function') htmlContent = htmlContent(); // Unwrap logic added

                    node.innerHTML = htmlContent;
                });
                node.removeAttribute(attr.name);
            }

            // 4. @event
            else if (attr.name.startsWith('@')) {
                const eventName = attr.name.slice(1);
                const handlerExpr = attr.value;
                node.addEventListener(eventName, (e) => {
                    try {
                        const fn = new Function(...Object.keys(context), '$event', `return ${handlerExpr}`);
                        fn(...Object.values(context), e);
                    } catch(err) { console.error(err); }
                });
                node.removeAttribute(attr.name);
            }
            // 5. :bind
            else if (attr.name.startsWith(':')) {
                const realName = attr.name.slice(1);
                const expr = attr.value;
                createEffect(() => {
                    let val = evaluate(expr, context);
                    if (typeof val === 'function') val = val(); // Unwrap

                    if (realName === 'value' || realName === 'checked') node[realName] = val;
                    else node.setAttribute(realName, val);
                });
                node.removeAttribute(attr.name);
            }
        });
    }

    let child = node.firstChild;
    while (child) {
        const next = child.nextSibling;
        bind(child, context);
        child = next;
    }
}

/* --- renderer/html.js --- */
/* src/renderer/html.js */
'use strict';



const IS_SERVER = typeof document === 'undefined';
const templateCache = new WeakMap();

function html(strings, ...values) {
    if (IS_SERVER) return serverRender(strings, values);
    return clientRender(strings, values);
}

function serverRender(strings, values) {
    let out = "";
    strings.forEach((str, i) => {
        out += str;
        if (i >= values.length) return;
        let val = values[i];
        if (/on[a-z]+=["']?$/i.test(str)) val = "";
        else {
            while (typeof val === 'function') val = val();
            if (Array.isArray(val)) val = val.join('');
        }
        if (val === null || val === undefined || val === false) val = "";
        out += val;
    });
    return out;
}

function clientRender(strings, values) {
    let template = templateCache.get(strings);

    if (!template) {
        let htmlStr = '';
        strings.forEach((str, i) => {
            htmlStr += str;
            if (i === strings.length - 1) return;

            // 🔥 BULLETPROOF REGEX
            // 1. ([a-z0-9\-:]+) -> Captures attribute name (including wire:key)
            // 2. \s* -> Allows spaces
            // 3. = -> Literal equals
            // 4. ["']? -> Optional quote
            // 5. $ -> End of string
            const attrMatch = str.match(/([a-z0-9\-:]+)\s*=["']?$/i);

            if (attrMatch) {
                htmlStr += `__RN_ATTR_${i}__`;
            } else {
                htmlStr += `<template data-rn-marker="${i}"></template>`;
            }
        });
        const tempEl = document.createElement('template');
        tempEl.innerHTML = htmlStr;
        template = { content: tempEl.content };
        templateCache.set(strings, template);
    }

    const root = template.content.cloneNode(true);
    traverse(root, values);

    // Whitespace cleanup
    Array.from(root.childNodes).forEach(child => {
        if (child.nodeType === 3 && !child.nodeValue.trim()) root.removeChild(child);
    });

    return root.childNodes.length === 1 ? root.firstChild : root;
}

function traverse(node, values) {
    if (node.nodeType === 1 && node.tagName === 'TEMPLATE' && node.hasAttribute('data-rn-marker')) {
        const bindIdx = parseInt(node.getAttribute('data-rn-marker'));
        bindNode(node, values[bindIdx]);
        return;
    }

    if (node.nodeType === 1 && node.hasAttributes()) {
        const attrs = Array.from(node.attributes);
        for (const attr of attrs) {
            if (attr.value.startsWith('__RN_ATTR_')) {
                const bindIdx = parseInt(attr.value.replace('__RN_ATTR_', '').replace('__', ''));
                node.removeAttribute(attr.name);
                bindAttribute(node, attr.name, values[bindIdx]);
            }
        }
    }

    let child = node.firstChild;
    while (child) {
        const next = child.nextSibling;
        traverse(child, values);
        child = next;
    }
}

function bindAttribute(node, name, value) {
    if (name.startsWith('on')) {
        node[name.toLowerCase()] = value;
        return;
    }
    if (name === 'value' || name === 'checked') {
        if (typeof value === 'function') createEffect(() => node[name] = value());
        else node[name] = value;
        return;
    }
    if (typeof value === 'function') {
        createEffect(() => {
            const v = value();
            if (v === false || v === null || v === undefined) node.removeAttribute(name);
            else node.setAttribute(name, v);
        });
    } else {
        if (value !== false && value !== null && value !== undefined) node.setAttribute(name, value);
    }
}
function bindNode(marker, value) {
    const initialParent = marker.parentNode;
    const anchor = document.createComment('rn-anchor');
    initialParent.replaceChild(anchor, marker);
    let currentNodes = [];

    const update = (v) => {
        // 🔥 FIX: Always find the CURRENT parent of the anchor.
        // This handles cases where nodes move from a Fragment to the Document.
        const parent = anchor.parentNode;

        // Safety: If anchor is detached (no parent), we cannot update.
        if (!parent) return;

        // 1. Clear old nodes
        if (currentNodes.length > 0) {
            currentNodes.forEach(node => {
                // Ensure node is actually a child of the CURRENT parent
                if (node.parentNode === parent) parent.removeChild(node);
            });
            currentNodes = [];
        }

        if (v === null || v === undefined || v === false) return;

        // 2. Prepare new nodes
        let nodesToAdd = [];
        if (v instanceof Node) {
            if (v.nodeType === 11) nodesToAdd = Array.from(v.childNodes);
            else nodesToAdd = [v];
        } else if (Array.isArray(v)) {
            v.forEach(item => {
                if (item instanceof Node) nodesToAdd.push(item);
                else nodesToAdd.push(document.createTextNode(String(item)));
            });
        } else {
            nodesToAdd = [document.createTextNode(String(v))];
        }

        // 3. Insert new nodes
        // Use the anchor (which is definitely in the 'parent') as reference
        const reference = anchor.nextSibling;
        nodesToAdd.forEach(node => {
            parent.insertBefore(node, reference);
        });
        currentNodes = nodesToAdd;
    };

    if (typeof value === 'function') createEffect(() => update(value()));
    else update(value);
}





const RawNodeLive = {
    /**
     * Register a component so PHP can "wake it up".
     * @param {string} name - Must match @live('Name') in PHP
     * @param {Function} componentFn - The JS function
     */
    register(name, componentFn) {
        liveRegistry[name] = componentFn;
    },

    /**
     * Scan the DOM and mount components.
     * Automatically called on load, but can be called manually after Ajax/Morphs.
     */
    bootstrap(root = document) {
        const selector = '[data-live-component]';
        const elements = root.querySelectorAll ? root.querySelectorAll(selector) : [];

        elements.forEach(el => {
            // 1. Skip if already mounted
            if (liveInstances.has(el)) return;

            // 2. Get Metadata from PHP
            const name = el.getAttribute('data-live-component');
            const paramsRaw = el.getAttribute('data-params');
            const params = paramsRaw ? JSON.parse(paramsRaw) : {};

            // 3. Find Component
            const Component = liveRegistry[name];
            if (!Component) {
                console.warn(`[RawNode Live] Component "${name}" not registered.`);
                return;
            }

            // 4. Mount
            // We empty the PHP placeholder and render the JS Component
            el.innerHTML = '';

            // Check if it's a "View" component (returns DOM) or a "Logic" component
            const instance = Component(params);

            if (instance instanceof Node) {
                el.appendChild(instance);
            } else if (typeof instance === 'string') {
                el.innerHTML = instance;
            }

            // 5. Track instance
            liveInstances.set(el, instance);
        });
    },

    // Observer to auto-boot new HTML injected by PHP Livewire updates
    start() {
        this.bootstrap();

        const observer = new MutationObserver(mutations => {
            for (const m of mutations) {
                m.addedNodes.forEach(node => {
                    if (node.nodeType === 1) { // Element
                        // Check the node itself
                        if (node.hasAttribute('data-live-component')) this.bootstrap(node.parentNode);
                        // Check children
                        if (node.querySelector('[data-live-component]')) this.bootstrap(node);
                    }
                });
            }
        });

        observer.observe(document.body, { childList: true, subtree: true });
    }
};

// Auto-start if in browser
if (typeof window !== 'undefined') {
    window.addEventListener('DOMContentLoaded', () => RawNodeLive.start());
}

/* --- Public API --- */
export default {
    createSignal,
    createEffect,
    createMemo,
	createStore,   // <-- NEW
	createRouter,  // <-- ADD THIS
	createResource, // <-- NEW
	createClient,      // <--- 2. ADD THIS LINE
	createSocket, // <--- ADD THIS
	createPersistedSignal, // <-- NEW
	onMount,     // <-- NEW
    onCleanup,   // <-- NEW
	renderToString, // <-- NEW
    reconcile,
	view, // <-- CHANGED from blade
    html,
	RawNodeLive // <--- ADD THIS
};
export {
    createSignal,
    createEffect,
    createMemo,
	createStore,   // <-- NEW
	createRouter,  // <-- ADD THIS
	createResource, // <-- NEW
	createClient,      // <--- 2. ADD THIS LINE
	createSocket, // <--- ADD THIS
	createPersistedSignal, // <-- NEW
	onMount,     // <-- NEW
    onCleanup,   // <-- NEW
	renderToString, // <-- NEW
    reconcile,
	view, // <-- CHANGED from blade
    html,
	RawNodeLive // <--- ADD THIS
};
