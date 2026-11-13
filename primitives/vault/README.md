# `primitives/vault` — Zero-Dependency Shamir Secret Sharing, Envelope KMS, Dynamic Leases & Cryptographic Commitments

`github.com/ericsonweah/rawgo/primitives/vault` provides a pure-Go hardware/enclave-style KMS & Secret Vault engine with zero third-party dependencies:

- **GF($2^8$) Shamir's Secret Sharing ($k$-of-$n$ Threshold Unsealing)**: Splits the Root Master Key into $n$ shares requiring any $k$ shares to reconstruct via Lagrange interpolation over GF($2^8$) (`0x11B`).
- **Envelope Encryption KMS with Automated DEK/KEK Key-Rotation Epochs**: Per-message 256-bit Data Encryption Keys (DEKs) wrapped by versioned Key Encryption Keys (KEKs) using AES-256-GCM; seamless decryption across historical key epochs and re-wrapping (`RewrapEnvelope`) to the latest epoch without exposing plaintext.
- **Dynamic Short-Lived Lease Credentials**: Time-bounded secret leases (`IssueSecretLease`, `RenewLease`, `RevokeLease`, `ExpireLeases`).
- **Pedersen-Style Homomorphic Commitments & Zero-Knowledge Equality/Range Proofs**: Prime-order group commitments $C = g^v h^r \bmod P$, additive homomorphic combination (`AddCommitments`), Schnorr-style zero-knowledge equality proofs (`ProveCommitmentEquality` / `VerifyCommitmentEquality`), and bit-decomposition range proofs (`ProveRangeCommitment` / `VerifyRangeCommitment`).
- **Tamper-Evident SHA-256 Chained Audit Log**: Every unseal, key rotation, encryption, lease issuance, and revocation appends a chained cryptographic audit record.
