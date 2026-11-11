# Sovereign Post-Quantum Cryptanalysis, LLL Lattice Reduction & Zero-Knowledge HSM Lab (`examples/sovereign-pqc-cryptanalysis`)

**Flagship Application #31** in the RawGo ecosystem: a zero-third-party-dependency Post-Quantum Cryptanalysis, Lenstra-Lenstra-Lovász (LLL) lattice basis reduction, Babai Nearest-Plane CVP, Short Integer Solution (SIS) modular collision finder, ML-KEM lattice key encapsulation, Dealerless Joint-Feldman DKG, R1CS/QAP zero-knowledge circuit prover, and Shamir Quorum HSM platform.

## Composed RawGo Standalone Primitives

1. **`primitives/lattice`**: Exact Gram-Schmidt orthogonalization, polynomial-time `LLLReduce` (verifying size-reduction $|\mu_{i,j}| \le 1/2$, Lovász condition, and orthogonality defect reduction), `BabaiNearestPlane` CVP solver, and `FindSISShortVector` solving $\mathbf{A}\mathbf{z} \equiv \mathbf{0} \pmod q$.
2. **`primitives/pqc`**: Post-Quantum ML-KEM key encapsulation (`GenerateKeyPair`, `Encapsulate`, `Decapsulate`), lattice digital signatures (`Sign`, `Verify`), and embedded `AuditLatticeBasisLLL`.
3. **`primitives/dkg`**: Dealerless Joint-Feldman Distributed Key Generation (`RunJointFeldmanDKG`) with Byzantine share disqualification and 3-of-5 `ThresholdSignSchnorr`.
4. **`primitives/zkp`**: Rank-1 Constraint System (R1CS) to Quadratic Arithmetic Program (QAP) polynomial divisibility zero-knowledge prover (`Circuit.Prove`, `Circuit.Verify`).
5. **`primitives/vault`**: Shamir 2-of-3 secret sharing quorum unseal, AES-256-GCM envelope encryption, key rotation (`RewrapEnvelope`), and hash-chained audit verification.
6. **`primitives/router` + `primitives/view`**: Cryptanalysis operator console (`/`) and JSON telemetry API (`/api/v1/pqc-lab/report`, `/healthz`).

## Verification

```bash
GOWORK=off GOPROXY=off CGO_ENABLED=0 go test -race -v ./...
GOWORK=off GOPROXY=off CGO_ENABLED=0 go run .
GOWORK=off GOPROXY=off go list -m all
```
