
/* eslint-env browser, node */
// resources/assets/js/reactive/component/index.js
// Bridge: keeps { component, mount, slot } API working on top of createComponent()

"use strict";

import { createComponent, component as legacyComponentShim } from "./createComponent.js";
import { compileAll } from "../libs/compile-all.js";
import { deferEffects } from "../libs/effect-shim.js";
import { html } from '../libs/html.js';

import {
  defineWebComponent,
  defineBladeComponent,
  defineWebComponents,
  getWebComponent,
  hydrateWebComponents,
  createWebComponentClass,
} from "./webComponent.js";


/** Resolve target: selector string or Element/DocumentFragment (throws if not found). */
function resolveTarget(target) {
  if (!target) throw new Error("[component/mount] target required");
  if (typeof target === "string") {
    const el = document.querySelector(target);
    if (!el) throw new Error(`[component/mount] selector not found: "${target}"`);
    return el;
  }
  return target;
}

/**
 * Legacy-friendly mount helper.
 * - Works with factories produced by `component()` or `createComponent()`
 * - Also accepts a plain definition object { name, template, ... } (will be compiled)
 * - Last-resort: plain render function (best-effort bind)
 *
 * @param {any} app
 * @param {Element|string|DocumentFragment} target
 * @param {object=} props
 * @param {object=} children
 * @param {object=} runtime
 * @returns {{ update:(next?:object)=>void, unmount:()=>void, readonly el:Element|null, readonly ctx:any }}
 */
export function mount(app, target, props = {}, children = {}, runtime = {}) {
  const el = resolveTarget(target);

  // 1) Proper factory (legacy or new) → just delegate
  if (app && typeof app.mount === "function") {
    return app.mount(el, props, children, runtime);
  }

  // 2) Plain definition object → compile then mount
  if (app && typeof app === "object" && typeof app.template === "function") {
    const factory = createComponent(app);
    return factory.mount(el, props, children, runtime);
  }

  // 3) Last resort: plain render function (non-reactive, best-effort)
  if (typeof app === "function") {
    const view = app(props, { props, slots: children || {} });
    el.textContent = "";
    if (view == null) {
      return { update() {}, unmount() {}, get el() { return el; }, get ctx() { return { el, props, slots: children || {} }; } };
    }
    if (typeof view === "string") {
      el.textContent = view;
    } else {
      el.appendChild(view);
    }
    // Bind r-* after insertion
    deferEffects(() => compileAll(el, { props, slots: children || {} }));
    return {
      update() { /* noop for this pathway */ },
      unmount() { /* cleanup handled by disposeOnBind via compileAll */ },
      get el() { return el; },
      get ctx() { return { el, props, slots: children || {} }; }
    };
  }

  throw new TypeError("[component/mount] unsupported component type");
}

/**
 * slot(Comp, props?, children?) → Node
 * Renders a child component *inline* inside an html`...` template
 * without changing your existing usage.
 *
 * Implementation details:
 * - We instantiate the child into a `span` host set to `display: contents`
 *   so it doesn’t affect layout.
 * - The child is fully mounted/compiled *before* insertion, so its
 *   own r-* directives and listeners are active immediately.
 * - A disposer is attached for html()-based unmounts.
 */
export function slot(Comp, props = {}, children = {}) {
  if (!Comp) return document.createComment("slot:empty");

  // Normalize the input into a factory with .mount()
  let factory = Comp;
  if (typeof factory?.mount !== "function") {
    if (typeof Comp === "object" && typeof Comp.template === "function") {
      factory = createComponent(Comp);
    } else if (typeof Comp === "function") {
      // Fallback: plain function returning a Node
      const node = Comp(props, { props, slots: children || props.slots || {} });
      return node && node.nodeType != null ? node : document.createTextNode("");
    }
  }

  if (typeof factory?.mount !== "function") {
    // Still not a factory — return empty to be safe
    return document.createComment("slot:unsupported");
  }

  const host = document.createElement("span");
  host.style.display = "contents"; // layout-neutral wrapper
  const childSlots = (props && props.slots) || children || {};
  const inst = factory.mount(host, props, childSlots);

  // Help tools/debuggers
  host.__rnr_child = inst;

  // If html() removes this subtree explicitly, unmount the child.
  host.__rnr_dispose = () => { try { inst.unmount(); } catch {} };

  return host;
}

// Re-export: keep old `import { component } from '.../component/index.js'` working.
export {
  createComponent,
  legacyComponentShim as component,
  html,

  // Web Components
  defineWebComponent,
  defineBladeComponent,
  defineWebComponents,
  getWebComponent,
  hydrateWebComponents,
  createWebComponentClass,
};


// ---------------------------------------------------------------------------
// Class-based browser component system
// ---------------------------------------------------------------------------
//
// Keep the historical createComponent/component API above while exposing the
// newer lifecycle-owned ReactiveComponent architecture through the same
// canonical browser entry.
//
// This is additive and preserves every existing named export.
export * from './client/index.js';

// Default export for convenience
export default {
    createComponent,
    component: legacyComponentShim,
    mount,
    slot,
    html,

    // Web Components
    defineWebComponent,
    defineBladeComponent,
    defineWebComponents,
    getWebComponent,
    hydrateWebComponents,
    createWebComponentClass,
};
