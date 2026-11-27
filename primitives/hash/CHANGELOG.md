# Changelog (`rawgo-hash`)

## v0.1.0 (2026-11-03)

- Initial release of `rawgo-hash` (`github.com/ericsonweah/rawgo/primitives/hash`), a 100% zero-third-party-dependency cryptographic hashing, password protection, MAC, KDF, non-cryptographic checksum, and filesystem integrity primitive.
- Added cryptographic digest support for `SHA-224`, `SHA-256`, `SHA-384`, `SHA-512`, `SHA-512/224`, `SHA-512/256`, `SHA3-224`, `SHA3-256`, `SHA3-384`, `SHA3-512`, and pure-Go RFC 7693 `BLAKE2b-256`, `BLAKE2b-384`, `BLAKE2b-512`.
- Added extendable-output functions (`SHAKE128`, `SHAKE256`, `CSHAKE128`, `CSHAKE256`), W3C Subresource Integrity (`SRI`) generation/verification, and single-pass `MultiHasher`/`MultiHashReader`.
- Added pure-Go RFC 9106 `Argon2id`/`Argon2i`/`Argon2d` (`v=19`) and `PasswordManager` with PHC formatting, `rawgo-security` legacy PBKDF2 compatibility, `VerifyAndUpgrade`, `VerifyOrDummy`, and `SecretKey` pepper support.
- Added `MACRing`, `WebhookSigner`, `KeyHierarchy` (RFC 5869 HKDF), `ChecksumAlgorithm` (`CRC32`, `CRC64`, `Adler32`, `FNV`, `MapHasher`), and deterministic directory manifests (`GenerateManifest`, `GenerateManifestFS`, `VerifyDir`, `VerifyFS`).
