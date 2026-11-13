# `github.com/ericsonweah/rawgo/primitives/sbom` — Supply-Chain Attestation, SBOM (SPDX 2.3 / CycloneDX 1.5) & In-Toto / SLSA v1.0 Provenance Verifier

`github.com/ericsonweah/rawgo/primitives/sbom` is a 100% zero-third-party-dependency standalone Go primitive for software supply-chain security, SBOM generation, and release admission control:

- **Deterministic SPDX 2.3 & CycloneDX 1.5 JSON SBOM Generator**:
  - Parses Go module manifests (`go.mod`) and browser ESM manifests (`package.json`), verifies zero-third-party dependency policies, and emits standards-compliant **SPDX 2.3** (`SPDX-2.3`) and **CycloneDX 1.5** (`CycloneDX` `1.5`) JSON documents with Package URLs (`purl`), SHA-256 checksums, and dependency graphs.
- **DSSE v1.0 (Dead Simple Signing Envelope) & SLSA v1.0 / In-Toto Statement v1 Attestations**:
  - Implements exact DSSE v1.0 Pre-Authentication Encoding (`DSSEv1 <len> <type> <len> <body>`), Ed25519 signing/verification, and SLSA v1.0 (`https://slsa.dev/provenance/v1`) provenance statements.
- **Admission-Time Release Gate Verifier (`VerifyReleaseAdmission`)**:
  - Enforces cryptographic provenance verification, trusted builder allowlists, artifact SHA-256 digest matching, and zero-third-party-dependency SBOM compliance before `deploy` or `nexosjs` activates a release.
