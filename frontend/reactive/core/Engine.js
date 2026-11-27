

'use strict';

// resources/assets/js/reactive/core/Engine.js
import { Lexer } from "../parser/Lexer.js";
import { Parser } from "../parser/Parser.js";
import { Compiler } from "../compiler/Compiler.js";
import { effect, reactive } from "../libs/reactivity.js";
import { compileAll } from "../libs/compile-all.js";
import "../libs/dom.js";
import { StyleScoper } from "./StyleScoper.js";
import { createComponent, mount } from "../component/index.js";
import { createCache } from "../libs/create-cache.js";
import { loadView } from "./ViewLoader.js";
import {
    IsomorphicBladeEngine,
    hydrateIsomorphicView,
    validateBladeTemplate,
    normalizeViewHtml,
    BladeDiagnosticError,
    RAWGO_VIEW_CONTRACT_VERSION,
} from "../isomorphic/IsomorphicBladeEngine.js";

export {
    IsomorphicBladeEngine,
    hydrateIsomorphicView,
    validateBladeTemplate,
    normalizeViewHtml,
    BladeDiagnosticError,
    RAWGO_VIEW_CONTRACT_VERSION,
};

const morph = (typeof window !== "undefined" && window.rawnodelivedom) || null;


/**
 * ------------------------------------------------------------
 * Blade-ish HTML helpers (escape, safeHtml, attributes, slots)
 * ------------------------------------------------------------
 */

// Used by @parent replacement in sections/yields (compiled output embeds this too)
const __RN_PARENT_TOKEN = '\u0000__RN_PARENT__\u0000';

// Unwrap RawNode signals/computeds (same detection as createProxy)
const __rnUnwrap = (v) => {
    if (typeof v === 'function' && v) {
        const isSignal = typeof v.set === 'function';
        const isComputed = v._isComputed === true;
        if (isSignal || isComputed) return v();
    }
    return v;
};

const __RN_ESCAPE_MAP = {
    '&': '&amp;',
    '<': '&lt;',
    '>': '&gt;',
    '"': '&quot;',
    "'": '&#039;',
};
const __RN_ESCAPE_RE = /[&<>"']/g;

const __rnEscape = (value) => {
    const v = __rnUnwrap(value);

    if (v === null || v === undefined) return '';

    // Treat safe objects as already-escaped (Laravel-like Htmlable)
    if (typeof v === 'object') {
        if (v.__rnSafeHtml || v.__rnAttrBag) return String(v);
        if (typeof v.toHtml === 'function') return String(v.toHtml());
    }

    const str = String(v);
    return str.replace(__RN_ESCAPE_RE, (ch) => __RN_ESCAPE_MAP[ch] || ch);
};

const __rnStringify = (value) => {
    const v = __rnUnwrap(value);
    if (v === null || v === undefined) return '';
    if (typeof v === 'object' && typeof v.toHtml === 'function') return String(v.toHtml());
    return String(v);
};

class __RNSafeHtml {
    constructor(html) {
        this.__rnSafeHtml = 1;
        this.html = String(html ?? '');
    }
    toString() { return this.html; }
    valueOf() { return this.html; }
    toHtml() { return this.html; }
}

const safeHtml = (html) => {
    const v = __rnUnwrap(html);
    if (v && typeof v === 'object' && v.__rnSafeHtml) return v;
    return new __RNSafeHtml(v);
};

const __RN_SAFE_ATTR_NAME = /^[a-zA-Z_:][a-zA-Z0-9:._-]*$/;

function __rn_normClass(value) {
    if (!value) return [];
    if (typeof value === 'string') return value.trim().split(/\s+/).filter(Boolean);
    if (Array.isArray(value)) return value.flatMap(__rn_normClass);
    if (typeof value === 'object') {
        return Object.entries(value)
            .filter(([, v]) => !!__rnUnwrap(v))
            .map(([k]) => k);
    }
    return [String(value)];
}

function __rn_mergeClass(a, b) {
    const out = [];
    const seen = new Set();
    for (const c of [...__rn_normClass(a), ...__rn_normClass(b)]) {
        if (!c) continue;
        if (seen.has(c)) continue;
        seen.add(c);
        out.push(c);
    }
    return out.join(' ');
}

function __rn_normStyle(value) {
    if (!value) return {};
    if (typeof value === 'string') {
        const obj = {};
        value.split(';').map(s => s.trim()).filter(Boolean).forEach(pair => {
            const i = pair.indexOf(':');
            if (i === -1) return;
            const k = pair.slice(0, i).trim();
            const v = pair.slice(i + 1).trim();
            if (k) obj[k] = v;
        });
        return obj;
    }
    if (Array.isArray(value)) {
        return value.reduce((acc, v) => Object.assign(acc, __rn_normStyle(v)), {});
    }
    if (typeof value === 'object') {
        const out = {};
        for (const [k, v] of Object.entries(value)) {
            if (v === null || v === undefined || v === false) continue;
            out[k] = String(__rnUnwrap(v));
        }
        return out;
    }
    return {};
}

function __rn_mergeStyle(a, b) {
    const A = __rn_normStyle(a);
    const B = __rn_normStyle(b);
    const merged = { ...A, ...B };
    return Object.entries(merged).map(([k, v]) => `${k}: ${v}`).join('; ');
}

class AttributesBag {
    constructor(attrs = {}) {
        this.__rnAttrBag = 1;
        this.__rnSafeHtml = 1; // so {{ $attributes }} doesn't escape
        this.attrs = { ...(attrs || {}) };
    }

    all() { return { ...this.attrs }; }
    has(key) { return Object.prototype.hasOwnProperty.call(this.attrs, key); }
    get(key, def = null) { return this.has(key) ? this.attrs[key] : def; }

    forget(key) {
        if (Array.isArray(key)) key.forEach(k => delete this.attrs[k]);
        else if (key != null) delete this.attrs[key];
        return this;
    }

    only(keys = []) {
        const keep = new Set(Array.isArray(keys) ? keys : [keys]);
        const out = {};
        for (const [k, v] of Object.entries(this.attrs)) {
            if (keep.has(k)) out[k] = v;
        }
        return new AttributesBag(out);
    }

    except(keys = []) {
        const drop = new Set(Array.isArray(keys) ? keys : [keys]);
        const out = {};
        for (const [k, v] of Object.entries(this.attrs)) {
            if (!drop.has(k)) out[k] = v;
        }
        return new AttributesBag(out);
    }

    merge(more = {}) {
        const next = { ...this.attrs };
        const m = more || {};
        for (const [k, v] of Object.entries(m)) {
            if (k === 'class') next[k] = __rn_mergeClass(next[k], v);
            else if (k === 'style') next[k] = __rn_mergeStyle(next[k], v);
            else next[k] = v;
        }
        return new AttributesBag(next);
    }

    class(value) { return this.merge({ class: value }); }
    style(value) { return this.merge({ style: value }); }

    toString() {
        const parts = [];
        for (const [k, vRaw] of Object.entries(this.attrs)) {
            if (vRaw === null || vRaw === undefined || vRaw === false) continue;
            if (!__RN_SAFE_ATTR_NAME.test(k)) continue;

            if (vRaw === true) {
                parts.push(` ${k}`);
                continue;
            }

            const v = __rnEscape(vRaw);
            parts.push(` ${k}="${v}"`);
        }
        return parts.join('');
    }
}

function __rn_createSlotsBag(slotsObj) {
    const slots = slotsObj || Object.create(null);
    const trim = (v) => String(v ?? '').trim();

    const has = (name) => {
        const key = String(name ?? '');
        return Object.prototype.hasOwnProperty.call(slots, key) && trim(slots[key]) !== '';
    };

    const render = (name, def = '') => {
        const key = String(name ?? '');
        return has(key) ? safeHtml(trim(slots[key])) : safeHtml(def);
    };

    const any = () => Object.keys(slots).some(k => trim(slots[k]) !== '');

    const fallthrough = (name, def = '') => has(name) ? safeHtml('') : safeHtml(def);
    const forward = (name) => has(name) ? safeHtml(trim(slots[String(name ?? '')])) : safeHtml('');

    Object.defineProperties(slots, {
        has: { value: has },
        render: { value: render },
        any: { value: any },
        fallthrough: { value: fallthrough },
        forward: { value: forward },
    });

    return slots;
}

function __rn_capitalize(str) {
    const s = String(str ?? '');
    return s ? s.charAt(0).toUpperCase() + s.slice(1) : s;
}



// --- Reusable Proxy Factory ---
// Ensures all views (root, includes, components) share consistent signal unwrapping
// and environment access (asset, old, stack, etc).
const createProxy = (targetData) => new Proxy(targetData, {
    get: (target, prop) => {
        // Access store/env first
        if (prop === "$store" && targetData.__store) return targetData.__store;
        if (targetData.__env && targetData.__env[prop]) return targetData.__env[prop];

        const val = target[prop];

        // ✅ Only unwrap true reactive readables (signals/computeds), never arbitrary functions.
        const isSignal = typeof val === "function" && typeof val.set === "function";
        const isComputed = typeof val === "function" && val._isComputed === true;

        if (isSignal || isComputed) {
            const unwrapped = val();
            if (typeof unwrapped === "object" && unwrapped !== null) {
                // Don't reactive-wrap Blade-ish safe objects / attribute bags
                if (unwrapped.__rnSafeHtml || unwrapped.__rnAttrBag) return unwrapped;
                return reactive(unwrapped);
            }
            return unwrapped;
        }

        // Wrap objects (deep reactivity) when accessed
        if (typeof val === "object" && val !== null) {
            // Don't reactive-wrap Blade-ish safe objects / attribute bags
            if (val.__rnSafeHtml || val.__rnAttrBag) return val;
            return reactive(val);
        }

        return val;
    },
});



export class VanillaBlade {
    static _directives = new Map();

    static directive(name, callback) {
        this._directives.set(name, callback);
    }

	constructor(config = {}) {
        console.log("⚡ VanillaBlade Engine v3 (Isomorphic) Initialized");
        this.config = config;

        // 🔥 1. Hydrate Store from Server State
        // This makes PHP variables available as JS Signals immediately

		        // 🔥 1. Hydrate Store from Server State
        // This makes PHP variables available as JS Signals immediately
        const g = typeof globalThis !== "undefined" ? globalThis : {};
        const serverState = (() => {
            // 1) Legacy global (older PHP injector)
            if (g.__RAW_STATE__ && typeof g.__RAW_STATE__ === "object") return g.__RAW_STATE__;

            // 2) Preferred: RawNode SSR/CSR payload (<script type="application/json" id="__RAWNODE_STATE__">)
            if (typeof document !== "undefined") {
                const el = document.getElementById("__RAWNODE_STATE__");
                if (el && el.textContent) {
                    try {
                        const parsed = JSON.parse(el.textContent);
                        if (parsed && parsed.ctx && typeof parsed.ctx === "object") return parsed.ctx;
                        // If someone only stored ctx directly (no wrapper), accept that too.
                        if (parsed && typeof parsed === "object") return parsed;
                    } catch {}
                }
            }

            return {};
        })();

   


        // Initialize cache/store
        this.templateCache = createCache({
            maxSize: 500,
            // bump to invalidate older cached compiled templates (e.g. pre-@props "=>" support)
            persist: (typeof window !== "undefined" && (typeof indexedDB !== "undefined" || typeof localStorage !== "undefined"))
                ? { driver: "idb", key: "blade_tpl_v2" }
                : false,
            ttl: 0,
        });


        // Use provided store or create a new one seeded with server data
        if (config.store) {
            this.store = config.store;
            // Merge server state into existing store
            Object.entries(serverState).forEach(([k, v]) => {
                if (!this.store.cache.has(k)) this.store.cache.set(k, v);
            });
        } else {
            // Create default store
            // We assume you have a createStore/createCache factory available
            // If not, we just use a simple object for internal state for now
            this.store = {
                cache: createCache(),
                // Helper to mimic your Store.js interface if needed
                get: (k) => serverState[k],
            };
             Object.entries(serverState).forEach(([k, v]) => {
                this.store.cache.set(k, v);
            });
        }

        this.scoper = new StyleScoper();
    }

    
    async compile(template) {
        const cachedCode = this.templateCache.get(template);
        if (cachedCode) return cachedCode;

        const tokens = new Lexer(template).tokenize();
        const ast = new Parser(tokens).parse();
        const compiler = new Compiler(ast, {
            libPath: this.config.libPath,
            directives: VanillaBlade._directives
        });
        const jsCode = compiler.compile();

        this.templateCache.set(template, jsCode);
        return jsCode;
    }

    async importCode(jsCode) {
        if (typeof window !== "undefined" && window.URL && window.Blob) {
            const blob = new Blob([jsCode], { type: "text/javascript" });
            const url = URL.createObjectURL(blob);
            try { return await import(url); } finally { URL.revokeObjectURL(url); }
        } else {
            const encoded = Buffer.from(jsCode).toString("base64");
            return await import(`data:text/javascript;base64,${encoded}`);
        }
    }

    _setupEnv(data, viewProxy) {
        const providedEnv = data.__env && typeof data.__env === 'object' ? data.__env : null;
        if (providedEnv?.__rnInitialized === true) return;

        const self = this;
        const secureInterpolation = this.config.escapeInterpolation === true ||
            ['strict', 'safe', 'production', 'enterprise'].includes(String(this.config.profile || '').toLowerCase());

        // Blade-ish runtime state (per render)
        const stacks = {};
        const onceSet = new Set();
        const onceStack = [];
        const componentStack = [];

        const __normalizeCtxArgs = (extraData, baseCtx) => {
            let locals = extraData;
            let parent = baseCtx;

            // Compiler calls include(view, ctx) when no explicit locals were provided.
            if (!parent && locals && typeof locals === "object" && (locals.__env || locals.$store || locals.__store)) {
                parent = locals;
                locals = {};
            }

            return { locals: (locals && typeof locals === "object") ? locals : {}, parent };
        };

        data.__env = {
            // Asset Helper: Ensures absolute paths from root
            asset: (path) => {
                if (!path) return '';
                return path.startsWith('/') || path.startsWith('http') ? path : '/' + path;
            },

            old: (key, fallback = "") => {
                const oldData = self.store?.cache?.get("old") ?? {};
                return String(key).split(".").reduce((o, i) => (o == null ? undefined : o[i]), oldData) ?? fallback;
            },

            hasError: (field) => {
                const errors = self.store?.cache?.get("errors") ?? {};
                return !!errors[field];
            },

            getError: (field) => {
                const errors = self.store?.cache?.get("errors") ?? {};
                const err = errors[field];
                return Array.isArray(err) ? err[0] : err;
            },

            // Compatibility retains historical interpolation behavior. Strict,
            // production and enterprise profiles escape by default.
            escape: secureInterpolation ? __rnEscape : __rnStringify,

            json: (value) => {
                try {
                    const v = __rnUnwrap(value);
                    const json = JSON.stringify(v);
                    // prevent HTML/script breaking
                    return (json ?? '')
                        .replace(/</g, '\\u003c')
                        .replace(/>/g, '\\u003e')
                        .replace(/&/g, '\\u0026');
                } catch (e) {
                    return 'null';
                }
            },

            isEmpty: (value) => {
                const v = __rnUnwrap(value);
                if (v === null || v === undefined) return true;
                if (typeof v === 'string') return v.length === 0;
                if (Array.isArray(v)) return v.length === 0;
                if (typeof v === 'object') return Object.keys(v).length === 0;
                return false;
            },

            toEntries: (value) => {
                const v = __rnUnwrap(value);
                if (v === null || v === undefined) return [];
                if (Array.isArray(v)) return v.entries();
                if (v instanceof Map) return v.entries();
                if (v instanceof Set) return v.entries();
                if (typeof v === 'object') return Object.entries(v);
                if (typeof v?.[Symbol.iterator] === 'function') {
                    return (function* () {
                        let i = 0;
                        for (const item of v) yield [i++, item];
                    })();
                }
                return [];
            },

            // csrf/method (Laravel-like)
            csrfToken: () => String(data.csrfToken ?? data._csrf ?? ''),
            csrfField: () => {
                const tok = String(data.csrfToken ?? data._csrf ?? '');
                return `<input type="hidden" name="_token" value="${__rnEscape(tok)}">`;
            },
            methodField: (method) => {
                const m = String(__rnUnwrap(method) ?? '').toUpperCase();
                return `<input type="hidden" name="_method" value="${__rnEscape(m)}">`;
            },

            // stack helpers
            push: (name, content) => {
                const key = String(__rnUnwrap(name) ?? '');
                if (!stacks[key]) stacks[key] = [];
                stacks[key].push(String(content ?? ''));
            },

            prepend: (name, content) => {
                const key = String(__rnUnwrap(name) ?? '');
                if (!stacks[key]) stacks[key] = [];
                stacks[key].unshift(String(content ?? ''));
            },

            stack: (name, def = '') => {
                const key = String(__rnUnwrap(name) ?? '');
                const out = stacks[key] ? stacks[key].join('') : '';
                return out || String(def ?? '');
            },

            include: async (viewName, extraData = {}, baseCtx = null) => {
                try {
                    const { locals, parent } = __normalizeCtxArgs(extraData, baseCtx);

                    const viewFn = await loadView(viewName);

                    const rawChildCtx = {
                        ...data,
                        ...(parent || {}),
                        ...(locals || {}),
                        __env: data.__env,
                        __store: data.$store
                    };

                    const childCtx = createProxy(rawChildCtx);
                    return await self._executeView(viewFn, childCtx);
                } catch (e) {
                    console.error(`Include error '${viewName}':`, e);
                    return "";
                }
            },

            includeIf: async (viewName, extraData = {}, baseCtx = null) => {
                try {
                    return await data.__env.include(viewName, extraData, baseCtx);
                } catch (e) {
                    return "";
                }
            },

            includeWhen: async (cond, viewName, extraData = {}, baseCtx = null) => {
                if (!__rnUnwrap(cond)) return "";
                return await data.__env.include(viewName, extraData, baseCtx);
            },

            includeUnless: async (cond, viewName, extraData = {}, baseCtx = null) => {
                if (__rnUnwrap(cond)) return "";
                return await data.__env.include(viewName, extraData, baseCtx);
            },

            includeFirst: async (views, extraData = {}, baseCtx = null) => {
                const list = __rnUnwrap(views);
                const arr = Array.isArray(list) ? list : (typeof list === "string" ? [list] : []);
                for (const v of arr) {
                    try {
                        return await data.__env.include(v, extraData, baseCtx);
                    } catch (e) {}
                }
                return "";
            },

            each: async (viewName, items, as = "item", emptyView = "", extraData = {}, baseCtx = null) => {
                const { locals, parent } = __normalizeCtxArgs(extraData, baseCtx);
                const entries = data.__env.toEntries(items);

                let out = "";
                let hasAny = false;

                for (const [key, item] of entries) {
                    hasAny = true;
                    out += await data.__env.include(
                        viewName,
                        { ...(locals || {}), [as]: item, key },
                        parent
                    );
                }

                if (!hasAny && emptyView) {
                    out += await data.__env.include(emptyView, locals, parent);
                }

                return out;
            },

            // @once
            startOnce: (key, startLen) => {
                onceStack.push({ key: __rnUnwrap(key), startLen });
            },

            endOnce: (buffer) => {
                const top = onceStack.pop();
                if (!top) return buffer;

                const content = buffer.slice(top.startLen);
                const actualKey = (top.key === null || top.key === undefined) ? content : String(top.key);

                if (onceSet.has(actualKey)) {
                    return buffer.slice(0, top.startLen);
                }

                onceSet.add(actualKey);
                return buffer;
            },

            // @component / @slot (directive-based component stack)
            startComponent: (name, propsOrStartLen = {}, startLenMaybe = 0, baseCtxMaybe = null) => {
                // compat: startComponent(name, startLen, ctx)
                let props = propsOrStartLen;
                let startLen = startLenMaybe;
                let baseCtx = baseCtxMaybe;

                if (typeof propsOrStartLen === "number") {
                    props = {};
                    startLen = propsOrStartLen;
                    baseCtx = startLenMaybe;
                }

                componentStack.push({
                    isSlot: false,
                    name: __rnUnwrap(name),
                    props: props || {},
                    startLen: startLen || 0,
                    slots: Object.create(null),
                    baseCtx
                });
            },

            startSlot: (name, startLen) => {
                componentStack.push({
                    isSlot: true,
                    name: __rnUnwrap(name) ?? "slot",
                    startLen: startLen || 0
                });
            },

            endSlot: (buffer) => {
                const slotFrame = componentStack.pop();
                if (!slotFrame || !slotFrame.isSlot) return buffer;

                const parent = componentStack[componentStack.length - 1];
                if (!parent || parent.isSlot) return buffer;

                const slotHtml = buffer.slice(slotFrame.startLen).trim();
                parent.slots[String(slotFrame.name)] = slotHtml;

                return buffer.slice(0, slotFrame.startLen);
            },

            endComponent: async (buffer) => {
                const comp = componentStack.pop();
                if (!comp || comp.isSlot) return buffer;

                // Inherit unused slots from parent component (Blade-like)
                const maybeParent = componentStack[componentStack.length - 1];
                if (maybeParent && !maybeParent.isSlot && maybeParent.slots) {
                    for (const [k, v] of Object.entries(maybeParent.slots)) {
                        if (comp.slots[k] === undefined) comp.slots[k] = v;
                    }
                }

                const defaultSlotHtml = buffer.slice(comp.startLen).trim();
                const before = buffer.slice(0, comp.startLen);

                const rendered = await data.__env.renderComponent(
                    comp.name,
                    comp.props,
                    comp.slots,
                    defaultSlotHtml,
                    comp.baseCtx
                );

                return before + rendered;
            },

            // Component rendering helper (for <x-*> tags AND directive-based components)
            renderComponent: async (name, props = {}, slotsOrSlotHtml = {}, slotHtml = "", baseCtx = null) => {
                try {
                    let slots = slotsOrSlotHtml;
                    let defaultSlot = slotHtml;

                    // Back-compat: renderComponent(name, props, slotHtml)
                    if (typeof slotsOrSlotHtml === "string" && slotHtml === undefined) {
                        slots = {};
                        defaultSlot = slotsOrSlotHtml;
                    }

                    // Normalize view lookup:
                    // - Allow dot paths: "components.alert" -> "components/alert"
                    // - Default: "alert" -> "components/alert"
                                      // Normalize component name (Laravel-like):
                    //   <x-chat.user-chat />  -> components/chat/user-chat
                    //   <x-view.main-features-content /> -> components/view/main-features-content
                    //
                    // Also allow @component('some.view') to still work by falling back to "some/view"
                    // if the components/ lookup fails.
                    const __rawName = String(__rnUnwrap(name) ?? "").trim();

                    const __dotToSlash = (s) => String(s ?? "")
                        .trim()
                        .replace(/\\/g, "/")
                        .replace(/\./g, "/")
                        .replace(/\/+/g, "/")
                        .replace(/^\//, "")
                        .replace(/\/$/, "");

                    const __stripComponentPrefix = (s) => {
                        let out = String(s ?? "").trim();
                        if (out.startsWith("x-")) out = out.slice(2);
                        if (out.startsWith("components/")) out = out.slice("components/".length);
                        if (out.startsWith("components.")) out = out.slice("components.".length);
                        return out;
                    };

                    const __fallbackViewName = __dotToSlash(__rawName); // treat as "view name"
                    const __componentBare = __dotToSlash(__stripComponentPrefix(__rawName));
                    const __componentViewName = __componentBare ? `components/${__componentBare}` : "components";

                    let viewFn;

                    // Allow inline component templates (config.components) by multiple keys
                    const __getInlineComponent = (key) => {
                        if (!self.config.components) return null;
                        if (!key) return null;
                        return Object.prototype.hasOwnProperty.call(self.config.components, key)
                            ? self.config.components[key]
                            : null;
                    };

                    const __inlineTpl =
                        __getInlineComponent(__rawName) ||
                        __getInlineComponent(__fallbackViewName) ||
                        __getInlineComponent(__componentViewName) ||
                        __getInlineComponent(__componentBare);

                    if (__inlineTpl != null) {
                        const { html, css, scopeId } = self.scoper.process(__inlineTpl, __rawName || __componentViewName);
                        if (css) self.scoper.inject(css, scopeId);
                        const code = await self.compile(html);
                        const mod = await self.importCode(code);
                        viewFn = mod.default || mod.render;
                    } else {
                        // Try "components/..." first (tag-components behavior),
                        // then fall back to raw view path (directive-based @component flexibility).
                        const __candidates = [];
                        if (__componentViewName) __candidates.push(__componentViewName);
                        if (__fallbackViewName && __fallbackViewName !== __componentViewName) __candidates.push(__fallbackViewName);

                        let __lastErr = null;
                        for (const __cand of __candidates) {
                            try {
                                viewFn = await loadView(__cand);
                                __lastErr = null;
                                break;
                            } catch (e) {
                                __lastErr = e;
                            }
                        }
                        if (!viewFn) throw (__lastErr || new Error(`Component '${__rawName}' not found`));
                    }


                    const attrBag = new AttributesBag(props || {});
                    const slotString = safeHtml(String(defaultSlot ?? "").trim());

                    const slotsObj = (slots && typeof slots === "object") ? { ...slots } : Object.create(null);
                    const slotsBag = __rn_createSlotsBag(slotsObj);

                    const rawCompCtx = {
                        ...data,
                        ...(baseCtx && typeof baseCtx === "object" ? baseCtx : {}),
                        ...(props || {}),

                        // Laravel-ish slots/attributes
                        attributes: attrBag,
                        $attributes: attrBag,

                        slot: slotString,
                        $slot: slotString,

                        slots: slotsBag,
                        $slots: slotsBag,

                        __env: data.__env,
                        __store: data.$store
                    };

                    // Expose named slots like Blade does: $title / title / hasTitle / $hasTitle
                    for (const [k, v] of Object.entries(slotsObj)) {
                        const key = String(k);
                        const trimmed = String(v ?? "").trim();
                        const safe = safeHtml(trimmed);

                        rawCompCtx[key] = safe;
                        rawCompCtx[`$${key}`] = safe;

                        const cap = __rn_capitalize(key.replace(/[^A-Za-z0-9_]/g, ""));
                        const has = trimmed !== "";
                        rawCompCtx[`has${cap}`] = has;
                        rawCompCtx[`$has${cap}`] = has;
                    }

                    const compCtx = createProxy(rawCompCtx);
                    return await self._executeView(viewFn, compCtx);

                } catch (e) {
                    console.error(`Component error '${name}':`, e);
                     // Dev detection:
  // - Explicit: new VanillaBlade({ dev:true }) or { debug:true }
  // - Implicit: localhost
  const isDev =
    !!(self?.config?.dev || self?.config?.debug) ||
    (typeof location !== "undefined" &&
      (location.hostname === "localhost" || location.hostname === "127.0.0.1"));

  // Keep production behavior: don't leak errors to end-users
  if (!isDev) return ``;

  // Minimal HTML-escape so stack traces can't break markup
  const esc = (s) =>
    String(s ?? "")
      .replace(/&/g, "&amp;")
      .replace(/</g, "&lt;")
      .replace(/>/g, "&gt;")
      .replace(/"/g, "&quot;")
      .replace(/'/g, "&#039;");

  const details = String(e?.stack || e?.message || e);

  return `
    <details style="margin:12px 0;padding:10px;border:1px solid #f00;border-radius:8px;background:rgba(255,0,0,0.06);">
      <summary style="cursor:pointer;color:#f00;font-weight:700;">
        Component error: ${esc(name)}
      </summary>
      <pre style="margin:8px 0 0;white-space:pre-wrap;word-break:break-word;color:#f00;">
${esc(details)}
      </pre>
    </details>
  `;
                }
            },

            docsCode: (...args) => {
                const content = String(args.pop() ?? "");
                let lang = "";
                let file = "";

                if (args.length === 1 && args[0] && typeof args[0] === "object" && !Array.isArray(args[0])) {
                    lang = String(args[0].lang ?? "");
                    file = String(args[0].file ?? "");
                } else {
                    lang = String(args[0] ?? "");
                    file = String(args[1] ?? "");
                }

                const langAttr = lang ? ` data-lang="${__rnEscape(lang)}"` : "";
                const fileAttr = file ? ` data-file="${__rnEscape(file)}"` : "";

                return `<pre class="docs-code"${langAttr}${fileAttr}><code>${__rnEscape(content)}</code></pre>`;
            }
        };

        if (providedEnv) Object.assign(data.__env, providedEnv);
        try { Object.defineProperty(data.__env, '__rnInitialized', { value: true, configurable: true }); }
        catch { data.__env.__rnInitialized = true; }
    }

    async _executeView(viewFn, ctx) {
        let result = viewFn(ctx);
        if (result instanceof Promise) result = await result;
        if (typeof result === 'function') result = await result();
        return result;
    }

    _isInlineTemplate(template) {
        if (typeof template !== 'string') return false;
        return /[\n\r<>{}]|@[A-Za-z_][A-Za-z0-9_]*(?:\s*\(|\b)/.test(template);
    }

    getIsomorphicEngine() {
        this._isomorphicEngine ||= new IsomorphicBladeEngine(this.options || {});
        return this._isomorphicEngine;
    }

    renderIsomorphic(template, data = {}, options = {}) {
        return this.getIsomorphicEngine().renderString(template, data, options);
    }

    _compileInlineTemplate(template) {
        this._inlineTemplateCache ||= new Map();
        if (this._inlineTemplateCache.has(template)) return this._inlineTemplateCache.get(template);

        const useIsomorphicAst =
            this.options?.profile === 'isomorphic' ||
            this.options?.cspSafe === true;

        if (!useIsomorphicAst) {
            try {
                const lexer = new Lexer(template);
                const parser = new Parser(lexer.tokenize());
                const compiler = new Compiler(parser.parse(), { directives: VanillaBlade._directives });
                const source = compiler.compile().replace('export function render', 'function render');
                const render = new Function(`${source}; return render;`)();
                this._inlineTemplateCache.set(template, render);
                return render;
            } catch (err) {
                // Under strict Content-Security-Policy (without 'unsafe-eval'), new Function throws EvalError;
                // fall back to the CSP-safe IsomorphicBladeEngine AST evaluator.
            }
        }

        const isoEngine = this.getIsomorphicEngine();
        const escapeInterpolation =
            this.options?.escapeInterpolation ??
            (this.options?.profile === 'strict' || this.options?.profile === 'isomorphic');
        const render = (ctx) =>
            isoEngine.renderString(template, ctx, {
                escapeInterpolation,
                validate: false,
            });
        this._inlineTemplateCache.set(template, render);
        return render;
    }

    async _resolveView(template) {
        if (typeof template === 'function') return template;
        if (typeof template !== 'string') throw new Error('Invalid template type');
        return this._isInlineTemplate(template) ? this._compileInlineTemplate(template) : loadView(template);
    }


    // 🔥 FIX: Added default value 'data = {}'
    async render(template, data = {}) {
        const self = this;
        let viewFn;

        try {
            viewFn = await this._resolveView(template);
        } catch (e) {
            console.error("View Load Error:", e);
            const container = document.createElement("div");
            container.innerHTML = `<div style="color:red">Error loading view: ${template}</div>`;
            return container;
        }

        try {
            if (this.store) {
                data.$store = this.store;
            } else {
                if (window.RawNodeReactive && window.RawNodeReactive.OfflineQueue) {
                    data.$queue = window.RawNodeReactive.OfflineQueue.createOfflineQueue({
                        namespace: "blade_actions",
                        storage: "indexeddb",
                    });
                }
                data.$store = {};
            }

           const viewProxy = createProxy(data);

            const resolveHtml = async () => {
                self._setupEnv(data, viewProxy);
                let result = await self._executeView(viewFn, viewProxy);

                if (typeof result === "object" && result.layout) {
                    const layoutName = result.layout;
                    const sections = result.sections;

                    try {
                        const layoutFn = await loadView(layoutName);
                        const layoutCtx = Object.create(viewProxy);
                        layoutCtx.__sections = sections;
                        layoutCtx.__env = data.__env;
                        return await self._executeView(layoutFn, layoutCtx);
                    } catch (e) {
                        console.error(`Layout '${layoutName}' failed:`, e);
                        return `Layout error: ${layoutName}`;
                    }
                }
                return result;
            };

            const container = document.createElement("div");

            const ViewComponent = createComponent({
                name: "DynamicView",
                setup: (c) => {
                    return { methods: c.props };
                },
                template: async () => {
                    const html = await resolveHtml();
                    const tpl = document.createElement("template");
                    tpl.innerHTML = html;
                    return tpl.content;
                },
            });

            mount(ViewComponent, container, {
                props: data,
                context: { $store: viewProxy.$store, __env: data.__env },
                hydrate: false,
                onError: (err) => {
                     console.error("View Mount Error:", err);
                     container.innerHTML = `<div style="color:red">Render Error: ${err.message}</div>`;
                }
            });

            container.setAttribute("data-rnr-mounted", "true");
            return container;

        } finally {
            // cleanup
        }
    }

    // 🔥 FIX: Added default value 'data = {}'

	async hydrate(container, template, data = {}) {
        const self = this;

        // 1. Load the view function (compiled JS)
        // We need this to setup the Environment (__env) even if we don't render HTML string
        const viewFn = await this._resolveView(template);

        // 2. Prepare Data Proxy (reactive)
        if (this.store) data.$store = this.store;

        const viewProxy = createProxy(data);

        // 3. Setup Environment (helpers like asset(), old(), etc)
        // We run this so 'ctx' passed to directives is fully populated
        self._setupEnv(data, viewProxy);

        // 4. Perform Hydration
        // We use the liveDomAdapter to bind r-on/r-model to existing HTML
        // WITHOUT replacing the HTML.

        console.log("💧 Hydrating view:", template);

        if (window.RawNodeReactiveLiveDomAdapter) {
            await window.RawNodeReactiveLiveDomAdapter.createLiveDomAdapter().hydrate(
                container,
                viewProxy, // Pass the reactive proxy as context
                { schedule: 'microtask' }
            );

            // Mark as mounted
            container.setAttribute("data-rnr-mounted", "true");
        } else {
            console.warn("LiveDomAdapter not found. Falling back to manual compile.");
            // Fallback: Just compile directives
            const { compileAll } = await import("../libs/compile-all.js");
            compileAll(container, viewProxy);
        }
    }
	    /**
     * Hydrate an existing SSR DOM subtree WITHOUT needing to load/execute a view module.
     * This is ideal when RawPress View (PHP) already rendered the HTML and we only need
     * directive/event/model bindings.
     */
    async hydrateDom(container, data = {}) {
        const self = this;

        if (this.store) data.$store = this.store;

        const viewProxy = createProxy(data);

        // Ensure helpers exist (asset/old/errors/stack/include/component etc.)
        self._setupEnv(data, viewProxy);

        if (typeof window !== "undefined" && window.RawNodeReactiveLiveDomAdapter) {
            await window.RawNodeReactiveLiveDomAdapter.createLiveDomAdapter().hydrate(
                container,
                viewProxy,
                { schedule: "microtask" }
            );
        } else {
            const { compileAll } = await import("../libs/compile-all.js");
            compileAll(container, viewProxy);
        }

        container.setAttribute("data-rnr-mounted", "true");
        return viewProxy;
    }

    async hydrateOLD(container, template, data = {}) {
        const self = this;
        const viewFn = await this._resolveView(template);

        if (this.store) data.$store = this.store;
        else data.$store = {};

       const viewProxy = createProxy(data);

        const resolveHtml = async () => {
             self._setupEnv(data, viewProxy);
             return await self._executeView(viewFn, viewProxy);
        };

        let cleanup = null;

        effect(async () => {
            const html = await resolveHtml();
            const temp = document.createElement("template");
            temp.innerHTML = html || "";
            if (morph) morph(container, temp.content, { childrenOnly: true });

            if (cleanup) cleanup();
            cleanup = compileAll(container, data);
        });
    }

    // 🔥 FIX: Added default value 'data = {}'
    async renderToString(template, data = {}) {
        const viewFn = await this._resolveView(template);

        if (this.store) data.$store = this.store;
        else data.$store = {};

        const viewProxy = createProxy(data);

        this._setupEnv(data, viewProxy);

        const result = await this._executeView(viewFn, viewProxy);

        if (typeof result === "object" && result.layout) {
            return `\n` + (result.sections["content"] || "");
        }
        return result;
    }
}
