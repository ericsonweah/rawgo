# `rawgo-css` — Publication & Release Checklist (`v0.1.0`)

## 1. Dependency & Isolation Compliance

- [x] `primitives/css/go.mod` declares `module github.com/ericsonweah/rawgo/primitives/css` (`go 1.27`) with **zero** `require` and **zero** `replace` directives.
- [x] Zero third-party Go packages, zero `golang.org/x/...` packages, zero npm packages, zero preprocessors, and zero external build executables.
- [x] Importing `github.com/ericsonweah/rawgo/primitives/css` performs zero network or filesystem I/O, starts zero background goroutines, and registers zero global `http.DefaultServeMux` routes.

## 2. Plain CSS & Browser Compatibility

- [x] `stylesheets/rawgo.css` and `stylesheets/rawgo-scoped.css` are pre-assembled, standard CSS files usable directly via `<link rel="stylesheet">` without Go or JavaScript.
- [x] Explicit `@layer reset, tokens, base, themes, layouts, components, utilities;` order declared upfront.
- [x] Progressive enhancement for `light-dark()` with `@media (prefers-color-scheme: dark)` fallback and explicit `.raw-theme-light` / `.raw-theme-dark` local scope re-inheritance.
- [x] Verified in real headless Chromium (`TestHeadlessChromeComputedStylesAndCoexistence`) alongside Go unit, race, and fuzz tests.

## 3. Unresolved Public Metadata Before External Hosting

- Public repository owner/path (`github.com/ericsonweah/rawgo/primitives/css` is the local canonical module path per `AGENTS.md`).
- No remote git push or external CDN upload has been performed.
