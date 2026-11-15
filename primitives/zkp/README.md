# RawGo `primitives/zkp` (`v0.2.0`)

Zero-dependency Zero-Knowledge Proof primitive providing R1CS/QAP divisibility proofs, 127-bit Mersenne field ($\mathbb{F}_{2^{127}-1}$) multilinear `LFKN` Sumcheck & zero-trusted-setup `GKR` layered circuit verification, and NIST P-256 Pedersen bit-range & Confidential Reserve Solvency proofs.

## Capabilities

- **R1CS & QAP Divisibility Prover/Verifier (`Circuit`, `Prove`, `Verify`)**: Compiles Rank-1 constraints $(\sum a_i w_i) \cdot (\sum b_i w_i) = (\sum c_i w_i) \pmod p$ over $p = 2^{31}-1$ into Lagrange-interpolated QAP polynomials and verifies $A(\tau)B(\tau) - C(\tau) \equiv H(\tau)Z(\tau) \pmod p$.
- **127-Bit Mersenne Field ($\mathbb{F}_{2^{127}-1}$), Multilinear Extensions & `LFKN` Sumcheck (`EvalMultilinear`, `ProveSumcheck`, `VerifySumcheck`)**: Exact arbitrary-degree multilinear extension evaluation and non-interactive Fiat–Shamir Lund–Fortnow–Karloff–Nisan sumcheck over $M_{127} = 2^{127}-1$ via `math/big`.
- **Zero-Trusted-Setup `GKR` Layered Circuit Protocol (`LayeredCircuit`, `ProveGKR`, `VerifyGKR`)**: Reduces output evaluation claims layer-by-layer through multilinear wiring predicates $\widetilde{\text{add}}_i, \widetilde{\text{mul}}_i$ and line restrictions down to the public input layer using $O(S)$ two-phase multilinear folding.
- **NIST P-256 Pedersen Commitments & $n$-Bit Range Proofs (`PedersenCommit`, `ProveRange`, `VerifyRange`)**: Derives an independent nothing-up-my-sleeve secondary generator $H \in E(\mathbb{F}_p)$ via deterministic SHA-256 try-and-increment hash-to-curve (`VerifyGeneratorsIndependent`) and proves $v \in [0, 2^n)$ via bit commitments $C_i = b_i G + r_i H$ and Cramer–Damgård–Schoenmakers $\Sigma$-protocol OR-proofs.
- **Confidential Proof-of-Reserves / Solvency (`ProveConfidentialSolvency`, `VerifyConfidentialSolvency`, `VerifyCustomerLiabilityInclusion`)**: Proves in zero knowledge that total secret reserve assets minus secret customer liabilities satisfies $\Delta = \sum a_i - \sum \ell_j \ge \text{MinBufferMinor} \ge 0$ while anchoring individual customer liability commitments in a verifiable SHA-256 Merkle root.
