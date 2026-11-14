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
[data-live-component] :where(a:any-link, button, input, select, textarea, summary, [role="treeitem"], [data-live-treegrid-cell]):focus-visible {
  outline: 3px solid var(--live-focus);
  outline-offset: 3px;
}

[data-live-component] :where(button, [role="button"], input[type="submit"], select, [data-live-treegrid-cell]) {
  min-block-size: 24px;
  min-inline-size: 24px;
}

@media (pointer: coarse) {
  [data-live-component] :where(button, [role="button"], input[type="submit"], select, [data-live-treegrid-cell]) {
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

/* Native <dialog> top-layer styling (display scoped to [open]; overscroll contained) */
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
dialog.live-dialog[open] {
  display: block;
}
dialog.live-dialog:modal {
  overscroll-behavior: contain;
}
dialog.live-dialog::backdrop {
  background: rgb(0 0 0 / 0.5);
  backdrop-filter: blur(2px);
  overflow: hidden;
  overscroll-behavior: contain;
}

/* WAI-ARIA treegrid container & selected cell highlight */
.live-treegrid-wrapper {
  container-type: inline-size;
  overflow-x: auto;
}
[role="treegrid"] [data-live-treegrid-cell][aria-selected="true"] {
  background-color: color-mix(in srgb, var(--live-accent) 12%, transparent);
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

/* Heliosphere v1.2: Registered custom properties for scroll-driven tablist edge fades */
@property --live-tab-fade-start {
  syntax: "<length>";
  inherits: false;
  initial-value: 0px;
}
@property --live-tab-fade-end {
  syntax: "<length>";
  inherits: false;
  initial-value: 0px;
}
@keyframes live-reveal-tab-fade-start {
  to { --live-tab-fade-start: var(--live-tab-fade-size); }
}
@keyframes live-hide-tab-fade-end {
  from { --live-tab-fade-end: var(--live-tab-fade-size); }
}

/* Heliosphere v1.2: Non-modal <dialog popover> inspector & @supports CSS Anchor Positioning */
dialog.live-inspector-popover:is(:popover-open, .\:popover-open) {
  display: grid;
  gap: 0.45rem;
  padding: 0.85rem 1rem;
  border-radius: 0.625rem;
  border: 1px solid var(--live-border);
  background: var(--live-surface);
  color: var(--live-text);
  min-inline-size: min(19rem, 90vw);
  max-inline-size: 24rem;
  box-shadow: 0 12px 28px rgb(15 23 42 / 0.18);
  z-index: 40;
}
@supports (position-area: block-end) {
  dialog.live-inspector-popover {
    inset: auto;
    margin: 0.35rem 0 0 0;
    position-area: block-end span-inline-end;
    position-try-fallbacks: flip-block, flip-inline, flip-block flip-inline;
  }
}
.live-inspector-popover-header {
  display: flex;
  justify-content: space-between;
  align-items: center;
  gap: 0.5rem;
}
.live-inspector-dl {
  margin: 0;
  display: grid;
  gap: 0.3rem;
  font-size: 0.82rem;
}
.live-inspector-dl-row {
  display: flex;
  justify-content: space-between;
  gap: 0.75rem;
  border-block-end: 1px dashed var(--live-border);
  padding-block-end: 0.2rem;
}
.live-inspector-dl-row dt {
  color: var(--live-muted);
}
.live-inspector-dl-row dd {
  margin: 0;
  font-family: ui-monospace, monospace;
  font-weight: 600;
}
.live-inspector-actions {
  display: flex;
  flex-wrap: wrap;
  gap: 0.4rem;
  margin-block-start: 0.25rem;
}

/* Heliosphere v1.2: Accessible single-row tablist + until-found tabpanels */
.live-tablist {
  display: flex;
  flex-wrap: nowrap;
  overflow-x: auto;
  scroll-snap-type: inline proximity;
  scroll-padding-inline: 2.5rem;
  interpolate-size: allow-keywords;
  border-block-end: 1px solid var(--live-border);
  --live-tab-fade-size: 2.5rem;
  --live-tab-fade-dir: right;
  --live-tab-fade-start-pos: 0;
  --live-tab-fade-end-pos: 100%;
  mask:
    linear-gradient(black, black) no-clip subtract,
    linear-gradient(to var(--live-tab-fade-dir), black, transparent) var(--live-tab-fade-start-pos) 0 / var(--live-tab-fade-start) 100% no-repeat no-clip,
    linear-gradient(to var(--live-tab-fade-dir), transparent, black) var(--live-tab-fade-end-pos) 0 / var(--live-tab-fade-end) 100% no-repeat no-clip;
  animation: live-reveal-tab-fade-start linear both, live-hide-tab-fade-end linear both;
  animation-timeline: scroll(self inline);
  animation-range: 0 var(--live-tab-fade-size), calc(100% - var(--live-tab-fade-size)) 100%;
}
.live-tablist:dir(rtl) {
  --live-tab-fade-dir: left;
  --live-tab-fade-start-pos: 100%;
  --live-tab-fade-end-pos: 0;
}
.live-tab[role="tab"] {
  position: relative;
  flex: 0 1 auto;
  min-inline-size: 5rem;
  scroll-snap-align: start;
  background: transparent;
  border: none;
  padding: 0.55rem 0.85rem;
  color: var(--live-muted);
  cursor: pointer;
  display: inline-flex;
  align-items: center;
  gap: 0.4rem;
}
.live-tab[role="tab"] .live-tab-label {
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.live-tab[role="tab"] .live-tab-badge {
  font-size: 0.72rem;
  font-family: ui-monospace, monospace;
  padding: 0.08rem 0.35rem;
  border-radius: 999px;
  border: 1px solid var(--live-border);
}
.live-tab[role="tab"][aria-selected="true"] {
  color: var(--live-accent);
  min-inline-size: max-content;
}
.live-tab[role="tab"][aria-selected="true"]::after {
  content: "";
  position: absolute;
  inset: auto 0 0;
  border-block-end: 3px solid var(--live-accent);
}
@media (prefers-reduced-motion: no-preference) {
  .live-tab[role="tab"] {
    transition: min-inline-size 160ms ease, color 120ms ease;
  }
}
.live-tabpanels {
  display: grid;
}
.live-tabpanel {
  grid-area: 1 / 1;
}
.live-tabpanel-inner {
  padding: 0.85rem;
  margin-block-start: 0.5rem;
  border: 1px solid var(--live-border);
  border-radius: 0.5rem;
  background: var(--live-surface);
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
  const getEndpoint = resolveEndpoint;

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

  // Native <dialog closedby="any"> light-dismiss & returnValue lifecycle
  function isOutsideDialogBounds(ev, dialog) {
    const r = dialog.getBoundingClientRect();
    return ev.clientX < r.left || ev.clientX > r.right || ev.clientY < r.top || ev.clientY > r.bottom;
  }

  function upgradeDialogs(scope) {
    const dialogs = (scope || document).querySelectorAll("dialog");
    dialogs.forEach(function (dialog) {
      if (!dialog.__liveDialogBound) {
        dialog.__liveDialogBound = true;
        dialog.addEventListener("close", function () {
          const outcome = dialog.returnValue;
          emitLifecycle(dialog, "live:dialog:close", { id: dialog.id || "", returnValue: outcome });
          dialog.returnValue = "";
        });
        if (!("closedBy" in HTMLDialogElement.prototype) && dialog.getAttribute("closedby") === "any") {
          let pressedOutside = false;
          dialog.addEventListener("pointerdown", function (ev) {
            pressedOutside = isOutsideDialogBounds(ev, dialog);
          });
          dialog.addEventListener("pointerup", function (ev) {
            if (pressedOutside && isOutsideDialogBounds(ev, dialog)) {
              dialog.close("dismiss");
            }
            pressedOutside = false;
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

  function invokeDeclarativeCommandFallback(btn) {
    if (!(btn instanceof HTMLButtonElement)) return false;
    if ("commandForElement" in HTMLButtonElement.prototype) return false;
    const cmd = (btn.getAttribute("command") || "").trim().toLowerCase();
    const targetId = (btn.getAttribute("commandfor") || "").trim();
    if (!cmd || !targetId) return false;
    const targetEl = document.getElementById(targetId);
    if (!targetEl) return false;
    if (cmd === "show-modal" && typeof targetEl.showModal === "function") {
      if (!targetEl.open) targetEl.showModal();
      return true;
    }
    if (cmd === "close" && typeof targetEl.close === "function") {
      if (targetEl.open) targetEl.close(btn.value || "");
      return true;
    }
    if (cmd === "toggle-popover" && typeof targetEl.togglePopover === "function") {
      targetEl.togglePopover();
      return true;
    }
    return false;
  }

  // Heliosphere v1.2: Popover feature-detected fallback & focus restoration on internal close
  function invokePopoverTargetSupport(btn) {
    if (!(btn instanceof HTMLButtonElement)) return false;
    const targetId = (btn.getAttribute("popovertarget") || "").trim();
    if (!targetId) return false;
    const targetEl = document.getElementById(targetId);
    if (!targetEl) return false;
    const action = (btn.getAttribute("popovertargetaction") || "toggle").trim().toLowerCase();

    if (Object.hasOwn(HTMLElement.prototype, "popover")) {
      // When closing a popover via an internal close button, return focus to its external trigger
      if (action === "hide" && targetEl.contains(btn)) {
        queueMicrotask(function () {
          const trigger = document.querySelector('[popovertarget="' + targetId + '"]:not([popovertargetaction="hide"])');
          if (trigger instanceof HTMLElement) trigger.focus();
        });
      }
      return false;
    }

    // Fallback when HTMLElement.prototype lacks native popover (uses attributes/classes, never IDL .popover)
    const isOpen = targetEl.classList.contains(":popover-open");
    const shouldOpen = action === "show" ? true : (action === "hide" ? false : !isOpen);
    if (shouldOpen) {
      targetEl.setAttribute("open", "");
      targetEl.classList.add(":popover-open");
    } else {
      targetEl.removeAttribute("open");
      targetEl.classList.remove(":popover-open");
      if (targetEl.contains(btn)) {
        const trigger = document.querySelector('[popovertarget="' + targetId + '"]:not([popovertargetaction="hide"])');
        if (trigger instanceof HTMLElement) trigger.focus();
      }
    }
    return true;
  }

  // Heliosphere v1.2: Workbench tablist + hidden="until-found" beforematch synchronization
  function activateWorkbenchTab(tabsRoot, nextTab, dispatchServer) {
    if (!tabsRoot || !(nextTab instanceof HTMLElement)) return;
    const tabs = Array.from(tabsRoot.querySelectorAll('[role="tab"][data-live-tab-id]'));
    const panels = Array.from(tabsRoot.querySelectorAll('[role="tabpanel"][data-live-tabpanel]'));
    const wantedId = nextTab.getAttribute("data-live-tab-id") || "";
    tabs.forEach(function (tab) {
      const sel = tab === nextTab;
      tab.setAttribute("aria-selected", sel ? "true" : "false");
      tab.setAttribute("tabindex", sel ? "0" : "-1");
      tab.toggleAttribute("focusgroupstart", sel);
    });
    panels.forEach(function (panel) {
      const match = (panel.getAttribute("data-live-tabpanel") || "") === wantedId;
      if (match) {
        panel.removeAttribute("hidden");
        panel.setAttribute("tabindex", "0");
      } else {
        panel.setAttribute("hidden", "until-found");
        panel.removeAttribute("tabindex");
      }
    });
    if (typeof nextTab.scrollIntoView === "function") {
      try {
        nextTab.scrollIntoView({ block: "nearest", inline: "nearest", container: "nearest" });
      } catch (_) {
        nextTab.scrollIntoView({ block: "nearest", inline: "nearest" });
      }
    }
    if (dispatchServer) {
      const actName = tabsRoot.getAttribute("data-live-tab-action") || "";
      const compRoot = findComponentRoot(tabsRoot);
      if (actName && compRoot) {
        dispatchAction(compRoot, actName, { tabId: wantedId }, nextTab);
      }
    }
  }

  document.addEventListener("beforematch", function (ev) {
    const target = ev.target instanceof Element ? ev.target : null;
    if (!target) return;
    const panel = target.closest('[role="tabpanel"][data-live-tabpanel]');
    if (!panel) return;
    const tabsRoot = panel.closest("[data-live-tabs]");
    if (!tabsRoot) return;
    const tabId = panel.getAttribute("data-live-tabpanel") || "";
    const matchedTab = tabsRoot.querySelector('[role="tab"][data-live-tab-id="' + CSS.escape(tabId) + '"]');
    if (matchedTab instanceof HTMLElement) {
      activateWorkbenchTab(tabsRoot, matchedTab, true);
    }
  });

  // --- Keyed DOM Morphing Engine ---
  function getNodeKey(node) {
    if (!node || node.nodeType !== 1) return "";
    return (
      node.getAttribute("data-live-key") ||
      node.getAttribute("raw:key") ||
      node.getAttribute("wire:key") ||
      node.id ||
      node.getAttribute("data-testid") ||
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
    const targetKeys = new Set();
    for (let n = targetParent.firstChild; n; n = n.nextSibling) {
      if (n.nodeType === 1) {
        const k = getNodeKey(n);
        if (k) targetKeys.add(k);
      }
    }

    const existingByKey = new Map();
    for (let n = parent.firstChild; n; n = n.nextSibling) {
      if (n.nodeType === 1) {
        const k = getNodeKey(n);
        if (k && targetKeys.has(k)) existingByKey.set(k, n);
      }
    }

    let curNode = parent.firstChild;
    let targetNode = targetParent.firstChild;

    while (targetNode) {
      const nextTarget = targetNode.nextSibling;
      const targetKey = targetNode.nodeType === 1 ? getNodeKey(targetNode) : "";

      // Remove any current keyed elements that no longer exist in targetParent
      while (curNode && curNode.nodeType === 1) {
        const ck = getNodeKey(curNode);
        if (ck && !targetKeys.has(ck) && !isIgnored(curNode)) {
          const toRemove = curNode;
          curNode = curNode.nextSibling;
          parent.removeChild(toRemove);
        } else {
          break;
        }
      }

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
        if (curKey && existingByKey.has(curKey)) {
          const clone = targetNode.cloneNode(true);
          parent.insertBefore(clone, curNode);
        } else if (
          curNode.nodeType === 1 &&
          targetNode.nodeType === 1 &&
          curNode.tagName !== targetNode.tagName &&
          nextTarget &&
          nextTarget.nodeType === 1 &&
          nextTarget.tagName === curNode.tagName
        ) {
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
    if (!stream || (!stream.target && !stream.streamId)) return;
    let target = null;
    if (stream.streamId) {
      target =
        (rootEl && rootEl.querySelector('[data-live-stream-id="' + stream.streamId + '"]')) ||
        document.querySelector('[data-live-stream-id="' + stream.streamId + '"]');
    }
    if (!target && stream.target) {
      target = (rootEl && rootEl.querySelector(stream.target)) || document.querySelector(stream.target);
    }
    if (!target) return;
    const mode = stream.mode || "append";
    if (mode === "delta") {
      target.insertAdjacentHTML("beforeend", stream.html || "");
      if (stream.done) {
        target.setAttribute("data-live-stream-done", "true");
      } else {
        target.setAttribute("data-live-stream-done", "false");
      }
      emitLifecycle(target, "live:stream-delta", {
        streamId: stream.streamId || "",
        done: Boolean(stream.done),
        meta: stream.meta || null
      });
      return;
    }
    if (mode === "delete") {
      if (!stream.itemId) return;
      const itemEl =
        target.querySelector("#" + CSS.escape(stream.itemId)) ||
        target.querySelector('[data-stream-id="' + stream.itemId + '"]') ||
        target.querySelector('[data-key="' + stream.itemId + '"]');
      if (itemEl && itemEl.parentNode === target) {
        target.removeChild(itemEl);
      }
      return;
    }
    if (mode === "replace") {
      target.innerHTML = stream.html || "";
    } else if (stream.itemId) {
      const existing =
        target.querySelector("#" + CSS.escape(stream.itemId)) ||
        target.querySelector('[data-stream-id="' + stream.itemId + '"]');
      if (existing) {
        const tpl = document.createElement("template");
        tpl.innerHTML = (stream.html || "").trim();
        if (tpl.content.firstElementChild) {
          morphElement(existing, tpl.content.firstElementChild);
        }
      } else if (mode === "prepend") {
        target.insertAdjacentHTML("afterbegin", stream.html || "");
      } else {
        target.insertAdjacentHTML("beforeend", stream.html || "");
      }
    } else if (mode === "prepend") {
      target.insertAdjacentHTML("afterbegin", stream.html || "");
    } else {
      target.insertAdjacentHTML("beforeend", stream.html || "");
    }
    const limit = Number(stream.limit || 0);
    if (limit > 0) {
      while (target.children.length > limit) {
        if (mode === "prepend") {
          target.removeChild(target.lastElementChild);
        } else {
          target.removeChild(target.firstElementChild);
        }
      }
    }
  }

  // --- Transport, Reactive Local State & Runtime Manager ---
  const components = new Map(); // componentId -> state record
  const customHooks = new Map(); // hookName -> { mounted?, updated?, destroyed? }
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
    if (!el) return null;
    const direct = el.closest("[data-live-component], [raw\\:live]");
    if (direct) return direct;
    const portal = el.closest("[data-live-owner]");
    if (portal) {
      const ownerId = portal.getAttribute("data-live-owner");
      if (ownerId) {
        return document.querySelector('[data-live-id="' + CSS.escape(ownerId) + '"]');
      }
    }
    return null;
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

  function isPermanentElement(el) {
    if (!el || typeof el.closest !== "function") return false;
    return Boolean(el.closest("[data-sdspa-permanent], [data-rn-permanent], [raw\\:permanent], [wire\\:permanent]"));
  }

  function registerHook(name, spec) {
    if (!name || !spec || typeof spec !== "object") return;
    customHooks.set(String(name), spec);
  }

  function onComponentCleanup(idOrEl, fn) {
    if (typeof fn !== "function") return function () {};
    let rec = null;
    if (typeof idOrEl === "string") {
      rec = components.get(idOrEl) || null;
    } else if (idOrEl && typeof idOrEl.getAttribute === "function") {
      const root = findComponentRoot(idOrEl) || idOrEl;
      const cid = root.getAttribute("data-live-id") || root.getAttribute("raw:id") || root.id;
      if (cid) rec = components.get(cid) || null;
    }
    if (!rec) return function () {};
    if (!Array.isArray(rec.cleanups)) rec.cleanups = [];
    rec.cleanups.push(fn);
    return function () {
      const idx = rec.cleanups.indexOf(fn);
      if (idx >= 0) rec.cleanups.splice(idx, 1);
    };
  }

  function sendUnmount(id) {
    if (!id || !ws || ws.readyState !== WebSocket.OPEN) return false;
    ws.send(JSON.stringify({
      v: PROTOCOL_VERSION,
      type: "unmount",
      id: id,
      csrf: getCSRFToken()
    }));
    return true;
  }

  function unmountComponent(rec, notifyServer) {
    if (!rec || !rec.id) return false;
    const existed = components.delete(rec.id);
    if (!existed && rec.unmounted) return false;
    rec.unmounted = true;

    if (rec.el && pollTimers.has(rec.el)) {
      clearInterval(pollTimers.get(rec.el));
      pollTimers.delete(rec.el);
    }
    if (typeof rec.reactiveDispose === "function") {
      try { rec.reactiveDispose(); } catch (_) {}
      rec.reactiveDispose = null;
    }
    if (Array.isArray(rec.cleanups)) {
      for (let i = rec.cleanups.length - 1; i >= 0; i--) {
        try { rec.cleanups[i](rec); } catch (_) {}
      }
      rec.cleanups.length = 0;
    }
    if (rec.hookInstance && typeof rec.hookInstance.destroyed === "function") {
      try { rec.hookInstance.destroyed.call(rec.hookInstance, rec.el, rec); } catch (_) {}
      rec.hookInstance = null;
    }
    debouncers.forEach(function (timer, key) {
      if (String(key).indexOf(rec.id + ":") === 0) {
        clearTimeout(timer);
        debouncers.delete(key);
      }
    });
    throttlers.forEach(function (_, key) {
      if (String(key).indexOf(rec.id + ":") === 0) {
        throttlers.delete(key);
      }
    });
    inflightActions.forEach(function (entry, actId) {
      if (entry && (entry.rootEl === rec.el || (entry.msg && entry.msg.id === rec.id))) {
        inflightActions.delete(actId);
      }
    });
    if (typeof document.querySelectorAll === "function") {
      const ownerSel = '[data-live-owner="' + (typeof CSS !== "undefined" && typeof CSS.escape === "function" ? CSS.escape(rec.id) : rec.id.replace(/"/g, '\\"')) + '"]';
      document.querySelectorAll(ownerSel).forEach(function (portalEl) {
        if (portalEl && portalEl.parentNode) portalEl.parentNode.removeChild(portalEl);
      });
    }
    if (notifyServer !== false && rec.mountedOnSocket) {
      sendUnmount(rec.id);
    }
    rec.mountedOnSocket = false;
    emitLifecycle(rec.el || document, "live:unmounted", { id: rec.id, component: rec.name, revision: rec.revision });
    emitLifecycle(rec.el || document, "raw:unmounted", { id: rec.id, component: rec.name, revision: rec.revision });
    return true;
  }

  function unmountSubtree(containerEl) {
    if (!containerEl) return 0;
    if (isPermanentElement(containerEl)) return 0;
    const toUnmount = new Set();
    if (typeof containerEl.matches === "function" && containerEl.matches("[data-live-id], [data-live-component], [raw\\:live]")) {
      const selfId = containerEl.getAttribute("data-live-id") || containerEl.getAttribute("raw:id") || containerEl.id;
      if (selfId && components.has(selfId)) toUnmount.add(components.get(selfId));
    }
    if (typeof containerEl.querySelectorAll === "function") {
      containerEl.querySelectorAll("[data-live-id], [data-live-component], [raw\\:live]").forEach(function (el) {
        if (isPermanentElement(el)) return;
        const cid = el.getAttribute("data-live-id") || el.getAttribute("raw:id") || el.id;
        if (cid && components.has(cid)) {
          toUnmount.add(components.get(cid));
        }
      });
    }
    components.forEach(function (rec) {
      if (rec && rec.el && typeof containerEl.contains === "function" && containerEl.contains(rec.el) && !isPermanentElement(rec.el)) {
        toUnmount.add(rec);
      }
    });
    let count = 0;
    toUnmount.forEach(function (rec) {
      if (unmountComponent(rec, true)) count += 1;
    });
    return count;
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
        unmounted: false,
        cleanups: [],
        hookInstance: null,
        localState: parseLocalStateAttr(rootEl),
      };
      components.set(id, rec);
      initComponentReactiveScope(rec);
      const hookName = rootEl.getAttribute("data-live-hook") || "";
      if (hookName && customHooks.has(hookName)) {
        const spec = customHooks.get(hookName);
        rec.hookInstance = Object.assign({ el: rootEl, id: id }, spec);
        if (typeof rec.hookInstance.mounted === "function") {
          try { rec.hookInstance.mounted.call(rec.hookInstance, rootEl, rec); } catch (_) {}
        }
      }
      emitLifecycle(rootEl, "live:mounted", { id: id, component: name, revision: rec.revision });
      emitLifecycle(rootEl, "raw:mounted", { id: id, component: name, revision: rec.revision });
    } else {
      rec.el = rootEl;
      initComponentReactiveScope(rec);
      syncLocalReactiveDOM(rec);
      if (rec.hookInstance && typeof rec.hookInstance.updated === "function") {
        try { rec.hookInstance.updated.call(rec.hookInstance, rootEl, rec); } catch (_) {}
      }
    }
    return rec;
  }

  const observedIntersects = new WeakSet();
  function setupIntersectionObservers(rootEl) {
    if (typeof IntersectionObserver === "undefined" || !rootEl) return;
    rootEl.querySelectorAll("[data-live-intersect]").forEach(function (el) {
      if (observedIntersects.has(el)) return;
      observedIntersects.add(el);
      const act = el.getAttribute("data-live-intersect");
      if (!act) return;
      const once = el.getAttribute("data-live-intersect-once") === "true";
      const margin = el.getAttribute("data-live-intersect-margin") || "0px";
      const thresh = Number(el.getAttribute("data-live-intersect-threshold") || "0.1");
      const obs = new IntersectionObserver(function (entries) {
        entries.forEach(function (entry) {
          if (entry.isIntersecting) {
            const compRoot = findComponentRoot(el);
            if (compRoot) dispatchAction(compRoot, act, {}, el);
            if (once) obs.unobserve(el);
          }
        });
      }, { rootMargin: margin, threshold: thresh });
      obs.observe(el);
    });
  }

  function scanComponents() {
    // Auto-clean detached [data-live-id] component records so orphaned nodes never leak timers or server subscriptions
    const detached = [];
    components.forEach(function (rec) {
      const connected = rec && rec.el && (typeof rec.el.isConnected === "boolean" ? rec.el.isConnected : (document.documentElement && document.documentElement.contains(rec.el)));
      if (!connected) {
        detached.push(rec);
      }
    });
    detached.forEach(function (rec) {
      unmountComponent(rec, true);
    });

    document.querySelectorAll("[data-live-component], [raw\\:live]").forEach(function (el) {
      const rec = getComponentRecord(el);
      if (rec && ws && ws.readyState === WebSocket.OPEN && !rec.mountedOnSocket) {
        sendMount(rec);
      }
      setupPolling(el);
      setupIntersectionObservers(el);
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
      const doMorph = function () {
        applyPatchToRoot(rec.el, env.html || "", env.targets);
        syncLocalReactiveDOM(rec);
        scanComponents();
        emitLifecycle(rec.el, "live:updated", { id: rec.id, component: rec.name, revision: rec.revision });
        emitLifecycle(rec.el, "raw:updated", { id: rec.id, component: rec.el, revision: rec.revision });
      };
      const vt = env.effects && env.effects.viewTransition;
      const reducedMotion = typeof window.matchMedia === "function" && window.matchMedia("(prefers-reduced-motion: reduce)").matches;
      if (vt && !reducedMotion && typeof document.startViewTransition === "function") {
        document.startViewTransition(doMorph);
      } else {
        doMorph();
      }
    }

    if (env.type === "ack" && env.status === "duplicate_ignored" && env.html && rec && rec.el) {
      applyPatchToRoot(rec.el, env.html, env.targets);
      syncLocalReactiveDOM(rec);
      scanComponents();
      emitLifecycle(rec.el, "live:updated", { id: rec.id, component: rec.name, revision: rec.revision, deduplicated: true });
    }

    if (env.type === "ack") {
      if (env.actionId && optimisticRollbacks.has(env.actionId)) {
        const undoFn = optimisticRollbacks.get(env.actionId);
        optimisticRollbacks.delete(env.actionId);
        if ((env.status === "error" || env.status === "validation_failed") && typeof undoFn === "function") {
          undoFn();
          emitLifecycle(rec ? rec.el : document, "live:optimistic:rollback", { id: env.id, actionId: env.actionId, status: env.status });
        }
      }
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
    if (env.type === "cursor_diff" && env.cursor) {
      renderCollaboratorCursors(env.cursor);
      emitLifecycle(document, "live:cursor", env.cursor);
    }
    if (env.type === "outbox_ack") {
      emitLifecycle(document, "live:outbox:synced", { results: env.outboxResults || [], sequence: env.sequence });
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

  function applyTeleportEffect(tp) {
    if (!tp || !tp.target || !tp.portalId) return;
    const host = document.querySelector(tp.target) || document.body;
    const domId = "live-portal-" + tp.portalId;
    let portalEl = document.getElementById(domId);
    if (tp.mode === "remove") {
      if (portalEl && portalEl.parentNode) portalEl.parentNode.removeChild(portalEl);
      return;
    }
    if (!portalEl) {
      portalEl = document.createElement("div");
      portalEl.id = domId;
      portalEl.setAttribute("data-live-portal", tp.portalId);
      host.appendChild(portalEl);
    }
    if (tp.ownerId) {
      portalEl.setAttribute("data-live-owner", tp.ownerId);
    }
    portalEl.innerHTML = tp.html || "";
  }

  function triggerDownloadEffect(dl) {
    if (!dl || !dl.url) return;
    const a = document.createElement("a");
    a.href = dl.url;
    if (dl.filename) a.setAttribute("download", dl.filename);
    a.style.display = "none";
    document.body.appendChild(a);
    try { a.click(); } catch (_) {}
    setTimeout(function () {
      if (a.parentNode) a.parentNode.removeChild(a);
    }, 250);
    emitLifecycle(document, "live:download", dl);
  }

  function runSideEffects(scopeEl, effects) {
    if (Array.isArray(effects.streams)) {
      effects.streams.forEach(function (st) { applyStreamEffect(scopeEl, st); });
    }
    if (Array.isArray(effects.teleports)) {
      effects.teleports.forEach(applyTeleportEffect);
    }
    if (Array.isArray(effects.downloads)) {
      effects.downloads.forEach(triggerDownloadEffect);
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
    if (effects.patchUrl && typeof window.history !== "undefined") {
      if (effects.replaceUrl) {
        window.history.replaceState({ liveUrl: effects.patchUrl }, "", effects.patchUrl);
      } else {
        window.history.pushState({ liveUrl: effects.patchUrl }, "", effects.patchUrl);
      }
    }
    if (effects.navigate) {
      liveNavigate(effects.navigate, { replace: Boolean(effects.replaceUrl) });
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
    sse.addEventListener("session_expired", function (ev) {
      sessionExpired = true;
      try { sse.close(); } catch (_) {}
      sse = null;
      let detail = { errorCode: "session_expired" };
      try {
        if (ev && ev.data) detail = Object.assign(detail, JSON.parse(ev.data));
      } catch (_) {}
      emitLifecycle(document, "live:session_expired", detail);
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

  const optimisticRollbacks = new Map();
  const activeRoomCursors = new Map();

  function applyOptimisticMutation(rootEl, triggerEl, actionId) {
    if (!triggerEl) return;
    const targetSel = triggerEl.getAttribute("data-live-optimistic-target");
    const targetEl = (targetSel && rootEl) ? (rootEl.querySelector(targetSel) || triggerEl) : triggerEl;
    if (!targetEl) return;

    const origText = targetEl.textContent;
    const origClass = targetEl.className;
    const restoredAttrs = [];
    let mutated = false;

    const rawSpec = triggerEl.getAttribute("data-live-optimistic");
    if (rawSpec) {
      try {
        const spec = JSON.parse(rawSpec);
        const specTarget = (spec.target && rootEl) ? (rootEl.querySelector(spec.target) || targetEl) : targetEl;
        const sOrigText = specTarget.textContent;
        const sOrigClass = specTarget.className;
        if (spec.text) { specTarget.textContent = spec.text; mutated = true; }
        if (spec.addClass) { specTarget.classList.add(spec.addClass); mutated = true; }
        if (spec.removeClass) { specTarget.classList.remove(spec.removeClass); mutated = true; }
        if (spec.setAttrs && typeof spec.setAttrs === "object") {
          Object.keys(spec.setAttrs).forEach(function (k) {
            restoredAttrs.push({ el: specTarget, k: k, v: specTarget.getAttribute(k) });
            specTarget.setAttribute(k, spec.setAttrs[k]);
            mutated = true;
          });
        }
        if (mutated) {
          optimisticRollbacks.set(actionId, function () {
            specTarget.textContent = sOrigText;
            specTarget.className = sOrigClass;
            restoredAttrs.forEach(function (a) {
              if (a.v === null) a.el.removeAttribute(a.k);
              else a.el.setAttribute(a.k, a.v);
            });
          });
        }
        return;
      } catch (_) {}
    }

    if (triggerEl.hasAttribute("data-live-optimistic-text")) {
      targetEl.textContent = triggerEl.getAttribute("data-live-optimistic-text");
      mutated = true;
    }
    if (triggerEl.hasAttribute("data-live-optimistic-class")) {
      targetEl.classList.add(triggerEl.getAttribute("data-live-optimistic-class"));
      mutated = true;
    }
    if (mutated) {
      optimisticRollbacks.set(actionId, function () {
        targetEl.textContent = origText;
        targetEl.className = origClass;
      });
    }
  }

  function renderCollaboratorCursors(cursorDiff) {
    if (!cursorDiff || !Array.isArray(cursorDiff.cursors)) return;
    activeRoomCursors.set(cursorDiff.room || "default", cursorDiff.cursors);
    document.querySelectorAll("[data-live-cursors]").forEach(function (container) {
      const wantRoom = container.getAttribute("data-live-cursors");
      if (wantRoom && wantRoom !== cursorDiff.room) return;
      container.innerHTML = "";
      cursorDiff.cursors.forEach(function (c) {
        const pill = document.createElement("span");
        pill.className = "live-cursor-pill";
        pill.setAttribute("data-cursor-user", c.userId || "");
        pill.style.cssText = "display:inline-flex;align-items:center;gap:0.35rem;padding:0.15rem 0.5rem;border-radius:999px;font-size:0.75rem;color:#fff;margin-right:0.35rem;background:" + (c.color || "#0f766e");
        pill.textContent = (c.displayName || c.userId || "anon") + (c.field ? " · " + c.field + " [" + c.selectionStart + ":" + c.selectionEnd + "]" : "") + (c.typing ? " ✎" : "");
        container.appendChild(pill);
      });
    });
  }

  function sendCursorMove(compId, room, field, selStart, selEnd, typing) {
    if (!ws || ws.readyState !== WebSocket.OPEN) return false;
    ws.send(JSON.stringify({
      v: PROTOCOL_VERSION,
      type: "cursor_move",
      id: compId || "",
      room: room || "",
      params: {
        field: String(field || ""),
        selectionStart: Number(selStart || 0),
        selectionEnd: Number(selEnd || 0),
        typing: Boolean(typing)
      },
      csrf: getCSRFToken()
    }));
    return true;
  }

  async function liveNavigate(url, opts) {
    const options = opts || {};
    try {
      const res = await fetch(url, {
        method: "GET",
        credentials: "same-origin",
        headers: {
          "Accept": "text/html",
          "X-RawGo-Live-Navigate": "1"
        }
      });
      if (!res.ok) {
        window.location.assign(url);
        return false;
      }
      const htmlText = await res.text();
      const parser = new DOMParser();
      const nextDoc = parser.parseFromString(htmlText, "text/html");
      if (nextDoc.title) {
        document.title = nextDoc.title;
      }
      const curMain = document.querySelector("[data-live-main], main") || document.body;
      const nextMain = nextDoc.querySelector("[data-live-main], main") || nextDoc.body;
      if (curMain && nextMain) {
        morphChildren(curMain, nextMain);
      }
      if (typeof window.history !== "undefined" && !options.popstate) {
        if (options.replace) {
          window.history.replaceState({ liveUrl: url }, "", url);
        } else {
          window.history.pushState({ liveUrl: url }, "", url);
        }
      }
      scanComponents();
      components.forEach(function (rec) {
        if (!rec.mountedOnSocket) sendMount(rec);
      });
      emitLifecycle(document, "live:navigated", { url: url });
      return true;
    } catch (_) {
      window.location.assign(url);
      return false;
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
    applyOptimisticMutation(rootEl, triggerEl, actionId);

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

      const navLink = target.tagName === "A" && (target.hasAttribute("live:navigate") || target.hasAttribute("data-live-navigate"));
      if (navLink) {
        const href = target.getAttribute("href");
        if (href && !href.startsWith("http://") && !href.startsWith("https://") && !target.hasAttribute("target")) {
          ev.preventDefault();
          const replace = target.getAttribute("live:navigate") === "replace" || target.getAttribute("data-live-navigate") === "replace";
          liveNavigate(href, { replace: replace });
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
        const attrDebounce = parseInt(target.getAttribute("data-live-debounce") || "0", 10);
        const attrThrottle = parseInt(target.getAttribute("data-live-throttle") || "0", 10);
        if (attrDebounce > 0) {
          const dKey = (root.id || "") + ":click:" + dir.value;
          clearTimeout(debouncers.get(dKey));
          debouncers.set(dKey, setTimeout(function () {
            dispatchAction(root, dir.value, extra, target);
          }, attrDebounce));
          return;
        }
        if (attrThrottle > 0) {
          const tKey = (root.id || "") + ":click:" + dir.value;
          if (throttlers.get(tKey)) return;
          throttlers.set(tKey, true);
          dispatchAction(root, dir.value, extra, target);
          setTimeout(function () { throttlers.delete(tKey); }, attrThrottle);
          return;
        }
        dispatchAction(root, dir.value, extra, target);
        invokeDeclarativeCommandFallback(target);
        invokePopoverTargetSupport(target);
        if (target.matches && target.matches('[role="tab"][data-live-tab-id]')) {
          const tabsRoot = target.closest("[data-live-tabs]");
          if (tabsRoot) activateWorkbenchTab(tabsRoot, target, false);
        }
        return;
      }
      if (target.matches && target.matches('[role="tab"][data-live-tab-id]')) {
        const tabsRoot = target.closest("[data-live-tabs]");
        if (tabsRoot) {
          activateWorkbenchTab(tabsRoot, target, true);
          return;
        }
      }
      if (invokeDeclarativeCommandFallback(target) || invokePopoverTargetSupport(target)) {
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

    const debAttr = parseInt(el.getAttribute("data-live-debounce") || "0", 10);
    const thrAttr = parseInt(el.getAttribute("data-live-throttle") || "0", 10);
    const debMod = dir.modifiers.find(function (m) { return m.startsWith("debounce"); }) || (debAttr > 0 ? "debounce" : "");
    const thrMod = dir.modifiers.find(function (m) { return m.startsWith("throttle"); }) || (thrAttr > 0 ? "throttle" : "");
    const msMod = dir.modifiers.find(function (m) { return /^\d+ms$/.test(m); });
    const waitMs = msMod ? parseInt(msMod, 10) : (debAttr > 0 ? debAttr : (thrAttr > 0 ? thrAttr : 200));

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

  let activeDragItem = null;

  document.addEventListener("dragstart", function (ev) {
    const item = ev.target instanceof Element ? ev.target.closest("[data-live-sortable]") : null;
    if (!item) return;
    activeDragItem = {
      itemId: item.getAttribute("data-live-sortable") || "",
      fromLane: item.getAttribute("data-live-lane") || "",
      root: findComponentRoot(item)
    };
    if (ev.dataTransfer) {
      ev.dataTransfer.effectAllowed = "move";
      ev.dataTransfer.setData("text/plain", activeDragItem.itemId);
    }
  });

  document.addEventListener("dragover", function (ev) {
    const dropzone = ev.target instanceof Element ? ev.target.closest("[data-live-dropzone]") : null;
    if (!dropzone || !activeDragItem) return;
    ev.preventDefault();
    if (ev.dataTransfer) ev.dataTransfer.dropEffect = "move";
  });

  document.addEventListener("drop", function (ev) {
    const dropzone = ev.target instanceof Element ? ev.target.closest("[data-live-dropzone]") : null;
    if (!dropzone || !activeDragItem || !activeDragItem.root) return;
    ev.preventDefault();
    const toLane = dropzone.getAttribute("data-live-dropzone") || "";
    const closestCard = ev.target instanceof Element ? ev.target.closest("[data-live-sortable]") : null;
    const toIndex = closestCard ? Number(closestCard.getAttribute("data-live-index") || "0") : 9999;
    const board = dropzone.closest("[data-live-kanban]");
    const moveAction = (board && board.getAttribute("data-live-move-action")) || "MoveBoardItem";
    dispatchAction(activeDragItem.root, moveAction, {
      itemId: activeDragItem.itemId,
      fromLane: activeDragItem.fromLane,
      toLane: toLane,
      toIndex: toIndex
    }, dropzone);
    activeDragItem = null;
  });

  function matchesShortcutChord(ev, chordSpec) {
    const parts = String(chordSpec || "").split("+").map(function (p) { return p.trim().toLowerCase(); }).filter(Boolean);
    if (parts.length === 0) return false;
    const wantKey = parts[parts.length - 1];
    const mods = parts.slice(0, -1);
    const wantMod = mods.includes("mod");
    const wantCtrl = mods.includes("ctrl") || mods.includes("control");
    const wantMeta = mods.includes("meta") || mods.includes("cmd");
    const wantShift = mods.includes("shift");
    const wantAlt = mods.includes("alt") || mods.includes("option");
    if (wantMod && !(ev.metaKey || ev.ctrlKey)) return false;
    if (!wantMod && wantCtrl !== Boolean(ev.ctrlKey)) return false;
    if (!wantMod && wantMeta !== Boolean(ev.metaKey)) return false;
    if (wantShift !== Boolean(ev.shiftKey)) return false;
    if (wantAlt !== Boolean(ev.altKey)) return false;
    return String(ev.key || "").toLowerCase() === wantKey;
  }

  function isEditableTarget(el) {
    if (!(el instanceof HTMLElement)) return false;
    const tag = el.tagName;
    if (tag === "INPUT" || tag === "TEXTAREA" || tag === "SELECT") return true;
    return el.isContentEditable || el.getAttribute("contenteditable") === "true";
  }

  document.addEventListener("keydown", function (ev) {
    if ((ev.metaKey || ev.ctrlKey) && (ev.key === "k" || ev.key === "K")) {
      ev.preventDefault();
      emitLifecycle(document, "live:command-palette:toggle", {});
      const dialog = document.querySelector("[data-live-command-palette]");
      if (dialog && typeof dialog.showModal === "function") {
        if (dialog.open) dialog.close();
        else dialog.showModal();
      }
      return;
    }

    // Thermosphere v0.9: WAI-ARIA Window Splitter keyboard resize
    const sepEl = ev.target instanceof Element ? ev.target.closest('[role="separator"][data-live-split-handle]') : null;
    if (sepEl) {
      const splitRoot = findComponentRoot(sepEl);
      const splitAction = sepEl.getAttribute("data-live-split-action") || "ResizeSplitPane";
      const curNow = Number(sepEl.getAttribute("aria-valuenow") || "50");
      const minVal = Number(sepEl.getAttribute("aria-valuemin") || "15");
      const maxVal = Number(sepEl.getAttribute("aria-valuemax") || "85");
      if (splitRoot) {
        if (ev.key === "ArrowLeft" || ev.key === "ArrowUp") {
          ev.preventDefault();
          dispatchAction(splitRoot, splitAction, { ratio: Math.max(minVal, curNow - 5) }, sepEl);
          return;
        }
        if (ev.key === "ArrowRight" || ev.key === "ArrowDown") {
          ev.preventDefault();
          dispatchAction(splitRoot, splitAction, { ratio: Math.min(maxVal, curNow + 5) }, sepEl);
          return;
        }
        if (ev.key === "Home") {
          ev.preventDefault();
          dispatchAction(splitRoot, splitAction, { ratio: minVal }, sepEl);
          return;
        }
        if (ev.key === "End") {
          ev.preventDefault();
          dispatchAction(splitRoot, splitAction, { ratio: maxVal }, sepEl);
          return;
        }
        if (ev.key === "Enter") {
          ev.preventDefault();
          dispatchAction(splitRoot, splitAction, { toggleCollapse: true }, sepEl);
          return;
        }
      }
    }

    // Exobase v1.0: WAI-ARIA Tree / DAG Inspector roving-tabindex navigation
    const rawTarget = (typeof ev.composedPath === "function" && ev.composedPath().length > 0) ? ev.composedPath()[0] : ev.target;
    if (!ev.defaultPrevented && !ev.altKey && !ev.ctrlKey && !ev.metaKey && rawTarget instanceof Element && rawTarget.matches('[role="treeitem"][data-live-tree-node]')) {
      const treeEl = rawTarget.closest('[role="tree"][data-live-tree]');
      if (treeEl) {
        const allItems = Array.from(treeEl.querySelectorAll('[role="treeitem"][data-live-tree-node]')).filter(function (item) {
          return typeof item.checkVisibility === "function" ? item.checkVisibility() : (!item.hidden && !item.closest("[hidden]"));
        });
        const curIdx = allItems.indexOf(rawTarget);
        const moveRovingTreeFocus = function (nextItem) {
          if (!nextItem || nextItem === rawTarget) return false;
          allItems.forEach(function (it) { it.setAttribute("tabindex", it === nextItem ? "0" : "-1"); });
          nextItem.focus();
          if (typeof nextItem.scrollIntoView === "function") {
            nextItem.scrollIntoView({ block: "nearest", inline: "nearest" });
          }
          return true;
        };
        if (ev.key === "ArrowDown") {
          if (curIdx >= 0 && curIdx + 1 < allItems.length && moveRovingTreeFocus(allItems[curIdx + 1])) {
            ev.preventDefault();
          }
          return;
        }
        if (ev.key === "ArrowUp") {
          if (curIdx > 0 && moveRovingTreeFocus(allItems[curIdx - 1])) {
            ev.preventDefault();
          }
          return;
        }
        if (ev.key === "Home") {
          if (allItems.length > 0 && moveRovingTreeFocus(allItems[0])) {
            ev.preventDefault();
          }
          return;
        }
        if (ev.key === "End") {
          if (allItems.length > 0 && moveRovingTreeFocus(allItems[allItems.length - 1])) {
            ev.preventDefault();
          }
          return;
        }
        const treeRoot = findComponentRoot(treeEl);
        const nodeId = rawTarget.getAttribute("data-live-tree-node") || "";
        const toggleAct = treeEl.getAttribute("data-live-tree-toggle") || "ToggleTreeNode";
        const selectAct = treeEl.getAttribute("data-live-tree-select") || "SelectTreeNode";
        if (ev.key === "ArrowRight" && rawTarget.hasAttribute("aria-expanded")) {
          if (rawTarget.getAttribute("aria-expanded") === "false" && treeRoot) {
            ev.preventDefault();
            dispatchAction(treeRoot, toggleAct, { nodeId: nodeId }, rawTarget);
            return;
          }
        }
        if (ev.key === "ArrowLeft" && rawTarget.hasAttribute("aria-expanded")) {
          if (rawTarget.getAttribute("aria-expanded") === "true" && treeRoot) {
            ev.preventDefault();
            dispatchAction(treeRoot, toggleAct, { nodeId: nodeId }, rawTarget);
            return;
          }
        }
        if (ev.key === "Enter" && treeRoot) {
          ev.preventDefault();
          const act = rawTarget.hasAttribute("aria-expanded") ? toggleAct : selectAct;
          dispatchAction(treeRoot, act, { nodeId: nodeId }, rawTarget);
          return;
        }
        if (ev.key === " ") {
          ev.preventDefault(); // Prevent page scroll on keydown; trigger selection on keyup
          return;
        }
      }
    }

    // Magnetosphere v1.1: WAI-ARIA TreeGrid 2D spatial roving-tabindex navigation
    const tgCell = rawTarget instanceof Element ? rawTarget.closest("[data-live-treegrid-cell]") : null;
    if (!ev.defaultPrevented && !ev.ctrlKey && !ev.metaKey && tgCell && !(rawTarget instanceof Element && rawTarget.matches(':read-write, select, input[type="range"], [role="slider"]'))) {
      const tgEl = tgCell.closest('[role="treegrid"][data-live-treegrid]');
      if (tgEl) {
        const allCells = Array.from(tgEl.querySelectorAll("[data-live-treegrid-cell]")).filter(function (c) {
          return typeof c.checkVisibility === "function" ? c.checkVisibility() : (!c.hidden && !c.closest("[hidden]"));
        });
        const focusTreeGridCell = function (nextCell) {
          if (!nextCell || nextCell === tgCell) return false;
          allCells.forEach(function (c) {
            const active = c === nextCell;
            c.setAttribute("tabindex", active ? "0" : "-1");
            c.setAttribute("aria-selected", active ? "true" : "false");
          });
          nextCell.focus();
          if (typeof nextCell.scrollIntoView === "function") {
            nextCell.scrollIntoView({ block: "nearest", inline: "nearest" });
          }
          return true;
        };
        const findBestSpatialCell = function (dir) {
          const cur = tgCell.getBoundingClientRect();
          const tol = 2;
          let best = null;
          let bestScore = Infinity;
          for (let i = 0; i < allCells.length; i++) {
            const candEl = allCells[i];
            if (candEl === tgCell) continue;
            const r = candEl.getBoundingClientRect();
            let primary = 0;
            let perpOverlap = 0;
            let perpDist = 0;
            if (dir === "ArrowRight") {
              if (r.left < cur.right - tol) continue;
              primary = Math.max(0, r.left - cur.right);
              perpOverlap = Math.min(cur.bottom, r.bottom) - Math.max(cur.top, r.top);
              perpDist = Math.abs((r.top + r.bottom) * 0.5 - (cur.top + cur.bottom) * 0.5);
            } else if (dir === "ArrowLeft") {
              if (r.right > cur.left + tol) continue;
              primary = Math.max(0, cur.left - r.right);
              perpOverlap = Math.min(cur.bottom, r.bottom) - Math.max(cur.top, r.top);
              perpDist = Math.abs((r.top + r.bottom) * 0.5 - (cur.top + cur.bottom) * 0.5);
            } else if (dir === "ArrowDown") {
              if (r.top < cur.bottom - tol) continue;
              primary = Math.max(0, r.top - cur.bottom);
              perpOverlap = Math.min(cur.right, r.right) - Math.max(cur.left, r.left);
              perpDist = Math.abs((r.left + r.right) * 0.5 - (cur.left + cur.right) * 0.5);
            } else if (dir === "ArrowUp") {
              if (r.bottom > cur.top + tol) continue;
              primary = Math.max(0, cur.top - r.bottom);
              perpOverlap = Math.min(cur.right, r.right) - Math.max(cur.left, r.left);
              perpDist = Math.abs((r.left + r.right) * 0.5 - (cur.left + cur.right) * 0.5);
            } else {
              return null;
            }
            const nonOverlapPenalty = perpOverlap > 0 ? 0 : (10000 + perpDist * 10);
            const score = nonOverlapPenalty + primary + perpDist * 0.25;
            if (score < bestScore) {
              bestScore = score;
              best = candEl;
            }
          }
          return best;
        };

        const tgRoot = findComponentRoot(tgEl);
        const rowEl = tgCell.closest('[role="row"]');
        const rowId = tgCell.getAttribute("data-live-row-id") || "";
        const colIdx = Number(tgCell.getAttribute("data-live-col-index") || "0");
        const toggleAct = tgEl.getAttribute("data-live-treegrid-toggle") || "ToggleTreeGridRow";
        const selectAct = tgEl.getAttribute("data-live-treegrid-select") || "SelectTreeGridCell";

        if (ev.altKey && (ev.key === "ArrowRight" || ev.key === "ArrowLeft") && rowEl && rowEl.hasAttribute("aria-expanded") && tgRoot) {
          const isExp = rowEl.getAttribute("aria-expanded") === "true";
          if ((ev.key === "ArrowRight" && !isExp) || (ev.key === "ArrowLeft" && isExp)) {
            ev.preventDefault();
            dispatchAction(tgRoot, toggleAct, { rowId: rowId }, tgCell);
            return;
          }
        }
        if (!ev.altKey && (ev.key === "ArrowRight" || ev.key === "ArrowLeft" || ev.key === "ArrowDown" || ev.key === "ArrowUp")) {
          // On col 0 of a collapsed/expanded rowheader, WAI-ARIA treegrid allows ArrowLeft on col 0 to collapse first
          if (ev.key === "ArrowLeft" && colIdx === 0 && rowEl && rowEl.getAttribute("aria-expanded") === "true" && tgRoot) {
            ev.preventDefault();
            dispatchAction(tgRoot, toggleAct, { rowId: rowId }, tgCell);
            return;
          }
          const nextCell = findBestSpatialCell(ev.key);
          // Do not call preventDefault() when no candidate exists in the pressed direction
          if (nextCell && focusTreeGridCell(nextCell)) {
            ev.preventDefault();
          }
          return;
        }
        if (!ev.altKey && ev.key === "Home" && rowEl) {
          const rowCells = Array.from(rowEl.querySelectorAll("[data-live-treegrid-cell]"));
          if (rowCells.length > 0 && focusTreeGridCell(rowCells[0])) {
            ev.preventDefault();
          }
          return;
        }
        if (!ev.altKey && ev.key === "End" && rowEl) {
          const rowCells = Array.from(rowEl.querySelectorAll("[data-live-treegrid-cell]"));
          if (rowCells.length > 0 && focusTreeGridCell(rowCells[rowCells.length - 1])) {
            ev.preventDefault();
          }
          return;
        }
        if (!ev.altKey && ev.key === "Enter" && tgRoot) {
          ev.preventDefault();
          if (colIdx === 0 && rowEl && rowEl.hasAttribute("aria-expanded")) {
            dispatchAction(tgRoot, toggleAct, { rowId: rowId }, tgCell);
          } else {
            dispatchAction(tgRoot, selectAct, { rowId: rowId, colIndex: colIdx }, tgCell);
          }
          return;
        }
        if (!ev.altKey && ev.key === " ") {
          ev.preventDefault();
          return;
        }
      }
    }

    // Heliosphere v1.2: WAI-ARIA tablist keyboard fallback when native focusGroup is absent
    const tabBtn = rawTarget instanceof HTMLElement ? rawTarget.closest('[role="tab"][data-live-tab-id]') : null;
    if (!ev.defaultPrevented && !ev.ctrlKey && !ev.metaKey && !ev.altKey && tabBtn && !Object.hasOwn(HTMLElement.prototype, "focusGroup")) {
      const tabsRoot = tabBtn.closest("[data-live-tabs]");
      if (tabsRoot) {
        const tabs = Array.from(tabsRoot.querySelectorAll('[role="tab"][data-live-tab-id]')).filter(function (t) {
          return typeof t.checkVisibility === "function" ? t.checkVisibility() : !t.hidden;
        });
        const idx = tabs.indexOf(tabBtn);
        if (idx >= 0 && (ev.key === "ArrowRight" || ev.key === "ArrowLeft" || ev.key === "Home" || ev.key === "End")) {
          let nextIdx = idx;
          if (ev.key === "ArrowRight") nextIdx = Math.min(tabs.length - 1, idx + 1);
          else if (ev.key === "ArrowLeft") nextIdx = Math.max(0, idx - 1);
          else if (ev.key === "Home") nextIdx = 0;
          else if (ev.key === "End") nextIdx = tabs.length - 1;
          // At tablist edge, do not call preventDefault() if no transition occurs
          if (nextIdx !== idx) {
            ev.preventDefault();
            const nextTab = tabs[nextIdx];
            const manual = tabsRoot.getAttribute("data-live-tab-activation") === "manual";
            if (manual) {
              tabs.forEach(function (t) { t.setAttribute("tabindex", t === nextTab ? "0" : "-1"); });
              nextTab.focus();
            } else {
              nextTab.focus();
              activateWorkbenchTab(tabsRoot, nextTab, true);
            }
          }
          return;
        }
      }
    }

    // Thermosphere v0.9: Declarative [data-live-shortcut] chord registry
    const shortcutNodes = document.querySelectorAll("[data-live-shortcut][data-live-shortcut-action]");
    for (let i = 0; i < shortcutNodes.length; i++) {
      const node = shortcutNodes[i];
      const chord = node.getAttribute("data-live-shortcut");
      const allowInputs = node.getAttribute("data-live-shortcut-inputs") === "true";
      if (!allowInputs && isEditableTarget(ev.target)) continue;
      if (matchesShortcutChord(ev, chord)) {
        const sRoot = findComponentRoot(node);
        if (sRoot) {
          if (node.getAttribute("data-live-shortcut-prevent") === "true") {
            ev.preventDefault();
          }
          dispatchAction(sRoot, node.getAttribute("data-live-shortcut-action"), { shortcut: chord }, node);
          return;
        }
      }
    }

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

  document.addEventListener("keyup", function (ev) {
    const rawTarget = (typeof ev.composedPath === "function" && ev.composedPath().length > 0) ? ev.composedPath()[0] : ev.target;
    if (ev.key === " " && rawTarget instanceof Element && rawTarget.matches('[role="treeitem"][data-live-tree-node]')) {
      const treeEl = rawTarget.closest('[role="tree"][data-live-tree]');
      const treeRoot = treeEl ? findComponentRoot(treeEl) : null;
      if (treeEl && treeRoot) {
        const selectAct = treeEl.getAttribute("data-live-tree-select") || "SelectTreeNode";
        const nodeId = rawTarget.getAttribute("data-live-tree-node") || "";
        dispatchAction(treeRoot, selectAct, { nodeId: nodeId }, rawTarget);
      }
    }
    const tgCell = rawTarget instanceof Element ? rawTarget.closest("[data-live-treegrid-cell]") : null;
    if (ev.key === " " && tgCell) {
      const tgEl = tgCell.closest('[role="treegrid"][data-live-treegrid]');
      const tgRoot = tgEl ? findComponentRoot(tgEl) : null;
      if (tgEl && tgRoot) {
        const selectAct = tgEl.getAttribute("data-live-treegrid-select") || "SelectTreeGridCell";
        const rowId = tgCell.getAttribute("data-live-row-id") || "";
        const colIdx = Number(tgCell.getAttribute("data-live-col-index") || "0");
        dispatchAction(tgRoot, selectAct, { rowId: rowId, colIndex: colIdx }, tgCell);
      }
    }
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
    unmountSubtree: unmountSubtree,
    unmountComponent: function (id) {
      const rec = components.get(id);
      return rec ? unmountComponent(rec, true) : false;
    },
    onCleanup: onComponentCleanup,
    registerHook: registerHook,
    dispatch: dispatchAction,
    announce: announceStatus,
    toast: pushToast,
    reconnect: connectTransport,
    handleEnvelope: handleServerEnvelope,
    morph: function (rootEl, html, targets) {
      applyPatchToRoot(rootEl, html, targets);
      const rec = getComponentRecord(rootEl);
      if (rec) syncLocalReactiveDOM(rec);
      scanComponents();
    },
    getLocalState: function (id) {
      const rec = components.get(id);
      return rec ? rec.localState : null;
    },
    setLocalState: function (id, key, val) {
      const rec = components.get(id);
      if (rec) mutateLocalState(rec, key, val);
    },
    devtools: {
      getTimeline: async function (componentId) {
        const q = componentId ? "?componentId=" + encodeURIComponent(componentId) : "";
        const res = await fetch(getEndpoint() + "/devtools" + q, { credentials: "same-origin" });
        return res.json();
      },
      timeTravel: async function (componentId, targetRevision) {
        const res = await fetch(getEndpoint() + "/devtools", {
          method: "POST",
          credentials: "same-origin",
          headers: {
            "Content-Type": "application/json",
            "X-CSRF-Token": getCSRFToken()
          },
          body: JSON.stringify({
            componentId: componentId,
            targetRevision: Number(targetRevision),
            csrf: getCSRFToken()
          })
        });
        return res.json();
      },
      auditA11y: async function (componentId) {
        const q = componentId ? "?componentId=" + encodeURIComponent(componentId) : "";
        const res = await fetch(getEndpoint() + "/a11y" + q, { credentials: "same-origin" });
        return res.json();
      },
      metrics: async function () {
        const res = await fetch(getEndpoint() + "/metrics", { credentials: "same-origin" });
        return res.text();
      }
    },
    navigate: liveNavigate,
    download: triggerDownloadEffect,
    cursors: {
      send: sendCursorMove,
      getRoom: function (room) { return activeRoomCursors.get(room || "default") || []; }
    },
    offlineQueue: {
      items: [],
      enqueue: function (item) {
        const rec = item && item.id ? components.get(item.id) : null;
        const enriched = Object.assign({
          queuedAtMs: Date.now(),
          snapshot: rec ? rec.snapshot : undefined,
          baseRevision: rec ? rec.revision : undefined
        }, item);
        this.items.push(enriched);
        return this.items.length;
      },
      flush: function () {
        if (this.items.length === 0) return false;
        if (ws && ws.readyState === WebSocket.OPEN) {
          const batch = this.items.slice();
          this.items.length = 0;
          ws.send(JSON.stringify({
            v: PROTOCOL_VERSION,
            type: "sync_outbox",
            outbox: batch,
            csrf: getCSRFToken()
          }));
          return true;
        }
        return false;
      },
      flushHTTP: async function () {
        if (this.items.length === 0) return { ok: true, received: 0, results: [] };
        const batch = this.items.slice();
        this.items.length = 0;
        const res = await fetch(getEndpoint() + "/outbox", {
          method: "POST",
          credentials: "same-origin",
          headers: {
            "Content-Type": "application/json",
            "X-CSRF-Token": getCSRFToken()
          },
          body: JSON.stringify({
            csrf: getCSRFToken(),
            items: batch
          })
        });
        const data = await res.json();
        if (data && Array.isArray(data.results)) {
          data.results.forEach(function (r) {
            const rec = r && r.id ? components.get(r.id) : null;
            if (rec) {
              if (r.snapshot) {
                rec.snapshot = r.snapshot;
                if (rec.el) rec.el.setAttribute("data-live-snapshot", r.snapshot);
              }
              if (typeof r.revision === "number" && r.revision > 0) {
                rec.revision = r.revision;
                if (rec.el) rec.el.setAttribute("data-live-rev", String(r.revision));
              }
              if (r.html && rec.el) {
                applyPatchToRoot(rec.el, r.html, null);
                syncLocalReactiveDOM(rec);
              }
            }
          });
          scanComponents();
          emitLifecycle(document, "live:outbox:synced", { results: data.results, sequence: data.sequence || 0 });
        }
        return data;
      }
    }
  };
  window.addEventListener("popstate", function (ev) {
    if (ev.state && ev.state.liveUrl) {
      liveNavigate(ev.state.liveUrl, { popstate: true });
    }
  });
})();
`
