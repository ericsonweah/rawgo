# Sovereign RegTech, Zero-Knowledge Compliance, Homomorphic Audit & Tamper-Evident Evidence Vault (`examples/sovereign-legal-regtech`)

`sovereign-legal-regtech` is Flagship Application #20 in the RawGo ecosystem, uniting **9 standalone RawGo primitives** (`primitives/compliance`, `primitives/privacy`, `primitives/fhe`, `primitives/zkp`, `primitives/policy`, `primitives/journal`, `primitives/pdf`, `primitives/router`, and `primitives/view`) into a zero-third-party-dependency regulatory compliance, zero-knowledge solvency attestation, homomorphic multi-subsidiary audit, and ISO 32000-1 PDF 1.7 evidence vault platform.

## Capabilities Demonstrated

1. **PII/PHI/PCI Sensitivity Classification, Lineage DAG, GDPR Art. 17 Crypto-Shredding & Ed25519 Evidence Bundles (`primitives/compliance`)**:
   - Classifies sensitive KYC payloads (`CriticalPCI`), tracks field-level encryption lineage, seals per-subject data under AES-256-GCM DEKs, executes irreversible GDPR Article 17 right-to-erasure crypto-shredding, and verifies Ed25519-signed SOC2/GDPR/HIPAA evidence bundles.
2. **Differential Privacy $(\varepsilon,\delta)$-DP Accountant, $k$-Anonymity / $\ell$-Diversity & DP FedAvg (`primitives/privacy`)**:
   - Generalizes quasi-identifiers (`zip`, `aum_tier`) to satisfy $k=3$ anonymity and $\ell=2$ diversity while aggregating multi-subsidiary risk weights under Gaussian differential privacy.
3. **512-Bit Paillier Additive Homomorphic Multi-Subsidiary Capital Reserve Tally (`primitives/fhe`)**:
   - Encrypts individual subsidiary capital reserves, computes homomorphic linear combinations + ciphertext rerandomization without exposing individual balance sheets, and verifies exact decrypted aggregate reserves.
4. **R1CS / QAP Zero-Knowledge Proof of Regulatory Capital Adequacy (`primitives/zkp`)**:
   - Compiles an arithmetic circuit (`tier1CapitalUnits * unitValuation == requiredRegulatoryCapital`), interpolates Lagrange polynomials over $\mathbb{F}_p$, and verifies the succinct Fiat-Shamir QAP divisibility proof.
5. **Stratified Datalog/Rego Policy Engine, HMAC Bundle Signing & Minimax Security Posture (`primitives/policy`)**:
   - Signs and verifies policy bundles, evaluates stratified Datalog rules with negation-as-failure (`not sanctioned_entity`), and computes game-theoretic minimax defense postures.
6. **Tamper-Evident Hash-Chained Audit Journal & ISO 32000-1 PDF 1.7 Regulatory Dossier (`primitives/journal`, `primitives/pdf`)**:
   - Commits atomic batches of shred certificates and ZKP attestations to a CRC32 + SHA-256 hash-chained WAL journal and renders an inspectable `%PDF-1.7` regulatory dossier with zlib-compressed streams.

## Verification

```bash
GOWORK=off GOPROXY=off CGO_ENABLED=0 go test -race -v ./...
GOWORK=off GOPROXY=off CGO_ENABLED=0 go run .
```
