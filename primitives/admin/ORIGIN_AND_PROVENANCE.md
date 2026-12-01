# Origin and Provenance (`primitives/admin`)

- **Ownership & Dependency Boundary**: 100% RawGo-owned clean-room Go standard library (`archive/zip`, `compress/flate`, `compress/gzip`, `crypto/hmac`, `crypto/sha256`, `database/sql`, `embed`, `encoding/hex`, `encoding/json`, `encoding/xml`, `html`, `io/fs`, `math`, `net/http`, `sync/atomic`) and vanilla CSS/JS. Zero external or sibling RawGo dependencies.
- **Native Shared Clean-Room Algorithms**:
  - CSS Syntax Level 3 hex backslash-escape decoding (`DecodeAdminCSSEscapes`), lexical stylesheet sanitization, and relative `./assets/*` URL rewriting (`SanitizeAdminStylesheetCSS`, `SanitizeAndRewriteAdminThemeCSS`) are maintained natively in `primitives/admin` alongside independent copies in `primitives/css` and `primitives/html` to uphold strict primitive isolation.
  - WCAG 2.1 relative luminance and Hex/RGB/HSL/OKLCH/OKLab contrast ratio calculations (`ComputeExtendedWCAGContrast`, `parseAdminOklchOrOklabSRGB`) are maintained natively in `primitives/admin` and `primitives/css`.
  - Allowlist `encoding/xml` SVG and magic-byte binary font/image validation (`ValidateAdminSVGBytes`, `ValidateAdminThemeAssetBytes`) are maintained natively in `primitives/admin` and `primitives/css`.
  - PascalCase-to-kebab theme slug normalization (`ThemeSlugify`) and Blade `{{-- @theme ... --}}` / `<style @themeStyle>` compile-time extraction (`ExtractAdminBladeThemeHeaderAndStyles`) are maintained natively in `primitives/admin` and `primitives/view`.
