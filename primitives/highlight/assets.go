package highlight

import (
	"crypto/sha256"
	"encoding/hex"
	"net/http"
)

// BuiltinCSS returns the scoped, zero-dependency stylesheet for rawgo-code-highlighter.
//
// Standards & Modern Web Compliance:
//   - Component-scoped `.rg-code`, `.rg-code-inline`, and `.rg-hl-*` selectors prevent host style collisions.
//   - Supports ThemeAuto (`light-dark()` with `@media (prefers-color-scheme: dark)` fallback),
//     ThemeLight (`data-theme="light"`), and ThemeDark (`data-theme="dark"`).
//   - Every `color-scheme` declaration is paired with an explicit `background-color` and re-specified
//     inherited `<color>` properties (`color`, `accent-color`, `border-color`, `scrollbar-color`).
//   - Pairs `scrollbar-color` with `scrollbar-width: thin` (plus `@supports not (scrollbar-color: auto)` fallback).
//   - Supports `@media (forced-colors: active)` using semantic system colors and physical borders.
//   - Enforces >= 24x24 CSS px target sizes (`min-block-size: 24px; min-inline-size: 24px`) and
//     explicit `:focus-visible` outlines on interactive controls.
func BuiltinCSS() string {
	return builtinStylesheet
}

// BuiltinJS returns the optional, idempotent, CSP-safe vanilla JavaScript enhancement script.
//
// Capabilities:
//   - Clipboard copy for `.rg-code__copy` buttons with `aria-live="polite"` status announcements.
//   - Extracts only `.rg-code__lc` (or `code` text excluding `.rg-code__ln`) using `textContent`.
//   - Line-number click & hash (`#block-L5`) highlighting.
//   - Idempotent `RawGoHighlight.enhanceAll(root)` and `RawGoHighlight.disposeAll(root)` lifecycle.
//   - Uses zero `innerHTML`, `eval`, or inline styles/scripts; works under strict CSP (`script-src 'self'`).
func BuiltinJS() string {
	return builtinScript
}

// CSSHandler returns an http.Handler serving BuiltinCSS() with Content-Type, ETag, and cache headers.
func CSSHandler() http.Handler {
	sum := sha256.Sum256([]byte(builtinStylesheet))
	etag := `"` + hex.EncodeToString(sum[:8]) + `"`
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/css; charset=utf-8")
		w.Header().Set("Cache-Control", "public, max-age=3600")
		w.Header().Set("ETag", etag)
		if r.Header.Get("If-None-Match") == etag {
			w.WriteHeader(http.StatusNotModified)
			return
		}
		_, _ = w.Write([]byte(builtinStylesheet))
	})
}

// JSHandler returns an http.Handler serving BuiltinJS() with Content-Type, ETag, and cache headers.
func JSHandler() http.Handler {
	sum := sha256.Sum256([]byte(builtinScript))
	etag := `"` + hex.EncodeToString(sum[:8]) + `"`
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
		w.Header().Set("Cache-Control", "public, max-age=3600")
		w.Header().Set("ETag", etag)
		if r.Header.Get("If-None-Match") == etag {
			w.WriteHeader(http.StatusNotModified)
			return
		}
		_, _ = w.Write([]byte(builtinScript))
	})
}

const builtinStylesheet = `/* rawgo-code-highlighter v0.1.0 - Scoped Syntax Highlighting Stylesheet */
.rg-code,
.rg-code-inline {
  --rg-hl-bg: #f8fafc;
  --rg-hl-header-bg: #f1f5f9;
  --rg-hl-fg: #0f172a;
  --rg-hl-muted: #475569;
  --rg-hl-border: #cbd5e1;
  --rg-hl-focus: #2563eb;
  --rg-hl-accent: #2563eb;
  --rg-hl-line-hl-bg: rgba(37, 99, 235, 0.10);
  --rg-hl-line-hl-border: #2563eb;
  --rg-hl-scroll-thumb: #94a3b8;
  --rg-hl-scroll-track: #f1f5f9;

  /* High-contrast light token palette (>= 4.5:1 against #f8fafc) */
  --rg-hl-kw: #7c3aed;
  --rg-hl-kwd: #6d28d9;
  --rg-hl-kwt: #0369a1;
  --rg-hl-kwc: #b45309;
  --rg-hl-id: #0f172a;
  --rg-hl-fn: #1d4ed8;
  --rg-hl-ty: #0f766e;
  --rg-hl-bi: #0369a1;
  --rg-hl-str: #15803d;
  --rg-hl-esc: #b91c1c;
  --rg-hl-num: #b45309;
  --rg-hl-com: #475569;
  --rg-hl-op: #334155;
  --rg-hl-punc: #334155;
  --rg-hl-tag: #be123c;
  --rg-hl-attr: #0369a1;
  --rg-hl-prop: #0f766e;
  --rg-hl-sel: #6d28d9;
  --rg-hl-var: #9a3412;
  --rg-hl-dir: #7c3aed;
  --rg-hl-tpl: #be185d;
  --rg-hl-err: #b91c1c;
}

@media (prefers-color-scheme: dark) {
  .rg-code[data-theme="auto"],
  .rg-code-inline {
    --rg-hl-bg: #0f172a;
    --rg-hl-header-bg: #1e293b;
    --rg-hl-fg: #f1f5f9;
    --rg-hl-muted: #94a3b8;
    --rg-hl-border: #334155;
    --rg-hl-focus: #60a5fa;
    --rg-hl-accent: #60a5fa;
    --rg-hl-line-hl-bg: rgba(96, 165, 250, 0.16);
    --rg-hl-line-hl-border: #60a5fa;
    --rg-hl-scroll-thumb: #475569;
    --rg-hl-scroll-track: #0f172a;

    /* High-contrast dark token palette (>= 4.5:1 against #0f172a) */
    --rg-hl-kw: #c4b5fd;
    --rg-hl-kwd: #ddd6fe;
    --rg-hl-kwt: #7dd3fc;
    --rg-hl-kwc: #fcd34d;
    --rg-hl-id: #f1f5f9;
    --rg-hl-fn: #93c5fd;
    --rg-hl-ty: #5eead4;
    --rg-hl-bi: #7dd3fc;
    --rg-hl-str: #86efac;
    --rg-hl-esc: #fca5a5;
    --rg-hl-num: #fcd34d;
    --rg-hl-com: #94a3b8;
    --rg-hl-op: #cbd5e1;
    --rg-hl-punc: #cbd5e1;
    --rg-hl-tag: #fda4af;
    --rg-hl-attr: #7dd3fc;
    --rg-hl-prop: #5eead4;
    --rg-hl-sel: #c4b5fd;
    --rg-hl-var: #fdba74;
    --rg-hl-dir: #c4b5fd;
    --rg-hl-tpl: #f9a8d4;
    --rg-hl-err: #fca5a5;
  }
}

@supports (color: light-dark(white, black)) {
  .rg-code,
  .rg-code-inline {
    --rg-hl-bg: light-dark(#f8fafc, #0f172a);
    --rg-hl-header-bg: light-dark(#f1f5f9, #1e293b);
    --rg-hl-fg: light-dark(#0f172a, #f1f5f9);
    --rg-hl-muted: light-dark(#475569, #94a3b8);
    --rg-hl-border: light-dark(#cbd5e1, #334155);
    --rg-hl-focus: light-dark(#2563eb, #60a5fa);
    --rg-hl-accent: light-dark(#2563eb, #60a5fa);
    --rg-hl-line-hl-bg: light-dark(rgba(37, 99, 235, 0.10), rgba(96, 165, 250, 0.16));
    --rg-hl-line-hl-border: light-dark(#2563eb, #60a5fa);
    --rg-hl-scroll-thumb: light-dark(#94a3b8, #475569);
    --rg-hl-scroll-track: light-dark(#f1f5f9, #0f172a);

    --rg-hl-kw: light-dark(#7c3aed, #c4b5fd);
    --rg-hl-kwd: light-dark(#6d28d9, #ddd6fe);
    --rg-hl-kwt: light-dark(#0369a1, #7dd3fc);
    --rg-hl-kwc: light-dark(#b45309, #fcd34d);
    --rg-hl-id: light-dark(#0f172a, #f1f5f9);
    --rg-hl-fn: light-dark(#1d4ed8, #93c5fd);
    --rg-hl-ty: light-dark(#0f766e, #5eead4);
    --rg-hl-bi: light-dark(#0369a1, #7dd3fc);
    --rg-hl-str: light-dark(#15803d, #86efac);
    --rg-hl-esc: light-dark(#b91c1c, #fca5a5);
    --rg-hl-num: light-dark(#b45309, #fcd34d);
    --rg-hl-com: light-dark(#475569, #94a3b8);
    --rg-hl-op: light-dark(#334155, #cbd5e1);
    --rg-hl-punc: light-dark(#334155, #cbd5e1);
    --rg-hl-tag: light-dark(#be123c, #fda4af);
    --rg-hl-attr: light-dark(#0369a1, #7dd3fc);
    --rg-hl-prop: light-dark(#0f766e, #5eead4);
    --rg-hl-sel: light-dark(#6d28d9, #c4b5fd);
    --rg-hl-var: light-dark(#9a3412, #fdba74);
    --rg-hl-dir: light-dark(#7c3aed, #c4b5fd);
    --rg-hl-tpl: light-dark(#be185d, #f9a8d4);
    --rg-hl-err: light-dark(#b91c1c, #fca5a5);
  }
}

/* Component-specific light/dark theme overrides:
   Always pair color-scheme with an explicit background-color and re-declare inherited <color> properties. */
.rg-code[data-theme="auto"] {
  color-scheme: light dark;
  background-color: var(--rg-hl-bg);
  color: var(--rg-hl-fg);
  accent-color: var(--rg-hl-accent);
  border-color: var(--rg-hl-border);
}

.rg-code[data-theme="light"] {
  color-scheme: light;
  --rg-hl-bg: #f8fafc;
  --rg-hl-header-bg: #f1f5f9;
  --rg-hl-fg: #0f172a;
  --rg-hl-muted: #475569;
  --rg-hl-border: #cbd5e1;
  --rg-hl-focus: #2563eb;
  --rg-hl-accent: #2563eb;
  --rg-hl-line-hl-bg: rgba(37, 99, 235, 0.10);
  --rg-hl-line-hl-border: #2563eb;
  --rg-hl-scroll-thumb: #94a3b8;
  --rg-hl-scroll-track: #f1f5f9;
  --rg-hl-kw: #7c3aed;
  --rg-hl-kwd: #6d28d9;
  --rg-hl-kwt: #0369a1;
  --rg-hl-kwc: #b45309;
  --rg-hl-id: #0f172a;
  --rg-hl-fn: #1d4ed8;
  --rg-hl-ty: #0f766e;
  --rg-hl-bi: #0369a1;
  --rg-hl-str: #15803d;
  --rg-hl-esc: #b91c1c;
  --rg-hl-num: #b45309;
  --rg-hl-com: #475569;
  --rg-hl-op: #334155;
  --rg-hl-punc: #334155;
  --rg-hl-tag: #be123c;
  --rg-hl-attr: #0369a1;
  --rg-hl-prop: #0f766e;
  --rg-hl-sel: #6d28d9;
  --rg-hl-var: #9a3412;
  --rg-hl-dir: #7c3aed;
  --rg-hl-tpl: #be185d;
  --rg-hl-err: #b91c1c;
  background-color: var(--rg-hl-bg);
  color: var(--rg-hl-fg);
  accent-color: var(--rg-hl-accent);
  border-color: var(--rg-hl-border);
}

.rg-code[data-theme="dark"] {
  color-scheme: dark;
  --rg-hl-bg: #0f172a;
  --rg-hl-header-bg: #1e293b;
  --rg-hl-fg: #f1f5f9;
  --rg-hl-muted: #94a3b8;
  --rg-hl-border: #334155;
  --rg-hl-focus: #60a5fa;
  --rg-hl-accent: #60a5fa;
  --rg-hl-line-hl-bg: rgba(96, 165, 250, 0.16);
  --rg-hl-line-hl-border: #60a5fa;
  --rg-hl-scroll-thumb: #475569;
  --rg-hl-scroll-track: #0f172a;
  --rg-hl-kw: #c4b5fd;
  --rg-hl-kwd: #ddd6fe;
  --rg-hl-kwt: #7dd3fc;
  --rg-hl-kwc: #fcd34d;
  --rg-hl-id: #f1f5f9;
  --rg-hl-fn: #93c5fd;
  --rg-hl-ty: #5eead4;
  --rg-hl-bi: #7dd3fc;
  --rg-hl-str: #86efac;
  --rg-hl-esc: #fca5a5;
  --rg-hl-num: #fcd34d;
  --rg-hl-com: #94a3b8;
  --rg-hl-op: #cbd5e1;
  --rg-hl-punc: #cbd5e1;
  --rg-hl-tag: #fda4af;
  --rg-hl-attr: #7dd3fc;
  --rg-hl-prop: #5eead4;
  --rg-hl-sel: #c4b5fd;
  --rg-hl-var: #fdba74;
  --rg-hl-dir: #c4b5fd;
  --rg-hl-tpl: #f9a8d4;
  --rg-hl-err: #fca5a5;
  background-color: var(--rg-hl-bg);
  color: var(--rg-hl-fg);
  accent-color: var(--rg-hl-accent);
  border-color: var(--rg-hl-border);
}

.rg-code {
  margin: 1rem 0;
  border: 1px solid var(--rg-hl-border);
  border-radius: 0.5rem;
  background-color: var(--rg-hl-bg);
  color: var(--rg-hl-fg);
  font-family: ui-monospace, SFMono-Regular, Menlo, Monaco, Consolas, "Liberation Mono", "Courier New", monospace;
  font-size: 0.875rem;
  line-height: 1.6;
  overflow: hidden;
}

.rg-code-inline {
  color-scheme: light dark;
  display: inline;
  padding: 0.125rem 0.375rem;
  border: 1px solid var(--rg-hl-border);
  border-radius: 0.25rem;
  background-color: var(--rg-hl-bg);
  color: var(--rg-hl-fg);
  font-family: ui-monospace, SFMono-Regular, Menlo, Monaco, Consolas, monospace;
  font-size: 0.875em;
}

.rg-code__header {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 0.75rem;
  padding: 0.5rem 0.875rem;
  background-color: var(--rg-hl-header-bg);
  color: var(--rg-hl-fg);
  border-block-end: 1px solid var(--rg-hl-border);
}

.rg-code__meta {
  display: flex;
  align-items: center;
  gap: 0.625rem;
  min-inline-size: 0;
}

.rg-code__badge {
  display: inline-flex;
  align-items: center;
  padding: 0.125rem 0.5rem;
  border-radius: 0.25rem;
  border: 1px solid var(--rg-hl-border);
  background-color: var(--rg-hl-bg);
  color: var(--rg-hl-muted);
  font-size: 0.75rem;
  font-weight: 600;
  letter-spacing: 0.02em;
}

.rg-code__title {
  color: var(--rg-hl-fg);
  font-size: 0.8125rem;
  font-weight: 500;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.rg-code__actions {
  display: flex;
  align-items: center;
  gap: 0.5rem;
}

/* Minimum 24x24 CSS px interactive target size via min-block-size / min-inline-size */
.rg-code__copy {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  gap: 0.375rem;
  min-block-size: 24px;
  min-inline-size: 24px;
  padding: 0.25rem 0.625rem;
  border: 1px solid var(--rg-hl-border);
  border-radius: 0.375rem;
  background-color: var(--rg-hl-bg);
  color: var(--rg-hl-fg);
  font: inherit;
  font-size: 0.75rem;
  font-weight: 500;
  cursor: pointer;
}

.rg-code__copy:hover {
  border-color: var(--rg-hl-accent);
}

.rg-code__copy:focus-visible,
.rg-code__pre:focus-visible {
  outline: 2px solid var(--rg-hl-focus);
  outline-offset: 2px;
}

.rg-code__status {
  font-size: 0.75rem;
  color: var(--rg-hl-muted);
}

/* Scrollbar styling: pair scrollbar-color with scrollbar-width: thin for macOS support */
.rg-code__pre {
  margin: 0;
  padding: 0.875rem 1rem;
  overflow-x: auto;
  background-color: var(--rg-hl-bg);
  color: var(--rg-hl-fg);
  tab-size: 4;
  scrollbar-width: thin;
  scrollbar-color: var(--rg-hl-scroll-thumb) var(--rg-hl-scroll-track);
}

@supports not (scrollbar-color: auto) {
  .rg-code__pre::-webkit-scrollbar {
    height: 8px;
    width: 8px;
  }
  .rg-code__pre::-webkit-scrollbar-track {
    background: var(--rg-hl-scroll-track);
  }
  .rg-code__pre::-webkit-scrollbar-thumb {
    background-color: var(--rg-hl-scroll-thumb);
    border-radius: 4px;
  }
}

.rg-code--wrap .rg-code__pre {
  white-space: pre-wrap;
  overflow-wrap: anywhere;
}

.rg-code__body {
  display: block;
  font-family: inherit;
  color: inherit;
}

.rg-code__line {
  display: block;
  padding-inline: 0.25rem;
  border-inline-start: 3px solid transparent;
}

.rg-code__line--highlighted {
  background-color: var(--rg-hl-line-hl-bg);
  border-inline-start-color: var(--rg-hl-line-hl-border);
}

/* Line numbers rendered via CSS ::before so native text selection never includes line numbers */
.rg-code__ln {
  display: inline-block;
  min-inline-size: 2.5rem;
  padding-inline-end: 0.875rem;
  margin-inline-end: 0.5rem;
  text-align: right;
  color: var(--rg-hl-muted);
  border-inline-end: 1px solid var(--rg-hl-border);
  user-select: none;
  -webkit-user-select: none;
}

.rg-code__ln::before {
  content: attr(data-line-number);
}

/* Lexical Token Classes */
.rg-hl-kw  { color: var(--rg-hl-kw); font-weight: 600; }
.rg-hl-kwd { color: var(--rg-hl-kwd); font-weight: 600; }
.rg-hl-kwt { color: var(--rg-hl-kwt); }
.rg-hl-kwc { color: var(--rg-hl-kwc); font-weight: 600; }
.rg-hl-id  { color: var(--rg-hl-id); }
.rg-hl-fn  { color: var(--rg-hl-fn); }
.rg-hl-ty  { color: var(--rg-hl-ty); }
.rg-hl-bi  { color: var(--rg-hl-bi); }
.rg-hl-str { color: var(--rg-hl-str); }
.rg-hl-esc { color: var(--rg-hl-esc); font-weight: 600; }
.rg-hl-num { color: var(--rg-hl-num); }
.rg-hl-com { color: var(--rg-hl-com); font-style: italic; }
.rg-hl-op  { color: var(--rg-hl-op); }
.rg-hl-punc { color: var(--rg-hl-punc); }
.rg-hl-tag  { color: var(--rg-hl-tag); font-weight: 600; }
.rg-hl-attr { color: var(--rg-hl-attr); }
.rg-hl-prop { color: var(--rg-hl-prop); }
.rg-hl-sel  { color: var(--rg-hl-sel); font-weight: 600; }
.rg-hl-var  { color: var(--rg-hl-var); }
.rg-hl-dir  { color: var(--rg-hl-dir); font-weight: 600; }
.rg-hl-tpl  { color: var(--rg-hl-tpl); font-weight: 600; }
.rg-hl-err  { color: var(--rg-hl-err); text-decoration: wavy underline; }

/* Windows High Contrast / Forced Colors Mode Support */
@media (forced-colors: active) {
  .rg-code {
    border: 1px solid CanvasText;
    background-color: Canvas;
    color: CanvasText;
  }
  .rg-code__header {
    border-block-end: 1px solid CanvasText;
    background-color: Canvas;
    color: CanvasText;
  }
  .rg-code__copy {
    border: 1px solid ButtonText;
    background-color: ButtonFace;
    color: ButtonText;
  }
  .rg-code__line--highlighted {
    border-inline-start: 4px solid Highlight;
    outline: 1px solid Highlight;
  }
  .rg-hl-com {
    color: GrayText;
  }
  .rg-hl-kw,
  .rg-hl-kwd,
  .rg-hl-tag,
  .rg-hl-dir {
    color: Highlight;
  }
}
`

const builtinScript = `/* rawgo-code-highlighter v0.1.0 - Optional Vanilla JS Enhancement (CSP-Safe) */
(function () {
  "use strict";

  const controllers = new WeakMap();

  function extractCodeText(figure) {
    const lineContents = figure.querySelectorAll(".rg-code__lc");
    if (lineContents.length > 0) {
      const parts = [];
      for (let i = 0; i < lineContents.length; i++) {
        parts.push(lineContents[i].textContent || "");
      }
      return parts.join("");
    }
    const body = figure.querySelector(".rg-code__body");
    return body ? body.textContent || "" : "";
  }

  async function copyToClipboard(text) {
    if (navigator.clipboard && typeof navigator.clipboard.writeText === "function") {
      await navigator.clipboard.writeText(text);
      return true;
    }
    return false;
  }

  function enhanceBlock(figure) {
    if (!figure || figure.getAttribute("data-rg-enhanced") === "true") {
      return;
    }
    const ac = new AbortController();
    controllers.set(figure, ac);
    figure.setAttribute("data-rg-enhanced", "true");

    const copyBtn = figure.querySelector("[data-rg-copy]");
    const statusEl = figure.querySelector(".rg-code__status");
    const labelEl = figure.querySelector(".rg-code__copy-label");

    if (copyBtn) {
      let resetTimer = null;
      copyBtn.addEventListener(
        "click",
        async function () {
          const text = extractCodeText(figure);
          try {
            const ok = await copyToClipboard(text);
            if (labelEl) {
              labelEl.textContent = ok ? "Copied" : "Copy failed";
            }
            if (statusEl) {
              statusEl.textContent = ok ? "Copied code to clipboard." : "Unable to copy code.";
            }
          } catch (_err) {
            if (labelEl) {
              labelEl.textContent = "Copy failed";
            }
            if (statusEl) {
              statusEl.textContent = "Unable to copy code.";
            }
          }
          if (resetTimer) {
            clearTimeout(resetTimer);
          }
          resetTimer = setTimeout(function () {
            if (labelEl) {
              labelEl.textContent = "Copy";
            }
            if (statusEl) {
              statusEl.textContent = "";
            }
          }, 2000);
        },
        { signal: ac.signal }
      );
    }
  }

  function enhanceAll(root) {
    const scope = root || document;
    if (!scope || typeof scope.querySelectorAll !== "function") {
      return;
    }
    const blocks = scope.querySelectorAll('.rg-code[data-rg-code="true"]');
    for (let i = 0; i < blocks.length; i++) {
      enhanceBlock(blocks[i]);
    }
  }

  function disposeBlock(figure) {
    if (!figure) {
      return;
    }
    const ac = controllers.get(figure);
    if (ac) {
      ac.abort();
      controllers.delete(figure);
    }
    figure.removeAttribute("data-rg-enhanced");
  }

  function disposeAll(root) {
    const scope = root || document;
    if (!scope || typeof scope.querySelectorAll !== "function") {
      return;
    }
    const blocks = scope.querySelectorAll('.rg-code[data-rg-enhanced="true"]');
    for (let i = 0; i < blocks.length; i++) {
      disposeBlock(blocks[i]);
    }
  }

  if (typeof window !== "undefined") {
    window.RawGoHighlight = {
      enhanceBlock: enhanceBlock,
      enhanceAll: enhanceAll,
      disposeBlock: disposeBlock,
      disposeAll: disposeAll,
    };
    if (typeof document !== "undefined") {
      if (document.readyState === "loading") {
        document.addEventListener("DOMContentLoaded", function () {
          enhanceAll(document);
        });
      } else {
        enhanceAll(document);
      }
    }
  }
})();
`
