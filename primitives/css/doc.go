// Package css provides RawGo's standalone, zero-dependency native CSS design
// system, cascade-layered stylesheets, design tokens, theme generator,
// deterministic CSS tokenizer/minifier, and HTTP asset handler.
//
// # Product Boundary & Plain CSS Usability
//
// rawgo-css owns styling foundations: namespaced design tokens (--raw-*),
// cascade layers (@layer), light and dark themes, responsive layouts, and
// accessible component styles.
//
// The embedded stylesheets in stylesheets/ (including the single-file
// distribution stylesheets/rawgo.css) are standard, browser-native CSS. Any
// HTML page or non-Go application can link stylesheets/rawgo.css directly
// without a Go server, JavaScript runtime, template compiler, or build step.
//
// # Cascade Layers & Coexistence
//
// All rules are organized into explicit cascade layers declared upfront:
//
//	@layer reset, tokens, base, themes, layouts, components, utilities;
//
// Baseline resets and element defaults use :where(...) to maintain zero
// selector specificity, ensuring consumer overrides and third-party component
// styles win predictably. Applications adopting rawgo-css incrementally
// alongside legacy stylesheets can select ProfileScopedCoexistence so element
// resets apply only inside .raw-scope or [data-raw-scope] containers.
//
// # Security & Explicit Resource Ownership
//
// Importing github.com/ericsonweah/rawgo/primitives/css performs zero I/O, starts zero
// goroutines, and mutates zero global HTTP handlers. Dynamic theme generation
// via BuildThemeCSS strictly validates custom property names and values against
// a lexical allowlist, rejecting CSS injection vectors (semicolons, braces,
// backslashes, comments, url(), and @import).
package css
