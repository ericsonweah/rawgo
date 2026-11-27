
/* eslint-env es2020, browser */
"use strict";

// resources/assets/js/reactive/libs/domx.js

/**
 * DomX — build‑free, chainable DOM utility with cooperative scheduling
 * and signal‑aware bindings. Safe by default (strings → Text nodes).
 *
 * Public:
 * - $(), default export
 * - configureDomxScheduler({ mode:'microtask'|'raf'|'idle', sliceMs })
 * - use(plugin)                // plugin installer + hook bus
 * - on/off/emit                // DomX phase/event bus (for plugins & devtools)
 * - domx                        // namespace (plugins mutate/extend this)
 * - DomX (class)                // optional direct access
 */

import { effect } from "./effect-shim.js";
import { getHelpersPolicy, setHelpersPolicy, timeSlice } from "./helpers.js";

// ─────────────────────────────────────────────────────────────────────────────
// Scheduler policy (Auto-config logic preserved)
// ─────────────────────────────────────────────────────────────────────────────
let _getDirectiveSchedulerPolicy = null;
Promise.resolve()
	.then(() => import("./directives.js"))
	.then((m) => {
		if (m && typeof m.getDirectiveSchedulerPolicy === "function") {
			_getDirectiveSchedulerPolicy = m.getDirectiveSchedulerPolicy;
			const dp = _getDirectiveSchedulerPolicy();
			if (dp && dp.mode && dp.budgetMs) {
				POLICY.mode = dp.mode;
				POLICY.sliceMs = dp.budgetMs | 0;
				try {
					setHelpersPolicy({ mode: POLICY.mode, sliceMs: POLICY.sliceMs });
				} catch {}
			}
		}
	})
	.catch(() => {});

let POLICY = (() => {
	const hp = getHelpersPolicy && getHelpersPolicy();
	return { mode: (hp && hp.mode) || "microtask", sliceMs: (hp && hp.sliceMs) || 7 };
})();

export function configureDomxScheduler({ mode, sliceMs } = {}) {
	if (mode === "microtask" || mode === "raf" || mode === "idle") POLICY.mode = mode;
	if (typeof sliceMs === "number" && sliceMs > 0) POLICY.sliceMs = sliceMs | 0;
	try {
		setHelpersPolicy({ mode: POLICY.mode, sliceMs: POLICY.sliceMs });
	} catch {}
}

// ─────────────────────────────────────────────────────────────────────────────
// DomX global bus (phases & plugin orchestration)
//  - Used by plugins like transitions/instrumentation
//  - Ultra-tiny + never-throw
// ─────────────────────────────────────────────────────────────────────────────
const BUS = new Map(); // event -> Set<fn>

/**
 * Subscribe to a DomX event (e.g. "insert:end", "mutate:start").
 * Returns an unsubscribe function.
 */
export function on(event, handler) {
	if (!event || typeof handler !== "function") return () => {};
	const k = String(event);
	let set = BUS.get(k);
	if (!set) {
		set = new Set();
		BUS.set(k, set);
	}
	set.add(handler);
	return () => off(k, handler);
}

export function off(event, handler) {
	const k = String(event);
	const set = BUS.get(k);
	if (!set) return;
	try {
		set.delete(handler);
		if (set.size === 0) BUS.delete(k);
	} catch {}
}

export function emit(event, payload) {
	const k = String(event);
	const set = BUS.get(k);
	if (!set || set.size === 0) return 0;
	let n = 0;
	for (const fn of set) {
		try {
			fn(payload);
		} catch {}
		n++;
	}
	return n;
}

function hasListeners(event) {
	const set = BUS.get(String(event));
	return !!(set && set.size);
}

function phase(name, ctx, fn) {
	const startEv = `${name}:start`;
	const endEv = `${name}:end`;
	const doStart = hasListeners(startEv);
	const doEnd = hasListeners(endEv);
	if (!doStart && !doEnd) return fn();
	if (doStart) emit(startEv, ctx);
	try {
		return fn();
	} finally {
		if (doEnd) emit(endEv, ctx);
	}
}

async function phaseAsync(name, ctx, fn) {
	const startEv = `${name}:start`;
	const endEv = `${name}:end`;
	const doStart = hasListeners(startEv);
	const doEnd = hasListeners(endEv);
	if (doStart) emit(startEv, ctx);
	try {
		return await fn();
	} finally {
		if (doEnd) emit(endEv, ctx);
	}
}

// Public namespace (plugins may add helpers here, e.g. domx.enter/domx.leave)
export const domx = Object.create(null);
domx.policy = POLICY;
domx.configureScheduler = configureDomxScheduler;
domx.on = on;
domx.off = off;
domx.emit = emit;

// ─────────────────────────────────────────────────────────────────────────────
// Plugin system (install/uninstall + legacy hook bus)
// ─────────────────────────────────────────────────────────────────────────────
const PLUGS = new Set();

/**
 * use(plugin)
 * - Adds plugin (idempotent by object identity)
 * - If plugin.install(domx) exists, it is invoked once
 * - If plugin.uninstall(domx) exists, it is invoked on dispose
 * Returns an uninstaller.
 */
export function use(p) {
	if (!p || typeof p !== "object") return () => {};
	if (PLUGS.has(p)) return () => PLUGS.delete(p);

	PLUGS.add(p);

	let uninstallFromInstall = null;
	try {
		if (typeof p.install === "function") {
			const ret = p.install(domx);
			if (typeof ret === "function") uninstallFromInstall = ret;
		}
	} catch {}

	try { emit("plugin:install", { plugin: p }); } catch {}

	return () => {
		if (!PLUGS.has(p)) return;
		PLUGS.delete(p);
		try { typeof p.uninstall === "function" && p.uninstall(domx); } catch {}
		try { typeof uninstallFromInstall === "function" && uninstallFromInstall(); } catch {}
		try { emit("plugin:uninstall", { plugin: p }); } catch {}
	};
}

function plug(name, ...args) {
	PLUGS.forEach((p) => {
		try {
			const fn = p && p[name];
			if (typeof fn === "function") fn(...args);
		} catch {}
	});
}

const HAS_DOC = typeof document !== "undefined" && !!document;
const CLEANUPS = new WeakMap();

function keepCleanup(el, fn) {
	if (!fn) return;
	let set = CLEANUPS.get(el);
	if (!set) {
		set = new Set();
		CLEANUPS.set(el, set);
	}
	set.add(fn);
}

function runCleanups(el) {
	const set = CLEANUPS.get(el);
	if (!set || set.size === 0) return;
	set.forEach((fn) => {
		try { fn(); } catch {}
	});
	set.clear();
}

/** Cleanup for all *descendant elements* of `root` (not including root). */
function runDescendantCleanups(root) {
	if (!root || root.nodeType !== 1 || typeof root.querySelectorAll !== "function") return;
	const kids = root.querySelectorAll("*");
	for (let i = 0; i < kids.length; i++) runCleanups(kids[i]);
}

/** Cleanup for root + all descendants. */
function runTreeCleanups(root) {
	if (!root || root.nodeType !== 1) return;
	runDescendantCleanups(root);
	runCleanups(root);
}

// ─────────────────────────────────────────────────────────────────────────────
// Auto-dispose (optional): MutationObserver → runs DomX cleanups when nodes leave DOM
//  - Helps avoid leaks when nodes are removed outside DomX APIs (e.g. template re-render)
//  - Safe for moves: we defer + skip nodes that are still connected
// ─────────────────────────────────────────────────────────────────────────────
const G_DOMX = typeof globalThis !== "undefined"
	? globalThis
	: typeof window !== "undefined"
		? window
		: /** @type any */ ({});

const HAS_MO = typeof MutationObserver !== "undefined";
const HAS_RAF = typeof G_DOMX.requestAnimationFrame === "function";
const HAS_RIC = typeof G_DOMX.requestIdleCallback === "function";
const qMicro = typeof queueMicrotask === "function" ? queueMicrotask : (fn) => Promise.resolve().then(fn);

const AUTO_DISPOSE = {
	enabled: false,
	observer: null,
	root: null,
	pending: new Set(),
	scheduled: false,
	running: false,
	subtree: true
};

function _isConnected(node) {
	if (!node) return false;
	// Standard
	if (typeof node.isConnected === "boolean") return node.isConnected;
	// Fallback
	try {
		const r = document && document.documentElement;
		return !!(r && r.contains && node.nodeType === 1 && r.contains(node));
	} catch {
		return false;
	}
}

function _scheduleAutoDisposeFlush() {
	if (AUTO_DISPOSE.scheduled) return;
	AUTO_DISPOSE.scheduled = true;
	qMicro(() => flushAutoDispose());
}

function _enqueueAutoDispose(node) {
	if (!node) return;
	// Elements + fragments only
	if (node.nodeType !== 1 && node.nodeType !== 11) return;
	AUTO_DISPOSE.pending.add(node);
	_scheduleAutoDisposeFlush();
}

async function flushAutoDispose() {
	if (AUTO_DISPOSE.running) return;
	AUTO_DISPOSE.running = true;
	AUTO_DISPOSE.scheduled = false;

	try {
		while (AUTO_DISPOSE.pending.size) {
			const batch = Array.from(AUTO_DISPOSE.pending);
			AUTO_DISPOSE.pending.clear();

			const many = batch.length >= 64;

			const runOne = (n) => {
				if (!n) return;

				// If it got moved/reinserted, do nothing
				if (n.nodeType === 1 && _isConnected(n)) return;

				// Fragment: dispose its element children (if still disconnected)
				if (n.nodeType === 11) {
					const kids = Array.from(n.childNodes || []);
					for (let i = 0; i < kids.length; i++) {
						const k = kids[i];
						if (k && k.nodeType === 1 && !_isConnected(k)) {
							runTreeCleanups(k);
							if (hasListeners("dispose:auto")) emit("dispose:auto", { el: k });
						}
					}
					return;
				}

				// Element subtree
				runTreeCleanups(n);
				if (hasListeners("dispose:auto")) emit("dispose:auto", { el: n });
			};

			if (!many) {
				for (let i = 0; i < batch.length; i++) runOne(batch[i]);
			} else {
				// Budgeted cleanup to avoid long tasks
				const hp = (typeof getHelpersPolicy === "function" && getHelpersPolicy()) || POLICY;
				let i = 0;
				await timeSlice(
					function* step() {
						const end = Date.now() + Math.max(3, (hp && hp.sliceMs) || 7);
						while (i < batch.length && Date.now() < end) {
							runOne(batch[i++]);
							yield;
						}
						return i < batch.length;
					},
					{ sliceMs: (hp && hp.sliceMs) || 7, mode: (hp && hp.mode) || "microtask" }
				);
			}
		}
	} finally {
		AUTO_DISPOSE.running = false;
	}
}

export function configureDomxAutoDispose({ enabled, root, subtree } = {}) {
	if (!HAS_DOC || !HAS_MO) return false;

	if (typeof subtree === "boolean") AUTO_DISPOSE.subtree = subtree;

	if (enabled === false) {
		AUTO_DISPOSE.enabled = false;
		try { AUTO_DISPOSE.observer && AUTO_DISPOSE.observer.disconnect(); } catch {}
		AUTO_DISPOSE.observer = null;
		AUTO_DISPOSE.root = null;
		AUTO_DISPOSE.pending.clear();
		AUTO_DISPOSE.scheduled = false;
		AUTO_DISPOSE.running = false;
		return true;
	}

	if (enabled === true) AUTO_DISPOSE.enabled = true;

	if (!AUTO_DISPOSE.enabled) return false;

	const r = (root && root.nodeType === 1) ? root : document.documentElement;
	AUTO_DISPOSE.root = r;

	if (!AUTO_DISPOSE.observer) {
		AUTO_DISPOSE.observer = new MutationObserver((recs) => {
			for (let i = 0; i < recs.length; i++) {
				const rec = recs[i];
				const removed = rec && rec.removedNodes;
				if (!removed || removed.length === 0) continue;

				for (let j = 0; j < removed.length; j++) {
					_enqueueAutoDispose(removed[j]);
				}
			}
		});
	}

	try {
		AUTO_DISPOSE.observer.disconnect();
		AUTO_DISPOSE.observer.observe(r, { childList: true, subtree: AUTO_DISPOSE.subtree });
	} catch {}

	return true;
}

// Expose auto-dispose on namespace
domx.autoDispose = AUTO_DISPOSE;
domx.configureAutoDispose = configureDomxAutoDispose;

// ─────────────────────────────────────────────────────────────────────────────
// Measure/Mutate pipeline (FastDOM-like) — prevents layout thrash
//  - domx.measure(fn) queues layout reads
//  - domx.mutate(fn) queues writes
//  - Groups reads before writes, scheduled by pipeline policy
// ─────────────────────────────────────────────────────────────────────────────
const PIPE_POLICY = {
	mode: HAS_RAF ? "raf" : "microtask",
	sliceMs: 7
};

export function configureDomxPipeline({ mode, sliceMs } = {}) {
	if (mode === "microtask" || mode === "raf" || mode === "idle") PIPE_POLICY.mode = mode;
	if (typeof sliceMs === "number" && sliceMs > 0) PIPE_POLICY.sliceMs = sliceMs | 0;
}

const MEASURE_Q = [];
const MUTATE_Q = [];
let PIPE_SCHEDULED = false;
let PIPE_RUNNING = false;

function _schedulePipeline() {
	if (PIPE_SCHEDULED) return;
	PIPE_SCHEDULED = true;

	const doFlush = () => flushDomxPipeline();

	if (PIPE_POLICY.mode === "raf" && HAS_RAF) {
		G_DOMX.requestAnimationFrame(() => doFlush());
		return;
	}
	if (PIPE_POLICY.mode === "idle" && HAS_RIC) {
		G_DOMX.requestIdleCallback(() => doFlush(), { timeout: 40 });
		return;
	}
	qMicro(doFlush);
}

function _pushTask(q, fn, resolve, reject) {
	q.push({ fn, resolve, reject });
	_schedulePipeline();
}

export function measure(fn) {
	return new Promise((resolve, reject) => {
		if (typeof fn !== "function") { resolve(undefined); return; }
		_pushTask(MEASURE_Q, fn, resolve, reject);
	});
}

export function mutate(fn) {
	return new Promise((resolve, reject) => {
		if (typeof fn !== "function") { resolve(undefined); return; }
		_pushTask(MUTATE_Q, fn, resolve, reject);
	});
}

async function _runTasks(label, tasks) {
	if (!tasks.length) return;

	const ctx = { op: "pipeline", label, count: tasks.length };

	// Small fast path
	if (tasks.length < 32) {
		const ev = `pipeline:${label}`;
		const doStart = hasListeners(`${ev}:start`);
		const doEnd = hasListeners(`${ev}:end`);
		if (doStart) emit(`${ev}:start`, ctx);

		for (let i = 0; i < tasks.length; i++) {
			const t = tasks[i];
			try {
				const v = t.fn();
				t.resolve(v);
			} catch (e) {
				try { t.reject(e); } catch {}
			}
		}

		if (doEnd) emit(`${ev}:end`, ctx);
		return;
	}

	// Budgeted path
	await phaseAsync(`pipeline:${label}`, ctx, async () => {
		let i = 0;
		await timeSlice(
			function* step() {
				const end = Date.now() + Math.max(3, PIPE_POLICY.sliceMs | 0);
				while (i < tasks.length && Date.now() < end) {
					const t = tasks[i++];
					try {
						const v = t.fn();
						t.resolve(v);
					} catch (e) {
						try { t.reject(e); } catch {}
					}
					yield;
				}
				return i < tasks.length;
			},
			{ sliceMs: PIPE_POLICY.sliceMs | 0, mode: PIPE_POLICY.mode }
		);
	});
}

export async function flushDomxPipeline() {
	if (PIPE_RUNNING) return;
	PIPE_RUNNING = true;
	PIPE_SCHEDULED = false;

	try {
		// Copy current tasks (new tasks go to next tick)
		const m = MEASURE_Q.splice(0);
		const w = MUTATE_Q.splice(0);

		await _runTasks("measure", m);
		await _runTasks("mutate", w);
	} finally {
		PIPE_RUNNING = false;

		// If anything arrived during flush, schedule another
		if (MEASURE_Q.length || MUTATE_Q.length) _schedulePipeline();
	}
}

// Expose pipeline on namespace
domx.pipeline = PIPE_POLICY;
domx.configurePipeline = configureDomxPipeline;
domx.flushPipeline = flushDomxPipeline;
domx.measure = measure;
domx.mutate = mutate;

// ─────────────────────────────────────────────────────────────────────────────
// Directive lifecycle bus
// - compiler/morph/directives can emit: domx.directive("mount:start", meta)
// - plugins/devtools can listen: on("directive:mount:start", fn)
// ─────────────────────────────────────────────────────────────────────────────
export function directivePhase(phase, meta) {
	try { emit(`directive:${String(phase)}`, meta); } catch {}
}
domx.directive = directivePhase;

// ─────────────────────────────────────────────────────────────────────────────
// Selector / Node helpers
// ─────────────────────────────────────────────────────────────────────────────

function unwrapRoot(root) {
	if (!root) return null;
	// Unwrap DomX wrapper if passed as root
	if (root && typeof root.el !== "undefined" && root.nodeType == null) return root.el;
	return root;
}

function toArray(sel, root) {
	if (!HAS_DOC) return [];

	// ready callback: $(fn)
	if (typeof sel === "function") {
		const fn = sel;
		if (document.readyState === "loading") {
			document.addEventListener("DOMContentLoaded", () => { try { fn(); } catch {} }, { once: true });
		} else {
			try { fn(); } catch {}
		}
		return [];
	}

	const scope = unwrapRoot(root) || document;

	// Safety check: ensure scope supports querying
	if (typeof scope.querySelectorAll !== "function") return [];

	if (typeof sel === "string") return Array.from(scope.querySelectorAll(sel));
	if (!sel) return [];
	if (sel.nodeType != null) return [sel];

	// DomX wrapper passed as selector
	if (sel && typeof sel._ !== "undefined" && Array.isArray(sel._)) return sel._.slice();

	if (sel instanceof NodeList || Array.isArray(sel)) return Array.from(sel);
	return [];
}

function toNode(x, { unsafe = false, clone = false } = {}) {
	if (x == null) return document.createTextNode("");

	// Unwrap DomX
	if (x && typeof x.el !== "undefined" && x.nodeType == null) x = x.el;

	// Node
	if (x && x.nodeType != null) return clone ? x.cloneNode(true) : x;

	// Array of nodes/values
	if (Array.isArray(x)) {
		const frag = document.createDocumentFragment();
		for (let i = 0; i < x.length; i++) frag.appendChild(toNode(x[i], { unsafe, clone: false }));
		return frag;
	}

	// String: safe by default
	if (typeof x === "string") {
		if (unsafe !== true) return document.createTextNode(x);
		const tpl = document.createElement("template");
		tpl.innerHTML = x;
		return tpl.content;
	}

	return document.createTextNode(String(x));
}

// Insert-phase emitter (for plugins / transitions)
function emitInsertPhase(phaseName, nodes, ctxBase) {
	const ev = `insert:${phaseName}`;
	if (!hasListeners(ev)) return;
	for (let i = 0; i < nodes.length; i++) {
		const n = nodes[i];
		if (n && n.nodeType === 1) emit(ev, Object.assign({ el: n }, ctxBase));
	}
}

// ─────────────────────────────────────────────────────────────────────────────
// Core collection
// ─────────────────────────────────────────────────────────────────────────────
export class DomX {
	/** @param {Element[]} nodes */
	constructor(nodes) {
		const seen = new Set();
		/** @type {Element[]} */
		this._ = [];
		for (let i = 0; i < nodes.length; i++) {
			const n = nodes[i];
			if (n && n.nodeType === 1 && seen.has(n) === false) {
				seen.add(n);
				this._.push(n);
			}
		}
	}

	get el() { return this._[0] || null; }

	// ——— Traversal / selection
	get length() { return this._.length; }
	get(i) { return this._[i | 0] || null; }
	first() { return new DomX(this._.length ? [this._[0]] : []); }
	last() { return new DomX(this._.length ? [this._[this._.length - 1]] : []); }
	eq(i) {
		const n = this.get(i);
		return new DomX(n ? [n] : []);
	}
	each(fn) {
		for (let i = 0; i < this._.length; i++) fn.call(this._[i], this._[i], i);
		return this;
	}
	map(fn) { return this._.map((el, i) => fn.call(el, el, i)); }
	filter(fn) { return new DomX(this._.filter((el, i) => !!fn.call(el, el, i))); }

	find(sel) {
		if (!HAS_DOC) return new DomX([]);
		const out = [];
		this.each((el) => out.push(...el.querySelectorAll(sel)));
		return new DomX(out);
	}
	findAll(sel) { return this.find(sel); }
	closest(sel) {
		const out = [];
		this.each((el) => {
			const n = el.closest(sel);
			if (n) out.push(n);
		});
		return new DomX(out);
	}
	children(sel) {
		const out = [];
		this.each((el) => out.push(...el.children));
		const c = new DomX(out);
		return sel ? c.filter((n) => n.matches(sel)) : c;
	}
	parent() {
		const out = [];
		this.each((el) => {
			if (el.parentElement) out.push(el.parentElement);
		});
		return new DomX(out);
	}

	// ——— Lifecycle helpers
	/** Register a cleanup disposer for each element. */
	cleanup(fn) {
		if (typeof fn !== "function") return this;
		return this.each((el) => keepCleanup(el, fn));
	}

	/** Dispose cleanups for each element + descendants. */
	dispose() {
		return this.each((el) => runTreeCleanups(el));
	}

	// ——— Measure/Mutate helpers (pipeline)
	measure(fn) { return measure(fn); }
	mutate(fn) { return mutate(fn); }

	// ——— Geometry & Inspection
	rect() { return this.get(0)?.getBoundingClientRect(); }
	clone(deep = true) {
		const out = [];
		this.each((el) => out.push(el.cloneNode(deep)));
		return new DomX(out);
	}

	// ——— Content (safe-by-default)
	text(v) {
		if (v === undefined) return this.get(0)?.textContent ?? "";
		return phase("mutate", { op: "text", count: this._.length }, () => {
			return this.each((el) => {
				if (el.firstElementChild) runDescendantCleanups(el);
				el.textContent = String(v ?? "");
				plug("onUpdate", el);
			});
		});
	}

	html(v, { unsafe = false } = {}) {
		if (v === undefined) return this.get(0)?.innerHTML ?? "";
		if (unsafe === true) {
			return phase("htmlUnsafe", { op: "html", count: this._.length }, () => {
				return this.each((el) => {
					if (el.firstElementChild) runDescendantCleanups(el);
					plug("beforeHtml", el, v);
					el.innerHTML = String(v ?? "");
					plug("afterHtml", el);
					plug("onUpdate", el);
				});
			});
		}
		return phase("mutate", { op: "htmlSafe", count: this._.length }, () => {
			return this.each((el) => {
				if (el.firstElementChild) runDescendantCleanups(el);
				el.textContent = String(v ?? "");
				plug("onUpdate", el);
			});
		});
	}

	htmlUnsafe(v) { return this.html(v, { unsafe: true }); }

	bindHtml(getter, { unsafe = false, sanitize } = {}) {
		return this.each((el) => {
			const stop = effect(() => {
				let next = getter();
				if (unsafe === true) {
					if (typeof sanitize === "function") next = sanitize(next);
					if (el.firstElementChild) runDescendantCleanups(el);
					plug("beforeHtml", el, next);
					el.innerHTML = String(next ?? "");
					plug("afterHtml", el);
				} else {
					if (el.firstElementChild) runDescendantCleanups(el);
					el.textContent = String(next ?? "");
				}
				plug("onUpdate", el);
			});
			keepCleanup(el, stop);
		});
	}

	// ——— Attributes / props / dataset / aria
	attr(name, val) {
		if (typeof name === "object") {
			const o = name;
			return phase("mutate", { op: "attr:object", count: this._.length }, () => {
				return this.each((el) => {
					for (const k in o) el.setAttribute(k, String(o[k]));
				});
			});
		}
		if (val === undefined) return this.get(0)?.getAttribute(name);
		return phase("mutate", { op: "attr", name, count: this._.length }, () => {
			return this.each((el) => el.setAttribute(name, String(val)));
		});
	}
	removeAttr(name) {
		return phase("mutate", { op: "removeAttr", name, count: this._.length }, () => {
			return this.each((el) => el.removeAttribute(name));
		});
	}
	prop(name, val) {
		if (val === undefined) return this.get(0)?.[name];
		return phase("mutate", { op: "prop", name, count: this._.length }, () => {
			return this.each((el) => { el[name] = val; });
		});
	}
	data(name, val) {
		if (typeof name === "object") {
			const o = name;
			return phase("mutate", { op: "data:object", count: this._.length }, () => {
				return this.each((el) => {
					for (const k in o) el.dataset[k] = String(o[k]);
				});
			});
		}
		if (val === undefined) return this.get(0)?.dataset?.[name];
		return phase("mutate", { op: "data", name, count: this._.length }, () => {
			return this.each((el) => { el.dataset[name] = String(val); });
		});
	}
	aria(name, val) {
		if (typeof name === "object") return this.attr(Object.fromEntries(Object.entries(name).map(([k, v]) => [`aria-${k}`, v])));
		if (val === undefined) return this.attr(`aria-${name}`);
		return this.attr(`aria-${name}`, val);
	}

	// ——— Styles / Classes / CSS Variables
	css(name, val) {
		if (typeof name === "object") {
			const o = name;
			return phase("mutate", { op: "css:object", count: this._.length }, () => {
				return this.each((el) => {
					for (const k in o) el.style[k] = String(o[k]);
				});
			});
		}
		if (val === undefined) {
			const el = this.get(0);
			return el ? getComputedStyle(el)[name] : undefined;
		}
		return phase("mutate", { op: "css", name, count: this._.length }, () => {
			return this.each((el) => { el.style[name] = String(val); });
		});
	}

	cssVar(name, val) {
		const fix = (n) => (String(n).startsWith("--") ? String(n) : `--${n}`);
		if (typeof name === "object") {
			return phase("mutate", { op: "cssVar:object", count: this._.length }, () => {
				return this.each((el) => {
					for (const k in name) el.style.setProperty(fix(k), String(name[k]));
				});
			});
		}
		if (val === undefined) {
			const el = this.get(0);
			return el ? getComputedStyle(el).getPropertyValue(fix(name)).trim() : "";
		}
		return phase("mutate", { op: "cssVar", name, count: this._.length }, () => {
			return this.each((el) => el.style.setProperty(fix(name), String(val)));
		});
	}

	addClass(c) {
		return phase("mutate", { op: "addClass", count: this._.length }, () => {
			return this.each((el) => el.classList.add(...String(c).split(/\s+/).filter(Boolean)));
		});
	}
	removeClass(c) {
		return phase("mutate", { op: "removeClass", count: this._.length }, () => {
			return this.each((el) => el.classList.remove(...String(c).split(/\s+/).filter(Boolean)));
		});
	}
	toggleClass(c, force) {
		return phase("mutate", { op: "toggleClass", count: this._.length }, () => {
			return this.each((el) => el.classList.toggle(String(c), !!force));
		});
	}
	hasClass(c) {
		const el = this.get(0);
		return !!(el && el.classList.contains(String(c)));
	}

	// ——— Animation
	animate(keyframes, options) {
		return phase("mutate", { op: "animate", count: this._.length }, () => {
			return this.each((el) => {
				if (el.animate) el.animate(keyframes, options);
			});
		});
	}

	// ——— Value helpers
	val(v) {
		if (v === undefined) {
			const el = this.get(0);
			return el ? ("value" in el ? el.value : "") : "";
		}
		return phase("mutate", { op: "val", count: this._.length }, () => {
			return this.each((el) => {
				if ("value" in el) el.value = v;
			});
		});
	}

	// ——— DOM insert/remove
	append(x, opts) {
		return phase("mutate", { op: "append", count: this._.length }, () => {
			return this.each((el) => {
				const n = toNode(x, opts);
				emitInsertPhase("start", [n], { parent: el, op: "append" });
				el.append(n);
				emitInsertPhase("end", [n], { parent: el, op: "append" });
			});
		});
	}
	prepend(x, opts) {
		return phase("mutate", { op: "prepend", count: this._.length }, () => {
			return this.each((el) => {
				const n = toNode(x, opts);
				emitInsertPhase("start", [n], { parent: el, op: "prepend" });
				el.prepend(n);
				emitInsertPhase("end", [n], { parent: el, op: "prepend" });
			});
		});
	}
	before(x, opts) {
		return phase("mutate", { op: "before", count: this._.length }, () => {
			return this.each((el) => {
				const n = toNode(x, opts);
				emitInsertPhase("start", [n], { parent: el.parentNode, op: "before" });
				el.before(n);
				emitInsertPhase("end", [n], { parent: el.parentNode, op: "before" });
			});
		});
	}
	after(x, opts) {
		return phase("mutate", { op: "after", count: this._.length }, () => {
			return this.each((el) => {
				const n = toNode(x, opts);
				emitInsertPhase("start", [n], { parent: el.parentNode, op: "after" });
				el.after(n);
				emitInsertPhase("end", [n], { parent: el.parentNode, op: "after" });
			});
		});
	}
	replaceWith(x, opts) {
		return phase("mutate", { op: "replaceWith", count: this._.length }, () => {
			return this.each((el) => {
				const n = toNode(x, opts);
				if (el.firstElementChild) runDescendantCleanups(el);
				emitInsertPhase("start", [n], { parent: el.parentNode, op: "replaceWith" });
				el.replaceWith(n);
				emitInsertPhase("end", [n], { parent: (n && n.parentNode) || null, op: "replaceWith" });
			});
		});
	}
	wrap(wrapper) {
		return phase("mutate", { op: "wrap", count: this._.length }, () => {
			return this.each((el) => {
				const w = wrapper && wrapper.nodeType != null
					? wrapper.cloneNode(true)
					: toNode(String(wrapper), { unsafe: true });

				const parent = el.parentNode;
				if (!parent) return;
				parent.insertBefore(w, el);
				w.appendChild(el);
			});
		});
	}
	unwrap() {
		return phase("mutate", { op: "unwrap", count: this._.length }, () => {
			return this.each((el) => {
				const p = el.parentNode;
				if (!p || !p.parentNode) return;
				p.parentNode.insertBefore(el, p);
				if (p.childNodes.length === 0) p.parentNode.removeChild(p);
			});
		});
	}
	empty() {
		return phase("mutate", { op: "empty", count: this._.length }, () => {
			return this.each((el) => {
				if (el.firstElementChild) runDescendantCleanups(el);
				runCleanups(el);
				el.textContent = "";
				plug("onUpdate", el);
			});
		});
	}
	remove() {
		return phase("remove", { op: "remove", count: this._.length }, () => {
			return this.each((el) => {
				// Deep dispose before physical removal
				runTreeCleanups(el);
				if (el.parentNode) el.parentNode.removeChild(el);
			});
		});
	}

	/** jQuery-like: append this collection into target(s). */
	appendTo(target, opts) {
		const targets = $(target);
		if (targets.length === 0) return this;
		const nodes = this._;

		targets.each((parent, ti) => {
			const isLastTarget = ti === targets.length - 1;
			for (let ni = 0; ni < nodes.length; ni++) {
				const src = nodes[ni];
				const n = (!isLastTarget) ? src.cloneNode(true) : src;
				emitInsertPhase("start", [n], { parent, op: "appendTo" });
				parent.appendChild(n);
				emitInsertPhase("end", [n], { parent, op: "appendTo" });
			}
		});
		return this;
	}

	/** jQuery-like: prepend this collection into target(s). */
	prependTo(target, opts) {
		const targets = $(target);
		if (targets.length === 0) return this;
		const nodes = this._;

		targets.each((parent, ti) => {
			const isLastTarget = ti === targets.length - 1;
			const ref = parent.firstChild || null;
			for (let ni = 0; ni < nodes.length; ni++) {
				const src = nodes[ni];
				const n = (!isLastTarget) ? src.cloneNode(true) : src;
				emitInsertPhase("start", [n], { parent, op: "prependTo" });
				parent.insertBefore(n, ref);
				emitInsertPhase("end", [n], { parent, op: "prependTo" });
			}
		});
		return this;
	}

	// ——— Events (DOM events)
	on(types, handler, opts) {
		const names = String(types).trim().split(/\s+/);
		return this.each((el) => {
			for (let i = 0; i < names.length; i++) {
				el.addEventListener(names[i], handler, opts);
				keepCleanup(el, () => el.removeEventListener(names[i], handler, opts));
				plug("onEventBind", el, names[i]);
			}
		});
	}
	off(types, handler, opts) {
		const names = String(types).trim().split(/\s+/);
		return this.each((el) => {
			for (let i = 0; i < names.length; i++) {
				try { el.removeEventListener(names[i], handler, opts); } catch {}
			}
		});
	}
	once(type, handler, opts) {
		// Prefer native once when available
		const o = Object.assign({}, opts || {}, { once: true });
		return this.on(type, handler, o);
	}
	delegate(selector, type, handler, opts) {
		return this.each((root) => {
			const wrap = (e) => {
				let n = e.target;
				while (n && n !== root) {
					if (n.matches && n.matches(selector)) {
						handler.call(n, e, n);
						break;
					}
					n = n.parentNode;
				}
			};
			root.addEventListener(type, wrap, Object.assign({ capture: true }, opts || {}));
			keepCleanup(root, () => root.removeEventListener(type, wrap, Object.assign({ capture: true }, opts || {})));
			plug("onDelegateBind", root, selector, type);
		});
	}

	onClickOutside(handler) {
		return this.each((el) => {
			const fn = (e) => {
				if (!el.contains(e.target) && el !== e.target) handler(e, el);
			};
			setTimeout(() => document.addEventListener("click", fn), 0);
			keepCleanup(el, () => document.removeEventListener("click", fn));
		});
	}

	onIntersect(enterFn, exitFnOrOpts, opts) {
		const exitFn = typeof exitFnOrOpts === "function" ? exitFnOrOpts : null;
		const options = typeof exitFnOrOpts === "object" ? exitFnOrOpts : (opts || {});
		if (!("IntersectionObserver" in window)) return this;

		const observer = new IntersectionObserver((entries) => {
			entries.forEach((entry) => {
				if (entry.isIntersecting) {
					if (enterFn) enterFn(entry);
				} else {
					if (exitFn) exitFn(entry);
				}
			});
		}, options);

		return this.each((el) => {
			observer.observe(el);
			keepCleanup(el, () => observer.unobserve(el));
		});
	}

	trigger(type, detail) {
		return this.each((el) => {
			try {
				el.dispatchEvent(new CustomEvent(type, { detail, bubbles: true, cancelable: true }));
			} catch {}
		});
	}

	// ——— Reactive bindings
	bindText(sig) {
		return this.each((el) => {
			const stop = effect(() => {
				el.textContent = String(sig());
				plug("onUpdate", el);
			});
			keepCleanup(el, stop);
		});
	}
	bindAttr(name, sig) {
		return this.each((el) => {
			const stop = effect(() => {
				const v = sig();
				const propIsBool = (name in el) && (typeof el[name] === "boolean");
				if (propIsBool) {
					el[name] = !!v;
					if (v) el.setAttribute(name, "");
					else el.removeAttribute(name);
				} else {
					if (v == null || v === false) el.removeAttribute(name);
					else el.setAttribute(name, v === true ? "" : String(v));
				}
				try { plug && plug("onUpdate", el); } catch {}
			});
			keepCleanup(el, stop);
		});
	}
	bindProp(name, sig) {
		return this.each((el) => {
			const stop = effect(() => {
				el[name] = sig();
				try { plug && plug("onUpdate", el); } catch {}
			});
			keepCleanup(el, stop);
		});
	}
	bindClass(sigOrObj) {
		return this.each((el) => {
			if (typeof sigOrObj === "function") {
				const stop = effect(() => {
					const map = sigOrObj() || {};
					for (const k in map) el.classList.toggle(k, !!map[k]);
				});
				keepCleanup(el, stop);
			} else if (sigOrObj && typeof sigOrObj === "object") {
				for (const k in sigOrObj) el.classList.toggle(k, !!sigOrObj[k]);
			}
		});
	}
	bindStyle(sig) {
		return this.each((el) => {
			const stop = effect(() => {
				const m = sig() || {};
				for (const k in m) el.style[k] = String(m[k]);
			});
			keepCleanup(el, stop);
		});
	}
	show(sig, display = "") {
		return this.each((el) => {
			const stop = effect(() => {
				el.style.display = sig() ? display : "none";
			});
			keepCleanup(el, stop);
		});
	}

	// ——— Two-way model binding
	model(sig, { parse, format } = {}) {
		const isSig = sig && typeof sig === "function" && typeof sig.set === "function";
		if (!isSig) return this;
		return this.each((el) => {
			const onIn = () => {
				let v;
				const t = el.type && el.type.toLowerCase();
				if (t === "checkbox") v = !!el.checked;
				else if (t === "radio") {
					if (el.checked) v = el.value;
					else return;
				} else if (el.tagName === "SELECT" && el.multiple) v = Array.from(el.selectedOptions).map((o) => o.value);
				else v = el.value;
				sig.set(typeof parse === "function" ? parse(v, el) : v);
			};
			el.addEventListener("input", onIn, { passive: true });
			el.addEventListener("change", onIn, { passive: true });
			keepCleanup(el, () => {
				try {
					el.removeEventListener("input", onIn);
					el.removeEventListener("change", onIn);
				} catch {}
			});

			const stop = effect(() => {
				const src = sig();
				const t = el.type && el.type.toLowerCase();
				const v = typeof format === "function" ? format(src, el) : src;
				if (t === "checkbox") el.checked = !!v;
				else if (t === "radio") el.checked = String(v) === el.value;
				else if (el.tagName === "SELECT" && el.multiple && Array.isArray(v)) {
					const set = new Set(v.map(String));
					Array.from(el.options).forEach((o) => (o.selected = set.has(o.value)));
				} else if ("value" in el) {
					el.value = v ?? "";
				}
			});
			keepCleanup(el, stop);
		});
	}

	// ——— Cooperative List Binding
	bindList(getter, opts = {}) {
		const policy = (typeof getHelpersPolicy === "function" && getHelpersPolicy()) || { mode: "microtask", sliceMs: 7 };
		const keyOf = typeof opts.keyOf === "function" ? opts.keyOf : (_x, i) => i;
		const render = typeof opts.render === "function" ? opts.render : (x) => document.createTextNode(String(x));
		const update = (typeof opts.update === "function") ? opts.update : null;
		const empty = (typeof opts.empty === "function") ? opts.empty : null;

		return this.each((root) => {
			const byKey = new Map();
			let emptyNode = null;

			function ensureEmptyPlaceholder(listLen) {
				if (listLen === 0) {
					if (!emptyNode && empty) {
						emptyNode = empty();
						if (emptyNode) root.appendChild(emptyNode);
					}
				} else if (emptyNode) {
					try { emptyNode.remove(); } catch {}
					emptyNode = null;
				}
			}

			function mountItem(item, key, i, beforeNode) {
				const el = render(item, i);
				if (opts.keyOf && el && el.dataset) {
					try { el.dataset.id = String(key); } catch {}
				}
				if (update) {
					try { update(el, item, i, true); } catch {}
				}
				root.insertBefore(el, beforeNode || null);
				byKey.set(key, el);
				return el;
			}

			function reuseItem(el, item, i) {
				if (update) {
					try { update(el, item, i, false); } catch {}
				}
				return el;
			}

			async function reconcile(next) {
				const nextKeys = new Array(next.length);
				const nextNodes = new Array(next.length);

				for (let i = 0; i < next.length; i++) {
					const item = next[i];
					const key = keyOf(item, i);
					nextKeys[i] = key;
					let el = byKey.get(key);
					if (!el) {
						const before = root.childNodes[i] || null;
						el = mountItem(item, key, i, before);
					} else {
						reuseItem(el, item, i);
					}
					nextNodes[i] = el;
				}

				if (byKey.size > next.length) {
					const alive = new Set(nextKeys);
					for (const [k, n] of Array.from(byKey.entries())) {
						if (!alive.has(k)) {
							byKey.delete(k);
							try { runTreeCleanups(n); } catch {}
							if (n.parentNode === root) root.removeChild(n);
						}
					}
				}

				const budgeted = nextNodes.length >= 400;
				const placeOne = (i) => {
					const want = nextNodes[i];
					const at = root.childNodes[i] || null;
					if (at !== want) root.insertBefore(want, at);
				};

				if (budgeted) {
					let i = 0;
					await timeSlice(
						function* step() {
							const end = Date.now() + Math.max(3, policy.sliceMs);
							while (i < nextNodes.length && Date.now() < end) {
								placeOne(i++);
								yield;
							}
							return i < nextNodes.length;
						},
						{ sliceMs: policy.sliceMs, mode: policy.mode }
					);
				} else {
					for (let i = 0; i < nextNodes.length; i++) placeOne(i);
				}

				ensureEmptyPlaceholder(next.length);
			}

			const stop = effect(() => {
				const arr = (typeof getter === "function" ? getter() : getter) || [];
				reconcile(arr);
			});
			keepCleanup(root, stop);
		});
	}

	// ——— Misc
	toggle(show, display = "") {
		return this.each((el) => { el.style.display = show ? display : "none"; });
	}
	focus(opts) {
		return this.each((el) => { try { el.focus(opts || {}); } catch {} });
	}
	scrollIntoView(opts) {
		return this.each((el) => { try { el.scrollIntoView(opts || { block: "nearest" }); } catch {} });
	}
	pipe(fn) {
		if (typeof fn === "function") fn(this);
		return this;
	}
	async batch(fn) {
		const items = this._;
		let i = 0;
		await timeSlice(
			function* stepper() {
				while (i < items.length) {
					fn(items[i], i);
					i++;
					yield;
				}
			},
			{ sliceMs: POLICY.sliceMs, mode: POLICY.mode }
		);
		return this;
	}
}

// Back‑compat: expose `.el`
Object.defineProperty(DomX.prototype, "el", {
	get() { return this.get(0); }
});

export function $(sel, root) {
	return new DomX(toArray(sel, root));
}
export default $;

// Expose namespace pointer for plugins (and allow plugins to see selector helper)
domx.$ = $;
domx.DomX = DomX;
domx.use = use;

// Plugin Bridge (prototype extension queue)
(function publishDXBridge() {
	const G = typeof globalThis !== "undefined" ? globalThis : typeof window !== "undefined" ? window : /** @type any */ ({});
	G.__DX__ = G.__DX__ || { proto: null, wait: [], domx: null };
	if (!G.__DX__.proto) {
		G.__DX__.proto = DomX.prototype;
		const queued = Array.isArray(G.__DX__.wait) ? G.__DX__.wait.splice(0) : [];
		for (let i = 0; i < queued.length; i++) {
			try { queued[i](DomX.prototype); } catch {}
		}
	}
	G.__DX__.domx = domx;
	G.__DOMX__ = G.__DOMX__ || G.__DX__;
})();
