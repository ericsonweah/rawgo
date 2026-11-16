# `github.com/ericsonweah/rawgo/primitives/provenance` (`v0.2.0`)

Standalone, 100% zero-third-party-dependency **SLSA v1.0/v1.1 & in-toto `Statement v1` Post-Quantum Hybrid DSSE Attestation Engine**, **W3C PROV-DM Supply-Chain Lineage DAG & Blast-Radius Analyzer**, and **Stratified Datalog $\mathbb{N}[X]$ Semiring Provenance Engine** for Go `1.27+`.

## Capabilities

1. **SLSA v1.0/v1.1 & in-toto `Statement v1` + Hybrid Ed25519 / FIPS 204 `ML-DSA-65` DSSE (`InTotoStatementV1`, `SLSAProvenancePredicateV1`, `SignProvenanceDSSE`, `VerifyProvenanceDSSE`)**:
   - Exact DSSEv1 Pre-Authentication Encoding (`EncodeDSSEPAE`) signed simultaneously with classical **Ed25519** (`crypto/ed25519`) and post-quantum **FIPS 204 `ML-DSA-65`** (`crypto/mldsa`).
   - Fail-closed dual verification requiring both classical and post-quantum signatures under a trusted `HybridVerificationKey`.
2. **W3C PROV-DM Content-Addressed Lineage Graph, Taint Blast-Radius & SLSA L3 Hermetic Gate (`LineageDAG`, `PropagateCompromiseTaint`, `VerifyHermeticBuildChain`)**:
   - SHA-256 content-addressed artifact/builder/source/toolchain DAG (`used`, `wasGeneratedBy`, `wasAssociatedWith`, `wasDerivedFrom`) with atomic cycle rejection (`ErrLineageCycleDetected`).
   - BFS forward compromise taint propagation enumerating hop distances, provenance taint paths, and affected build activities when upstream digests are compromised.
   - Transitive SLSA Build Level 3 hermeticity policy gate verifying hybrid DSSE attestations, builder allowlists, hermetic/ephemeral/isolated build metadata, and SHA-256 dependency pinning across every build step.
3. **Stratified Datalog Semi-Naive Fixpoint & $\mathbb{N}[X]$ Provenance Semiring (`StratifyRules`, `EvaluateStratifiedWithProvenance`, `EvaluateCounterfactualDeletion`)**:
   - Stratified negation partitioning, $\mathbb{N}[X]$ `How`-provenance polynomials, minimal `Why`-provenance witness sets, and counterfactual token deletion analysis.
