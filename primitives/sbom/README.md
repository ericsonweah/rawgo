# `github.com/ericsonweah/rawgo/primitives/sbom` (`v0.2.0`) — SBOM (SPDX 2.3 / CycloneDX 1.5), RFC 9162 Transparency Log, Hybrid Post-Quantum DSSE (`ML-DSA-65 + Ed25519`), SLSA v1.0 & OpenVEX Release Gate

`github.com/ericsonweah/rawgo/primitives/sbom` (`v0.2.0`, Go 1.27 stdlib only) is a 100% zero-third-party-dependency standalone Go primitive for software supply-chain security, transparency logging, post-quantum attestation, and vulnerability exploitability admission control.

## Capabilities (`v0.2.0`)
- **RFC 9162 Certificate/Artifact Transparency Merkle Log (`TransparencyLog`)**:
  - Domain-separated SHA-256 Merkle hashing (`0x00 || leaf` and `0x01 || left || right`) across arbitrary power-of-two and non-power-of-two tree sizes (`1..N`).
  - Cryptographic audit inclusion proofs (`ProveInclusion`, `VerifyInclusionProof` per RFC 9162 §2.1.3), append-only consistency proofs (`ProveConsistency`, `VerifyConsistencyProof` per RFC 9162 §2.1.4) detecting split-view forks and bit-flips, and signed tree-head checkpoints (`SignCheckpoint`, `VerifyCheckpoint`).
- **Hybrid Post-Quantum DSSE (`SignDSSEHybridMLDSA65`, `VerifyDSSEHybridMLDSA65`) & OpenVEX Admission (`EvaluateVEXReleaseGate`)**:
  - Dual-signature DSSE v1.0 Pre-Authentication Encoding (`EncodePAE`) attestations strictly requiring BOTH **FIPS 204 `crypto/mldsa` (`ML-DSA-65`)** AND **`crypto/ed25519`** verification.
  - OpenVEX v0.2.0 policy evaluation blocking `affected`, `under_investigation`, or unattested CVEs while admitting cryptographically attested `fixed` and justified `not_affected` (`vulnerable_code_not_in_execute_path`, `component_not_present`, etc.) advisories.
- **v0.1 Foundations Preserved**:
  - Deterministic **SPDX 2.3** (`GenerateSPDX23`) and **CycloneDX 1.5** (`GenerateCycloneDX15`) JSON SBOM generation, `ParseGoModComponent`, `ParsePackageJSONComponent`, SLSA v1.0 in-toto provenance (`BuildAndSignSLSAProvenance`), and `VerifyReleaseAdmission`.
