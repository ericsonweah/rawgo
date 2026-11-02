

"use strict";

// resources/assets/js/reactive/directives/directives-extra.js

// Advanced directives for rawnode-reactive (ESM, zero deps).
// Each directive returns a disposer function for cleanup.
// Minimal helpers used by compile-all.js (patched below).

import { effect } from "../libs/reactivity.js";

/* ───────────────────────── helpers ───────────────────────── */
function toGetter(x) {
    if (typeof x === "function") return x;
    return () => x;
}
function onIdle(cb) {
    if (typeof requestIdleCallback === "function") {
        const id = requestIdleCallback(() => cb());
        return () => cancelIdleCallback(id);
    }
    const t = setTimeout(cb, 0);
    return () => clearTimeout(t);
}
function nextTick(fn) {
    Promise.resolve()
        .then(fn)
        .catch(() => {});
}
function on(el, type, fn, opts) {
    el.addEventListener(type, fn, opts);
    return () => el.removeEventListener(type, fn, opts);
}

/* ───────────────────────── r-transition ─────────────────────────
 * Usage: <div r-transition="fade"> ... </div>
 * Presets: fade | slide | scale  → classes: rnr-<name>-enter/leave(-active)
 * Also works when node is removed: it will reinsert, animate leave, then remove.
 */
function prefersReducedMotion() {
    try {
        return Boolean(globalThis.matchMedia?.("(prefers-reduced-motion: reduce)")?.matches);
    } catch {
        return false;
    }
}

export function rtransition(el, preset = "fade") {
    const base = String(preset || "fade").trim();
    const enter = `rnr-${base}-enter`,
        enterActive = `rnr-${base}-enter-active`;
    const leave = `rnr-${base}-leave`,
        leaveActive = `rnr-${base}-leave-active`;
    const timeoutMs = Math.max(0, Number(el?.getAttribute?.("data-transition-timeout")) || 300);

    let activeCancel = null;
    let disposed = false;

    function clearTransitionClasses() {
        try {
            el.classList.remove(enter, enterActive, leave, leaveActive);
        } catch {}
    }

    function cancelActive() {
        if (activeCancel) {
            const fn = activeCancel;
            activeCancel = null;
            try { fn(); } catch {}
        }
    }

    // Enter on mount (once)
    function runEnter() {
        cancelActive();
        if (disposed || prefersReducedMotion()) {
            clearTransitionClasses();
            return;
        }
        el.classList.add(enter);
        let timer = null;
        let doneCalled = false;
        const done = () => {
            if (doneCalled) return;
            doneCalled = true;
            if (timer != null) clearTimeout(timer);
            el.removeEventListener("transitionend", done, true);
            el.removeEventListener("animationend", done, true);
            clearTransitionClasses();
            if (activeCancel === done) activeCancel = null;
        };
        activeCancel = done;
        nextTick(() => {
            if (doneCalled || disposed) return;
            el.classList.add(enterActive);
            el.classList.remove(enter);
            el.addEventListener("transitionend", done, { once: true, capture: true });
            el.addEventListener("animationend", done, { once: true, capture: true });
            timer = setTimeout(done, timeoutMs);
        });
    }

    // Leave when element is removed
    // Strategy: keep an anchor; if removed, re-insert before anchor, run leave, then remove both.
    const parent = el.parentNode;
    const anchor = document.createComment("r-transition:anchor");
    if (parent && el.nextSibling) parent.insertBefore(anchor, el.nextSibling);
    else if (parent) parent.appendChild(anchor);

    let mo = null;
    let leaving = false;
    if (parent && typeof MutationObserver !== "undefined") {
        mo = new MutationObserver((muts) => {
            if (disposed || leaving) return;
            for (const m of muts) {
                if ([...m.removedNodes].includes(el)) {
                    cancelActive();
                    if (prefersReducedMotion()) {
                        clearTransitionClasses();
                        try { anchor.remove(); } catch {}
                        mo && mo.disconnect();
                        return;
                    }
                    leaving = true;
                    try {
                        parent.insertBefore(el, anchor);
                    } catch {}
                    el.classList.add(leave);
                    let timer = null;
                    let doneCalled = false;
                    const done = () => {
                        if (doneCalled) return;
                        doneCalled = true;
                        if (timer != null) clearTimeout(timer);
                        el.removeEventListener("transitionend", done, true);
                        el.removeEventListener("animationend", done, true);
                        clearTransitionClasses();
                        try { el.remove(); } catch {}
                        try { anchor.remove(); } catch {}
                        mo && mo.disconnect();
                        leaving = false;
                        if (activeCancel === done) activeCancel = null;
                    };
                    activeCancel = done;
                    nextTick(() => {
                        if (doneCalled) return;
                        el.classList.add(leaveActive);
                        el.classList.remove(leave);
                        el.addEventListener("transitionend", done, { once: true, capture: true });
                        el.addEventListener("animationend", done, { once: true, capture: true });
                        timer = setTimeout(done, timeoutMs);
                    });
                }
            }
        });
        mo.observe(parent, { childList: true });
    }

    // Run enter after initial styles applied
    runEnter();

    return () => {
        disposed = true;
        cancelActive();
        clearTransitionClasses();
        try {
            mo && mo.disconnect();
        } catch {}
        try {
            anchor.remove();
        } catch {}
    };
}

/* ───────────────────────── r-portal ─────────────────────────
 * Usage: <div r-portal="#overlay"> ... </div>
 * Moves element's *children* to a different container, returns disposer to restore.
 */
export function rportal(el, targetSel) {
    const target = targetSel ? (typeof targetSel === "string" ? document.querySelector(String(targetSel)) : targetSel) : document.body;
    if (!target) return () => {};
    const start = document.createComment("r-portal:start");
    const end = document.createComment("r-portal:end");
    el.parentNode && el.insertBefore(start, el.firstChild);
    el.appendChild(end);

    const moved = [];
    let n = start.nextSibling;
    while (n && n !== end) {
        const next = n.nextSibling;
        moved.push(n);
        target.appendChild(n);
        n = next;
    }
    let cleaned = false;
    return () => {
        if (cleaned) return;
        cleaned = true;
        for (const node of moved) {
            try {
                if (el.isConnected !== false && end.parentNode === el) el.insertBefore(node, end);
                else node.remove?.();
            } catch {
                try { node.remove?.(); } catch {}
            }
        }
        try {
            start.remove();
            end.remove();
        } catch {}
    };
}

/* ───────────────────────── r-intersect ─────────────────────────
 * Usage: <div r-intersect="onVisible" data-intersect-threshold="0.25" data-once="true">
 * If value is a function in ctx, it is called with (entry). Otherwise toggles [data-intersecting].
 */
export function rintersect(el, handlerOrNull, opts = {}) {
    const threshold = Number(el.getAttribute("data-intersect-threshold") || opts.threshold || 0);
    const once = (el.getAttribute("data-once") || "").toLowerCase() === "true" || !!opts.once;

    if (!("IntersectionObserver" in window)) {
        // fallback: call immediately
        if (typeof handlerOrNull === "function") handlerOrNull({ isIntersecting: true, target: el });
        else el.dataset.intersecting = "1";
        return () => {};
    }

    const io = new IntersectionObserver(
        (entries) => {
            entries.forEach((e) => {
                if (typeof handlerOrNull === "function") {
                    handlerOrNull(e);
                } else {
                    el.dataset.intersecting = e.isIntersecting ? "1" : "0";
                }
                if (once && e.isIntersecting) {
                    io.unobserve(el);
                }
            });
        },
        { threshold }
    );

    io.observe(el);
    return () => {
        try {
            io.disconnect();
        } catch {}
    };
}

/* ───────────────────────── r-resize ─────────────────────────
 * Usage: <div r-resize="onSize" data-resize-throttle="100">
 * Calls handler({ width, height, entry }) on size changes.
 */
export function rresize(el, handler, opts = {}) {
    if (!("ResizeObserver" in window)) return () => {};
    const throttleMs = Number(el.getAttribute("data-resize-throttle") || opts.throttle || 0);
    let last = 0;
    const ro = new ResizeObserver((entries) => {
        const now = Date.now();
        if (throttleMs > 0 && now - last < throttleMs) return;
        last = now;
        const e = entries[0];
        const cr = e && e.borderBoxSize && e.borderBoxSize[0] ? e.borderBoxSize[0] : null;
        const width = cr ? cr.inlineSize : el.offsetWidth;
        const height = cr ? cr.blockSize : el.offsetHeight;
        if (typeof handler === "function") handler({ width, height, entry: e });
    });
    ro.observe(el);
    return () => {
        try {
            ro.disconnect();
        } catch {}
    };
}

/* ───────────────────────── r-defer / r-idle ─────────────────────────
 * Usage: <div r-defer="16"> ... heavy work later ... </div>
 *        <div r-idle> ... hydrate when browser idle ... </div>
 * Simply schedules a no-op callback you can hook via events if desired.
 */
export function rdefer(el, ms) {
    const t = setTimeout(() => el.dispatchEvent(new CustomEvent("rnr:deferred")), Number(ms) || 0);
    return () => clearTimeout(t);
}
export function ridle(el) {
    return onIdle(() => el.dispatchEvent(new CustomEvent("rnr:idle")));
}

/* ───────────────────────── r-hotkey ─────────────────────────
 * Usage: <div r-hotkey="cmd+k:openSearch"> ... </div>  // handler from ctx
 * Or:    <div r-hotkey="ctrl+enter"> ... </div>        // dispatches "rnr:hotkey" event
 * Scope: listens on document by default; add data-hotkey-scope="local" for element only.
 */
function parseCombo(s) {
    s = String(s || "")
        .trim()
        .toLowerCase();
    const parts = s.split("+").map((x) => x.trim());
    const need = {
        meta: parts.includes("cmd") || parts.includes("meta") || parts.includes("⌘"),
        ctrl: parts.includes("ctrl"),
        alt: parts.includes("alt") || parts.includes("option"),
        shift: parts.includes("shift"),
        key: parts[parts.length - 1],
    };
    return need;
}
function matchCombo(e, need) {
    const key = (e.key || "").toLowerCase();
    return !!need.meta === !!e.metaKey && !!need.ctrl === !!e.ctrlKey && !!need.alt === !!e.altKey && !!need.shift === !!e.shiftKey && need.key === key;
}
export function rhotkey(el, spec, handlerMaybe) {
    const [comboStr, handlerName] = String(spec || "").split(":");
    const combo = parseCombo(comboStr);
    const scope = (el.getAttribute("data-hotkey-scope") || "global").toLowerCase();
    const target = scope === "local" ? el : document;

    const off = on(
        target,
        "keydown",
        (e) => {
            if (matchCombo(e, combo)) {
                if (typeof handlerMaybe === "function") handlerMaybe(e);
                else if (handlerName && typeof handlerMaybe === "object" && typeof handlerMaybe[handlerName] === "function") {
                    handlerMaybe[handlerName](e);
                } else {
                    el.dispatchEvent(new CustomEvent("rnr:hotkey", { detail: { event: e, combo: comboStr } }));
                }
            }
        },
        { passive: true }
    );
    return () => off();
}

/* ───────────────────────── r-scroll ─────────────────────────
 * Usage: <div r-scroll="keep-end"> ... chat log ... </div>
 *        <div r-scroll="persist:chatA"> ... </div>
 */
export function rscroll(el, value) {
    const val = String(value || "").trim();
    const keepEnd = val.includes("keep-end");
    const persistId = (val.startsWith("persist:") && val.split(":")[1]) || null;

    // restore
    if (persistId) {
        try {
            const raw = sessionStorage.getItem("rnr:scroll:" + persistId);
            if (raw != null) el.scrollTop = parseFloat(raw) || 0;
        } catch {}
    }

    let mo = null;
    if (keepEnd && typeof MutationObserver !== "undefined") {
        const stick = () => {
            const atEnd = el.scrollTop + el.clientHeight >= el.scrollHeight - 2;
            if (atEnd) el.scrollTop = el.scrollHeight;
        };
        mo = new MutationObserver(() => stick());
        mo.observe(el, { childList: true, subtree: true });
        nextTick(() => (el.scrollTop = el.scrollHeight));
    }

    const off = on(
        el,
        "scroll",
        () => {
            if (!persistId) return;
            try {
                sessionStorage.setItem("rnr:scroll:" + persistId, String(el.scrollTop));
            } catch {}
        },
        { passive: true }
    );

    return () => {
        try {
            mo && mo.disconnect();
        } catch {}
        off();
    };
}

/* ───────────────────────── r-suspense ─────────────────────────
 * Usage: <section r-suspense="userResource" r-fallback="Loading…"> ...resolved DOM... </section>
 * - If value is a Promise/thenable → waits, then reveals.
 * - If value is a signal/getter     → shows fallback while falsy, reveals when truthy.
 */
export function rsuspense(el, source, opts = {}) {
    const get = toGetter(source);
    const fallbackAttr = el.getAttribute("r-fallback");
    const fallbackNode = document.createElement("div");
    fallbackNode.textContent = fallbackAttr != null ? String(fallbackAttr) : opts.fallbackText || "Loading…";

    // Capture children
    const frag = document.createDocumentFragment();
    while (el.firstChild) frag.appendChild(el.firstChild);

    // Show fallback immediately
    el.appendChild(fallbackNode);

    let stop = null;

    function reveal() {
        try {
            fallbackNode.remove();
        } catch {}
        try {
            el.appendChild(frag);
        } catch {}
    }

    try {
        const v = get();
        // Promise path
        if (v && typeof v.then === "function") {
            v.then(
                () => reveal(),
                () => reveal()
            );
            return () => {}; // nothing persistent
        }
    } catch {}

    // Reactive path
    stop = effect(() => {
        const ok = !!get();
        if (ok) reveal();
    });
    return () => {
        if (stop)
            try {
                stop();
            } catch {}
    };
}

// Add-on directives for rawnode-reactive.
// Handles: r-animate, r-animate:enter, r-animate:leave

/** Compile r-animate directives under root. */
export function compileExtra(root) {
    if (!root || (root.nodeType !== 1 && root.nodeType !== 11)) return () => {};
    const disposers = [];

    const els = [];
    if (root.nodeType === 1) els.push(root);
    if (root.querySelectorAll) {
        els.push(...root.querySelectorAll("[r-animate],[r-animate\\:enter],[r-animate\\:leave]"));
    }

    for (const el of els) {
        if (el._rnr_animate_bound) continue;

        const enterClass = el.getAttribute("r-animate:enter") || el.getAttribute("r-animate");
        const leaveClass = el.getAttribute("r-animate:leave") || el.getAttribute("r-animate");

        // Observe parent for add/remove
        const parent = el.parentNode || document.body;
        if (!parent) continue;

        const observer = new MutationObserver((muts) => {
            for (const m of muts) {
                // Enter
                if (Array.prototype.includes.call(m.addedNodes, el)) {
                    if (enterClass) {
                        el.classList.add(enterClass);
                        el.addEventListener("animationend", () => el.classList.remove(enterClass), { once: true });
                    }
                }
                // Leave
                if (Array.prototype.includes.call(m.removedNodes, el)) {
                    if (leaveClass) {
                        el.classList.add(leaveClass);
                        el.addEventListener("animationend", () => el.remove(), { once: true });
                    }
                }
            }
        });
        observer.observe(parent, { childList: true });

        disposers.push(() => observer.disconnect());

        el.removeAttribute("r-animate");
        el.removeAttribute("r-animate:enter");
        el.removeAttribute("r-animate:leave");

        el._rnr_animate_bound = true;
    }

    // Return cleanup function
    return function unbind() {
        for (const fn of disposers) {
            try {
                fn();
            } catch {}
        }
    };
}

export function trackDispose(el, fn) {
    if (!fn) return;
    let arr = DISPOSERS.get(el);
    if (!arr) {
        arr = [];
        DISPOSERS.set(el, arr);
    }
    arr.push(fn);
}
