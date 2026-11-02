
/* eslint-env browser */
"use strict";

// resources/assets/js/reactive/libs/css.js
/**
 * css
 * ---------------------------------------------------------------------------------------------
 */
// Zero-dep, build-free CSS tagged template with fine-grained reactivity.
// Symmetry with dom/html.js: css`...` (and optional css(ctx)`...`) returns a <style> element.
// Dynamic values are reactive: signals/getters/functions are re-read inside an effect
// and textContent is updated in-place without tearing. Optional constructable stylesheet.

import { effect } from "./reactivity.js";
import { deferEffects } from "./effect-shim.js";

const HAS_DOC = typeof document !== "undefined" && !!document;
const HAS_ADOPTED =
  (typeof Document !== "undefined" && "adoptedStyleSheets" in Document.prototype) ||
  (typeof ShadowRoot !== "undefined" && "adoptedStyleSheets" in ShadowRoot.prototype);

const HAS_SHEET =
  typeof CSSStyleSheet !== "undefined" &&
  CSSStyleSheet.prototype &&
  typeof CSSStyleSheet.prototype.replaceSync === "function";

/* ───────────────────────────────────────────────────────────── */
/* helpers                                                      */
/* ───────────────────────────────────────────────────────────── */

function toText(v) {
  if (v == null) return "";
  if (typeof v === "function") {
    try { return toText(v()); } catch { return ""; }
  }
  if (Array.isArray(v)) {
    let out = "";
    for (let i = 0; i < v.length; i++) out += toText(v[i]);
    return out;
  }
  return String(v);
}

function joinCSS(strings, values) {
  let out = "";
  for (let i = 0; i < strings.length; i++) {
    out += strings[i];
    if (i < values.length) out += toText(values[i]);
  }
  return out;
}

/* ───────────────────────────────────────────────────────────── */
/* builders                                                     */
/* ───────────────────────────────────────────────────────────── */

function buildStyle(strings, values) {
  if (!HAS_DOC) {
    const cssText = joinCSS(strings, values);
    return {
      nodeType: 0,
      cssText,
      toString() { return cssText; }
    };
  }

  const style = document.createElement("style");
  style.type = "text/css";

  const stop = effect(() => {
    const cssText = joinCSS(strings, values);
    deferEffects(() => {
      style.textContent = cssText;
    });
  });

  style.__rnr_dispose = function () {
    try { stop && stop(); } catch {}
  };

  return style;
}

function buildSheet(strings, values) {
  if (!HAS_SHEET) return null;

  const sheet = new CSSStyleSheet();
  const stop = effect(() => {
    try { sheet.replaceSync(joinCSS(strings, values)); } catch {}
  });

  sheet.__rnr_dispose = function () {
    try { stop && stop(); } catch {}
  };

  return sheet;
}

/* ───────────────────────────────────────────────────────────── */
/* public API                                                   */
/* ───────────────────────────────────────────────────────────── */

export function css(ctxOrStrings, ...restValues) {
  if (Array.isArray(ctxOrStrings) && ctxOrStrings.raw) {
    return buildStyle(ctxOrStrings, restValues);
  }
  return function tagged(strings, ...values) {
    return buildStyle(strings, values);
  };
}

css.sheet = function sheetTag(ctxOrStrings, ...restValues) {
  if (Array.isArray(ctxOrStrings) && ctxOrStrings.raw) {
    return buildSheet(ctxOrStrings, restValues);
  }
  return function tagged(strings, ...values) {
    return buildSheet(strings, values);
  };
};

css.global = function globalTag(strings, ...values) {
  const st = buildStyle(strings, values);
  if (st && st.nodeType === 1) {
    try { document.head.appendChild(st); } catch {}
  }
  return st;
};

css.adopt = function adopt(target, styleOrSheet) {
  if (!target) return;

  if (HAS_SHEET && styleOrSheet instanceof CSSStyleSheet && HAS_ADOPTED) {
    try {
      const root =
        target.shadowRoot?.adoptedStyleSheets != null
          ? target.shadowRoot
          : target.adoptedStyleSheets != null
            ? target
            : null;

      if (root) {
        root.adoptedStyleSheets = [...root.adoptedStyleSheets, styleOrSheet];
        return;
      }
    } catch {}
  }

  if (styleOrSheet?.tagName === "STYLE") {
    try { (target.shadowRoot || target).appendChild(styleOrSheet); } catch {}
    return;
  }

  if (HAS_SHEET && styleOrSheet instanceof CSSStyleSheet) {
    const st = document.createElement("style");
    try {
      let text = "";
      for (const r of styleOrSheet.cssRules || []) text += r.cssText + "\n";
      st.textContent = text;
    } catch {}
    try { (target.shadowRoot || target).appendChild(st); } catch {}
  }
};

/* ───────────────────────────────────────────────────────────── */
/* default + global attach                                      */
/* ───────────────────────────────────────────────────────────── */

export default css;

/* Optional browser global (safe, no exports here) */
if (typeof globalThis !== "undefined") {
  const g = globalThis;
  g.RawNodeReactiveCSS = { css };
}
