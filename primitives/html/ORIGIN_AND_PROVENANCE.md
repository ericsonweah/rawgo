# Origin and Provenance (`primitives/html`)

- **Ownership & Dependency Boundary**: 100% RawGo-owned clean-room Go standard library (`bytes`, `encoding/json`, `html`, `io`, `sort`, `strings`, `unicode/utf8`). Zero external or sibling RawGo dependencies.
- **Native Shared Clean-Room Algorithms**:
  - CSS comment stripping and CSS Syntax Level 3 hex backslash-escape decoding (`decodeCSSCommentsAndEscapes`) inside `ValidateTrustedStyle` are maintained natively in `primitives/html/security_and_escape.go` (alongside independent copies in `primitives/css` and `primitives/admin`) to uphold strict primitive isolation.
