
/**
 * //resources/assets/js/reactive/libs/directives-extra.js
 * Advanced, zero-dep directives (ESM). Tree-shakable helpers:
 *  - rtransition  (CSS-first, listens to router rnr:enter/leave)
 *  - rportal      (teleport children to a target)
 *  - rintersect   (IntersectionObserver)
 *  - rresize      (ResizeObserver)
 *  - rdefer/ridle (cooperative scheduling hooks)
 *  - rhotkey      (keyboard combos; global/local scope)
 *  - rscroll      (keep-end, persist scroll)
 *  - rsuspense    (promise/signal; fallback then reveal)
 */
"use strict";

import { effect } from "./reactivity.js";

const qMicro =
    typeof queueMicrotask === "function"
        ? queueMicrotask
        : (fn) =>
              Promise.resolve()
                  .then(fn)
                  .catch(() => {});

function toGetter(x) {
    return typeof x === "function" ? x : () => x;
}
function on(el, type, fn, opts) {
    el.addEventListener(type, fn, opts);
    return () => el.removeEventListener(type, fn, opts);
}
function nextFrame(cb) {
    requestAnimationFrame(() => requestAnimationFrame(cb));
}

function prefersReducedMotion() {
    try {
        return Boolean(globalThis.matchMedia?.("(prefers-reduced-motion: reduce)")?.matches);
    } catch {
        return false;
    }
}

export function rtransition(el, preset = "fade") {
    const base = String(preset || "fade").trim();
    const cls = {
        fade: { enter: "rnr-fade-enter", enterActive: "rnr-fade-enter-active", leave: "rnr-fade-leave", leaveActive: "rnr-fade-leave-active" },
        slide: { enter: "rnr-slide-enter", enterActive: "rnr-slide-enter-active", leave: "rnr-slide-leave", leaveActive: "rnr-slide-leave-active" },
        scale: { enter: "rnr-scale-enter", enterActive: "rnr-scale-enter-active", leave: "rnr-scale-leave", leaveActive: "rnr-scale-leave-active" },
        page: { enter: "rnr-page-enter", enterActive: "rnr-page-enter-active", leave: "rnr-page-leave", leaveActive: "rnr-page-leave-active" },
    }[base] || {
        enter: `rnr-${base}-enter`,
        enterActive: `rnr-${base}-enter-active`,
        leave: `rnr-${base}-leave`,
        leaveActive: `rnr-${base}-leave-active`,
    };
    const timeoutMs = Math.max(0, Number(el?.getAttribute?.("data-transition-timeout")) || 300);

    let activeCancel = null;
    let disposed = false;
    let leaving = false;

    function clearTransitionClasses() {
        try {
            el.classList.remove(cls.enter, cls.enterActive, cls.leave, cls.leaveActive);
        } catch {}
    }

    function cancelActive() {
        if (activeCancel) {
            const fn = activeCancel;
            activeCancel = null;
            try { fn(); } catch {}
        }
    }

    const parent = el.parentNode;
    const anchor = document.createComment("r-transition:anchor");
    if (parent) {
        if (el.nextSibling) parent.insertBefore(anchor, el.nextSibling);
        else parent.appendChild(anchor);
    }
    let mo = null;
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
                    runLeave(() => {
                        leaving = false;
                        try {
                            el.remove();
                        } catch {}
                        try {
                            anchor.remove();
                        } catch {}
                        mo && mo.disconnect();
                    });
                }
            }
        });
        mo.observe(parent, { childList: true });
    }

    function runEnter() {
        cancelActive();
        if (disposed || prefersReducedMotion()) {
            clearTransitionClasses();
            return;
        }
        el.classList.add(cls.enter);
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
        nextFrame(() => {
            if (doneCalled || disposed) return;
            el.classList.add(cls.enterActive);
            el.classList.remove(cls.enter);
            el.addEventListener("transitionend", done, { once: true, capture: true });
            el.addEventListener("animationend", done, { once: true, capture: true });
            timer = setTimeout(done, timeoutMs);
        });
    }
    function runLeave(cb) {
        cancelActive();
        if (disposed || prefersReducedMotion()) {
            clearTransitionClasses();
            cb && cb();
            return;
        }
        el.classList.add(cls.leave);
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
            cb && cb();
        };
        activeCancel = done;
        nextFrame(() => {
            if (doneCalled) return;
            el.classList.add(cls.leaveActive);
            el.classList.remove(cls.leave);
            el.addEventListener("transitionend", done, { once: true, capture: true });
            el.addEventListener("animationend", done, { once: true, capture: true });
            timer = setTimeout(done, timeoutMs);
        });
    }

    runEnter();

    const onEnterEvt = () => runEnter();
    const onLeaveEvt = () => runLeave();
    el.addEventListener("rnr:enter", onEnterEvt, { passive: true });
    el.addEventListener("rnr:leave", onLeaveEvt, { passive: true });

    return () => {
        disposed = true;
        cancelActive();
        clearTransitionClasses();
        try {
            el.removeEventListener("rnr:enter", onEnterEvt);
        } catch {}
        try {
            el.removeEventListener("rnr:leave", onLeaveEvt);
        } catch {}
        try {
            mo && mo.disconnect();
        } catch {}
        try {
            anchor.remove();
        } catch {}
    };
}

export function rportal(el, targetSel) {
    const target = targetSel ? (typeof targetSel === "string" ? document.querySelector(String(targetSel)) : targetSel) : document.body;
    if (!target) return () => {};
    const start = document.createComment("r-portal:start");
    const end = document.createComment("r-portal:end");
    el.insertBefore(start, el.firstChild);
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

export function rintersect(el, handlerOrNull, opts = {}) {
    const threshold = Number(el.getAttribute("data-intersect-threshold") || opts.threshold || 0);
    const once = (el.getAttribute("data-once") || "").toLowerCase() === "true" || !!opts.once;
    if (!("IntersectionObserver" in window)) {
        if (typeof handlerOrNull === "function") handlerOrNull({ isIntersecting: true, target: el });
        else el.dataset.intersecting = "1";
        return () => {};
    }
    const io = new IntersectionObserver(
        (entries) => {
            for (const e of entries) {
                if (typeof handlerOrNull === "function") handlerOrNull(e);
                else el.dataset.intersecting = e.isIntersecting ? "1" : "0";
                if (once && e.isIntersecting) io.unobserve(el);
            }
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

export function rdefer(el, ms) {
    const t = setTimeout(() => el.dispatchEvent(new CustomEvent("rnr:deferred")), Number(ms) || 0);
    return () => clearTimeout(t);
}
export function ridle(el) {
    const useIdle = typeof requestIdleCallback === "function";
    if (useIdle) {
        const id = requestIdleCallback(() => el.dispatchEvent(new CustomEvent("rnr:idle")), { timeout: 120 });
        return () => cancelIdleCallback(id);
    }
    const t = setTimeout(() => el.dispatchEvent(new CustomEvent("rnr:idle")), 0);
    return () => clearTimeout(t);
}

function parseCombo(s) {
    s = String(s || "")
        .trim()
        .toLowerCase();
    const parts = s.split("+").map((x) => x.trim());
    return {
        meta: parts.includes("cmd") || parts.includes("meta") || parts.includes("⌘"),
        ctrl: parts.includes("ctrl"),
        alt: parts.includes("alt") || parts.includes("option"),
        shift: parts.includes("shift"),
        key: parts[parts.length - 1],
    };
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
                else if (handlerName && handlerMaybe && typeof handlerMaybe[handlerName] === "function") handlerMaybe[handlerName](e);
                else el.dispatchEvent(new CustomEvent("rnr:hotkey", { detail: { event: e, combo: comboStr } }));
            }
        },
        { passive: true }
    );
    return () => off();
}

export function rscroll(el, value) {
    const spec = String(value || "").trim();
    const keepEnd = spec.includes("keep-end");
    const persistId = (spec.startsWith("persist:") && spec.split(":")[1]) || null;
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
        qMicro(stick);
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

export function rsuspense(el, source, opts = {}) {
    const get = toGetter(source);
    const fallbackText = el.getAttribute("r-fallback") || opts.fallbackText || "Loading…";
    const fallback = document.createElement("span");
    fallback.textContent = fallbackText;
    const frag = document.createDocumentFragment();
    while (el.firstChild) frag.appendChild(el.firstChild);
    el.appendChild(fallback);
    try {
        const v = get();
        if (v && typeof v.then === "function") {
            v.then(
                () => {
                    try {
                        fallback.remove();
                    } catch {}
                    try {
                        el.appendChild(frag);
                    } catch {}
                },
                () => {
                    try {
                        fallback.remove();
                    } catch {}
                    try {
                        el.appendChild(frag);
                    } catch {}
                }
            );
            return () => {};
        }
    } catch {}
    const stop = effect(() => {
        if (!!get()) {
            try {
                fallback.remove();
            } catch {}
            try {
                el.appendChild(frag);
            } catch {}
        }
    });
    return () => {
        try {
            stop && stop();
        } catch {}
    };
}
