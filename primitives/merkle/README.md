# primitives/merkle

Zero-dependency Byzantine Fault-Tolerant RFC 9162 Merkle Transparency Log, Ed25519 Signed Tree Heads (STH), Regional Witness Cosigning, and Cross-Witness Gossip Split-View Equivocation Detector for RawGo.

## Capabilities

- **RFC 9162 Merkle Hash Tree (`0x00` leaf / `0x01` interior domain separation)**:
  - Append-only log entries with `ProveInclusion` / `VerifyInclusion` and `ProveConsistency` / `VerifyConsistency`.
- **Ed25519 Signed Tree Heads & Witness Cosignatures**:
  - Canonical checkpoint signing and independent witness cosignature verification across geo-distributed observers.
- **Byzantine Gossip Split-View Detector**:
  - Cross-audits checkpoints collected from regional gossip witnesses (`AuditWitnessGossip`), verifying Ed25519 signatures, witness quorum thresholds, and pairwise RFC 9162 prefix consistency (`FirstSize <= SecondSize`).
  - Produces non-repudiable cryptographic `EquivocationProof` bundles whenever a log operator signs conflicting roots at identical or prefix sizes.
