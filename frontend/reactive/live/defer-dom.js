
"use strict";

// resources/assets/js/reactive/live/defer-dom.js
/**
 * Defer DOM Work Utility
 * ----------------------
 * 
 * Pause RawNode Live’s MutationObserver while you do big DOM work,
 * then resume it and (optionally) re-bootstrap components under `root`.
//
// Pause RawNode Live’s MutationObserver while you do big DOM work,
// then resume it and (optionally) re‑bootstrap components under `root`.

/** @typedef {'sync'|'raf'|'idle'} DeferMode */

/**
 * @typedef {Object} DeferOptions
 * @property {DeferMode} [mode='sync']          Scheduling mode.
 * @property {number}    [budgetMs=7]           Per-slice budget (approx).
 * @property {boolean}   [rebootstrap=true]     Re-run Live bootstrap after resume (macro-task).
 * @property {(err:any)=>void} [onError]        Error handler (default console.error).
 * @property {AbortSignal} [signal]             Optional cancellation signal.
 * @property {Record<string, any>} [morph]      Forwarded to morph engine (deferMorph only).
 */

// ───────────────────────────────────────────────────────────────────────────────
// Environment + scheduler
// ───────────────────────────────────────────────────────────────────────────────

const _g = typeof globalThis !== "undefined" ? globalThis : typeof window !== "undefined" ? window : typeof self !== "undefined" ? self : {};

const hasRIC = typeof _g.requestIdleCallback === "function";
const hasRAF = typeof _g.requestAnimationFrame === "function";
const now = _g.performance && typeof _g.performance.now === "function" ? () => _g.performance.now() : () => Date.now();

/** @type {{ mode: DeferMode, budgetMs: number }} */
let _policy = { mode: "sync", budgetMs: 7 };

/** Set default scheduling policy (optional, additive). */ 
export function setDeferDomPolicy(p) {
    if (!p) return;
    if (p.mode === "sync" || p.mode === "raf" || p.mode === "idle") _policy.mode = p.mode;
    if (typeof p.budgetMs === "number" && p.budgetMs > 0) _policy.budgetMs = p.budgetMs;
}

/** Get current default policy. */ 
export function getDeferDomPolicy() {
    return { mode: _policy.mode, budgetMs: _policy.budgetMs };
}

function nextMicrotask() {
    return Promise.resolve();
}

function yieldOnce(mode) {
    if (mode === "raf" && hasRAF) return new Promise((r) => _g.requestAnimationFrame(() => r()));
    if (mode === "idle" && hasRIC) return new Promise((r) => _g.requestIdleCallback(() => r(), { timeout: 100 }));
    return nextMicrotask();
}

function abortError() {
    const e = new Error("aborted");
    e.name = "AbortError";
    return e;
}

/**
 * Run an iterator (sync or async) in budgeted time slices.
 * Used when user work returns a generator/asyncGenerator.
 */
async function runIteratorBudgeted(it, mode, budgetMs, signal) {
    const isAsync = typeof it[Symbol.asyncIterator] === "function";
    const next = (...args) => (isAsync ? it.next(...args) : Promise.resolve(it.next(...args)));
    while (true) {
        const sliceStart = now();
        do {
            if (signal && signal.aborted) throw abortError();
            const r = await next();
            if (r && r.done) return r.value;
        } while (now() - sliceStart < budgetMs);
        await yieldOnce(mode);
    }
}

/**
 * Normalize a function result into a stepper or `null` if not chunkable.
 */
function maybeRunBudgeted(result, mode, budgetMs, signal) {
    // generator / async generator
    if (result && (typeof result[Symbol.iterator] === "function" || typeof result[Symbol.asyncIterator] === "function")) {
        return runIteratorBudgeted(/** @type {any} */ (result), mode, budgetMs, signal);
    }
    // array of steps (functions or promises)
    if (Array.isArray(result)) {
        return (async () => {
            let i = 0;
            while (i < result.length) {
                const start = now();
                do {
                    if (signal && signal.aborted) throw abortError();
                    const step = result[i++];
                    if (typeof step === "function") {
                        const v = step();
                        if (v && typeof v.then === "function") await v;
                    } else if (step && typeof step.then === "function") {
                        await step;
                    }
                } while (i < result.length && now() - start < budgetMs);
                if (i < result.length) await yieldOnce(mode);
            }
            return undefined;
        })();
    }
    return null;
}

// ───────────────────────────────────────────────────────────────────────────────
// Nesting-safe pause/resume + macro rebootstrap
// ───────────────────────────────────────────────────────────────────────────────

let _PAUSE_COUNT = 0;
let _BOOT_REQUESTED = false; // set by any deferDOM() with rebootstrap=true; fulfilled when pause count drops to 0

function pauseObservers() {
    _PAUSE_COUNT++;
    const pause = typeof _g.pauseLiveComponentsObserver === "function" ? _g.pauseLiveComponentsObserver : null;
    try {
        if (_PAUSE_COUNT === 1 && pause) pause(); // only on first enter
    } catch {}
    callHooks("onPause");
}

function resumeObservers() {
    const resume = typeof _g.resumeLiveComponentsObserver === "function" ? _g.resumeLiveComponentsObserver : null;
    try {
        _PAUSE_COUNT = Math.max(0, _PAUSE_COUNT - 1);
        if (_PAUSE_COUNT === 0 && resume) resume(); // only on full exit
    } catch {}
    callHooks("onResume");
}

function resolveBoot() {
    const w = _g;
    // consolidated bootstrapper: bootstrapLiveComponents(...) / Works/New variants
    return (
        (typeof w.bootstrapLiveComponents === "function" && w.bootstrapLiveComponents) ||
        (typeof w.bootstrapLiveComponentsWorks === "function" && w.bootstrapLiveComponentsWorks) ||
        (typeof w.bootstrapLiveComponentsNew === "function" && w.bootstrapLiveComponentsNew) ||
        null
    );
}

function scheduleRebootstrapOnce(root) {
    if (!_BOOT_REQUESTED) return;
    _BOOT_REQUESTED = false;
    const boot = resolveBoot();
    if (!boot) return; // graceful degrade
    // Run after immediate DOM writes settle (macro-task).
    setTimeout(() => {
        try {
            boot(root);
            callHooks("onRebootstrap", root);
        } catch {}
    }, 0);
}

// ───────────────────────────────────────────────────────────────────────────────
// Tiny hook bus (zero‑overhead when unused)
// ───────────────────────────────────────────────────────────────────────────────

/** @type {Set<Partial<Record<'onPause'|'onBeforeWork'|'onAfterWork'|'onResume'|'onRebootstrap'|'onError', Function>>>} */
const _HOOKS = new Set();

/**
 * Register hooks and get an unsubscribe. Zero overhead if never called.
 */
export function useDeferDomHook(h) {
    if (!h || typeof h !== "object") return () => {};
    _HOOKS.add(h);
    return () => _HOOKS.delete(h);
}

function callHooks(name, arg) {
    if (_HOOKS.size === 0) return;
    _HOOKS.forEach((h) => {
        try {
            const fn = h && h[name];
            if (typeof fn === "function") fn(arg);
        } catch {}
    });
}

// ───────────────────────────────────────────────────────────────────────────────
// Core API
// ───────────────────────────────────────────────────────────────────────────────

/**
 * Defer heavy DOM work under `root` without blocking the event loop.
 * Pauses Live’s MO observer while `fn` runs, then resumes and optionally re‑bootstraps.
 * @param {Element|Document|ShadowRoot} root
 * @param {() => (void|any|Promise<any>)} fn
 * @param {DeferOptions} [opts]
 * @returns {Promise<any>}
 */
export async function deferDOM(root, fn, opts = {}) {
    // options, defaults
    const {
        mode = _policy.mode,
        budgetMs = _policy.budgetMs,
        rebootstrap = true,
        onError = (e) => {
            if (_g.console) _g.console.error("[deferDOM]", e);
        },
        signal,
    } = opts;

    // guard root
    const isElem = !!root && (root.nodeType === 1 || root.nodeType === 9 || root.nodeType === 11) /* ShadowRoot */;
    if (!isElem) throw new Error("deferDOM: root must be an Element or Document");

    const bootRoot = root && root.nodeType === 9 ? /** @type {Document} */ (root) : root;

    if (signal && signal.aborted) {
        callHooks("onError", abortError());
        throw abortError();
    }

    pauseObservers();
    // ensure boot requested is captured for this outer session
    if (rebootstrap === true) _BOOT_REQUESTED = true;

    let done = false;
    try {
        callHooks("onBeforeWork");

        // small breather if requested
        await yieldOnce(mode);

        // run user function (budgeted if it returns a generator/array)
        const ret = fn ? fn() : undefined;
        const maybe = maybeRunBudgeted(ret, mode, budgetMs, signal);
        const result = maybe ? await maybe : ret && typeof ret.then === "function" ? await ret : ret;

        callHooks("onAfterWork");
        done = true;
        return result;
    } catch (e) {
        try {
            onError(e);
        } catch {}
        callHooks("onError", e);
        throw e;
    } finally {
        // Always attempt to resume exactly once for this enter.
        try {
            resumeObservers();
        } finally {
            // Only when all deferrals have fully resumed do we rebootstrap (once).
            if (_PAUSE_COUNT === 0 && rebootstrap === true) {
                scheduleRebootstrapOnce(/** @type {any} */ (bootRoot));
            }
        }
    }
}

/**
 * Like deferDOM but also performs a DOM morph under `root`.
 * `toNodeOrHtml` may be Node|string; pass-through `morph` options forwarded to the Live DOM engine.
 * In 'raf'/'idle' modes we progressively morph children to avoid long tasks.
 * @param {Element|Document|ShadowRoot} root
 * @param {Node|string} toNodeOrHtml
 * @param {DeferOptions} [opts]
 * @returns {Promise<void>}
 */
export async function deferMorph(root, toNodeOrHtml, opts = {}) {
    const w = _g;
    const morph = (w && (w.rawnodelivedom || w.rawnodelivedomLIS)) || null;
    if (!morph) {
        throw new Error("[deferMorph] rawnodelivedom not found on window — include live/dom first");
    }
    // Live DOM defaults preserve focus & active values; we keep them.
    
    // Resolve a workable container element
    let rootEl = /** @type {any} */ (root);
    if (root && root.nodeType === 9) {
        rootEl = /** @type {Document} */ (root).body || /** @type {Document} */ (root).documentElement;
    }
    if (!rootEl || (rootEl.nodeType !== 1 && rootEl.nodeType !== 11)) {
        throw new Error("[deferMorph] root must be an Element/ShadowRoot/Document");
    }

    const { mode = _policy.mode, budgetMs = _policy.budgetMs } = opts;

    // Progressive morph strategy (frames/idle) to avoid long tasks:
    // 1) Update attrs only (skip children) quickly.
    // 2) Grow children in chunks with { childrenOnly:true }.
    async function progressiveMorph() {
        const to = typeof toNodeOrHtml === "string" ? (typeof morph.toElement === "function" ? morph.toElement(toNodeOrHtml) : stringToElement(toNodeOrHtml)) : toNodeOrHtml;

        // Step 1: attrs only (skip children) using hook override
        morph(rootEl, to, Object.assign({ onBeforeElChildrenUpdated: () => false }, opts.morph || {}));

        // Step 2: chunked children
        const kids = [];
        let n = to.firstChild;
        while (n) {
            kids.push(n);
            n = n.nextSibling;
        }

        // Heuristic chunk size (~ proportional to budget)
        const chunkSize = Math.max(50, Math.min(1000, Math.round(budgetMs * 60))); // ~frames*budget

        for (let i = 0; i < kids.length; i += chunkSize) {
            if (opts.signal && opts.signal.aborted) throw abortError();
            // clone subset into a lightweight container
            const tmp = to.cloneNode(false);
            const frag = document.createDocumentFragment();
            for (let j = i; j < Math.min(i + chunkSize, kids.length); j++) {
                frag.appendChild(kids[j].cloneNode(true));
            }
            tmp.appendChild(frag);
            morph(rootEl, tmp, Object.assign({ childrenOnly: true }, opts.morph || {}));
            await yieldOnce(mode);
        }
    }

    function stringToElement(html) {
        const div = document.createElement("div");
        div.innerHTML = String(html || "").trim();
        return div.firstChild || document.createTextNode("");
    }

    // In 'sync' mode the morph runs as one synchronous task.
    // In 'raf'/'idle' we run the progressive path.
    const work =
        mode === "sync"
            ? () => {
                  morph(rootEl, toNodeOrHtml, opts.morph || {});
              }
            : () => progressiveMorph();

    return deferDOM(rootEl, work, opts);
}

// ───────────────────────────────────────────────────────────────────────────────
// Global Attachment & Default Export
// ───────────────────────────────────────────────────────────────────────────────

const api = { deferDOM, deferMorph, useDeferDomHook, setDeferDomPolicy, getDeferDomPolicy };

// Attach to global scope for non-module environments
if (typeof globalThis !== "undefined") {
    globalThis.rawnodeDeferDom = api;
}

export default api;
