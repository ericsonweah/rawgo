# `primitives/vault` (`v0.2.0`) — Zero-Dependency Shamir Secret Sharing, Convergent Transit KMS, Hybrid Post-Quantum Signing, Barrier Rekeying & Hierarchical Leases

`github.com/ericsonweah/rawgo/primitives/vault` (`v0.2.0`, Go 1.27 stdlib only) provides a hardware/enclave-style KMS & Secret Vault primitive with zero third-party or sibling dependencies:

## Capabilities (`v0.2.0`)
- **Cryptographic Transit Engine (`TransitEngine`)**:
  - Versioned `vault:v<ver>:<base64>` ciphertexts using **HKDF-SHA256 + AES-256-GCM**.
  - **Convergent Context-Derived Encryption (`EncryptConvergent`)**: Deterministic SIV/PRF nonce derivation (`HKDF-SHA256` + `HMAC-SHA256`) producing identical ciphertexts for identical `(plaintext, context)` under the same key epoch while isolating distinct contexts and preventing nonce reuse across distinct plaintexts.
  - **Zero-Plaintext-Exposure Key Rewrapping (`RotateTransitKey`, `RewrapCiphertext`)**: Upgrades `vault:v1:...` ciphertexts to `vault:v2:...` internally and enforces `SetMinDecryptionVersion`.
  - **Dual Post-Quantum + Classical Signing (`SignTransitDualPQ`, `VerifyTransitDualPQ`)**: Hybrid **FIPS 204 `crypto/mldsa` (`ML-DSA-65`) + `crypto/ed25519`** signatures where raw private keys never leave `TransitEngine`.
- **Shamir Barrier Rekeying Ceremony (`RekeyCeremony`, `StartRekeyCeremony`, `SubmitUnsealShareForRekey`, `VerifyShareCommitment`)**:
  - Verifies a threshold quorum of existing Shamir shares, generates a fresh 256-bit Root Master Key + new $(t', n')$ $\text{GF}(2^8)$ shares with deterministic SHA-256 share commitments, and atomically re-encrypts the Vault barrier keyring.
- **Hierarchical Lease Tree (`LeaseTreeManager`, `IssueHierarchicalLease`, `RevokeLeasePrefix`)**:
  - Enforces parent-attenuated TTLs and cascades revocation across path prefixes and parent-child lease subtrees.
- **v0.1 Foundations Preserved**:
  - $\text{GF}(2^8)$ Shamir secret sharing, envelope encryption (`EncryptEnvelope` / `RewrapEnvelope`), durable encrypted-at-rest tenant-isolated storage, scoped token rotation, Beaver MPC triples, R1CS/QAP ZKP attestations, Pedersen homomorphic commitments, and SHA-256 hash-chained audit logs.
