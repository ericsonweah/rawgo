# `github.com/ericsonweah/rawgo/primitives/dkg` (`v0.2.0`)

Zero-dependency Verifiable Secret Sharing (`Pedersen + Feldman VSS`), Dealerless Distributed Key Generation (`DKG`), RFC 9591 `FROST` Two-Round Threshold Schnorr Signing over NIST P-256, Identifiable Abort, and Proactive Share Refresh:

## v0.2.0 — RFC 9591 `FROST` Threshold Custody & Proactive Refresh (`frost_threshold_schnorr.go`)
- **Pedersen + Feldman Verifiable $(t, n)$ Distributed Key Generation (`RunFROSTKeyGen`)**: Dealerless NIST P-256 (`elliptic.P256()`) key generation combining hiding Pedersen commitments $P_{j,k} = a_{j,k} G + b_{j,k} H$ (over a deterministic nothing-up-my-sleeve hash-to-curve generator $H$), public Feldman commitments $C_{j,k} = a_{j,k} G$, and Fiat–Shamir Schnorr Proofs-of-Knowledge (`NewFROSTSchnorrPoK`, `VerifyFROSTSchnorrPoK`) on each participant's secret polynomial constant term $a_{i,0}$ to prevent rogue-key attacks.
- **RFC 9591 Two-Round `FROST` Threshold Signing (`FROSTRound1Commit`, `FROSTRound2SignShare`, `FROSTAggregate`, `FROSTVerify`)**:
  - Single-use hedged hiding/binding nonces $(d_i, e_i)$ and commitments $(D_i, E_i) = (d_i G, e_i G)$.
  - Per-signer binding factors $\rho_i = H_1(i, \text{msg}, B)$ defeating Drijvers/Wagner ROS multi-session forgery, group commitment $R = \sum_{i \in S} (D_i + \rho_i E_i)$, Fiat–Shamir challenge $c = H_2(R, Y, \text{msg})$, and signature shares $z_i = d_i + e_i \rho_i + \lambda_i s_i c \bmod n$.
  - **Identifiable Abort**: Coordinator validates $z_i G == D_i + \rho_i E_i + (\lambda_i c \bmod n) Y_i$ per share, returning exact sorted `CheaterIDs []int` (`*FROSTAbortError`) if any custodian submits a corrupted share, or aggregating into a standard Schnorr signature $(R, z)$ verifiable against $Y$ in 1 EC check (`FROSTVerify`).
- **Proactive Share Refresh (`FROSTRefreshShares`)**: Zero-sum degree-$(t-1)$ polynomial refresh ($f_j(0) = 0$) rotating every custodian's secret share $s_i \mapsto s'_i$ and verification share $Y_i \mapsto Y'_i$ while keeping the group public key $Y$ **100% unchanged** and rendering stale leaked shares useless alongside refreshed shares.

## v0.1.0 — Safe-Prime Subgroup `Feldman VSS` & Joint-Feldman `DKG` (`dkg.go`)
- **Feldman Verifiable Secret Sharing (`DealFeldmanVSS`, `VerifyFeldmanShare`)**: Homomorphic generator commitments $C_k = g^{a_k} \bmod p$ verifying $g^{s_i} \equiv \prod_{k=0}^{t-1} C_k^{i^k} \pmod p$.
- **Joint-Feldman Distributed Key Generation (`RunJointFeldmanDKG`)**: Dealerless $n$-party ceremony with Byzantine complaint/disqualification and shared public key derivation $Y = \prod_{j \in Q} C_{j,0} \bmod p$.
- **$t$-of-$n$ Threshold Schnorr Signatures (`ThresholdSignSchnorr`, `VerifySchnorrSignature`)**: Lagrange interpolation in the exponent and Fiat–Shamir non-interactive threshold signing over $\mathbb{Z}_p^*$.
