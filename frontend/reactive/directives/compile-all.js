
'use strict';

// resources/assets/js/reactive/directives/compile-all.js

/**
 * /compile-all.js  (CONSOLIDATED)
 * Mounts advanced directives first, then delegates to the Directive Registry.
 * Back‑compat: re-exports legacy helpers.
 */
"use strict";

import { compile as compileDirectives, hasDirective, rif as rifLegacy, rshow as rshowLegacy, rmodel as rmodelLegacy, rlist as rlistLegacy } from "./directives.js";

import { rtransition, rportal, rintersect, rresize, rdefer, ridle, rhotkey, rscroll, rsuspense } from "./directives-extra.js";

import { ron as ronLegacy, rbind as rbindLegacy, disposeOnBind } from "./directives-on-bind.js";
import { attachPageTransitions } from "../router/with-transitions.js";
import { ranimate } from "./directives-animate.js";

function mountAdvanced(root, ctx) {
    const disposers = [];
    const ADV_SEL = ["[r-transition]", "[r-portal]", "[r-intersect]", "[r-resize]", "[r-defer]", "[r-idle]", "[r-hotkey]", "[r-scroll]", "[r-suspense]", "[r-animate]", "[r-animate\\:enter]", "[r-animate\\:leave]"].join(",");

    const candidates = [];
    if (root.nodeType === 1) {
        const el = /** @type {Element} */ (root);
        if (el.matches && el.matches(ADV_SEL)) candidates.push(el);
    }
    if (root.querySelectorAll) candidates.push(...root.querySelectorAll(ADV_SEL));

    for (const el of candidates) {
        if (el.hasAttribute("r-transition")) {
            const preset = el.getAttribute("r-transition");
            const off = rtransition(el, preset);
            el.removeAttribute("r-transition");
            if (typeof off === "function") disposers.push(off);
        }
        if (el.hasAttribute("r-animate") || el.hasAttribute("r-animate:enter") || el.hasAttribute("r-animate:leave")) {
            const off = ranimate(el);
            ["r-animate", "r-animate:enter", "r-animate:leave"].forEach((a) => el.removeAttribute(a));
            if (typeof off === "function") disposers.push(off);
        }
        if (el.hasAttribute("r-portal")) {
            const sel = el.getAttribute("r-portal");
            const off = rportal(el, sel);
            el.removeAttribute("r-portal");
            if (typeof off === "function") disposers.push(off);
        }
        if (el.hasAttribute("r-intersect")) {
            const key = el.getAttribute("r-intersect");
            const handler = ctx ? ctx[key] : null;
            const off = rintersect(el, handler);
            el.removeAttribute("r-intersect");
            if (typeof off === "function") disposers.push(off);
        }
        if (el.hasAttribute("r-resize")) {
            const key = el.getAttribute("r-resize");
            const handler = ctx ? ctx[key] : null;
            const off = rresize(el, handler);
            el.removeAttribute("r-resize");
            if (typeof off === "function") disposers.push(off);
        }
        if (el.hasAttribute("r-defer")) {
            const ms = el.getAttribute("r-defer");
            const off = rdefer(el, ms);
            el.removeAttribute("r-defer");
            if (typeof off === "function") disposers.push(off);
        }
        if (el.hasAttribute("r-idle")) {
            const off = ridle(el);
            el.removeAttribute("r-idle");
            if (typeof off === "function") disposers.push(off);
        }
        if (el.hasAttribute("r-hotkey")) {
            const spec = el.getAttribute("r-hotkey");
            const off = rhotkey(el, spec, ctx);
            el.removeAttribute("r-hotkey");
            if (typeof off === "function") disposers.push(off);
        }
        if (el.hasAttribute("r-scroll")) {
            const spec = el.getAttribute("r-scroll");
            const off = rscroll(el, spec);
            el.removeAttribute("r-scroll");
            if (typeof off === "function") disposers.push(off);
        }
        if (el.hasAttribute("r-suspense")) {
            const key = el.getAttribute("r-suspense");
            const src = ctx ? ctx[key] : null;
            const off = rsuspense(el, src);
            el.removeAttribute("r-suspense");
            if (typeof off === "function") disposers.push(off);
        }
    }
    return disposers;
}



function normalizeDirectiveShorthands(root) {
  if (!root) return;

  const nodes = [];
  if (root.nodeType === 1) nodes.push(root);
  if (root.querySelectorAll) nodes.push(...root.querySelectorAll("*"));

  for (const el of nodes) {
    const attrs = Array.from(el.attributes || []);
    for (const a of attrs) {
      const name = a.name;
      const value = a.value;

      if (name === "@model" || name.startsWith("@model.")) {
        const mods = name.slice("@model".length);
        const nextName = `r-model${mods}`;
        if (!el.hasAttribute(nextName)) el.setAttribute(nextName, value);
        el.removeAttribute(name);
        continue;
      }

      if (name[0] === "@" && name.length > 1) {
        const evt = name.slice(1);
        const nextName = `r-on:${evt}`;
        if (!el.hasAttribute(nextName)) el.setAttribute(nextName, value);
        el.removeAttribute(name);
        continue;
      }

      if (name[0] === ":" && name.length > 1) {
        const key = name.slice(1);
        const nextName = `r-bind:${key}`;
        if (!el.hasAttribute(nextName)) el.setAttribute(nextName, value);
        el.removeAttribute(name);
        continue;
      }
    }
  }
}



export function compileAll(root, ctx = {}, router = null) {
    if (!root || (root.nodeType !== 1 && root.nodeType !== 11)) return () => {};

      // Isomorphic parity: make CSR understand SSR shorthands (@click, :attr, @model)
  if (!root.__rnr_shorthands_normalized__) {
    normalizeDirectiveShorthands(root);
    root.__rnr_shorthands_normalized__ = true;
  }


    const advDisposers = mountAdvanced(root, ctx);
    const unbindRegistry = compileDirectives(root, ctx, router);

    // Auto-attach router page transitions once per root
    let offTransitions = null;
    if (router && root && !root.__rnr_page_transitions__) {
        root.__rnr_page_transitions__ = true;
        const outlet = root.querySelector?.("[data-router-outlet]") || root;
        offTransitions = attachPageTransitions(router, outlet);
    }

    const needLegacyOn = !hasDirective("on");
    const needLegacyBind = !hasDirective("bind");
    if ((needLegacyOn || needLegacyBind) && root.querySelectorAll) {
        const extras = root.querySelectorAll("[r-on],[r-on\\:*],[r-bind],[r-bind\\:*]");
        for (const el of extras) {
            for (const attr of Array.from(el.attributes)) {
                if (needLegacyOn && attr.name === "r-on") {
                    const ref = ctx ? ctx[attr.value] : null;
                    if (ref && typeof ref === "object") {
                        for (const evt in ref) ronLegacy(el, evt, ref[evt]);
                    } else if (typeof ref === "function") {
                        ronLegacy(el, "click", ref);
                    }
                    el.removeAttribute(attr.name);
                } else if (needLegacyOn && attr.name.startsWith("r-on:")) {
                    const evt = attr.name.slice(5);
                    const ref = ctx ? ctx[attr.value] : null;
                    ronLegacy(el, evt, ref);
                    el.removeAttribute(attr.name);
                } else if (needLegacyBind && attr.name === "r-bind") {
                    const src = ctx ? ctx[attr.value] : null;
                    rbindLegacy(el, "textContent", src);
                    el.removeAttribute(attr.name);
                } else if (needLegacyBind && attr.name.startsWith("r-bind:")) {
                    const key = attr.name.slice(7);
                    const src = ctx ? ctx[attr.value] : null;
                    rbindLegacy(el, key, src);
                    el.removeAttribute(attr.name);
                }
            }
        }
    }

    return function unbindAll() {
        try {
            unbindRegistry && unbindRegistry();
        } catch {}
        for (let i = 0; i < advDisposers.length; i++) {
            try {
                advDisposers[i]();
            } catch {}
        }
        try {
            offTransitions && offTransitions();
        } catch {}
        try {
            disposeOnBind && disposeOnBind(root);
        } catch {}
    };
}

export const rif = rifLegacy;
export const rshow = rshowLegacy;
export const rmodel = rmodelLegacy;
export const rlist = rlistLegacy;

export default compileAll;
