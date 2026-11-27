
"use strict";
// resources/assets/js/reactive/libs/utils/profile.js
// Tiny profiling utility with console summary and optional overlay UI.
// Usage:
//   import { Profiler } from './profile.js';
//   const prof = new Profiler({ overlay: true, log: true });
//   prof.time('build', () => { ... });
//   const fn = prof.wrap('toggle', () => show.set(!show()));


// UPDATED: stack-wide, non-blocking Profiler (ESM). Keeps legacy class.
"use strict";

/* ===================== NEW PUBLIC API (zero deps) ===================== */
const G = typeof globalThis !== "undefined" ? globalThis : typeof window !== "undefined" ? window : {};
const HAS_PO = typeof G.PerformanceObserver === "function";
const MONO = G.performance && typeof G.performance.now === "function" ? () => G.performance.now() : () => Date.now();
let PROF_ENABLED = false;
const budgets = { sliceMs: 7, longTaskMs: 50, rafSkipsWarn: 2 }; // UPDATED
const listeners = new Set();
const plugins = new Set();

// ring buffers + pools (small, fixed)
const RECENT_MAX = 256,
    POOL_MAX = 4096;
const recent = new Array(RECENT_MAX);
let rHead = 0,
    rSize = 0;
const pool = [];
for (let i = 0; i < POOL_MAX; i++) pool.push({ i, name: "", t0: 0, lane: "normal" });
const free = Array.from({ length: POOL_MAX }, (_, i) => i); // stack of indices
const aggr = Object.create(null); // name -> {n,tot,min,max}
const hist = Object.create(null); // name -> Uint32Array buckets (10)
const sched = { slices: 0, rafSkips: 0, longTasks: 0 };
let overlay = null,
    overlayOn = false,
    rafId = 0,
    flushTimer = 0,
    po = null;

function bucket(dt) {
    // <1, <2, <4, <8, <16, <33, <50, <100, <200, >=200
    if (dt < 1) return 0;
    if (dt < 2) return 1;
    if (dt < 4) return 2;
    if (dt < 8) return 3;
    if (dt < 16) return 4;
    if (dt < 33) return 5;
    if (dt < 50) return 6;
    if (dt < 100) return 7;
    if (dt < 200) return 8;
    return 9;
}
function agg(name, dt) {
    let a = aggr[name];
    if (!a) a = aggr[name] = { n: 0, tot: 0, min: Infinity, max: -Infinity };
    a.n++;
    a.tot += dt;
    if (dt < a.min) a.min = dt;
    if (dt > a.max) a.max = dt;
    let h = hist[name];
    if (!h) h = hist[name] = new Uint32Array(10);
    h[bucket(dt)]++;
}
function pushRecent(row) {
    recent[(rHead + rSize) % RECENT_MAX] = row;
    if (rSize < RECENT_MAX) rSize++;
    else rHead = (rHead + 1) % RECENT_MAX;
}
function flushSample() {
    if (!PROF_ENABLED || listeners.size === 0) return;
    // budgeted flush (slice)
    const endAt = MONO() + budgets.sliceMs;
    sched.slices++;
    // nothing expensive; just copy keys shallowly
    const counters = {};
    for (const k in aggr) {
        counters[k] = { ...aggr[k] };
        if (MONO() >= endAt) break;
    }
    const sample = { counters, hist, sched: { ...sched }, recent: recentSlice() };
    listeners.forEach((cb) => {
        try {
            cb(sample);
        } catch {}
    });
}
function recentSlice() {
    const out = [];
    for (let i = 0; i < rSize; i++) {
        const idx = (rHead + i) % RECENT_MAX;
        out.push(recent[idx]);
    }
    return out;
}

export function startProfiling(opts = {}) {
    PROF_ENABLED = true;
    if (opts && opts.overlay === true) enableOverlay(true);
    const iv = Math.max(120, opts.sampleIntervalMs | 0 || 250);
    stopProfiling(); // clear old timers if any
    flushTimer = setInterval(() => queueMicrotask(flushSample), iv);
    if (HAS_PO) {
        try {
            po = new G.PerformanceObserver((list) => {
                list.getEntries().forEach((e) => {
                    if (e.entryType === "longtask") sched.longTasks++;
                });
            });
            po.observe({ entryTypes: ["longtask"] });
        } catch {}
    }
}
export function stopProfiling() {
    PROF_ENABLED = false;
    try {
        if (flushTimer) clearInterval(flushTimer);
    } catch {}
    flushTimer = 0;
    try {
        if (po) po.disconnect();
    } catch {}
    po = null;
    if (overlayOn) enableOverlay(false);
}
export function now() {
    return MONO();
}
export function setBudgets(b) {
    if (!b) return;
    if (typeof b.sliceMs === "number") budgets.sliceMs = b.sliceMs | 0;
    if (typeof b.longTaskMs === "number") budgets.longTaskMs = b.longTaskMs | 0;
    if (typeof b.rafSkipsWarn === "number") budgets.rafSkipsWarn = b.rafSkipsWarn | 0;
}
export function onSample(cb) {
    if (typeof cb !== "function") return () => {};
    listeners.add(cb);
    return () => listeners.delete(cb);
}
export function useProfilerPlugin(p) {
    if (!p || typeof p !== "object") return () => {};
    plugins.add(p);
    return () => plugins.delete(p);
}

export function mark(tag, data) {
    if (!PROF_ENABLED) return;
    const row = { tag: String(tag), t: MONO(), data };
    plugins.forEach((pl) => {
        try {
            pl.onMark && pl.onMark(row);
        } catch {}
    });
}
export function span(name, opts) {
    if (!PROF_ENABLED) return NOOP_SPAN;
    const idx = free.length ? free.pop() : -1;
    const rec = idx >= 0 ? pool[idx] : { i: -1, name: "", t0: 0, lane: "normal" };
    rec.name = String(name);
    rec.t0 = MONO();
    rec.lane = (opts && opts.lane) || "normal";
    return handleFor(rec);
}
export function withSpan(name, fn) {
    const h = span(name);
    try {
        const r = fn();
        return r && typeof r.then === "function" ? r.finally(() => h.end()) : (h.end(), r);
    } catch (e) {
        h.end(e);
        throw e;
    }
}

const NOOP_SPAN = { end() {} };
function handleFor(rec) {
    // Reuse a single handle per record; end() returns record to pool.
    return {
        end(err) {
            if (!PROF_ENABLED) return;
            const t1 = MONO();
            const dt = t1 - rec.t0;
            agg(rec.name, dt);
            pushRecent({ name: rec.name, dt, t0: rec.t0, t1, lane: rec.lane, err: err ? String(err) : null });
            plugins.forEach((pl) => {
                try {
                    pl.onSpan && pl.onSpan({ name: rec.name, dt, t0: rec.t0, t1, lane: rec.lane, err: err ? String(err) : null });
                } catch {}
            });
            if (rec.i >= 0) free.push(rec.i);
        },
    };
}
export function getSnapshot() {
    // lightweight view (shares hist references)
    const counters = {};
    for (const k in aggr) counters[k] = { ...aggr[k] };
    return { counters, hist, sched: { ...sched }, recent: recentSlice() };
}
export function enableOverlay(on) {
    if (!G.document) return;
    overlayOn = !!on;
    if (overlayOn && !overlay) {
        overlay = document.createElement("div");
        overlay.id = "rnr-prof";
        overlay.style.cssText =
            "position:fixed;right:12px;bottom:12px;z-index:2147483647;max-width:360px;max-height:52vh;overflow:auto;font:12px/1.35 system-ui,-apple-system,Segoe UI,Roboto,sans-serif;background:rgba(20,20,20,.85);color:#fff;border:1px solid rgba(255,255,255,.15);border-radius:.5rem;padding:.5rem .6rem;box-shadow:0 2px 10px rgba(0,0,0,.35)";
        overlay.innerHTML =
            '<div style="opacity:.85;margin-bottom:.35rem"><strong>Profiler</strong> <span style="opacity:.7">(Alt+P toggle)</span><span id="rnr-warn" style="float:right;color:#ffcf5c"></span></div><div id="rnr-agg"></div><hr style="border:none;border-top:1px solid rgba(255,255,255,.15);margin:.5rem 0;" /><div id="rnr-recent"></div>';
        document.body.appendChild(overlay);
        window.addEventListener("keydown", (e) => {
            if (e.altKey && (e.key === "p" || e.key === "P")) enableOverlay(overlay.style.display === "none");
        });
    }
    if (overlay) overlay.style.display = overlayOn ? "block" : "none";
    if (overlayOn && !rafId) rafId = (G.requestAnimationFrame || setTimeout)(renderOverlay);
}
function renderOverlay() {
    if (!overlayOn || !overlay) {
        rafId = 0;
        return;
    }
    const aggEl = overlay.querySelector("#rnr-agg");
    const recEl = overlay.querySelector("#rnr-recent");
    const warnEl = overlay.querySelector("#rnr-warn");
    const s = getSnapshot();
    const rows = Object.keys(s.counters)
        .map((k) => {
            const a = s.counters[k];
            return { k, n: a.n, avg: a.tot / Math.max(1, a.n), tot: a.tot, min: a.min, max: a.max };
        })
        .sort((a, b) => b.tot - a.tot)
        .slice(0, 6);
    aggEl.innerHTML =
        '<table style="width:100%;border-collapse:collapse"><tr style="opacity:.8"><td>span</td><td style="text-align:right">n</td><td style="text-align:right">avg</td><td style="text-align:right">tot</td></tr>' +
        rows.map((r) => `<tr><td>${esc(r.k)}</td><td style="text-align:right">${r.n}</td><td style="text-align:right">${r.avg.toFixed(2)}ms</td><td style="text-align:right">${r.tot.toFixed(1)}ms</td></tr>`).join("") +
        "</table>";
    const rec = s.recent.slice(-10).reverse();
    recEl.innerHTML = rec.map((r) => `<div><span style="opacity:.85">${esc(r.name)}</span> · <strong>${r.dt.toFixed(2)}ms</strong></div>`).join("");
    // SLO hints
    warnEl.textContent = s.sched.longTasks > 0 ? "long tasks!" : "";
    rafId = (G.requestAnimationFrame || setTimeout)(renderOverlay);
}
// function esc(s) {
//     return String(s).replace(/[&<>"']/g, (c) => ({ "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;" }[c]));
// }

/* ============= LEGACY CLASS (facade to keep back-compat) ============= */
export class Profiler {
    // UPDATED
    constructor(opts = {}) {
        this._on = !!opts.overlay;
        if (this._on) enableOverlay(true);
        startProfiling({ overlay: !!opts.overlay });
    }
    now() {
        return now();
    }
    start(label, meta) {
        const h = span(label, { data: meta });
        const id = Math.random();
        this._map || (this._map = new Map());
        this._map.set(id, h);
        return id;
    }
    end(id, extra) {
        if (!this._map) return;
        const h = this._map.get(id);
        this._map.delete(id);
        if (h && h.end) h.end();
    }
    mark(label, meta) {
        mark(label, meta);
    }
    time(label, fn) {
        return withSpan(label, fn);
    }
    timeAsync(label, fn) {
        return withSpan(label, fn);
    }
    wrap(label, fn) {
        const self = this;
        return function () {
            return withSpan(label, () => fn.apply(this, arguments));
        };
    }
    summary() {
        return getSnapshot();
    }
    toggleOverlay() {
        enableOverlay(!(this._on = !this._on));
    }
    clear() {
        /* noop: aggregates kept */
    }
}

function esc(s) {
    return String(s).replace(/[&<>"']/g, (c) => ({ "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;" }[c]));
}
