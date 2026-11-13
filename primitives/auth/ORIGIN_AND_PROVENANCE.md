# Origin and Provenance Record (`rawgo-auth`)

## 1. Zero Third-Party Dependency Policy Compliance

`github.com/ericsonweah/rawgo/primitives/auth` (`primitives/auth`) is a 100% zero-third-party-dependency Go module. Every source file, test, benchmark, and fuzz target in this module relies exclusively on the Go standard library (`go 1.27`) and RawGo-owned first-party implementation.

- **No `golang.org/x/...` packages** (`golang.org/x/crypto`, `golang.org/x/oauth2`, etc. are strictly excluded).
- **No CGo or external binaries**.
- **No sibling RawGo module imports** (`primitives/auth/go.mod` contains zero `require` and zero `replace` directives).

## 2. First-Party RawGo Code Incorporation Ledger

Per `AGENTS.md` ("RawGo-owned implementation may be incorporated from one primitive into another as native code owned and maintained by the receiving primitive... Track origins so relevant fixes can be evaluated across copies"):

| Receiving File in `primitives/auth` | Origin in RawGo Repository | Standards / Specifications Implemented | Maintenance Synchronization Notes |
| :--- | :--- | :--- | :--- |
| [`primitives/auth/argon2_blake2b.go`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/auth/argon2_blake2b.go) | [`primitives/hash/blake2b.go`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/hash/blake2b.go) and [`primitives/hash/argon2.go`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/hash/argon2.go) | RFC 7693 (`BLAKE2b-512` / variable-length `H'`) and RFC 9106 (`Argon2id` / `Argon2i` v=19 memory-hard key derivation) | Self-contained copy owned by `package auth`. Maps parameter validation errors to `auth.ErrPasswordHashMalformed`. Any cryptographic or performance updates to `BLAKE2b` or `Argon2` in `primitives/hash` should be evaluated for synchronization here. |
| [`primitives/auth/password.go`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/auth/password.go) | Native to `primitives/auth`, with backward-compatible parser support for [`primitives/security/security.go`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/security/security.go) 5-field `$pbkdf2-sha256$i=<iter>$<salt>$<dk>` hashes | RFC 9106 (`Argon2id`), RFC 8018 (`PBKDF2-HMAC-SHA256/512` via standard library `crypto/pbkdf2`), PHC String Format | Automatically detects 5-field legacy `primitives/security` hashes and marks `needsRehash = true` so `VerifyAndUpgrade` and `AuthenticatePassword` transparently upgrade legacy accounts to `Argon2id`. |
