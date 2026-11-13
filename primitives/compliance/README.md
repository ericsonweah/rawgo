# `github.com/ericsonweah/rawgo/primitives/compliance` — Immutable Compliance, Data Lineage, PII/PHI Classification & GDPR/HIPAA Crypto-Shredding Engine

`github.com/ericsonweah/rawgo/primitives/compliance` is a 100% zero-third-party-dependency standalone Go primitive for sovereign data governance and regulatory compliance:

- **Automated Column & Payload PII / PHI / PCI Classifier**:
  - Classifies structured payloads and database schemas across `Public`, `Internal`, `ConfidentialPII`, `RestrictedPHI`, and `CriticalPCI` sensitivity tiers (`GDPR`, `HIPAA`, `PCI_DSS`, `SOC2`), including Luhn credit-card validation, SSN, ICD-10/MRN medical identifiers, E.164 phones, and email detection with automatic sample masking.
- **Cryptographic Crypto-Shredding (GDPR Art. 17 Right-to-Erasure)**:
  - Per-subject AES-256-GCM envelope encryption (`EncryptSubjectData` / `DecryptSubjectData`) with AAD binding (`subjectID|purpose|keyVersion`).
  - `CryptoShredSubject` zeroes the subject's DEK, records a tombstoned `ErasureCertificate`, and guarantees all historical ciphertexts (including in immutable backups and WALs) fail closed with `ErrSubjectCryptoShredded`.
- **Field-Level Data-Lineage DAG & Policy Enforcement**:
  - Tracks field-level flows from ingress (`HTTP`/`Action`/`SCIM`) through transforms to storage/search/vector/export sinks, computing upstream/downstream impact graphs and blocking unmasked/unencrypted `RestrictedPHI` or `CriticalPCI` flows.
- **Signed SOC2 / HIPAA / GDPR Audit Evidence Bundles**:
  - Hash-chained tamper-evident compliance ledger and Ed25519-signed `ComplianceEvidenceBundle` verifier.
