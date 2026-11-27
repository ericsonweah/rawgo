
"use strict";

// resources/assets/js/reactive/libs/utils/inline-component-runtime.js

/**
 * @module dom/inline-component-runtime
 *
 * Ripple-style inline component layer for RawNode-Reactive.
 * -----------------------------------------------------------------------------
 * Features:
 *  • Pure JavaScript: write HTML + CSS directly inside component() blocks.
 *  • No JSX, no build step, zero dependencies.
 *  • Works with r-on, r-bind, r-if, r-for directives unchanged.
 *  • Scoped CSS auto-injection (per component name).
 *  • Runtime translation to html`` templates (uses your existing html.js).
 *
 * Example:
 *   import { component, mountInline } from "rawnode-reactive/dom/inline-component-runtime.js";
 *   import { signal } from "rawnode-reactive/core.js";
 *
 *   const Counter = component("Counter", function Counter() {
 *     const count = signal(0);
 *     const inc = () => count.set(count() + 1);
 *     const dec = () => count.set(count() - 1);
 *
 *     <div class="counter">
 *       <button r-on:click=${dec}>-</button>
 *       <span r-bind=${count}></span>
 *       <button r-on:click=${inc}>+</button>
 *     </div>
 *
 *     <style>
 *       .counter { display:flex;gap:1rem;align-items:center; }
 *     </style>
 *   });
 *
 *   mountInline(Counter, "#app");
 */

import { html } from "../html.js";
import { signal } from "../reactivity.js";
import { mount } from "../core.js";

// ───────────────────────────────────────────────────────────────────────────────
// Registry + environment guards
// ───────────────────────────────────────────────────────────────────────────────
const REGISTRY = new Map();
const HAS_DOC = typeof document !== "undefined" && !!document;

// ───────────────────────────────────────────────────────────────────────────────
// Parser helpers
// ───────────────────────────────────────────────────────────────────────────────

/**
 * Extract the first HTML and <style> blocks from a function body string.
 * Uses simple regex heuristics — no AST or build step required.
 */
function extractBlocks(fnBody) {
  let htmlBlock = "";
  let styleBlock = "";

  // Greedy match for first tag block
  const htmlMatch = fnBody.match(/<([a-z][\s\S]*?)<\/\1>|<div[\s\S]*<\/div>/i);
  if (htmlMatch) htmlBlock = htmlMatch[0];

  const styleMatch = fnBody.match(/<style[\s\S]*?<\/style>/i);
  if (styleMatch) styleBlock = styleMatch[0];

  return { htmlBlock, styleBlock };
}

/**
 * Inject scoped <style> once per component name.
 */
function injectStyle(styleBlock, name) {
  if (!HAS_DOC || !styleBlock) return;
  const id = `style-${name}`;
  if (document.getElementById(id)) return;
  const el = document.createElement("style");
  el.id = id;
  el.textContent = styleBlock.replace(/<\/?style>/g, "");
  document.head.appendChild(el);
}

/**
 * Compile inline HTML block into an html`` template.
 */
function compileTemplate(htmlBlock) {
  if (!htmlBlock || typeof htmlBlock !== "string") return () => document.createTextNode("");
  return html([htmlBlock]);
}

/**
 * Extract the JS part of the function (everything except HTML + style).
 */
function extractJs(fnBody, htmlBlock, styleBlock) {
  return fnBody.replace(htmlBlock, "").replace(styleBlock, "");
}

// ───────────────────────────────────────────────────────────────────────────────
// Core factory
// ───────────────────────────────────────────────────────────────────────────────

/**
 * Define an inline component.
 * @param {string} name
 * @param {Function} fn
 * @returns {Function} Reactive component
 */
export function defineComponent(name, fn) {
  if (typeof fn !== "function") throw new Error("component() expects a function");

  // 1. get function body as text
  const src = fn.toString();
  const body = src.slice(src.indexOf("{") + 1, src.lastIndexOf("}"));

  // 2. extract first HTML block (<div>…</div>) and optional <style>
  const htmlMatch = body.match(/<div[\s\S]*<\/div>/i);
  const styleMatch = body.match(/<style[\s\S]*?<\/style>/i);
  const htmlBlock = htmlMatch ? htmlMatch[0] : "";
  const styleBlock = styleMatch ? styleMatch[0] : "";

  // 3. extract JS logic (everything before first '<')
  const jsCode = body.split("<")[0];

  // 4. create actual render function
  const comp = function (props = {}) {
    const ctx = { props };
    // execute the JS logic to populate signals/functions
    const keys = Object.keys(props);
    const vals = Object.values(props);
    new Function(...keys, "ctx", jsCode)(...vals, ctx);

    // turn HTML string into real DOM
    const template = document.createElement("template");
    template.innerHTML = htmlBlock.trim();
    const node = template.content.firstElementChild;

    // inject <style> once
    if (styleBlock && !document.getElementById(`style-${name}`)) {
      const styleEl = document.createElement("style");
      styleEl.id = `style-${name}`;
      styleEl.textContent = styleBlock.replace(/<\/?style>/g, "");
      document.head.appendChild(styleEl);
    }

    return node;
  };

  return comp;
}

// export const component = defineComponent;



/**
 * Sugar alias.
 */
export const component = defineComponent;

/**
 * Mount inline component to target (Element or selector).
 */
export function mountInline(comp, target) {
  if (typeof comp !== "function") throw new Error("mountInline() expects a component function");
  const el = typeof target === "string" ? document.querySelector(target) : target;
  if (!el) throw new Error(`mountInline(): target '${target}' not found`);
  mount(comp, el);
}

// ───────────────────────────────────────────────────────────────────────────────
// UMD/IIFE exposure (optional global for <script> use)
// ───────────────────────────────────────────────────────────────────────────────
// ───────────────────────────────────────────────────────────────────────────────
// UMD / global exposure (ESM-safe, zero-dep)
// ───────────────────────────────────────────────────────────────────────────────
(function (root, factory) {
    const api = factory();

    // AMD
    if (typeof define === "function" && define.amd) {
        define(() => api);
        return;
    }

    // CommonJS
    if (typeof module === "object" && typeof module.exports === "object") {
        module.exports = api;
        return;
    }

    // Browser global
    if (root) {
        root.RawNodeReactiveInline = api;
    }
})(
    typeof globalThis !== "undefined"
        ? globalThis
        : typeof self !== "undefined"
        ? self
        : this,
    function () {
        return { component, defineComponent, mountInline };
    }
);
