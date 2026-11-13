# Origin & Provenance Record (`github.com/ericsonweah/rawgo/primitives/js`)

## Ownership & Provenance

All Go and JavaScript source code in `primitives/js` (`github.com/ericsonweah/rawgo/primitives/js`) is original, first-party RawGo implementation written from first principles against standard Web specifications and Go's standard library.

- **Zero Third-Party Code**: No npm packages, external JavaScript frameworks, polyfills, DOM sanitizers, or third-party Go modules were copied, vendored, bundled, or relabeled.
- **Relationship to Other RawGo Primitives**:
  - `primitives/view` (`BuiltinJS`) previously introduced `data-raw-form`, `data-raw-target`, `data-raw-swap`, `data-raw-toggle-password`, `data-raw-Modal-open`, `data-raw-Modal-close`, and `data-raw-sse`. `primitives/js` (`assets/enhance.mjs`) natively supports both the new `data-rg-*` attributes and those `data-raw-*` attributes while adding scoped mounting, `AbortController`-backed listener and `EventSource` cleanup, and mandatory DOM sanitization (`setSafeHTML`).
  - `primitives/js` imports **zero** sibling RawGo modules (`go.mod` contains zero `require` and zero `replace` directives).

## Standards & Specifications Consulted

- **WHATWG HTML Living Standard** — `<script type="importmap">`, `<dialog>`, custom `data-*` attributes, constraint validation API (`checkValidity`, `reportValidity`).
- **WHATWG DOM & Fetch Living Standards** — `AbortController`, `AbortSignal`, `EventTarget`, `Element.replaceChildren`, `DOMParser`, `fetch`, `Headers`.
- **W3C WAI-ARIA 1.2** — `aria-live`, `aria-atomic`, `aria-invalid`, `aria-describedby`, `aria-busy`, `aria-pressed`, `role="status"`, `role="alert"`.
- **W3C CSS View Transitions Module Level 1** — `document.startViewTransition` and `prefers-reduced-motion: reduce`.
- **W3C Subresource Integrity (SRI) & Content Security Policy (CSP) Level 3** — `sha256-...` integrity digests and script hashes without `'unsafe-eval'`.
