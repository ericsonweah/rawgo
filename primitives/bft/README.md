# `primitives/bft` — Zero-Dependency Byzantine Fault Tolerant (PBFT / HotStuff) Quorum Certificate, Threshold Beacon & Formal Safety Model Checker (`v0.2.0`)

`primitives/bft` provides a 100% pure-Go, zero-dependency $3f+1$ Byzantine Fault Tolerant consensus engine, threshold randomness beacon, and formal quorum/asynchronous safety verifier:

## Highlights

- **$3f+1$ BFT Quorum State Machine (`Engine`)**: Three-phase (`PRE_PREPARE`, `PREPARE`, `COMMIT`) finality, $2f+1$ cryptographic Quorum Certificates (`QC`), double-sign equivocation slashing (`EquivocationProof`), and view-change leader rotation.
- **Feldman-Verified Threshold Randomness Beacon (`ThresholdBeaconCommittee`)**: Unbiasable Lagrange-in-the-exponent epoch randomness for unpredictable leader election.
- **Formal Quorum-Intersection Prover & Multi-View HotStuff `LockedQC` Model Checker (`ProveQuorumIntersectionTheorem`, `VerifyHotStuffLockedQCSafety` — `v0.2.0`)**: Combinatorially proves $|Q_1 \cap Q_2| \ge 2q - n \ge f + 1$ honest overlap and exhaustively explores the multi-view asynchronous reachable state space of HotStuff's `SafeNode` / `LockedQC` rule, proving cross-view `Agreement` when $f_{\text{actual}} \le f$ and synthesizing concrete split-brain traces when $f_{\text{actual}} > f$.
- **Accountable BFT Fork Forensics (`ExtractAccountableForkEvidence` — `v0.2.0`)**: Deterministically extracts cryptographic dual-signature `EquivocationProof`s for $\ge f+1$ culprits from any pair of conflicting `QuorumCertificate`s.
