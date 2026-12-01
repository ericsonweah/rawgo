# RawGo Dual-Persona & Layout-as-Theme Architecture

## 1. Executive Summary

RawGo serves **two simultaneous personas** across one zero-third-party-dependency runtime without sibling imports between `primitives/*`:

1. **Non-Technical Operators (Site Owners, Editors, Agencies):** Manage visual identity in Admin through 1-click theme switching, `.zip` theme uploads (supporting Blade layouts, components, SVGs, and binary fonts/images), iframe-isolated Live Customizer with HMAC-signed real-URL draft previews (`pv_sig`), Full-Site Editing (headers, footers, templates, block patterns), Global Styles (light/dark/OKLCH palettes, typography, spacing, radii, live WCAG 2.1 AA contrast checks), navigation menus, widget areas, 32-revision rollback, 1-click reset, and mode-safe Admin back-office white-labeling (`system`, `light`, `dark`, `high-contrast`, `compact`).
2. **Developers (Go & Frontend Engineers):** Author themes directly inside `resources/views/layouts/themes/` using RawGo's isomorphic Blade syntax—scaling progressively from a **Tier 1 zero-config single file** (`MyFirstTheme.blade.html`) to **Tier 2 optional sidecars** (`MyFirstTheme.theme.json`, `MyFirstTheme.css`, `MyFirstTheme.customizer.css`) to a **Tier 3 full package directory** (`MyFirstTheme/layout.blade.html`, `parts/`, `templates/`, `components/`, `patterns/`, `assets/`). Themes embed cleanly via `//go:embed` (`io/fs.FS`), support child-theme inheritance (`parent::`), allow pages to follow the active theme (`@extends('layouts.theme')` / `<x-theme-layout>`) or pin a specific layout (`@extends('layouts.themes.MyFirstTheme')`), hot-reload via `rawgo dev`, and export Admin customizations cleanly back into Git (`rawgo theme export --mode=overlay|standalone`).

---

## 2. Progressive 3-Tier "Layout-as-Theme" Scaling (`resources/views/layouts/themes/`)

`core.ThemeCoordinator` (`mvc/core/theme_coordinator.go`) scans `resources/views/layouts/themes/` (both embedded `ViewsFS` and disk `ViewsDir`) and auto-registers every discovered theme into both `primitives/view` and (when attached) `primitives/admin`:

```text
resources/views/layouts/themes/
├── MyFirstTheme.blade.html                 # Tier 1: Zero-ceremony single-file theme
│
├── EditorialPro.blade.html                 # Tier 2: Single file + optional sidecars
├── EditorialPro.theme.json                 #   Portable WP v3 + $rawgo design tokens
├── EditorialPro.css                        #   Companion @layer stylesheet
├── EditorialPro.customizer.css             #   Git-synced Admin Customizer overlay
│
└── SovereignStudio/                        # Tier 3: Full multi-file theme package
    ├── layout.blade.html                   #   Canonical document shell
    ├── theme.json                          #   Design tokens, parent theme, palette metadata
    ├── style.css                           #   Theme CSS (./assets/* rewritten automatically)
    ├── parts/                              #   header.html, footer.html
    ├── templates/                          #   index, single, page, archive, search, 404
    ├── components/                         #   Theme-scoped <x-...> Blade components
    ├── patterns/                           #   *.json Studio block patterns
    └── assets/                             #   XML-validated SVGs + magic-byte-verified fonts/images
```

### Compile-Time `<style @themeStyle>` Extraction & Strict CSP
- Single-file Blade themes can co-locate component CSS inside `<style @themeStyle>...</style>`.
- At discovery/compile time, `view.ExtractBladeThemeMetadataAndStyles` and `admin.ExtractAdminBladeThemeHeaderAndStyles` strip `<style @themeStyle>` from rendered HTML and compile the sanitized CSS into external `/assets/theme.css?theme=<slug>&ver=<12hex>` under `@layer themes`—preserving `style-src 'self'` with **zero inline `<style>` tags and zero `style="..."` attributes**.

### Universal Blade Directives & Helpers
- `@themeAttrs`: Emits `data-raw-theme="<light|dark>" data-rg-theme="<light|dark>"` on `<html>`.
- `@themeHead`: Emits `<meta name="color-scheme" content="...">`, `<link id="rg-theme-stylesheet" data-raw-theme-css rel="stylesheet" href="/assets/theme.css?...">`, `@stack('styles')`, and CMS canonical/OpenGraph/RSS head tags.
- `@themeStyles`: Emits the external versioned `/assets/theme.css` `<link>` tag.
- `@themeBodyOpen`: Emits the accessible skip link plus the authenticated `#wpadminbar` toolbar when Admin is attached.
- `@themeMenu('primary')` / `@themeWidgets('primary-sidebar')`: Renders Admin-managed menus and widget areas (degrading gracefully in standalone MVC apps).
- `themeOption(key, fallback)` / `themeAsset(relPath)`: Reads Customizer/site identity options and resolves `/assets/_themes/<slug>/<relPath>`.

### Dynamic Active Theme vs. Route-Pinned Theme
- **Dynamic Routes (`@extends('layouts.theme')` or `<x-theme-layout>`)**: Automatically adopt whichever theme is activated in **Admin -> Appearance -> Themes** (or previewed in the **Live Customizer**), negotiating full-shell swaps over SDSPA via `X-RawGo-SPA-Layout: <slug>@<hash>` and zero-FOUC `<link data-raw-theme-css>` preloading.
- **Pinned Routes (`@extends('layouts.themes.MyFirstTheme')` or `app.Themes.PinTheme("MyFirstTheme")`)**: Always render `MyFirstTheme` along with its own `/assets/theme.css?theme=my-first-theme&ver=<hash>` stylesheet, unaffected when operators switch the site's active theme.

---

## 3. Canonical 8-Layer CSS & 5-Layer Resolution Cascade

### 3.1 Canonical CSS `@layer` Order

All compiled public stylesheets across `primitives/css`, `primitives/view`, `primitives/editor`, `primitives/admin`, and `mvc` declare the exact same 8-layer order:

```css
@layer reset, tokens, base, themes, layout, components, utilities, overrides;
```

Admin back-office stylesheets (`admin.css` + `/admin/assets/admin-theme.css`) declare:

```css
@layer base, components, themes, overrides;
```

ensuring dark/system/high-contrast theme modes (`@layer themes`) cleanly override component defaults (`@layer components`), and tenant white-labeling (`@layer overrides`) scopes light surface overrides away from dark and high-contrast modes.

### 3.2 Deterministic 5-Layer Resolution Cascade

```mermaid
flowchart LR
    L1["1. Base Defaults (--raw-* light/dark)"] --> L2["2. Parent Theme (fs.FS / Catalog)"]
    L2 --> L3["3. Child Theme (ChildOf / parent::)"]
    L3 --> L4["4. App / MVC Overrides (Go API)"]
    L4 --> L5["5. Persisted Admin Customizations (Published or HMAC Draft)"]
    L5 --> Snap["Immutable sync/atomic ThemeSnapshot (CSS + Gzip + ETag + Prepared ViewSources)"]
```

- **Template Resolution Order (`ViewSources`)**: `fse` (Site Editor overrides) $\rightarrow$ `child` $\rightarrow$ `parent` $\rightarrow$ `app` (embedded `ViewsFS` & disk `ViewsDir`) $\rightarrow$ `theme` (canonical fallback shell + `cms/entry` bridge).
- **Two-Way MVC + CMS Unification**: When the active theme is a Blade Layout-as-Theme (`MyFirstTheme.blade.html`), `UnifiedThemeBridge` supplies `PublicSiteOptions.TemplateRenderer` so Admin CMS posts, pages, archives, search, and 404s render through the **exact same `MyFirstTheme.blade.html` shell** as custom Go MVC controllers.

---

## 4. Developer CLI & Git Round-Trip (`rawgo theme` & `rawgo dev`)

- `rawgo theme init --single-file resources/views/layouts/themes/MyFirstTheme.blade.html`: Scaffolds a Tier 1 single-file Blade theme.
- `rawgo theme init ./themes/nordic --parent press-base`: Scaffolds a Tier 3 package directory with `embed.go`.
- `rawgo theme inspect [--json] <dir-or-blade-or-zip>`: Audits CSS escape-decoded lexical safety, asset magic bytes/XML SVGs, and Hex/RGB/HSL/OKLCH WCAG 2.1 AA contrast.
- `rawgo theme pack --out theme.zip <dir-or-blade>`: Packs any Tier 1/2/3 theme into a deterministic `.zip` bundle for 1-click Admin upload.
- `rawgo theme diff --data-dir ./data [--json]`: Inspects persisted Admin Global Styles, Customizer CSS, revision count, and FSE overrides against base files.
- `rawgo theme export --data-dir ./data --mode overlay --out resources/views/layouts/themes/MyFirstTheme.blade.html`: Writes `MyFirstTheme.theme.json` and `MyFirstTheme.customizer.css` sidecars right next to `MyFirstTheme.blade.html` **without mutating the developer's Blade markup**.
- `rawgo dev`: Streams instant `css-reload` HMR (including into `#rg-customize-preview-iframe`) when `.css` or `theme.json` files change on disk.

---

## 5. Security, Accessibility, Multi-Tenancy & Primitive Isolation

- **Zero Sibling Primitive Imports**: `primitives/css`, `primitives/assets`, `primitives/html`, `primitives/editor`, `primitives/view`, and `primitives/admin` compile and pass `-race` tests with `GOWORK=off GOPROXY=off GOSUMDB=off CGO_ENABLED=0`. Shared clean-room algorithms are tracked in each module's `ORIGIN_AND_PROVENANCE.md`.
- **Defense-in-Depth Sanitization**:
  - CSS Syntax Level 3 backslash hex escapes (`u\72l(`, `java\73 cript:`) and comments are decoded before lexical validation; only relative `./assets/*` URLs are permitted inside theme packages and rewritten to `/assets/_themes/<slug>/*`.
  - Theme SVGs are parsed with `encoding/xml` against strict element/attribute allowlists; binary fonts/images (`woff2`, `png`, `jpg`, `webp`, `gif`, `ico`) are verified by magic-byte headers; `.zip` uploads enforce streaming `io.LimitReader` caps, compression-ratio limits, and symlink rejection.
  - Customizer draft previews (`?draft=1`) require either authenticated `customize`/`edit_theme_options` capability or a constant-time HMAC-SHA256 `pv_sig` bound to `(tenantID, themeID)`.
- **WCAG 2.1/2.2 Contrast**: Evaluates `#hex`, `rgb()`, `hsl()`, `oklch()`, and `oklab()` tokens across light and dark palettes (`>= 4.5:1` text, `>= 3.0:1` UI boundaries), with optional `RequireWCAGAAOnPublish` enforcement and `--strict` CLI export gating.
