# RawGo Sovereign Healthcare, Genomics & Federated Clinical AI Platform (`examples/sovereign-healthcare`)

A flagship full-stack healthcare, genomics, and federated clinical AI reference application built on **RawGo** with **100% zero third-party dependencies**.

## Integrated Primitives & Architecture

1. **Differential Privacy ($(\epsilon, \delta)$-DP), $k$-Anonymity / $l$-Diversity Cohort Anonymizer & DP Federated Learning (`github.com/ericsonweah/rawgo/primitives/privacy`)**:
   - Tracks cumulative privacy loss via `BudgetAccountant` ($\epsilon = 5.0, \delta = 10^{-4}$).
   - Anonymizes patient trial records (`AnonymizeDataset` stripping `mrn` and `ssn`, prefix-masking `zip`, bucketing `age`, and enforcing $k=3, l=2$ over `diagnosis`).
   - Aggregates multi-hospital neural model updates (`hosp-charite-berlin`, `hosp-karolinska-stockholm`, `hosp-mayo-rochester`) via L2-clipped `FedAvgCoordinator`.
2. **Reverse-Mode Tensor Autograd, AdamW Clinical Risk Training & Symmetric INT8 Quantized Inference (`github.com/ericsonweah/rawgo/primitives/tensor`)**:
   - Trains a clinical biomarker risk model (`LinearLayer`, `MSELoss`, `AdamW`, `ScaledDotProductAttention`), quantizes weights to symmetric `INT8` (`QuantizeInt8`, `QuantizedMatMul`), and exports a reproducible ONNX-style model artifact (`MarshalModelJSON`).
3. **Homomorphic Paillier Encrypted Multi-Hospital Biomarker Aggregation (`github.com/ericsonweah/rawgo/primitives/fhe`)**:
   - Encrypts each participating hospital's biomarker sum under a 512-bit Paillier keypair, performs homomorphic linear combination (`LinearCombination`) and ciphertext unlinkability rerandomization (`Rerandomize`) without decrypting individual hospital inputs, and verifies the decrypted multi-center total.
4. **Genomic Burrows-Wheeler Transform (`BWT`), Ferragina-Manzini (`FM-Index`) $O(|P|)$ Motif Lookup, Myers Bit-Parallel Variant Search & Roaring Cohort Bitmaps (`github.com/ericsonweah/rawgo/primitives/fmindex`, `github.com/ericsonweah/rawgo/primitives/roaring`)**:
   - Indexes reference exon sequences (`BuildFMIndex`, `BWTTransform`, `BWTInverse`, `MoveToFrontEncode`) for $O(|P|)$ CRISPR guide motif locating and Myers 64-bit bit-parallel fuzzy SNP/indel detection (`FuzzySearchMyers`, `MyersEditDistance`).
   - Intersects patient trial arms and genomic variant carriers in microseconds using a 3-container `roaring.FacetIndex`.
5. **HIPAA/GDPR `RestrictedPHI` Compliance, Patient Right-to-Erasure Crypto-Shredding, Multi-Region EHDS/HIPAA GeoDB Residency & Clinician SCIM 2.0 / SAML 2.0 JIT (`github.com/ericsonweah/rawgo/primitives/compliance`, `github.com/ericsonweah/rawgo/primitives/geodb`, `github.com/ericsonweah/rawgo/primitives/iam`, `github.com/ericsonweah/rawgo/primitives/auth`)**:
   - Classifies HL7/FHIR clinical payloads, seals per-patient genomic VCF records with dedicated AES-256-GCM DEKs, executes GDPR Art. 17 / HIPAA Right-to-Erasure cryptographic key destruction (`CryptoShredSubject`), and signs an Ed25519 `ComplianceEvidenceBundle`.
   - Enforces `EU-ONLY` (`ehds_eu_patient_cohorts`) and `US-ONLY` (`hipaa_us_patient_cohorts`) sovereignty at query compilation time with HLC/LSN `CausalToken` Read-Your-Own-Writes replica fencing.
6. **NexosJS v0.2.0 Clinical Trial & Genomics Portal (`github.com/ericsonweah/rawgo/primitives/nexosjs`)**:
   - Serves `/trials/:trialId/{cohorts,genomics,federated-ai}` with Nested Layouts (`root` -> `trial-shell`), Parallel Slots (`@sidebar`, `@bio-inspector`), Out-of-Order Streaming Suspense (`B2` Roaring Cohort Facets flushing ahead of `B1` Paillier FHE Multi-Hospital Tally), RSC Flight Wire Protocol (`application/vnd.nexos.flight+x-ndjson`), and R1.49 Protocol-Amendment Epoch Recovery (`409 Conflict`).

## Verification

```bash
cd examples/sovereign-healthcare
GOWORK=off GOPROXY=off CGO_ENABLED=0 go test -race -v ./...
GOWORK=off GOPROXY=off CGO_ENABLED=0 go run .
```
