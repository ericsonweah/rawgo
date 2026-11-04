// Package hash (rawgo-hash) provides a production-grade, 100% zero-third-party-dependency
// cryptographic hashing, extendable-output (XOF), password hashing (Argon2id & PBKDF2),
// message authentication (HMAC, BLAKE2b-MAC, cSHAKE-MAC, MACRing, WebhookSigner),
// key derivation (HKDF, PBKDF2, Argon2id), non-cryptographic checksum (CRC32, CRC64, FNV,
// Adler32, MapHash), and streaming filesystem/manifest integrity verification system.
//
// Architectural Guarantees:
//   - Zero third-party dependencies: uses only the Go 1.27+ standard library and
//     RawGo-owned RFC 7693 (BLAKE2b) and RFC 9106 (Argon2id/Argon2i) implementations.
//   - Complete standalone independence: imports zero sibling RawGo primitives and
//     requires zero MVC infrastructure.
//   - Explicit resource ownership: importing this package starts zero goroutines
//     and allocates zero global mutable state.
//   - Strict separation of concerns: fast cryptographic digests (SHA-2, SHA-3, BLAKE2b),
//     slow/memory-hard password hashing (Argon2id, PBKDF2), keyed authentication (HMAC),
//     key derivation (HKDF), and non-cryptographic checksums (CRC, FNV, Adler32) are
//     distinct types so non-cryptographic checksums or raw digests cannot be misused
//     for credential storage or message authentication.
package hash
