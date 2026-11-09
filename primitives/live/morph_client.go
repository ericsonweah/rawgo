package live

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"strings"
)

var (
	clientJSETag  = computeAssetETag(ClientJS)
	clientCSSETag = computeAssetETag(ClientCSS)
)

func computeAssetETag(body string) string {
	sum := sha256.Sum256([]byte(body))
	return `"` + hex.EncodeToString(sum[:12]) + `"`
}

func serveStaticAsset(w http.ResponseWriter, r *http.Request, contentType, etag, body string) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "public, max-age=300, stale-while-revalidate=60")
	w.Header().Set("ETag", etag)
	if match := r.Header.Get("If-None-Match"); match != "" && strings.Contains(match, etag) {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	w.WriteHeader(http.StatusOK)
	if r.Method == http.MethodGet {
		_, _ = fmt.Fprint(w, body)
	}
}

// ClientCSS provides accessible, responsive baseline styling for RawGo Live components,
// loading states, inline validation, native <dialog> modals, popover="manual" toasts,
// and @container responsive sticky data tables.
const ClientCSS = `/* RawGo Live — Native Browser UI & Accessibility Stylesheet */
:root {
  --live-accent: #2563eb;
  --live-focus: #1d4ed8;
  --live-danger: #dc2626;
  --live-danger-bg: #fef2f2;
  --live-success: #15803d;
  --live-success-bg: #f0fdf4;
  --live-warning: #b45309;
  --live-warning-bg: #fffbeb;
  --live-surface: #ffffff;
  --live-border: #d1d5db;
  --live-text: #111827;
  --live-muted: #4b5563;
}

@media (prefers-color-scheme: dark) {
  :root {
    --live-accent: #60a5fa;
    --live-focus: #93c5fd;
    --live-danger: #f87171;
    --live-danger-bg: #450a0a;
    --live-success: #4ade80;
    --live-success-bg: #052e16;
    --live-warning: #fbbf24;
    --live-warning-bg: #451a03;
    --live-surface: #111827;
    --live-border: #374151;
    --live-text: #f9fafb;
    --live-muted: #9ca3af;
  }
}

/* Accessible focus rings & minimum 24x24 CSS pixel hit targets (WCAG 2.2 AA) */
[data-live-component] :where(a:any-link, button, input, select, textarea, summary):focus-visible {
  outline: 3px solid var(--live-focus);
  outline-offset: 3px;
}

[data-live-component] :where(button, [role="button"], input[type="submit"], select) {
  min-block-size: 24px;
  min-inline-size: 24px;
}

@media (pointer: coarse) {
  [data-live-component] :where(button, [role="button"], input[type="submit"], select) {
    min-block-size: 44px;
    min-inline-size: 44px;
  }
}

/* Loading & busy indicators without noisy live-region spam */
[data-live-loading] {
  display: none;
}
[data-live-component][aria-busy="true"] [data-live-loading],
[data-live-busy="true"] [data-live-loading] {
  display: inline-flex;
  align-items: center;
  gap: 0.375rem;
}
[data-live-component][data-live-disconnected="true"] {
  outline: 2px dashed var(--live-warning);
  outline-offset: 4px;
}

/* Modern Web Forms: :user-invalid + aria-invalid (never rely on color alone) */
[data-live-component] :where(input, select, textarea):is(:user-invalid, [aria-invalid="true"]) {
  border-color: var(--live-danger);
  border-width: 2px;
  background-color: var(--live-danger-bg);
}

.live-field-error {
  color: var(--live-danger);
  font-size: 0.875rem;
  font-weight: 500;
  margin-block-start: 0.25rem;
  display: flex;
  align-items: center;
  gap: 0.25rem;
}
.live-field-error::before {
  content: "⚠ ";
  aria-hidden: true;
}

/* Visually hidden utility for centralized polite/assertive ARIA live regions */
.live-sr-only {
  position: absolute;
  inline-size: 1px;
  block-size: 1px;
  padding: 0;
  margin: -1px;
  overflow: hidden;
  clip: rect(0, 0, 0, 0);
  white-space: nowrap;
  border: 0;
}

/* Native <dialog> top-layer styling */
dialog.live-dialog {
  border: 1px solid var(--live-border);
  border-radius: 0.75rem;
  padding: 1.25rem;
  max-inline-size: min(32rem, 92vw);
  inline-size: 100%;
  background: var(--live-surface);
  color: var(--live-text);
  box-shadow: 0 20px 25px -5px rgb(0 0 0 / 0.25);
}
dialog.live-dialog::backdrop {
  background: rgb(0 0 0 / 0.5);
  backdrop-filter: blur(2px);
}

/* Native popover="manual" persistent toast stack */
.live-toast-stack {
  position: fixed;
  inset-block-end: 1rem;
  inset-inline-end: 1rem;
  z-index: 2147483000;
  display: flex;
  flex-direction: column;
  gap: 0.5rem;
  pointer-events: none;
}
.live-toast[popover] {
  position: static;
  margin: 0;
  pointer-events: auto;
  border: 1px solid var(--live-border);
  border-inline-start: 4px solid var(--live-accent);
  border-radius: 0.5rem;
  padding: 0.75rem 1rem;
  background: var(--live-surface);
  color: var(--live-text);
  box-shadow: 0 10px 15px -3px rgb(0 0 0 / 0.15);
  display: flex;
  align-items: flex-start;
  justify-content: space-between;
  gap: 0.75rem;
  min-inline-size: 16rem;
  max-inline-size: 24rem;
}
.live-toast[data-tone="success"] { border-inline-start-color: var(--live-success); }
.live-toast[data-tone="warning"] { border-inline-start-color: var(--live-warning); }
.live-toast[data-tone="danger"]  { border-inline-start-color: var(--live-danger); }

/* Responsive sticky data table with @container stacked card fallback */
.live-table-wrapper {
  overflow: auto;
  max-inline-size: 100%;
  max-block-size: min(540px, 80vh);
  container-type: inline-size;
  border: 1px solid var(--live-border);
  border-radius: 0.5rem;
}
.live-table-wrapper table {
  inline-size: 100%;
  border-collapse: separate;
  border-spacing: 0;
}
.live-table-wrapper thead {
  position: sticky;
  inset-block-start: 0;
  z-index: 2;
  background: var(--live-surface);
}
.live-table-wrapper th,
.live-table-wrapper td {
  padding: 0.625rem 0.75rem;
  text-align: start;
  border-block-end: 1px solid var(--live-border);
}
.live-table-wrapper tbody th {
  position: sticky;
  inset-inline-start: 0;
  z-index: 1;
  background: var(--live-surface);
}
@container (width < 600px) {
  .live-table-wrapper :where(table, thead, tbody, tr, th, td) {
    display: block;
  }
  .live-table-wrapper thead {
    display: none;
  }
  .live-table-wrapper tr {
    margin-block-end: 0.75rem;
    border: 1px solid var(--live-border);
    border-radius: 0.375rem;
  }
  .live-table-wrapper tbody th {
    position: sticky;
    inset-block-start: 0;
    z-index: 2;
    font-weight: 700;
  }
  .live-table-wrapper td[data-label]::before {
    content: attr(data-label) ": ";
    font-weight: 600;
    color: var(--live-muted);
  }
}
`

// ClientJS is the self-contained, zero-dependency vanilla JavaScript runtime for RawGo Live.
// It supports keyed DOM morphing, focus/selection/IME/scroll preservation, WebSocket primary
// transport with automatic SSE + HTTP POST fallback, reconnect + recovery_sync, native <dialog>
// light-dismiss fallback, popover="manual" toasts, and centralized ARIA live announcements.
const ClientJS = `(function () {
  "use strict";
  if (window.__RAWGO_LIVE_BOOTED__) return;
  window.__RAWGO_LIVE_BOOTED__ = true;

  const PROTOCOL_VERSION = 2;
  const DIRECTIVE_PREFIXES = ["live:", "raw:", "wire:"];
  const componingMap = new WeakMap();

  function getCSRFToken() {
    const meta = document.querySelector('meta[name="live-csrf"], meta[name="csrf-token"]');
    return meta ? meta.getAttribute("content") || "" : "";
  }

  function resolveEndpoint() {
    const root = document.querySelector("[data-live-endpoint]");
    if (root && root.dataset.liveEndpoint) return root.dataset.liveEndpoint.replace(/\/+$/, "");
    const meta = document.querySelector('meta[name="live-endpoint"]');
    if (meta && meta.content) return meta.content.replace(/\/+$/, "");
    return "/_live";
  }

  // Centralized polite & assertive ARIA live regions (kept outside <dialog>/inert containers)
  let politeRegion = null;
  let assertiveRegion = null;
  let announceTimer = null;

  function ensureLiveRegions() {
    if (!document.body) return;
    if (!politeRegion) {
      politeRegion = document.createElement("div");
      politeRegion.className = "live-sr-only";
      politeRegion.setAttribute("aria-live", "polite");
      politeRegion.setAttribute("aria-atomic", "true");
      document.body.appendChild(politeRegion);
    }
    if (!assertiveRegion) {
      assertiveRegion = document.createElement("div");
      assertiveRegion.className = "live-sr-only";
      assertiveRegion.setAttribute("role", "alert");
      assertiveRegion.setAttribute("aria-atomic", "true");
      document.body.appendChild(assertiveRegion);
    }
  }

  function announceStatus(message, assertive) {
    if (!message) return;
    ensureLiveRegions();
    const target = assertive ? assertiveRegion : politeRegion;
    if (!target) return;
    if (announceTimer) clearTimeout(announceTimer);
    // Slight delay avoids colliding with focus/typing speech
    announceTimer = setTimeout(function () {
      target.textContent = "";
      requestAnimationFrame(function () {
        target.textContent = message;
      });
    }, 60);
  }

  // Native popover="manual" toast notifications
  let toastStack = null;
  function pushToast(toast) {
    if (!toast || !toast.message || !document.body) return;
    if (!toastStack) {
      toastStack = document.createElement("div");
      toastStack.className = "live-toast-stack";
      document.body.appendChild(toastStack);
    }
    const el = document.createElement("div");
    el.className = "live-toast";
    el.setAttribute("popover", "manual");
    el.dataset.tone = toast.tone || "info";

    const content = document.createElement("div");
    if (toast.title) {
      const strong = document.createElement("strong");
      strong.style.display = "block";
      strong.textContent = toast.title;
      content.appendChild(strong);
    }
    const span = document.createElement("span");
    span.textContent = toast.message;
    content.appendChild(span);

    const closeBtn = document.createElement("button");
    closeBtn.type = "button";
    closeBtn.setAttribute("aria-label", "Dismiss notification");
    closeBtn.textContent = "×";
    closeBtn.addEventListener("click", function () {
      if (typeof el.hidePopover === "function") {
        try { el.hidePopover(); } catch (_) {}
      }
      el.remove();
    });

    el.appendChild(content);
    el.appendChild(closeBtn);
    toastStack.appendChild(el);
    if (typeof el.showPopover === "function") {
      try { el.showPopover(); } catch (_) {}
    }
    announceStatus((toast.title ? toast.title + ": " : "") + toast.message, Boolean(toast.assertive));

    const ms = typeof toast.dismissMs === "number" ? toast.dismissMs : 5000;
    if (ms > 0) {
      setTimeout(function () {
        if (el.isConnected) closeBtn.click();
      }, ms);
    }
  }

  // Native <dialog closedby="any"> light-dismiss progressive fallback
  function upgradeDialogs(scope) {
    const dialogs = (scope || document).querySelectorAll("dialog");
    dialogs.forEach(function (dialog) {
      if (!dialog.__liveDialogBound) {
        dialog.__liveDialogBound = true;
        if (!("closedBy" in HTMLDialogElement.prototype) && dialog.getAttribute("closedby") === "any") {
          dialog.addEventListener("click", function (ev) {
            if (ev.target === dialog) dialog.close("dismiss");
          });
        }
      }
      const wantModal = dialog.getAttribute("data-live-modal");
      if (wantModal === "open" && !dialog.open && typeof dialog.showModal === "function") {
        try { dialog.showModal(); } catch (_) { dialog.setAttribute("open", ""); }
      } else if (wantModal === "closed" && dialog.open) {
        dialog.close();
      }
    });
  }

  // --- Keyed DOM Morphing Engine ---
  function getNodeKey(node) {
    if (!node || node.nodeType !== 1) return "";
    return (
      node.getAttribute("data-live-key") ||
      node.getAttribute("raw:key") ||
      node.getAttribute("wire:key") ||
      node.id ||
      ""
    );
  }

  function isIgnored(el) {
    return (
      el.hasAttribute("data-live-ignore") ||
      el.hasAttribute("raw:ignore") ||
      el.hasAttribute("wire:ignore")
    );
  }

  function syncAttributes(fromEl, toEl, preserveFocusValue) {
    const nextAttrs = toEl.attributes;
    const keepSnapshot = fromEl.hasAttribute("data-live-component") && !toEl.getAttribute("data-live-snapshot");
    const prevSnap = keepSnapshot ? fromEl.getAttribute("data-live-snapshot") : null;

    for (let i = fromEl.attributes.length - 1; i >= 0; i--) {
      const name = fromEl.attributes[i].name;
      if (name === "data-live-snapshot" && keepSnapshot) continue;
      if (!toEl.hasAttribute(name)) {
        fromEl.removeAttribute(name);
      }
    }
    for (let i = 0; i < nextAttrs.length; i++) {
      const attr = nextAttrs[i];
      if (preserveFocusValue && attr.name === "value") continue;
      if (fromEl.getAttribute(attr.name) !== attr.value) {
        fromEl.setAttribute(attr.name, attr.value);
      }
    }
    if (prevSnap) {
      fromEl.setAttribute("data-live-snapshot", prevSnap);
    }

    const tag = fromEl.tagName;
    if (tag === "INPUT" || tag === "TEXTAREA" || tag === "SELECT") {
      if (!preserveFocusValue) {
        if (tag === "INPUT" && (fromEl.type === "checkbox" || fromEl.type === "radio")) {
          fromEl.checked = toEl.checked;
        } else if (fromEl.value !== toEl.value) {
          fromEl.value = toEl.value;
        }
      }
    }
  }

  function morphElement(current, target) {
    if (!current || !target) return;
    if (current.nodeType !== target.nodeType) {
      current.replaceWith(target.cloneNode(true));
      return;
    }
    if (current.nodeType === 3 || current.nodeType === 8) {
      if (current.nodeValue !== target.nodeValue) {
        current.nodeValue = target.nodeValue;
      }
      return;
    }
    if (current.nodeType !== 1) return;
    if (isIgnored(current)) return;

    // Nested child Live components keep their own snapshot if untouched
    if (current.tagName !== target.tagName) {
      current.replaceWith(target.cloneNode(true));
      return;
    }

    const isFocused = document.activeElement === current;
    const isComposing = Boolean(componingMap.get(current));
    const isDirty = Boolean(current.dataset && current.dataset.liveDirty === "true") && !target.hasAttribute("data-live-force-sync");
    const preserveInput = (isFocused || isDirty) && (isComposing || current.matches("input:not([type=checkbox]):not([type=radio]), textarea, select"));
    const savedValue = preserveInput ? current.value : null;
    let selStart = null;
    let selEnd = null;
    let selDir = null;
    if (preserveInput && typeof current.selectionStart === "number") {
      try {
        selStart = current.selectionStart;
        selEnd = current.selectionEnd;
        selDir = current.selectionDirection || "none";
      } catch (_) {}
    }
    const prevScrollTop = current.scrollTop;
    const prevScrollLeft = current.scrollLeft;

    // Preserve open modal dialog without jarring close/reopen
    if (current.tagName === "DIALOG" && current.open && target.getAttribute("data-live-modal") !== "closed") {
      target.setAttribute("open", "");
    }

    syncAttributes(current, target, preserveInput);
    if (isDirty) {
      current.dataset.liveDirty = "true";
    }
    if (!(current.tagName === "TEXTAREA" && preserveInput)) {
      morphChildren(current, target);
    }

    if (preserveInput && savedValue !== null && current.value !== savedValue) {
      current.value = savedValue;
    }
    if (preserveInput && selStart !== null) {
      try { current.setSelectionRange(selStart, selEnd, selDir || "none"); } catch (_) {}
    }
    if (prevScrollTop > 0) current.scrollTop = prevScrollTop;
    if (prevScrollLeft > 0) current.scrollLeft = prevScrollLeft;
  }

  function morphChildren(parent, targetParent) {
    const existingByKey = new Map();
    for (let n = parent.firstChild; n; n = n.nextSibling) {
      if (n.nodeType === 1) {
        const k = getNodeKey(n);
        if (k) existingByKey.set(k, n);
      }
    }

    let curNode = parent.firstChild;
    let targetNode = targetParent.firstChild;

    while (targetNode) {
      const nextTarget = targetNode.nextSibling;
      const targetKey = targetNode.nodeType === 1 ? getNodeKey(targetNode) : "";

      if (targetKey && existingByKey.has(targetKey)) {
        const matched = existingByKey.get(targetKey);
        existingByKey.delete(targetKey);
        if (matched !== curNode) {
          if ("moveBefore" in Element.prototype) {
            parent.moveBefore(matched, curNode);
          } else {
            parent.insertBefore(matched, curNode);
          }
        } else {
          curNode = curNode.nextSibling;
        }
        morphElement(matched, targetNode);
      } else if (curNode) {
        const curKey = curNode.nodeType === 1 ? getNodeKey(curNode) : "";
        if (curKey && targetNode.nodeType === 1 && targetKey !== curKey) {
          const clone = targetNode.cloneNode(true);
          parent.insertBefore(clone, curNode);
        } else {
          const nextCur = curNode.nextSibling;
          morphElement(curNode, targetNode);
          curNode = nextCur;
        }
      } else {
        parent.appendChild(targetNode.cloneNode(true));
      }
      targetNode = nextTarget;
    }

    while (curNode) {
      const toRemove = curNode;
      curNode = curNode.nextSibling;
      if (toRemove.nodeType === 1 && isIgnored(toRemove)) continue;
      parent.removeChild(toRemove);
    }
  }

  function applyPatchToRoot(rootEl, htmlString, targets) {
    const tpl = document.createElement("template");
    tpl.innerHTML = (htmlString || "").trim();
    const nextRoot = tpl.content.firstElementChild;
    if (!nextRoot) return;

    if (Array.isArray(targets) && targets.length > 0) {
      let matchedAll = true;
      for (const sel of targets) {
        const curSub = rootEl.querySelector(sel);
        const nextSub = nextRoot.querySelector(sel);
        if (curSub && nextSub) {
          morphElement(curSub, nextSub);
        } else {
          matchedAll = false;
          break;
        }
      }
      if (matchedAll) {
        upgradeDialogs(rootEl);
        return;
      }
    }

    // If nextRoot is the component wrapper itself, morph wrapper; otherwise morph inner contents
    if (
      nextRoot.hasAttribute("data-live-component") ||
      nextRoot.hasAttribute("raw:live") ||
      nextRoot.id === rootEl.id
    ) {
      morphElement(rootEl, nextRoot);
    } else {
      const wrapper = rootEl.cloneNode(false);
      wrapper.innerHTML = htmlString;
      morphChildren(rootEl, wrapper);
    }
    upgradeDialogs(rootEl);
  }

  function applyStreamEffect(rootEl, stream) {
    if (!stream || !stream.target) return;
    const target = rootEl.querySelector(stream.target) || document.querySelector(stream.target);
    if (!target) return;
    const mode = stream.mode || "append";
    if (mode === "replace") {
      target.innerHTML = stream.html || "";
    } else if (mode === "prepend") {
      target.insertAdjacentHTML("afterbegin", stream.html || "");
    } else {
      target.insertAdjacentHTML("beforeend", stream.html || "");
    }
  }

  // --- Transport, Reactive Local State & Runtime Manager ---
  const components = new Map(); // componentId -> state record
  const inflightActions = new Map(); // actionId -> { msg, rootEl, attempts, maxRetries }
  const debouncers = new Map();
  const throttlers = new Map();
  let ws = null;
  let sse = null;
  let transportMode = "auto"; // "ws", "sse", "http"
  let reconnectAttempts = 0;
  let reconnectTimer = null;
  let sessionExpired = false;
  let actionSeq = 0;

  function emitLifecycle(targetEl, eventName, detail) {
    const ev = new CustomEvent(eventName, { detail: detail, bubbles: true });
    if (targetEl && typeof targetEl.dispatchEvent === "function" && targetEl !== document) {
      targetEl.dispatchEvent(ev);
    } else {
      document.dispatchEvent(ev);
    }
  }

  function findComponentRoot(el) {
    return el ? el.closest("[data-live-component], [raw\\:live]") : null;
  }

  function parseLocalStateAttr(rootEl) {
    const raw = rootEl.getAttribute("data-live-local") || rootEl.getAttribute("r-state") || "";
    if (!raw) return {};
    try {
      const parsed = JSON.parse(raw);
      return parsed && typeof parsed === "object" ? parsed : {};
    } catch (_) {
      return {};
    }
  }

  function evalLocalExpr(localState, expr) {
    const trimmed = (expr || "").trim();
    if (!trimmed) return undefined;
    if (trimmed.startsWith("!")) {
      return !evalLocalExpr(localState, trimmed.slice(1));
    }
    const eqIdx = trimmed.indexOf("===");
    if (eqIdx > 0) {
      const k = trimmed.slice(0, eqIdx).trim();
      const v = trimmed.slice(eqIdx + 3).trim().replace(/^['"]|['"]$/g, "");
      return String(localState[k]) === v;
    }
    const neqIdx = trimmed.indexOf("!==");
    if (neqIdx > 0) {
      const k = trimmed.slice(0, neqIdx).trim();
      const v = trimmed.slice(neqIdx + 3).trim().replace(/^['"]|['"]$/g, "");
      return String(localState[k]) !== v;
    }
    return localState[trimmed];
  }

  function syncLocalReactiveDOM(rec) {
    if (!rec || !rec.el || !rec.localState) return;
    const root = rec.el;
    const state = rec.localState;

    root.querySelectorAll("[r-text], [data-live-text]").forEach(function (el) {
      if (findComponentRoot(el) !== root) return;
      const key = el.getAttribute("r-text") || el.getAttribute("data-live-text");
      const val = evalLocalExpr(state, key);
      if (val !== undefined && val !== null) {
        el.textContent = String(val);
      }
    });

    root.querySelectorAll("[r-show], [data-live-show]").forEach(function (el) {
      if (findComponentRoot(el) !== root) return;
      const expr = el.getAttribute("r-show") || el.getAttribute("data-live-show");
      const show = Boolean(evalLocalExpr(state, expr));
      el.hidden = !show;
      el.setAttribute("aria-hidden", show ? "false" : "true");
    });

    root.querySelectorAll("[r-model], [data-live-local-model]").forEach(function (el) {
      if (findComponentRoot(el) !== root) return;
      const key = el.getAttribute("r-model") || el.getAttribute("data-live-local-model");
      if (!key || !(key in state)) return;
      if (el.type === "checkbox") {
        el.checked = Boolean(state[key]);
      } else if (document.activeElement !== el && el.value !== String(state[key])) {
        el.value = String(state[key]);
      }
    });

    root.querySelectorAll("*").forEach(function (el) {
      if (!el.attributes || findComponentRoot(el) !== root) return;
      for (let i = 0; i < el.attributes.length; i++) {
        const a = el.attributes[i];
        if (a.name.startsWith("r-class:")) {
          const cls = a.name.slice("r-class:".length);
          if (cls) el.classList.toggle(cls, Boolean(evalLocalExpr(state, a.value)));
        } else if (a.name.startsWith("r-bind:")) {
          const targetAttr = a.name.slice("r-bind:".length);
          const v = evalLocalExpr(state, a.value);
          if (targetAttr) {
            if (v === false || v === null || v === undefined) el.removeAttribute(targetAttr);
            else el.setAttribute(targetAttr, v === true ? "" : String(v));
          }
        }
      }
    });
  }

  function mutateLocalState(rec, key, val) {
    if (!rec) return;
    if (!rec.localState) rec.localState = {};
    rec.localState[key] = val;
    if (rec.signals && rec.signals.has(key)) {
      const sig = rec.signals.get(key);
      if (typeof sig === "function" && typeof sig.set === "function") {
        sig.set(val);
      }
    }
    syncLocalReactiveDOM(rec);
    emitLifecycle(rec.el, "live:local:updated", { id: rec.id, key: key, value: val, state: rec.localState });
  }

  function initComponentReactiveScope(rec) {
    if (!rec || rec.reactiveInitialized) return;
    rec.reactiveInitialized = true;
    rec.localState = Object.assign({}, parseLocalStateAttr(rec.el), rec.localState || {});
    rec.signals = new Map();
    const R = window.RawGoReactive;
    if (R && typeof R.signal === "function") {
      Object.keys(rec.localState).forEach(function (k) {
        rec.signals.set(k, R.signal(rec.localState[k]));
      });
      if (typeof R.effect === "function") {
        rec.reactiveDispose = R.effect(function () {
          rec.signals.forEach(function (sig, k) {
            rec.localState[k] = typeof sig === "function" ? sig() : sig.value;
          });
          syncLocalReactiveDOM(rec);
        });
      }
    }
    syncLocalReactiveDOM(rec);
  }

  function getComponentRecord(rootEl) {
    const id = rootEl.getAttribute("data-live-id") || rootEl.getAttribute("raw:id") || rootEl.id;
    const name = rootEl.getAttribute("data-live-component") || rootEl.getAttribute("raw:live");
    if (!id || !name) return null;
    let rec = components.get(id);
    if (!rec) {
      rec = {
        id: id,
        name: name,
        el: rootEl,
        snapshot: rootEl.getAttribute("data-live-snapshot") || rootEl.getAttribute("raw:snapshot") || "",
        revision: Number(rootEl.getAttribute("data-live-rev") || "0"),
        lastSequence: 0,
        lastRenderId: 0,
        mountedOnSocket: false,
        reactiveInitialized: false,
        localState: parseLocalStateAttr(rootEl),
      };
      components.set(id, rec);
      initComponentReactiveScope(rec);
      emitLifecycle(rootEl, "live:mounted", { id: id, component: name, revision: rec.revision });
      emitLifecycle(rootEl, "raw:mounted", { id: id, component: name, revision: rec.revision });
    } else {
      rec.el = rootEl;
      initComponentReactiveScope(rec);
      syncLocalReactiveDOM(rec);
    }
    return rec;
  }

  function scanComponents() {
    document.querySelectorAll("[data-live-component], [raw\\:live]").forEach(function (el) {
      const rec = getComponentRecord(el);
      if (rec && ws && ws.readyState === WebSocket.OPEN && !rec.mountedOnSocket) {
        sendMount(rec);
      }
      setupPolling(el);
    });
    upgradeDialogs(document);
  }

  const pollTimers = new WeakMap();
  function setupPolling(rootEl) {
    if (pollTimers.has(rootEl)) return;
    let pollAttr = null;
    let actionName = "$refresh";
    for (let i = 0; i < rootEl.attributes.length; i++) {
      const a = rootEl.attributes[i];
      if (/^(live|raw|wire):poll(\.|$)/.test(a.name)) {
        pollAttr = a.name;
        if (a.value) actionName = a.value;
        break;
      }
    }
    if (!pollAttr) return;
    const msMatch = pollAttr.match(/\.(\d+)ms/);
    const secMatch = pollAttr.match(/\.(\d+)s/);
    const interval = msMatch ? Number(msMatch[1]) : secMatch ? Number(secMatch[1]) * 1000 : 3000;
    const timer = setInterval(function () {
      if (!rootEl.isConnected) {
        clearInterval(timer);
        return;
      }
      if (document.hidden) return;
      dispatchAction(rootEl, actionName, {}, null);
    }, Math.max(250, interval));
    pollTimers.set(rootEl, timer);
  }

  function handleServerEnvelope(env) {
    if (!env || typeof env !== "object") return;
    if (env.type === "pong") return;

    if (env.errorCode === "session_expired" || env.event === "session_expired") {
      sessionExpired = true;
      if (reconnectTimer) {
        clearTimeout(reconnectTimer);
        reconnectTimer = null;
      }
      emitLifecycle(document, "live:session_expired", { error: env.error, errorCode: env.errorCode || "session_expired" });
      return;
    }

    if (env.actionId && (env.type === "ack" || env.status === "error")) {
      inflightActions.delete(env.actionId);
    }

    const rec = env.id ? components.get(env.id) : null;
    if (rec && rec.el) {
      rec.el.removeAttribute("aria-busy");
      rec.el.removeAttribute("data-live-busy");
    }

    if (env.snapshot && rec) {
      rec.snapshot = env.snapshot;
      if (rec.el) rec.el.setAttribute("data-live-snapshot", env.snapshot);
    }
    if (typeof env.revision === "number" && env.revision > 0 && rec) {
      rec.revision = env.revision;
      if (rec.el) rec.el.setAttribute("data-live-rev", String(env.revision));
    }

    if (env.type === "patch" && rec && rec.el) {
      // Stale response protection
      if (typeof env.sequence === "number" && env.sequence > 0 && env.sequence < rec.lastSequence) {
        return;
      }
      if (typeof env.sequence === "number") rec.lastSequence = env.sequence;
      applyPatchToRoot(rec.el, env.html || "", env.targets);
      syncLocalReactiveDOM(rec);
      scanComponents();
      emitLifecycle(rec.el, "live:updated", { id: rec.id, component: rec.name, revision: rec.revision });
      emitLifecycle(rec.el, "raw:updated", { id: rec.id, component: rec.el, revision: rec.revision });
    }

    if (env.type === "ack" && env.status === "duplicate_ignored" && env.html && rec && rec.el) {
      applyPatchToRoot(rec.el, env.html, env.targets);
      syncLocalReactiveDOM(rec);
      scanComponents();
      emitLifecycle(rec.el, "live:updated", { id: rec.id, component: rec.name, revision: rec.revision, deduplicated: true });
    }

    if (env.type === "ack") {
      if (env.status === "recovered") {
        emitLifecycle(document, "live:resynced", { sequence: env.sequence });
      }
      if (env.errorCode === "revision_conflict") {
        emitLifecycle(rec ? rec.el : document, "live:conflict", {
          id: env.id,
          actionId: env.actionId,
          revision: env.revision,
          error: env.error,
        });
      }
      emitLifecycle(rec ? rec.el : document, "live:action:finish", {
        id: env.id,
        actionId: env.actionId,
        status: env.status,
        revision: env.revision,
        errorCode: env.errorCode,
      });
    }

    if (env.type === "stream" && rec && rec.el && env.stream) {
      applyStreamEffect(rec.el, env.stream);
    }

    if (env.errors && rec && rec.el) {
      applyServerFieldErrors(rec.el, env.errors, Boolean(env.focusInvalid));
      emitLifecycle(rec.el, "live:validation:error", { id: rec.id, errors: env.errors });
    }

    if (env.effects) {
      runSideEffects(rec ? rec.el : document, env.effects);
    }

    if (env.type === "event" && env.event) {
      emitLifecycle(document, "live:" + env.event, env.payload);
      emitLifecycle(document, "live:broadcast", { room: env.room, event: env.event, payload: env.payload });
    }
    if (env.type === "presence_diff" && env.presence) {
      emitLifecycle(document, "live:presence", env.presence);
    }
  }

  function applyServerFieldErrors(rootEl, errorsMap, focusFirst) {
    let firstInvalid = null;
    Object.keys(errorsMap).forEach(function (field) {
      const input = rootEl.querySelector('[name="' + CSS.escape(field) + '"]');
      if (input) {
        input.setAttribute("aria-invalid", "true");
        if (!firstInvalid) firstInvalid = input;
      }
    });
    if (focusFirst && firstInvalid && typeof firstInvalid.focus === "function") {
      firstInvalid.focus();
    }
  }

  function runSideEffects(scopeEl, effects) {
    if (Array.isArray(effects.streams)) {
      effects.streams.forEach(function (st) { applyStreamEffect(scopeEl, st); });
    }
    if (Array.isArray(effects.modals)) {
      effects.modals.forEach(function (m) {
        const d = document.getElementById(m.dialogId);
        if (!d) return;
        if (m.action === "open" && !d.open && typeof d.showModal === "function") {
          d.showModal();
        } else if (m.action === "close" && d.open) {
          d.close();
        }
      });
    }
    if (Array.isArray(effects.toasts)) {
      effects.toasts.forEach(pushToast);
    }
    if (effects.announce && effects.announce.message) {
      announceStatus(effects.announce.message, Boolean(effects.announce.assertive));
    }
    if (Array.isArray(effects.events)) {
      effects.events.forEach(function (ev) {
        document.dispatchEvent(new CustomEvent("live:" + ev.name, { detail: ev.detail }));
        document.dispatchEvent(new CustomEvent(ev.name, { detail: ev.detail }));
      });
    }
    if (effects.navigate) {
      window.location.assign(effects.navigate);
    }
  }

  function sendMount(rec) {
    if (!ws || ws.readyState !== WebSocket.OPEN) return;
    rec.mountedOnSocket = true;
    ws.send(JSON.stringify({
      v: PROTOCOL_VERSION,
      type: "mount",
      id: rec.id,
      component: rec.name,
      snapshot: rec.snapshot,
      csrf: getCSRFToken()
    }));
  }

  function requireSecureWebSocket() {
    const meta = document.querySelector('meta[name="live-require-wss"]');
    if (meta && meta.getAttribute("content") === "true") return true;
    return document.documentElement.getAttribute("data-live-require-wss") === "true";
  }

  function connectTransport() {
    if (sessionExpired) return;
    const endpoint = resolveEndpoint();
    const forced = document.documentElement.getAttribute("data-live-transport") || "";
    if (forced === "http") {
      transportMode = "http";
      return;
    }
    if (forced === "sse") {
      startSSEFallback(endpoint);
      return;
    }
    if (typeof WebSocket === "undefined") {
      startSSEFallback(endpoint);
      return;
    }

    const mustWSS = requireSecureWebSocket();
    if (mustWSS && window.location.protocol !== "https:") {
      emitLifecycle(document, "live:security_error", { errorCode: "insecure_websocket" });
      return;
    }

    const proto = (mustWSS || window.location.protocol === "https:") ? "wss://" : "ws://";
    const wsURL = proto + window.location.host + endpoint + "?csrf=" + encodeURIComponent(getCSRFToken());
    try {
      ws = new WebSocket(wsURL);
    } catch (_) {
      startSSEFallback(endpoint);
      return;
    }

    ws.addEventListener("open", function () {
      transportMode = "ws";
      const wasReconnect = reconnectAttempts > 0;
      reconnectAttempts = 0;
      document.querySelectorAll("[data-live-disconnected]").forEach(function (el) {
        el.removeAttribute("data-live-disconnected");
      });
      emitLifecycle(document, "live:connected", { reconnect: wasReconnect });
      emitLifecycle(document, "raw:live:connected", { reconnect: wasReconnect });

      if (wasReconnect && components.size > 0) {
        emitLifecycle(document, "live:reconnected", { components: components.size });
        const states = [];
        components.forEach(function (rec) {
          rec.mountedOnSocket = true;
          states.push({ id: rec.id, component: rec.name, snapshot: rec.snapshot, revision: rec.revision });
        });
        ws.send(JSON.stringify({
          v: PROTOCOL_VERSION,
          type: "recovery_sync",
          components: states,
          csrf: getCSRFToken()
        }));
      } else {
        components.forEach(function (rec) {
          rec.mountedOnSocket = false;
          sendMount(rec);
        });
      }

      // Replay any in-flight unacknowledged actions with bounded retries using their original actionId
      inflightActions.forEach(function (entry, actId) {
        if (entry.attempts >= entry.maxRetries) {
          inflightActions.delete(actId);
          return;
        }
        entry.attempts += 1;
        const retryJitter = Math.floor(Math.random() * 50);
        setTimeout(function () {
          if (ws && ws.readyState === WebSocket.OPEN && inflightActions.has(actId)) {
            ws.send(JSON.stringify(entry.msg));
          }
        }, retryJitter);
      });
    });

    ws.addEventListener("message", function (ev) {
      try {
        const parsed = JSON.parse(ev.data);
        if (Array.isArray(parsed)) {
          parsed.forEach(handleServerEnvelope);
        } else {
          handleServerEnvelope(parsed);
        }
      } catch (_) {}
    });

    ws.addEventListener("close", function (ev) {
      if (ev && ev.code === 4401) {
        sessionExpired = true;
        emitLifecycle(document, "live:session_expired", { code: 4401, reason: ev.reason || "session_expired" });
        return;
      }
      components.forEach(function (rec) {
        rec.mountedOnSocket = false;
        if (rec.el) rec.el.setAttribute("data-live-disconnected", "true");
      });
      emitLifecycle(document, "live:disconnected", { code: ev ? ev.code : 0 });
      emitLifecycle(document, "raw:live:disconnected", { code: ev ? ev.code : 0 });
      scheduleReconnect(endpoint);
    });

    ws.addEventListener("error", function () {
      if (reconnectAttempts >= 3 && transportMode !== "ws") {
        startSSEFallback(endpoint);
      }
    });
  }

  function scheduleReconnect(endpoint) {
    if (reconnectTimer || sessionExpired) return;
    const maxRetries = Number(document.documentElement.getAttribute("data-live-max-retries") || "20");
    if (reconnectAttempts >= maxRetries) {
      emitLifecycle(document, "live:reconnect_exhausted", { attempts: reconnectAttempts });
      return;
    }
    reconnectAttempts += 1;
    if (reconnectAttempts >= 4 && transportMode !== "sse") {
      startSSEFallback(endpoint);
    }
    const base = Math.min(10000, 200 * Math.pow(2, Math.min(reconnectAttempts - 1, 6)));
    const jitter = Math.floor(Math.random() * 200);
    reconnectTimer = setTimeout(function () {
      reconnectTimer = null;
      connectTransport();
    }, base + jitter);
  }

  function startSSEFallback(endpoint) {
    transportMode = "sse";
    if (sse || typeof EventSource === "undefined") {
      if (typeof EventSource === "undefined") transportMode = "http";
      return;
    }
    const ids = Array.from(components.keys()).join(",");
    sse = new EventSource(endpoint + "/sse?components=" + encodeURIComponent(ids));
    sse.addEventListener("live", function (ev) {
      try { handleServerEnvelope(JSON.parse(ev.data)); } catch (_) {}
    });
    sse.addEventListener("error", function () {
      // EventSource natively reconnects with Last-Event-ID; HTTP POST handles actions meanwhile
    });
  }

  async function sendHTTPAction(payload) {
    const endpoint = resolveEndpoint();
    const res = await fetch(endpoint + "/action", {
      method: "POST",
      headers: {
        "Content-Type": "application/json",
        "Accept": "application/json",
        "X-CSRF-Token": getCSRFToken()
      },
      credentials: "same-origin",
      body: JSON.stringify(payload)
    });
    const data = await res.json();
    if (Array.isArray(data)) {
      data.forEach(handleServerEnvelope);
    } else {
      handleServerEnvelope(data);
    }
  }

  function dispatchAction(rootEl, actionExpr, extraParams, triggerEl, explicitActionId) {
    const rec = getComponentRecord(rootEl);
    if (!rec) return null;

    const parsed = parseActionExpr(actionExpr);
    const params = Object.assign({}, parsed.params, extraParams || {});
    actionSeq += 1;
    const actionId = explicitActionId || (rec.id + "-" + Date.now() + "-" + actionSeq);
    const renderId = actionSeq;
    rec.lastRenderId = renderId;

    rootEl.setAttribute("aria-busy", "true");
    rootEl.setAttribute("data-live-busy", "true");
    if (triggerEl && triggerEl.hasAttribute("data-live-optimistic-text")) {
      triggerEl.textContent = triggerEl.getAttribute("data-live-optimistic-text");
    }

    const msg = {
      v: PROTOCOL_VERSION,
      type: "action",
      id: rec.id,
      component: rec.name,
      action: parsed.name,
      actionId: actionId,
      renderId: renderId,
      revision: rec.revision,
      snapshot: rec.snapshot,
      params: params,
      csrf: getCSRFToken()
    };

    emitLifecycle(rootEl, "live:action:start", { id: rec.id, action: parsed.name, actionId: actionId });

    if (ws && ws.readyState === WebSocket.OPEN && transportMode === "ws") {
      inflightActions.set(actionId, { msg: msg, rootEl: rootEl, attempts: 0, maxRetries: 3 });
      ws.send(JSON.stringify(msg));
    } else {
      sendHTTPAction(msg).catch(function () {
        rootEl.removeAttribute("aria-busy");
        rootEl.removeAttribute("data-live-busy");
      });
    }
    return actionId;
  }

  function parseActionExpr(expr) {
    const raw = (expr || "").trim();
    const openIdx = raw.indexOf("(");
    if (openIdx === -1 || !raw.endsWith(")")) {
      return { name: raw, params: {} };
    }
    const name = raw.slice(0, openIdx).trim();
    const inside = raw.slice(openIdx + 1, -1).trim();
    if (!inside) return { name: name, params: {} };
    try {
      const wrapped = JSON.parse("[" + inside.replace(/'/g, '"') + "]");
      if (wrapped.length === 1 && wrapped[0] && typeof wrapped[0] === "object" && !Array.isArray(wrapped[0])) {
        return { name: name, params: wrapped[0] };
      }
      return { name: name, params: { value: wrapped[0], args: wrapped } };
    } catch (_) {
      return { name: name, params: { value: inside.replace(/^['"]|['"]$/g, "") } };
    }
  }

  function findDirective(el, baseName) {
    if (!el || !el.attributes) return null;
    for (let i = 0; i < el.attributes.length; i++) {
      const a = el.attributes[i];
      for (const prefix of DIRECTIVE_PREFIXES) {
        const head = prefix + baseName;
        if (a.name === head || a.name.startsWith(head + ".")) {
          const mods = a.name.slice(head.length).split(".").filter(Boolean);
          return { attr: a.name, value: a.value, modifiers: mods };
        }
      }
    }
    return null;
  }

  function extractFormValues(form) {
    const out = {};
    const fd = new FormData(form);
    fd.forEach(function (val, key) {
      if (val instanceof File) return;
      if (Object.prototype.hasOwnProperty.call(out, key)) {
        if (!Array.isArray(out[key])) out[key] = [out[key]];
        out[key].push(val);
      } else {
        out[key] = val;
      }
    });
    form.querySelectorAll('input[type="checkbox"][name]').forEach(function (cb) {
      if (!fd.has(cb.name)) out[cb.name] = false;
    });
    return out;
  }

  async function handleFileUpload(inputEl, rootEl, fieldName) {
    if (!inputEl.files || inputEl.files.length === 0) return;
    const endpoint = resolveEndpoint();
    const fd = new FormData();
    for (let i = 0; i < inputEl.files.length; i++) {
      fd.append("files", inputEl.files[i]);
    }
    rootEl.setAttribute("aria-busy", "true");
    try {
      const res = await fetch(endpoint + "/upload", {
        method: "POST",
        headers: { "X-CSRF-Token": getCSRFToken() },
        credentials: "same-origin",
        body: fd
      });
      const data = await res.json();
      if (data && Array.isArray(data.files) && data.files.length > 0) {
        const refVal = inputEl.multiple ? data.files.map(function (f) { return f.ref; }) : data.files[0].ref;
        dispatchAction(rootEl, "$set", { field: fieldName, value: refVal }, inputEl);
      } else if (data && data.error) {
        pushToast({ title: "Upload error", message: data.error, tone: "danger", assertive: true });
      }
    } finally {
      rootEl.removeAttribute("aria-busy");
    }
  }

  // --- Delegated Browser Event Listeners ---
  document.addEventListener("compositionstart", function (ev) {
    if (ev.target) componingMap.set(ev.target, true);
  });
  document.addEventListener("compositionend", function (ev) {
    if (ev.target) {
      componingMap.set(ev.target, false);
      ev.target.dispatchEvent(new Event("input", { bubbles: true }));
    }
  });

  document.addEventListener("click", function (ev) {
    let target = ev.target instanceof Element ? ev.target : null;
    while (target && target !== document.body) {
      // Browser-local reactive directive (r-on:click / live:local)
      const localClick = target.getAttribute("r-on:click") || target.getAttribute("live:local") || target.getAttribute("data-live-local-click");
      if (localClick) {
        const root = findComponentRoot(target);
        const rec = root ? getComponentRecord(root) : null;
        if (rec) {
          ev.preventDefault();
          const parsed = parseActionExpr(localClick);
          if (parsed.name === "toggle" && parsed.params.value) {
            const k = String(parsed.params.value);
            mutateLocalState(rec, k, !rec.localState[k]);
          } else if (parsed.name === "set" && Array.isArray(parsed.params.args) && parsed.params.args.length >= 2) {
            mutateLocalState(rec, String(parsed.params.args[0]), parsed.params.args[1]);
          } else if (localClick.includes("=")) {
            const eq = localClick.indexOf("=");
            const lhs = localClick.slice(0, eq).trim();
            const rhs = localClick.slice(eq + 1).trim();
            mutateLocalState(rec, lhs, evalLocalExpr(rec.localState, rhs));
          }
          return;
        }
      }

      const dir = findDirective(target, "click");
      if (dir) {
        const root = findComponentRoot(target);
        if (!root) return;
        const confirmMsg = target.getAttribute("live:confirm") || target.getAttribute("data-live-confirm");
        if (confirmMsg && !window.confirm(confirmMsg)) {
          ev.preventDefault();
          return;
        }
        if (dir.modifiers.includes("prevent") || target.tagName === "A") ev.preventDefault();
        const extra = {};
        for (let i = 0; i < target.attributes.length; i++) {
          const a = target.attributes[i];
          if (a.name.startsWith("data-live-param-")) {
            extra[a.name.slice("data-live-param-".length)] = a.value;
          }
        }
        dispatchAction(root, dir.value, extra, target);
        return;
      }
      target = target.parentElement;
    }
  });

  document.addEventListener("submit", function (ev) {
    const form = ev.target instanceof HTMLFormElement ? ev.target : null;
    if (!form) return;
    const dir = findDirective(form, "submit");
    if (!dir) return;
    const root = findComponentRoot(form);
    if (!root) return;
    ev.preventDefault();
    form.querySelectorAll("[data-live-dirty]").forEach(function (inp) {
      delete inp.dataset.liveDirty;
    });
    const values = extractFormValues(form);
    values.__focusInvalid = true;
    dispatchAction(root, dir.value, values, form);
  });

  function readControlValue(el) {
    if (el.type === "checkbox") return el.checked;
    if (el.type === "number" || el.type === "range") return el.value === "" ? "" : Number(el.value);
    return el.value;
  }

  document.addEventListener("input", function (ev) {
    const el = ev.target;
    if (!(el instanceof HTMLElement)) return;
    if (componingMap.get(el)) return;

    if (el instanceof HTMLInputElement || el instanceof HTMLTextAreaElement || el instanceof HTMLSelectElement) {
      el.dataset.liveDirty = "true";
    }

    // Clear aria-invalid immediately once fixed per Modern Web Guidance
    if (el.hasAttribute("aria-invalid") && (!el.willValidate || el.validity.valid)) {
      el.removeAttribute("aria-invalid");
    }

    const root = findComponentRoot(el);
    if (!root) return;

    const localModel = el.getAttribute("r-model") || el.getAttribute("data-live-local-model");
    if (localModel) {
      const rec = getComponentRecord(root);
      if (rec) mutateLocalState(rec, localModel, readControlValue(el));
    }

    const modelDir = findDirective(el, "model");
    const inputDir = findDirective(el, "input");
    const dir = modelDir || inputDir;
    if (!dir) return;
    if (dir.modifiers.includes("lazy") || dir.modifiers.includes("blur")) return;

    const action = modelDir ? "$set" : dir.value;
    const payload = modelDir ? { field: dir.value, value: readControlValue(el) } : { value: readControlValue(el) };

    const debMod = dir.modifiers.find(function (m) { return m.startsWith("debounce"); });
    const thrMod = dir.modifiers.find(function (m) { return m.startsWith("throttle"); });
    const msMod = dir.modifiers.find(function (m) { return /^\d+ms$/.test(m); });
    const waitMs = msMod ? parseInt(msMod, 10) : 200;

    if (debMod) {
      const key = (root.id || "") + ":" + (el.name || dir.value);
      clearTimeout(debouncers.get(key));
      debouncers.set(key, setTimeout(function () {
        dispatchAction(root, action, payload, el);
      }, waitMs));
      return;
    }
    if (thrMod) {
      const key = (root.id || "") + ":" + (el.name || dir.value);
      if (throttlers.get(key)) return;
      throttlers.set(key, true);
      dispatchAction(root, action, payload, el);
      setTimeout(function () { throttlers.delete(key); }, waitMs);
      return;
    }

    dispatchAction(root, action, payload, el);
  });

  document.addEventListener("change", function (ev) {
    const el = ev.target;
    if (!(el instanceof HTMLElement)) return;
    const root = findComponentRoot(el);
    if (!root) return;

    const uploadDir = findDirective(el, "upload");
    if (uploadDir && el instanceof HTMLInputElement && el.type === "file") {
      handleFileUpload(el, root, uploadDir.value);
      return;
    }

    const modelDir = findDirective(el, "model");
    if (modelDir && (modelDir.modifiers.includes("lazy") || modelDir.modifiers.includes("blur") || el.tagName === "SELECT" || el.type === "checkbox" || el.type === "radio")) {
      dispatchAction(root, "$set", { field: modelDir.value, value: readControlValue(el) }, el);
      return;
    }

    const changeDir = findDirective(el, "change");
    if (changeDir) {
      dispatchAction(root, changeDir.value, { value: readControlValue(el) }, el);
    }
  });

  document.addEventListener("focusout", function (ev) {
    const el = ev.target;
    if (!(el instanceof HTMLInputElement || el instanceof HTMLTextAreaElement || el instanceof HTMLSelectElement)) return;
    if (el.matches(":user-invalid")) {
      el.setAttribute("aria-invalid", "true");
    }
  });

  document.addEventListener("keydown", function (ev) {
    const el = ev.target;
    if (!(el instanceof HTMLElement)) return;
    const dir = findDirective(el, "keydown");
    if (!dir) return;
    const root = findComponentRoot(el);
    if (!root) return;
    const keyLower = (ev.key || "").toLowerCase();
    if (dir.modifiers.length > 0 && !dir.modifiers.includes(keyLower)) return;
    if (dir.modifiers.includes("prevent")) ev.preventDefault();
    dispatchAction(root, dir.value, { key: ev.key, value: readControlValue(el) }, el);
  });

  function boot() {
    ensureLiveRegions();
    scanComponents();
    connectTransport();
  }

  if (document.readyState === "loading") {
    document.addEventListener("DOMContentLoaded", boot, { once: true });
  } else {
    boot();
  }

  window.RawGoLive = {
    version: PROTOCOL_VERSION,
    scan: scanComponents,
    dispatch: dispatchAction,
    announce: announceStatus,
    toast: pushToast,
    reconnect: connectTransport,
    getLocalState: function (id) {
      const rec = components.get(id);
      return rec ? rec.localState : null;
    },
    setLocalState: function (id, key, val) {
      const rec = components.get(id);
      if (rec) mutateLocalState(rec, key, val);
    }
  };
})();
`
