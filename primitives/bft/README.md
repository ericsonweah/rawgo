# `primitives/bft` — Zero-Dependency Byzantine Fault Tolerant (PBFT / HotStuff) Quorum Certificate & View-Change Engine

`primitives/bft` provides a 100% pure-Go, zero-dependency $3f+1$ Byzantine Fault Tolerant consensus state machine featuring three-phase (`PRE_PREPARE`, `PREPARE`, `COMMIT`) finality, $2f+1$ cryptographic Quorum Certificates (`QC`), double-sign equivocation detection & slashing (`EquivocationProof`), and deterministic view-change leader rotation.

## Highlights

- **$3f+1$ BFT Quorum Math**: Automatically computes $f = \lfloor(n-1)/3\rfloor$ and requires $2f+1$ distinct validator signatures for `PrepareQC`, `CommitQC`, and `ViewChangeCertificate`.
- **Equivocation Detection & Slashing**: Detects any validator signing two conflicting block hashes at the same `(phase, view, height)`, emits a verifiable `EquivocationProof`, and slashes the validator from future quorum participation.
- **View-Change Leader Rotation**: Rotates the primary proposer deterministically (`leader = validators[view % n]`) when $2f+1$ validators sign a `VIEW_CHANGE` transition.
