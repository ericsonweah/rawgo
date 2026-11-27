// Package html provides RawGo's standalone, zero-third-party-dependency HTML5
// construction, composition, context-aware escaping, fragment sanitization, and
// rendering primitive (rawgo-html).
//
// It enables Go applications to build complete HTML5 documents, reusable functional
// components, accessible forms with ARIA error associations, semantic tables,
// navigation landmarks, SVG/MathML fragments, and partial responses through idiomatic
// Go APIs without requiring external template files or third-party dependencies.
//
// # Support Contract and Boundaries
//
//   - Belongs in rawgo-html: Programmatic HTML5 document and fragment trees, void and
//     raw-text element serialization, deterministic attribute ordering and class/data/aria
//     composition, context-sensitive escaping (HTML body text, RCDATA title/textarea,
//     attributes, URLs, srcset, CSS style attributes, JSON script blocks), allowlist-based
//     HTML fragment sanitization, bounded streaming/buffered rendering to io.Writer and
//     net/http, and bidirectional interoperability with html/template.
//   - Belongs outside rawgo-html: String-template layout inheritance and asset hashing
//     (primitives/view), HTTP routing (primitives/router), request decoding and business
//     validation rules (primitives/validation), CSRF token generation (primitives/security),
//     client-side DOM diffing/live transport (primitives/live, primitives/sdspa), and MVC
//     controller orchestration (github.com/ericsonweah/rawgo/mvc).
//   - Unsupported operations: Full WHATWG quirks-mode error-recovery tree construction
//     (e.g., foster parenting of malformed tables), arbitrary CSS/JavaScript minification,
//     and headless browser DOM/JavaScript execution.
//
// # Lifecycle and Concurrency Guarantees
//
// Importing github.com/ericsonweah/rawgo/primitives/html starts no background goroutines, opens no network
// connections, and creates no global mutable application state. Constructed Node trees that
// are not mutated after creation are safe for concurrent rendering across goroutines.
package html
