
// resources/assets/js/reactive/component/component.js
/* eslint-env browser, node */
"use strict";

/**
 * src/reactive/component/component.js – public entry surface
 * Zero-dep, build-free, **tree-shakable** ESM + tiny browser UMD attach.
 *
 * This file **only aggregates/curates** symbols. No heavy work at import.
 * Scheduling & non-blocking behavior live in the underlying modules.
 *
 * Security & A11y: escaping by default in templating; safe event binding;
 * helpers provided for common patterns (e.g. classMap/styleMap).
 *
 * Compatibility: legacy `component(name, setupOrRender, options?)` & `slot(...)`
 * are preserved (opt-in, additive). No breaking changes.
 *
 * Updated regions are marked with `// UPDATED: ...`.
 */

// ───────────────────────────────────────────────────────────────────────────────
// Imports (lightweight; keep this file side-effect free)
// ───────────────────────────────────────────────────────────────────────────────

// DOM & templating
import { html as _html, h as _h } from "../libs/html.js"; // advanced template + h() with non-blocking compilers  :contentReference[oaicite:0]{index=0}
import { compileAll as _compileAll } from "../libs/compile-all.js"; // re-scan/re-bind pass (advanced-first)                 :contentReference[oaicite:1]{index=1}

// Component APIs
import { createComponent as _createComponent, component as _legacyComponentShim } from "./createComponent.js"; // build-free component factory + legacy shim  :contentReference[oaicite:2]{index=2}
import { mount as _mount, unmount as _unmount } from "./mount.js"; // sliced mount/unmount, scheduler-aware                 :contentReference[oaicite:3]{index=3}
import { styleScope as _styleScope } from "./styleScope.js"; // runtime CSS scoping (non-blocking)                    :contentReference[oaicite:4]{index=4}
import {
    defineWebComponent as _defineWebComponent,
    defineBladeComponent as _defineBladeComponent,
    defineWebComponents as _defineWebComponents,
    getWebComponent as _getWebComponent,
    hydrateWebComponents as _hydrateWebComponents,
    createWebComponentClass as _createWebComponentClass,
    defineSuspenseElement as _defineSuspenseElement,
} from "./webComponent.js"; // Web Components / SSR islands
// Web Components / SSR islands
import { register as _register, use as _use } from "./plugins.js"; // component plugin bus                                  :contentReference[oaicite:5]{index=5}

// Reactivity (thin interop surface)
import {
    signal as _signal,
    computed as _computed,
    effect as _effect,
    batch as _batch,
    onCleanup as _onCleanup,
} from "../libs/effect-shim.js"; // cooperative scheduler + primitives                    :contentReference[oaicite:6]{index=6}

// SSR (SSR-safe import; does not touch document/window in the synchronous path)
import {
    renderToString as _renderToString,
    renderWebComponentToString as _renderWebComponentToString,
} from "./ssr.js"; // server renderer (string), no browser globals required  :contentReference[oaicite:7]{index=7}

// ───────────────────────────────────────────────────────────────────────────────
// Templating & rendering exports
// ───────────────────────────────────────────────────────────────────────────────

/**
 * Tagged template for DOM with **fine-grained** updates and directive interop.
 * Escapes by default; opt-in unsafe HTML via `htmlUnsafe()` from directives layer.
 *
 * @example
 *   import { html, mount, component } from '.../component/index.js';
 *   const Counter = component('Counter', (props, ctx) => html`
 *     <button r-on:click=${() => props.onDec?.()}>-</button>
 *     <span r-bind:text=${props.count}></span>
 *     <button r-on:click=${() => props.onInc?.()}>+</button>
 *   `);
 *   mount(Counter, '#app', { props: { count: 0, onInc(){}, onDec(){} } });
 */
export const html = _html;

/**
 * Minimal element factory (no VDOM). Props may include `{ on: { click: fn } }`
 * or `bind:` shorthands; children can be functions/signals for reactive text.
 *
 * @example
 *   import { h, bind } from '.../component/index.js';
 *   const view = h('div', { class: { box: true } }, 'count: ', bind(count));
 */
export const h = _h;

/**
 * Re-run directive compilation under a node (advanced-first),
 * useful after manual DOM changes or morphs.
 *
 * Non-blocking: work slices are scheduled according to directive policy.
 *
 * @param {Element|Document|DocumentFragment} root
 * @param {object} [ctx]
 */
export const compileAll = _compileAll;

/**
 * Create a reactive getter consumable by `html`/`h` child slots.
 * Identity for signals (functions), getter wrapper for primitives.
 *
 * @template T
 * @param {T|(()=>T)} src
 * @returns {()=>T}
 */
export function bind(src) {
    // UPDATED: light ergonomic helper
    return typeof src === "function" ? src : () => src;
}

/**
 * Normalize `class` binding to a map (works with r-bind:class and h({class:...})).
 * @param {Record<string, boolean>|string|string[]} value
 * @returns {Record<string, boolean>|string|string[]}
 */
export function classMap(value) {
    // UPDATED: tiny normalizer (no heavy work)
    return value == null ? {} : value;
}

/**
 * Normalize `style` binding to a map (works with r-bind:style and h({style:...})).
 * @param {Record<string, string|number>|string} value
 * @returns {Record<string, string|number>|string}
 */
export function styleMap(value) {
    // UPDATED
    return value == null ? {} : value;
}

// ───────────────────────────────────────────────────────────────────────────────
// Component APIs
// ───────────────────────────────────────────────────────────────────────────────

/**
 * Define a component with **build-free** semantics and fine-grained updates.
 * Non-blocking by default (microtask lane; rAF/idle lanes available in internals).
 *
 * @example
 *   const App = createComponent({
 *     name: 'App',
 *     template(ctx){ return html`<h1>Hello ${ctx.props.name}</h1>`; }
 *   });
 *   App.mount(document.getElementById('app'), { name: 'World' });
 */
export const createComponent = _createComponent;

/**
 * Legacy convenience: `component(name, setupOrRender, options?)`.
 * Preserved for back-compat; prefer `createComponent({ ... })`.
 *
 * @deprecated Prefer `createComponent({ name, template, ... })`.
 */
export const component = _legacyComponentShim;

/**
 * Mount a component factory into a root element (or selector).
 * Fails fast on invalid roots; work is **sliced** to avoid long tasks.
 *
 * @param {ReturnType<typeof component>} Factory
 * @param {Element|string} rootOrSelector
 * @param {object} [options]
 * @returns {{root:Element, dispose:()=>Promise<void>, context:any, rerender:()=>Promise<void>, setProps:(patch:object)=>Promise<void>, plugin:(p:object)=>()=>void, on:(name:string,fn:Function)=>()=>void}}
 */
export const mount = _mount; // error message & slicing implemented in module  :contentReference[oaicite:8]{index=8}

/**
 * Unmount a previously mounted component handle returned by `mount()`.
 * Idempotent and non-throwing.
 *
 * @param {{ dispose:()=>Promise<void> }|Element|string} handleOrRoot
 * @returns {Promise<void>}
 */
export const unmount = _unmount;

/**
 * Runtime CSS scoping helper (build-free alternative to CSS Modules).
 * Non-blocking rewrite; nested scopes supported.
 */
export const styleScope = _styleScope;

/**
 * Register a component plugin globally (idempotent).
 * @param {object} plugin
 */
export const registerPlugin = _register;

/**
 * Enable plugin(s) for the current scope (returns disposer).
 * @param {object|object[]} pluginOrArray
 * @returns {() => void}
 */
export const usePlugin = _use;

// ───────────────────────────────────────────────────────────────────────────────
// Reactivity interop (thin)
// ───────────────────────────────────────────────────────────────────────────────

/** @template T @typedef {(():T) & { set(next:T|((prev:T)=>T)):void }} Signal */

/** Create a fine‑grained signal (value + setter). */
export const signal = _signal;
/** Computed derivation; memoized; recalculates only on dependency changes. */
export const computed = _computed;
/** Effect runs reactively on dependency changes; auto‑disposes via `onCleanup`. */
export const effect = _effect;
/** Batch multiple updates into a single propagation wave. */
export const batch = _batch;
/** Register an effect cleanup handler. */
export const onCleanup = _onCleanup;

// ───────────────────────────────────────────────────────────────────────────────
// SSR
// ───────────────────────────────────────────────────────────────────────────────

/**
 * Render to string (Node/edge friendly; no browser globals accessed on import).
 * @param {any} view
 * @param {object} [options]
 * @returns {{ html:string, head?:string, css?:string, data?:Record<string,any> }}
 */
export const renderToString = _renderToString; // SSR module avoids document/window in sync path  :contentReference[oaicite:9]{index=9}
export const renderWebComponentToString = _renderWebComponentToString; // SSR helper for <rn-*> islands

// Web Components
export const defineWebComponent = _defineWebComponent;
export const defineBladeComponent = _defineBladeComponent;
export const defineWebComponents = _defineWebComponents;
export const getWebComponent = _getWebComponent;
export const hydrateWebComponents = _hydrateWebComponents;
export const createWebComponentClass = _createWebComponentClass;
export const defineSuspenseElement = _defineSuspenseElement;

/* ──────────────────────────────────────────────────────────────────────────────
 * Optional legacy helper (kept for compatibility): slot(component,...)
 * Renders a component into a placeholder node (mounted on next microtask).
 * ──────────────────────────────────────────────────────────────────────────── */

/**
 * @deprecated Prefer composing via `html` or `h`. Kept for back-compat.
 * @param {ReturnType<typeof component>} Comp
 * @param {object} [props]
 * @param {object} [slots]
 * @returns {HTMLElement}
 */
export function slot(Comp, props = {}, slots = {}) {
    // UPDATED
    const host =
        typeof document !== "undefined"
            ? document.createElement("div")
            : /** @type {any} */ ({ nodeType: 1, appendChild() {} });
    Promise.resolve().then(() => {
        try {
            _mount(Comp, host, { props, slots });
        } catch (e) {
            try {
                console.error("[component.slot] mount failed:", e);
            } catch {}
        }
    });
    return host;
}

// ───────────────────────────────────────────────────────────────────────────────
// Default export (frozen object) – ergonomic convenience, mirrors named exports
// ───────────────────────────────────────────────────────────────────────────────

const __api = Object.freeze({
    html,
    h,
    compileAll,
    bind,
    classMap,
    styleMap,
    createComponent,
    component,
    mount,
    unmount,
    styleScope,
    registerPlugin,
    usePlugin,
    signal,
    computed,
    effect,
    batch,
    onCleanup,
    renderToString,
    renderWebComponentToString,

    // Web Components
    defineWebComponent,
    defineBladeComponent,
    defineWebComponents,
    getWebComponent,
    hydrateWebComponents,
    createWebComponentClass,
    defineSuspenseElement,
    slot, // legacy helper
});

export default __api;

// ───────────────────────────────────────────────────────────────────────────────
// Browser UMD/IIFE attach (guarded → no SSR side effects)
// Exposes: globalThis.RawNodeReactive.component = { ... } (frozen)
// ───────────────────────────────────────────────────────────────────────────────

// UPDATED: attach only when a real browser document exists; skip on Node/SSR.
(function attachUMD(g) {
    try {
        if (!g || typeof document === "undefined") return; // SSR-safe: do not attach in Node
        const api = __api; // already frozen
        const root = (g.RawNodeReactive = g.RawNodeReactive || {});
        // Idempotent: only define if missing or identical
        const existing = root.component;
        if (!existing || (existing && Object.keys(existing).length === 0)) {
            Object.defineProperty(root, "component", {
                value: api,
                enumerable: true,
                configurable: true,
                writable: false,
            });
        }
    } catch {} // never throw from entry attach
})(typeof globalThis !== "undefined" ? globalThis : typeof window !== "undefined" ? window : null);
