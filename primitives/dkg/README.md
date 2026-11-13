# `github.com/ericsonweah/rawgo/primitives/dkg`

Zero-dependency Verifiable Secret Sharing (`Feldman VSS`), Dealerless Joint-Feldman Distributed Key Generation (`DKG`), and $t$-of-$n$ Threshold Schnorr Signing Engine:
- **Feldman Verifiable Secret Sharing (`DealFeldmanVSS`, `VerifyFeldmanShare`)**: Homomorphic generator commitments $C_k = g^{a_k} \bmod p$ verifying $g^{s_i} \equiv \prod_{k=0}^{t-1} C_k^{i^k} \pmod p$.
- **Joint-Feldman Distributed Key Generation (`RunJointFeldmanDKG`)**: Dealerless $n$-party ceremony with Byzantine complaint/disqualification and shared public key derivation $Y = \prod_{j \in Q} C_{j,0} \bmod p$.
- **$t$-of-$n$ Threshold Schnorr Signatures (`ThresholdSignSchnorr`, `VerifySchnorrSignature`)**: Lagrange interpolation in the exponent and Fiat-Shamir non-interactive threshold signing verified by standard Schnorr equation $g^\sigma \equiv R \cdot Y^e \pmod p$.
