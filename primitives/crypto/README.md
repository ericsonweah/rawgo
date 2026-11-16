# `primitives/crypto` — Standalone Cryptographic Vault, Streaming AEAD, RFC 9420 MLS TreeKEM & Signal Double Ratchet (`v0.3.0`)

`github.com/ericsonweah/rawgo/primitives/crypto` (`v0.3.0`) is a 100% zero-third-party-dependency cryptographic primitive providing authenticated column/field encryption (`AES-256-GCM`, RFC 8439 `ChaCha20-Poly1305`, and `XChaCha20-Poly1305`), chunked `StreamingAEAD`, RFC 5869 `HKDF-SHA256` domain-separated key derivation (`KeyHierarchy`), versioned `KeyRing` rotation, zero-knowledge `HMAC-SHA256` blind indexing, hybrid post-quantum key combination, Shamir GF(2^8) secret sharing, Paillier homomorphic tallying, **RFC 9420-style MLS `TreeKEM` Group Key Agreement**, and **Signal-style `DoubleRatchetSession`**.

## Highlights

- **Pure-Go RFC 8439 ChaCha20-Poly1305 & NIST AES-256-GCM**:
  - `NewAES256GCM(key)` (`aes-256-gcm`), `NewChaCha20Poly1305(key)` (`chacha20-poly1305`), and `NewXChaCha20Poly1305(key)` (`xchacha20-poly1305`) implementing standard `cipher.AEAD`.
- **RFC 5869 HKDF-SHA256 Subkey Isolation, `KeyRing` & Zero-Knowledge Blind Indexing**:
  - Self-describing envelopes (`enc:v1:<keyID>:<alg>:<base64>`), `TenantKeyRing` isolation, online `RotateKey` / `RotateEnvelope`, and `ComputeBlindIndex` / `VerifyBlindIndex` (`bidx:v1:<keyID>:<hex>`).
- **Chunked Streaming AEAD & `KeyHierarchy` (`v0.2.0`)**:
  - `"RGSAEAD1"` framed `EncryptStreamAEAD`, `DecryptStreamAEAD`, `NewStreamAEADWriter`, and `NewStreamAEADReader` binding chunk counters, `finalByte`, and `streamAAD` to detect bit-flips, reordering, and premature truncation (`ErrStreamTruncated`), plus domain-separated `(tenant, purpose, epoch)` `KeyHierarchy` with `Zeroize()`.
- **RFC 9420-Style Messaging Layer Security (`MLS`) `TreeKEM` (`v0.3.0`)**:
  - Left-balanced array-represented binary ratchet tree (`TreeKEMRatchetTree`, `MLSGroup`) over `crypto/ecdh` (`X25519` & `P-256`), `crypto/ed25519` credentials, HKDF-SHA256, and AES-256-GCM HPKE node secret encryption.
  - `CreateMLSGroup`, `AddMember` + `JoinMLSGroupFromWelcome`, `CommitUpdatePath` ($O(\log N)$ copath resolution ciphertexts synchronizing all $N$ active members to identical `epoch_authenticator` & `exporter_secret` with Forward Secrecy and Post-Compromise Security), `RemoveMember` (blanking leaf + direct path so evicted members have zero access to future epochs), `DeriveEpochKeySchedule`, and `ComputeTreeHash`.
- **Signal-Style Asymmetric + Symmetric `DoubleRatchetSession` (`v0.3.0`)**:
  - X25519 Diffie-Hellman ratchet + root KDF chain + separate sending/receiving symmetric HMAC-SHA256 chains + bounded `MaxSkip` out-of-order skipped-message key ring (`NewDoubleRatchetInitiator`, `NewDoubleRatchetResponder`, `EncryptMessage`, `DecryptMessage`), providing out-of-order delivery recovery, strict replay rejection, and 1-RTT break-in healing.
