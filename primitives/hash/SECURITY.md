# `rawgo-hash` Security Model & Cryptographic Assurance

## 1. Cryptographic vs. Non-Cryptographic Separation

`rawgo-hash` enforces a strict compile-time type boundary between cryptographic digests and non-cryptographic checksums:

- **Cryptographic Digests (`hash.Algorithm` / `hash.Digest`)**: Collision-resistant algorithms (`SHA-256`, `SHA-384`, `SHA-512`, `SHA-512/224`, `SHA-512/256`, `SHA3-224/256/384/512`, `BLAKE2b-256/384/512`).
- **Legacy Algorithms Disabled by Default**: `MD5` and `SHA-1` return `ErrLegacyAlgorithmDisabled` unless the caller explicitly passes `Options{AllowLegacy: true}` for legacy protocol interoperability.
- **Non-Cryptographic Checksums (`hash.ChecksumAlgorithm` / `hash.Checksum`)**: `CRC-32`, `CRC-64`, `Adler-32`, `FNV-1/1a`, and `MapHasher` are isolated in separate types and functions (`ChecksumBytes`, `VerifyChecksum`) and report `IsCryptographic() == false`. They cannot be passed to `ComputeHMAC`, `HKDFKey`, `PBKDF2Key`, or `GenerateManifest`.

## 2. Standards Provenance & Test Vectors

1. **Standard Library Native Implementations**:
   - `SHA-2` (`crypto/sha256`, `crypto/sha512`), `SHA-3` / `SHAKE` / `cSHAKE` (`crypto/sha3`), `HMAC` (`crypto/hmac`), `HKDF` (`crypto/hkdf`), `PBKDF2` (`crypto/pbkdf2`), and CSPRNG (`crypto/rand`) are provided directly by the Go 1.27 standard library.
2. **Pure-Go RFC 7693 `BLAKE2b` (`blake2b.go`)**:
   - Implemented directly from RFC 7693 without third-party dependencies.
   - Verified against RFC 7693 Appendix A official test vectors, Python `hashlib.blake2b` reference digests across 256/384/512-bit widths, and fuzz-tested for incremental chunk-size equivalence (`FuzzBLAKE2bIncrementalEquivalence`).
3. **Pure-Go RFC 9106 `Argon2id` / `Argon2i` / `Argon2d` (`argon2.go`)**:
   - Implemented directly from RFC 9106 (`v=19` / `0x13`) using pure-Go 64-bit arithmetic.
   - Verified byte-for-byte against all three official RFC 9106 §5.1 (`Argon2d`), §5.2 (`Argon2i`), and §5.3 (`Argon2id`) test vectors (`TestRFC9106Argon2OfficialTestVectors`).
   - *Assurance Note*: While verified against official RFC 9106 test vectors and constant-time tag comparison, pure-Go Argon2id does not use custom assembly SIMD instructions; applications subject to strict FIPS 140-3 module boundary mandates can configure `PasswordPBKDF2SHA256` (600,000 iterations) or `PasswordPBKDF2SHA512` (210,000 iterations) backed by Go's native `crypto/pbkdf2`.

## 3. Constant-Time Comparisons & Timing Defense

- All digest, MAC, and password tag verifications (`Digest.Equal`, `EqualBytes`, `EqualStrings`, `EqualHex`, `EqualBase64`, `VerifyHMAC`, `MACRing.Verify`, `PasswordManager.Verify`) use `crypto/subtle.ConstantTimeCompare`.
- `MACRing.Verify` evaluates all keys in the ring without early exit so key-index timing does not leak which historical key matched.
- `PasswordManager.VerifyOrDummy` executes a full password derivation against a pre-encoded dummy hash when a user lookup returns no record, preventing username enumeration via login latency.

## 4. Denial-of-Service & Resource Exhaustion Protections

- **Password Length Cap**: Passwords exceeding `MaxPasswordLength` (1024 bytes by default) are rejected with `ErrPasswordTooLong`.
- **Untrusted PHC Work-Factor Ceilings**: `InspectPasswordHash` and `PasswordManager.Verify` enforce strict upper bounds on untrusted PHC strings (`maxVerifyArgon2MemoryKiB = 1 GiB`, `maxVerifyArgon2Time = 32`, `maxVerifyArgon2Lanes = 32`, `maxVerifyPBKDF2Iter = 10,000,000`), returning `ErrUnsafeWorkFactor` before allocating memory or CPU cycles.
- **Stream & Filesystem Bounds**: `HashReader`, `ComputeHMACReader`, and `GenerateManifest` honor `context.Context` cancellation on every 32 KiB chunk and enforce `MaxBytes`, `MaxFileSize`, `MaxTotalBytes`, and `MaxFiles` (`ErrLimitExceeded`).
- **Symlink & Path Traversal Protection**: `GenerateManifest` defaults to `SymlinkReject` (`ErrSymlinkDisallowed`), and `SymlinkFollowFiles` verifies that resolved targets remain inside the root directory (`ErrPathTraversal`). `ParseChecksumManifest` rejects `..` segments, NUL bytes, and absolute paths.

## 5. Secret Redaction & Memory Hygiene

- `SecretKey` implements `fmt.Stringer`, `fmt.GoStringer`, `fmt.Formatter`, `encoding.TextMarshaler`, and `json.Marshaler` to always output `[REDACTED]`.
- `SecretKey.Zero()`, `MACRing.Zero()`, `KeyHierarchy.Zero()`, and Argon2 internal memory blocks scrub sensitive slices via `clear()`.
