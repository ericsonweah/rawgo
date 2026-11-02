
"use strict";

// resources/assets/js/reactive/ssr/inline-ssr.js

/**
 * resources/assets/js/reactive/ssr/inline-ssr.js
 *
 * SSR adapter for Ripple-style inline components.
 * Build-free, zero-dependency.
 * Integrates with renderToString() and your existing RawNode-Reactive SSR stack.
 */

import { html } from "../libs/html.js";
import { defineComponent } from "../libs/inline-component-runtime.js";

/**
 * Renders an inline component to an HTML string.
 * Equivalent to renderToString(app, url, ctx), but build-free.
 *
 * @param {Function} comp  Component function created by defineComponent()
 * @param {object} [props] Props/context for the component
 * @returns {Promise<string>}
 */
export async function renderInlineToString(comp, props = {}) {
  if (typeof comp !== "function") throw new Error("renderInlineToString() expects a component function");

  try {
    const node = comp(props);
    // Walk the node tree manually (no DOM APIs on server)
    return serializeNode(node);
  } catch (err) {
    console.error("[renderInlineToString] error:", err);
    return `<pre style="color:red">SSR Error: ${escapeHtml(err && err.message ? err.message : String(err))}</pre>`;
  }
}

/**
 * Recursively serialize a DOM Node or string.
 */
function serializeNode(node) {
  if (!node) return "";
  if (typeof node === "string") return escapeHtml(node);
  if (node.nodeType === 3) return escapeHtml(node.nodeValue);
  if (node.nodeType === 8) return ""; // skip comments

  if (node.nodeType === 1) {
    const tag = node.tagName.toLowerCase();
    let out = `<${tag}`;

    // attributes
    for (const attr of node.attributes || []) {
      const name = attr.name;
      const val = attr.value;
      if (val === "" || val == null) out += ` ${name}`;
      else out += ` ${name}="${escapeAttr(val)}"`;
    }

    out += ">";

    // children
    for (let c = node.firstChild; c; c = c.nextSibling) {
      out += serializeNode(c);
    }

    out += `</${tag}>`;
    return out;
  }

  return "";
}

function escapeHtml(str) {
  return String(str).replace(/[&<>]/g, (c) => ({ "&": "&amp;", "<": "&lt;", ">": "&gt;" }[c]));
}

function escapeAttr(str) {
  return String(str).replace(/["&<>]/g, (c) => ({ '"': "&quot;", "&": "&amp;", "<": "&lt;", ">": "&gt;" }[c]));
}
