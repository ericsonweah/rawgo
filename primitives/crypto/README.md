# `primitives/crypto` — Standalone Authenticated Field Encryption & Zero-Knowledge Blind Indexing

`github.com/ericsonweah/rawgo/primitives/crypto` (`v0.1.0`) is a 100% zero-third-party-dependency cryptographic vault primitive for authenticated column/field encryption (`AES-256-GCM`, RFC 8439 `ChaCha20-Poly1305`, and `XChaCha20-Poly1305`), RFC 5869 `HKDF-SHA256` domain-separated key derivation, versioned `KeyRing` rotation, and zero-knowledge `HMAC-SHA256` blind indexing.

## Highlights

- **Pure-Go RFC 8439 ChaCha20-Poly1305 & NIST AES-256-GCM**:
  - `NewAES256GCM(key)` (`aes-256-gcm`), `NewChaCha20Poly1305(key)` (`chacha20-poly1305`), and `NewXChaCha20Poly1305(key)` (`xchacha20-poly1305`) implementing standard `cipher.AEAD`.
- **RFC 5869 HKDF-SHA256 Subkey Isolation**:
  - `DeriveSubkey` derives cryptographically independent subkeys for AEAD encryption (`rawgo:crypto:enc:v1:<keyID>`) and blind indexing (`rawgo:crypto:bidx:v1:<keyID>`) from each key version's master key.
- **Versioned `KeyRing` & Online Key Rotation**:
  - Self-describing envelopes (`enc:v1:<keyID>:<alg>:<base64>`) with `RotateKey`, `NeedsRotation`, and `RotateEnvelope`.
- **Zero-Knowledge Blind Indexing (`bidx:v1:<keyID>:<hex>`)**:
  - `ComputeBlindIndex`, `ComputeBlindIndexCandidates` (for multi-key query compatibility during key rotation), and constant-time `VerifyBlindIndex`.


## v0.2.0 Capabilities

- **Chunked Streaming AEAD (`EncryptStreamAEAD`, `DecryptStreamAEAD`, `NewStreamAEADWriter`, `NewStreamAEADReader`)**: `"RGSAEAD1"` framed `AES-256-GCM` & `ChaCha20-Poly1305` (`862.43 MB/s` on 64 KiB) binding chunk counters, `finalByte` (`0x00`/`0x01`), and `streamAAD` to detect bit-flips, reordering, and premature truncation (`ErrStreamTruncated`).
- **RFC 5869 HKDF-SHA256 Key Hierarchy (`KeyHierarchy`)**: Domain-separated `(tenant, purpose, epoch)` symmetric and Ed25519 key derivation via stdlib `crypto/hkdf` with `Zeroize()`.
