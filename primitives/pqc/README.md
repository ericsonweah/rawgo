# RawGo `primitives/pqc` (`v0.2.0`)

Zero-dependency Post-Quantum Cryptography primitive (`go 1.27` standard library only, zero external or sibling imports) covering Module-LWE key encapsulation (`ML-KEM`/Kyber-style), NIST FIPS 204 `ML-DSA` lattice signatures and algebraic ring arithmetic over $\mathbb{Z}_{8380417}[X]/(X^{256}+1)$, NIST FIPS 205 `SLH-DSA` stateless hash-based signatures, LLL basis reduction auditing, and Grover key-search security estimation.

## Capabilities

- **NIST FIPS 204 `ML-DSA` (`ML-DSA-44`, `ML-DSA-65`, `ML-DSA-87`)**: Deterministic and hedged key generation, domain-separated context signing (`0..255` bytes), and public-key signature verification via `crypto/mldsa` (`GenerateMLDSAKeyPair`, `DeriveMLDSAKeyPairFromSeed`, `SignMLDSA`, `VerifyMLDSA`).
- **Explicit FIPS 204 Dilithium Ring $\mathbb{Z}_{8380417}[X]/(X^{256}+1)$ Primitives**: Complete 256-point negacyclic NTT (`MLDSANTT256`, `MLDSAInvNTT256`, `MLDSAPolyMulNTT` with $\zeta = 1753 \bmod 8380417$) plus rounding and hint algorithms (`MLDSAPower2Round`, `MLDSADecompose`, `MLDSAHighBits`, `MLDSALowBits`, `MLDSAMakeHint`, `MLDSAUseHint`).
- **Pure-Go NIST FIPS 205 `SLH-DSA` (`SLH-DSA-SHA2-128s` & `SLH-DSA-SHA2-128f`)**: Stateless hash-based signatures with 22-byte compressed `ADRSc` tweakable SHA-256 schedules, base-16 `WOTS+` chains, `XMSS` Merkle trees, `FORS` forest-of-random-subsets few-time signatures, and $d$-layer hypertrees (`GenerateSLHDSAKeyPair`, `GenerateSLHDSAKeyPairFromSeed`, `SignSLHDSA`, `VerifySLHDSA`).
- **Module-LWE KEM & Lattice Signatures (`v0.1.0` preserved)**: Negacyclic ring $\mathbb{Z}_{3329}[X]/(X^{64}+1)$ (`PolyAdd`, `PolySub`, `PolyMul`, `MultiplyNegacyclicNTT`, `SampleCBD`), CCA-secure Fujisaki-Okamoto KEM (`GenerateKeyPair`, `Encapsulate`, `Decapsulate`), Fiat-Shamir lattice signatures (`Sign`, `Verify`), LLL basis reduction (`AuditLatticeBasisLLL`), and Grover key-search simulation (`AuditGroverResistance`).
