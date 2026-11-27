package console

import (
	"fmt"
	"html"
	"strings"
)

// RenderConsolePageHTML renders the complete server-rendered, progressively enhanced,
// WCAG 2.2 AA accessible RawX Operator Console HTML document.
func RenderConsolePageHTML(snap ConsoleSnapshot) string {
	var b strings.Builder
	b.Grow(48 * 1024)

	esc := html.EscapeString
	csrfHidden := `<input type="hidden" name="_csrf" value="` + esc(snap.CSRFToken) + `">`

	b.WriteString(`<!doctype html>
<html lang="en">
<head>
  <meta charset="utf-8">
  <meta name="viewport" content="width=device-width, initial-scale=1">
  <meta name="color-scheme" content="light dark">
  <script>
    (() => {
      try {
        const pref = localStorage.getItem('rawx-theme');
        if (pref === 'light' || pref === 'dark') {
          const meta = document.querySelector('meta[name="color-scheme"]');
          if (meta) meta.content = pref;
        }
      } catch (_) {}
    })();
  </script>
  <title>RawX Operator Console — Multi-Ecosystem Forge &amp; Cloud Control Plane</title>
  <style>
    @layer reset, tokens, base, components, utilities;

    @property --fade-start {
      syntax: "<length>";
      inherits: false;
      initial-value: 0px;
    }
    @property --fade-end {
      syntax: "<length>";
      inherits: false;
      initial-value: 0px;
    }

    @layer reset {
      html {
        box-sizing: border-box;
        -webkit-text-size-adjust: 100%;
      }
      body, h1, h2, h3, p, figure, pre, fieldset {
        margin: 0;
      }
      button, input, select, textarea {
        font: inherit;
        color: inherit;
      }
      table {
        border-collapse: collapse;
        inline-size: 100%;
      }
    }

    @layer tokens {
      :root {
        color-scheme: light dark;
        --bg-canvas: #f5f7fb;
        --bg-surface: #ffffff;
        --bg-subtle: #edf1f7;
        --bg-elevated: #ffffff;
        --ink-primary: #0f172a;
        --ink-secondary: #334155;
        --ink-muted: #475569;
        --border-subtle: #cbd5e1;
        --border-strong: #94a3b8;
        --accent: #0f5bd8;
        --accent-strong: #0b46a8;
        --accent-ink: #ffffff;
        --danger: #b91c1c;
        --danger-ink: #ffffff;
        --ok-bg: #dcfce7;
        --ok-ink: #14532d;
        --warn-bg: #fef3c7;
        --warn-ink: #78350f;
        --err-bg: #fee2e2;
        --err-ink: #7f1d1d;
        --info-bg: #e0f2fe;
        --info-ink: #0c4a6e;
        --focus-ring: #0f5bd8;
        --scrollbar-thumb: #64748b;
        --radius-md: 0.625rem;
        --radius-sm: 0.375rem;
        --font-sans: system-ui, -apple-system, BlinkMacSystemFont, "Segoe UI", sans-serif;
        --font-mono: ui-monospace, "SFMono-Regular", Menlo, Consolas, monospace;

        scrollbar-width: thin;
        scrollbar-color: var(--scrollbar-thumb) var(--bg-subtle);
      }

      @media (prefers-color-scheme: dark) {
        :root {
          --bg-canvas: #0b1120;
          --bg-surface: #111827;
          --bg-subtle: #1e293b;
          --bg-elevated: #1f2937;
          --ink-primary: #f1f5f9;
          --ink-secondary: #cbd5e1;
          --ink-muted: #94a3b8;
          --border-subtle: #334155;
          --border-strong: #475569;
          --accent: #3b82f6;
          --accent-strong: #60a5fa;
          --accent-ink: #081020;
          --danger: #ef4444;
          --danger-ink: #081020;
          --ok-bg: #052e16;
          --ok-ink: #bbf7d0;
          --warn-bg: #451a03;
          --warn-ink: #fde68a;
          --err-bg: #450a0a;
          --err-ink: #fecaca;
          --info-bg: #082f49;
          --info-ink: #bae6fd;
          --focus-ring: #60a5fa;
          --scrollbar-thumb: #94a3b8;
        }
      }

      :root:has(> head > meta[name="color-scheme"][content="dark"]) {
        color-scheme: dark;
        --bg-canvas: #0b1120;
        --bg-surface: #111827;
        --bg-subtle: #1e293b;
        --bg-elevated: #1f2937;
        --ink-primary: #f1f5f9;
        --ink-secondary: #cbd5e1;
        --ink-muted: #94a3b8;
        --border-subtle: #334155;
        --border-strong: #475569;
        --accent: #3b82f6;
        --accent-strong: #60a5fa;
        --accent-ink: #081020;
        --danger: #ef4444;
        --danger-ink: #081020;
        --ok-bg: #052e16;
        --ok-ink: #bbf7d0;
        --warn-bg: #451a03;
        --warn-ink: #fde68a;
        --err-bg: #450a0a;
        --err-ink: #fecaca;
        --info-bg: #082f49;
        --info-ink: #bae6fd;
        --focus-ring: #60a5fa;
        --scrollbar-thumb: #94a3b8;
      }

      :root:has(> head > meta[name="color-scheme"][content="light"]) {
        color-scheme: light;
        --bg-canvas: #f5f7fb;
        --bg-surface: #ffffff;
        --bg-subtle: #edf1f7;
        --bg-elevated: #ffffff;
        --ink-primary: #0f172a;
        --ink-secondary: #334155;
        --ink-muted: #475569;
        --border-subtle: #cbd5e1;
        --border-strong: #94a3b8;
        --accent: #0f5bd8;
        --accent-strong: #0b46a8;
        --accent-ink: #ffffff;
        --danger: #b91c1c;
        --danger-ink: #ffffff;
        --ok-bg: #dcfce7;
        --ok-ink: #14532d;
        --warn-bg: #fef3c7;
        --warn-ink: #78350f;
        --err-bg: #fee2e2;
        --err-ink: #7f1d1d;
        --info-bg: #e0f2fe;
        --info-ink: #0c4a6e;
        --focus-ring: #0f5bd8;
        --scrollbar-thumb: #64748b;
      }
    }

    @layer base {
      body {
        font-family: var(--font-sans);
        line-height: 1.5;
        background-color: var(--bg-canvas);
        color: var(--ink-primary);
        min-block-size: 100dvh;
      }
      :focus-visible {
        outline: 3px solid var(--focus-ring);
        outline-offset: 2px;
      }
      code, pre {
        font-family: var(--font-mono);
        font-size: 0.875rem;
      }
    }

    @layer components {
      .skip-link {
        position: absolute;
        inset-block-start: -10rem;
        inset-inline-start: 1rem;
        padding-block: 0.5rem;
        padding-inline: 1rem;
        background: var(--accent);
        color: var(--accent-ink);
        border-radius: var(--radius-sm);
        font-weight: 600;
        z-index: 100;
      }
      .skip-link:focus {
        inset-block-start: 0.75rem;
      }

      .console-header {
        background: var(--bg-surface);
        border-block-end: 1px solid var(--border-subtle);
        padding-block: 1rem;
        padding-inline: clamp(1rem, 3vw, 2rem);
        display: flex;
        flex-wrap: wrap;
        align-items: center;
        justify-content: space-between;
        gap: 1rem;
      }
      .brand-title {
        font-size: clamp(1.25rem, 2.2vw, 1.6rem);
        font-weight: 700;
        letter-spacing: -0.01em;
      }
      .brand-sub {
        color: var(--ink-secondary);
        font-size: 0.9rem;
      }

      .header-controls {
        display: flex;
        flex-wrap: wrap;
        align-items: center;
        gap: 0.75rem;
      }

      .theme-switcher {
        border: 1px solid var(--border-subtle);
        border-radius: var(--radius-sm);
        padding-block: 0.2rem;
        padding-inline: 0.35rem;
        display: inline-flex;
        align-items: center;
        gap: 0.25rem;
        background: var(--bg-subtle);
      }
      .theme-switcher label {
        display: inline-flex;
        align-items: center;
        justify-content: center;
        min-block-size: 28px;
        min-inline-size: 44px;
        padding-inline: 0.5rem;
        border-radius: 0.25rem;
        font-size: 0.82rem;
        font-weight: 600;
        cursor: pointer;
      }
      .theme-switcher input[type="radio"] {
        position: absolute;
        opacity: 0;
        inline-size: 1px;
        block-size: 1px;
      }
      .theme-switcher label:has(input:checked) {
        background: var(--bg-surface);
        color: var(--ink-primary);
        box-shadow: 0 1px 2px rgba(0, 0, 0, 0.12);
      }
      .theme-switcher label:has(input:focus-visible) {
        outline: 3px solid var(--focus-ring);
        outline-offset: 2px;
      }

      .btn {
        display: inline-flex;
        align-items: center;
        justify-content: center;
        gap: 0.4rem;
        min-block-size: 36px;
        min-inline-size: 36px;
        padding-block: 0.45rem;
        padding-inline: 0.85rem;
        border-radius: var(--radius-sm);
        border: 1px solid var(--border-strong);
        background: var(--bg-surface);
        color: var(--ink-primary);
        font-size: 0.88rem;
        font-weight: 600;
        cursor: pointer;
        text-decoration: none;
      }
      .btn:hover:not(:disabled) {
        background: var(--bg-subtle);
      }
      .btn-primary {
        background: var(--accent);
        color: var(--accent-ink);
        border-color: transparent;
      }
      .btn-primary:hover:not(:disabled) {
        background: var(--accent-strong);
      }
      .btn-danger {
        background: var(--danger);
        color: var(--danger-ink);
        border-color: transparent;
      }
      .btn-danger:hover:not(:disabled) {
        filter: brightness(1.08);
      }
      .btn:disabled {
        opacity: 0.55;
        cursor: not-allowed;
      }

      .workbench-shell {
        max-inline-size: 86rem;
        margin-inline: auto;
        padding-block: 1.25rem 3rem;
        padding-inline: clamp(1rem, 3vw, 2rem);
        display: grid;
        gap: 1.25rem;
      }

      .status-banner {
        padding-block: 0.75rem;
        padding-inline: 1rem;
        border-radius: var(--radius-md);
        border: 1px solid var(--border-subtle);
        font-weight: 600;
        display: flex;
        flex-wrap: wrap;
        align-items: center;
        justify-content: space-between;
        gap: 0.75rem;
      }
      .status-banner[data-severity="success"] { background: var(--ok-bg); color: var(--ok-ink); }
      .status-banner[data-severity="warning"] { background: var(--warn-bg); color: var(--warn-ink); }
      .status-banner[data-severity="danger"]  { background: var(--err-bg); color: var(--err-ink); }
      .status-banner[data-severity="info"]    { background: var(--info-bg); color: var(--info-ink); }

      .kpi-grid {
        display: grid;
        grid-template-columns: repeat(auto-fit, minmax(14rem, 1fr));
        gap: 0.9rem;
      }
      .kpi-card {
        background: var(--bg-surface);
        border: 1px solid var(--border-subtle);
        border-radius: var(--radius-md);
        padding: 1rem;
        display: grid;
        gap: 0.25rem;
      }
      .kpi-label {
        font-size: 0.8rem;
        text-transform: uppercase;
        letter-spacing: 0.04em;
        color: var(--ink-muted);
        font-weight: 700;
      }
      .kpi-value {
        font-size: 1.35rem;
        font-weight: 700;
      }
      .kpi-meta {
        font-size: 0.82rem;
        color: var(--ink-secondary);
      }

      /* Accessible Tabs with scroll-driven fade masks and forced-colors-safe border indicator */
      .tablist {
        --fade-size: 2rem;
        display: flex;
        gap: 0.25rem;
        overflow-x: auto;
        scroll-padding-inline: var(--fade-size);
        scrollbar-width: none;
        border-block-end: 1px solid var(--border-subtle);
        transition: --fade-start 0.2s, --fade-end 0.2s;
        mask-image: linear-gradient(
          to right,
          transparent,
          black var(--fade-start),
          black calc(100% - var(--fade-end)),
          transparent
        );
      }
      .tablist.more-start { --fade-start: var(--fade-size); }
      .tablist.more-end   { --fade-end: var(--fade-size); }
      .tablist::-webkit-scrollbar {
        display: none;
      }
      @supports (animation-timeline: scroll()) {
        @keyframes rawx-reveal-start { from { --fade-start: 0px; } to { --fade-start: var(--fade-size); } }
        @keyframes rawx-reveal-end   { from { --fade-end: var(--fade-size); } to { --fade-end: 0px; } }
        .tablist {
          animation: rawx-reveal-start linear both, rawx-reveal-end linear both;
          animation-timeline: scroll(self inline);
          animation-range: 0px var(--fade-size), calc(100% - var(--fade-size)) 100%;
        }
      }
      [role="tab"] {
        position: relative;
        flex-shrink: 0;
        min-block-size: 42px;
        padding-block: 0.65rem;
        padding-inline: 1rem;
        border: 0;
        background: transparent;
        color: var(--ink-secondary);
        font-weight: 600;
        cursor: pointer;
      }
      [role="tab"]:hover:not(:disabled) {
        color: var(--ink-primary);
        background: var(--bg-subtle);
      }
      [role="tab"][aria-selected="true"] {
        color: var(--ink-primary);
      }
      [role="tab"][aria-selected="true"]::after {
        content: "";
        position: absolute;
        inset-inline: 0;
        inset-block-end: 0;
        border-block-end: 3px solid currentColor;
      }

      /* Put all visual box styles on inner wrapper because hidden="until-found" retains outer box geometry */
      .tabpanel-inner {
        margin-block-start: 1rem;
        background: var(--bg-surface);
        border: 1px solid var(--border-subtle);
        border-radius: var(--radius-md);
        padding: clamp(1rem, 2.5vw, 1.5rem);
        display: grid;
        gap: 1.25rem;
      }

      .action-bar {
        display: flex;
        flex-wrap: wrap;
        align-items: end;
        gap: 0.75rem;
        padding: 0.9rem;
        background: var(--bg-subtle);
        border-radius: var(--radius-sm);
      }
      .action-bar-title {
        inline-size: 100%;
        font-size: 1rem;
      }
      .inline-action-form {
        display: flex;
        flex-wrap: wrap;
        align-items: end;
        gap: 0.65rem;
      }
      .field-group {
        display: grid;
        gap: 0.3rem;
      }
      .field-group label {
        font-size: 0.82rem;
        font-weight: 600;
        color: var(--ink-secondary);
      }
      .field-group select {
        min-block-size: 36px;
        padding-inline: 0.65rem;
        border-radius: var(--radius-sm);
        border: 1px solid var(--border-strong);
        background: var(--bg-surface);
      }

      /* Container-queried Responsive Tables */
      .table-wrapper {
        container-type: inline-size;
        overflow-x: auto;
        border: 1px solid var(--border-subtle);
        border-radius: var(--radius-sm);
        scrollbar-width: thin;
        scrollbar-color: var(--scrollbar-thumb) var(--bg-subtle);
      }
      .data-table th,
      .data-table td {
        padding-block: 0.65rem;
        padding-inline: 0.85rem;
        text-align: start;
        border-block-end: 1px solid var(--border-subtle);
        font-size: 0.9rem;
      }
      .data-table thead th {
        position: sticky;
        inset-block-start: 0;
        background: var(--bg-subtle);
        font-weight: 700;
        z-index: 2;
      }
      .data-table tbody th[scope="row"] {
        position: sticky;
        inset-inline-start: 0;
        background: var(--bg-surface);
        font-weight: 600;
        z-index: 1;
      }

      @container (width < 640px) {
        .data-table thead {
          display: none;
        }
        .data-table tbody tr {
          display: block;
          padding: 0.75rem;
          border-block-end: 2px solid var(--border-subtle);
        }
        .data-table tbody th[scope="row"] {
          position: static;
          display: block;
          padding-inline: 0;
          border-block-end: 0;
          font-size: 1rem;
        }
        .data-table tbody td {
          display: flex;
          justify-content: space-between;
          gap: 0.75rem;
          padding-inline: 0;
          border-block-end: 1px dashed var(--border-subtle);
        }
        .data-table tbody td:nth-child(2)::before { content: var(--label-2) ": "; font-weight: 600; }
        .data-table tbody td:nth-child(3)::before { content: var(--label-3) ": "; font-weight: 600; }
        .data-table tbody td:nth-child(4)::before { content: var(--label-4) ": "; font-weight: 600; }
        .data-table tbody td:nth-child(5)::before { content: var(--label-5) ": "; font-weight: 600; }
        .data-table tbody td:nth-child(6)::before { content: var(--label-6) ": "; font-weight: 600; }
      }

      .spec-grid {
        display: grid;
        grid-template-columns: repeat(auto-fit, minmax(20rem, 1fr));
        gap: 1rem;
      }
      pre[role="region"] {
        background: var(--bg-subtle);
        border: 1px solid var(--border-subtle);
        border-radius: var(--radius-sm);
        padding: 0.85rem;
        max-block-size: 22rem;
        overflow: auto;
        scrollbar-width: thin;
        scrollbar-color: var(--scrollbar-thumb) var(--bg-subtle);
      }

      .badge {
        display: inline-block;
        padding-block: 0.15rem;
        padding-inline: 0.5rem;
        border-radius: 999px;
        font-size: 0.78rem;
        font-weight: 700;
        background: var(--info-bg);
        color: var(--info-ink);
      }
      .badge-ok {
        background: var(--ok-bg);
        color: var(--ok-ink);
      }

      .sankey-shell svg {
        max-inline-size: 100%;
        block-size: auto;
      }

      /* Declarative Non-Modal Inspector Dialog Popover */
      [popover] {
        margin: auto;
        max-inline-size: min(34rem, calc(100vw - 2rem));
        padding: 1.25rem;
        border-radius: var(--radius-md);
        border: 1px solid var(--border-strong);
        background: var(--bg-elevated);
        color: var(--ink-primary);
        box-shadow: 0 16px 40px rgba(0, 0, 0, 0.25);
      }
      [popover]:where(:popover-open, .\:popover-open) {
        display: grid;
        gap: 0.85rem;
      }

      /* Native Modal Dialogs + Scroll Lock without touching html/body overflow */
      dialog:not([popover]) {
        max-inline-size: min(30rem, calc(100vw - 2rem));
        padding: 1.35rem;
        border-radius: var(--radius-md);
        border: 1px solid var(--border-strong);
        background: var(--bg-elevated);
        color: var(--ink-primary);
      }
      dialog:not([popover])[open] {
        display: grid;
        gap: 1rem;
      }
      dialog:modal {
        overscroll-behavior: contain;
      }
      dialog::backdrop {
        background: rgba(15, 23, 42, 0.58);
        overflow: hidden;
        overscroll-behavior: contain;
      }
      .dialog-actions {
        display: flex;
        justify-content: flex-end;
        gap: 0.65rem;
      }

      @supports not (scrollbar-color: auto) {
        .table-wrapper::-webkit-scrollbar,
        pre[role="region"]::-webkit-scrollbar {
          width: 10px;
          height: 10px;
        }
        .table-wrapper::-webkit-scrollbar-thumb,
        pre[role="region"]::-webkit-scrollbar-thumb {
          background: var(--scrollbar-thumb);
        }
        .table-wrapper::-webkit-scrollbar-track,
        pre[role="region"]::-webkit-scrollbar-track {
          background: var(--bg-subtle);
        }
      }
    }

    @layer utilities {
      .visually-hidden {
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
      @media (prefers-reduced-motion: reduce) {
        *, *::before, *::after {
          animation-duration: 0.01ms !important;
          transition-duration: 0.01ms !important;
        }
      }
    }
  </style>
</head>
<body>
  <a class="skip-link" href="#main-content">Skip to operator workbench</a>

  <header class="console-header">
    <div>
      <h1 class="brand-title">RawX Operator Console</h1>
      <p class="brand-sub">Unified <code>rawx.profile/v1</code> ecosystems, kernel/WASI isolation gates &amp; multi-tenant control plane</p>
    </div>
    <div class="header-controls">
      <button type="button" class="btn" id="substrate-trigger" commandfor="host-substrate-popover" command="toggle-popover">
        Inspect Host Substrates
      </button>

      <fieldset class="theme-switcher">
        <legend class="visually-hidden">Color scheme</legend>
        <label for="theme-system">
          <input type="radio" id="theme-system" name="theme-mode" value="system" checked>
          Auto
        </label>
        <label for="theme-light">
          <input type="radio" id="theme-light" name="theme-mode" value="light">
          Light
        </label>
        <label for="theme-dark">
          <input type="radio" id="theme-dark" name="theme-mode" value="dark">
          Dark
        </label>
      </fieldset>
    </div>
  </header>

  <dialog id="host-substrate-popover" popover aria-labelledby="substrate-popover-title">
    <h2 id="substrate-popover-title">Host Isolation &amp; Toolchain Probe</h2>
    <p>Probed live via <code>deploy.ProbeHostCapabilities</code>:</p>
    <ul>
      <li><strong>Host OS / Arch:</strong> <code id="pop-os">`)
	b.WriteString(esc(snap.HostCapabilities.GOOS + "/" + snap.HostCapabilities.GOARCH))
	b.WriteString(`</code></li>
      <li><strong>RawGo WASI Preview1 Capability VM:</strong> <code>enabled (zero-dependency)</code></li>
      <li><strong>Linux Unified cgroup v2:</strong> <code>`)
	b.WriteString(fmt.Sprintf("%v", snap.HostCapabilities.CgroupV2Unified))
	b.WriteString(`</code></li>
      <li><strong>Linux Seccomp-BPF + OCI Runtime:</strong> <code>`)
	b.WriteString(fmt.Sprintf("%v", snap.HostCapabilities.SupportsLinuxOCI()))
	b.WriteString(`</code></li>
      <li><strong>Linux KVM + Firecracker microVM:</strong> <code>`)
	b.WriteString(fmt.Sprintf("%v", snap.HostCapabilities.SupportsFirecrackerKVM()))
	b.WriteString(`</code></li>
    </ul>
    <div class="dialog-actions">
      <button type="button" class="btn" id="substrate-close-btn" commandfor="host-substrate-popover" command="hide-popover">Close</button>
    </div>
  </dialog>

  <main id="main-content" tabindex="-1" class="workbench-shell">
    <div id="live-banner" role="status" aria-live="polite" class="status-banner" data-severity="`)
	b.WriteString(esc(snap.LastBannerSeverity))
	b.WriteString(`">
      <span id="live-banner-text">`)
	b.WriteString(esc(snap.LastBanner))
	b.WriteString(`</span>
      <small id="live-generated-at">Updated `)
	b.WriteString(esc(snap.GeneratedAt))
	b.WriteString(`</small>
    </div>

    <div>
      <h2 id="kpi-heading" class="visually-hidden">Platform Operational Summary</h2>
      <div class="kpi-grid">
        <article class="kpi-card">
          <span class="kpi-label">Forge Active Release</span>
          <strong class="kpi-value" id="kpi-forge-release">`)
	b.WriteString(esc(snap.ForgeEnv.ActiveReleaseID))
	b.WriteString(`</strong>
          <span class="kpi-meta" id="kpi-forge-meta">Env <code>`)
	b.WriteString(esc(snap.ForgeEnv.EnvID))
	b.WriteString(`</code> · Epoch <span id="kpi-forge-epoch">`)
	b.WriteString(fmt.Sprintf("%d", snap.ForgeEnv.LastEpoch))
	b.WriteString(`</span></span>
        </article>
        <article class="kpi-card">
          <span class="kpi-label">Versioned Profiles</span>
          <strong class="kpi-value">`)
	b.WriteString(fmt.Sprintf("%d", len(snap.Profiles)))
	b.WriteString(` ecosystems</strong>
          <span class="kpi-meta"><code>rawx.profile/v1</code> catalog</span>
        </article>
        <article class="kpi-card">
          <span class="kpi-label">Untrusted WASI Sandbox</span>
          <strong class="kpi-value">Active</strong>
          <span class="kpi-meta"><code>wasi-worker/v1</code> · Fuel + VFS gated</span>
        </article>
        <article class="kpi-card">
          <span class="kpi-label">Metering Reconciliation</span>
          <strong class="kpi-value" id="kpi-metering-state">Matched (0 drift)</strong>
          <span class="kpi-meta">Tumbling window + journal dedup</span>
        </article>
      </div>
    </div>

    <div>
      <h2 id="workbench-views-title" class="visually-hidden">Operator Workbench Views</h2>

      <div role="tablist" aria-labelledby="workbench-views-title" focusgroup="tablist nomemory" class="tablist">
        <button type="button" role="tab" id="tab-overview" aria-selected="true" focusgroupstart>
          Live Topology &amp; Operations
        </button>
        <button type="button" role="tab" id="tab-ecosystems" aria-selected="false" tabindex="-1">
          Ecosystem Catalog (` + fmt.Sprintf("%d", len(snap.Profiles)) + `)
        </button>
        <button type="button" role="tab" id="tab-polyglot" aria-selected="false" tabindex="-1">
          Polyglot Runtime &amp; W3C Traces
        </button>
        <button type="button" role="tab" id="tab-isolation" aria-selected="false" tabindex="-1">
          Linux OCI / cgroupv2 / Firecracker Specs
        </button>
        <button type="button" role="tab" id="tab-audit" aria-selected="false" tabindex="-1">
          Correlated Audit Trail
        </button>
      </div>

      <!-- Panel 1: Live Topology & Interactive Operations -->
      <div role="tabpanel" id="panel-overview" aria-labelledby="tab-overview">
        <div class="tabpanel-inner">
          <div class="sankey-shell" id="sankey-container">
            `)
	b.WriteString(snap.SankeyHTML)
	b.WriteString(`
          </div>

          <div class="action-bar" role="group" aria-labelledby="forge-actions-heading">
            <h3 id="forge-actions-heading" class="action-bar-title">RawXForge Customer-Host Operations (TLS 1.3 <code>rawx.agent/v1</code>)</h3>
            <form method="post" action="/actions/forge-deploy" class="async-action-form inline-action-form">
              ` + csrfHidden + `
              <div class="field-group">
                <label for="forge-release-select">Target Attested Release</label>
                <select id="forge-release-select" name="release_id">
                  <option value="rel-v3">rel-v3 (static-edge/v1)</option>
                  <option value="rel-v2">rel-v2 (static-edge/v1)</option>
                  <option value="rel-v1">rel-v1 (static-edge/v1)</option>
                </select>
              </div>
              <button type="submit" class="btn btn-primary">Promote Release</button>
            </form>

            <button type="button" class="btn btn-danger" commandfor="rollback-confirm-dialog" command="show-modal">
              Rollback to rel-v1…
            </button>
          </div>

          <div class="action-bar" role="group" aria-labelledby="cloud-actions-heading">
            <h3 id="cloud-actions-heading" class="action-bar-title">RawXCloud Untrusted Sandbox &amp; Metering Controls</h3>
            <form method="post" action="/actions/wasi-invoke" class="async-action-form">
              ` + csrfHidden + `
              <button type="submit" class="btn btn-primary">Invoke WASI Worker</button>
            </form>
            <form method="post" action="/actions/wasi-escape-test" class="async-action-form">
              ` + csrfHidden + `
              <button type="submit" class="btn">Test WASI <code>../../etc/passwd</code> Escape</button>
            </form>
            <button type="button" class="btn btn-danger" commandfor="fuel-bomb-dialog" command="show-modal">
              Detonate WASI Fuel Bomb…
            </button>
            <form method="post" action="/actions/untrusted-native-gate" class="async-action-form">
              ` + csrfHidden + `
              <button type="submit" class="btn">Probe Untrusted OCI Host Gate</button>
            </form>
            <form method="post" action="/actions/reconcile-metering" class="async-action-form">
              ` + csrfHidden + `
              <button type="submit" class="btn">Flush &amp; Reconcile Metering</button>
            </form>
          </div>

          <h3 id="cloud-tenants-table-heading">Active Multi-Tenant Cloud Runtimes &amp; Reconciled Usage</h3>
          <div tabindex="0" role="region" aria-labelledby="cloud-tenants-table-heading" class="table-wrapper">
            <table class="data-table" style="--label-2:'Domain';--label-3:'Profile';--label-4:'Isolation Tier';--label-5:'Requests / CPU';--label-6:'Reconciliation';">
              <caption class="visually-hidden">Active RawXCloud tenants, deployment profiles, isolation boundaries, and reconciled metering</caption>
              <thead>
                <tr>
                  <th scope="col">Tenant</th>
                  <th scope="col">Domain</th>
                  <th scope="col">Profile</th>
                  <th scope="col">Isolation Tier</th>
                  <th scope="col">Requests / CPU</th>
                  <th scope="col">Reconciliation</th>
                </tr>
              </thead>
              <tbody id="cloud-tenants-tbody">
`)
	for _, t := range snap.CloudTenants {
		rec := snap.Reconciliations[t.TenantID]
		recText := "Matched"
		if !rec.Matched {
			recText = "Drift"
		}
		b.WriteString(fmt.Sprintf(`                <tr>
                  <th scope="row"><code>%s</code></th>
                  <td><code>%s</code></td>
                  <td><span class="badge">%s</span></td>
                  <td><code>%s</code></td>
                  <td>%d req · %d ms CPU · %d B egress</td>
                  <td><span class="badge badge-ok">%s</span></td>
                </tr>
`,
			esc(t.TenantID),
			esc(t.Domain),
			esc(t.ActiveProfile),
			esc(string(t.IsolationTier)),
			t.Authoritative.Requests,
			t.Authoritative.CPUMillis,
			t.Authoritative.EgressBytes,
			esc(recText),
		))
	}
	b.WriteString(`              </tbody>
            </table>
          </div>
        </div>
      </div>

      <!-- Panel 2: Ecosystem Catalog -->
      <div role="tabpanel" id="panel-ecosystems" aria-labelledby="tab-ecosystems" hidden="until-found">
        <div class="tabpanel-inner">
          <h3 id="ecosystems-table-heading">Versioned <code>rawx.profile/v1</code> Multi-Ecosystem Catalog</h3>
          <div tabindex="0" role="region" aria-labelledby="ecosystems-table-heading" class="table-wrapper">
            <table class="data-table" style="--label-2:'Ecosystem';--label-3:'Entrypoint';--label-4:'Default Tier';--label-5:'Untrusted Tier';--label-6:'Protocols';">
              <caption class="visually-hidden">Supported rawx.profile/v1 deployment profiles and isolation tiers</caption>
              <thead>
                <tr>
                  <th scope="col">Profile</th>
                  <th scope="col">Ecosystem</th>
                  <th scope="col">Entrypoint</th>
                  <th scope="col">Default Tier</th>
                  <th scope="col">Untrusted Tier</th>
                  <th scope="col">Protocols</th>
                </tr>
              </thead>
              <tbody>
`)
	for _, p := range snap.Profiles {
		b.WriteString(fmt.Sprintf(`                <tr>
                  <th scope="row"><code>%s</code></th>
                  <td>%s</td>
                  <td><code>%s</code></td>
                  <td><code>%s</code></td>
                  <td><code>%s</code></td>
                  <td>%s</td>
                </tr>
`,
			esc(p.Name),
			esc(p.Ecosystem),
			esc(p.Entrypoint),
			esc(p.Metadata["default_isolation"]),
			esc(p.Metadata["untrusted_tier"]),
			esc(strings.Join(p.NetworkProtocols, ", ")),
		))
	}
	b.WriteString(`              </tbody>
            </table>
          </div>
        </div>
      </div>

      <!-- Panel 3: Polyglot Runtime, Canary Rollouts, Edge WAF & W3C Distributed Traces -->
      <div role="tabpanel" id="panel-polyglot" aria-labelledby="tab-polyglot" hidden="until-found">
        <div class="tabpanel-inner">
          <div class="action-bar" role="group" aria-labelledby="polyglot-actions-heading">
            <h3 id="polyglot-actions-heading" class="action-bar-title">Polyglot Runtime, Progressive Canary &amp; Edge L7 WAF</h3>
            <form method="post" action="/actions/polyglot-trace-waf" class="async-action-form">
              ` + csrfHidden + `
              <button type="submit" class="btn btn-primary">Record Polyglot W3C Trace &amp; Advance Canary</button>
            </form>
            <span class="badge" id="polyglot-canary-badge">Canary ` + fmt.Sprintf("%d%% (%s)", snap.Polyglot.CanaryWeightPct, esc(snap.Polyglot.CanaryPhase)) + `</span>
            <span class="badge badge-ok" id="polyglot-waf-badge">Edge WAF Blocked: ` + fmt.Sprintf("%d (%s)", snap.Polyglot.WAFBlockedCount, esc(snap.Polyglot.LastWAFRule)) + `</span>
          </div>

          <h3 id="polyglot-flamegraph-heading">Cross-Language W3C Flamegraph (Go · <code>rawpress-fcgi/v1</code> · <code>rawphp-bridge/v1</code> · <code>rawpy-bridge/v1</code>)</h3>
          <div class="sankey-shell" id="polyglot-flamegraph" role="region" aria-labelledby="polyglot-flamegraph-heading">
            ` + snap.Polyglot.FlamegraphSVG + `
          </div>

          <h3 id="polyglot-trace-table-heading">W3C Trace Waterfall Spans (<code id="polyglot-trace-id">` + esc(snap.Polyglot.TraceID) + `</code>)</h3>
          <div tabindex="0" role="region" aria-labelledby="polyglot-trace-table-heading" class="table-wrapper">
            <table class="data-table" style="--label-2:'Service';--label-3:'Operation';--label-4:'Transport';--label-5:'Duration';--label-6:'Status';">
              <caption class="visually-hidden">Cross-language W3C distributed trace waterfall across Go, PHP-FPM, RawPHP, and RawPy</caption>
              <thead>
                <tr>
                  <th scope="col">Span ID</th>
                  <th scope="col">Service</th>
                  <th scope="col">Operation</th>
                  <th scope="col">Transport</th>
                  <th scope="col">Duration</th>
                  <th scope="col">Status</th>
                </tr>
              </thead>
              <tbody id="polyglot-spans-tbody">
`)
	for _, sp := range snap.Polyglot.Spans {
		b.WriteString(fmt.Sprintf(`                <tr>
                  <th scope="row"><code>%s</code></th>
                  <td><code>%s</code></td>
                  <td><code>%s</code></td>
                  <td><span class="badge">%s</span></td>
                  <td>%.3f ms</td>
                  <td><span class="badge badge-ok">%s</span></td>
                </tr>
`,
			esc(sp.SpanID),
			esc(sp.Service),
			esc(sp.Operation),
			esc(sp.Transport),
			sp.DurationMs,
			esc(sp.Status),
		))
	}
	b.WriteString(`              </tbody>
            </table>
          </div>
        </div>
      </div>

      <!-- Panel 4: Linux Kernel Isolation Specs -->
      <div role="tabpanel" id="panel-isolation" aria-labelledby="tab-isolation" hidden="until-found">
        <div class="tabpanel-inner">
          <p>Generated natively by <code>primitives/deploy</code> for Linux kernel-isolated builds and untrusted multi-tenant workloads:</p>
          <div class="spec-grid">
            <div>
              <h3 id="oci-spec-heading">OCI Runtime Spec v1.1.0 + Seccomp-BPF + cgroupv2</h3>
              <pre role="region" aria-labelledby="oci-spec-heading" tabindex="0"><code id="oci-spec-code">`)
	b.WriteString(esc(snap.OCIRuntimeSpecJSON))
	b.WriteString(`</code></pre>
            </div>
            <div>
              <h3 id="fc-spec-heading">Firecracker microVM <code>vm_config.json</code> &amp; Jailer</h3>
              <pre role="region" aria-labelledby="fc-spec-heading" tabindex="0"><code id="fc-spec-code">`)
	b.WriteString(esc(snap.FirecrackerJSON + "\n\n// jailer.json\n" + snap.JailerJSON))
	b.WriteString(`</code></pre>
            </div>
          </div>
        </div>
      </div>

      <!-- Panel 4: Correlated Audit Trail -->
      <div role="tabpanel" id="panel-audit" aria-labelledby="tab-audit" hidden="until-found">
        <div class="tabpanel-inner">
          <h3 id="audit-table-heading">Tamper-Evident Forge &amp; Cloud Journal Entries</h3>
          <div tabindex="0" role="region" aria-labelledby="audit-table-heading" class="table-wrapper">
            <table class="data-table" style="--label-2:'Seq';--label-3:'Event Kind';--label-4:'Tenant';--label-5:'UTC';--label-6:'Payload';">
              <caption class="visually-hidden">Recent Forge and Cloud journal entries</caption>
              <thead>
                <tr>
                  <th scope="col">Plane</th>
                  <th scope="col">Seq</th>
                  <th scope="col">Event Kind</th>
                  <th scope="col">Tenant</th>
                  <th scope="col">UTC</th>
                  <th scope="col">Payload</th>
                </tr>
              </thead>
              <tbody id="audit-tbody">
`)
	for _, a := range snap.AuditTrail {
		b.WriteString(fmt.Sprintf(`                <tr>
                  <th scope="row">%s</th>
                  <td>%d</td>
                  <td><code>%s</code></td>
                  <td><code>%s</code></td>
                  <td>%s</td>
                  <td><code>%s</code></td>
                </tr>
`,
			esc(a.Plane),
			a.Seq,
			esc(a.Kind),
			esc(a.TenantID),
			esc(a.Timestamp),
			esc(a.Summary),
		))
	}
	b.WriteString(`              </tbody>
            </table>
          </div>
        </div>
      </div>
    </div>
  </main>

  <!-- Destructive Confirmation Dialog 1: Forge Rollback -->
  <dialog id="rollback-confirm-dialog" aria-labelledby="rollback-dialog-title" closedby="any">
    <h2 id="rollback-dialog-title">Confirm Environment Rollback</h2>
    <p>Switch <code>docs-prod</code> live TLS traffic back to immutable release <code>rel-v1</code> with monotonic epoch fencing?</p>
    <form method="post" action="/actions/forge-rollback" class="async-action-form" data-closes-dialog="rollback-confirm-dialog">
      ` + csrfHidden + `
      <input type="hidden" name="target_release_id" value="rel-v1">
      <div class="dialog-actions">
        <button type="button" class="btn" commandfor="rollback-confirm-dialog" command="close" autofocus>Cancel</button>
        <button type="submit" class="btn btn-danger">Confirm Rollback</button>
      </div>
    </form>
  </dialog>

  <!-- Destructive Confirmation Dialog 2: Adversarial WASI Fuel Bomb -->
  <dialog id="fuel-bomb-dialog" aria-labelledby="fuel-bomb-dialog-title" closedby="any">
    <h2 id="fuel-bomb-dialog-title">Execute Adversarial WASI Infinite Loop?</h2>
    <p>This deploys an untrusted <code>loop { br 0 }</code> WebAssembly module capped at <code>4,000</code> instructions to verify deterministic <code>508 Loop Detected</code> termination while sibling tenants remain online.</p>
    <form method="post" action="/actions/wasi-fuel-bomb" class="async-action-form" data-closes-dialog="fuel-bomb-dialog">
      ` + csrfHidden + `
      <div class="dialog-actions">
        <button type="button" class="btn" commandfor="fuel-bomb-dialog" command="close" autofocus>Cancel</button>
        <button type="submit" class="btn btn-danger">Detonate Fuel Bomb</button>
      </div>
    </form>
  </dialog>

  <script>
    (() => {
      // 1. Theme Switcher synced to <meta name="color-scheme">
      const metaScheme = document.querySelector('meta[name="color-scheme"]');
      const themeRadios = document.querySelectorAll('input[name="theme-mode"]');
      const applyTheme = (mode, persist) => {
        if (!metaScheme) return;
        if (mode === 'light' || mode === 'dark') {
          metaScheme.content = mode;
          if (persist) { try { localStorage.setItem('rawx-theme', mode); } catch (_) {} }
        } else {
          metaScheme.content = 'light dark';
          if (persist) { try { localStorage.removeItem('rawx-theme'); } catch (_) {} }
        }
      };
      try {
        const saved = localStorage.getItem('rawx-theme');
        if (saved === 'light' || saved === 'dark') {
          const r = document.querySelector('input[name="theme-mode"][value="' + saved + '"]');
          if (r) r.checked = true;
        }
      } catch (_) {}
      themeRadios.forEach((r) => {
        r.addEventListener('change', () => { if (r.checked) applyTheme(r.value, true); });
      });
      window.addEventListener('storage', (e) => {
        if (e.key === 'rawx-theme') {
          const next = (e.newValue === 'light' || e.newValue === 'dark') ? e.newValue : 'system';
          applyTheme(next, false);
          const r = document.querySelector('input[name="theme-mode"][value="' + next + '"]');
          if (r) r.checked = true;
        }
      });

      // 2. Accessible Tabs + hidden="until-found" beforematch + focusgroup/scroll-timeline fallbacks
      const tabs = Array.from(document.querySelectorAll('[role="tab"]'));
      const panels = tabs.map((t) => document.querySelector('[role="tabpanel"][aria-labelledby="' + t.id + '"]'));
      const selectTab = (nextTab, moveFocus) => {
        tabs.forEach((tab, idx) => {
          const active = tab === nextTab;
          tab.setAttribute('aria-selected', String(active));
          tab.toggleAttribute('focusgroupstart', active);
          tab.tabIndex = active ? 0 : -1;
          const panel = panels[idx];
          if (panel) {
            if (active) panel.removeAttribute('hidden');
            else panel.setAttribute('hidden', 'until-found');
          }
        });
        try {
          nextTab.scrollIntoView({ block: 'nearest', inline: 'nearest', container: 'nearest' });
        } catch (_) {
          nextTab.scrollIntoView({ block: 'nearest', inline: 'nearest' });
        }
        if (moveFocus) nextTab.focus();
      };
      tabs.forEach((tab, idx) => {
        tab.addEventListener('click', () => selectTab(tab, false));
        const panel = panels[idx];
        if (panel) {
          panel.addEventListener('beforematch', () => selectTab(tab, false));
        }
      });
      const tablist = document.querySelector('[role="tablist"]');
      if (tablist && !Object.hasOwn(HTMLElement.prototype, 'focusGroup')) {
        tablist.addEventListener('keydown', (e) => {
          const i = tabs.indexOf(document.activeElement);
          if (i < 0) return;
          let next = -1;
          if (e.key === 'ArrowRight') next = (i + 1) % tabs.length;
          else if (e.key === 'ArrowLeft') next = (i - 1 + tabs.length) % tabs.length;
          else if (e.key === 'Home') next = 0;
          else if (e.key === 'End') next = tabs.length - 1;
          if (next >= 0) {
            e.preventDefault();
            selectTab(tabs[next], true);
          }
        });
      }
      if (tablist && typeof CSS !== 'undefined' && typeof CSS.supports === 'function' && !CSS.supports('animation-timeline', 'scroll()') && 'IntersectionObserver' in window) {
        const [first, last] = [tablist.firstElementChild, tablist.lastElementChild];
        if (first && last) {
          const observer = new IntersectionObserver((entries) => {
            for (const { target, intersectionRatio } of entries) {
              tablist.classList.toggle(target === first ? 'more-start' : 'more-end', intersectionRatio < 1);
            }
          }, { root: tablist, threshold: 1, rootMargin: '1px' });
          observer.observe(first);
          observer.observe(last);
        }
      }

      // 3. Feature-detected Invoker Commands fallback (commandfor / command) + focus return on popover close
      const substrateTrigger = document.getElementById('substrate-trigger');
      const substrateCloseBtn = document.getElementById('substrate-close-btn');
      if (substrateCloseBtn && substrateTrigger) {
        substrateCloseBtn.addEventListener('click', () => {
          queueMicrotask(() => substrateTrigger.focus());
        });
      }
      if (!('commandForElement' in HTMLButtonElement.prototype)) {
        document.addEventListener('click', (e) => {
          const btn = e.target.closest('button[commandfor][command]');
          if (!btn) return;
          const target = document.getElementById(btn.getAttribute('commandfor'));
          if (!target) return;
          const cmd = btn.getAttribute('command');
          if (cmd === 'show-modal' && typeof target.showModal === 'function') {
            target.showModal();
          } else if (cmd === 'close' && typeof target.close === 'function') {
            target.close('cancel');
          } else if (cmd === 'toggle-popover') {
            if (typeof target.togglePopover === 'function') target.togglePopover();
            else target.classList.toggle(':popover-open');
          } else if (cmd === 'hide-popover') {
            if (typeof target.hidePopover === 'function') target.hidePopover();
            else target.classList.remove(':popover-open');
          }
        });
      }

      // 4. Native HTMLDialogElement returnValue reset & coordinate-tested closedby="any" light-dismiss fallback
      const insideRect = (rect, e) =>
        e.clientX >= rect.left && e.clientX <= rect.right &&
        e.clientY >= rect.top && e.clientY <= rect.bottom;

      document.querySelectorAll('dialog:not([popover])').forEach((dlg) => {
        dlg.addEventListener('close', () => {
          dlg.returnValue = '';
        });
        if (!('closedBy' in HTMLDialogElement.prototype) && dlg.getAttribute('closedby') === 'any') {
          let downOutside = false;
          dlg.addEventListener('pointerdown', (e) => {
            downOutside = !insideRect(dlg.getBoundingClientRect(), e);
          });
          dlg.addEventListener('pointerup', (e) => {
            if (downOutside && !insideRect(dlg.getBoundingClientRect(), e)) {
              dlg.close('dismiss');
            }
            downOutside = false;
          });
        }
      });

      // 5. Live DOM Synchronization via Fetch + Server-Sent Events (/api/events)
      const escHTML = (s) => String(s ?? '')
        .replace(/&/g, '&amp;')
        .replace(/</g, '&lt;')
        .replace(/>/g, '&gt;')
        .replace(/"/g, '&quot;');

      const applySnapshot = (snap) => {
        if (!snap) return;
        const banner = document.getElementById('live-banner');
        const bannerText = document.getElementById('live-banner-text');
        const genAt = document.getElementById('live-generated-at');
        if (banner && snap.last_banner_severity) banner.dataset.severity = snap.last_banner_severity;
        if (bannerText && snap.last_banner) bannerText.textContent = snap.last_banner;
        if (genAt && snap.generated_at) genAt.textContent = 'Updated ' + snap.generated_at;

        if (snap.forge_env) {
          const relEl = document.getElementById('kpi-forge-release');
          const epEl = document.getElementById('kpi-forge-epoch');
          if (relEl) relEl.textContent = snap.forge_env.active_release_id;
          if (epEl) epEl.textContent = String(snap.forge_env.last_epoch);
        }
        if (snap.sankey_html) {
          const sk = document.getElementById('sankey-container');
          if (sk) sk.innerHTML = snap.sankey_html;
        }
        if (Array.isArray(snap.cloud_tenants)) {
          const tbody = document.getElementById('cloud-tenants-tbody');
          if (tbody) {
            tbody.innerHTML = snap.cloud_tenants.map((t) => {
              const rec = (snap.reconciliations && snap.reconciliations[t.tenant_id]) || {};
              const recLabel = rec.matched !== false ? 'Matched' : 'Drift';
              const a = t.authoritative || {};
              return '<tr>' +
                '<th scope="row"><code>' + escHTML(t.tenant_id) + '</code></th>' +
                '<td><code>' + escHTML(t.domain) + '</code></td>' +
                '<td><span class="badge">' + escHTML(t.active_profile) + '</span></td>' +
                '<td><code>' + escHTML(t.isolation_tier) + '</code></td>' +
                '<td>' + Number(a.requests || 0) + ' req · ' + Number(a.cpu_ms || 0) + ' ms CPU · ' + Number(a.egress_bytes || 0) + ' B egress</td>' +
                '<td><span class="badge badge-ok">' + recLabel + '</span></td>' +
              '</tr>';
            }).join('');
          }
        }
        if (Array.isArray(snap.audit_trail)) {
          const atbody = document.getElementById('audit-tbody');
          if (atbody) {
            atbody.innerHTML = snap.audit_trail.map((a) =>
              '<tr>' +
                '<th scope="row">' + escHTML(a.plane) + '</th>' +
                '<td>' + Number(a.seq || 0) + '</td>' +
                '<td><code>' + escHTML(a.kind) + '</code></td>' +
                '<td><code>' + escHTML(a.tenant_id) + '</code></td>' +
                '<td>' + escHTML(a.timestamp) + '</td>' +
                '<td><code>' + escHTML(a.summary) + '</code></td>' +
              '</tr>'
            ).join('');
          }
        }
        if (snap.polyglot) {
          const tidEl = document.getElementById('polyglot-trace-id');
          if (tidEl && snap.polyglot.trace_id) tidEl.textContent = snap.polyglot.trace_id;
          const canBadge = document.getElementById('polyglot-canary-badge');
          if (canBadge) {
            canBadge.textContent = 'Canary ' + Number(snap.polyglot.canary_weight_pct || 0) + '% (' + (snap.polyglot.canary_phase || '') + ')';
          }
          const wafBadge = document.getElementById('polyglot-waf-badge');
          if (wafBadge) {
            wafBadge.textContent = 'Edge WAF Blocked: ' + Number(snap.polyglot.waf_blocked_count || 0) + ' (' + (snap.polyglot.last_waf_rule || '') + ')';
          }
          const fgEl = document.getElementById('polyglot-flamegraph');
          if (fgEl && snap.polyglot.flamegraph_svg) {
            fgEl.innerHTML = snap.polyglot.flamegraph_svg;
          }
          const ptbody = document.getElementById('polyglot-spans-tbody');
          if (ptbody && Array.isArray(snap.polyglot.spans)) {
            ptbody.innerHTML = snap.polyglot.spans.map((sp) =>
              '<tr>' +
                '<th scope="row"><code>' + escHTML(sp.span_id) + '</code></th>' +
                '<td><code>' + escHTML(sp.service) + '</code></td>' +
                '<td><code>' + escHTML(sp.operation) + '</code></td>' +
                '<td><span class="badge">' + escHTML(sp.transport) + '</span></td>' +
                '<td>' + Number(sp.duration_ms || 0).toFixed(3) + ' ms</td>' +
                '<td><span class="badge badge-ok">' + escHTML(sp.status) + '</span></td>' +
              '</tr>'
            ).join('');
          }
        }
      };

      document.querySelectorAll('form.async-action-form').forEach((form) => {
        form.addEventListener('submit', async (e) => {
          e.preventDefault();
          const dlgId = form.getAttribute('data-closes-dialog');
          if (dlgId) {
            const dlg = document.getElementById(dlgId);
            if (dlg && typeof dlg.close === 'function') dlg.close('confirm');
          }
          const submitBtn = form.querySelector('button[type="submit"]');
          if (submitBtn) submitBtn.disabled = true;
          try {
            const body = new URLSearchParams(new FormData(form));
            const resp = await fetch(form.action, {
              method: 'POST',
              headers: {
                'Accept': 'application/json',
                'Content-Type': 'application/x-www-form-urlencoded',
                'X-RawX-Async': '1'
              },
              body
            });
            if (resp.ok) {
              applySnapshot(await resp.json());
            }
          } finally {
            if (submitBtn) submitBtn.disabled = false;
          }
        });
      });

      if ('EventSource' in window) {
        const es = new EventSource('/api/events');
        es.addEventListener('snapshot', (ev) => {
          try { applySnapshot(JSON.parse(ev.data)); } catch (_) {}
        });
      }
    })();
  </script>
</body>
</html>
`)
	return b.String()
}
