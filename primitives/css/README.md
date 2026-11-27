# `rawgo-css` (`github.com/ericsonweah/rawgo/primitives/css`)

`rawgo-css` (`v0.1.0`) is RawGo's standalone, 100% zero-third-party-dependency native CSS design system, cascade-layered stylesheet distribution, safe runtime theme generator, deterministic CSS tokenizer/minifier, and HTTP asset handler.

---

## 1. Product Boundary & Plain CSS Usability

`rawgo-css` owns styling foundations:
- **Namespaced Design Tokens (`--raw-*`)**: Three-tier token architecture (palette/scale primitives, light/dark mode pairings with `light-dark()` + `@media (prefers-color-scheme: dark)` fallback, and component tokens).
- **Predictable Cascade Layers (`@layer`)**: `@layer reset, tokens, base, themes, layouts, components, utilities;` with zero-specificity `:where(...)` element resets so consumer styles and third-party components override defaults without `!important`.
- **Responsive Layouts & Logical Properties**: Fluid containers (`.raw-container`), auto-fit and explicit CSS Grid (`.raw-grid`), Flexbox/stack/cluster primitives (`.raw-flex`, `.raw-stack`, `.raw-cluster`), and RTL-ready logical properties (`inline-size`, `block-size`, `margin-inline`, `padding-block`, `border-inline-start`).
- **Accessible Application Components**: Buttons (`.raw-btn` with `:hover:not(:disabled)`, `:focus-visible`, `:active`, `:disabled`, `[data-loading="true"]`), links, form controls and field groups (`.raw-field`, `.field`), hints above inputs (`.raw-hint`, `.rules-list`), late validation states (`:user-invalid`, `:user-valid`, `.user-invalid-fallback`, `[aria-invalid="true"]`), cards (`.raw-card`), `@container`-responsive data tables (`.raw-table-wrapper`, `.table-wrapper`), navigation and skip links (`.raw-nav`, `.raw-skip-link`), alerts/flash banners (`.raw-alert`, `.flash-banner`), status badges (`.raw-badge`, `.raw-status`), `<dialog>`, empty states (`.raw-empty`), and skeletons (`.raw-skeleton`).

### Direct Plain HTML Usage (No Go Server or JS Required)

Any static HTML file or non-Go application can link `stylesheets/rawgo.css` (or `stylesheets/rawgo-scoped.css` for incremental adoption) directly:

```html
<!DOCTYPE html>
<html lang="en">
<head>
  <meta charset="utf-8">
  <meta name="viewport" content="width=device-width, initial-scale=1">
  <meta name="text-scale" content="scale">
  <link rel="stylesheet" href="stylesheets/rawgo.css">
</head>
<body>
  <a class="raw-skip-link" href="#main">Skip to main content</a>
  <main id="main" class="raw-container">
    <article class="raw-card">
      <h1>Plain HTML + Native CSS</h1>
      <button class="raw-btn" type="button">Primary Action</button>
    </article>
  </main>
</body>
</html>
```

---

## 2. Coexistence & Incremental Adoption

To adopt `rawgo-css` inside an existing application without restyling legacy host markup:
1. Link `stylesheets/rawgo-scoped.css` (or build with `css.ProfileScopedCoexistence`), **or**
2. Add `data-raw-coexist="scoped"` to `<body>` (`<body data-raw-coexist="scoped">`).

In scoped coexistence mode, element resets and baseline typography apply **only** inside `.raw-scope` or `[data-raw-scope]` containers. Un-scoped host elements retain their original browser or legacy stylesheet rules untouched.

---

## 3. Standalone Go API Quickstart

```go
package main

import (
	"log"
	"net/http"

	"github.com/ericsonweah/rawgo/primitives/css"
)

func main() {
	// Optional validated brand theme override
	themeCSS, err := css.BuildThemeCSS(css.ThemeConfig{
		Selector: ":root, :host",
		LightTokens: map[string]string{
			"--raw-primary":       "#0f766e",
			"--raw-primary-hover": "#115e59",
		},
		DarkTokens: map[string]string{
			"--raw-primary":       "#2dd4bf",
			"--raw-primary-hover": "#5eead4",
		},
	})
	if err != nil {
		log.Fatal(err)
	}

	bundle, err := css.BuildBundle(css.BundleOptions{
		Profile:         css.ProfileFull,
		AppendCustomCSS: themeCSS,
		Minify:          true,
	})
	if err != nil {
		log.Fatal(err)
	}

	handler, err := css.NewHandler(css.HandlerOptions{
		Prefix: "/assets",
		Bundle: bundle,
	})
	if err != nil {
		log.Fatal(err)
	}

	http.Handle("/assets/", handler)
	log.Fatal(http.ListenAndServe("127.0.0.1:8080", nil))
}
```

---

## 4. Public Contract & Accessibility Responsibilities

| Component / Pattern | Public Classes & Selectors | Required HTML & Accessibility Attributes |
| :--- | :--- | :--- |
| **Skip Link** | `.raw-skip-link`, `.skip-link` | First focusable `<a href="#main">` inside `<body>`. |
| **Navigation** | `.raw-nav`, `.raw-nav-brand`, `.raw-nav-links`, `.raw-nav-link` | Use `<nav aria-label="...">` and `aria-current="page"` on the active link. |
| **Buttons** | `.raw-btn`, `.raw-btn-secondary`, `.raw-btn-outline`, `.raw-btn-ghost`, `.raw-btn-danger`, `.raw-btn-sm`, `.raw-btn-lg` | Use native `<button type="button\|submit">`, `disabled` or `aria-disabled="true"`, and `data-loading="true"` + `aria-busy="true"` during async submission. |
| **Form Fields & Validation** | `.raw-field` (`.field`), `.raw-label`, `.raw-hint` (`.hint`, `.rules-list`), `.raw-input`, `.raw-error` (`.error-msg`) | Place `<label for="...">` and `.raw-hint` **above** the `<input>`. Connect hints/errors via `aria-describedby` and set `aria-invalid="true"` on server-side errors. |
| **Responsive Data Table** | `.raw-table-wrapper` (`.table-wrapper`), `.raw-table` | Wrap `<table>` in `<div class="raw-table-wrapper" tabindex="0" role="region" aria-labelledby="...">`. Set `--label-1`..`--label-6` on `<table>` or `data-label="..."` on `<td>` for `< 600px` container-query mobile card stacking. |
| **Alerts & Status** | `.raw-alert`, `.raw-alert-info\|success\|warning\|danger`, `.raw-badge`, `.raw-status`, `.raw-status-dot` | Use `role="status"` (polite) or `role="alert"` (assertive) on dynamic banners. |
| **Theme Scopes** | `.raw-theme-light`, `[data-raw-theme="light"]`, `.raw-theme-dark`, `[data-raw-theme="dark"]` | Can be placed on `<html>`, `<body>`, or nested component containers. |

---

## 5. Isolated Verification Commands

```bash
cd primitives/css
CGO_ENABLED=0 GOWORK=off GOPROXY=off go test -v ./...
GOWORK=off GOPROXY=off go test -race ./...
CGO_ENABLED=0 GOWORK=off GOPROXY=off go test -run=^$ -bench=. -benchmem ./...
```
