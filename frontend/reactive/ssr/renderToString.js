
"use strict";

// resources/assets/js/reactive/ssr/renderToString.js

/**
 * Server-Side Render to String
 * ----------------------------
 * Renders a RawNode component (AOT or Runtime) to an HTML string.
 * Supports inline components (Ripple-style) and DOM Node serialization.
 */

import { renderInlineToString } from "./inline-ssr.js";

function isInlineComponent(fn) {
  if (typeof fn !== "function") return false;
  const src = fn.toString();
  return src.includes("html`") || (src.includes("<") && src.includes("</"));
}

export async function renderToString(app, url, ctx = {}) {
  try {
    // 1. Unwrap Default Export
    const component = app && app.default ? app.default : app;

    // 2. Inline/Ripple Component Path
    if (isInlineComponent(component)) {
      return await renderInlineToString(component, ctx);
    }

    // 3. Execute Component (Step 1)
    let content = typeof component === "function" ? component(ctx) : component;

    // Resolve Promise (if Step 1 was async)
    if (content instanceof Promise) {
        content = await content;
    }

    // 4. 🔥 AOT Thunk Support (Step 2)
    // The Engine returns a function that returns the HTML. We must execute it.
    if (typeof content === 'function') {
        content = content();
        if (content instanceof Promise) {
            content = await content;
        }
    }

    // 5. Return Raw HTML (AOT)
    if (typeof content === "string") {
        return content;
    }

    // 6. Fallback: Serialize DOM Nodes (Runtime)
    return serializeNode(content);

  } catch (err) {
    console.error("[renderToString] error:", err);
    return `<pre style="color:red">SSR error: ${escapeHtml(err && err.message ? err.message : String(err))}</pre>`;
  }
}

// ... (Keep existing serializeNode and escape functions below) ...
function serializeNode(node) {
  if (!node) return "";
  if (typeof node === "string") return escapeHtml(node);
  if (node.nodeType === 3) return escapeHtml(node.nodeValue);
  if (node.nodeType === 8) return "";

  if (node.nodeType === 1) {
    const tag = node.tagName.toLowerCase();
    let out = `<${tag}`;
    const hydrateId = node.getAttribute && node.getAttribute("data-rn-hydrate");
    if (hydrateId) out += ` data-rn-hydrate="${escapeAttr(hydrateId)}"`;
    for (const attr of node.attributes || []) {
      if (hydrateId && attr.name === "data-rn-hydrate") continue;
      const val = attr.value;
      if (val == null || val === "") out += ` ${attr.name}`;
      else out += ` ${attr.name}="${escapeAttr(val)}"`;
    }
    out += ">";
    for (let c = node.firstChild; c; c = c.nextSibling) out += serializeNode(c);
    out += `</${tag}>`;
    return out;
  }
  return "";
}

function escapeHtml(str) { return String(str).replace(/[&<>]/g, (c) => ({ "&": "&amp;", "<": "&lt;", ">": "&gt;" }[c])); }
function escapeAttr(str) { return String(str).replace(/["&<>]/g, (c) => ({ '"': "&quot;", "&": "&amp;", "<": "&lt;", ">": "&gt;" }[c])); }
