# Origin and Provenance (`primitives/view`)

- **Ownership & Dependency Boundary**: 100% RawGo-owned clean-room Go standard library (`bytes`, `context`, `crypto/sha256`, `encoding/hex`, `encoding/json`, `html`, `html/template`, `io/fs`, `mime`, `net/http`, `os`, `path`, `path/filepath`, `reflect`, `regexp`, `sort`, `strconv`, `strings`, `sync`, `time`, `unicode`). Zero external or sibling RawGo dependencies.
- **Native Shared Clean-Room Algorithms**:
  - Isomorphic Blade lexical/AST evaluation, `@extends` inheritance, `<style @themeStyle>` stripping, and context-aware URL attribute scheme sanitization (`isInsideURLAttributeStart`, `sanitizeBladeAttrURL`) are maintained in parity with `frontend/reactive/isomorphic/IsomorphicBladeEngine.js`.
  - PascalCase-to-kebab theme slug derivation (`ThemeNameSlug`, `ThemeHumanTitle`) and `{{-- @theme ... --}}` docblock parsing (`ExtractBladeThemeMetadataAndStyles`) are maintained natively in `primitives/view/theme_sources.go`.
