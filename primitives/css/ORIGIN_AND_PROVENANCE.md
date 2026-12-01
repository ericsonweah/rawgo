# Origin and Provenance (`primitives/css`)

- **Ownership & Dependency Boundary**: 100% RawGo-owned clean-room Go standard library (`archive/zip`, `compress/flate`, `compress/gzip`, `crypto/sha256`, `embed`, `encoding/json`, `encoding/xml`, `io/fs`, `math`, `net/http`, `sync/atomic`) and vanilla CSS (`@layer`, CSS Custom Properties, `light-dark()`, `oklch()`, `@container`, `@scope`). Zero external or sibling RawGo dependencies.
- **Native Shared Clean-Room Algorithms**:
  - CSS Syntax Level 3 hex backslash-escape decoding (`DecodeCSSEscapes`) and lexical stylesheet sanitization (`SanitizeStylesheetCSS`, `SanitizeThemePackageCSS`, `RewriteThemeAssetURLs`) are maintained natively in `primitives/css` and independently in `primitives/admin`, `primitives/html`, and `frontend/reactive` (`ORIGIN_AND_PROVENANCE.md` in each module) to uphold strict primitive isolation.
  - WCAG 2.1 relative luminance and Hex/RGB/HSL/OKLCH/OKLab contrast ratio calculations (`ParseCSSColorRGB`, `parseOklchOrOklabSRGB`, `ContrastRatio`) are maintained natively in `primitives/css` and `primitives/admin`.
  - Allowlist `encoding/xml` SVG and magic-byte binary font/image validation (`ValidateSVGBytes`, `ValidateThemeAssetBytes`) are maintained natively in `primitives/css` and `primitives/admin`.
